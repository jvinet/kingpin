// Package checkrun runs one check from a repository's .kingpin.yaml: a shell
// command, in the run's worktree, in a process group of its own. It is stopped
// as a worker is (harness.Stop), and it must leave the worktree as it found it.
package checkrun

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/printable"
)

// Spec is one check to run.
type Spec struct {
	Command string        // run with sh -c
	Dir     string        // the worktree: the check's directory
	Timeout time.Duration // above zero
	Log     string        // where stdout and stderr go, together; its directory is made, and the file is replaced
	Grace   time.Duration // a stopped check's grace before SIGKILL; harness.DefaultStopGrace when 0
	// Started, when set, is called with the check's process once it has
	// started, before Run waits for it.
	Started func(harness.Proc)
}

// grace is how long a stopped check has between SIGTERM and SIGKILL:
// s.Grace, or harness.DefaultStopGrace when it is zero.
func (s Spec) grace() time.Duration {
	if s.Grace == 0 {
		return harness.DefaultStopGrace
	}
	return s.Grace
}

// Outcome is how a check that ran to its end, or to its timeout, ended.
type Outcome struct {
	Exit     int           `json:"exit"`             // its exit status; -1 when a signal ended it
	Signal   string        `json:"signal,omitempty"` // the signal that ended it, as Go names it ("killed", "terminated")
	TimedOut bool          `json:"timed_out,omitempty"`
	Duration time.Duration `json:"duration"`
	// Changes are the lines of git status --porcelain that differ between
	// before and after the check: those only after it, then those only
	// before it, each in git's order.
	Changes []string `json:"changes,omitempty"`
}

// Passed reports whether the check exited zero, was not stopped by a signal or
// a timeout, and changed nothing in the worktree.
func (o Outcome) Passed() bool {
	return o.Exit == 0 && o.Signal == "" && !o.TimedOut && len(o.Changes) == 0
}

// Result gives the outcome in words, for events and prompts.
func (o Outcome) Result(timeout time.Duration) string {
	switch {
	case o.TimedOut:
		return "timed out after " + timeout.String()
	case o.Signal != "":
		return "killed by signal " + o.Signal
	case o.Exit != 0:
		return fmt.Sprintf("exit %d", o.Exit)
	case len(o.Changes) > 0:
		return "changed the worktree"
	default:
		return "pass"
	}
}

// Run runs one check and reports how it ended. A check that exits nonzero,
// dies of a signal, times out or changes the worktree still returns a nil
// error; the error is for a failure to run the check or read the worktree.
func Run(ctx context.Context, s Spec) (Outcome, error) {
	before, err := porcelain(ctx, s.Dir)
	if err != nil {
		return Outcome{}, fmt.Errorf("git status in %s before the check: %w", s.Dir, err)
	}
	if err := os.MkdirAll(filepath.Dir(s.Log), 0o700); err != nil {
		return Outcome{}, fmt.Errorf("creating the directory for %s: %w", s.Log, err)
	}
	log, err := os.OpenFile(s.Log, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return Outcome{}, fmt.Errorf("opening the check's log %s: %w", s.Log, err)
	}
	defer log.Close()

	cmd := exec.Command("sh", "-c", s.Command)
	cmd.Dir = s.Dir
	cmd.Stdout, cmd.Stderr = log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Env = checkEnv()
	// cmd.Stdin stays nil, so the check reads /dev/null: it runs with no person at it.

	start := time.Now()
	if err := cmd.Start(); err != nil {
		return Outcome{}, fmt.Errorf("starting the check: %w", err)
	}
	if s.Started != nil {
		s.Started(harness.ProcOf(cmd.Process.Pid))
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	grace := s.grace()
	timedOut := false
	timer := time.NewTimer(s.Timeout)
	defer timer.Stop()
	select {
	case <-done: //nolint:errcheck // the exit status is read from cmd.ProcessState
	case <-timer.C:
		timedOut = true
		harness.Stop(cmd.Process, done, grace)
	case <-ctx.Done():
		harness.Stop(cmd.Process, done, grace)
		return Outcome{}, ctx.Err()
	}

	out := Outcome{TimedOut: timedOut, Duration: time.Since(start)}
	ps := cmd.ProcessState
	if ws, ok := ps.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		out.Exit = -1
		out.Signal = ws.Signal().String()
	} else {
		out.Exit = ps.ExitCode()
	}

	after, err := porcelain(ctx, s.Dir)
	if err != nil {
		return Outcome{}, fmt.Errorf("git status in %s after the check: %w", s.Dir, err)
	}
	out.Changes = diffLines(before, after)
	return out, nil
}

// checkEnv is the process environment for a check: a check is not a worker,
// so KINGPIN_RUN and KINGPIN_ROLE are removed.
func checkEnv() []string {
	env := os.Environ()
	out := make([]string, 0, len(env))
	for _, kv := range env {
		key, _, _ := strings.Cut(kv, "=")
		if key == "KINGPIN_RUN" || key == "KINGPIN_ROLE" {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// porcelain returns the lines of git status --porcelain in dir, untrimmed.
func porcelain(ctx context.Context, dir string) ([]string, error) {
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "status", "--porcelain")
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	cmd.Env = append(cmd.Environ(), "GIT_TERMINAL_PROMPT=0")
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("git status: %w: %s", err, strings.TrimSpace(errb.String()))
	}
	lines := make([]string, 0)
	for _, line := range strings.Split(out.String(), "\n") {
		if line != "" {
			lines = append(lines, line)
		}
	}
	return lines, nil
}

// diffLines returns the lines only in after, then those only in before, each
// in its list's order.
func diffLines(before, after []string) []string {
	inBefore := make(map[string]bool, len(before))
	for _, line := range before {
		inBefore[line] = true
	}
	inAfter := make(map[string]bool, len(after))
	for _, line := range after {
		inAfter[line] = true
	}
	var changes []string
	for _, line := range after {
		if !inBefore[line] {
			changes = append(changes, line)
		}
	}
	for _, line := range before {
		if !inAfter[line] {
			changes = append(changes, line)
		}
	}
	return changes
}

// The end of a log that goes into a prompt and an event, whose log can be one
// line of many megabytes.
const (
	TailLines = 100
	TailChars = 20000
)

// Tail returns the end of the log at path: at most its last TailLines lines,
// or its last TailChars runes when that is less, made printable. cut reports
// whether anything was left out.
func Tail(path string) (text string, cut bool, err error) {
	f, err := os.Open(path)
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", false, err
	}
	size := info.Size()
	start := int64(0)
	if size > int64(4*TailChars) {
		start = size - int64(4*TailChars)
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return "", false, err
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return "", false, err
	}
	if start > 0 {
		cut = true
		drop := 0
		for drop < len(b) && drop < 3 && b[drop]&0xC0 == 0x80 {
			drop++
		}
		b = b[drop:]
	}
	s := strings.ToValidUTF8(string(b), "\uFFFD")
	s = strings.TrimSuffix(s, "\n")
	lines := strings.Split(s, "\n")
	if len(lines) > TailLines {
		lines = lines[len(lines)-TailLines:]
		cut = true
	}
	s = strings.Join(lines, "\n")
	runes := []rune(s)
	if len(runes) > TailChars {
		s = string(runes[len(runes)-TailChars:])
		cut = true
	}
	return printable.Text(s, ' '), cut, nil
}
