package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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
	readyCommit := st.Reviewed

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
	if st.Reopened == nil || *st.Reopened != (review.Ready{Round: 1, Commit: readyCommit}) {
		t.Errorf("Reopened = %+v, want round 1 at %s", st.Reopened, readyCommit)
	}
	var round2 string
	for _, p := range promptsOf(t, dir, st, "## What you review") {
		if strings.Contains(p, "round 2. A program reads") {
			round2 = p
		}
	}
	if round2 == "" {
		t.Fatal("no round 2 review prompt")
	}
	for _, want := range []string{
		"`git log --first-parent --no-merges -p " + readyCommit + "..HEAD`",
		"The change touches these 1 files:\n\n- feature.txt (+1/-1)\n",
	} {
		if !strings.Contains(round2, want) {
			t.Errorf("round 2's review prompt lacks %q:\n%s", want, round2)
		}
	}
	if strings.Contains(round2, "git diff origin/main...HEAD") {
		t.Errorf("round 2's review prompt has git diff origin/main...HEAD:\n%s", round2)
	}
	var rev2 review.Reviewed
	if err := dir.ReadJSON(filepath.Join(dir.RoundDir(2), "findings.json"), &rev2); err != nil {
		t.Fatal(err)
	}
	if rev2.Change == nil || rev2.Change.Ready != (review.Ready{Round: 1, Commit: readyCommit}) ||
		rev2.Change.Commits != 1 || rev2.Change.Additions != 1 || rev2.Change.Deletions != 1 || len(rev2.Change.Merges) != 0 {
		t.Errorf("round 2's change = %+v, want round 1 at %s, 1 commit (+1/-1)", rev2.Change, readyCommit)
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
			if want := "This review covers the change since round 1's review found the pull request ready, at `" + readyCommit[:10] + "`: 1 commit, 2 changed lines (+1/-1)."; !strings.Contains(c.Body, want) {
				t.Errorf("round 2's review comment lacks %q:\n%s", want, c.Body)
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
	t.Setenv("FAKE_MED_AFTER_REOPEN", "1")
	dir, st := shipToReady(t)
	readyCommit := st.Reviewed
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
	merge := sh(t, e.primary, "git", "--git-dir", e.origin, "rev-parse", "refs/heads/"+st.Branch)
	var round2 string
	for _, p := range promptsOf(t, dir, st, "## What you review") {
		if strings.Contains(p, "round 2. A program reads") {
			round2 = p
		}
	}
	if round2 == "" {
		t.Fatal("no round 2 review prompt")
	}
	if want := "`git show --remerge-diff " + merge + "`"; !strings.Contains(round2, want) {
		t.Errorf("round 2's review prompt lacks %q:\n%s", want, round2)
	}
	if strings.Contains(round2, "git log --first-parent --no-merges") {
		t.Errorf("round 2's review prompt has git log first-parent:\n%s", round2)
	}
	numstat := sh(t, e.primary, "git", "--git-dir", e.origin, "log", "--first-parent",
		"--diff-merges=remerge", "--numstat", "--format=", readyCommit+".."+merge)
	if numstat != "0\t4\tfeature.txt" {
		t.Errorf("the merge's conflict resolution numstat = %q, want %q", numstat, "0\t4\tfeature.txt")
	}
	const wantLine = "- feature.txt (+0/-4)"
	if want := "The change touches these 1 files:\n\n" + wantLine + "\n"; !strings.Contains(round2, want) {
		t.Errorf("round 2's review prompt lacks %q (numstat %q):\n%s", want, numstat, round2)
	}
	var rev2 review.Reviewed
	if err := dir.ReadJSON(filepath.Join(dir.RoundDir(2), "findings.json"), &rev2); err != nil {
		t.Fatal(err)
	}
	if len(rev2.Findings) != 1 || rev2.Findings[0].ID != "R2-F1" ||
		rev2.Findings[0].Older != review.OlderReviewed || !rev2.Findings[0].ExemptReopen {
		t.Errorf("round 2 findings = %+v, want R2-F1 Older reviewed and ExemptReopen true", rev2.Findings)
	}
	if !strings.Contains(out, "(0 findings blocking, 1 not blocking after the reopen; checks:") {
		t.Errorf("resume output lacks the reopen verdict count:\n%s", out)
	}
	comment := ""
	for _, c := range loadGHFrom(t, e).Comments["1"] {
		if review.HasMarker(c.Body, st.ID, 2, review.KindReview) {
			comment = c.Body
		}
	}
	for _, want := range []string{
		"(R2-F1, does not block)",
		"Does not block: it is on code that round 1's review found ready, not on the change since.",
	} {
		if !strings.Contains(comment, want) {
			t.Errorf("round 2's review comment lacks %q:\n%s", want, comment)
		}
	}
}

func TestAFindingOnTheReopensChangeBlocks(t *testing.T) {
	newEnv(t)
	t.Setenv("FAKE_LOW", "1")
	t.Setenv("FAKE_MED_AFTER_REOPEN", "1")
	dir, st := shipToReady(t)
	code, out := kingpin(t, "resume", "--run", st.Code, "--fix", "low", "--max-rounds", "2")
	st, err := dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	if st.Status != run.Stopped || !strings.HasPrefix(st.Reason, "round 2 is needs-work, and --max-rounds is 2") {
		t.Fatalf("resume: exit %d, status %s, reason %q:\n%s", code, st.Status, st.Reason, out)
	}
	var rev2 review.Reviewed
	if err := dir.ReadJSON(filepath.Join(dir.RoundDir(2), "findings.json"), &rev2); err != nil {
		t.Fatal(err)
	}
	if len(rev2.Findings) != 1 || rev2.Findings[0].ID != "R2-F1" ||
		rev2.Findings[0].Older != "" || rev2.Findings[0].ExemptReopen {
		t.Errorf("round 2 findings = %+v, want R2-F1 with Older empty and ExemptReopen false", rev2.Findings)
	}
	if strings.Contains(out, "kingpin cannot tell") {
		t.Errorf("resume output says kingpin cannot tell:\n%s", out)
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

// checkBranchOutput checks that branch-run output names no gh command and
// speaks of no pull request except the banner's "no pull request" line.
func checkBranchOutput(t *testing.T, out string) {
	t.Helper()
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "gh ") {
			t.Errorf("output names gh: %q", line)
		}
		if strings.Contains(line, "pull request") && !strings.Contains(line, "no pull request") {
			t.Errorf("output names a pull request outside the banner: %q", line)
		}
	}
}

// A branch run that ended ready with a low finding reopens from origin's
// branch, the lead fixes the finding, and a review finds it ready again.
func TestResumeFixABranchRun(t *testing.T) {
	e := newEnv(t)
	t.Setenv("FAKE_LOW", "1")
	branchOrigin(t, e)
	issue := filepath.Join(t.TempDir(), "issue.md")
	if err := os.WriteFile(issue, []byte("Add the feature\n\nThe repository needs feature.txt.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fail := func(code int, out string) {
		t.Helper()
		claudeLog, _ := os.ReadFile(filepath.Join(e.fakes, "claude.log"))
		t.Fatalf("exit %d:\n%s\nclaude calls:\n%s", code, out, claudeLog)
	}
	if code, out := kingpin(t, "ship", "--file", issue, "--lead", "claude:opus:high", "--reviewer", "claude:sonnet"); code != 0 {
		fail(code, out)
	}
	dir, st := onlyRun(t)
	if st.Status != run.Ended || !st.Ready || st.Round != 1 {
		t.Fatalf("status %s, ready %v, round %d: %s", st.Status, st.Ready, st.Round, st.Reason)
	}
	readyCommit := st.Reviewed
	_ = os.Remove(filepath.Join(e.fakes, "gh.log"))

	code, out := kingpin(t, "resume", "--run", st.Code)
	if code != 1 || !strings.Contains(out, "or merge main in when the branch conflicts with it") {
		t.Errorf("resume without --fix: exit %d:\n%s", code, out)
	}
	checkBranchOutput(t, out)

	code, out = kingpin(t, "resume", "--run", st.Code, "--fix", "low")
	if code != 0 {
		fail(code, out)
	}
	if want := "kingpin: reopened run " + st.Code + " after round 1's review: its lead fixes R1-F1 [low]\n"; !strings.Contains(out, want) {
		t.Errorf("the reopen was not printed, want %q:\n%s", want, out)
	}
	checkBranchOutput(t, out)
	st, err := dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	if st.Status != run.Ended || !st.Ready || st.Round != 2 || !strings.Contains(out, "ready to merge: "+st.Branch+" on origin, round 2") {
		t.Fatalf("after the fix: %s, ready %v, round %d: %s\n%s", st.Status, st.Ready, st.Round, st.Reason, out)
	}
	if st.Reopened == nil || *st.Reopened != (review.Ready{Round: 1, Commit: readyCommit}) {
		t.Errorf("Reopened = %+v, want round 1 at %s", st.Reopened, readyCommit)
	}
	head := sh(t, e.primary, "git", "--git-dir", e.origin, "rev-parse", "refs/heads/"+st.Branch)
	if head == readyCommit {
		t.Errorf("origin's branch did not move past %s", readyCommit[:10])
	}
	if err := exec.Command("git", "--git-dir", e.origin, "merge-base", "--is-ancestor", readyCommit, "refs/heads/"+st.Branch).Run(); err != nil {
		t.Errorf("origin's branch does not hold the ready commit %s: %v", readyCommit[:10], err)
	}
	if _, err := os.Stat(st.Worktree); !os.IsNotExist(err) {
		t.Errorf("the worktree %s is still there: %v", st.Worktree, err)
	}
	if _, err := os.Stat(filepath.Join(e.fakes, "gh.log")); !os.IsNotExist(err) {
		b, _ := os.ReadFile(filepath.Join(e.fakes, "gh.log"))
		t.Errorf("a branch reopen called gh:\n%s", b)
	}
}

// A branch run whose worktree has a commit past the ready commit is refused
// with advice that works: keep the commit on a branch, reset the worktree to
// the reviewed commit, and the same resume reopens the run.
func TestResumeFixABranchRunAfterAMovedWorktree(t *testing.T) {
	e := newEnv(t)
	t.Setenv("FAKE_LOW", "1")
	branchOrigin(t, e)
	issue := filepath.Join(t.TempDir(), "issue.md")
	if err := os.WriteFile(issue, []byte("Add the feature\n\nThe repository needs feature.txt.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out := kingpin(t, "ship", "--file", issue, "--lead", "claude:opus:high", "--reviewer", "claude:sonnet"); code != 0 {
		t.Fatalf("ship: exit %d:\n%s", code, out)
	}
	dir, st := onlyRun(t)
	if st.Status != run.Ended || !st.Ready || st.Round != 1 {
		t.Fatalf("status %s, ready %v, round %d: %s", st.Status, st.Ready, st.Round, st.Reason)
	}
	readyCommit := st.Reviewed
	// A branch run's end removes its clean, pushed worktree and its local
	// branch, so make the worktree again at the ready commit before adding a
	// commit of its own.
	sh(t, e.primary, "git", "worktree", "add", "--quiet", "-B", st.Branch, st.Worktree, readyCommit)
	sh(t, st.Worktree, "git", "commit", "--allow-empty", "-m", "later")
	later := sh(t, st.Worktree, "git", "rev-parse", "HEAD")

	const request = "Keep the old flag as an alias."
	code, out := kingpin(t, "resume", "--run", st.Code, "--fix", "none", "--message", request)
	if code != 1 {
		t.Fatalf("resume with a moved worktree: exit %d:\n%s; want exit 1", code, out)
	}
	want := "move what differs out of the worktree, to a branch of its own or a stash, leave the worktree at " + readyCommit[:10] + " with nothing uncommitted, and reopen the run again"
	if !strings.Contains(out, want) {
		t.Errorf("resume refusal lacks %q:\n%s", want, out)
	}
	checkBranchOutput(t, out)
	if got := sh(t, st.Worktree, "git", "rev-parse", "HEAD"); got != later {
		t.Errorf("worktree HEAD = %s, want the new commit %s", got, later)
	}

	sh(t, st.Worktree, "git", "branch", "keep")
	sh(t, st.Worktree, "git", "reset", "--keep", readyCommit)
	code, out = kingpin(t, "resume", "--run", st.Code, "--fix", "none", "--message", request)
	if code != 0 {
		claudeLog, _ := os.ReadFile(filepath.Join(e.fakes, "claude.log"))
		t.Fatalf("resume after following the advice: exit %d:\n%s\nclaude calls:\n%s", code, out, claudeLog)
	}
	if want := "kingpin: reopened run " + st.Code + " after round 1's review: its lead does what you asked\n"; !strings.Contains(out, want) {
		t.Errorf("the reopen was not printed, want %q:\n%s", want, out)
	}
	checkBranchOutput(t, out)
	st, err := dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	if st.Status != run.Ended || !st.Ready || st.Round != 2 {
		t.Fatalf("after the fix: %s, ready %v, round %d: %s", st.Status, st.Ready, st.Round, st.Reason)
	}
	if st.Reopened == nil || *st.Reopened != (review.Ready{Round: 1, Commit: readyCommit}) {
		t.Errorf("Reopened = %+v, want round 1 at %s", st.Reopened, readyCommit)
	}
	wantDecision := "After round 1's review found the branch ready, a person asked for this: " + request
	if !slices.ContainsFunc(st.Decisions, func(d run.Decision) bool { return d.Decision == wantDecision }) {
		t.Errorf("decisions %+v lack %q", st.Decisions, wantDecision)
	}
}

// Reopening a branch run refuses when origin's branch moved off the commit
// the review read, changing nothing.
func TestResumeFixRefusesAMovedBranch(t *testing.T) {
	e := newEnv(t)
	t.Setenv("FAKE_LOW", "1")
	branchOrigin(t, e)
	issue := filepath.Join(t.TempDir(), "issue.md")
	if err := os.WriteFile(issue, []byte("Add the feature\n\nThe repository needs feature.txt.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out := kingpin(t, "ship", "--file", issue, "--lead", "claude:opus:high", "--reviewer", "claude:sonnet"); code != 0 {
		t.Fatalf("ship: exit %d:\n%s", code, out)
	}
	dir, st := onlyRun(t)
	readyCommit := st.Reviewed
	_ = os.Remove(filepath.Join(e.fakes, "gh.log"))
	before, err := os.ReadFile(dir.File("run.json"))
	if err != nil {
		t.Fatal(err)
	}
	child := sh(t, e.primary, "git", "commit-tree", readyCommit+"^{tree}", "-p", readyCommit, "-m", "moved on")
	sh(t, e.primary, "git", "push", "--quiet", "origin", child+":refs/heads/"+st.Branch)

	code, out := kingpin(t, "resume", "--run", st.Code, "--fix", "low")
	if code != 1 || !strings.Contains(out, readyCommit[:10]) || !strings.Contains(out, child[:10]) {
		t.Errorf("resume --fix low: exit %d:\n%s; want exit 1 naming %s and %s", code, out, readyCommit[:10], child[:10])
	}
	checkBranchOutput(t, out)
	after, err := dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	if after.Status != run.Ended || !after.Ready || after.Reopened != nil {
		t.Errorf("after the refusal: %s, ready %v, reopened %+v", after.Status, after.Ready, after.Reopened)
	}
	got, err := os.ReadFile(dir.File("run.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(before) {
		t.Errorf("run.json changed:\n%s\nwas\n%s", got, before)
	}
	if _, err := os.Stat(st.Worktree); !os.IsNotExist(err) {
		t.Errorf("a refused fix left the worktree: %v", err)
	}
	if _, err := os.Stat(filepath.Join(e.fakes, "gh.log")); !os.IsNotExist(err) {
		b, _ := os.ReadFile(filepath.Join(e.fakes, "gh.log"))
		t.Errorf("a refused branch reopen called gh:\n%s", b)
	}
}

// A branch run that ended ready and whose origin's main moved into a
// conflict reopens on --fix none, the lead merges main in, and a review
// finds it ready again.
func TestResumeFixNoneMergesMainInWhenTheBranchConflicts(t *testing.T) {
	e := newEnv(t)
	branchOrigin(t, e)
	t.Setenv("FAKE_MED_AFTER_REOPEN", "1")
	issue := filepath.Join(t.TempDir(), "issue.md")
	if err := os.WriteFile(issue, []byte("Add the feature\n\nThe repository needs feature.txt.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out := kingpin(t, "ship", "--file", issue, "--lead", "claude:opus:high", "--reviewer", "claude:sonnet"); code != 0 {
		t.Fatalf("ship: exit %d:\n%s", code, out)
	}
	dir, st := onlyRun(t)
	_ = os.Remove(filepath.Join(e.fakes, "gh.log"))
	other := filepath.Join(t.TempDir(), "other")
	sh(t, e.primary, "git", "clone", "--quiet", e.origin, other)
	if err := os.WriteFile(filepath.Join(other, "feature.txt"), []byte("main's own feature\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sh(t, other, "git", "add", "feature.txt")
	sh(t, other, "git", "commit", "--quiet", "-m", "feat: main's own feature")
	sh(t, other, "git", "push", "--quiet", "origin", "main")
	main := sh(t, other, "git", "rev-parse", "HEAD")

	code, out := kingpin(t, "resume", "--run", st.Code, "--fix", "none")
	if code != 0 {
		t.Fatalf("resume --fix none: exit %d:\n%s", code, out)
	}
	if want := "kingpin: reopened run " + st.Code + " after round 1's review: its lead merges main in, which the branch conflicts with\n"; !strings.Contains(out, want) {
		t.Errorf("the reopen was not printed, want %q:\n%s", want, out)
	}
	checkBranchOutput(t, out)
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
	if _, err := os.Stat(st.Worktree); !os.IsNotExist(err) {
		t.Errorf("the worktree %s is still there: %v", st.Worktree, err)
	}
	if _, err := os.Stat(filepath.Join(e.fakes, "gh.log")); !os.IsNotExist(err) {
		b, _ := os.ReadFile(filepath.Join(e.fakes, "gh.log"))
		t.Errorf("a branch conflict reopen called gh:\n%s", b)
	}
}
