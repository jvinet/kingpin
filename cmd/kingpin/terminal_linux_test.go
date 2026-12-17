package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"charm.land/bubbles/v2/spinner"
	"github.com/charmbracelet/x/ansi"

	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/run"
)

// terminal is kingpin, run as a process of its own on a pseudo-terminal.
type terminal struct {
	cmd    *exec.Cmd
	master *os.File
	mu     sync.Mutex
	out    bytes.Buffer
	read   chan struct{} // closed once everything it printed is in out
}

func ioctl(f *os.File, req uintptr, arg unsafe.Pointer) error {
	rc, err := f.SyscallConn()
	if err != nil {
		return err
	}
	var errno syscall.Errno
	if err := rc.Control(func(fd uintptr) {
		_, _, errno = syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(arg))
	}); err != nil {
		return err
	}
	if errno != 0 {
		return errno
	}
	return nil
}

func onTerminal(t *testing.T, args ...string) *terminal {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	var unlock int32
	if err := ioctl(master, syscall.TIOCSPTLCK, unsafe.Pointer(&unlock)); err != nil {
		master.Close()
		t.Fatalf("unlock pty: %v", err)
	}
	var n int32
	if err := ioctl(master, syscall.TIOCGPTN, unsafe.Pointer(&n)); err != nil {
		master.Close()
		t.Fatalf("pty number: %v", err)
	}
	size := [4]uint16{40, 120, 0, 0}
	if err := ioctl(master, syscall.TIOCSWINSZ, unsafe.Pointer(&size)); err != nil {
		master.Close()
		t.Fatalf("pty size: %v", err)
	}
	tty, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		master.Close()
		t.Fatalf("open pty slave: %v", err)
	}
	self, err := os.Executable()
	if err != nil {
		tty.Close()
		master.Close()
		t.Fatal(err)
	}
	k := &terminal{master: master, read: make(chan struct{})}
	k.cmd = exec.Command(self, args...)
	k.cmd.Args[0] = "kingpin"
	k.cmd.Env = append(os.Environ(), "TERM=xterm-256color")
	k.cmd.Stdin, k.cmd.Stdout, k.cmd.Stderr = tty, tty, tty
	k.cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := k.cmd.Start(); err != nil {
		tty.Close()
		master.Close()
		t.Fatal(err)
	}
	tty.Close()
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := master.Read(buf)
			if n > 0 {
				k.mu.Lock()
				k.out.Write(buf[:n])
				k.mu.Unlock()
			}
			if err != nil {
				close(k.read)
				return
			}
		}
	}()
	t.Cleanup(func() {
		if k.cmd.ProcessState == nil {
			_ = k.cmd.Process.Signal(syscall.SIGTERM)
			done := make(chan struct{})
			go func() {
				_ = k.cmd.Wait()
				close(done)
			}()
			select {
			case <-done:
			case <-time.After(30 * time.Second):
				_ = syscall.Kill(-k.cmd.Process.Pid, syscall.SIGKILL)
				<-done
			}
		}
		_ = master.Close()
	})
	return k
}

func (k *terminal) printed() string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.out.String()
}

// waitFor polls cond every 10ms, and fails after 60s with what kingpin printed.
func waitFor(t *testing.T, k *terminal, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for {
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: kingpin printed:\n%s", what, k.printed())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// leave types ":q\r" and returns the exit code and report from exited.
func (k *terminal) leave(t *testing.T) (int, string) {
	t.Helper()
	if _, err := k.master.Write([]byte(":q\r")); err != nil {
		t.Fatalf("write :q: %v", err)
	}
	return k.exited(t)
}

// exited waits for everything kingpin printed and for its process, and returns
// the exit code and what it printed after the last alternate screen leave,
// where the report follows.
func (k *terminal) exited(t *testing.T) (int, string) {
	t.Helper()
	select {
	case <-k.read:
	case <-time.After(60 * time.Second):
		t.Fatalf("kingpin did not exit: printed:\n%s", k.printed())
	}
	err := k.cmd.Wait()
	code := 0
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		} else {
			t.Fatalf("wait: %v: printed:\n%s", err, k.printed())
		}
	}
	out := k.printed()
	if i := strings.LastIndex(out, "\x1b[?1049l"); i >= 0 {
		out = out[i+len("\x1b[?1049l"):]
	}
	return code, out
}

// The view runs on a real pseudo-terminal: ship's slow clarify turn is stopped
// by Ctrl-C, and a second Ctrl-C leaves the run; resume ends ready and reports
// the colleagues line.
func TestTheViewOnATerminal(t *testing.T) {
	e := newEnv(t)
	writeConfig(t, fmt.Sprintf("notify: [%q, hook, kingpin]\ncolleagues:\n  bots: [review-bot]\n", filepath.Join(e.bin, "notify")))
	writeDiscussion(t, nil, nil, []map[string]any{botDiscussionComment(t)}, nil)
	issue := filepath.Join(t.TempDir(), "issue.md")
	if err := os.WriteFile(issue, []byte("Add the feature\n\nThe repository needs feature.txt.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_SLOW", "clarify")

	k := onTerminal(t, "ship", "--file", issue, "--lead", "claude:opus:high", "--reviewer", "claude:sonnet", "--checks-settle", "5s")
	waitFor(t, k, "ship's slow clarify turn", func() bool {
		b, err := os.ReadFile(filepath.Join(e.fakes, "claude.log"))
		return err == nil && strings.Contains(string(b), "lead") && strings.Contains(k.printed(), "\x1b[?1049h")
	})
	dir, st := onlyRun(t)
	waitFor(t, k, "the view shows the lead's turn running", func() bool {
		return strings.ContainsAny(k.printed(), strings.Join(spinner.MiniDot.Frames, ""))
	})
	if _, err := k.master.Write([]byte("\x03")); err != nil {
		t.Fatalf("write Ctrl-C: %v", err)
	}
	waitFor(t, k, "Ctrl-C pauses the lead's turn", func() bool {
		b, err := os.ReadFile(dir.File("events.jsonl"))
		if err != nil {
			return false
		}
		for _, line := range strings.Split(string(b), "\n") {
			var ev harness.Event
			if json.Unmarshal([]byte(line), &ev) == nil && ev.Kind == "paused" {
				return true
			}
		}
		return false
	})
	if _, err := k.master.Write([]byte("\x03")); err != nil {
		t.Fatalf("write second Ctrl-C: %v", err)
	}
	code, shipOut := k.exited(t)
	if code != 1 {
		t.Fatalf("ship exit = %d, want 1:\n%s", code, shipOut)
	}
	if !strings.Contains(shipOut, "kingpin: the run stopped: ") || !strings.Contains(shipOut, "--run "+st.Code) {
		t.Errorf("ship report:\n%s", shipOut)
	}
	countExit := func(want int) {
		t.Helper()
		exits := 0
		for _, line := range notified(t, e) {
			if strings.HasPrefix(line, "hook kingpin exit ") {
				exits++
			}
		}
		if exits != want {
			t.Errorf("exit notifications = %d, want %d:\n%s", exits, want, strings.Join(notified(t, e), "\n"))
		}
	}
	countExit(1)

	k = onTerminal(t, "resume", "--run", st.Code)
	waitFor(t, k, "resume ends", func() bool {
		cur, err := dir.Load()
		return err == nil && cur.Status == run.Ended && strings.Contains(k.printed(), "\x1b[?1049h")
	})
	code, resumeOut := k.leave(t)
	if code != 0 {
		t.Fatalf("resume exit = %d, want 0:\n%s", code, resumeOut)
	}
	st, err := dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	report := ansi.Strip(resumeOut)
	if !regexp.MustCompile(`(?m)^kingpin: ` + regexp.QuoteMeta(st.Reason) + `\r?$`).MatchString(report) {
		t.Errorf("resume report lacks the outcome %q:\n%s", st.Reason, report)
	}
	if !regexp.MustCompile(`(?m)^kingpin: 1 comment from a colleague is unanswered \(read [^)]*\): https://github\.com/o/r/pull/1\r?$`).MatchString(report) {
		t.Errorf("resume report lacks the colleagues line:\n%s", report)
	}
	countExit(2)
}
