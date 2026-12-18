package main

import (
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
			if status := sh(t, e.primary, "git", "status", "--porcelain"); status != "?? notes.txt" {
				t.Errorf("the primary checkout's status = %q, want ?? notes.txt", status)
			}
			if b, err := os.ReadFile(notes); err != nil || string(b) != "notes\n" {
				t.Errorf("notes.txt = %q, %v; want notes", b, err)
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
