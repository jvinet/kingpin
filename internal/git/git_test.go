package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// isolate keeps the user's git configuration (hooks, signing, templates) out
// of the test repositories.
func isolate(t *testing.T) {
	t.Helper()
	for k, v := range map[string]string{
		"GIT_CONFIG_GLOBAL": "/dev/null", "GIT_CONFIG_NOSYSTEM": "1",
		"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@example.com",
		"GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@example.com",
	} {
		t.Setenv(k, v)
	}
}

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// origin makes a bare origin with one commit on main, and a primary checkout
// of it.
func origin(t *testing.T) (primary string) {
	t.Helper()
	isolate(t)
	base := t.TempDir()
	bare := filepath.Join(base, "origin.git")
	run(t, base, "init", "--quiet", "--bare", "-b", "main", bare)
	primary = filepath.Join(base, "repo")
	run(t, base, "clone", "--quiet", bare, primary)
	if err := os.WriteFile(filepath.Join(primary, "a.txt"), []byte("a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run(t, primary, "add", "a.txt")
	run(t, primary, "commit", "--quiet", "-m", "init")
	run(t, primary, "push", "--quiet", "origin", "main")
	return primary
}

func commit(t *testing.T, dir, file, msg string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, file), []byte(msg+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "add", file)
	run(t, dir, "commit", "--quiet", "-m", msg)
	return run(t, dir, "rev-parse", "HEAD")
}

func TestWorktreeBranchAndPush(t *testing.T) {
	ctx := context.Background()
	primary := origin(t)
	p := Repo{Dir: primary}
	if got, err := Primary(ctx, primary); err != nil || got != primary {
		t.Fatalf("Primary(primary) = %q, %v", got, err)
	}
	if err := p.Fetch(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	wt := filepath.Join(filepath.Dir(primary), "repo-1-x")
	if err := p.AddWorktree(ctx, wt, "kingpin/1-x", "origin/main"); err != nil {
		t.Fatal(err)
	}
	w := Repo{Dir: wt}
	if got, err := Primary(ctx, wt); err != nil || got != primary {
		t.Fatalf("Primary(worktree) = %q, %v", got, err)
	}
	if b, _ := w.Branch(ctx); b != "kingpin/1-x" {
		t.Fatalf("branch %q", b)
	}
	// A plain `git push` must not aim at main: the branch tracks nothing.
	if out, err := w.Run(ctx, "rev-parse", "--abbrev-ref", "@{upstream}"); err == nil {
		t.Errorf("the new branch tracks %q", out)
	}
	if d, _ := p.CheckedOut(ctx, "kingpin/1-x"); d != wt {
		t.Errorf("CheckedOut = %q", d)
	}
	// Origin has never had the branch, and it has no commits of its own: its
	// base is on origin, so nothing on it is unpushed.
	if n, err := w.Unpushed(ctx, "kingpin/1-x", "main"); err != nil || n != 0 {
		t.Errorf("Unpushed of a new branch = %d, %v; want 0: all it holds is its base, which origin has", n, err)
	}
	// With no base to count from, or one origin does not have, it cannot tell.
	for _, b := range []string{"", "no-such-base"} {
		if n, err := w.Unpushed(ctx, "kingpin/1-x", b); err == nil {
			t.Errorf("Unpushed with base %q = %d, and no error", b, n)
		}
	}
	base := run(t, wt, "rev-parse", "HEAD")
	c1 := commit(t, wt, "b.txt", "feat: b")
	if sha, ok := w.OnBranch(ctx, "origin/main", c1[:7]); !ok || sha != c1 {
		t.Errorf("OnBranch(short of the branch's commit) = %q, %v", sha, ok)
	}
	if _, ok := w.OnBranch(ctx, "origin/main", base); ok {
		t.Error("the base commit counted as on the branch")
	}
	if _, ok := w.OnBranch(ctx, "origin/main", "deadbeef"); ok {
		t.Error("an unknown commit counted as on the branch")
	}
	if cs, err := w.Log(ctx, "origin/main", "HEAD"); err != nil || len(cs) != 1 || cs[0].SHA != c1 || cs[0].Subject != "feat: b" {
		t.Errorf("Log = %+v, %v", cs, err)
	}
	if n, err := w.Unpushed(ctx, "kingpin/1-x", "main"); err != nil || n != 1 {
		t.Errorf("Unpushed before the first push = %d, %v; want 1, the branch's own commit, and not its base", n, err)
	}
	if err := w.Push(ctx, "kingpin/1-x"); err != nil {
		t.Fatal(err)
	}
	if sha, _ := w.RemoteSHA(ctx, "kingpin/1-x"); sha != c1 {
		t.Errorf("RemoteSHA = %q", sha)
	}
	if err := w.Push(ctx, "kingpin/1-x"); err != nil {
		t.Errorf("pushing the same commit again: %v", err)
	}
	c2 := commit(t, wt, "c.txt", "fix: c")
	if n, _ := w.Unpushed(ctx, "kingpin/1-x", "main"); n != 1 {
		t.Errorf("Unpushed = %d", n)
	}
	if ok, _ := w.IsAncestor(ctx, c1, c2); !ok {
		t.Error("c1 is an ancestor of c2")
	}
	if ok, _ := w.IsAncestor(ctx, c2, c1); ok {
		t.Error("c2 is not an ancestor of c1")
	}
	if s, _ := w.Status(ctx); s != "" {
		t.Errorf("status %q", s)
	}
	if err := os.WriteFile(filepath.Join(wt, "scratch"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if s, _ := w.Status(ctx); s != "?? scratch" {
		t.Errorf("status with an untracked file: %q", s)
	}
	if err := p.RemoveWorktree(ctx, wt); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("the worktree is still there: %v", err)
	}
	if !p.BranchExists(ctx, "kingpin/1-x") {
		t.Error("removing the worktree removed the branch")
	}
}

// DeleteBranch deletes a branch only at the commit the caller checked, and
// never one that a worktree has checked out.
func TestDeleteBranch(t *testing.T) {
	ctx := context.Background()
	primary := origin(t)
	p := Repo{Dir: primary}
	if err := p.Fetch(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	wt := filepath.Join(filepath.Dir(primary), "repo-1-x")
	if err := p.AddWorktree(ctx, wt, "kingpin/1-x", "origin/main"); err != nil {
		t.Fatal(err)
	}
	checked := run(t, wt, "rev-parse", "HEAD")
	if err := p.DeleteBranch(ctx, "kingpin/1-x", checked); err == nil {
		t.Error("deleted a branch that a worktree has checked out")
	}
	// The branch moves on after the check.
	tip := commit(t, wt, "b.txt", "feat: b")
	if err := p.RemoveWorktree(ctx, wt); err != nil {
		t.Fatal(err)
	}
	if err := p.DeleteBranch(ctx, "kingpin/1-x", checked); err == nil || !strings.Contains(err.Error(), "not at") {
		t.Errorf("deleting a branch that moved after the check: %v", err)
	}
	if !p.BranchExists(ctx, "kingpin/1-x") {
		t.Fatal("a branch that moved after the check was deleted")
	}
	if err := p.DeleteBranch(ctx, "kingpin/1-x", tip); err != nil {
		t.Fatal(err)
	}
	if p.BranchExists(ctx, "kingpin/1-x") {
		t.Error("the branch is still there")
	}
	if err := p.DeleteBranch(ctx, "kingpin/1-x", tip); err == nil || !strings.Contains(err.Error(), "there is no branch") {
		t.Errorf("deleting a branch that is gone: %v", err)
	}
}

// A push that origin rejects is an error, never forced.
func TestPushNeverForces(t *testing.T) {
	ctx := context.Background()
	primary := origin(t)
	p := Repo{Dir: primary}
	run(t, primary, "checkout", "--quiet", "-b", "b")
	commit(t, primary, "x.txt", "one")
	if err := p.Push(ctx, "b"); err != nil {
		t.Fatal(err)
	}
	run(t, primary, "commit", "--quiet", "--amend", "-m", "one, rewritten")
	if err := p.Push(ctx, "b"); err == nil {
		t.Fatal("a non-fast-forward push succeeded")
	}
}

func TestBranchDetached(t *testing.T) {
	ctx := context.Background()
	primary := origin(t)
	run(t, primary, "checkout", "--quiet", "--detach")
	if b, err := (Repo{Dir: primary}).Branch(ctx); err != nil || b != "" {
		t.Errorf("Branch on a detached HEAD = %q, %v", b, err)
	}
}
