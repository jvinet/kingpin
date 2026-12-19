package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jvinet/kingpin/internal/flow"
	"github.com/jvinet/kingpin/internal/run"
)

// localShipToReady ships a local issue to a ready verdict in round 1. It
// removes origin unless the caller set it up another way, such as pointing it
// at a missing path.
func localShipToReady(t *testing.T, e *env, args ...string) (*run.Dir, *run.State) {
	t.Helper()
	if out, err := exec.Command("git", "-C", e.primary, "config", "--get", "remote.origin.url").Output(); err == nil {
		if strings.TrimSpace(string(out)) == "https://github.com/o/r.git" {
			sh(t, e.primary, "git", "remote", "remove", "origin")
		}
	}
	issue := filepath.Join(t.TempDir(), "issue.md")
	if err := os.WriteFile(issue, []byte("Add the feature\n\nThe repository needs feature.txt.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	shipArgs := append([]string{"ship", "--file", issue, "--lead", "claude:opus:high", "--reviewer", "claude:sonnet", "--checks-settle", "5s"}, args...)
	if code, out := kingpin(t, shipArgs...); code != 0 {
		t.Fatalf("ship: exit %d:\n%s", code, out)
	}
	dir, st := onlyRun(t)
	if st.Status != run.Ended || !st.Ready || st.Reviewed == "" {
		t.Fatalf("status %s, ready %v, reviewed %q: %s", st.Status, st.Ready, st.Reviewed, st.Reason)
	}
	return dir, st
}

// The view's :merge on a local run fast-forwards main in the primary
// checkout to a merge commit, deletes the run's branch, records the merge,
// and leaves an untracked file alone.
func TestTheViewMergesALocalRun(t *testing.T) {
	for _, c := range []struct {
		name          string
		missingOrigin bool
	}{
		{"no remote", false},
		{"unreachable remote", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			var args []string
			var missing string
			if c.missingOrigin {
				sh(t, e.primary, "git", "config", "--unset", "url."+e.origin+".insteadOf")
				missing = filepath.Join(t.TempDir(), "missing.git")
				sh(t, e.primary, "git", "config", "remote.origin.url", missing)
				args = []string{"--publish", "local"}
			}
			dir, st := localShipToReady(t, e, args...)
			_ = os.Remove(filepath.Join(e.fakes, "gh.log"))
			oldMain := sh(t, e.primary, "git", "rev-parse", "refs/heads/main")
			notes := filepath.Join(e.primary, "notes.txt")
			if err := os.WriteFile(notes, []byte("notes\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			readme := filepath.Join(e.primary, "README.md")
			f, err := os.OpenFile(readme, os.O_APPEND|os.O_WRONLY, 0o600)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.WriteString("appended line\n"); err != nil {
				t.Fatal(err)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
			fg, lock := openBranchForeground(t, dir)
			if got, err := fg.baseCheckout(); err != nil || got != e.primary {
				t.Errorf("baseCheckout = %q, %v; want %q, nil", got, err, e.primary)
			}
			said, err := fg.merge()
			if err != nil {
				t.Fatalf("merge: %v", err)
			}
			main := sh(t, e.primary, "git", "rev-parse", "refs/heads/main")
			what := st.Branch + " into main by merge, as " + main[:10]
			if said != "Merged "+what+"." {
				t.Errorf("said %q, want %q", said, "Merged "+what+".")
			}
			parents := strings.Fields(sh(t, e.primary, "git", "rev-list", "--parents", "-n", "1", "main"))
			if len(parents) != 3 || parents[0] != main || parents[1] != oldMain || parents[2] != st.Reviewed {
				t.Errorf("main's parents = %v; want %s %s %s", parents, main, oldMain, st.Reviewed)
			}
			wantBody := "Merge branch '" + st.Branch + "' into main\n\n" + st.Done.Title
			if got := sh(t, e.primary, "git", "log", "-1", "--format=%B", "main"); got != wantBody {
				t.Errorf("main's message = %q, want %q", got, wantBody)
			}
			if _, err := os.Stat(filepath.Join(e.primary, "feature.txt")); err != nil {
				t.Errorf("the primary checkout lacks feature.txt: %v", err)
			}
			statusOut, err := exec.Command("git", "-C", e.primary, "status", "--porcelain").Output()
			if err != nil {
				t.Fatal(err)
			}
			if got, want := string(statusOut), " M README.md\n?? notes.txt\n"; got != want {
				t.Errorf("the primary checkout's status = %q, want %q", got, want)
			}
			if b, err := os.ReadFile(notes); err != nil || string(b) != "notes\n" {
				t.Errorf("notes.txt = %q, %v; want notes", b, err)
			}
			if b, err := os.ReadFile(readme); err != nil || !strings.Contains(string(b), "appended line\n") {
				t.Errorf("README.md = %q, %v; want the appended line", b, err)
			}
			if hasBranch(e.primary, st.Branch) {
				t.Errorf("the branch %s is still there", st.Branch)
			}
			merged, err := dir.Load()
			if err != nil {
				t.Fatal(err)
			}
			if merged.Merged == nil || merged.Merged.Base != "main" || merged.Merged.Commit != main || merged.Merged.Method != "merge" || merged.Reason != "merged: "+what {
				t.Errorf("recorded merge %+v, reason %q; want commit %s and reason %q", merged.Merged, merged.Reason, main, "merged: "+what)
			}
			if _, err := fg.merge(); err == nil || !strings.Contains(err.Error(), "is merged") {
				t.Errorf("a second merge: %v", err)
			}
			lock.Release()
			if code, out := kingpin(t, "status", "--run", st.Code); code != 0 || !strings.Contains(out, "merged: "+what) {
				t.Errorf("status: exit %d:\n%s", code, out)
			}
			if code, out := kingpin(t, "resume", "--run", st.Code, "--fix", "all"); code != 1 || !strings.Contains(out, "is merged ("+st.Branch+" into main), so there is nothing to reopen") {
				t.Errorf("resume --fix: exit %d:\n%s", code, out)
			}
			if _, err := os.Stat(filepath.Join(e.fakes, "gh.log")); !os.IsNotExist(err) {
				b, _ := os.ReadFile(filepath.Join(e.fakes, "gh.log"))
				t.Errorf("a local merge called gh:\n%s", b)
			}
			if c.missingOrigin {
				if got := sh(t, e.primary, "git", "config", "--get", "remote.origin.url"); got != missing {
					t.Errorf("origin URL = %q, want %q", got, missing)
				}
				if _, err := os.Stat(missing); !os.IsNotExist(err) {
					t.Errorf("the merge created %s: %v", missing, err)
				}
			}
		})
	}
}

// With no worktree holding main, :merge moves refs/heads/main and leaves the
// detached primary checkout where it is.
func TestTheViewMergesALocalRunThatNoWorktreeHasCheckedOut(t *testing.T) {
	e := newEnv(t)
	dir, _ := localShipToReady(t, e)
	oldHead := sh(t, e.primary, "git", "rev-parse", "HEAD")
	sh(t, e.primary, "git", "checkout", "--quiet", "--detach")
	fg, lock := openBranchForeground(t, dir)
	defer lock.Release()
	if got, err := fg.baseCheckout(); err != nil || got != "" {
		t.Errorf("baseCheckout on a detached primary = %q, %v; want \"\", nil", got, err)
	}
	if _, err := fg.merge(); err != nil {
		t.Fatalf("merge: %v", err)
	}
	merged, err := dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	if merged.Merged == nil {
		t.Fatal("the run records no merge")
	}
	main := sh(t, e.primary, "git", "rev-parse", "refs/heads/main")
	if main != merged.Merged.Commit || main == oldHead {
		t.Errorf("refs/heads/main = %q, want the merge commit %q", main, merged.Merged.Commit)
	}
	if head := sh(t, e.primary, "git", "rev-parse", "HEAD"); head != oldHead {
		t.Errorf("primary HEAD = %q, want %q", head, oldHead)
	}
	if _, err := os.Stat(filepath.Join(e.primary, "feature.txt")); !os.IsNotExist(err) {
		t.Errorf("the detached primary checkout gained feature.txt: %v", err)
	}
	checkout, err := flow.BaseCheckout(t.Context(), merged, flow.Defaults(nil))
	if err != nil || checkout != "" {
		t.Errorf("BaseCheckout = %q, %v; want \"\", nil", checkout, err)
	}
}

// :merge refuses while a worktree has main in a stopped rebase, and succeeds
// once it is aborted and gone.
func TestTheViewRefusesToMergeALocalRunDuringARebase(t *testing.T) {
	e := newEnv(t)
	dir, st := localShipToReady(t, e)
	sh(t, e.primary, "git", "checkout", "--quiet", "--detach")
	wt := filepath.Join(filepath.Dir(e.primary), "repo-rebase-main")
	sh(t, e.primary, "git", "worktree", "add", "--quiet", wt, "main")
	if err := os.WriteFile(filepath.Join(wt, "conflict.txt"), []byte("main side\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sh(t, wt, "git", "add", "conflict.txt")
	sh(t, wt, "git", "commit", "--quiet", "-m", "main side")
	sh(t, wt, "git", "checkout", "--quiet", "-b", "other", "main~1")
	if err := os.WriteFile(filepath.Join(wt, "conflict.txt"), []byte("other side\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sh(t, wt, "git", "add", "conflict.txt")
	sh(t, wt, "git", "commit", "--quiet", "-m", "other side")
	sh(t, wt, "git", "checkout", "--quiet", "main")
	if err := exec.Command("git", "-C", wt, "rebase", "other").Run(); err == nil {
		t.Fatal("git rebase other did not stop on the conflict")
	}
	mainBefore := sh(t, e.primary, "git", "rev-parse", "refs/heads/main")
	fg, lock := openBranchForeground(t, dir)
	defer lock.Release()
	if _, err := fg.merge(); err == nil || !strings.Contains(err.Error(), wt) || !strings.Contains(err.Error(), "finish or abort what is under way there") {
		t.Errorf("merge during a rebase: %v; want an error naming %s and finish or abort what is under way there", err, wt)
	}
	if got := sh(t, e.primary, "git", "rev-parse", "refs/heads/main"); got != mainBefore {
		t.Errorf("refs/heads/main moved from %s to %s", mainBefore, got)
	}
	if merged, _ := dir.Load(); merged.Merged != nil {
		t.Errorf("a refused merge recorded %+v", merged.Merged)
	}
	if !hasBranch(e.primary, st.Branch) {
		t.Error("the run's branch was deleted")
	}
	sh(t, wt, "git", "rebase", "--abort")
	sh(t, e.primary, "git", "worktree", "remove", "--force", wt)
	if _, err := fg.merge(); err != nil {
		t.Fatalf("merge after aborting the rebase: %v", err)
	}
	if merged, _ := dir.Load(); merged.Merged == nil {
		t.Error("the merge was not recorded after the rebase was aborted")
	}
}

// :merge refuses over an untracked file in the primary checkout, and succeeds
// once it is removed.
func TestTheViewRefusesToMergeALocalRunOverAnUntrackedFile(t *testing.T) {
	e := newEnv(t)
	dir, st := localShipToReady(t, e)
	mainBefore := sh(t, e.primary, "git", "rev-parse", "refs/heads/main")
	feature := filepath.Join(e.primary, "feature.txt")
	if err := os.WriteFile(feature, []byte("mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fg, lock := openBranchForeground(t, dir)
	defer lock.Release()
	if _, err := fg.merge(); err == nil || !strings.Contains(err.Error(), "fast-forwarding main in "+e.primary) || !strings.Contains(err.Error(), "kingpin moved no branch") {
		t.Errorf("merge over an untracked file: %v; want fast-forwarding main in %s and kingpin moved no branch", err, e.primary)
	}
	if got := sh(t, e.primary, "git", "rev-parse", "refs/heads/main"); got != mainBefore {
		t.Errorf("refs/heads/main moved from %s to %s", mainBefore, got)
	}
	if merged, _ := dir.Load(); merged.Merged != nil {
		t.Errorf("a refused merge recorded %+v", merged.Merged)
	}
	if b, err := os.ReadFile(feature); err != nil || string(b) != "mine\n" {
		t.Errorf("feature.txt = %q, %v; want mine", b, err)
	}
	if !hasBranch(e.primary, st.Branch) {
		t.Error("the run's branch was deleted")
	}
	if err := os.Remove(feature); err != nil {
		t.Fatal(err)
	}
	if _, err := fg.merge(); err != nil {
		t.Fatalf("merge after removing the untracked file: %v", err)
	}
	if merged, _ := dir.Load(); merged.Merged == nil {
		t.Error("the merge was not recorded after the file was removed")
	}
}

// :merge refuses while the primary checkout has a rebase stopped on main,
// and a resolved rebase continues normally afterward.
func TestTheViewRefusesToMergeALocalRunDuringARebaseInThePrimary(t *testing.T) {
	e := newEnv(t)
	dir, st := localShipToReady(t, e)
	sh(t, e.primary, "git", "checkout", "--quiet", "-b", "other")
	readme := filepath.Join(e.primary, "README.md")
	if err := os.WriteFile(readme, []byte("other side\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sh(t, e.primary, "git", "add", "README.md")
	sh(t, e.primary, "git", "commit", "--quiet", "-m", "other: readme")
	sh(t, e.primary, "git", "checkout", "--quiet", "main")
	if err := os.WriteFile(readme, []byte("main side\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sh(t, e.primary, "git", "add", "README.md")
	sh(t, e.primary, "git", "commit", "--quiet", "-m", "main: readme")
	mainBefore := sh(t, e.primary, "git", "rev-parse", "refs/heads/main")
	if err := exec.Command("git", "-C", e.primary, "rebase", "other").Run(); err == nil {
		t.Fatal("git rebase other did not stop on the conflict")
	}
	if status := sh(t, e.primary, "git", "status"); !strings.Contains(status, "rebase") {
		t.Fatalf("git status does not show a rebase in progress:\n%s", status)
	}
	fg, lock := openBranchForeground(t, dir)
	defer lock.Release()
	if _, err := fg.merge(); err == nil || !strings.Contains(err.Error(), e.primary) || !strings.Contains(err.Error(), "finish or abort what is under way there") {
		t.Errorf("merge during a rebase in the primary = %v; want an error naming %s and finish or abort what is under way there", err, e.primary)
	}
	if got := sh(t, e.primary, "git", "rev-parse", "refs/heads/main"); got != mainBefore {
		t.Errorf("refs/heads/main moved from %s to %s", mainBefore, got)
	}
	if merged, _ := dir.Load(); merged.Merged != nil {
		t.Errorf("a refused merge recorded %+v", merged.Merged)
	}
	if !hasBranch(e.primary, st.Branch) {
		t.Error("the run's branch was deleted")
	}
	if err := os.WriteFile(readme, []byte("resolved\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sh(t, e.primary, "git", "add", "README.md")
	cmd := exec.Command("git", "-C", e.primary, "rebase", "--continue")
	cmd.Env = append(os.Environ(), "GIT_EDITOR=true")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git rebase --continue: %v: %s", err, out)
	}
	if err := exec.Command("git", "-C", e.primary, "merge-base", "--is-ancestor", "other", "refs/heads/main").Run(); err != nil {
		t.Errorf("refs/heads/main does not have other as an ancestor after the rebase: %v", err)
	}
}

// A local run already merged into main by hand, with its branch gone, is
// recorded as found with no hint.
func TestTheViewRecordsALocalRunMergedByHand(t *testing.T) {
	e := newEnv(t)
	dir, st := localShipToReady(t, e)
	sh(t, e.primary, "git", "merge", "--no-ff", "-m", "merge by hand", st.Branch)
	sh(t, e.primary, "git", "branch", "-D", st.Branch)
	main := sh(t, e.primary, "git", "rev-parse", "refs/heads/main")
	fg, lock := openBranchForeground(t, dir)
	defer lock.Release()
	said, err := fg.merge()
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	if want := st.Branch + " was already merged into main: the run records it."; said != want {
		t.Errorf("said %q, want %q", said, want)
	}
	merged, err := dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	if merged.Merged == nil || merged.Merged.Method != "" || merged.Merged.Commit != "" {
		t.Errorf("recorded merge %+v; want no method or commit", merged.Merged)
	}
	if got := sh(t, e.primary, "git", "rev-parse", "refs/heads/main"); got != main {
		t.Errorf("refs/heads/main moved from %s to %s", main, got)
	}
}

// A local run whose worktree was kept with the branch checked out merges
// into main, then warns that the branch could not be deleted.
func TestTheViewMergesALocalRunWhoseWorktreeWasKept(t *testing.T) {
	e := newEnv(t)
	dir, st := localShipToReady(t, e)
	oldMain := sh(t, e.primary, "git", "rev-parse", "refs/heads/main")
	sh(t, e.primary, "git", "worktree", "add", st.Worktree, st.Branch)
	scratch := filepath.Join(st.Worktree, "scratch.txt")
	if err := os.WriteFile(scratch, []byte("scratch\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fg, lock := openBranchForeground(t, dir)
	defer lock.Release()
	said, err := fg.merge()
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	main := sh(t, e.primary, "git", "rev-parse", "refs/heads/main")
	parents := strings.Fields(sh(t, e.primary, "git", "rev-list", "--parents", "-n", "1", "main"))
	if len(parents) != 3 || parents[0] != main || parents[1] != oldMain || parents[2] != st.Reviewed {
		t.Errorf("main's parents = %v; want %s %s %s", parents, main, oldMain, st.Reviewed)
	}
	wtPath := worktreePathForBranch(t, e.primary, st.Branch)
	if wtPath == "" {
		t.Fatalf("git worktree list names no worktree for branch %s", st.Branch)
	}
	if wtPath != st.Worktree {
		t.Logf("git worktree list prints %q for branch %s; run.json has %q", wtPath, st.Branch, st.Worktree)
	}
	wantHint := "the worktree " + wtPath + " has it checked out: git worktree remove --force " + wtPath + " && git branch -D " + st.Branch + " deletes both, and every file in " + wtPath + " that is not committed."
	if !strings.Contains(said, " Deleting the branch "+st.Branch+" then failed:") || !strings.HasSuffix(said, " "+wantHint) {
		t.Errorf("said %q; want the branch deletion failure and hint %q", said, wantHint)
	}
	if strings.Contains(said, "; git branch -D ") {
		t.Errorf("said %q; want no bare git branch -D hint while a worktree holds the branch", said)
	}
	evs, err := dir.Events()
	if err != nil {
		t.Fatal(err)
	}
	var warning string
	for _, ev := range evs {
		if ev.Kind == flow.KindWarning && strings.HasPrefix(ev.Text, "deleting the branch "+st.Branch+" after the merge failed:") {
			warning = ev.Text
		}
	}
	if warning == "" || !strings.Contains(warning, "worktree") {
		t.Errorf("warning = %q; want deleting the branch failure naming git's worktree reason", warning)
	}
	if got := sh(t, e.primary, "git", "rev-parse", "refs/heads/"+st.Branch); got != st.Reviewed {
		t.Errorf("refs/heads/%s = %q, want %q", st.Branch, got, st.Reviewed)
	}
	if b, err := os.ReadFile(scratch); err != nil || string(b) != "scratch\n" {
		t.Errorf("scratch.txt = %q, %v; want scratch", b, err)
	}
	merged, err := dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	if merged.Merged == nil || merged.Merged.Method != "merge" {
		t.Errorf("recorded merge = %+v; want method merge", merged.Merged)
	}
	sh(t, e.primary, "git", "worktree", "remove", "--force", wtPath)
	sh(t, e.primary, "git", "branch", "-D", st.Branch)
	if hasBranch(e.primary, st.Branch) {
		t.Errorf("branch %s is still there after the hinted git branch -D", st.Branch)
	}
	if _, err := os.Stat(wtPath); !os.IsNotExist(err) {
		t.Errorf("worktree directory %s is still there after the hinted git worktree remove: %v", wtPath, err)
	}
}

// A local run whose reviewed commit is no longer in the repository is refused
// before the base moves, as kingpin merges only that commit.
func TestTheViewRefusesToMergeALocalRunWhoseReviewedCommitIsGone(t *testing.T) {
	e := newEnv(t)
	dir, st := localShipToReady(t, e)
	oldMain := sh(t, e.primary, "git", "rev-parse", "refs/heads/main")
	sh(t, e.primary, "git", "branch", "-D", st.Branch)
	sh(t, e.primary, "git", "reflog", "expire", "--expire=now", "--all")
	sh(t, e.primary, "git", "gc", "--prune=now", "--quiet")
	if err := exec.Command("git", "-C", e.primary, "cat-file", "-e", st.Reviewed).Run(); err == nil {
		t.Fatalf("the reviewed commit %s is still in the repository", st.Reviewed)
	}
	fg, lock := openBranchForeground(t, dir)
	defer lock.Release()
	_, err := fg.merge()
	want := fmt.Sprintf("%s, the commit round %d's review read, is not in this repository, and kingpin merges only that commit: the run cannot be merged. kingpin ship starts a new run", st.Reviewed[:10], st.Round)
	if err == nil || err.Error() != want {
		t.Fatalf("merge error = %v; want %q", err, want)
	}
	if got := sh(t, e.primary, "git", "rev-parse", "refs/heads/main"); got != oldMain {
		t.Errorf("refs/heads/main moved from %s to %s", oldMain, got)
	}
	loaded, err := dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Merged != nil {
		t.Errorf("recorded merge = %+v; want none", loaded.Merged)
	}
}

// A local run whose moved branch is not checked out in its old worktree is
// refused with the command that moves only that branch, leaving the worktree's
// newer branch and files alone.
func TestTheViewRefusesToMergeALocalRunWhoseOldPathHoldsAnotherBranch(t *testing.T) {
	e := newEnv(t)
	dir, st := localShipToReady(t, e)
	oldMain := sh(t, e.primary, "git", "rev-parse", "refs/heads/main")
	sh(t, e.primary, "git", "worktree", "add", "-b", "kingpin/newer", st.Worktree, "main")
	if err := os.WriteFile(filepath.Join(st.Worktree, "newer.txt"), []byte("newer\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sh(t, st.Worktree, "git", "add", "newer.txt")
	sh(t, st.Worktree, "git", "commit", "--quiet", "-m", "newer")
	newerHead := sh(t, st.Worktree, "git", "rev-parse", "HEAD")
	child := sh(t, e.primary, "git", "commit-tree", st.Reviewed+"^{tree}", "-p", st.Reviewed, "-m", "moved")
	sh(t, e.primary, "git", "branch", "-f", st.Branch, child)
	fg, lock := openBranchForeground(t, dir)
	defer lock.Release()
	_, err := fg.merge()
	hint := "git branch -f " + st.Branch + " " + st.Reviewed + " puts it back"
	wantEnd := "Keep what differs on a branch of its own, then " + hint + ", or kingpin review " + st.Branch + " --base main starts a new run on the branch as it is now"
	if err == nil || !strings.HasSuffix(err.Error(), wantEnd) {
		t.Fatalf("merge error = %v; want suffix %q", err, wantEnd)
	}
	if strings.Contains(err.Error(), "reset --keep") {
		t.Errorf("merge error = %q; want no reset --keep", err)
	}
	sh(t, e.primary, "git", "branch", "-f", st.Branch, st.Reviewed)
	if got := sh(t, e.primary, "git", "rev-parse", "refs/heads/"+st.Branch); got != st.Reviewed {
		t.Errorf("refs/heads/%s = %q; want %q", st.Branch, got, st.Reviewed)
	}
	if got := sh(t, e.primary, "git", "rev-parse", "refs/heads/kingpin/newer"); got != newerHead {
		t.Errorf("refs/heads/kingpin/newer = %q; want %q", got, newerHead)
	}
	if b, err := os.ReadFile(filepath.Join(st.Worktree, "newer.txt")); err != nil || string(b) != "newer\n" {
		t.Errorf("newer.txt = %q, %v; want newer", b, err)
	}
	if got := sh(t, e.primary, "git", "rev-parse", "refs/heads/main"); got != oldMain {
		t.Errorf("refs/heads/main moved from %s to %s", oldMain, got)
	}
}

// worktreePathForBranch reads git worktree list --porcelain and returns the
// path of the worktree that has branch checked out.
func worktreePathForBranch(t *testing.T, dir, branch string) string {
	t.Helper()
	var cur, found string
	for _, line := range strings.Split(sh(t, dir, "git", "worktree", "list", "--porcelain"), "\n") {
		if path, ok := strings.CutPrefix(line, "worktree "); ok {
			cur = path
			continue
		}
		if line == "branch refs/heads/"+branch {
			found = cur
		}
	}
	return found
}

// baseCheckout returns the error of a run.json it cannot read.
func TestBaseCheckoutFailsWhenRunJSONDoesNotRead(t *testing.T) {
	e := newEnv(t)
	dir, _ := stoppedLocalRun(t, e, "r-broken", "kingpin/broken")
	if err := os.WriteFile(dir.File("run.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, want := dir.Load()
	if want == nil {
		t.Fatal("dir.Load read the broken run.json")
	}
	fg := &foreground{ctx: t.Context(), dir: dir, deps: loopDeps(nil, nil)}
	got, err := fg.baseCheckout()
	if got != "" || err == nil || err.Error() != want.Error() {
		t.Errorf("baseCheckout = %q, %v; want \"\", %v", got, err, want)
	}
}

// baseCheckout refuses once the view is closing.
func TestBaseCheckoutRefusesWhileTheViewCloses(t *testing.T) {
	e := newEnv(t)
	t.Run("closed", func(t *testing.T) {
		dir, _ := stoppedLocalRun(t, e, "r-closed", "kingpin/closed")
		fg := &foreground{ctx: t.Context(), dir: dir, deps: loopDeps(nil, nil)}
		fg.mu.Lock()
		fg.closed = true
		fg.mu.Unlock()
		got, err := fg.baseCheckout()
		if got != "" || err == nil || err.Error() != "the view is closing" {
			t.Errorf("baseCheckout with the view closed = %q, %v; want \"\", the view is closing", got, err)
		}
	})
	t.Run("context canceled", func(t *testing.T) {
		dir, _ := stoppedLocalRun(t, e, "r-canceled", "kingpin/canceled")
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		fg := &foreground{ctx: ctx, dir: dir, deps: loopDeps(nil, nil)}
		got, err := fg.baseCheckout()
		if got != "" || err == nil || err.Error() != "the view is closing" {
			t.Errorf("baseCheckout with a canceled context = %q, %v; want \"\", the view is closing", got, err)
		}
	})
}
