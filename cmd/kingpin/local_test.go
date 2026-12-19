package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jvinet/kingpin/internal/flow"
	"github.com/jvinet/kingpin/internal/run"
)

// stoppedLocalRun writes a stopped local ship run with a worktree of its own
// on branch at main, with no origin.
func stoppedLocalRun(t *testing.T, e *env, id, branch string) (*run.Dir, string) {
	t.Helper()
	wt := filepath.Join(filepath.Dir(e.primary), "repo-"+id)
	sh(t, e.primary, "git", "worktree", "add", "--quiet", "--no-track", "-b", branch, wt, "main")
	dir, err := run.Create(run.Root(), id)
	if err != nil {
		t.Fatal(err)
	}
	st := &run.State{ID: id, Kind: run.KindShip, Publish: run.PublishLocal, Repo: e.primary, Base: "main", Worktree: wt, Branch: branch,
		Status: run.Stopped, Step: flow.StepClarify}
	if err := dir.Save(st); err != nil {
		t.Fatal(err)
	}
	return dir, wt
}

// Canceling a local run removes a clean worktree, keeps its branch, and asks
// origin nothing.
func TestCancelALocalRun(t *testing.T) {
	t.Run("clean, with a commit of its own", func(t *testing.T) {
		e := newEnv(t)
		sh(t, e.primary, "git", "remote", "remove", "origin")
		_, wt := stoppedLocalRun(t, e, "r-local", "kingpin/local")
		if err := os.WriteFile(filepath.Join(wt, "x.txt"), []byte("x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		sh(t, wt, "git", "add", "x.txt")
		sh(t, wt, "git", "commit", "--quiet", "-m", "feat: x")
		commit := sh(t, wt, "git", "rev-parse", "HEAD")
		code, out := kingpin(t, "cancel", "--run", "r-local")
		if code != 0 ||
			!strings.Contains(out, "removed the worktree "+wt+"; the branch kingpin/local holds the work, and stays") ||
			!strings.Contains(out, "the branch kingpin/local holds the work, and stays; to delete it: git branch -D kingpin/local") ||
			strings.Contains(out, "could not tell") {
			t.Errorf("cancel local run: exit %d:\n%s", code, out)
		}
		if _, err := os.Stat(wt); !os.IsNotExist(err) {
			t.Errorf("the worktree is still there: %v", err)
		}
		if !hasBranch(e.primary, "kingpin/local") {
			t.Error("the branch was deleted")
		}
		if got := sh(t, e.primary, "git", "rev-parse", "refs/heads/kingpin/local"); got != commit {
			t.Errorf("the branch is at %q; want %q", got, commit)
		}
	})

	t.Run("dirty", func(t *testing.T) {
		e := newEnv(t)
		sh(t, e.primary, "git", "remote", "remove", "origin")
		_, wt := stoppedLocalRun(t, e, "r-dirty", "kingpin/dirty")
		if err := os.WriteFile(filepath.Join(wt, "scratch.txt"), []byte("scratch\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		code, out := kingpin(t, "cancel", "--run", "r-dirty")
		wantNote := "the branch kingpin/dirty holds the work, and stays, checked out in the worktree " + wt + "; to delete both: git worktree remove --force " + wt + " && git branch -D kingpin/dirty"
		if code != 0 || !strings.Contains(out, "kept the worktree "+wt+": it has uncommitted changes:") || !strings.Contains(out, wantNote) {
			t.Errorf("cancel dirty local run: exit %d:\n%s", code, out)
		}
		if _, err := os.Stat(wt); err != nil {
			t.Errorf("the dirty worktree is gone: %v", err)
		}
		if !hasBranch(e.primary, "kingpin/dirty") {
			t.Error("the dirty run's branch was deleted")
		}
	})

	t.Run("--publish local with an origin that cannot be reached", func(t *testing.T) {
		e := newEnv(t)
		sh(t, e.primary, "git", "config", "remote.origin.url", filepath.Join(t.TempDir(), "missing.git"))
		_, wt := stoppedLocalRun(t, e, "r-origin", "kingpin/origin")
		if err := os.WriteFile(filepath.Join(wt, "x.txt"), []byte("x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		sh(t, wt, "git", "add", "x.txt")
		sh(t, wt, "git", "commit", "--quiet", "-m", "feat: x")
		code, out := kingpin(t, "cancel", "--run", "r-origin")
		if code != 0 ||
			!strings.Contains(out, "removed the worktree "+wt+"; the branch kingpin/origin holds the work, and stays") ||
			!strings.Contains(out, "git branch -D kingpin/origin") ||
			strings.Contains(out, "could not tell") {
			t.Errorf("cancel local run with unreachable origin: exit %d:\n%s", code, out)
		}
		if _, err := os.Stat(wt); !os.IsNotExist(err) {
			t.Errorf("the worktree is still there: %v", err)
		}
		if !hasBranch(e.primary, "kingpin/origin") {
			t.Error("the branch was deleted")
		}
	})
}

// Prune handles a local run's worktree and branch: it removes a clean
// worktree, keeps the branch, and gives the local note for an ended run.
func TestPruneALocalRun(t *testing.T) {
	t.Run("stopped with worktree", func(t *testing.T) {
		p := newPruneEnv(t)
		e := p.env
		sh(t, e.primary, "git", "remote", "remove", "origin")
		dir, wt := stoppedLocalRun(t, e, "r-local", "kingpin/local")
		if err := os.WriteFile(filepath.Join(wt, "x.txt"), []byte("x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		sh(t, wt, "git", "add", "x.txt")
		sh(t, wt, "git", "commit", "--quiet", "-m", "feat: x")
		commit := sh(t, wt, "git", "rev-parse", "HEAD")
		st, err := dir.Load()
		if err != nil {
			t.Fatal(err)
		}
		p.add(st, 2*week)
		dry := "the worktree " + wt + " would be removed; the branch kingpin/local holds the work, and stays"
		code, out := kingpin(t, "prune", "--older-than", "1w", "--incomplete", "--dry-run")
		if code != 0 || !strings.Contains(out, dry) {
			t.Errorf("dry run: exit %d:\n%s\nwant %q", code, out, dry)
		}
		if _, err := os.Stat(wt); err != nil {
			t.Errorf("dry run removed the worktree: %v", err)
		}
		if _, err := os.Stat(dir.Path); err != nil {
			t.Errorf("dry run deleted the run directory: %v", err)
		}
		if !hasBranch(e.primary, "kingpin/local") {
			t.Error("dry run removed the branch")
		}
		code, out = kingpin(t, "prune", "--older-than", "1w", "--incomplete")
		if code != 0 ||
			!strings.Contains(out, "removed the worktree "+wt+"; the branch kingpin/local holds the work, and stays") ||
			!strings.Contains(out, "the branch kingpin/local holds the work, and stays; to delete it: git branch -D kingpin/local") {
			t.Errorf("prune: exit %d:\n%s", code, out)
		}
		if _, err := os.Stat(dir.Path); !os.IsNotExist(err) {
			t.Errorf("the run directory is still there: %v", err)
		}
		if _, err := os.Stat(wt); !os.IsNotExist(err) {
			t.Errorf("the worktree is still there: %v", err)
		}
		if !hasBranch(e.primary, "kingpin/local") {
			t.Error("the branch was deleted")
		}
		if got := sh(t, e.primary, "git", "rev-parse", "refs/heads/kingpin/local"); got != commit {
			t.Errorf("the branch is at %q; want %q", got, commit)
		}
	})

	t.Run("ended, not merged, with no worktree", func(t *testing.T) {
		p := newPruneEnv(t)
		dir := p.add(&run.State{ID: "r-ended", Code: "LCL1", Kind: run.KindShip, Status: run.Ended, Ready: true,
			Publish: run.PublishLocal, Branch: "kingpin/z"}, 2*week)
		code, out := kingpin(t, "prune", "--older-than", "1w")
		want := "the branch kingpin/z holds the work, and stays; to delete it: git branch -D kingpin/z"
		if code != 0 || !strings.Contains(out, want) {
			t.Errorf("prune ended local run: exit %d:\n%s\nwant %q", code, out, want)
		}
		if _, err := os.Stat(dir.Path); !os.IsNotExist(err) {
			t.Errorf("the run directory is still there: %v", err)
		}
	})

	t.Run("ended, a newer run works at its worktree path", func(t *testing.T) {
		p := newPruneEnv(t)
		e := p.env
		sh(t, e.primary, "git", "remote", "remove", "origin")
		sh(t, e.primary, "git", "branch", "kingpin/older", "main")
		newDir, newWT := stoppedLocalRun(t, e, "r-new", "kingpin/new")
		newSt, err := newDir.Load()
		if err != nil {
			t.Fatal(err)
		}
		newSt.Code = "NEW1"
		oldDir := p.add(&run.State{ID: "r-old", Code: "OLD1", Kind: run.KindShip, Status: run.Ended, Ready: true,
			Publish: run.PublishLocal, Branch: "kingpin/older", Worktree: newWT}, 2*week)
		p.add(newSt, time.Hour)
		want := "the branch kingpin/older holds the work, and stays; to delete it: git branch -D kingpin/older"
		for _, args := range [][]string{
			{"prune", "--older-than", "1w", "--dry-run"},
			{"prune", "--older-than", "1w"},
		} {
			code, out := kingpin(t, args...)
			if code != 0 || !strings.Contains(out, want) {
				t.Errorf("%v: exit %d:\n%s\nwant %q", args, code, out, want)
			}
			for _, line := range strings.Split(out, "\n") {
				if strings.Contains(line, "git worktree remove") {
					t.Errorf("%v: output names git worktree remove: %q", args, line)
				}
			}
		}
		if _, err := os.Stat(oldDir.Path); !os.IsNotExist(err) {
			t.Errorf("OLD's run directory is still there: %v", err)
		}
		if _, err := os.Stat(newDir.Path); err != nil {
			t.Errorf("NEW's run directory is gone: %v", err)
		}
		if _, err := os.Stat(newWT); err != nil {
			t.Errorf("NEW's worktree is gone: %v", err)
		}
		if !hasBranch(e.primary, "kingpin/older") {
			t.Error("the branch kingpin/older is gone")
		}
	})

	t.Run("stopped, a newer run works at its worktree path", func(t *testing.T) {
		p := newPruneEnv(t)
		e := p.env
		sh(t, e.primary, "git", "remote", "remove", "origin")
		sh(t, e.primary, "git", "branch", "kingpin/older", "main")
		newDir, newWT := stoppedLocalRun(t, e, "r-new", "kingpin/new")
		newSt, err := newDir.Load()
		if err != nil {
			t.Fatal(err)
		}
		newSt.Code = "NEW2"
		oldDir := p.add(&run.State{ID: "r-old", Code: "OLD2", Kind: run.KindShip, Status: run.Stopped,
			Publish: run.PublishLocal, Branch: "kingpin/older", Worktree: newWT}, 2*week)
		p.add(newSt, time.Hour)
		code, out := kingpin(t, "prune", "--older-than", "1w", "--incomplete")
		for _, want := range []string{
			"left the worktree " + newWT + " to run NEW2, which works in it",
			"the branch kingpin/older holds the work, and stays; to delete it: git branch -D kingpin/older",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("prune: exit %d:\n%s\nwant %q", code, out, want)
			}
		}
		for _, line := range strings.Split(out, "\n") {
			if strings.Contains(line, "git worktree remove") {
				t.Errorf("prune output names git worktree remove: %q", line)
			}
		}
		if _, err := os.Stat(oldDir.Path); !os.IsNotExist(err) {
			t.Errorf("OLD's run directory is still there: %v", err)
		}
		if _, err := os.Stat(newWT); err != nil {
			t.Errorf("NEW's worktree is gone: %v", err)
		}
	})

	t.Run("ended, merged", func(t *testing.T) {
		p := newPruneEnv(t)
		dir := p.add(&run.State{ID: "r-merged", Code: "MRG1", Kind: run.KindShip, Status: run.Ended, Ready: true,
			Publish: run.PublishLocal, Branch: "kingpin/m",
			Merged: &run.Merge{At: time.Now(), Base: "main", Commit: "123", Method: "merge"}}, 2*week)
		code, out := kingpin(t, "prune", "--older-than", "1w")
		if code != 0 || strings.Contains(out, "git branch -D") || strings.Contains(out, "kingpin/m") {
			t.Errorf("prune merged local run: exit %d:\n%s", code, out)
		}
		if _, err := os.Stat(dir.Path); !os.IsNotExist(err) {
			t.Errorf("the run directory is still there: %v", err)
		}
	})
}
