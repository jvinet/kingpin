package flow

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jvinet/kingpin/internal/git"
	"github.com/jvinet/kingpin/internal/github"
	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/profile"
	"github.com/jvinet/kingpin/internal/run"
)

func TestCreateShipRecordsPublish(t *testing.T) {
	base := t.TempDir()
	primary := filepath.Join(base, "repo")
	if err := os.MkdirAll(primary, 0o700); err != nil {
		t.Fatal(err)
	}
	dir, err := CreateShip(context.Background(), ShipInput{
		Root: filepath.Join(base, "runs"), Primary: primary, Base: "main",
		Publish: run.PublishBranch, PublishWhy: "origin is not on GitHub", Origin: "ssh://git@example.org/r.git",
		Local: &LocalIssue{Title: "Do X", Body: "Keep it"}, Prompts: "default", Now: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	st, err := dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	if st.Publish != run.PublishBranch || st.PublishWhy != "origin is not on GitHub" || st.Origin != "ssh://git@example.org/r.git" {
		t.Errorf("ShipInput publish fields = %q, %q, %q", st.Publish, st.PublishWhy, st.Origin)
	}
}

// A local run records its base and why, and no origin.
func TestCreateShipRecordsLocalBase(t *testing.T) {
	base := t.TempDir()
	primary := filepath.Join(base, "repo")
	if err := os.MkdirAll(primary, 0o700); err != nil {
		t.Fatal(err)
	}
	dir, err := CreateShip(context.Background(), ShipInput{
		Root: filepath.Join(base, "runs"), Primary: primary, Base: "trunk", BaseWhy: "the branch checked out in /x",
		Publish: run.PublishLocal, PublishWhy: "this repository has no remote",
		Local: &LocalIssue{Title: "Do X", Body: "Keep it"}, Prompts: "default", Now: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	st, err := dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	if st.Publish != run.PublishLocal || st.PublishWhy != "this repository has no remote" || st.Base != "trunk" || st.BaseWhy != "the branch checked out in /x" || st.Origin != "" {
		t.Errorf("local run fields = publish %q, why %q, base %q, base why %q, origin %q", st.Publish, st.PublishWhy, st.Base, st.BaseWhy, st.Origin)
	}
}

// CreateReview writes publish: pr in run.json, not only a field that loads
// as pr when absent.
func TestCreateReviewRecordsPublish(t *testing.T) {
	base := t.TempDir()
	primary := filepath.Join(base, "repo")
	if err := os.MkdirAll(primary, 0o700); err != nil {
		t.Fatal(err)
	}
	dir, err := CreateReview(context.Background(), ReviewInput{
		Root: filepath.Join(base, "runs"), Primary: primary, Slug: "o/r",
		PR: github.PR{
			Number: 9, URL: "https://github.com/o/r/pull/9", Title: "Fix X", Body: "Body",
			HeadRefName: "kingpin/9-fix-x", HeadRefOid: "0123456789", BaseRefName: "main",
		},
		Prompts: "default", Now: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	st, err := dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	if st.Publish != run.PublishPR {
		t.Errorf("loaded Publish = %q, want %q", st.Publish, run.PublishPR)
	}
	b, err := os.ReadFile(dir.File("run.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if m["publish"] != run.PublishPR {
		t.Errorf("run.json publish = %v, want %q:\n%s", m["publish"], run.PublishPR, b)
	}
}

func TestCreateBranchReview(t *testing.T) {
	for _, c := range []struct {
		name       string
		publish    string
		baseWhy    string
		publishWhy string
		origin     string
	}{
		{"branch", run.PublishBranch, "", "origin (o) is not on GitHub", "o"},
		{"local", run.PublishLocal, "--base chose it", "this repository has no remote", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			base := t.TempDir()
			primary := filepath.Join(base, "repo")
			if err := os.MkdirAll(primary, 0o700); err != nil {
				t.Fatal(err)
			}
			bindings := profile.Bindings{
				Lead:     profile.Binding{Name: "lead", Profile: harness.Profile{Harness: "claude", Model: "opus"}},
				Reviewer: profile.Binding{Name: "rev", Profile: harness.Profile{Harness: "pi", Model: "x/y"}},
			}
			now := time.Now()
			dir, err := CreateBranchReview(context.Background(), BranchReviewInput{
				Root: filepath.Join(base, "runs"), Primary: primary, Branch: "kingpin/x",
				Head: "0123456789abcdef", Base: "main", BaseWhy: c.baseWhy,
				Publish: c.publish, PublishWhy: c.publishWhy, Origin: c.origin,
				Title: "Make X", Body: "  Why X.\n", Bindings: bindings, Prompts: "strong-lead",
				Harnesses: map[string]string{"claude": "9.9.9"}, Limits: profile.Limits{MaxRounds: 7},
				Unattended: true, Now: now,
			})
			if err != nil {
				t.Fatal(err)
			}
			st, err := dir.Load()
			if err != nil {
				t.Fatal(err)
			}
			if st.Kind != run.KindReview || st.Publish != c.publish || st.PublishWhy != c.publishWhy || st.Origin != c.origin {
				t.Errorf("kind %q, publish %q, why %q, origin %q", st.Kind, st.Publish, st.PublishWhy, st.Origin)
			}
			if st.Base != "main" || st.BaseWhy != c.baseWhy {
				t.Errorf("base %q, base why %q; want main, %q", st.Base, st.BaseWhy, c.baseWhy)
			}
			if st.Branch != "kingpin/x" || st.Title != "Make X" || st.Pushed != "0123456789abcdef" || st.Round != 1 || st.Step != StepSetup {
				t.Errorf("branch %q, title %q, pushed %q, round %d, step %q", st.Branch, st.Title, st.Pushed, st.Round, st.Step)
			}
			if st.PR != nil || st.Issue != nil || st.Slug != "" {
				t.Errorf("PR %+v, issue %+v, slug %q; want nil, nil, empty", st.PR, st.Issue, st.Slug)
			}
			if !strings.HasPrefix(st.ID, "repo-review-kingpin-x-") {
				t.Errorf("ID = %q; want the repo-review-kingpin-x- prefix", st.ID)
			}
			if want := filepath.Join(filepath.Dir(primary), "repo-review-kingpin-x"); st.Worktree != want {
				t.Errorf("worktree = %q; want %q", st.Worktree, want)
			}
			md, err := os.ReadFile(dir.File("issue.md"))
			if err != nil {
				t.Fatal(err)
			}
			if string(md) != "# Make X\n\nWhy X.\n" {
				t.Errorf("issue.md = %q; want %q", md, "# Make X\n\nWhy X.\n")
			}
			raw, err := os.ReadFile(dir.File("run.json"))
			if err != nil {
				t.Fatal(err)
			}
			var m map[string]any
			if err := json.Unmarshal(raw, &m); err != nil {
				t.Fatal(err)
			}
			if m["title"] != "Make X" {
				t.Errorf("run.json title = %v, want %q:\n%s", m["title"], "Make X", raw)
			}
			if st.Prompts != "strong-lead" || st.Harnesses["claude"] != "9.9.9" || !st.Unattended {
				t.Errorf("prompts %q, harnesses %v, unattended %v; want strong-lead, claude 9.9.9, true", st.Prompts, st.Harnesses, st.Unattended)
			}
			if st.Bindings.Lead.Name != "lead" || st.Bindings.Reviewer.Name != "rev" {
				t.Errorf("bindings = lead %q, reviewer %q; want lead, rev", st.Bindings.Lead.Name, st.Bindings.Reviewer.Name)
			}
			wantLimits := (profile.Limits{MaxRounds: 7}).WithDefaults()
			if st.Limits != wantLimits || st.Limits.BlockOn == "" {
				t.Errorf("limits = %+v, want %+v with defaults applied", st.Limits, wantLimits)
			}
			if !st.Created.Equal(now) || st.Repo != primary || st.Status != run.Running {
				t.Errorf("Created %s, Repo %q, Status %q; want %s, %q, running", st.Created, st.Repo, st.Status, now, primary)
			}
		})
	}
}

func TestCreateBranchReviewTakesTheWorktreeFlag(t *testing.T) {
	base := t.TempDir()
	primary := filepath.Join(base, "repo")
	if err := os.MkdirAll(primary, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(base)
	dir, err := CreateBranchReview(context.Background(), BranchReviewInput{
		Root: filepath.Join(base, "runs"), Primary: primary, Branch: "kingpin/x",
		Head: "0123456789abcdef", Base: "main", Publish: run.PublishBranch,
		Title: "Make X", Body: "Why X.", Prompts: "default", Worktree: "chosen", Now: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	st, err := dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(base, "chosen"); st.Worktree != want {
		t.Errorf("worktree = %q; want %q", st.Worktree, want)
	}
}

func TestCreateBranchReviewRefusesAPRRun(t *testing.T) {
	for _, c := range []struct {
		name    string
		publish string
	}{
		{"pr", run.PublishPR},
		{"empty", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			base := t.TempDir()
			primary := filepath.Join(base, "repo")
			if err := os.MkdirAll(primary, 0o700); err != nil {
				t.Fatal(err)
			}
			root := filepath.Join(base, "runs")
			dir, err := CreateBranchReview(context.Background(), BranchReviewInput{
				Root: root, Primary: primary, Branch: "kingpin/x", Head: "0123456789abcdef",
				Base: "main", Publish: c.publish, Title: "Make X", Prompts: "default", Now: time.Now(),
			})
			want := fmt.Sprintf("a review of a branch is a run with no pull request, and publish is %q", c.publish)
			if err == nil || err.Error() != want {
				t.Errorf("CreateBranchReview = %v, %v; want %q", dir, err, want)
			}
			if ids, err := run.List(root); err != nil || len(ids) != 0 {
				t.Errorf("run.List = %v, %v; want no runs", ids, err)
			}
		})
	}
}

func TestCreateBranchReviewNamesABranchWithNoSlug(t *testing.T) {
	base := t.TempDir()
	primary := filepath.Join(base, "repo")
	if err := os.MkdirAll(primary, 0o700); err != nil {
		t.Fatal(err)
	}
	dir, err := CreateBranchReview(context.Background(), BranchReviewInput{
		Root: filepath.Join(base, "runs"), Primary: primary, Branch: "_",
		Head: "0123456789abcdef", Base: "main", Publish: run.PublishBranch,
		Title: "_", Prompts: "default", Now: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	st, err := dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(st.ID, "repo-review-branch-") {
		t.Errorf("ID = %q; want the repo-review-branch- prefix", st.ID)
	}
}

func TestBranchCommits(t *testing.T) {
	msgs := []git.Message{
		{SHA: "0123456789abcdef", Subject: "feat: one", Body: "Why one."},
		{SHA: "abcdef0123456789", Subject: "feat: two"},
	}
	want := "The commits on kingpin/x, oldest first:\n\n" +
		"### 0123456789 feat: one\n\nWhy one.\n\n" +
		"### abcdef0123 feat: two"
	if got := BranchCommits("kingpin/x", msgs); got != want {
		t.Errorf("BranchCommits = %q; want %q", got, want)
	}
	if got, want := BranchCommits("kingpin/x", nil), "kingpin/x has no commits of its own but merges."; got != want {
		t.Errorf("BranchCommits with no commits = %q; want %q", got, want)
	}
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// isolateGit makes the test's git commands read no global or system config,
// and commit as a fixed identity.
func isolateGit(t *testing.T) {
	t.Helper()
	for k, v := range map[string]string{
		"GIT_CONFIG_GLOBAL": "/dev/null", "GIT_CONFIG_NOSYSTEM": "1",
		"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@example.com",
		"GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@example.com",
	} {
		t.Setenv(k, v)
	}
}

// A local run's worktree starts at the local base branch, not a tag with the
// same name, and fetches nothing.
func TestMakeWorktreeForALocalRun(t *testing.T) {
	ctx := context.Background()
	isolateGit(t)
	makeRepo := func(t *testing.T) (primary, b string) {
		t.Helper()
		base := t.TempDir()
		primary = filepath.Join(base, "repo")
		if err := os.MkdirAll(primary, 0o700); err != nil {
			t.Fatal(err)
		}
		runGit(t, primary, "init", "--quiet", "-b", "main")
		write := func(body string) {
			if err := os.WriteFile(filepath.Join(primary, "a.txt"), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		write("A\n")
		runGit(t, primary, "add", "a.txt")
		runGit(t, primary, "commit", "--quiet", "-m", "A")
		a := runGit(t, primary, "rev-parse", "HEAD")
		write("B\n")
		runGit(t, primary, "add", "a.txt")
		runGit(t, primary, "commit", "--quiet", "-m", "B")
		b = runGit(t, primary, "rev-parse", "HEAD")
		runGit(t, primary, "tag", "main", a)
		runGit(t, primary, "config", "remote.origin.url", filepath.Join(base, "missing.git"))
		return primary, b
	}
	t.Run("local", func(t *testing.T) {
		primary, b := makeRepo(t)
		wt := filepath.Join(filepath.Dir(primary), "repo-local")
		st := &run.State{Kind: run.KindShip, Publish: run.PublishLocal, Repo: primary, Base: "main", Branch: "kingpin/x", Worktree: wt}
		got, err := MakeWorktree(ctx, st)
		if err != nil {
			t.Fatalf("MakeWorktree = %v; want nil", err)
		}
		if got != b {
			t.Errorf("MakeWorktree returned %q; want %q, the branch's commit and not the tag's", got, b)
		}
		if got := runGit(t, wt, "symbolic-ref", "--short", "HEAD"); got != "kingpin/x" {
			t.Errorf("worktree is on %q; want kingpin/x", got)
		}
		if got := runGit(t, primary, "rev-parse", "refs/heads/kingpin/x"); got != b {
			t.Errorf("refs/heads/kingpin/x = %q; want %q", got, b)
		}
		runGit(t, primary, "worktree", "remove", wt)
		got, err = MakeWorktree(ctx, st)
		if err != nil || got != b {
			t.Errorf("MakeWorktree on the existing branch = %q, %v; want %q, nil", got, err, b)
		}
	})
	t.Run("branch fetches and fails", func(t *testing.T) {
		primary, _ := makeRepo(t)
		wt := filepath.Join(filepath.Dir(primary), "repo-branch")
		st := &run.State{Kind: run.KindShip, Publish: run.PublishBranch, Repo: primary, Base: "main", Branch: "kingpin/x", Worktree: wt}
		if _, err := MakeWorktree(ctx, st); err == nil {
			t.Error("MakeWorktree for a branch run succeeded with a missing origin; want its fetch to fail")
		}
	})
}

// A branch run restores a worktree from origin's branch, and refuses when
// the local branch of the same name differs from origin's; a first setup on
// an existing local branch uses that branch, not origin's base.
func TestMakeWorktreeOnAnExistingBranchWithAnOrigin(t *testing.T) {
	ctx := context.Background()
	isolateGit(t)
	base := t.TempDir()
	origin := filepath.Join(base, "origin.git")
	runGit(t, base, "init", "--quiet", "--bare", "-b", "main", origin)
	primary := filepath.Join(base, "repo")
	runGit(t, base, "clone", "--quiet", origin, primary)
	commit := func(file, body, msg string) string {
		t.Helper()
		if err := os.WriteFile(filepath.Join(primary, file), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		runGit(t, primary, "add", file)
		runGit(t, primary, "commit", "--quiet", "-m", msg)
		return runGit(t, primary, "rev-parse", "HEAD")
	}
	a := commit("a.txt", "A\n", "A")
	runGit(t, primary, "push", "--quiet", "origin", "main")
	runGit(t, primary, "checkout", "--quiet", "-b", "kingpin/x")
	x := commit("x.txt", "X\n", "X")
	runGit(t, primary, "push", "--quiet", "origin", "kingpin/x")
	runGit(t, primary, "checkout", "--quiet", "main")
	st := &run.State{Kind: run.KindShip, Publish: run.PublishBranch, Repo: primary, Base: "main", Branch: "kingpin/x", Worktree: filepath.Join(base, "repo-restored")}

	t.Run("restore equal", func(t *testing.T) {
		got, err := RestoreWorktree(ctx, st)
		if err != nil || got != x {
			t.Fatalf("RestoreWorktree = %q, %v; want %q, nil", got, err, x)
		}
		if rev := runGit(t, st.Worktree, "rev-parse", "HEAD"); rev != x {
			t.Errorf("restored worktree HEAD = %q; want %q", rev, x)
		}
		if br := runGit(t, st.Worktree, "symbolic-ref", "--short", "HEAD"); br != "kingpin/x" {
			t.Errorf("restored worktree is on %q; want kingpin/x", br)
		}
		runGit(t, primary, "worktree", "remove", "--force", st.Worktree)
	})

	t.Run("restore local differs", func(t *testing.T) {
		runGit(t, primary, "branch", "-f", "kingpin/x", a)
		got, err := RestoreWorktree(ctx, st)
		want := fmt.Sprintf("the local branch kingpin/x is at %s and origin's is at %s: reconcile them first", short(a), short(x))
		if err == nil || err.Error() != want {
			t.Fatalf("RestoreWorktree = %q, %v; want %q", got, err, want)
		}
		if _, err := os.Stat(st.Worktree); !os.IsNotExist(err) {
			t.Errorf("a worktree was created despite the divergence: %v", err)
		}
	})

	t.Run("first setup on the existing branch", func(t *testing.T) {
		runGit(t, primary, "branch", "-f", "kingpin/x", x)
		st := *st
		st.Worktree = filepath.Join(base, "repo-first")
		got, err := MakeWorktree(ctx, &st)
		if err != nil || got != x {
			t.Fatalf("MakeWorktree = %q, %v; want %q, nil", got, err, x)
		}
		if br := runGit(t, st.Worktree, "symbolic-ref", "--short", "HEAD"); br != "kingpin/x" {
			t.Errorf("worktree is on %q; want kingpin/x", br)
		}
	})
}

func TestATagNamedLikeTheBaseIsNotTheBase(t *testing.T) {
	ctx := context.Background()
	isolateGit(t)
	base := t.TempDir()
	primary := filepath.Join(base, "repo")
	if err := os.MkdirAll(primary, 0o700); err != nil {
		t.Fatal(err)
	}
	runGit(t, primary, "init", "--quiet", "-b", "main")
	commitFile := func(file, body, msg string) string {
		t.Helper()
		if err := os.WriteFile(filepath.Join(primary, file), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		runGit(t, primary, "add", file)
		runGit(t, primary, "commit", "--quiet", "-m", msg)
		return runGit(t, primary, "rev-parse", "HEAD")
	}
	a := commitFile("a.txt", "A\n", "A")
	b := commitFile("b.txt", "B\n", "B")
	runGit(t, primary, "tag", "main", a)
	wt := filepath.Join(base, "repo-local")
	st := &run.State{Kind: run.KindShip, Publish: run.PublishLocal, Repo: primary, Base: "main", Branch: "kingpin/x", Worktree: wt, Prompts: "default"}
	if _, err := MakeWorktree(ctx, st); err != nil {
		t.Fatalf("MakeWorktree = %v", err)
	}
	if err := os.WriteFile(filepath.Join(wt, "c.txt"), []byte("C\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(t, wt, "add", "c.txt")
	runGit(t, wt, "commit", "--quiet", "-m", "C")
	c := runGit(t, wt, "rev-parse", "HEAD")
	d, err := run.Create(t.TempDir(), "r-1")
	if err != nil {
		t.Fatal(err)
	}
	l, err := newLoop(d, st, Defaults(nil))
	if err != nil {
		t.Fatal(err)
	}
	repo := git.Repo{Dir: wt}
	files, err := repo.DiffFiles(ctx, l.baseRef(), "HEAD")
	if err != nil {
		t.Fatalf("DiffFiles(full base) = %v", err)
	}
	if len(files) != 1 || files[0].Path != "c.txt" {
		t.Errorf("DiffFiles(%s, HEAD) = %+v; want only c.txt", l.baseRef(), files)
	}
	control, err := repo.DiffFiles(ctx, "main", "HEAD")
	if err != nil {
		t.Fatalf("DiffFiles(main, HEAD) = %v; want git's ambiguous-name comparison to succeed", err)
	}
	foundB := false
	for _, f := range control {
		if f.Path == "b.txt" {
			foundB = true
		}
	}
	if !foundB {
		t.Errorf("DiffFiles(main, HEAD) = %+v; want b.txt from the tag", control)
	}
	baseSHA, err := repo.Resolve(ctx, l.baseRef())
	if err != nil || baseSHA != b {
		t.Errorf("Resolve(%s) = %q, %v; want %q", l.baseRef(), baseSHA, err, b)
	}
	tree, clean, err := repo.MergeTree(ctx, baseSHA, c)
	if err != nil || !clean || tree == "" {
		t.Errorf("MergeTree(%s, %s) = %q, %v, %v; want a clean merge", short(baseSHA), short(c), tree, clean, err)
	}
}

func TestRestoreWorktreeForALocalRun(t *testing.T) {
	ctx := context.Background()
	isolateGit(t)
	makeRepo := func(t *testing.T) (primary, branchSHA string) {
		t.Helper()
		base := t.TempDir()
		primary = filepath.Join(base, "repo")
		if err := os.MkdirAll(primary, 0o700); err != nil {
			t.Fatal(err)
		}
		runGit(t, primary, "init", "--quiet", "-b", "main")
		if err := os.WriteFile(filepath.Join(primary, "a.txt"), []byte("A\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runGit(t, primary, "add", "a.txt")
		runGit(t, primary, "commit", "--quiet", "-m", "A")
		runGit(t, primary, "checkout", "--quiet", "-b", "kingpin/x")
		if err := os.WriteFile(filepath.Join(primary, "x.txt"), []byte("X\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runGit(t, primary, "add", "x.txt")
		runGit(t, primary, "commit", "--quiet", "-m", "X")
		branchSHA = runGit(t, primary, "rev-parse", "HEAD")
		runGit(t, primary, "checkout", "--quiet", "main")
		runGit(t, primary, "config", "remote.origin.url", filepath.Join(base, "missing.git"))
		return primary, branchSHA
	}
	t.Run("local", func(t *testing.T) {
		primary, branchSHA := makeRepo(t)
		wt := filepath.Join(filepath.Dir(primary), "repo-restored")
		st := &run.State{Kind: run.KindShip, Publish: run.PublishLocal, Repo: primary, Base: "main", Branch: "kingpin/x", Worktree: wt}
		got, err := RestoreWorktree(ctx, st)
		if err != nil {
			t.Fatalf("RestoreWorktree = %v; want nil", err)
		}
		if got != branchSHA {
			t.Errorf("RestoreWorktree returned %q; want %q", got, branchSHA)
		}
		if rev := runGit(t, wt, "rev-parse", "HEAD"); rev != branchSHA {
			t.Errorf("restored worktree HEAD = %q; want %q", rev, branchSHA)
		}
		if br := runGit(t, wt, "symbolic-ref", "--short", "HEAD"); br != "kingpin/x" {
			t.Errorf("restored worktree is on %q; want kingpin/x", br)
		}
		runGit(t, primary, "worktree", "remove", "--force", wt)
		runGit(t, primary, "branch", "-D", "kingpin/x")
		if _, err := RestoreWorktree(ctx, st); err == nil || !strings.Contains(err.Error(), "the branch kingpin/x is gone: the worktree is made again on it") {
			t.Errorf("RestoreWorktree with the branch deleted = %v; want the branch is gone error", err)
		}
		if _, err := os.Stat(wt); !os.IsNotExist(err) {
			t.Errorf("a worktree was created after the branch was gone: %v", err)
		}
	})
	t.Run("branch fetches and fails", func(t *testing.T) {
		primary, _ := makeRepo(t)
		wt := filepath.Join(filepath.Dir(primary), "repo-restored-branch")
		st := &run.State{Kind: run.KindShip, Publish: run.PublishBranch, Repo: primary, Base: "main", Branch: "kingpin/x", Worktree: wt}
		if _, err := RestoreWorktree(ctx, st); err == nil {
			t.Error("RestoreWorktree for a branch run succeeded with a missing origin; want its fetch to fail")
		}
	})
}

func TestFreeNamesGivesAFreeBranchWithOnlyAWorktree(t *testing.T) {
	ctx := context.Background()
	isolateGit(t)
	newRepo := func(t *testing.T) (primary, sha string) {
		t.Helper()
		primary = t.TempDir()
		runGit(t, primary, "init", "--quiet", "-b", "main")
		if err := os.WriteFile(filepath.Join(primary, "a.txt"), []byte("a\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runGit(t, primary, "add", "a.txt")
		runGit(t, primary, "commit", "--quiet", "-m", "init")
		return primary, runGit(t, primary, "rev-parse", "HEAD")
	}
	t.Run("next free suffix", func(t *testing.T) {
		primary, _ := newRepo(t)
		runGit(t, primary, "branch", "kingpin/x")
		runGit(t, primary, "branch", "kingpin/x-2")
		wt := filepath.Join(t.TempDir(), "wt")
		abs, err := filepath.Abs(wt)
		if err != nil {
			t.Fatal(err)
		}
		branch, worktree, err := freeNames(ctx, primary, "kingpin/x", "/default-wt", "", wt)
		if err != nil || branch != "kingpin/x-3" || worktree != abs {
			t.Errorf("freeNames = %q, %q, %v; want kingpin/x-3, %q, nil", branch, worktree, err, abs)
		}
	})
	t.Run("free default branch", func(t *testing.T) {
		primary, _ := newRepo(t)
		wt := filepath.Join(t.TempDir(), "wt")
		branch, _, err := freeNames(ctx, primary, "kingpin/x", "/default-wt", "", wt)
		if err != nil || branch != "kingpin/x" {
			t.Errorf("freeNames = %q, %v; want kingpin/x, nil", branch, err)
		}
	})
	t.Run("explicit branch must be free", func(t *testing.T) {
		primary, _ := newRepo(t)
		runGit(t, primary, "branch", "kingpin/x")
		wt := filepath.Join(t.TempDir(), "wt")
		_, _, err := freeNames(ctx, primary, "kingpin/x", "/default-wt", "kingpin/x", wt)
		if err == nil || err.Error() != "the branch kingpin/x already exists" {
			t.Errorf("freeNames with an existing explicit branch = %v; want the branch kingpin/x already exists", err)
		}
	})
	t.Run("no free name", func(t *testing.T) {
		primary, sha := newRepo(t)
		var refs strings.Builder
		fmt.Fprintf(&refs, "create refs/heads/kingpin/x %s\n", sha)
		for i := 2; i <= 99; i++ {
			fmt.Fprintf(&refs, "create refs/heads/kingpin/x-%d %s\n", i, sha)
		}
		cmd := exec.Command("git", "-C", primary, "update-ref", "--stdin")
		cmd.Stdin = strings.NewReader(refs.String())
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git update-ref --stdin: %v: %s", err, out)
		}
		wt := filepath.Join(t.TempDir(), "wt")
		_, _, err := freeNames(ctx, primary, "kingpin/x", "/default-wt", "", wt)
		if err == nil || err.Error() != "no free name for kingpin/x" {
			t.Errorf("freeNames with every suffix taken = %v; want no free name for kingpin/x", err)
		}
	})
}
