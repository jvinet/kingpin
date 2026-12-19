package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jvinet/kingpin/internal/flow"
	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/run"
)

// leftoverCheck starts a sleep whose parent shell exits at once, so it is no
// longer the test's child and init reaps it, as a check a dead loop left is not
// kingpin's child either. It is killed at cleanup if still alive.
func leftoverCheck(t *testing.T) harness.Proc {
	t.Helper()
	out, err := exec.Command("sh", "-c", "sleep 1000 >/dev/null 2>&1 & echo $!").Output()
	if err != nil {
		t.Fatalf("starting a leftover check: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatalf("leftover check pid %q: %v", out, err)
	}
	p := harness.ProcOf(pid)
	if p.Start == "" {
		t.Fatalf("no start token for pid %d", pid)
	}
	t.Cleanup(func() {
		if harness.Alive(p) {
			_ = syscall.Kill(p.PID, syscall.SIGKILL)
		}
	})
	return p
}

// waitNotAlive waits until p is gone: a killed process is reaped by init, which
// can take a moment.
func waitNotAlive(t *testing.T, p harness.Proc) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for harness.Alive(p) {
		if time.Now().After(deadline) {
			t.Fatalf("process %d is still alive", p.PID)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func stoppedCheckRun(t *testing.T) (*run.Dir, *env) {
	t.Helper()
	e := newEnv(t)
	dir, err := run.Create(run.Root(), "r-check")
	if err != nil {
		t.Fatal(err)
	}
	wt := filepath.Join(t.TempDir(), "gone")
	if err := dir.Save(&run.State{ID: "r-check", Status: run.Stopped, Worktree: wt, Step: flow.StepChecks, Round: 1}); err != nil {
		t.Fatal(err)
	}
	return dir, e
}

func TestCancelStopsTheCheckADeadLoopLeft(t *testing.T) {
	dir, _ := stoppedCheckRun(t)
	p := leftoverCheck(t)
	if err := dir.SetCheckProc(&p); err != nil {
		t.Fatal(err)
	}
	code, out := kingpin(t, "cancel", "--run", "r-check")
	if code != 0 {
		t.Fatalf("cancel: exit %d:\n%s", code, out)
	}
	if strings.Contains(out, "kingpin cancel:") {
		t.Errorf("cancel warned:\n%s", out)
	}
	waitNotAlive(t, p)
	if q, err := dir.CheckProc(); err != nil || q != nil {
		t.Errorf("CheckProc after cancel = %+v, %v; want nil, nil", q, err)
	}
}

func TestCancelWarnsWhenTheCheckRecordCannotBeRead(t *testing.T) {
	dir, _ := stoppedCheckRun(t)
	running := dir.File("checks", "running.json")
	if err := os.MkdirAll(running, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(running, "keep"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out := kingpin(t, "cancel", "--run", "r-check")
	if code != 0 {
		t.Fatalf("cancel: exit %d:\n%s", code, out)
	}
	if want := "kingpin cancel: reading " + running; !strings.Contains(out, want) {
		t.Errorf("cancel output lacks %q:\n%s", want, out)
	}
	if st, err := dir.Load(); err != nil || st.Status != run.Ended {
		t.Errorf("run after cancel: %+v, %v; want ended", st, err)
	}
}

func TestCancelWarnsWhenTheCheckRecordCannotBeRemoved(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir, _ := stoppedCheckRun(t)
	p := leftoverCheck(t)
	if err := dir.SetCheckProc(&p); err != nil {
		t.Fatal(err)
	}
	checks := dir.File("checks")
	if err := os.Chmod(checks, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(checks, 0o700) })
	code, out := kingpin(t, "cancel", "--run", "r-check")
	if code != 0 {
		t.Fatalf("cancel: exit %d:\n%s", code, out)
	}
	waitNotAlive(t, p)
	want := "kingpin cancel: the .kingpin.yaml check (pid " + strconv.Itoa(p.PID) + ") that a loop which died left running is no longer running, but its record cannot be removed: "
	if !strings.Contains(out, want) {
		t.Errorf("cancel output lacks %q:\n%s", want, out)
	}
}
