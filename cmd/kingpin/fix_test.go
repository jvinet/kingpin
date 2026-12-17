package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jvinet/kingpin/internal/github"
	"github.com/jvinet/kingpin/internal/review"
	"github.com/jvinet/kingpin/internal/run"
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
	if code != 1 || !strings.Contains(out, "kingpin resume --run "+st.Code+" --fix <findings|none> --message <what to do> reopens it") {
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
	if want := "kingpin: reopened run " + st.Code + " after round 1's review: its lead fixes R1-F1 [low]\n"; !strings.Contains(out, want) {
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

// promptsOf returns the prompts of the run's turns that hold mark.
func promptsOf(t *testing.T, dir *run.Dir, st *run.State, mark string) []string {
	t.Helper()
	var out []string
	for n := 1; n <= st.Turns; n++ {
		prompt, err := os.ReadFile(filepath.Join(dir.TurnDir(n), "prompt.md"))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(prompt), mark) {
			out = append(out, string(prompt))
		}
	}
	return out
}

// A run ends ready with no finding to fix, and a person asks its lead for
// something more: kingpin resume --fix none --message reopens it, the lead's
// fix answers for the request, and the next review is told what was asked.
func TestResumeFixNoneDoesWhatAPersonAsks(t *testing.T) {
	e := newEnv(t)
	dir, st := shipToReady(t)
	const asked = "End the line with a full stop."
	code, out := kingpin(t, "resume", "--run", st.Code, "--fix", "none", "--message", asked)
	if code != 0 {
		ghLog, _ := os.ReadFile(filepath.Join(e.fakes, "gh.log"))
		t.Fatalf("exit %d:\n%s\ngh calls:\n%s", code, out, ghLog)
	}
	if want := "kingpin: reopened run " + st.Code + " after round 1's review: its lead does what you asked\n"; !strings.Contains(out, want) {
		t.Errorf("the reopen was not printed, want %q:\n%s", want, out)
	}
	st, err := dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	if st.Status != run.Ended || !st.Ready || st.Round != 2 {
		t.Fatalf("after the fix: %s, ready %v, round %d: %s\n%s", st.Status, st.Ready, st.Round, st.Reason, out)
	}
	if head := sh(t, e.primary, "git", "--git-dir", e.origin, "show", "--format=%s", "-s", st.Branch); head != "fix: end the line with a full stop" {
		t.Errorf("origin's branch head: %q", head)
	}
	// The request reached the lead as the request, not as a steer, and the
	// review of the fix was told of it.
	if fixes := promptsOf(t, dir, st, "## Step: do what a person asked (round 1)"); len(fixes) != 1 || !strings.Contains(fixes[0], "> "+asked) {
		t.Errorf("the fix prompts: %q", fixes)
	}
	if steers := promptsOf(t, dir, st, "## A person's messages for you"); len(steers) != 0 {
		t.Errorf("the request was also a steer: %q", steers)
	}
	if reviews := promptsOf(t, dir, st, "They asked the author for this:"); len(reviews) != 1 || !strings.Contains(reviews[0], "round 2") || !strings.Contains(reviews[0], "> "+asked) {
		t.Errorf("round 2's review was not told of the request: %d prompts", len(reviews))
	}
}

// After a run ends ready, another change to main conflicts with its PR. A
// plain resume says what to do, and kingpin resume --fix none reopens the
// run with nothing picked and nothing asked: kingpin finds the conflict on
// GitHub and fetches main, the lead merges it in, and the merge is pushed
// and reviewed.
func TestResumeFixNoneMergesMainInWhenThePRConflicts(t *testing.T) {
	e := newEnv(t)
	dir, st := shipToReady(t)
	other := filepath.Join(t.TempDir(), "other")
	sh(t, e.primary, "git", "clone", "--quiet", e.origin, other)
	if err := os.WriteFile(filepath.Join(other, "feature.txt"), []byte("main's own feature\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sh(t, other, "git", "add", "feature.txt")
	sh(t, other, "git", "commit", "--quiet", "-m", "feat: main's own feature")
	sh(t, other, "git", "push", "--quiet", "origin", "main")
	main := sh(t, other, "git", "rev-parse", "HEAD")

	code, out := kingpin(t, "resume", "--run", st.Code)
	if code != 1 || !strings.Contains(out, "or merge main in when the PR conflicts with it") {
		t.Errorf("resume without --fix: exit %d:\n%s", code, out)
	}
	code, out = kingpin(t, "resume", "--run", st.Code, "--fix", "none")
	if code != 0 {
		ghLog, _ := os.ReadFile(filepath.Join(e.fakes, "gh.log"))
		t.Fatalf("exit %d:\n%s\ngh calls:\n%s", code, out, ghLog)
	}
	if want := "kingpin: reopened run " + st.Code + " after round 1's review: its lead merges main in, which the PR conflicts with\n"; !strings.Contains(out, want) {
		t.Errorf("the reopen was not printed, want %q:\n%s", want, out)
	}
	st, err := dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	if st.Status != run.Ended || !st.Ready || st.Round != 2 || st.Conflict != "" {
		t.Fatalf("after the merge: %s, ready %v, round %d, conflict %q: %s\n%s", st.Status, st.Ready, st.Round, st.Conflict, st.Reason, out)
	}
	if err := exec.Command("git", "--git-dir", e.origin, "merge-base", "--is-ancestor", main, "refs/heads/"+st.Branch).Run(); err != nil {
		t.Errorf("origin's branch does not hold main's %s: %v", main[:10], err)
	}
	if fixes := promptsOf(t, dir, st, "## Step: merge origin/main in (round 1)"); len(fixes) != 1 || !strings.Contains(fixes[0], "which is now at "+main[:10]) {
		t.Errorf("the merge prompts: %q", fixes)
	}
}

// The view's :fix with no finding picked and a line typed reopens the run
// for that line alone: the low finding the review raised stays as it is, and
// the lead's fix answers for the request.
func TestTheViewFixesWhatAPersonAsks(t *testing.T) {
	newEnv(t)
	t.Setenv("FAKE_LOW", "1")
	dir, st := shipToReady(t)
	lock, err := dir.Lock()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	returns := make(loopReturns, 1)
	fg := &foreground{ctx: t.Context(), dir: dir, deps: loopDeps(&github.Client{Slug: st.Slug}, nil), ui: returns}
	said, err := fg.fix(nil, "End the line with a full stop.")
	if err != nil || said != "Reopened the run: the lead does what you asked." {
		t.Fatalf("fix: %q, %v", said, err)
	}
	if err := <-returns; err != nil {
		t.Fatalf("the new loop returned %v", err)
	}
	if st, err = dir.Load(); err != nil {
		t.Fatal(err)
	}
	if st.Status != run.Ended || !st.Ready || st.Round != 2 {
		t.Fatalf("after the fix: %s, ready %v, round %d: %s", st.Status, st.Ready, st.Round, st.Reason)
	}
	fixes := promptsOf(t, dir, st, "## Step: do what a person asked (round 1)")
	if len(fixes) != 1 || !strings.Contains(fixes[0], "The person left these findings as they are. Do not fix them:\n\n- R1-F1 [low]") {
		t.Errorf("the fix prompts: %q", fixes)
	}
	// With nothing picked, nothing asked and no conflict, there is nothing
	// to do, and the run stays as it ended.
	if said, err := fg.fix(nil, ""); err == nil || !strings.Contains(err.Error(), "there is nothing for the lead to do") {
		t.Errorf("an empty fix: %q, %v", said, err)
	}
}
