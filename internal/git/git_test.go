package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/jvinet/kingpin/internal/review"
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

// A branch named main is still main when a tag has the same name.
func TestBranchNameDespiteATagOfTheSameName(t *testing.T) {
	ctx := context.Background()
	dir := localRepo(t)
	run(t, dir, "tag", "main", "HEAD")
	if got, err := (Repo{Dir: dir}).Branch(ctx); err != nil || got != "main" {
		t.Errorf("Branch with a tag named main = %q, %v; want main, nil", got, err)
	}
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

func TestAhead(t *testing.T) {
	ctx := context.Background()
	primary := origin(t)
	r := Repo{Dir: primary}
	if err := r.Fetch(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	run(t, primary, "checkout", "--quiet", "-b", "topic")
	if n, err := r.Ahead(ctx, "origin/main", "HEAD"); err != nil || n != 0 {
		t.Errorf("Ahead at the base = %d, %v; want 0, nil", n, err)
	}
	commit(t, primary, "b.txt", "one")
	commit(t, primary, "c.txt", "two")
	if n, err := r.Ahead(ctx, "origin/main", "HEAD"); err != nil || n != 2 {
		t.Errorf("Ahead after two commits = %d, %v; want 2, nil", n, err)
	}
	if n, err := r.Ahead(ctx, "nope", "HEAD"); err == nil {
		t.Errorf("Ahead with a bad base = %d, nil; want an error", n)
	}
}

func TestMessages(t *testing.T) {
	ctx := context.Background()
	primary := origin(t)
	r := Repo{Dir: primary}
	base := run(t, primary, "rev-parse", "HEAD")

	t.Setenv("GIT_AUTHOR_DATE", "2026-01-01T00:00:00Z")
	t.Setenv("GIT_COMMITTER_DATE", "2026-01-01T00:00:00Z")
	run(t, primary, "checkout", "--quiet", "-b", "one")
	if err := os.WriteFile(filepath.Join(primary, "b.txt"), []byte("b\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run(t, primary, "add", "b.txt")
	run(t, primary, "commit", "--quiet", "-m", "feat: one", "-m", "Why one.", "-m", "Second paragraph.")
	c1 := run(t, primary, "rev-parse", "HEAD")

	t.Setenv("GIT_AUTHOR_DATE", "2026-01-01T00:00:01Z")
	t.Setenv("GIT_COMMITTER_DATE", "2026-01-01T00:00:01Z")
	run(t, primary, "checkout", "--quiet", "main")
	run(t, primary, "checkout", "--quiet", "-b", "two")
	c2 := commit(t, primary, "c.txt", "feat: two")
	run(t, primary, "checkout", "--quiet", "one")
	run(t, primary, "merge", "--quiet", "--no-ff", "-m", "merge two", "two")

	msgs, err := r.Messages(ctx, base, "one")
	want := []Message{
		{SHA: c1, Subject: "feat: one", Body: "Why one.\n\nSecond paragraph."},
		{SHA: c2, Subject: "feat: two", Body: ""},
	}
	if err != nil || !reflect.DeepEqual(msgs, want) {
		t.Errorf("Messages = %+v, %v; want %+v", msgs, err, want)
	}
	if len(msgs) > 1 && strings.HasPrefix(msgs[1].SHA, "\n") {
		t.Errorf("the second SHA has a leading newline: %q", msgs[1].SHA)
	}
	if msgs, err := r.Messages(ctx, base, base); err != nil || msgs != nil {
		t.Errorf("Messages of an empty range = %+v, %v; want nil, nil", msgs, err)
	}
	if msgs, err := r.Messages(ctx, "nope", "HEAD"); err == nil {
		t.Errorf("Messages with a bad from = %+v, nil; want an error", msgs)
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

func TestBlame(t *testing.T) {
	ctx := context.Background()
	isolate(t)
	dir := t.TempDir()
	run(t, dir, "init", "--quiet", "-b", "main")
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	commitFile := func(msg string) string {
		t.Helper()
		run(t, dir, "add", "f.txt")
		run(t, dir, "commit", "--quiet", "-m", msg)
		return run(t, dir, "rev-parse", "HEAD")
	}
	want := func(commit, path string, n int, wantSHA string) {
		t.Helper()
		got, err := (Repo{Dir: dir}).Blame(ctx, commit, path, n)
		if err != nil || got != wantSHA {
			t.Errorf("Blame(%s, %s, %d) = %q, %v; want %q", commit, path, n, got, err, wantSHA)
		}
	}

	write("one\ntwo\nthree\n")
	c1 := commitFile("c1")
	write("one\nTWO\nthree\n")
	c2 := commitFile("c2")
	if c1 == c2 {
		t.Fatal("the two commits have the same SHA")
	}

	// Case 1: each line's commit at c2, including the root commit's boundary.
	want(c2, "f.txt", 1, c1)
	want(c2, "f.txt", 2, c2)
	want(c2, "f.txt", 3, c1)

	// Case 2: it reads the commit it is given, not HEAD.
	if head, err := (Repo{Dir: dir}).Head(ctx); err != nil || head != c2 {
		t.Fatalf("HEAD = %q, %v; want %q", head, err, c2)
	}
	want(c1, "f.txt", 2, c1)

	// Case 3: it reads the commit, not the worktree.
	write("ONE\ntwo\nthree\n")
	want(c2, "f.txt", 1, c1)

	// Case 4: whitespace counts as a change.
	write("one\nTWO\n  three\n")
	c3 := commitFile("c3")
	want(c3, "f.txt", 3, c3)

	// Case 5: errors return no commit.
	for _, c := range []struct {
		name   string
		commit string
		path   string
		n      int
		noGit  bool
	}{
		{"line 0", c2, "f.txt", 0, true},
		{"past the end", c2, "f.txt", 4, false},
		{"missing path", c2, "nosuch.txt", 1, false},
		{"unknown commit", strings.Repeat("0", 40), "f.txt", 1, false},
	} {
		got, err := (Repo{Dir: dir}).Blame(ctx, c.commit, c.path, c.n)
		if err == nil || got != "" {
			t.Errorf("%s: Blame = %q, %v; want an error and no commit", c.name, got, err)
			continue
		}
		var ge *Error
		isGit := errors.As(err, &ge)
		if c.noGit && isGit {
			t.Errorf("%s: error is a git error, so git ran: %v", c.name, err)
		}
		if c.noGit && err.Error() != "blame f.txt: 0 is not a line number" {
			t.Errorf("%s: error %q, want the line-number error", c.name, err)
		}
		if !c.noGit && !isGit {
			t.Errorf("%s: error %v is not a *Error from git", c.name, err)
		}
	}

	// Only lowercase SHA-1 and SHA-256 object IDs are accepted.
	for _, c := range []struct {
		s  string
		ok bool
	}{
		{strings.Repeat("a", 40), true},
		{strings.Repeat("a", 64), true},
		{strings.Repeat("A", 40), false},
		{strings.Repeat("g", 40), false},
		{strings.Repeat("a", 39), false},
		{"", false},
	} {
		if got := isObjectID(c.s); got != c.ok {
			t.Errorf("isObjectID(%q) = %v, want %v", c.s, got, c.ok)
		}
	}
}

func TestFileAt(t *testing.T) {
	ctx := context.Background()
	isolate(t)
	dir := t.TempDir()
	run(t, dir, "init", "--quiet", "-b", "main")
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("REVIEW.md", "base guide\n")
	run(t, dir, "add", "REVIEW.md")
	run(t, dir, "commit", "--quiet", "-m", "c1")
	c1 := run(t, dir, "rev-parse", "HEAD")

	write("REVIEW.md", "pr guide\n")
	if err := os.MkdirAll(filepath.Join(dir, "DIR.md"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join("DIR.md", "inner.txt"), "x\n")
	run(t, dir, "add", "REVIEW.md", "DIR.md")
	run(t, dir, "commit", "--quiet", "-m", "c2")
	c2 := run(t, dir, "rev-parse", "HEAD")

	write("REVIEW.md", "worktree edit\n")

	r := Repo{Dir: dir}
	for _, c := range []struct {
		ref, path, want string
	}{
		{c1, "REVIEW.md", "base guide"},
		{"main~1", "REVIEW.md", "base guide"},
		{c2, "REVIEW.md", "pr guide"},
		{"HEAD", "REVIEW.md", "pr guide"},
		{c1, "NOPE.md", ""},
		{c2, "DIR.md", ""},
	} {
		got, err := r.FileAt(ctx, c.ref, c.path)
		if err != nil || got != c.want {
			t.Errorf("FileAt(%s, %s) = %q, %v; want %q", c.ref, c.path, got, err, c.want)
		}
	}
	if got, err := r.FileAt(ctx, "no-such-ref", "REVIEW.md"); err == nil {
		t.Errorf("FileAt(no-such-ref, REVIEW.md) = %q, nil; want an error", got)
	}

	if err := os.MkdirAll(filepath.Join(dir, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join("docs", "review-guide.md"), "linked guide\n")
	if err := os.Symlink("docs/review-guide.md", filepath.Join(dir, "LINK.md")); err != nil {
		t.Fatal(err)
	}
	write("EXEC.md", "exec guide\n")
	run(t, dir, "add", "docs/review-guide.md", "LINK.md")
	run(t, dir, "add", "--chmod=+x", "EXEC.md")
	run(t, dir, "commit", "--quiet", "-m", "c3")
	c3 := run(t, dir, "rev-parse", "HEAD")
	ls := run(t, dir, "ls-tree", c3, "--", "LINK.md", "EXEC.md")
	if !strings.Contains(ls, "120000 blob") || !strings.Contains(ls, "100755 blob") {
		t.Fatalf("ls-tree of c3 lacks 120000 for LINK.md or 100755 for EXEC.md:\n%s", ls)
	}
	for _, c := range []struct {
		ref, path, want string
	}{
		{c3, "LINK.md", ""},
		{c3, "EXEC.md", "exec guide"},
		{c3, "docs/review-guide.md", "linked guide"},
	} {
		got, err := r.FileAt(ctx, c.ref, c.path)
		if err != nil || got != c.want {
			t.Errorf("FileAt(%s, %s) = %q, %v; want %q", c.ref, c.path, got, err, c.want)
		}
	}
	if got, err := (Repo{Dir: filepath.Join(dir, "docs")}).FileAt(ctx, c3, "EXEC.md"); err != nil || got != "exec guide" {
		t.Errorf("FileAt from a subdirectory (c3, EXEC.md) = %q, %v; want %q", got, err, "exec guide")
	}
}

func TestEntryAt(t *testing.T) {
	ctx := context.Background()
	isolate(t)
	dir := t.TempDir()
	run(t, dir, "init", "--quiet", "-b", "main")
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("first.txt", "first\n")
	run(t, dir, "add", "first.txt")
	run(t, dir, "commit", "--quiet", "-m", "c1")
	c1 := run(t, dir, "rev-parse", "HEAD")

	write("FILE.yaml", "checks: []\n")
	write("EXEC.yaml", "exec\n")
	if err := os.MkdirAll(filepath.Join(dir, "DIR.yaml"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join("DIR.yaml", "inner.txt"), "x\n")
	if err := os.Symlink("FILE.yaml", filepath.Join(dir, "LINK.yaml")); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "add", "FILE.yaml", "DIR.yaml", "LINK.yaml")
	run(t, dir, "add", "--chmod=+x", "EXEC.yaml")
	run(t, dir, "update-index", "--add", "--cacheinfo", "160000,"+c1+",SUB.yaml")
	run(t, dir, "commit", "--quiet", "-m", "c2")
	c2 := run(t, dir, "rev-parse", "HEAD")

	ls := run(t, dir, "ls-tree", c2, "--", "FILE.yaml", "EXEC.yaml", "DIR.yaml", "LINK.yaml", "SUB.yaml")
	for _, want := range []string{"100644 blob", "100755 blob", "040000 tree", "120000 blob", "160000 commit"} {
		if !strings.Contains(ls, want) {
			t.Fatalf("ls-tree of c2 lacks %q:\n%s", want, ls)
		}
	}

	r := Repo{Dir: dir}
	for _, c := range []struct {
		path string
		kind EntryKind
		text string
	}{
		{"FILE.yaml", EntryFile, "checks: []"},
		{"EXEC.yaml", EntryFile, "exec"},
		{"DIR.yaml", EntryDir, ""},
		{"LINK.yaml", EntrySymlink, ""},
		{"SUB.yaml", EntrySubmodule, ""},
		{"NOPE.yaml", EntryNone, ""},
	} {
		kind, text, err := r.EntryAt(ctx, c2, c.path)
		if err != nil || kind != c.kind || text != c.text {
			t.Errorf("EntryAt(%s, %s) = %v, %q, %v; want %v, %q, nil", c2, c.path, kind, text, err, c.kind, c.text)
		}
	}
	if _, _, err := r.EntryAt(ctx, "no-such-ref", "FILE.yaml"); err == nil {
		t.Error("EntryAt(no-such-ref, FILE.yaml) returned no error")
	}

	for _, c := range []struct {
		path string
		want string
	}{
		{"FILE.yaml", "checks: []"},
		{"DIR.yaml", ""},
		{"LINK.yaml", ""},
		{"SUB.yaml", ""},
		{"NOPE.yaml", ""},
	} {
		got, err := r.FileAt(ctx, c2, c.path)
		if err != nil || got != c.want {
			t.Errorf("FileAt(%s, %s) = %q, %v; want %q, nil", c2, c.path, got, err, c.want)
		}
	}
}

func TestEntryKindModes(t *testing.T) {
	for _, c := range []struct {
		mode string
		kind EntryKind
		ok   bool
	}{
		{"100644", EntryFile, true},
		{"100755", EntryFile, true},
		{"040000", EntryDir, true},
		{"120000", EntrySymlink, true},
		{"160000", EntrySubmodule, true},
		{"100664", EntryNone, false},
		{"644", EntryNone, false},
		{"", EntryNone, false},
	} {
		kind, ok := entryKind(c.mode)
		if kind != c.kind || ok != c.ok {
			t.Errorf("entryKind(%q) = %v, %v; want %v, %v", c.mode, kind, ok, c.kind, c.ok)
		}
	}
}

func TestEntryKindString(t *testing.T) {
	for _, c := range []struct {
		kind EntryKind
		want string
	}{
		{EntryNone, "no entry"},
		{EntryFile, "a regular file"},
		{EntryDir, "a directory"},
		{EntrySymlink, "a symlink"},
		{EntrySubmodule, "a submodule"},
		{EntryKind(99), "entry kind 99"},
	} {
		if got := c.kind.String(); got != c.want {
			t.Errorf("EntryKind(%d).String() = %q; want %q", int(c.kind), got, c.want)
		}
	}
}

func TestBlameRefusesOutputThatIsNotAnObjectID(t *testing.T) {
	for _, out := range []string{
		"not-an-id 1 1 1",
		strings.Repeat("A", 40) + " 1 1 1",
	} {
		dir := t.TempDir()
		script := "#!/bin/sh\nprintf '%s\\n' '" + out + "'\n"
		if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir)
		got, err := (Repo{Dir: t.TempDir()}).Blame(context.Background(), "HEAD", "a.go", 1)
		if err == nil || got != "" {
			t.Errorf("output %q: Blame = %q, %v; want an error and no commit", out, got, err)
			continue
		}
		if !strings.Contains(err.Error(), "unexpected output") {
			t.Errorf("output %q: error %q lacks unexpected output", out, err)
		}
	}
}

func TestIsObjectID(t *testing.T) {
	for _, c := range []struct {
		in   string
		want bool
	}{
		{strings.Repeat("a", 40), true},
		{strings.Repeat("0", 64), true},
		{strings.Repeat("a", 39), false},
		{strings.Repeat("a", 41), false},
		{strings.Repeat("A", 40), false},
		{strings.Repeat("a", 39) + "g", false},
		{"", false},
	} {
		if got := isObjectID(c.in); got != c.want {
			t.Errorf("isObjectID(%q) = %v, want %v", c.in, got, c.want)
		}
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

func TestChange(t *testing.T) {
	ctx := context.Background()
	isolate(t)
	dir := t.TempDir()
	run(t, dir, "init", "--quiet", "-b", "main")
	// Diff rename detection defaults on in recent git; turn it off so dropping
	// -M from the log command changes what Change reports.
	run(t, dir, "config", "diff.renames", "false")
	write := func(file, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	numbered := func(from, to int) string {
		var b strings.Builder
		for i := from; i <= to; i++ {
			fmt.Fprintf(&b, "%d\n", i)
		}
		return b.String()
	}
	replaceLine := func(body string, n int, text string) string {
		lines := strings.Split(strings.TrimSuffix(body, "\n"), "\n")
		lines[n-1] = text
		return strings.Join(lines, "\n") + "\n"
	}

	aBase := numbered(1, 20)
	renBase := numbered(1, 40)
	write("a.txt", aBase)
	write("ren.txt", renBase)
	write("m.txt", "m1\n")
	run(t, dir, "add", "a.txt", "ren.txt", "m.txt")
	run(t, dir, "commit", "--quiet", "-m", "root")
	root := run(t, dir, "rev-parse", "HEAD")

	run(t, dir, "checkout", "--quiet", "-b", "br")
	write("a.txt", replaceLine(aBase, 5, "5-branch"))
	run(t, dir, "add", "a.txt")
	run(t, dir, "commit", "--quiet", "-m", "ready")
	ready := run(t, dir, "rev-parse", "HEAD")

	run(t, dir, "checkout", "--quiet", "main")
	write("a.txt", replaceLine(replaceLine(aBase, 5, "5-main"), 15, "15-main"))
	write("m.txt", "m1\nm2\n")
	run(t, dir, "add", "a.txt", "m.txt")
	run(t, dir, "commit", "--quiet", "-m", "main changes a and m")
	main1 := run(t, dir, "rev-parse", "HEAD")

	run(t, dir, "checkout", "--quiet", "br")
	run(t, dir, "mv", "ren.txt", "rén med.txt")
	write("rén med.txt", replaceLine(renBase, 10, "10-changed"))
	write("bin.dat", string([]byte{0, 1, 2}))
	run(t, dir, "add", "bin.dat", "rén med.txt")
	run(t, dir, "commit", "--quiet", "-m", "rename and binary")
	renamed := run(t, dir, "rev-parse", "HEAD")

	if out, err := exec.Command("git", "-C", dir, "merge", "--no-edit", "main").CombinedOutput(); err == nil {
		t.Fatalf("merging main did not conflict: %s", out)
	}
	write("a.txt", replaceLine(replaceLine(aBase, 5, "5-resolved"), 15, "15-main"))
	run(t, dir, "add", "a.txt")
	run(t, dir, "commit", "--quiet", "--no-edit")
	merge1 := run(t, dir, "rev-parse", "HEAD")

	run(t, dir, "checkout", "--quiet", "main")
	main2 := commit(t, dir, "clean.txt", "clean")
	run(t, dir, "checkout", "--quiet", "br")
	run(t, dir, "merge", "--no-edit", "main")
	merge2 := run(t, dir, "rev-parse", "HEAD")

	appendA := func(line, msg string) string {
		t.Helper()
		body, err := os.ReadFile(filepath.Join(dir, "a.txt"))
		if err != nil {
			t.Fatal(err)
		}
		write("a.txt", string(body)+line+"\n")
		run(t, dir, "add", "a.txt")
		run(t, dir, "commit", "--quiet", "-m", msg)
		return run(t, dir, "rev-parse", "HEAD")
	}
	extra1 := appendA("extra1", "append one")
	extra2 := appendA("extra2", "append two")

	r := Repo{Dir: dir}
	got, err := r.Change(ctx, ready, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	want := Change{
		Commits: []string{renamed, extra1, extra2},
		Merges: []Merge{
			{SHA: merge1, From: []string{main1}},
			{SHA: merge2, From: []string{main2}},
		},
		Files: []review.File{
			{Path: "a.txt", Additions: 3, Deletions: 5},
			{Path: "bin.dat", Additions: 0, Deletions: 0},
			{Path: "rén med.txt", Additions: 1, Deletions: 1},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Change(ready, HEAD) =\n%+v\nwant\n%+v", got, want)
	}

	for _, tc := range []struct {
		name, path string
		n          int
		want       string
	}{
		{"conflict resolution", "a.txt", 5, merge1},
		{"main's line", "a.txt", 15, main1},
		{"clean main commit", "clean.txt", 1, main2},
		{"last line", "a.txt", 22, extra2},
		{"root line", "a.txt", 1, root},
	} {
		got, err := r.Blame(ctx, "HEAD", tc.path, tc.n)
		if err != nil || got != tc.want {
			t.Errorf("Blame(HEAD, %s, %d) [%s] = %q, %v; want %q", tc.path, tc.n, tc.name, got, err, tc.want)
		}
	}

	got, err = r.Change(ctx, "HEAD", "HEAD")
	if err != nil || !reflect.DeepEqual(got, Change{}) {
		t.Errorf("Change(HEAD, HEAD) = %+v, %v; want an empty Change", got, err)
	}
	got, err = r.Change(ctx, strings.Repeat("0", 40), "HEAD")
	if err == nil || !reflect.DeepEqual(got, Change{}) {
		t.Errorf("Change from an unknown commit = %+v, %v; want a zero Change and an error", got, err)
	}
	var ge *Error
	if err != nil && !errors.As(err, &ge) {
		t.Errorf("Change from an unknown commit: error %v is not a *Error from git", err)
	}
}

func TestChangeWhenTheCountsFail(t *testing.T) {
	sha := strings.Repeat("a", 40)
	for _, tc := range []struct {
		name     string
		log      string
		gitError bool
		wantText string
	}{
		{"log fails", "exit 1", true, ""},
		{"log prints garbage", "printf '%s' 'garbage'", false, "garbage"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			script := "#!/bin/sh\n" +
				"case \"$3\" in\n" +
				"rev-list) printf '%s\\n' " + sha + " ;;\n" +
				"log) " + tc.log + " ;;\n" +
				"esac\n"
			if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir)
			got, err := (Repo{Dir: t.TempDir()}).Change(context.Background(), "from", "to")
			if err == nil || !reflect.DeepEqual(got, Change{}) {
				t.Fatalf("Change = %+v, %v; want a zero Change and an error", got, err)
			}
			var ge *Error
			if tc.gitError {
				if !errors.As(err, &ge) {
					t.Errorf("error %v is not a *Error from git", err)
				}
			} else if !strings.Contains(err.Error(), tc.wantText) {
				t.Errorf("error %v lacks %q", err, tc.wantText)
			}
		})
	}
}

func TestNumstat(t *testing.T) {
	for _, tc := range []struct {
		name string
		out  string
		want []review.File
		bad  string
	}{
		{"empty", "", nil, ""},
		{"one file", "3\t1\tb.txt\x00", []review.File{{Path: "b.txt", Additions: 3, Deletions: 1}}, ""},
		{"path with a tab", "1\t2\ta\tb.txt\x00", []review.File{{Path: "a\tb.txt", Additions: 1, Deletions: 2}}, ""},
		{"binary", "-\t-\tbin.dat\x00", []review.File{{Path: "bin.dat"}}, ""},
		{"rename", "2\t1\t\x00old.txt\x00new name.txt\x00", []review.File{{Path: "new name.txt", Additions: 2, Deletions: 1}}, ""},
		{"same path twice", "1\t0\ta.txt\x002\t3\ta.txt\x00", []review.File{{Path: "a.txt", Additions: 3, Deletions: 3}}, ""},
		{"needs sorting", "1\t0\tz.txt\x001\t0\ta.txt\x001\t0\tm.txt\x00", []review.File{
			{Path: "a.txt", Additions: 1},
			{Path: "m.txt", Additions: 1},
			{Path: "z.txt", Additions: 1},
		}, ""},
		{"too few fields", "1\t2\x00", nil, "1\t2"},
		{"bad added count", "x\t1\ta.txt\x00", nil, "x\t1\ta.txt"},
		{"bad deleted count", "1\tx\ta.txt\x00", nil, "1\tx\ta.txt"},
		{"rename with no paths", "1\t2\t\x00", nil, "1\t2\t"},
		{"rename with only the old path", "1\t2\t\x00old.txt\x00", nil, "1\t2\t"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := numstat(tc.out)
			if tc.bad != "" {
				if err == nil {
					t.Fatalf("numstat(%q) = %+v, nil; want an error", tc.out, got)
				}
				if got != nil {
					t.Errorf("numstat(%q) = %+v on error; want no files", tc.out, got)
				}
				if !strings.Contains(err.Error(), fmt.Sprintf("%q", tc.bad)) {
					t.Errorf("error %q does not quote bad token %q", err, tc.bad)
				}
				return
			}
			if err != nil {
				t.Fatalf("numstat(%q): %v", tc.out, err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("numstat(%q) = %+v; want %+v", tc.out, got, tc.want)
			}
		})
	}
}

func TestOriginURLs(t *testing.T) {
	ctx := context.Background()
	isolate(t)

	t.Run("no remote", func(t *testing.T) {
		dir := t.TempDir()
		run(t, dir, "init", "--quiet", "-b", "main")
		configured, effective, err := (Repo{Dir: dir}).OriginURLs(ctx)
		if configured != "" || effective != "" || err != nil {
			t.Errorf(`OriginURLs with no remote = %q, %q, %v; want "", "", nil`, configured, effective, err)
		}
	})

	t.Run("insteadOf", func(t *testing.T) {
		primary := origin(t)
		bare := filepath.Join(filepath.Dir(primary), "origin.git")
		const github = "https://github.com/acme/payments.git"
		run(t, primary, "config", "remote.origin.url", github)
		run(t, primary, "config", "url."+bare+".insteadOf", github)
		configured, effective, err := (Repo{Dir: primary}).OriginURLs(ctx)
		if err != nil || configured != github || effective != bare {
			t.Fatalf("OriginURLs = %q, %q, %v; want %q, %q", configured, effective, err, github, bare)
		}
		head := run(t, primary, "rev-parse", "HEAD")
		if err := (Repo{Dir: primary}).PushCommit(ctx, head, "probe"); err != nil {
			t.Fatal(err)
		}
		if got := run(t, primary, "--git-dir", bare, "rev-parse", "probe"); got != head {
			t.Errorf("origin's probe = %q; want %q", got, head)
		}
	})

	t.Run("plain clone", func(t *testing.T) {
		primary := origin(t)
		bare := filepath.Join(filepath.Dir(primary), "origin.git")
		configured, effective, err := (Repo{Dir: primary}).OriginURLs(ctx)
		if err != nil || configured != bare || effective != bare {
			t.Errorf("OriginURLs = %q, %q, %v; want %q, %q", configured, effective, err, bare, bare)
		}
	})

	t.Run("config fails", func(t *testing.T) {
		dir := t.TempDir()
		script := "#!/bin/sh\necho \"fatal: bad config\" >&2\nexit 2\n"
		if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
		if configured, effective, err := (Repo{Dir: t.TempDir()}).OriginURLs(ctx); err == nil {
			t.Errorf("OriginURLs = %q, %q, nil; want an error", configured, effective)
		}
	})

	t.Run("remote get-url fails", func(t *testing.T) {
		dir := t.TempDir()
		script := "#!/bin/sh\n" +
			"for arg in \"$@\"; do\n" +
			"  if [ \"$arg\" = config ]; then\n" +
			"    echo 'https://github.com/acme/payments.git'\n" +
			"    exit 0\n" +
			"  fi\n" +
			"  if [ \"$arg\" = remote ]; then\n" +
			"    echo \"fatal: no such remote 'origin'\" >&2\n" +
			"    exit 2\n" +
			"  fi\n" +
			"done\n" +
			"exit 0\n"
		if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
		if configured, effective, err := (Repo{Dir: t.TempDir()}).OriginURLs(ctx); err == nil {
			t.Errorf("OriginURLs = %q, %q, nil; want an error", configured, effective)
		}
	})

	t.Run("canceled context", func(t *testing.T) {
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		if configured, effective, err := (Repo{Dir: t.TempDir()}).OriginURLs(cctx); err == nil {
			t.Errorf("OriginURLs with a canceled context = %q, %q, nil; want an error", configured, effective)
		}
	})
}

func TestRemoteHead(t *testing.T) {
	ctx := context.Background()
	isolate(t)
	base := t.TempDir()
	bare := filepath.Join(base, "origin.git")
	run(t, base, "init", "--quiet", "--bare", "-b", "trunk", bare)
	clone := filepath.Join(base, "clone")
	run(t, base, "clone", "--quiet", bare, clone)
	commit(t, clone, "a.txt", "init")
	run(t, clone, "push", "--quiet", "origin", "trunk")
	r := Repo{Dir: clone}

	t.Run("symbolic ref deleted", func(t *testing.T) {
		run(t, clone, "remote", "set-head", "origin", "-d")
		if err := exec.Command("git", "-C", clone, "symbolic-ref", "refs/remotes/origin/HEAD").Run(); err == nil {
			t.Fatal("origin/HEAD still points at a branch after set-head -d")
		}
		branch, err := r.RemoteHead(ctx)
		if err != nil || branch != "trunk" {
			t.Errorf("RemoteHead = %q, %v; want trunk, nil", branch, err)
		}
	})

	t.Run("detached", func(t *testing.T) {
		sha := run(t, clone, "rev-parse", "trunk")
		run(t, base, "--git-dir", bare, "update-ref", "--no-deref", "HEAD", sha)
		branch, err := r.RemoteHead(ctx)
		if err != nil || branch != "" {
			t.Errorf(`RemoteHead = %q, %v; want "", nil`, branch, err)
		}
	})

	t.Run("no origin", func(t *testing.T) {
		dir := t.TempDir()
		run(t, dir, "init", "--quiet", "-b", "main")
		if branch, err := (Repo{Dir: dir}).RemoteHead(ctx); err == nil {
			t.Errorf(`RemoteHead with no origin = %q, nil; want an error`, branch)
		}
	})
}

func TestMergeTree(t *testing.T) {
	ctx := context.Background()
	isolate(t)
	write := func(t *testing.T, dir, name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	initRepo := func(t *testing.T) string {
		t.Helper()
		dir := t.TempDir()
		run(t, dir, "init", "--quiet", "-b", "main")
		write(t, dir, "a.txt", "one\ntwo\nthree\n")
		write(t, dir, "b.txt", "b\n")
		run(t, dir, "add", "a.txt", "b.txt")
		run(t, dir, "commit", "--quiet", "-m", "init")
		return dir
	}

	t.Run("clean", func(t *testing.T) {
		dir := initRepo(t)
		run(t, dir, "checkout", "--quiet", "-b", "change-a", "main")
		write(t, dir, "a.txt", "ONE\ntwo\nthree\n")
		run(t, dir, "add", "a.txt")
		run(t, dir, "commit", "--quiet", "-m", "change a")
		run(t, dir, "checkout", "--quiet", "main")
		run(t, dir, "checkout", "--quiet", "-b", "change-b", "main")
		write(t, dir, "b.txt", "B\n")
		run(t, dir, "add", "b.txt")
		run(t, dir, "commit", "--quiet", "-m", "change b")
		tree, clean, err := (Repo{Dir: dir}).MergeTree(ctx, "change-a", "change-b")
		if err != nil || !clean || !isObjectID(tree) {
			t.Errorf("MergeTree(change-a, change-b) = %q, %v, %v; want a clean object ID", tree, clean, err)
		}
	})

	t.Run("conflict", func(t *testing.T) {
		dir := initRepo(t)
		run(t, dir, "checkout", "--quiet", "-b", "one", "main")
		write(t, dir, "a.txt", "ONE\ntwo\nthree\n")
		run(t, dir, "add", "a.txt")
		run(t, dir, "commit", "--quiet", "-m", "one")
		run(t, dir, "checkout", "--quiet", "main")
		run(t, dir, "checkout", "--quiet", "-b", "two", "main")
		write(t, dir, "a.txt", "1\ntwo\nthree\n")
		run(t, dir, "add", "a.txt")
		run(t, dir, "commit", "--quiet", "-m", "two")
		tree, clean, err := (Repo{Dir: dir}).MergeTree(ctx, "one", "two")
		if err != nil || clean || !isObjectID(tree) {
			t.Errorf("MergeTree(one, two) = %q, %v, %v; want a conflicted object ID", tree, clean, err)
		}
	})

	t.Run("unknown head", func(t *testing.T) {
		dir := initRepo(t)
		tree, clean, err := (Repo{Dir: dir}).MergeTree(ctx, "main", "nosuch")
		if err == nil || clean || tree != "" || !strings.Contains(err.Error(), "nosuch") {
			t.Errorf(`MergeTree(main, nosuch) = %q, %v, %v; want "", false, and an error naming nosuch`, tree, clean, err)
			return
		}
		var ge *Error
		if !errors.As(err, &ge) {
			t.Errorf("error %v is not a *Error from git", err)
		} else if !strings.Contains(ge.Stderr, "nosuch") {
			t.Errorf("the *Error carries stderr %q; want git's message naming nosuch", ge.Stderr)
		}
	})

	t.Run("unrelated histories", func(t *testing.T) {
		dir := initRepo(t)
		run(t, dir, "checkout", "--quiet", "--orphan", "other")
		run(t, dir, "commit", "--quiet", "-m", "orphan")
		tree, clean, err := (Repo{Dir: dir}).MergeTree(ctx, "main", "other")
		if err == nil || clean || tree != "" {
			t.Errorf(`MergeTree(main, other) = %q, %v, %v; want "", false, and an error`, tree, clean, err)
		}
	})

	t.Run("canceled context", func(t *testing.T) {
		dir := initRepo(t)
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		tree, clean, err := (Repo{Dir: dir}).MergeTree(cctx, "main", "main")
		if err == nil || clean || tree != "" {
			t.Errorf(`MergeTree with a canceled context = %q, %v, %v; want "", false, and an error`, tree, clean, err)
		}
	})
}

func TestCanWriteTree(t *testing.T) {
	ctx := context.Background()
	isolate(t)

	t.Run("real git", func(t *testing.T) {
		primary := origin(t)
		if err := (Repo{Dir: primary}).CanWriteTree(ctx); err != nil {
			t.Errorf("CanWriteTree = %v; want nil", err)
		}
	})

	t.Run("old git", func(t *testing.T) {
		dir := t.TempDir()
		script := "#!/bin/sh\n" +
			"for arg in \"$@\"; do\n" +
			"  if [ \"$arg\" = version ]; then\n" +
			"    echo 'git version 2.37.0'\n" +
			"    exit 0\n" +
			"  fi\n" +
			"  if [ \"$arg\" = merge-tree ]; then\n" +
			"    echo \"error: unknown option 'write-tree'\" >&2\n" +
			"    exit 129\n" +
			"  fi\n" +
			"done\n" +
			"exit 0\n"
		if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
		err := (Repo{Dir: t.TempDir()}).CanWriteTree(ctx)
		if err == nil || !strings.Contains(err.Error(), "git version 2.37.0") || !strings.Contains(err.Error(), "unknown option 'write-tree'") {
			t.Errorf("CanWriteTree with an old git = %v; want an error naming the version and write-tree", err)
		}
	})

	t.Run("HEAD names no commit", func(t *testing.T) {
		dir := t.TempDir()
		run(t, dir, "init", "--quiet", "-b", "main")
		err := (Repo{Dir: dir}).CanWriteTree(ctx)
		if err == nil || !strings.Contains(err.Error(), "a HEAD that names a commit") || !strings.Contains(err.Error(), "merge-tree --write-tree HEAD HEAD failed") {
			t.Errorf("CanWriteTree on an unborn HEAD = %v; want a HEAD that names a commit and the failed probe", err)
		}
	})

	t.Run("version fails", func(t *testing.T) {
		dir := t.TempDir()
		script := "#!/bin/sh\necho \"fatal: nope\" >&2\nexit 1\n"
		if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
		err := (Repo{Dir: t.TempDir()}).CanWriteTree(ctx)
		if err == nil || !strings.Contains(err.Error(), "git (version unknown)") {
			t.Errorf("CanWriteTree with a failing git version = %v; want an error naming git (version unknown)", err)
		}
	})
}

func TestDiffFiles(t *testing.T) {
	ctx := context.Background()
	primary := origin(t)
	commit(t, primary, "c.txt", "c")
	run(t, primary, "checkout", "--quiet", "-b", "change")
	run(t, primary, "mv", "a.txt", "renamed.txt")
	if err := os.WriteFile(filepath.Join(primary, "c.txt"), []byte("c\nc2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(primary, "bin.dat"), []byte{0, 1, 2, 0}, 0o600); err != nil {
		t.Fatal(err)
	}
	run(t, primary, "add", "c.txt", "bin.dat")
	run(t, primary, "commit", "--quiet", "-m", "rename, change and binary")
	got, err := (Repo{Dir: primary}).DiffFiles(ctx, "main", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	want := []review.File{
		{Path: "bin.dat", Additions: 0, Deletions: 0},
		{Path: "c.txt", Additions: 1, Deletions: 0},
		{Path: "renamed.txt", Additions: 0, Deletions: 0},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("DiffFiles(main, HEAD) = %+v; want %+v", got, want)
	}
	if _, err := (Repo{Dir: primary}).DiffFiles(ctx, "nosuch", "HEAD"); err == nil {
		t.Error("DiffFiles with an unknown base returned no error")
	}

	dir := t.TempDir()
	script := "#!/bin/sh\necho garbage\n"
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if got, err := (Repo{Dir: t.TempDir()}).DiffFiles(ctx, "main", "HEAD"); err == nil || got != nil {
		t.Errorf("DiffFiles with bad numstat output = %+v, %v; want nil and an error", got, err)
	}
}

func TestCommitTreeAndPushCommit(t *testing.T) {
	ctx := context.Background()
	primary := origin(t)
	p := Repo{Dir: primary}
	bare := filepath.Join(filepath.Dir(primary), "origin.git")

	run(t, primary, "checkout", "--quiet", "-b", "feature")
	feature := commit(t, primary, "feature.txt", "feature")
	run(t, primary, "checkout", "--quiet", "main")
	run(t, primary, "checkout", "--quiet", "-b", "other")
	other := commit(t, primary, "other.txt", "other")

	if err := p.PushCommit(ctx, other, "main"); err != nil {
		t.Fatal(err)
	}
	if err := p.Fetch(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	base := run(t, primary, "rev-parse", "origin/main")
	if base != other {
		t.Fatalf("origin/main = %q; want %q", base, other)
	}

	tree, clean, err := p.MergeTree(ctx, "origin/main", "feature")
	if err != nil || !clean {
		t.Fatalf("MergeTree(origin/main, feature) = %q, %v, %v; want a clean merge", tree, clean, err)
	}
	const msg = "Merge branch 'feature' into main\n\nAdd the feature"
	mergeCommit, err := p.CommitTree(ctx, tree, msg, "origin/main", "feature")
	if err != nil {
		t.Fatal(err)
	}
	parents := strings.Fields(run(t, primary, "rev-list", "--parents", "-n", "1", mergeCommit))
	if len(parents) != 3 || parents[0] != mergeCommit || parents[1] != base || parents[2] != feature {
		t.Errorf("rev-list --parents = %v; want %q %q %q", parents, mergeCommit, base, feature)
	}
	if body := run(t, primary, "log", "-1", "--format=%B", mergeCommit); body != msg {
		t.Errorf("commit body = %q; want %q", body, msg)
	}
	if err := p.PushCommit(ctx, mergeCommit, "main"); err != nil {
		t.Fatal(err)
	}
	if got := run(t, primary, "--git-dir", bare, "rev-parse", "refs/heads/main"); got != mergeCommit {
		t.Errorf("origin's main = %q; want %q", got, mergeCommit)
	}

	run(t, primary, "checkout", "--quiet", "-b", "feature2", base)
	commit(t, primary, "feature2.txt", "feature2")
	tree2, clean, err := p.MergeTree(ctx, base, "feature2")
	if err != nil || !clean {
		t.Fatalf("MergeTree(base, feature2) = %q, %v, %v; want a clean merge", tree2, clean, err)
	}
	mergeCommit2, err := p.CommitTree(ctx, tree2, "Merge branch 'feature2' into main\n\nAdd feature2", base, "feature2")
	if err != nil {
		t.Fatal(err)
	}
	if err := p.PushCommit(ctx, mergeCommit2, "main"); err == nil {
		t.Fatal("PushCommit of a non-fast-forward merge succeeded")
	}
	if got := run(t, primary, "--git-dir", bare, "rev-parse", "refs/heads/main"); got != mergeCommit {
		t.Errorf("origin's main after the rejected push = %q; want %q", got, mergeCommit)
	}
	if _, err := p.CommitTree(ctx, "nosuch", "msg", base); err == nil {
		t.Error("CommitTree with an unknown tree returned no error")
	}
}

func writeSigner(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "gpg")
	script := `#!/bin/sh
echo "called: $*" >> "$(dirname "$0")/gpg.log"
cat >/dev/null
echo "[GNUPG:] SIG_CREATED D 1 8 00 0 FAKE" >&2
printf -- '-----BEGIN PGP SIGNATURE-----\n\nZmFrZQ==\n-----END PGP SIGNATURE-----\n'
`
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCommitTreeSigns(t *testing.T) {
	ctx := context.Background()
	setup := func(t *testing.T) (Repo, string, string, string, string) {
		t.Helper()
		primary := origin(t)
		p := Repo{Dir: primary}
		signerDir := t.TempDir()
		signer := writeSigner(t, signerDir)
		run(t, primary, "config", "gpg.program", signer)
		run(t, primary, "config", "user.signingkey", "FAKE")
		tree := run(t, primary, "rev-parse", "HEAD^{tree}")
		parent := run(t, primary, "rev-parse", "HEAD")
		return p, primary, signerDir, tree, parent
	}
	t.Run("unset", func(t *testing.T) {
		p, primary, signerDir, tree, parent := setup(t)
		c, err := p.CommitTree(ctx, tree, "msg", parent)
		if err != nil {
			t.Fatal(err)
		}
		if out := run(t, primary, "cat-file", "-p", c); strings.Contains(out, "\ngpgsig ") {
			t.Errorf("commit is signed with commit.gpgSign unset:\n%s", out)
		}
		if _, err := os.Stat(filepath.Join(signerDir, "gpg.log")); !os.IsNotExist(err) {
			t.Errorf("the signer ran with commit.gpgSign unset: %v", err)
		}
	})
	t.Run("true", func(t *testing.T) {
		p, primary, signerDir, tree, parent := setup(t)
		run(t, primary, "config", "commit.gpgSign", "true")
		c, err := p.CommitTree(ctx, tree, "msg", parent)
		if err != nil {
			t.Fatal(err)
		}
		if out := run(t, primary, "cat-file", "-p", c); !strings.Contains(out, "\ngpgsig ") {
			t.Errorf("commit is not signed with commit.gpgSign true:\n%s", out)
		}
		log, err := os.ReadFile(filepath.Join(signerDir, "gpg.log"))
		if err != nil {
			t.Fatal(err)
		}
		if want := "called: --status-fd=2 -bsau FAKE"; !strings.Contains(string(log), want) {
			t.Errorf("signer log = %q, want %q", log, want)
		}
	})
	t.Run("false", func(t *testing.T) {
		p, primary, _, tree, parent := setup(t)
		run(t, primary, "config", "commit.gpgSign", "false")
		c, err := p.CommitTree(ctx, tree, "msg", parent)
		if err != nil {
			t.Fatal(err)
		}
		if out := run(t, primary, "cat-file", "-p", c); strings.Contains(out, "\ngpgsig ") {
			t.Errorf("commit is signed with commit.gpgSign false:\n%s", out)
		}
	})
	t.Run("maybe", func(t *testing.T) {
		p, primary, _, tree, parent := setup(t)
		run(t, primary, "config", "commit.gpgSign", "maybe")
		c, err := p.CommitTree(ctx, tree, "msg", parent)
		if err == nil {
			t.Fatal("CommitTree with commit.gpgSign=maybe succeeded")
		}
		if !strings.Contains(err.Error(), "reading commit.gpgsign") || !strings.Contains(err.Error(), "bad boolean config value") {
			t.Errorf("CommitTree error = %v; want reading commit.gpgsign and bad boolean config value", err)
		}
		if c != "" {
			t.Errorf("CommitTree returned commit %q despite the invalid config", c)
		}
	})
	t.Run("signing fails", func(t *testing.T) {
		p, primary, _, tree, parent := setup(t)
		run(t, primary, "config", "commit.gpgSign", "true")
		run(t, primary, "config", "gpg.program", filepath.Join(t.TempDir(), "missing-gpg"))
		_, err := p.CommitTree(ctx, tree, "msg", parent)
		if err == nil || !strings.Contains(err.Error(), "gpg failed to sign the data") {
			t.Errorf("CommitTree error = %v; want gpg failed to sign the data", err)
		}
	})
}

func TestDeleteRemoteBranch(t *testing.T) {
	ctx := context.Background()
	primary := origin(t)
	p := Repo{Dir: primary}
	bare := filepath.Join(filepath.Dir(primary), "origin.git")

	run(t, primary, "checkout", "--quiet", "-b", "kingpin/x")
	x := commit(t, primary, "x.txt", "x")
	if err := p.PushCommit(ctx, x, "kingpin/x"); err != nil {
		t.Fatal(err)
	}
	other := run(t, primary, "rev-parse", "main")
	if err := p.DeleteRemoteBranch(ctx, "kingpin/x", other); err == nil {
		t.Fatal("DeleteRemoteBranch with the wrong commit succeeded")
	}
	if got := run(t, primary, "--git-dir", bare, "rev-parse", "refs/heads/kingpin/x"); got != x {
		t.Errorf("origin's kingpin/x = %q; want %q", got, x)
	}
	if err := p.DeleteRemoteBranch(ctx, "kingpin/x", x); err != nil {
		t.Fatal(err)
	}
	if got := run(t, primary, "--git-dir", bare, "branch", "--list", "kingpin/x"); got != "" {
		t.Errorf("origin still lists kingpin/x: %q", got)
	}
}

// localRepo makes a repository with no remote, holding a.txt on main.
func localRepo(t *testing.T) string {
	t.Helper()
	isolate(t)
	dir := t.TempDir()
	run(t, filepath.Dir(dir), "init", "--quiet", "-b", "main", dir)
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "add", "a.txt")
	run(t, dir, "commit", "--quiet", "-m", "init")
	return dir
}

func TestMergeFFOnly(t *testing.T) {
	ctx := context.Background()

	// sideAhead makes a branch side one commit ahead of main, adding new.txt,
	// and leaves main checked out.
	sideAhead := func(t *testing.T, dir string) string {
		t.Helper()
		run(t, dir, "checkout", "--quiet", "-b", "side")
		if err := os.WriteFile(filepath.Join(dir, "new.txt"), []byte("new\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		run(t, dir, "add", "new.txt")
		run(t, dir, "commit", "--quiet", "-m", "add new.txt")
		tip := run(t, dir, "rev-parse", "HEAD")
		run(t, dir, "checkout", "--quiet", "main")
		return tip
	}

	t.Run("keeps an unrelated change", func(t *testing.T) {
		dir := localRepo(t)
		tip := sideAhead(t, dir)
		if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("changed\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := (Repo{Dir: dir}).MergeFFOnly(ctx, tip); err != nil {
			t.Fatalf("MergeFFOnly = %v; want nil", err)
		}
		if got := run(t, dir, "rev-parse", "main"); got != tip {
			t.Errorf("main = %q; want %q", got, tip)
		}
		if _, err := os.Stat(filepath.Join(dir, "new.txt")); err != nil {
			t.Errorf("new.txt is not in the checkout: %v", err)
		}
		out, err := exec.Command("git", "-C", dir, "status", "--porcelain").Output()
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.TrimRight(string(out), "\n"); got != " M a.txt" {
			t.Errorf("git status --porcelain = %q; want %q", got, " M a.txt")
		}
	})

	t.Run("refuses an untracked file in the way", func(t *testing.T) {
		dir := localRepo(t)
		before := run(t, dir, "rev-parse", "main")
		tip := sideAhead(t, dir)
		if err := os.WriteFile(filepath.Join(dir, "new.txt"), []byte("mine\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		err := (Repo{Dir: dir}).MergeFFOnly(ctx, tip)
		if err == nil {
			t.Fatal("MergeFFOnly with an untracked file in the way succeeded")
		}
		var ge *Error
		if !errors.As(err, &ge) {
			t.Fatalf("error %v is not a *Error from git", err)
		}
		if !strings.Contains(ge.Stderr, "untracked working tree files would be overwritten") {
			t.Errorf("stderr = %q; want untracked working tree files would be overwritten", ge.Stderr)
		}
		if got := run(t, dir, "rev-parse", "main"); got != before {
			t.Errorf("main = %q after the refusal; want %q", got, before)
		}
		body, rerr := os.ReadFile(filepath.Join(dir, "new.txt"))
		if rerr != nil {
			t.Fatal(rerr)
		}
		if string(body) != "mine\n" {
			t.Errorf("new.txt = %q after the refusal; want %q", body, "mine\n")
		}
	})

	t.Run("refuses a change the merge would overwrite", func(t *testing.T) {
		dir := localRepo(t)
		before := run(t, dir, "rev-parse", "main")
		sideAhead(t, dir)
		run(t, dir, "checkout", "--quiet", "side")
		if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("side\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		run(t, dir, "add", "a.txt")
		run(t, dir, "commit", "--quiet", "-m", "change a.txt")
		tip := run(t, dir, "rev-parse", "HEAD")
		run(t, dir, "checkout", "--quiet", "main")
		if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("local\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		err := (Repo{Dir: dir}).MergeFFOnly(ctx, tip)
		if err == nil {
			t.Fatal("MergeFFOnly over a local change to a merged file succeeded")
		}
		var ge *Error
		if !errors.As(err, &ge) {
			t.Fatalf("error %v is not a *Error from git", err)
		}
		if !strings.Contains(ge.Stderr, "would be overwritten by merge") {
			t.Errorf("stderr = %q; want would be overwritten by merge", ge.Stderr)
		}
		if got := run(t, dir, "rev-parse", "main"); got != before {
			t.Errorf("main = %q after the refusal; want %q", got, before)
		}
		body, rerr := os.ReadFile(filepath.Join(dir, "a.txt"))
		if rerr != nil {
			t.Fatal(rerr)
		}
		if string(body) != "local\n" {
			t.Errorf("a.txt = %q after the refusal; want %q", body, "local\n")
		}
	})

	t.Run("refuses a commit that is not ahead", func(t *testing.T) {
		dir := localRepo(t)
		tip := sideAhead(t, dir)
		if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("main moves\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		run(t, dir, "add", "a.txt")
		run(t, dir, "commit", "--quiet", "-m", "main moves")
		before := run(t, dir, "rev-parse", "main")
		err := (Repo{Dir: dir}).MergeFFOnly(ctx, tip)
		if err == nil {
			t.Fatal("MergeFFOnly of a commit that is not ahead succeeded")
		}
		var ge *Error
		if !errors.As(err, &ge) {
			t.Fatalf("error %v is not a *Error from git", err)
		}
		if !strings.Contains(ge.Stderr, "Not possible to fast-forward") {
			t.Errorf("stderr = %q; want Not possible to fast-forward", ge.Stderr)
		}
		if got := run(t, dir, "rev-parse", "main"); got != before {
			t.Errorf("main = %q after the refusal; want %q", got, before)
		}
	})
}

func TestForceBranch(t *testing.T) {
	ctx := context.Background()

	t.Run("in use nowhere", func(t *testing.T) {
		dir := localRepo(t)
		tip := run(t, dir, "rev-parse", "main")
		run(t, dir, "checkout", "--quiet", "--detach")
		if err := (Repo{Dir: dir}).ForceBranch(ctx, "main", tip); err != nil {
			t.Fatalf("ForceBranch = %v; want nil", err)
		}
		if got := run(t, dir, "rev-parse", "main"); got != tip {
			t.Errorf("main = %q; want %q", got, tip)
		}
		if got := WorktreeInUse(nil); got != "" {
			t.Errorf("WorktreeInUse(nil) = %q; want %q", got, "")
		}
	})

	t.Run("checked out in a worktree", func(t *testing.T) {
		dir := localRepo(t)
		tip := run(t, dir, "rev-parse", "main")
		err := (Repo{Dir: dir}).ForceBranch(ctx, "main", tip)
		if err == nil {
			t.Fatal("ForceBranch of a checked-out branch succeeded")
		}
		wts, werr := (Repo{Dir: dir}).Worktrees(ctx)
		if werr != nil || len(wts) == 0 {
			t.Fatalf("Worktrees = %v, %v", wts, werr)
		}
		if got := WorktreeInUse(err); got != wts[0].Path {
			t.Errorf("WorktreeInUse(err) = %q; want %q", got, wts[0].Path)
		}
	})

	t.Run("a stopped rebase", func(t *testing.T) {
		dir := localRepo(t)
		if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("main\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		run(t, dir, "add", "a.txt")
		run(t, dir, "commit", "--quiet", "-m", "main's change")
		mainTip := run(t, dir, "rev-parse", "main")
		run(t, dir, "checkout", "--quiet", "-b", "other", "main~1")
		if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("other\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		run(t, dir, "add", "a.txt")
		run(t, dir, "commit", "--quiet", "-m", "other's change")
		run(t, dir, "checkout", "--quiet", "main")
		if err := exec.Command("git", "-C", dir, "rebase", "other").Run(); err == nil {
			t.Fatal("git rebase other succeeded; want it to stop on the conflict")
		}
		wts, err := (Repo{Dir: dir}).Worktrees(ctx)
		if err != nil || len(wts) == 0 || wts[0].Branch != "" {
			t.Fatalf("Worktrees during the stopped rebase = %+v, %v; want the primary checkout detached", wts, err)
		}
		primary := wts[0].Path
		err = (Repo{Dir: dir}).ForceBranch(ctx, "main", mainTip)
		if err == nil {
			t.Fatal("ForceBranch of the branch being rebased succeeded")
		}
		if got := WorktreeInUse(err); got != primary {
			t.Errorf("WorktreeInUse(err) = %q; want %q", got, primary)
		}
		if got := run(t, dir, "rev-parse", "refs/heads/main"); got != mainTip {
			t.Errorf("refs/heads/main = %q after the refusal; want %q", got, mainTip)
		}
		if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("resolved\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		run(t, dir, "add", "a.txt")
		cmd := exec.Command("git", "-C", dir, "-c", "core.editor=true", "rebase", "--continue")
		cmd.Env = append(os.Environ(), "GIT_EDITOR=true")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git rebase --continue: %v: %s", err, out)
		}
	})
}

func TestUpdateRef(t *testing.T) {
	ctx := context.Background()
	dir := localRepo(t)
	a := commit(t, dir, "b.txt", "a")
	b := commit(t, dir, "c.txt", "b")
	if err := (Repo{Dir: dir}).UpdateRef(ctx, "refs/heads/main", a, b); err != nil {
		t.Fatalf("UpdateRef(main, A, B) = %v; want nil", err)
	}
	if got := run(t, dir, "rev-parse", "main"); got != a {
		t.Errorf("main = %q; want %q", got, a)
	}
	err := (Repo{Dir: dir}).UpdateRef(ctx, "refs/heads/main", b, b)
	if err == nil {
		t.Fatal("UpdateRef with a stale old value succeeded")
	}
	var ge *Error
	if errors.As(err, &ge) {
		if !strings.Contains(ge.Stderr, "cannot lock ref") {
			t.Errorf("stderr = %q; want cannot lock ref", ge.Stderr)
		}
	}
	if got := run(t, dir, "rev-parse", "main"); got != a {
		t.Errorf("main = %q after the stale UpdateRef; want %q", got, a)
	}
}

func TestRemotes(t *testing.T) {
	ctx := context.Background()
	dir := localRepo(t)
	if got, err := (Repo{Dir: dir}).Remotes(ctx); err != nil || got != nil {
		t.Fatalf("Remotes with no remote = %#v, %v; want nil, nil", got, err)
	}
	run(t, dir, "remote", "add", "upstream", "/x")
	run(t, dir, "remote", "add", "backup", "/y")
	if got, err := (Repo{Dir: dir}).Remotes(ctx); err != nil || !reflect.DeepEqual(got, []string{"backup", "upstream"}) {
		t.Errorf("Remotes = %#v, %v; want [backup upstream]", got, err)
	}
	primary := origin(t)
	if got, err := (Repo{Dir: primary}).Remotes(ctx); err != nil || !reflect.DeepEqual(got, []string{"origin"}) {
		t.Errorf("Remotes of origin = %#v, %v; want [origin]", got, err)
	}
	if got, err := (Repo{Dir: t.TempDir()}).Remotes(ctx); err == nil || got != nil {
		t.Errorf("Remotes outside a repository = %#v, %v; want nil and an error", got, err)
	}
}

func TestWorktreeInUse(t *testing.T) {
	e := &Error{Stderr: "fatal: cannot force update the branch 'main' used by worktree at '/x/y z'\n"}
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"nil", nil, ""},
		{"not a git error", errors.New("x"), ""},
		{"other stderr", &Error{Stderr: "fatal: something else"}, ""},
		{"worktree", e, "/x/y z"},
		{"wrapped", fmt.Errorf("ctx: %w", e), "/x/y z"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := WorktreeInUse(tc.err); got != tc.want {
				t.Errorf("WorktreeInUse(%v) = %q; want %q", tc.err, got, tc.want)
			}
		})
	}
}

func TestEntryAtAMissingBlobIsAnError(t *testing.T) {
	ctx := context.Background()
	isolate(t)
	dir := t.TempDir()
	run(t, dir, "init", "--quiet", "-b", "main")
	missing := strings.Repeat("1", 40)
	cmd := exec.Command("git", "-C", dir, "mktree", "--missing")
	cmd.Stdin = strings.NewReader("100644 blob " + missing + "\t.kingpin.yaml\n")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git mktree --missing: %v: %s", err, out)
	}
	tree := strings.TrimSpace(string(out))
	commit := run(t, dir, "commit-tree", tree, "-m", "x")
	kind, text, err := (Repo{Dir: dir}).EntryAt(ctx, commit, ".kingpin.yaml")
	if err == nil {
		t.Fatalf("EntryAt(missing blob) = %v, %q, nil; want an error", kind, text)
	}
	if kind != EntryNone {
		t.Errorf("EntryAt(missing blob) kind = %v, want %v", kind, EntryNone)
	}
	if text != "" {
		t.Errorf("EntryAt(missing blob) text = %q, want empty", text)
	}
}
