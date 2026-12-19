package checkrun

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jvinet/kingpin/internal/harness"
)

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// repo makes a temp git repository with one committed file, a.txt, and
// isolates git from the user's configuration.
func repo(t *testing.T) string {
	t.Helper()
	for k, v := range map[string]string{
		"GIT_CONFIG_GLOBAL":   "/dev/null",
		"GIT_CONFIG_NOSYSTEM": "1",
		"GIT_AUTHOR_NAME":     "t",
		"GIT_AUTHOR_EMAIL":    "t@example.com",
		"GIT_COMMITTER_NAME":  "t",
		"GIT_COMMITTER_EMAIL": "t@example.com",
	} {
		t.Setenv(k, v)
	}
	dir := t.TempDir()
	run(t, dir, "init", "--quiet", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "add", "a.txt")
	run(t, dir, "commit", "--quiet", "-m", "init")
	return dir
}

func TestRunPassesOnExitZero(t *testing.T) {
	dir := repo(t)
	logPath := filepath.Join(t.TempDir(), "check.log")
	var started []harness.Proc
	out, err := Run(context.Background(), Spec{
		Command: "echo out; echo err >&2",
		Dir:     dir,
		Timeout: time.Minute,
		Log:     logPath,
		Started: func(p harness.Proc) { started = append(started, p) },
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !out.Passed() || out.Exit != 0 {
		t.Errorf("Outcome = %+v, want passed with exit 0", out)
	}
	if got := out.Result(time.Minute); got != "pass" {
		t.Errorf("Result = %q, want pass", got)
	}
	if out.Duration <= 0 {
		t.Errorf("Duration = %v, want > 0", out.Duration)
	}
	b, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "out\nerr\n" {
		t.Errorf("log = %q, want %q", b, "out\nerr\n")
	}
	if len(started) != 1 || started[0].PID <= 0 {
		t.Errorf("Started called with %+v, want once with PID > 0", started)
	}
}

func TestRunFailsOnExitTwo(t *testing.T) {
	dir := repo(t)
	logPath := filepath.Join(t.TempDir(), "check.log")
	out, err := Run(context.Background(), Spec{
		Command: "echo boom; exit 2",
		Dir:     dir,
		Timeout: time.Minute,
		Log:     logPath,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.Exit != 2 || out.Passed() {
		t.Errorf("Outcome = %+v, want exit 2 and not passed", out)
	}
	if got := out.Result(time.Minute); got != "exit 2" {
		t.Errorf("Result = %q, want exit 2", got)
	}
	b, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "boom\n" {
		t.Errorf("log = %q, want %q", b, "boom\n")
	}
}

func TestRunFailsOnASignal(t *testing.T) {
	dir := repo(t)
	logPath := filepath.Join(t.TempDir(), "check.log")
	out, err := Run(context.Background(), Spec{
		Command: "kill -KILL $$",
		Dir:     dir,
		Timeout: time.Minute,
		Log:     logPath,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.Exit != -1 || out.Signal != "killed" || out.Passed() {
		t.Errorf("Outcome = %+v, want exit -1, signal killed, not passed", out)
	}
	if got := out.Result(time.Minute); got != "killed by signal killed" {
		t.Errorf("Result = %q, want killed by signal killed", got)
	}
}

func TestRunTimesOut(t *testing.T) {
	dir := repo(t)
	logPath := filepath.Join(t.TempDir(), "check.log")
	var started harness.Proc
	out, err := Run(context.Background(), Spec{
		Command: "sleep 1000",
		Dir:     dir,
		Timeout: 100 * time.Millisecond,
		Log:     logPath,
		Grace:   5 * time.Second,
		Started: func(p harness.Proc) { started = p },
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !out.TimedOut || out.Passed() {
		t.Errorf("Outcome = %+v, want timed out and not passed", out)
	}
	if out.Duration < 100*time.Millisecond {
		t.Errorf("Duration = %v, want >= 100ms", out.Duration)
	}
	if got := out.Result(100 * time.Millisecond); got != "timed out after 100ms" {
		t.Errorf("Result = %q, want timed out after 100ms", got)
	}
	if started.PID <= 0 {
		t.Fatalf("Started was not called with a PID: %+v", started)
	}
	waitGone(t, started.PID)
}

func TestACanceledCheckLeavesNoProcess(t *testing.T) {
	dir := repo(t)
	logPath := filepath.Join(t.TempDir(), "check.log")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	type result struct {
		out Outcome
		err error
	}
	results := make(chan result, 1)
	startedCh := make(chan harness.Proc, 1)
	go func() {
		out, err := Run(ctx, Spec{
			Command: "setsid sleep 1000 & echo started $!; wait",
			Dir:     dir,
			Timeout: time.Hour,
			Log:     logPath,
			Grace:   5 * time.Second,
			Started: func(p harness.Proc) { startedCh <- p },
		})
		results <- result{out, err}
	}()

	started := <-startedCh
	if started.PID <= 0 {
		t.Fatalf("Started = %+v, want PID > 0", started)
	}
	checkSession, err := statField(started.PID, 6)
	if err != nil {
		t.Fatalf("reading the check's session: %v", err)
	}

	deadline := time.Now().Add(10 * time.Second)
	var pid int
	for {
		b, _ := os.ReadFile(logPath)
		for _, line := range strings.Split(string(b), "\n") {
			if rest, ok := strings.CutPrefix(line, "started "); ok {
				if v, err := strconv.Atoi(strings.TrimSpace(rest)); err == nil {
					pid = v
				}
			}
		}
		if pid > 0 {
			if session, err := statField(pid, 6); err == nil && session != checkSession {
				break
			}
		}
		if time.Now().After(deadline) {
			if pid == 0 {
				t.Fatal("log never showed a line started <pid>")
			}
			session, err := statField(pid, 6)
			t.Fatalf("sleep pid %d has session %q, %v; check has session %q: want a different session", pid, session, err, checkSession)
		}
		time.Sleep(10 * time.Millisecond)
	}

	cancel()
	res := <-results
	if !errors.Is(res.err, context.Canceled) {
		t.Errorf("Run error = %v, want context.Canceled", res.err)
	}
	if !reflect.DeepEqual(res.out, Outcome{}) {
		t.Errorf("Outcome = %+v, want the zero Outcome", res.out)
	}
	waitGone(t, pid)
	waitGone(t, started.PID)
}

func TestACheckThatChangesTheWorktreeFails(t *testing.T) {
	t.Run("tracked", func(t *testing.T) {
		dir := repo(t)
		logPath := filepath.Join(t.TempDir(), "check.log")
		out, err := Run(context.Background(), Spec{
			Command: "echo x >> a.txt",
			Dir:     dir,
			Timeout: time.Minute,
			Log:     logPath,
		})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if out.Exit != 0 || out.Passed() {
			t.Errorf("Outcome = %+v, want exit 0 and not passed", out)
		}
		if !reflect.DeepEqual(out.Changes, []string{" M a.txt"}) {
			t.Errorf("Changes = %q, want %q", out.Changes, []string{" M a.txt"})
		}
		if got := out.Result(time.Minute); got != "changed the worktree" {
			t.Errorf("Result = %q, want changed the worktree", got)
		}
		b, err := os.ReadFile(filepath.Join(dir, "a.txt"))
		if err != nil {
			t.Fatal(err)
		}
		if string(b) != "a\nx\n" {
			t.Errorf("a.txt = %q, want %q", b, "a\nx\n")
		}
	})
	t.Run("untracked", func(t *testing.T) {
		dir := repo(t)
		logPath := filepath.Join(t.TempDir(), "check.log")
		out, err := Run(context.Background(), Spec{
			Command: "touch new.txt",
			Dir:     dir,
			Timeout: time.Minute,
			Log:     logPath,
		})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if out.Passed() {
			t.Errorf("Outcome = %+v, want not passed", out)
		}
		if !reflect.DeepEqual(out.Changes, []string{"?? new.txt"}) {
			t.Errorf("Changes = %q, want %q", out.Changes, []string{"?? new.txt"})
		}
	})
	t.Run("already dirty", func(t *testing.T) {
		dir := repo(t)
		if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a\nb\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		logPath := filepath.Join(t.TempDir(), "check.log")
		out, err := Run(context.Background(), Spec{
			Command: "true",
			Dir:     dir,
			Timeout: time.Minute,
			Log:     logPath,
		})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if len(out.Changes) != 0 || !out.Passed() {
			t.Errorf("Outcome = %+v, want no changes and passed", out)
		}
	})
	t.Run("undone", func(t *testing.T) {
		dir := repo(t)
		if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a\nb\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		logPath := filepath.Join(t.TempDir(), "check.log")
		out, err := Run(context.Background(), Spec{
			Command: "git checkout -- a.txt",
			Dir:     dir,
			Timeout: time.Minute,
			Log:     logPath,
		})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if out.Passed() {
			t.Errorf("Outcome = %+v, want not passed", out)
		}
		if !reflect.DeepEqual(out.Changes, []string{" M a.txt"}) {
			t.Errorf("Changes = %q, want %q", out.Changes, []string{" M a.txt"})
		}
		if got := out.Result(time.Minute); got != "changed the worktree" {
			t.Errorf("Result = %q, want changed the worktree", got)
		}
	})
}

func TestRunNeedsAGitWorktree(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "check.log")
	_, err := Run(context.Background(), Spec{
		Command: "touch ran",
		Dir:     dir,
		Timeout: time.Minute,
		Log:     logPath,
	})
	if err == nil || !strings.Contains(err.Error(), "git status") {
		t.Fatalf("Run error = %v, want an error containing git status", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "ran")); !os.IsNotExist(err) {
		t.Errorf("the check ran despite the git status error: stat ran = %v", err)
	}
}

func TestTheCheckDoesNotSeeKingpinsWorkerVariables(t *testing.T) {
	dir := repo(t)
	t.Setenv("KINGPIN_RUN", "R1")
	t.Setenv("KINGPIN_ROLE", "lead")
	t.Setenv("CHECKRUN_KEEP", "yes")
	logPath := filepath.Join(t.TempDir(), "check.log")
	if _, err := Run(context.Background(), Spec{
		Command: "env",
		Dir:     dir,
		Timeout: time.Minute,
		Log:     logPath,
	}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	b, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	kept := false
	for _, line := range strings.Split(string(b), "\n") {
		if line == "CHECKRUN_KEEP=yes" {
			kept = true
		}
		if strings.HasPrefix(line, "KINGPIN_RUN=") || strings.HasPrefix(line, "KINGPIN_ROLE=") {
			t.Errorf("check saw worker variable: %q", line)
		}
	}
	if !kept {
		t.Error("check did not see CHECKRUN_KEEP=yes")
	}
}

func TestTail(t *testing.T) {
	lines := func(from, to int) string {
		var b strings.Builder
		for i := from; i <= to; i++ {
			fmt.Fprintf(&b, "line %d\n", i)
		}
		return b.String()
	}
	for _, c := range []struct {
		name    string
		data    string
		missing bool
		check   func(t *testing.T, text string, cut bool)
	}{
		{
			name: "150 lines",
			data: lines(1, 150),
			check: func(t *testing.T, text string, cut bool) {
				if !cut {
					t.Error("cut = false, want true")
				}
				if !strings.HasPrefix(text, "line 51\n") {
					t.Errorf("text does not start with line 51: %q", firstLine(text))
				}
				if !strings.HasSuffix(text, "line 150") {
					t.Errorf("text does not end with line 150: %q", lastLine(text))
				}
			},
		},
		{
			name: "10 lines",
			data: lines(1, 10),
			check: func(t *testing.T, text string, cut bool) {
				want := strings.TrimSuffix(lines(1, 10), "\n")
				if text != want || cut {
					t.Errorf("Tail = %q, %v; want %q, false", text, cut, want)
				}
			},
		},
		{
			name: "long ASCII line",
			data: strings.Repeat("a", 1_000_000) + "END",
			check: func(t *testing.T, text string, cut bool) {
				if utf8.RuneCountInString(text) != TailChars {
					t.Errorf("text has %d runes, want %d", utf8.RuneCountInString(text), TailChars)
				}
				if !strings.HasSuffix(text, "END") || !cut {
					t.Errorf("Tail ends in %q with cut %v; want END and true", text[len(text)-3:], cut)
				}
			},
		},
		{
			name: "euro line",
			data: strings.Repeat("€", 1_000_000),
			check: func(t *testing.T, text string, cut bool) {
				runes := []rune(text)
				if len(runes) != TailChars {
					t.Errorf("text has %d runes, want %d", len(runes), TailChars)
				}
				for i, r := range runes {
					if r != '€' {
						t.Fatalf("rune %d = %q, want €", i, r)
					}
				}
				if !cut {
					t.Error("cut = false, want true")
				}
			},
		},
		{
			name: "continuation bytes before invalid bytes",
			data: "x\x80abc" + strings.Repeat("\x80", 79_996),
			check: func(t *testing.T, text string, cut bool) {
				want := "abc\uFFFD"
				if text != want || !cut {
					t.Errorf("Tail = %q, %v; want %q, true", text, cut, want)
				}
			},
		},
		{
			name: "escapes and tab",
			data: "\x1b[31mred\x1b[0m\tx\n",
			check: func(t *testing.T, text string, cut bool) {
				want := "\u241b[31mred\u241b[0m x"
				if text != want || cut {
					t.Errorf("Tail = %q, %v; want %q, false", text, cut, want)
				}
			},
		},
		{
			name: "empty",
			data: "",
			check: func(t *testing.T, text string, cut bool) {
				if text != "" || cut {
					t.Errorf("Tail = %q, %v; want \"\", false", text, cut)
				}
			},
		},
		{
			name:    "missing",
			missing: true,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "log")
			if !c.missing {
				if err := os.WriteFile(path, []byte(c.data), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			text, cut, err := Tail(path)
			if c.missing {
				if err == nil {
					t.Fatalf("Tail(%s) returned nil error", path)
				}
				return
			}
			if err != nil {
				t.Fatalf("Tail: %v", err)
			}
			c.check(t, text, cut)
		})
	}
}

func TestOutcomeResult(t *testing.T) {
	timeout := 20 * time.Minute
	for _, c := range []struct {
		name   string
		out    Outcome
		want   string
		passed bool
	}{
		{"timeout wins", Outcome{Exit: -1, Signal: "terminated", TimedOut: true}, "timed out after 20m0s", false},
		{"signal", Outcome{Exit: -1, Signal: "terminated"}, "killed by signal terminated", false},
		{"exit 3", Outcome{Exit: 3}, "exit 3", false},
		{"changed worktree", Outcome{Exit: 0, Changes: []string{"?? new.txt"}}, "changed the worktree", false},
		{"pass", Outcome{Exit: 0}, "pass", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := c.out.Result(timeout); got != c.want {
				t.Errorf("Result = %q, want %q", got, c.want)
			}
			if got := c.out.Passed(); got != c.passed {
				t.Errorf("Passed = %v, want %v", got, c.passed)
			}
		})
	}
}

// statField returns field n of /proc/<pid>/stat, counting from 1 and counting
// the fields after the last ')' the same way harness's parseStat does.
func statField(pid, field int) (string, error) {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return "", err
	}
	i := bytes.LastIndexByte(b, ')')
	if i < 0 {
		return "", fmt.Errorf("/proc/%d/stat has no ')': %q", pid, b)
	}
	f := bytes.Fields(b[i+1:])
	idx := field - 3
	if idx < 0 || idx >= len(f) {
		return "", fmt.Errorf("/proc/%d/stat has %d fields after ')', want field %d", pid, len(f)+2, field)
	}
	return string(f[idx]), nil
}

// gone reports whether pid is missing or a zombie.
func gone(pid int) bool {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return os.IsNotExist(err)
	}
	i := bytes.LastIndexByte(b, ')')
	if i < 0 {
		return false
	}
	f := bytes.Fields(b[i+1:])
	return len(f) > 0 && string(f[0]) == "Z"
}

func waitGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if gone(pid) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("process %d is still running", pid)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

func lastLine(s string) string {
	lines := strings.Split(s, "\n")
	return lines[len(lines)-1]
}

func TestRunFailsWhenTheLogCannotBeMade(t *testing.T) {
	t.Run("parent is a file", func(t *testing.T) {
		dir := repo(t)
		parent := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(parent, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := Run(context.Background(), Spec{
			Command: "touch ran",
			Dir:     dir,
			Timeout: time.Minute,
			Log:     filepath.Join(parent, "x.log"),
		})
		if err == nil || !strings.Contains(err.Error(), "creating the directory for") {
			t.Fatalf("Run error = %v, want an error containing creating the directory for", err)
		}
		if _, err := os.Stat(filepath.Join(dir, "ran")); !os.IsNotExist(err) {
			t.Errorf("the check ran despite the log error: stat ran = %v", err)
		}
	})
	t.Run("log is a directory", func(t *testing.T) {
		dir := repo(t)
		logPath := filepath.Join(t.TempDir(), "check.log")
		if err := os.Mkdir(logPath, 0o700); err != nil {
			t.Fatal(err)
		}
		_, err := Run(context.Background(), Spec{
			Command: "touch ran",
			Dir:     dir,
			Timeout: time.Minute,
			Log:     logPath,
		})
		if err == nil || !strings.Contains(err.Error(), "opening the check's log") {
			t.Fatalf("Run error = %v, want an error containing opening the check's log", err)
		}
		if _, err := os.Stat(filepath.Join(dir, "ran")); !os.IsNotExist(err) {
			t.Errorf("the check ran despite the log error: stat ran = %v", err)
		}
	})
}

func TestRunFailsWhenGitStatusFailsAfterTheCheck(t *testing.T) {
	dir := repo(t)
	logPath := filepath.Join(t.TempDir(), "check.log")
	_, err := Run(context.Background(), Spec{
		Command: "rm -rf .git",
		Dir:     dir,
		Timeout: time.Minute,
		Log:     logPath,
	})
	if err == nil || !strings.Contains(err.Error(), "git status in ") || !strings.Contains(err.Error(), " after the check") {
		t.Fatalf("Run error = %v, want an error containing git status in ... after the check", err)
	}
}

func TestACheckReadsDevNull(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("x\n")); err != nil {
		t.Fatal(err)
	}
	old := os.Stdin
	os.Stdin = r
	t.Cleanup(func() {
		os.Stdin = old
		r.Close()
		w.Close()
	})
	dir := repo(t)
	logPath := filepath.Join(t.TempDir(), "check.log")
	out, err := Run(context.Background(), Spec{
		Command: "if read line; then exit 3; fi",
		Dir:     dir,
		Timeout: time.Minute,
		Log:     logPath,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.Exit != 0 {
		t.Errorf("Exit = %d, want 0: read got EOF from /dev/null", out.Exit)
	}
}

func TestSpecGrace(t *testing.T) {
	if got := (Spec{}).grace(); got != harness.DefaultStopGrace {
		t.Errorf("Spec{}.grace() = %s, want %s", got, harness.DefaultStopGrace)
	}
	if got := (Spec{Grace: 5 * time.Second}).grace(); got != 5*time.Second {
		t.Errorf("Spec{Grace: 5s}.grace() = %s, want 5s", got)
	}
}

func TestACheckRunsInItsOwnProcessGroup(t *testing.T) {
	dir := repo(t)
	logPath := filepath.Join(t.TempDir(), "check.log")
	var (
		pid          int
		start        string
		alive        bool
		pgid, pgrp   int
		getpgidError error
	)
	out, err := Run(context.Background(), Spec{
		Command: "sleep 1",
		Dir:     dir,
		Timeout: time.Minute,
		Log:     logPath,
		Started: func(p harness.Proc) {
			pid, start = p.PID, p.Start
			alive = harness.Alive(p)
			pgid, getpgidError = syscall.Getpgid(p.PID)
			pgrp = syscall.Getpgrp()
		},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.Exit != 0 {
		t.Errorf("Exit = %d, want 0", out.Exit)
	}
	if pid <= 0 {
		t.Errorf("Started pid = %d, want > 0", pid)
	}
	if start == "" {
		t.Error("Started Start is empty")
	}
	if !alive {
		t.Errorf("harness.Alive(%d) = false while it ran", pid)
	}
	if getpgidError != nil {
		t.Fatalf("Getpgid(%d): %v", pid, getpgidError)
	}
	if pgid != pid {
		t.Errorf("pgid = %d, want the check's pid %d", pgid, pid)
	}
	if pgid == pgrp {
		t.Errorf("pgid = %d is kingpin's own process group", pgrp)
	}
}

func TestRunFailsWhenTheCheckCannotStart(t *testing.T) {
	dir := repo(t)
	logPath := filepath.Join(t.TempDir(), "check.log")
	_, err := Run(context.Background(), Spec{
		Command: strings.Repeat("x", 200_000),
		Dir:     dir,
		Timeout: time.Minute,
		Log:     logPath,
	})
	if err == nil || !strings.Contains(err.Error(), "starting the check") {
		t.Fatalf("Run error = %v, want an error containing starting the check", err)
	}
}

func TestATimedOutCheckLeavesNoProcess(t *testing.T) {
	dir := repo(t)
	logPath := filepath.Join(t.TempDir(), "check.log")
	var started harness.Proc
	childPID := 0
	out, err := Run(context.Background(), Spec{
		Command: "sleep 1000 & echo started $!; wait",
		Dir:     dir,
		Timeout: 500 * time.Millisecond,
		Log:     logPath,
		Grace:   5 * time.Second,
		Started: func(p harness.Proc) {
			started = p
			deadline := time.Now().Add(10 * time.Second)
			for {
				b, _ := os.ReadFile(logPath)
				for _, line := range strings.Split(string(b), "\n") {
					if rest, ok := strings.CutPrefix(line, "started "); ok {
						if v, err := strconv.Atoi(strings.TrimSpace(rest)); err == nil {
							childPID = v
						}
					}
				}
				if childPID > 0 {
					return
				}
				if time.Now().After(deadline) {
					t.Fatal("log never showed a line started <pid>")
				}
				time.Sleep(10 * time.Millisecond)
			}
		},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !out.TimedOut {
		t.Errorf("Outcome = %+v, want timed out", out)
	}
	if childPID <= 0 || started.PID <= 0 {
		t.Fatalf("child pid %d, started %+v; want both positive", childPID, started)
	}
	waitGone(t, childPID)
	waitGone(t, started.PID)
}
