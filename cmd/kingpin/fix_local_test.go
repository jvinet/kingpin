package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jvinet/kingpin/internal/review"
	"github.com/jvinet/kingpin/internal/run"
)

// checkLocalOutput fails on any line of a local run's output that names gh,
// origin, a pull request, or a push.
func checkLocalOutput(t *testing.T, out string) {
	t.Helper()
	for _, line := range strings.Split(out, "\n") {
		for _, bad := range []string{"gh ", "origin", "pull request", "push"} {
			if strings.Contains(line, bad) {
				t.Errorf("local output line holds %q: %q", bad, line)
			}
		}
	}
}

// shipLocalFixRun ships a local run with FAKE_LOW set, to a ready verdict in
// round 1 with R1-F1 [low] open.
func shipLocalFixRun(t *testing.T, e *env, extra ...string) (*run.Dir, *run.State) {
	t.Helper()
	issue := filepath.Join(t.TempDir(), "issue.md")
	if err := os.WriteFile(issue, []byte("Add the feature\n\nThe repository needs feature.txt.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	args := append([]string{"ship", "--file", issue, "--lead", "claude:opus:high", "--reviewer", "claude:sonnet"}, extra...)
	code, out := kingpin(t, args...)
	if code != 0 {
		claudeLog, _ := os.ReadFile(filepath.Join(e.fakes, "claude.log"))
		t.Fatalf("ship: exit %d:\n%s\nclaude calls:\n%s", code, out, claudeLog)
	}
	checkLocalOutput(t, out)
	dir, st := onlyRun(t)
	if st.Status != run.Ended || !st.Ready || st.Round != 1 {
		t.Fatalf("after ship: status %s, ready %v, round %d: %s", st.Status, st.Ready, st.Round, st.Reason)
	}
	return dir, st
}

// A local run that ended ready with a low finding reopens from its local
// branch, the lead fixes the finding, and a review finds it ready again.
func TestResumeFixALocalRun(t *testing.T) {
	for _, c := range []struct {
		name          string
		missingOrigin bool
	}{
		{"remote removed", false},
		{"remote kept, missing path", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			t.Setenv("FAKE_LOW", "1")
			var extra []string
			if c.missingOrigin {
				sh(t, e.primary, "git", "config", "--unset", "url."+e.origin+".insteadOf")
				sh(t, e.primary, "git", "config", "remote.origin.url", filepath.Join(t.TempDir(), "missing.git"))
				extra = []string{"--publish", "local"}
			} else {
				sh(t, e.primary, "git", "remote", "remove", "origin")
			}
			dir, st := shipLocalFixRun(t, e, extra...)
			readyCommit := st.Reviewed
			branch := st.Branch
			mainBefore := sh(t, e.primary, "git", "rev-parse", "refs/heads/main")
			_ = os.Remove(filepath.Join(e.fakes, "gh.log"))

			code, out := kingpin(t, "resume", "--run", st.Code)
			if code != 1 || !strings.Contains(out, "or merge main in when the branch conflicts with it") {
				t.Errorf("resume without --fix: exit %d:\n%s", code, out)
			}
			checkLocalOutput(t, out)

			code, out = kingpin(t, "resume", "--run", st.Code, "--fix", "low")
			if code != 0 {
				claudeLog, _ := os.ReadFile(filepath.Join(e.fakes, "claude.log"))
				t.Fatalf("resume --fix low: exit %d:\n%s\nclaude calls:\n%s", code, out, claudeLog)
			}
			if want := "kingpin: reopened run " + st.Code + " after round 1's review: its lead fixes R1-F1 [low]\n"; !strings.Contains(out, want) {
				t.Errorf("the reopen was not printed, want %q:\n%s", want, out)
			}
			checkLocalOutput(t, out)
			st, err := dir.Load()
			if err != nil {
				t.Fatal(err)
			}
			if st.Status != run.Ended || !st.Ready || st.Round != 2 || !strings.Contains(st.Reason, branch+" (local), round 2") {
				t.Fatalf("after the fix: %s, ready %v, round %d: %s\n%s", st.Status, st.Ready, st.Round, st.Reason, out)
			}
			if st.Reopened == nil || *st.Reopened != (review.Ready{Round: 1, Commit: readyCommit}) {
				t.Errorf("Reopened = %+v, want round 1 at %s", st.Reopened, readyCommit)
			}
			head := sh(t, e.primary, "git", "rev-parse", "refs/heads/"+branch)
			if head == readyCommit {
				t.Errorf("refs/heads/%s did not move past %s", branch, readyCommit[:10])
			}
			if err := exec.Command("git", "-C", e.primary, "merge-base", "--is-ancestor", readyCommit, "refs/heads/"+branch).Run(); err != nil {
				t.Errorf("refs/heads/%s does not hold the ready commit %s: %v", branch, readyCommit[:10], err)
			}
			if got := sh(t, e.primary, "git", "rev-parse", "refs/heads/main"); got != mainBefore {
				t.Errorf("refs/heads/main moved from %s to %s", mainBefore, got)
			}
			if _, err := os.Stat(st.Worktree); !os.IsNotExist(err) {
				t.Errorf("the worktree %s is still there: %v", st.Worktree, err)
			}
			if !hasBranch(e.primary, branch) {
				t.Errorf("the branch %s is gone", branch)
			}
			if _, err := os.Stat(filepath.Join(e.fakes, "gh.log")); !os.IsNotExist(err) {
				b, _ := os.ReadFile(filepath.Join(e.fakes, "gh.log"))
				t.Errorf("a local reopen called gh:\n%s", b)
			}
		})
	}
}

// A local run whose branch moved past the ready commit is refused with the
// command that puts it back, and the same resume then reopens the run.
func TestResumeFixRefusesAMovedLocalBranch(t *testing.T) {
	e := newEnv(t)
	t.Setenv("FAKE_LOW", "1")
	sh(t, e.primary, "git", "remote", "remove", "origin")
	dir, st := shipLocalFixRun(t, e)
	readyCommit := st.Reviewed
	branch := st.Branch
	child := sh(t, e.primary, "git", "commit-tree", readyCommit+"^{tree}", "-p", readyCommit, "-m", "moved")
	sh(t, e.primary, "git", "branch", "-f", branch, child)
	before, err := os.ReadFile(dir.File("run.json"))
	if err != nil {
		t.Fatal(err)
	}
	code, out := kingpin(t, "resume", "--run", st.Code, "--fix", "low")
	if code != 1 || !strings.Contains(out, readyCommit[:10]) || !strings.Contains(out, child[:10]) || !strings.Contains(out, "git branch -f "+branch+" "+readyCommit) {
		t.Errorf("resume --fix low: exit %d:\n%s; want exit 1 naming %s, %s and git branch -f", code, out, readyCommit[:10], child[:10])
	}
	checkLocalOutput(t, out)
	after, err := os.ReadFile(dir.File("run.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Errorf("run.json changed:\n%s\nwas\n%s", after, before)
	}
	if _, err := os.Stat(st.Worktree); !os.IsNotExist(err) {
		t.Errorf("a refused fix left the worktree: %v", err)
	}
	sh(t, e.primary, "git", "branch", "-f", branch, readyCommit)
	code, out = kingpin(t, "resume", "--run", st.Code, "--fix", "low")
	if code != 0 {
		claudeLog, _ := os.ReadFile(filepath.Join(e.fakes, "claude.log"))
		t.Fatalf("resume after putting the branch back: exit %d:\n%s\nclaude calls:\n%s", code, out, claudeLog)
	}
	checkLocalOutput(t, out)
	st, err = dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	if st.Status != run.Ended || !st.Ready || st.Round != 2 || st.Reopened == nil || *st.Reopened != (review.Ready{Round: 1, Commit: readyCommit}) {
		t.Errorf("after the fix: %s, ready %v, round %d, Reopened %+v", st.Status, st.Ready, st.Round, st.Reopened)
	}
}

// A local run whose branch moved while checked out in the primary checkout is
// refused with git reset --keep in the primary, which puts the branch back
// while another branch keeps the tweak.
func TestResumeFixRefusesALocalBranchMovedInThePrimary(t *testing.T) {
	e := newEnv(t)
	t.Setenv("FAKE_LOW", "1")
	sh(t, e.primary, "git", "remote", "remove", "origin")
	dir, st := shipLocalFixRun(t, e)
	readyCommit := st.Reviewed
	branch := st.Branch
	sh(t, e.primary, "git", "checkout", "--quiet", branch)
	if err := os.WriteFile(filepath.Join(e.primary, "tweak.txt"), []byte("tweak\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sh(t, e.primary, "git", "add", "tweak.txt")
	sh(t, e.primary, "git", "commit", "--quiet", "-m", "tweak")
	tweak := sh(t, e.primary, "git", "rev-parse", "HEAD")
	primaryPath := worktreePathForBranch(t, e.primary, branch)
	if primaryPath == "" {
		t.Fatalf("git worktree list names no worktree for branch %s", branch)
	}
	before, err := os.ReadFile(dir.File("run.json"))
	if err != nil {
		t.Fatal(err)
	}
	code, out := kingpin(t, "resume", "--run", st.Code, "--fix", "low")
	wantHint := "git -C " + primaryPath + " reset --keep " + readyCommit + " puts it back"
	if code != 1 || !strings.Contains(out, wantHint) || strings.Contains(out, "git branch -f ") {
		t.Errorf("resume --fix low: exit %d:\n%s; want exit 1 naming %q and no git branch -f", code, out, wantHint)
	}
	checkLocalOutput(t, out)
	after, err := os.ReadFile(dir.File("run.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Errorf("run.json changed:\n%s\nwas\n%s", after, before)
	}
	sh(t, e.primary, "git", "branch", "keep-tweak")
	sh(t, e.primary, "git", "-C", primaryPath, "reset", "--keep", readyCommit)
	if got := sh(t, e.primary, "git", "rev-parse", "refs/heads/"+branch); got != readyCommit {
		t.Errorf("refs/heads/%s = %q; want %q", branch, got, readyCommit)
	}
	if got := sh(t, e.primary, "git", "rev-parse", "refs/heads/keep-tweak"); got != tweak {
		t.Errorf("refs/heads/keep-tweak = %q; want %q", got, tweak)
	}
	if got := sh(t, e.primary, "git", "symbolic-ref", "--short", "HEAD"); got != branch {
		t.Errorf("primary checkout is on %q; want %q", got, branch)
	}
}

// A local run whose branch is gone is refused with the command that puts it
// back, and the same resume then reopens the run.
func TestResumeFixRefusesAGoneLocalBranch(t *testing.T) {
	e := newEnv(t)
	t.Setenv("FAKE_LOW", "1")
	sh(t, e.primary, "git", "remote", "remove", "origin")
	dir, st := shipLocalFixRun(t, e)
	readyCommit := st.Reviewed
	branch := st.Branch
	sh(t, e.primary, "git", "branch", "-D", branch)
	before, err := os.ReadFile(dir.File("run.json"))
	if err != nil {
		t.Fatal(err)
	}
	code, out := kingpin(t, "resume", "--run", st.Code, "--fix", "low")
	if code != 1 || !strings.Contains(out, "git branch "+branch+" "+readyCommit) {
		t.Errorf("resume --fix low: exit %d:\n%s; want exit 1 naming git branch %s %s", code, out, branch, readyCommit)
	}
	checkLocalOutput(t, out)
	after, err := os.ReadFile(dir.File("run.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Errorf("run.json changed:\n%s\nwas\n%s", after, before)
	}
	sh(t, e.primary, "git", "branch", branch, readyCommit)
	code, out = kingpin(t, "resume", "--run", st.Code, "--fix", "low")
	if code != 0 {
		claudeLog, _ := os.ReadFile(filepath.Join(e.fakes, "claude.log"))
		t.Fatalf("resume after putting the branch back: exit %d:\n%s\nclaude calls:\n%s", code, out, claudeLog)
	}
	checkLocalOutput(t, out)
	st, err = dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	if st.Status != run.Ended || !st.Ready || st.Round != 2 || st.Reopened == nil || *st.Reopened != (review.Ready{Round: 1, Commit: readyCommit}) {
		t.Errorf("after the fix: %s, ready %v, round %d, Reopened %+v", st.Status, st.Ready, st.Round, st.Reopened)
	}
}

// A local run whose branch was merged into main cannot be reopened.
func TestResumeFixRefusesAMergedLocalRun(t *testing.T) {
	e := newEnv(t)
	t.Setenv("FAKE_LOW", "1")
	sh(t, e.primary, "git", "remote", "remove", "origin")
	dir, st := shipLocalFixRun(t, e)
	readyCommit := st.Reviewed
	branch := st.Branch
	sh(t, e.primary, "git", "merge", "--no-ff", "--quiet", "-m", "merge", branch)
	before, err := os.ReadFile(dir.File("run.json"))
	if err != nil {
		t.Fatal(err)
	}
	code, out := kingpin(t, "resume", "--run", st.Code, "--fix", "low")
	if code != 1 || !strings.Contains(out, "main already holds "+readyCommit[:10]) || !strings.Contains(out, "is merged, so there is nothing to fix") {
		t.Errorf("resume --fix low on a merged local run: exit %d:\n%s", code, out)
	}
	checkLocalOutput(t, out)
	after, err := os.ReadFile(dir.File("run.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Errorf("run.json changed:\n%s\nwas\n%s", after, before)
	}
}

// A local run whose base moved into a conflict reopens on --fix none, the
// lead merges main in, and a review finds it ready again.
func TestResumeFixNoneMergesMainInWhenTheLocalBranchConflicts(t *testing.T) {
	e := newEnv(t)
	sh(t, e.primary, "git", "remote", "remove", "origin")
	t.Setenv("FAKE_MED_AFTER_REOPEN", "1")
	dir, st := shipLocalFixRun(t, e)
	_ = os.Remove(filepath.Join(e.fakes, "gh.log"))
	if err := os.WriteFile(filepath.Join(e.primary, "feature.txt"), []byte("main's own feature\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sh(t, e.primary, "git", "add", "feature.txt")
	sh(t, e.primary, "git", "commit", "--quiet", "-m", "feat: main's own feature")
	main := sh(t, e.primary, "git", "rev-parse", "HEAD")

	code, out := kingpin(t, "resume", "--run", st.Code, "--fix", "none")
	if code != 0 {
		t.Fatalf("resume --fix none: exit %d:\n%s", code, out)
	}
	if want := "kingpin: reopened run " + st.Code + " after round 1's review: its lead merges main in, which the branch conflicts with\n"; !strings.Contains(out, want) {
		t.Errorf("the reopen was not printed, want %q:\n%s", want, out)
	}
	checkLocalOutput(t, out)
	st, err := dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	if st.Status != run.Ended || !st.Ready || st.Round != 2 || st.Conflict != "" {
		t.Fatalf("after the merge: %s, ready %v, round %d, conflict %q: %s\n%s", st.Status, st.Ready, st.Round, st.Conflict, st.Reason, out)
	}
	if err := exec.Command("git", "-C", e.primary, "merge-base", "--is-ancestor", main, "refs/heads/"+st.Branch).Run(); err != nil {
		t.Errorf("the branch does not hold main's %s: %v", main[:10], err)
	}
	if got := sh(t, e.primary, "git", "rev-parse", "refs/heads/main"); got != main {
		t.Errorf("refs/heads/main moved from %s to %s", main, got)
	}
	if _, err := os.Stat(filepath.Join(e.fakes, "gh.log")); !os.IsNotExist(err) {
		b, _ := os.ReadFile(filepath.Join(e.fakes, "gh.log"))
		t.Errorf("a local conflict reopen called gh:\n%s", b)
	}
}
