package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The test binary doubles as a fake harness: with KINGPIN_FAKE set it does
// not run the tests, it acts out one invocation.
func TestMain(m *testing.M) {
	if mode := os.Getenv("KINGPIN_FAKE"); mode != "" {
		os.Exit(fakeHarness(mode))
	}
	// The fake harness is this binary. Under -race, a process that exits with
	// status 0 first sleeps 1s for the race detector (atexit_sleep_ms), and
	// those sleeps would be most of this package's test time. The fakes
	// inherit the setting; this process read GORACE as it started.
	_ = os.Setenv("GORACE", strings.TrimSpace(os.Getenv("GORACE")+" atexit_sleep_ms=0"))
	os.Exit(m.Run())
}

// fakeStep is one invocation's script: replay a fixture, or start a child and
// wait to be signaled.
type fakeStep struct {
	Fixture string `json:"fixture,omitempty"`
	// Hold: replay the fixture up to its last record, and that one on SIGTERM.
	Hold bool `json:"hold,omitempty"`
	// Child: start a shell-command stand-in in a session of its own, as every
	// harness does, write its PID to KINGPIN_FAKE_DIR/child, and wait.
	Child bool `json:"child,omitempty"`
	// OnTerm: what to do on SIGTERM: "obey" (kill the child, exit 143), "leak"
	// (exit 143 and leave the child), "ignore".
	OnTerm string `json:"on_term,omitempty"`
}

func fakeHarness(mode string) int {
	if mode == "child" {
		time.Sleep(10 * time.Minute)
		return 0
	}
	dir := os.Getenv("KINGPIN_FAKE_DIR")
	stdin, _ := io.ReadAll(os.Stdin)
	logf, _ := os.OpenFile(filepath.Join(dir, "calls.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	n := countLines(filepath.Join(dir, "calls.jsonl"))
	b, _ := json.Marshal(map[string]any{"args": os.Args[1:], "stdin": string(stdin), "env_role": os.Getenv("KINGPIN_ROLE")})
	_, _ = logf.Write(append(b, '\n'))
	_ = logf.Close()

	var steps []fakeStep
	sb, _ := os.ReadFile(filepath.Join(dir, "script.json"))
	_ = json.Unmarshal(sb, &steps)
	if n >= len(steps) {
		fmt.Fprintln(os.Stderr, "fake: no step", n)
		return 2
	}
	step := steps[n]
	if step.Fixture != "" {
		data, _ := os.ReadFile(filepath.Join("testdata", step.Fixture+".jsonl"))
		var meta fixtureMeta
		mb, _ := os.ReadFile(filepath.Join("testdata", step.Fixture+".meta.json"))
		_ = json.Unmarshal(mb, &meta)
		if step.Hold {
			sigs := make(chan os.Signal, 1)
			signal.Notify(sigs, syscall.SIGTERM)
			last := bytes.LastIndexByte(bytes.TrimSuffix(data, []byte("\n")), '\n') + 1
			_, _ = os.Stdout.Write(data[:last])
			<-sigs
			data = data[last:]
		}
		_, _ = os.Stdout.Write(data)
		fmt.Fprint(os.Stderr, meta.Stderr)
		return meta.Exit
	}
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGTERM)
	child := exec.Command(os.Args[0])
	child.Env = append(os.Environ(), "KINGPIN_FAKE=child")
	child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := child.Start(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	_ = os.WriteFile(filepath.Join(dir, "child"), []byte(strconv.Itoa(child.Process.Pid)), 0o600)
	fmt.Println(`{"type":"system","subtype":"init"}`)
	for range sigs {
		switch step.OnTerm {
		case "obey":
			_ = child.Process.Kill()
			_, _ = child.Process.Wait()
			return 143
		case "leak":
			return 143
		}
	}
	return 0
}

func countLines(path string) int {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	return strings.Count(string(b), "\n")
}

type fake struct {
	t   *testing.T
	dir string
}

func newFake(t *testing.T, steps ...fakeStep) *fake {
	t.Helper()
	dir := t.TempDir()
	b, _ := json.Marshal(steps)
	if err := os.WriteFile(filepath.Join(dir, "script.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KINGPIN_FAKE", "run")
	t.Setenv("KINGPIN_FAKE_DIR", dir)
	return &fake{t: t, dir: dir}
}

type fakeCall struct {
	Args    []string `json:"args"`
	Stdin   string   `json:"stdin"`
	EnvRole string   `json:"env_role"`
}

func (f *fake) calls() []fakeCall {
	f.t.Helper()
	b, err := os.ReadFile(filepath.Join(f.dir, "calls.jsonl"))
	if err != nil {
		f.t.Fatal(err)
	}
	var out []fakeCall
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var c fakeCall
		if err := json.Unmarshal([]byte(l), &c); err != nil {
			f.t.Fatal(err)
		}
		out = append(out, c)
	}
	return out
}

func (f *fake) childPID() int {
	f.t.Helper()
	for range 200 {
		b, err := os.ReadFile(filepath.Join(f.dir, "child"))
		if err == nil && len(b) > 0 {
			pid, _ := strconv.Atoi(string(b))
			return pid
		}
		time.Sleep(10 * time.Millisecond)
	}
	f.t.Fatal("the fake harness never started its child")
	return 0
}

func open(t *testing.T, p Profile, id string, established bool, onID func(string)) Session {
	t.Helper()
	s, err := Open(Spec{
		Profile: p, Dir: ".", ID: id, Established: established,
		Env: []string{"KINGPIN_ROLE=lead"}, Binary: os.Args[0], OnID: onID,
		StopGrace: 500 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func processGone(pid int) bool {
	return syscall.Kill(pid, 0) != nil
}

func waitGone(t *testing.T, pid int) {
	t.Helper()
	// A killed child is reaped by init, which can take a moment.
	for range 200 {
		if processGone(pid) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("process %d is still running", pid)
}

func TestTurnSendsPromptOnStdinAndSetsEnv(t *testing.T) {
	f := newFake(t, fakeStep{Fixture: "claude-2.1.337-turn"})
	s := open(t, Profile{Harness: Claude, Model: "haiku"}, "", false, nil)
	res, err := s.Turn(context.Background(), "@not-a-file -- a prompt", TurnIO{})
	if err != nil {
		t.Fatal(err)
	}
	if !s.Established() || !strings.Contains(res.Text, "probe-ok") {
		t.Fatalf("established=%v text=%q", s.Established(), res.Text)
	}
	c := f.calls()[0]
	if c.Stdin != "@not-a-file -- a prompt" || c.EnvRole != "lead" {
		t.Errorf("stdin %q, KINGPIN_ROLE %q", c.Stdin, c.EnvRole)
	}
	if !strings.Contains(strings.Join(c.Args, " "), "--session-id "+s.ID()) {
		t.Errorf("first turn args %v do not fix the session ID %s", c.Args, s.ID())
	}
}

// A resumed turn's cost counts from Spec.SessionCostUSD, the session's figure
// when its last turn finished, as the loop opens it from sessions.json. A
// session that the turn creates has cost nothing before it, whatever the Spec
// says.
func TestTurnCostCountsFromTheSessionsLastTurn(t *testing.T) {
	newFake(t, fakeStep{Fixture: "claude-2.1.337-turn"}, fakeStep{Fixture: "claude-2.1.337-resume"})
	_, first := claudeResultOf(t, "claude-2.1.337-turn")
	_, second := claudeResultOf(t, "claude-2.1.337-resume")
	openAt := func(id string, established bool, spent float64) Session {
		t.Helper()
		s, err := Open(Spec{Profile: Profile{Harness: Claude}, Dir: ".", ID: id, Established: established,
			SessionCostUSD: spent, Binary: os.Args[0], StopGrace: 500 * time.Millisecond})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := openAt("", false, first/2)
	res, err := s.Turn(context.Background(), "p", TurnIO{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Usage.CostUSD != first || res.SessionCostUSD != first {
		t.Errorf("a new session's turn: cost $%g, session $%g; want both $%g", res.Usage.CostUSD, res.SessionCostUSD, first)
	}
	res, err = openAt(s.ID(), true, res.SessionCostUSD).Turn(context.Background(), "p", TurnIO{})
	if err != nil {
		t.Fatal(err)
	}
	if want := second - first; math.Abs(res.Usage.CostUSD-want) > 1e-12 || res.SessionCostUSD != second {
		t.Errorf("the resumed turn: cost $%g, session $%g; want $%g and $%g", res.Usage.CostUSD, res.SessionCostUSD, want, second)
	}
}

// A first claude or maki turn stopped after the harness saved the session leaves
// an ID that --session-id refuses; the next turn resumes it instead.
func TestCreateFallsBackToResume(t *testing.T) {
	for harness, version := range map[string]string{Claude: "2.1.337", Maki: "0.8.2"} {
		t.Run(harness, func(t *testing.T) {
			f := newFake(t, fakeStep{Fixture: harness + "-" + version + "-session-in-use"}, fakeStep{Fixture: harness + "-" + version + "-resume"})
			s := open(t, Profile{Harness: harness}, "11111111-2222-4333-8444-555555555555", false, nil)
			if _, err := s.Turn(context.Background(), "p", TurnIO{}); err != nil {
				t.Fatal(err)
			}
			calls := f.calls()
			if len(calls) != 2 || !strings.Contains(strings.Join(calls[1].Args, " "), "--resume 11111111-2222-4333-8444-555555555555") {
				t.Fatalf("calls %+v", calls)
			}
		})
	}
}

// Once a turn has finished, an unknown session is an error, never a new
// empty conversation.
func TestEstablishedResumeNeverFallsBack(t *testing.T) {
	f := newFake(t, fakeStep{Fixture: "hax-0.7.0-unknown-session"}, fakeStep{Fixture: "hax-0.7.0-turn"})
	s := open(t, Profile{Harness: Hax}, "0636b404-7cff-48ab-8a1b-798a3789dc37", true, nil)
	_, err := s.Turn(context.Background(), "p", TurnIO{})
	if !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("want ErrSessionNotFound, got %v", err)
	}
	if n := len(f.calls()); n != 1 {
		t.Fatalf("%d invocations; an established session must not be replaced", n)
	}
}

// A hax ID from a turn that was stopped before hax saved the session: the next
// turn starts a new session and reports the new ID.
func TestHaxUnsavedSessionStartsAfresh(t *testing.T) {
	f := newFake(t, fakeStep{Fixture: "hax-0.7.0-unknown-session"}, fakeStep{Fixture: "hax-0.7.0-turn"})
	var ids []string
	s := open(t, Profile{Harness: Hax}, "0636b404-7cff-48ab-8a1b-798a3789dc37", false, func(id string) { ids = append(ids, id) })
	if _, err := s.Turn(context.Background(), "p", TurnIO{}); err != nil {
		t.Fatal(err)
	}
	calls := f.calls()
	if len(calls) != 2 || strings.Contains(strings.Join(calls[1].Args, " "), "--resume") {
		t.Fatalf("calls %+v", calls)
	}
	if s.ID() != "f3b1bcf1-0650-4a5a-8a04-de2b58478009" || ids[len(ids)-1] != s.ID() {
		t.Fatalf("id %q, reported %v", s.ID(), ids)
	}
}

// Stopping a turn: SIGTERM to the harness, then whatever it left running is
// killed. Each case must leave no process behind.
func TestStopLeavesNoProcessBehind(t *testing.T) {
	for _, onTerm := range []string{"obey", "leak", "ignore"} {
		t.Run(onTerm, func(t *testing.T) {
			f := newFake(t, fakeStep{Child: true, OnTerm: onTerm})
			s := open(t, Profile{Harness: Claude}, "", false, nil)
			ctx, cancel := context.WithCancel(context.Background())
			var started Proc
			done := make(chan error, 1)
			go func() {
				_, err := s.Turn(ctx, "p", TurnIO{Started: func(p Proc) { started = p }})
				done <- err
			}()
			child := f.childPID()
			if processGone(child) {
				t.Fatal("child not running before the stop")
			}
			t0 := time.Now()
			cancel()
			var err error
			select {
			case err = <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("Turn did not return after the stop")
			}
			if !errors.Is(err, context.Canceled) {
				t.Errorf("Turn returned %v, want context.Canceled", err)
			}
			waitGone(t, child)
			if Alive(started) {
				t.Errorf("the harness process %d is still alive", started.PID)
			}
			if onTerm == "ignore" && time.Since(t0) < 400*time.Millisecond {
				t.Errorf("a harness that ignores SIGTERM was killed after %v, before its grace", time.Since(t0))
			}
		})
	}
}

// maki tries a failed model call again without limit. A turn that does nothing
// else is stopped, with SIGTERM so that maki saves it, and fails with the calls'
// error, not with the stop.
func TestAnOutageEndsAMakiTurn(t *testing.T) {
	was := makiOutage
	makiOutage = 0 // the second failure in a row
	t.Cleanup(func() { makiOutage = was })
	newFake(t, fakeStep{Fixture: "maki-0.8.2-outage", Hold: true})
	s := open(t, Profile{Harness: Maki}, "", false, nil)
	// Only a turn that is not stopped runs until this.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_, err := s.Turn(ctx, "p", TurnIO{})
	var te *TurnError
	if !errors.As(err, &te) {
		t.Fatalf("Turn returned %v, want a *TurnError", err)
	}
	if !strings.Contains(te.Reason, "Server error (500)") || te.Exit != 143 {
		t.Errorf("reason %q, exit %d; want the calls' error, and maki's exit after SIGTERM", te.Reason, te.Exit)
	}
	if s.Established() {
		t.Error("a turn that did not finish established its session")
	}
}

func TestStopProcLeavesAnotherProcessAlone(t *testing.T) {
	cmd := exec.Command("sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	// One reaper, so a killed process does not linger as a zombie that looks
	// alive.
	reaped := make(chan struct{})
	go func() { _ = cmd.Wait(); close(reaped) }()
	defer func() { _ = cmd.Process.Kill(); <-reaped }()
	stale := Proc{PID: cmd.Process.Pid, Start: "not-its-start-time"}
	if Alive(stale) {
		t.Fatal("a PID with another start time counts as alive")
	}
	if err := StopProc(stale, time.Second); err != nil {
		t.Fatal(err)
	}
	if processGone(cmd.Process.Pid) {
		t.Fatal("StopProc signaled a process whose start time differs from the record")
	}
	live := Proc{PID: cmd.Process.Pid, Start: procStart(cmd.Process.Pid)}
	if err := StopProc(live, time.Second); err != nil {
		t.Fatal(err)
	}
	waitGone(t, cmd.Process.Pid)
}

func TestProcOfRecordsTheStart(t *testing.T) {
	p := ProcOf(os.Getpid())
	if p.Start == "" {
		t.Fatal("ProcOf(self).Start is empty")
	}
	if !Alive(p) {
		t.Errorf("Alive(ProcOf(self)) = false, want true: %+v", p)
	}
	b, err := os.ReadFile("/proc/sys/kernel/pid_max")
	if err != nil {
		t.Fatalf("reading pid_max: %v", err)
	}
	maxPID, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatalf("pid_max %q: %v", b, err)
	}
	if gone := ProcOf(maxPID + 1000); gone.Start != "" {
		t.Errorf("ProcOf(pid above pid_max) = %+v, want empty Start", gone)
	}
}
