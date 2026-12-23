package harness

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

// turnMode says how a turn addresses its session.
type turnMode int

const (
	modeCreate turnMode = iota // a new session under an ID kingpin chose
	modeResume                 // an existing session, by ID
	modeNew                    // a new session whose ID the harness chooses (hax)
)

// adapter is what differs between harnesses: flags and the stream format.
type adapter interface {
	name() string
	validate(p Profile) error
	choosesID() bool // whether kingpin can fix a new session's ID up front
	args(p Profile, mode turnMode, id, title string) []string
	resumeArgs(p Profile, id string) []string
	// newParser reads one turn. spent is what the session had cost before the
	// turn (Spec.SessionCostUSD), for the turn's Result.SessionCostUSD.
	newParser(emit func(Event), onID func(string), spent float64) parser
}

// parser reads one turn's stream, a line at a time, and then decides how the
// turn ended from what it read.
type parser interface {
	line(b []byte)
	finish(exit int, stderr string) (Result, error)
}

// ender is a parser that can end a turn that would not end by itself. The
// channel is closed when it does: the harness is then stopped, and finish says
// why the turn did not finish.
type ender interface {
	ended() <-chan struct{}
}

type session struct {
	spec Spec
	a    adapter

	mu          sync.Mutex
	id          string
	established bool
}

func (s *session) ID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.id
}

func (s *session) Established() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.established
}

func (s *session) ResumeArgs() []string {
	return append([]string{s.spec.Binary}, s.a.resumeArgs(s.spec.Profile, s.ID())...)
}

func (s *session) setID(id string) {
	s.mu.Lock()
	changed := s.id != id
	s.id = id
	s.mu.Unlock()
	if changed && s.spec.OnID != nil {
		s.spec.OnID(id)
	}
}

func (s *session) mode() turnMode {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.established:
		return modeResume
	case s.a.choosesID():
		// Not established: a turn under this ID may never have run, or may have
		// been stopped before the harness saved anything. pi's --session-id opens
		// the session when it exists and creates it otherwise; claude and maki
		// refuse it when the session exists, and Turn then resumes instead.
		return modeCreate
	case s.id != "":
		return modeResume
	default:
		return modeNew
	}
}

func (s *session) Turn(ctx context.Context, prompt string, tio TurnIO) (Result, error) {
	mode := s.mode()
	res, err := s.run(ctx, mode, prompt, tio)
	if err != nil && ctx.Err() == nil && !s.Established() {
		switch {
		case mode == modeCreate && errors.Is(err, errSessionExists):
			// claude and maki: an earlier turn under this ID was stopped after the
			// harness had saved the session.
			res, err = s.run(ctx, modeResume, prompt, tio)
		case mode == modeResume && !s.a.choosesID() && errors.Is(err, ErrSessionNotFound):
			// hax: the ID came from a turn that was stopped before hax saved the
			// session. No turn of it finished, so start afresh.
			s.setID("")
			res, err = s.run(ctx, modeNew, prompt, tio)
		}
	}
	if err == nil {
		s.mu.Lock()
		s.established = true
		s.mu.Unlock()
	}
	return res, err
}

func (s *session) run(ctx context.Context, mode turnMode, prompt string, tio TurnIO) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	spent := s.spec.SessionCostUSD
	if mode != modeResume {
		spent = 0 // a session this turn creates has cost nothing before it
	}
	p := s.a.newParser(s.spec.Sink, s.setID, spent)
	lw := &lineWriter{fn: p.line, raw: tio.Stream}
	tail := &tailBuffer{max: 2048}
	var stderr io.Writer = tail
	if tio.Stderr != nil {
		stderr = io.MultiWriter(tail, tio.Stderr)
	}

	cmd := exec.Command(s.spec.Binary, s.a.args(s.spec.Profile, mode, s.ID(), s.spec.Title)...)
	cmd.Dir = s.spec.Dir
	cmd.Env = append(os.Environ(), s.spec.Env...)
	// Every harness reads its prompt from stdin, so no prompt meets the
	// per-argument size limit, and none is read as a flag or a file to attach
	// (pi reads an argument that starts with @ as a file).
	cmd.Stdin = strings.NewReader(prompt)
	cmd.Stdout = lw
	cmd.Stderr = stderr
	// Its own process group, so a Ctrl-C typed at the terminal reaches kingpin
	// and not the harness.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// A tool command that outlives the harness can hold its stdout open; stop
	// waiting for the stream shortly after the harness itself has exited.
	cmd.WaitDelay = 2 * time.Second

	if err := cmd.Start(); err != nil {
		return Result{}, fmt.Errorf("start %s: %w", s.spec.Binary, err)
	}
	if tio.Started != nil {
		tio.Started(Proc{PID: cmd.Process.Pid, Start: procStart(cmd.Process.Pid)})
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	var ended <-chan struct{}
	if e, ok := p.(ender); ok {
		ended = e.ended()
	}
	stopped := false
	select {
	case <-done: //nolint:errcheck // the exit status is read from cmd.ProcessState
	case <-ended:
		Stop(cmd.Process, done, s.spec.StopGrace)
	case <-ctx.Done():
		stopped = true
		Stop(cmd.Process, done, s.spec.StopGrace)
	}
	lw.flush()
	res, err := p.finish(exitCode(cmd.ProcessState), strings.TrimSpace(tail.String()))
	if stopped {
		return res, ctx.Err()
	}
	return res, err
}

// Stop stops a harness process: it lists the harness's descendants, sends the
// harness SIGTERM, and if the harness is still running after grace, kills it
// and every listed process that is still alive. Whatever outlives the harness
// among the listed processes is killed too. done must deliver the process's
// Wait result.
//
// A signal to the harness's process group would not reach its shell commands,
// which each harness runs in a session of its own, hence the listing. SIGINT is
// not used: pi dies of it at once and leaves its command running.
func Stop(p *os.Process, done <-chan error, grace time.Duration) {
	kids := descendants(p.Pid)
	_ = p.Signal(syscall.SIGTERM)
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-done: //nolint:errcheck // the caller reads how it exited
	case <-timer.C:
		kids = append(kids, descendants(p.Pid)...)
		_ = p.Kill()
		killAll(kids)
		<-done //nolint:errcheck // the caller reads how it exited
	}
	killAll(kids)
}

// StopProc stops a harness process that this process did not start, such as
// the worker an earlier loop left running: the same procedure as Stop, waiting
// for the process to go by polling. It does nothing when the PID now belongs to
// another process.
func StopProc(proc Proc, grace time.Duration) error {
	if proc.PID <= 0 || !Alive(proc) {
		return nil
	}
	p, err := os.FindProcess(proc.PID)
	if err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() {
		for Alive(proc) {
			time.Sleep(100 * time.Millisecond)
		}
		done <- nil
	}()
	Stop(p, done, grace)
	return nil
}

// ProcOf returns the process with pid as a Proc: its PID and when it started.
// Its Start is "" when no such process exists.
func ProcOf(pid int) Proc { return Proc{PID: pid, Start: procStart(pid)} }

// Alive reports whether the process is still running: a process with the PID
// exists and started when the recorded one did.
func Alive(proc Proc) bool {
	if proc.PID <= 0 {
		return false
	}
	start := procStart(proc.PID)
	return start != "" && start == proc.Start
}

func killAll(procs []Proc) {
	for _, k := range procs {
		if Alive(k) {
			_ = syscall.Kill(k.PID, syscall.SIGKILL)
		}
	}
}

func exitCode(ps *os.ProcessState) int {
	if ps == nil {
		return -1
	}
	if ws, ok := ps.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return ps.ExitCode()
}

// lineWriter splits a stream into lines for a parser, and copies it unchanged
// to raw. pi's framing is LF only (its docs/json.md): Unicode line separators
// inside JSON strings are not record boundaries.
type lineWriter struct {
	fn  func([]byte)
	raw io.Writer
	buf []byte
}

func (w *lineWriter) Write(b []byte) (int, error) {
	if w.raw != nil {
		_, _ = w.raw.Write(b)
	}
	w.buf = append(w.buf, b...)
	for {
		i := bytes.IndexByte(w.buf, '\n')
		if i < 0 {
			break
		}
		w.fn(bytes.TrimSuffix(w.buf[:i], []byte("\r")))
		w.buf = w.buf[i+1:]
	}
	return len(b), nil
}

func (w *lineWriter) flush() {
	if len(bytes.TrimSpace(w.buf)) > 0 {
		w.fn(w.buf)
	}
	w.buf = nil
}

// tailBuffer keeps the last max bytes written to it.
type tailBuffer struct {
	mu  sync.Mutex
	max int
	b   []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if len(t.b) > t.max {
		t.b = t.b[len(t.b)-t.max:]
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.b)
}

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
