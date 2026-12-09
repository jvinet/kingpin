package notify

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// vars are the variables every notice sets.
var vars = []string{"KINGPIN_PID", "KINGPIN_RUN", "KINGPIN_RUN_CODE", "KINGPIN_QUESTIONS", "KINGPIN_PAUSED_ROLE", "KINGPIN_REASON", "KINGPIN_READY"}

// script writes an executable shell script and returns its path.
func script(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "notify")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// recorder writes a command that records each call in a log, and returns the
// command and a function that reads the last call: its arguments as "argv",
// each of vars ("unset" when it is not set, and a newline written as "|"), its
// process group as "pgid", and where its standard input, output and error go
// as "fd0", "fd1" and "fd2".
func recorder(t *testing.T) (string, func() map[string]string) {
	t.Helper()
	log := filepath.Join(t.TempDir(), "calls")
	t.Setenv("NOTIFY_LOG", log)
	var b strings.Builder
	// The descriptors are read before the group's redirect replaces them. $$
	// in a command substitution is still the script's own shell.
	b.WriteString("fds=$(for fd in 0 1 2; do printf 'fd%s=%s\\n' $fd \"$(readlink /proc/$$/fd/$fd)\"; done)\n")
	b.WriteString("{\n\tprintf 'argv=%s\\n' \"$*\"\n")
	// A newline in a value is written as |, so that a value is one line.
	for _, v := range vars {
		b.WriteString("\tprintf '" + v + "=%s\\n' \"$(printf '%s' \"${" + v + "-unset}\" | tr '\\n' '|')\"\n")
	}
	b.WriteString("\tprintf 'pgid=%s\\n' \"$(ps -o pgid= -p $$ | tr -d ' ')\"\n")
	b.WriteString("\tprintf '%s\\n' \"$fds\"\n")
	b.WriteString("\techo --\n} >>\"$NOTIFY_LOG\"\n")
	path := script(t, b.String())
	last := func() map[string]string {
		t.Helper()
		data, err := os.ReadFile(log)
		if err != nil {
			t.Fatal(err)
		}
		calls := strings.Split(strings.TrimSuffix(string(data), "--\n"), "--\n")
		got := map[string]string{}
		for _, line := range strings.Split(strings.TrimSpace(calls[len(calls)-1]), "\n") {
			k, v, _ := strings.Cut(line, "=")
			got[k] = v
		}
		return got
	}
	return path, last
}

// Each event is appended to the command, and each variable is set, empty when
// the event has no value for it.
func TestSendRunsTheCommandWithTheNotice(t *testing.T) {
	path, last := recorder(t)
	c := New([]string{path, "hook", "kingpin"}, "r-1", "K7QX")
	pid := strconv.Itoa(os.Getpid())
	cases := []struct {
		n    Notice
		want map[string]string
	}{
		{Notice{Event: Running}, map[string]string{"argv": "hook kingpin running"}},
		// A value the event does not carry stays out.
		{Notice{Event: Questions, Questions: 2, Role: "lead", Reason: "x", Ready: true},
			map[string]string{"argv": "hook kingpin questions", "KINGPIN_QUESTIONS": "2"}},
		{Notice{Event: Paused, Role: "sidekick", Questions: 1},
			map[string]string{"argv": "hook kingpin paused", "KINGPIN_PAUSED_ROLE": "sidekick"}},
		{Notice{Event: Stopped, Reason: "checks still fail after 2 fixes", Ready: true},
			map[string]string{"argv": "hook kingpin stopped", "KINGPIN_REASON": "checks still fail after 2 fixes"}},
		// A reason's first line: a stop can carry a command's whole output.
		{Notice{Event: Stopped, Reason: "the lead's turn 3 did not finish: exit status 1\nstderr line 1\nline 2"},
			map[string]string{"argv": "hook kingpin stopped", "KINGPIN_REASON": "the lead's turn 3 did not finish: exit status 1"}},
		{Notice{Event: Ended, Reason: "the PR is ready to merge", Ready: true},
			map[string]string{"argv": "hook kingpin ended", "KINGPIN_REASON": "the PR is ready to merge", "KINGPIN_READY": "true"}},
		{Notice{Event: Ended, Reason: "canceled by a person"},
			map[string]string{"argv": "hook kingpin ended", "KINGPIN_REASON": "canceled by a person", "KINGPIN_READY": "false"}},
		{Notice{Event: Exit}, map[string]string{"argv": "hook kingpin exit"}},
	}
	for _, tc := range cases {
		if err := c.Send(tc.n); err != nil {
			t.Fatalf("%s: %v", tc.n.Event, err)
		}
		got := last()
		want := map[string]string{"KINGPIN_PID": pid, "KINGPIN_RUN": "r-1", "KINGPIN_RUN_CODE": "K7QX"}
		for k, v := range tc.want {
			want[k] = v
		}
		for _, k := range append([]string{"argv"}, vars...) {
			if got[k] != want[k] {
				t.Errorf("%s: %s=%q, want %q", tc.n.Event, k, got[k], want[k])
			}
		}
	}
}

// A variable a person exported in kingpin's own environment never reaches
// the command as the run's.
func TestSendOverridesInheritedVariables(t *testing.T) {
	path, last := recorder(t)
	t.Setenv("KINGPIN_RUN", "another-run")
	t.Setenv("KINGPIN_RUN_CODE", "ZZZZ")
	t.Setenv("KINGPIN_REASON", "an old reason")
	// A run made before codes has none: the command gets an empty code.
	if err := New([]string{path}, "r-1", "").Send(Notice{Event: Running}); err != nil {
		t.Fatal(err)
	}
	got := last()
	if got["KINGPIN_RUN"] != "r-1" || got["KINGPIN_RUN_CODE"] != "" || got["KINGPIN_REASON"] != "" {
		t.Errorf("KINGPIN_RUN=%q KINGPIN_RUN_CODE=%q KINGPIN_REASON=%q", got["KINGPIN_RUN"], got["KINGPIN_RUN_CODE"], got["KINGPIN_REASON"])
	}
}

// The command runs in a process group of its own, so a Ctrl-C typed at the
// console does not reach it; and it has none of kingpin's terminal.
func TestTheCommandHasItsOwnGroupAndNoTerminal(t *testing.T) {
	path, last := recorder(t)
	// go test's own standard input may already be /dev/null, which would hide
	// a command given kingpin's. A pipe does not.
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	stdin := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = stdin }()
	if err := New([]string{path}, "r-1", "K7QX").Send(Notice{Event: Running}); err != nil {
		t.Fatal(err)
	}
	got := last()
	if got["pgid"] == "" || got["pgid"] == strconv.Itoa(syscall.Getpgrp()) {
		t.Errorf("the command's process group is %q, kingpin's is %d", got["pgid"], syscall.Getpgrp())
	}
	if runtime.GOOS != "linux" {
		return // the script reads its descriptors from /proc
	}
	for _, fd := range []string{"fd0", "fd1", "fd2"} {
		if got[fd] != os.DevNull {
			t.Errorf("%s is %q, want %s", fd, got[fd], os.DevNull)
		}
	}
}

// The first failure is returned, and each later one is not: the person has
// been told once.
func TestSendReturnsOnlyTheFirstFailure(t *testing.T) {
	path := script(t, `[ "$1" = questions ] && exit 3; exit 0`+"\n")
	c := New([]string{path}, "r-1", "K7QX")
	if err := c.Send(Notice{Event: Running}); err != nil {
		t.Fatalf("a call that succeeds returned %v", err)
	}
	err := c.Send(Notice{Event: Questions, Questions: 1})
	if err == nil || !strings.Contains(err.Error(), path+" questions: exit status 3") {
		t.Fatalf("the first failure returned %v", err)
	}
	if err := c.Send(Notice{Event: Questions, Questions: 1}); err != nil {
		t.Errorf("a second failure returned %v", err)
	}

	missing := filepath.Join(t.TempDir(), "no-such-notify")
	err = New([]string{missing}, "r-1", "K7QX").Send(Notice{Event: Running})
	if err == nil || !strings.Contains(err.Error(), missing+" running: ") {
		t.Errorf("a missing program returned %v", err)
	}
}

// A command that does not exit is killed at the timeout, and Send returns.
func TestSendKillsACommandThatHangs(t *testing.T) {
	was := timeout
	timeout = 100 * time.Millisecond
	t.Cleanup(func() { timeout = was })
	path := script(t, "exec sleep 600\n")
	done := make(chan error, 1)
	go func() { done <- New([]string{path}, "r-1", "K7QX").Send(Notice{Event: Running}) }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "still running after 100ms, so it was killed") {
			t.Errorf("Send returned %v", err)
		}
	case <-time.After(30 * time.Second):
		// A ceiling that only a broken timeout reaches, so that the test
		// fails with a reason rather than at go test's own timeout.
		t.Fatal("Send did not return: the hung command was not killed")
	}
}

func TestNoCommandSendsNothing(t *testing.T) {
	if c := New(nil, "r-1", "K7QX"); c != nil {
		t.Fatalf("New with no argv returned %+v", c)
	}
	var c *Command
	if err := c.Send(Notice{Event: Running}); err != nil {
		t.Fatal(err)
	}
}
