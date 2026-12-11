package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pinpredict/kingpin/internal/review"
	"github.com/pinpredict/kingpin/internal/run"
)

// A run ends ready with a low finding open. kingpin resume --fix reopens it:
// the worktree and the local branch come back from origin, the lead's own
// session fixes the finding, kingpin pushes, and a second review checks the
// fix and finds the PR ready again.
func TestResumeFixAfterAReadyVerdict(t *testing.T) {
	e := newEnv(t)
	t.Setenv("FAKE_LOW", "1")
	issue := filepath.Join(t.TempDir(), "issue.md")
	if err := os.WriteFile(issue, []byte("Add the feature\n\nThe repository needs feature.txt.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fail := func(code int, out string) {
		t.Helper()
		claudeLog, _ := os.ReadFile(filepath.Join(e.fakes, "claude.log"))
		ghLog, _ := os.ReadFile(filepath.Join(e.fakes, "gh.log"))
		t.Fatalf("exit %d:\n%s\nclaude calls:\n%s\ngh calls:\n%s", code, out, claudeLog, ghLog)
	}
	if code, out := kingpin(t, "ship", "--file", issue, "--lead", "claude:opus:high", "--reviewer", "claude:sonnet", "--checks-settle", "5s"); code != 0 {
		fail(code, out)
	}
	dir, st := onlyRun(t)
	if st.Status != run.Ended || !st.Ready || st.Round != 1 {
		t.Fatalf("status %s, ready %v, round %d: %s", st.Status, st.Ready, st.Round, st.Reason)
	}

	// A plain resume says how to reopen it.
	code, out := kingpin(t, "resume", "--run", st.Code)
	if code != 1 || !strings.Contains(out, "kingpin resume --run "+st.Code+" --fix <findings> reopens it") {
		t.Errorf("resume without --fix: exit %d:\n%s", code, out)
	}
	if code, out := kingpin(t, "resume", "--run", st.Code, "--fix", ""); code != 2 || !strings.Contains(out, "--fix takes the findings to fix") {
		t.Errorf("--fix with no findings: exit %d:\n%s", code, out)
	}
	// A finding the review did not raise changes nothing.
	code, out = kingpin(t, "resume", "--run", st.Code, "--fix", "R1-F9")
	if after, _ := dir.Load(); code != 1 || !strings.Contains(out, "round 1's review has no finding R1-F9") || after.Status != run.Ended {
		t.Errorf("--fix R1-F9: exit %d, run %s:\n%s", code, after.Status, out)
	}
	if _, err := os.Stat(st.Worktree); !os.IsNotExist(err) {
		t.Fatalf("a refused fix left the worktree: %v", err)
	}

	code, out = kingpin(t, "resume", "--run", st.Code, "--fix", "low")
	if code != 0 {
		fail(code, out)
	}
	if want := "kingpin: reopened run " + st.Code + ": its lead fixes R1-F1 [low], from round 1's review\n"; !strings.Contains(out, want) {
		t.Errorf("the reopen was not printed, want %q:\n%s", want, out)
	}
	st, err := dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	if st.Status != run.Ended || !st.Ready || st.Round != 2 || !strings.Contains(out, "ready to merge: https://github.com/o/r/pull/1, round 2") {
		t.Fatalf("after the fix: %s, ready %v, round %d: %s\n%s", st.Status, st.Ready, st.Round, st.Reason, out)
	}
	// The fix is on origin, and the run's end removed the worktree and the
	// local branch again.
	if head := sh(t, e.primary, "git", "--git-dir", e.origin, "show", "--format=%s", "-s", st.Branch); head != "fix: end the line with a full stop" {
		t.Errorf("origin's branch head: %q", head)
	}
	if _, err := os.Stat(st.Worktree); !os.IsNotExist(err) {
		t.Errorf("the worktree %s is still there: %v", st.Worktree, err)
	}
	if hasBranch(e.primary, st.Branch) {
		t.Error("the local branch is still there")
	}
	// The lead's fix resumed the session that did the work.
	log, _ := os.ReadFile(filepath.Join(e.fakes, "claude.log"))
	sessions, _ := dir.Sessions()
	var leadTurns int
	for _, l := range strings.Split(string(log), "\n") {
		if strings.HasPrefix(l, "lead "+sessions["lead"].ID+" ") {
			leadTurns++
		}
	}
	if leadTurns != 3 {
		t.Errorf("the lead's session had %d turns, want 3 (clarify, implement, the fix):\n%s", leadTurns, log)
	}
	cs := loadGHFrom(t, e).Comments["1"]
	var kinds []string
	for _, c := range cs {
		switch {
		case review.HasMarker(c.Body, st.ID, 1, review.KindReview):
			kinds = append(kinds, "review 1")
		case review.HasMarker(c.Body, st.ID, 2, review.KindReview):
			kinds = append(kinds, "review 2")
			if !strings.Contains(c.Body, "### The findings the previous round's fix was for\n\n- R1-F1 [low] `feature.txt:1`: fixed") {
				t.Errorf("round 2's review does not say R1-F1 is fixed:\n%s", c.Body)
			}
		case strings.Contains(c.Body, "## kingpin: fixes for the findings a person picked from round 1's review"):
			kinds = append(kinds, "fix")
		}
	}
	if strings.Join(kinds, ", ") != "review 1, fix, review 2" {
		t.Errorf("comments: %v", kinds)
	}
}
