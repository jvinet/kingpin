package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/jvinet/kingpin/internal/flow"
	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/profile"
	"github.com/jvinet/kingpin/internal/run"
)

// writeConfig writes the config kingpin reads, at $KINGPIN_CONFIG.
func writeConfig(t *testing.T, body string) {
	t.Helper()
	path := os.Getenv("KINGPIN_CONFIG")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// notified returns the calls of the fake notify command, one line each.
func notified(t *testing.T, e *env) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(e.fakes, "notify.log"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

// call is the line fakeNotify writes for a call.
func call(event, run, code, questions, role, reason, ready string) string {
	return fmt.Sprintf("hook kingpin %s KINGPIN_PID=%q KINGPIN_RUN=%q KINGPIN_RUN_CODE=%q KINGPIN_QUESTIONS=%q KINGPIN_PAUSED_ROLE=%q KINGPIN_REASON=%q KINGPIN_READY=%q",
		event, strconv.Itoa(os.Getpid()), run, code, questions, role, reason, ready)
}

func wantCalls(t *testing.T, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("notify calls:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// ship runs the config's notify command as the run works and ends, with the
// event appended, and once more as kingpin exits.
func TestShipRunsTheNotifyCommand(t *testing.T) {
	e := newEnv(t)
	writeConfig(t, fmt.Sprintf("notify: [%q, hook, kingpin]\n", filepath.Join(e.bin, "notify")))
	issue := filepath.Join(t.TempDir(), "issue.md")
	if err := os.WriteFile(issue, []byte("Add the feature\n\nThe repository needs feature.txt.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out := kingpin(t, "ship", "--file", issue, "--lead", "claude:opus:high", "--reviewer", "claude:sonnet", "--checks-settle", "5s")
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	_, st := onlyRun(t)
	if st.Code == "" {
		t.Fatal("the run has no code")
	}
	wantCalls(t, notified(t, e),
		call("running", st.ID, st.Code, "", "", "", ""),
		call("ended", st.ID, st.Code, "", "", st.Reason, "true"),
		call("exit", st.ID, st.Code, "", "", "", ""),
	)
}

func TestReviewABranchRunsTheNotifyCommand(t *testing.T) {
	e := newEnv(t)
	sh(t, e.primary, "git", "remote", "remove", "origin")
	makeBranch(t, e, "kingpin/x", reviewCommit{subject: "feat: x"})
	writeConfig(t, fmt.Sprintf("notify: [%q, hook, kingpin]\n", filepath.Join(e.bin, "notify")))
	code, out := runReview(t, "kingpin/x")
	if code != 0 {
		t.Fatalf("review: exit %d:\n%s", code, out)
	}
	_, st := onlyRun(t)
	if st.ID == "" {
		t.Fatal("the run has no ID")
	}
	want := "KINGPIN_RUN=" + strconv.Quote(st.ID)
	for _, c := range notified(t, e) {
		if strings.Contains(c, want) {
			return
		}
	}
	t.Errorf("no notify call for run %s:\n%s", st.ID, strings.Join(notified(t, e), "\n"))
}

// stoppedRun writes a run that stopped at the wait for checks, with a cancel
// waiting in its inbox, so that a resumed loop ends it at once. code is empty
// for a run made before codes.
func stoppedRun(t *testing.T, id, code string) {
	t.Helper()
	dir, err := run.Create(run.Root(), id)
	if err != nil {
		t.Fatal(err)
	}
	lead := profile.Binding{Name: "claude:opus", Profile: harness.Profile{Harness: "claude", Model: "opus"}}
	st := &run.State{ID: id, Code: code, Kind: run.KindShip, Status: run.Stopped, Reason: "checks still pending",
		Worktree: filepath.Join(t.TempDir(), "gone"), Step: flow.StepChecks, Round: 1, Prompts: "default",
		Bindings: profile.Bindings{Lead: lead, Reviewer: lead}, Limits: profile.DefaultLimits}
	if err := dir.Save(st); err != nil {
		t.Fatal(err)
	}
	if err := dir.Post(run.Message{Kind: run.MsgCancel}); err != nil {
		t.Fatal(err)
	}
}

// resume reads the notify command from the config, which the run does not
// keep; a config that does not load costs only the notify command.
func TestResumeReadsTheNotifyCommand(t *testing.T) {
	e := newEnv(t)
	writeConfig(t, fmt.Sprintf("notify: [%q, hook, kingpin]\n", filepath.Join(e.bin, "notify")))
	stoppedRun(t, "r-1", "K7QX")
	code, out := kingpin(t, "resume", "--run", "k7qx")
	if code != 1 || !strings.Contains(out, "the run ended: canceled by a person") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	wantCalls(t, notified(t, e),
		call("running", "r-1", "K7QX", "", "", "", ""),
		call("ended", "r-1", "K7QX", "", "", "canceled by a person", "false"),
		call("exit", "r-1", "K7QX", "", "", "", ""),
	)

	writeConfig(t, "notify: [\"\", hook, kingpin]\n")
	stoppedRun(t, "r-2", "")
	code, out = kingpin(t, "resume", "--run", "r-2")
	if code != 1 || !strings.Contains(out, "the run ended: canceled by a person") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if !strings.Contains(out, "notify: its first item is the program to run, and it is empty; this loop runs without a notify command") {
		t.Errorf("no warning about the config:\n%s", out)
	}
	if got := notified(t, e); len(got) != 3 {
		t.Errorf("the notify command ran for r-2:\n%s", strings.Join(got, "\n"))
	}
}
