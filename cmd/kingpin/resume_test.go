package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pinpredict/kingpin/internal/run"
)

// shipToTheRoundLimit ships a local issue whose first review finds a med,
// at --max-rounds 1, so the run stops after that review. It returns the run
// and what kingpin printed.
func shipToTheRoundLimit(t *testing.T) (*run.Dir, *run.State, int, string) {
	t.Helper()
	t.Setenv("FAKE_MED", "1")
	issue := filepath.Join(t.TempDir(), "issue.md")
	if err := os.WriteFile(issue, []byte("Add the feature\n\nThe repository needs feature.txt.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out := kingpin(t, "ship", "--file", issue, "--lead", "claude:opus:high", "--reviewer", "claude:sonnet",
		"--checks-settle", "5s", "--max-rounds", "1")
	dir, st := onlyRun(t)
	return dir, st, code, out
}

// A run that stops at --max-rounds names the --max-rounds that goes on, as
// the loop returns and in kingpin status. A plain resume reads the same
// review and stops again, saying so again. A resume with that limit goes on
// to the fix, and a second review finds the PR ready.
func TestResumeAfterTheRoundLimit(t *testing.T) {
	newEnv(t)
	dir, st, code, out := shipToTheRoundLimit(t)
	stopped := "kingpin: the run stopped: round 1 is needs-work, and --max-rounds is 1: no fix starts that no review would check\n" +
		"kingpin resume --run " + st.Code + " --max-rounds 2 goes on with it.\n"
	if code != 1 || !strings.Contains(out, stopped) {
		t.Fatalf("ship: exit %d, want 1 and\n%s\ngot:\n%s", code, stopped, out)
	}
	if code, out := kingpin(t, "status", "--run", st.Code); code != 0 ||
		!strings.Contains(out, "No loop is running: kingpin resume --run "+st.Code+" --max-rounds 2 goes on.") {
		t.Errorf("status: exit %d:\n%s", code, out)
	}
	if code, out := kingpin(t, "resume", "--run", st.Code); code != 1 || !strings.Contains(out, stopped) {
		t.Errorf("a plain resume: exit %d, want 1 and\n%s\ngot:\n%s", code, stopped, out)
	}
	code, out = kingpin(t, "resume", "--run", st.Code, "--max-rounds", "2")
	st, err := dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	if code != 0 || st.Status != run.Ended || !st.Ready || st.Round != 2 {
		t.Fatalf("resume --max-rounds 2: exit %d, %s, ready %v, round %d:\n%s", code, st.Status, st.Ready, st.Round, out)
	}
}

// A cancel of a run that stopped at --max-rounds leaves no --max-rounds for a
// resume in its run.json: the run has ended, and nothing goes on with it.
func TestCancelAfterTheRoundLimit(t *testing.T) {
	newEnv(t)
	dir, st, code, out := shipToTheRoundLimit(t)
	if code != 1 || st.Status != run.Stopped || st.ResumeRounds != 2 {
		t.Fatalf("ship: exit %d, %s, resume rounds %d:\n%s", code, st.Status, st.ResumeRounds, out)
	}
	if code, out := kingpin(t, "cancel", "--run", st.Code); code != 0 {
		t.Fatalf("cancel: exit %d:\n%s", code, out)
	}
	st, err := dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	if st.Status != run.Ended || st.ResumeRounds != 0 {
		t.Errorf("after the cancel: %s, resume rounds %d", st.Status, st.ResumeRounds)
	}
}
