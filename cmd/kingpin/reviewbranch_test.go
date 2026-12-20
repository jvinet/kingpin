package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jvinet/kingpin/internal/flow"
	"github.com/jvinet/kingpin/internal/git"
	"github.com/jvinet/kingpin/internal/run"
)

func TestPRLike(t *testing.T) {
	for _, c := range []struct {
		arg  string
		want bool
	}{
		{"12", true},
		{"#12", true},
		{"https://github.com/o/r/pull/3", true},
		{"0", false},
		{"kingpin/x", false},
		{"12a", false},
		{"", false},
	} {
		if got := prLike(c.arg); got != c.want {
			t.Errorf("prLike(%q) = %v, want %v", c.arg, got, c.want)
		}
	}
}

type reviewCommit struct {
	subject, body string
	file, content string // optional; default branch-<i>.txt with the subject
}

// makeBranch creates branch name from main in the primary checkout, commits
// each message on it, and switches back to main.
func makeBranch(t *testing.T, e *env, name string, commits ...reviewCommit) {
	t.Helper()
	sh(t, e.primary, "git", "switch", "--quiet", "-c", name)
	for i, c := range commits {
		file := c.file
		if file == "" {
			file = fmt.Sprintf("branch-%d.txt", i)
		}
		content := c.content
		if content == "" {
			content = c.subject + "\n"
		}
		if err := os.WriteFile(filepath.Join(e.primary, file), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		sh(t, e.primary, "git", "add", file)
		args := []string{"commit", "--quiet", "-m", c.subject}
		if c.body != "" {
			args = append(args, "-m", c.body)
		}
		sh(t, e.primary, "git", args...)
	}
	sh(t, e.primary, "git", "switch", "--quiet", "main")
}

func pushBranch(t *testing.T, e *env, name string) {
	t.Helper()
	sh(t, e.primary, "git", "push", "--quiet", "origin", name)
}

func runReview(t *testing.T, args ...string) (int, string) {
	t.Helper()
	full := append([]string{"review"}, args...)
	full = append(full, "--lead", "claude:opus:high", "--reviewer", "claude:sonnet")
	return kingpin(t, full...)
}

func assertNoRuns(t *testing.T, e *env) {
	t.Helper()
	if ids, _ := run.List(e.state); len(ids) != 0 {
		t.Errorf("a refused run left run directories: %v", ids)
	}
}

// fakeGitOnPath puts the test binary on PATH as git, forwarding to the real
// git through $FAKE_REAL_GIT, so the fake git's answers can be injected.
func fakeGitOnPath(t *testing.T) {
	t.Helper()
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.Symlink(self, filepath.Join(dir, "git")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_REAL_GIT", realGit)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// runPrompts returns the run's turns' prompts, in turn order.
func runPrompts(t *testing.T, dir *run.Dir, st *run.State) []string {
	t.Helper()
	prompts := make([]string, 0, st.Turns)
	for n := 1; n <= st.Turns; n++ {
		b, err := os.ReadFile(filepath.Join(dir.TurnDir(n), "prompt.md"))
		if err != nil {
			t.Fatal(err)
		}
		prompts = append(prompts, string(b))
	}
	return prompts
}

func TestReviewABranchRefusesACheckedOutBranch(t *testing.T) {
	t.Run("local", func(t *testing.T) {
		e := newEnv(t)
		sh(t, e.primary, "git", "remote", "remove", "origin")
		sh(t, e.primary, "git", "switch", "--quiet", "-c", "kingpin/x")
		if err := os.WriteFile(filepath.Join(e.primary, "x.txt"), []byte("x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		sh(t, e.primary, "git", "add", "x.txt")
		sh(t, e.primary, "git", "commit", "--quiet", "-m", "feat: x")
		code, out := runReview(t, "kingpin/x")
		if code != 1 || !strings.Contains(out, "the branch kingpin/x is checked out in "+e.primary) ||
			!strings.Contains(out, "switch that worktree to another branch") || strings.Contains(out, "no commits past") {
			t.Errorf("review checked-out local branch: exit %d:\n%s", code, out)
		}
		assertNoRuns(t, e)
	})
	t.Run("branch", func(t *testing.T) {
		e := newEnv(t)
		branchOrigin(t, e)
		makeBranch(t, e, "kingpin/x", reviewCommit{subject: "feat: x"})
		pushBranch(t, e, "kingpin/x")
		wt := filepath.Join(t.TempDir(), "wt")
		sh(t, e.primary, "git", "worktree", "add", "--quiet", wt, "kingpin/x")
		code, out := runReview(t, "kingpin/x")
		if code != 1 || !strings.Contains(out, "the branch kingpin/x is checked out in "+wt) ||
			!strings.Contains(out, "switch that worktree to another branch") || strings.Contains(out, "no commits past") {
			t.Errorf("review checked-out branch: exit %d:\n%s", code, out)
		}
		assertNoRuns(t, e)
	})
}

func TestReviewABranchWithNoCommitsPastTheBase(t *testing.T) {
	t.Run("local", func(t *testing.T) {
		e := newEnv(t)
		sh(t, e.primary, "git", "remote", "remove", "origin")
		makeBranch(t, e, "kingpin/x")
		code, out := runReview(t, "kingpin/x")
		if code != 1 || !strings.Contains(out, "kingpin/x has no commits past main: there is nothing to review") {
			t.Errorf("review branch with no commits: exit %d:\n%s", code, out)
		}
		assertNoRuns(t, e)
	})
	t.Run("branch", func(t *testing.T) {
		e := newEnv(t)
		branchOrigin(t, e)
		makeBranch(t, e, "kingpin/x")
		pushBranch(t, e, "kingpin/x")
		code, out := runReview(t, "kingpin/x")
		if code != 1 || !strings.Contains(out, "origin's kingpin/x has no commits past origin's main: there is nothing to review") {
			t.Errorf("review origin branch with no commits: exit %d:\n%s", code, out)
		}
		assertNoRuns(t, e)
	})
}

func TestReviewAMissingBranch(t *testing.T) {
	t.Run("local", func(t *testing.T) {
		e := newEnv(t)
		sh(t, e.primary, "git", "remote", "remove", "origin")
		code, out := runReview(t, "nope")
		if code != 1 || !strings.Contains(out, "nope names no branch in this repository") {
			t.Errorf("review missing local branch: exit %d:\n%s", code, out)
		}
		assertNoRuns(t, e)
	})
	t.Run("branch", func(t *testing.T) {
		e := newEnv(t)
		branchOrigin(t, e)
		code, out := runReview(t, "nope")
		if code != 1 || !strings.Contains(out, "origin has no branch nope: git ls-remote") {
			t.Errorf("review missing origin branch: exit %d:\n%s", code, out)
		}
		assertNoRuns(t, e)
	})
}

func TestReviewAPullRequestWhereThereAreNone(t *testing.T) {
	t.Run("local number", func(t *testing.T) {
		e := newEnv(t)
		sh(t, e.primary, "git", "remote", "remove", "origin")
		round := "123 names no branch, and a run in this repository has no pull requests (this repository has no remote)"
		code, out := runReview(t, "123")
		if code != 1 || !strings.Contains(out, round) {
			t.Errorf("review 123 with no origin: exit %d:\n%s; want %q", code, out, round)
		}
		assertNoRuns(t, e)
	})
	t.Run("local URL", func(t *testing.T) {
		e := newEnv(t)
		sh(t, e.primary, "git", "remote", "remove", "origin")
		round := "https://github.com/o/r/pull/5 names no branch, and a run in this repository has no pull requests (this repository has no remote)"
		code, out := runReview(t, "https://github.com/o/r/pull/5")
		if code != 1 || !strings.Contains(out, round) {
			t.Errorf("review URL with no origin: exit %d:\n%s; want %q", code, out, round)
		}
		assertNoRuns(t, e)
	})
	t.Run("branch number", func(t *testing.T) {
		e := newEnv(t)
		branchOrigin(t, e)
		_ = os.Remove(filepath.Join(e.fakes, "gh.log"))
		code, out := runReview(t, "7")
		want := "origin has no branch 7, and a run in this repository has no pull requests (origin ("
		if code != 1 || !strings.Contains(out, want) {
			t.Errorf("review 7 with branch origin: exit %d:\n%s; want %q", code, out, want)
		}
		assertNoRuns(t, e)
		if b, err := os.ReadFile(filepath.Join(e.fakes, "gh.log")); err == nil {
			t.Errorf("review with a branch origin called gh:\n%s", b)
		}
	})
}

func TestReviewABranchNamedLikeANumber(t *testing.T) {
	e := newEnv(t)
	sh(t, e.primary, "git", "remote", "remove", "origin")
	makeBranch(t, e, "123", reviewCommit{subject: "feat: x"})
	code, out := runReview(t, "123")
	if code != 0 {
		t.Fatalf("review 123: exit %d:\n%s", code, out)
	}
	_, st := onlyRun(t)
	if st.Kind != run.KindReview || st.Branch != "123" || st.Publish != run.PublishLocal || st.PR != nil {
		t.Errorf("run = kind %q, branch %q, publish %q, PR %+v; want review, 123, local, nil", st.Kind, st.Branch, st.Publish, st.PR)
	}
}

func TestReviewABranchCreatesItsRun(t *testing.T) {
	for _, c := range []struct {
		name  string
		local bool
	}{
		{"local", true},
		{"branch", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			if c.local {
				sh(t, e.primary, "git", "remote", "remove", "origin")
			} else {
				branchOrigin(t, e)
			}
			makeBranch(t, e, "kingpin/x",
				reviewCommit{subject: "feat: one", body: "Why one."},
				reviewCommit{subject: "feat: two"})
			if !c.local {
				pushBranch(t, e, "kingpin/x")
			}
			first := sh(t, e.primary, "git", "rev-parse", "refs/heads/kingpin/x~1")
			second := sh(t, e.primary, "git", "rev-parse", "refs/heads/kingpin/x")
			code, out := runReview(t, "kingpin/x")
			if code != 0 {
				t.Fatalf("review kingpin/x: exit %d:\n%s", code, out)
			}
			dir, st := onlyRun(t)
			wantPublish := run.PublishBranch
			wantBaseWhy := ""
			if c.local {
				wantPublish = run.PublishLocal
				wantBaseWhy = "the branch checked out in " + e.primary
			}
			if st.Kind != run.KindReview || st.Publish != wantPublish || st.Branch != "kingpin/x" || st.Base != "main" || st.BaseWhy != wantBaseWhy {
				t.Errorf("run = kind %q, publish %q, branch %q, base %q, base why %q", st.Kind, st.Publish, st.Branch, st.Base, st.BaseWhy)
			}
			if st.Title != "kingpin/x" || st.PR != nil || st.Issue != nil {
				t.Errorf("title %q, PR %+v, issue %+v; want kingpin/x, nil, nil", st.Title, st.PR, st.Issue)
			}
			if prefix := filepath.Base(e.primary) + "-review-kingpin-x-"; !strings.HasPrefix(st.ID, prefix) {
				t.Errorf("ID = %q; want prefix %q", st.ID, prefix)
			}
			msgs := []git.Message{
				{SHA: first, Subject: "feat: one", Body: "Why one."},
				{SHA: second, Subject: "feat: two"},
			}
			wantIssue := "# kingpin/x\n\n" + flow.BranchCommits("kingpin/x", msgs) + "\n"
			got, err := os.ReadFile(dir.File("issue.md"))
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != wantIssue {
				t.Errorf("issue.md = %q; want %q", got, wantIssue)
			}
			if st.Reviewed != second || st.Pushed != second {
				t.Errorf("run recorded Reviewed %q, Pushed %q; want branch head %q", st.Reviewed, st.Pushed, second)
			}
		})
	}
}

func TestReviewABranchWithAFile(t *testing.T) {
	t.Run("file", func(t *testing.T) {
		e := newEnv(t)
		sh(t, e.primary, "git", "remote", "remove", "origin")
		makeBranch(t, e, "kingpin/x", reviewCommit{subject: "feat: x"})
		why := filepath.Join(t.TempDir(), "why.md")
		if err := os.WriteFile(why, []byte("Make login work\n\nThe form drops the session.\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		code, out := runReview(t, "kingpin/x", "--file", why)
		if code != 0 {
			t.Fatalf("review with --file: exit %d:\n%s", code, out)
		}
		dir, st := onlyRun(t)
		if st.Title != "Make login work" {
			t.Errorf("Title = %q; want %q", st.Title, "Make login work")
		}
		got, err := os.ReadFile(dir.File("issue.md"))
		if err != nil {
			t.Fatal(err)
		}
		want := "# Make login work\n\nThe form drops the session.\n"
		if string(got) != want {
			t.Errorf("issue.md = %q; want %q", got, want)
		}
	})
	t.Run("empty file", func(t *testing.T) {
		e := newEnv(t)
		sh(t, e.primary, "git", "remote", "remove", "origin")
		makeBranch(t, e, "kingpin/x", reviewCommit{subject: "feat: x"})
		why := filepath.Join(t.TempDir(), "why.md")
		if err := os.WriteFile(why, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		code, out := runReview(t, "kingpin/x", "--file", why)
		if code != 1 || !strings.Contains(out, "why.md: the issue is empty") {
			t.Errorf("review with empty --file: exit %d:\n%s; want why.md: the issue is empty", code, out)
		}
		assertNoRuns(t, e)
	})
	t.Run("missing file", func(t *testing.T) {
		e := newEnv(t)
		sh(t, e.primary, "git", "remote", "remove", "origin")
		makeBranch(t, e, "kingpin/x", reviewCommit{subject: "feat: x"})
		missing := filepath.Join(t.TempDir(), "nope.md")
		code, out := runReview(t, "kingpin/x", "--file", missing)
		if code != 1 || !strings.Contains(out, "nope.md: open") || !strings.Contains(out, "no such file") {
			t.Errorf("review with missing --file: exit %d:\n%s; want exit 1 holding nope.md: open and no such file", code, out)
		}
		assertNoRuns(t, e)
	})
	t.Run("stdin", func(t *testing.T) {
		e := newEnv(t)
		sh(t, e.primary, "git", "remote", "remove", "origin")
		makeBranch(t, e, "kingpin/x", reviewCommit{subject: "feat: x"})
		code, out := runReview(t, "kingpin/x", "--file", "-")
		if code != 1 || !strings.Contains(out, "-: the issue is empty") {
			t.Errorf("review with --file -: exit %d:\n%s; want exit 1 holding -: the issue is empty", code, out)
		}
		assertNoRuns(t, e)
	})
}

func TestReviewABranchBase(t *testing.T) {
	t.Run("local bad base", func(t *testing.T) {
		e := newEnv(t)
		sh(t, e.primary, "git", "remote", "remove", "origin")
		makeBranch(t, e, "kingpin/x", reviewCommit{subject: "feat: x"})
		code, out := runReview(t, "kingpin/x", "--base", "nope")
		if code != 1 || !strings.Contains(out, "--base nope names no branch in this repository") {
			t.Errorf("review with bad local base: exit %d:\n%s", code, out)
		}
		assertNoRuns(t, e)
	})
	t.Run("local detached", func(t *testing.T) {
		e := newEnv(t)
		sh(t, e.primary, "git", "remote", "remove", "origin")
		makeBranch(t, e, "kingpin/x", reviewCommit{subject: "feat: x"})
		sh(t, e.primary, "git", "switch", "--quiet", "--detach")
		code, out := runReview(t, "kingpin/x")
		if code != 1 || !strings.Contains(out, "has a detached HEAD") {
			t.Errorf("review with detached HEAD: exit %d:\n%s", code, out)
		}
		assertNoRuns(t, e)
	})
	t.Run("branch origin has no HEAD", func(t *testing.T) {
		e := newEnv(t)
		branchOrigin(t, e)
		makeBranch(t, e, "kingpin/x", reviewCommit{subject: "feat: x"})
		pushBranch(t, e, "kingpin/x")
		main := sh(t, e.primary, "git", "--git-dir", e.origin, "rev-parse", "main")
		sh(t, e.primary, "git", "--git-dir", e.origin, "update-ref", "--no-deref", "HEAD", main)
		code, out := runReview(t, "kingpin/x")
		if code != 1 || !strings.Contains(out, "has no HEAD to name its default branch: name the base branch with --base") {
			t.Errorf("review with no origin HEAD: exit %d:\n%s", code, out)
		}
		assertNoRuns(t, e)
	})
	t.Run("branch bad base", func(t *testing.T) {
		e := newEnv(t)
		branchOrigin(t, e)
		makeBranch(t, e, "kingpin/x", reviewCommit{subject: "feat: x"})
		pushBranch(t, e, "kingpin/x")
		code, out := runReview(t, "kingpin/x", "--base", "nope")
		if code != 1 || !strings.Contains(out, "fetching nope from origin:") {
			t.Errorf("review with bad origin base: exit %d:\n%s", code, out)
		}
		assertNoRuns(t, e)
	})
}

func TestReviewABranchNeedsMergeTreesWriteTree(t *testing.T) {
	e := newEnv(t)
	branchOrigin(t, e)
	makeBranch(t, e, "kingpin/x", reviewCommit{subject: "feat: x"})
	pushBranch(t, e, "kingpin/x")
	fakeGitOnPath(t)
	code, out := runReview(t, "kingpin/x")
	if code != 1 || !strings.Contains(out, "git version 2.37.0") || !strings.Contains(out, "write-tree") {
		t.Errorf("review with an old git: exit %d:\n%s; want exit 1 naming the version and write-tree", code, out)
	}
	assertNoRuns(t, e)
}

func TestReviewABranchWhenOriginIsUnreachable(t *testing.T) {
	e := newEnv(t)
	branchOrigin(t, e)
	sh(t, e.primary, "git", "config", "remote.origin.url", filepath.Join(t.TempDir(), "missing.git"))
	code, out := runReview(t, "kingpin/x", "--publish", "branch")
	if code != 1 || !strings.Contains(out, "asking origin for its branch") {
		t.Errorf("review with unreachable origin: exit %d:\n%s; want exit 1 naming asking origin for its branch", code, out)
	}
	assertNoRuns(t, e)
}

func TestReviewUsageErrors(t *testing.T) {
	for _, c := range []struct {
		name string
		args []string
		want []string
	}{
		{"branch in a GitHub repo", []string{"kingpin/x"}, []string{"--publish branch", "--publish local"}},
		{"pr with base", []string{"1", "--base", "main"}, []string{"a pull request has its own base and description"}},
		{"pr with file", []string{"1", "--file", "x.md"}, []string{"a pull request has its own base and description"}},
		{"bad publish", []string{"kingpin/x", "--publish", "nope"}, []string{`--publish takes pr, branch or local, not "nope"`}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			code, out := runReview(t, c.args...)
			if code != 2 {
				t.Errorf("review: exit %d:\n%s; want exit 2", code, out)
			}
			for _, want := range c.want {
				if !strings.Contains(out, want) {
					t.Errorf("review: output lacks %q:\n%s", want, out)
				}
			}
			assertNoRuns(t, e)
			if b, err := os.ReadFile(filepath.Join(e.fakes, "gh.log")); err == nil && strings.Contains(string(b), "pr view") {
				t.Errorf("a usage error called gh:\n%s", b)
			}
		})
	}
}

func TestReviewTakesOneArgument(t *testing.T) {
	newEnv(t)
	for _, args := range [][]string{{}, {"1", "2"}} {
		code, out := runReview(t, args...)
		if code != 2 || !strings.Contains(out, "give one PR, by number or URL, or one branch") {
			t.Errorf("review %v: exit %d:\n%s; want exit 2 and the one-argument usage error", args, code, out)
		}
	}
}

func TestReviewALocalBranchToReadyAndMerge(t *testing.T) {
	e := newEnv(t)
	sh(t, e.primary, "git", "remote", "remove", "origin")
	makeBranch(t, e, "kingpin/x",
		reviewCommit{subject: "feat: one", body: "Why one.", file: "feature.txt", content: "the feature\n"},
		reviewCommit{subject: "feat: two"})
	first := sh(t, e.primary, "git", "rev-parse", "refs/heads/kingpin/x~1")
	head := sh(t, e.primary, "git", "rev-parse", "refs/heads/kingpin/x")
	code, out := runReview(t, "kingpin/x")
	if code != 0 {
		t.Fatalf("review kingpin/x: exit %d:\n%s", code, out)
	}
	dir, st := onlyRun(t)
	if st.Status != run.Ended || !st.Ready || st.Round != 1 || st.Kind != run.KindReview || st.Publish != run.PublishLocal {
		t.Fatalf("run = status %q, ready %v, round %d, kind %q, publish %q; want ended, ready, 1, review, local",
			st.Status, st.Ready, st.Round, st.Kind, st.Publish)
	}
	if st.Reviewed != head {
		t.Errorf("Reviewed = %q; want branch head %q", st.Reviewed, head)
	}
	wantDesc := fmt.Sprintf("The commits on kingpin/x, oldest first:\n\n### %s feat: one\n\nWhy one.\n\n### %s feat: two\n",
		first[:10], head[:10])
	got, err := os.ReadFile(dir.File(run.DescriptionFile))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != wantDesc {
		t.Errorf("description.md = %q; want %q", got, wantDesc)
	}
	if strings.Index(string(got), "feat: one") > strings.Index(string(got), "feat: two") {
		t.Errorf("description.md puts feat: two before feat: one:\n%s", got)
	}
	if got := sh(t, e.primary, "git", "rev-parse", "refs/heads/kingpin/x"); got != st.Reviewed {
		t.Errorf("after the run refs/heads/kingpin/x = %q; want %q", got, st.Reviewed)
	}
	if _, err := os.Stat(st.Worktree); !os.IsNotExist(err) {
		t.Errorf("the worktree %s is still there: %v", st.Worktree, err)
	}
	if !strings.Contains(out, "the branch kingpin/x was there before the run, so it stays") {
		t.Errorf("output lacks the branch-stays line:\n%s", out)
	}

	oldMain := sh(t, e.primary, "git", "rev-parse", "main")
	fg, lock := openBranchForeground(t, dir)
	said, err := fg.merge()
	lock.Release()
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	main := sh(t, e.primary, "git", "rev-parse", "main")
	parents := strings.Fields(sh(t, e.primary, "git", "rev-list", "--parents", "-n", "1", "main"))
	if len(parents) != 3 || parents[0] != main || parents[1] != oldMain || parents[2] != st.Reviewed {
		t.Errorf("main's parents = %v; want %s %s %s", parents, main, oldMain, st.Reviewed)
	}
	if msg := sh(t, e.primary, "git", "log", "-1", "--format=%B", "main"); msg != "Merge branch 'kingpin/x' into main\n\nkingpin/x" {
		t.Errorf("main's message = %q, want %q", msg, "Merge branch 'kingpin/x' into main\n\nkingpin/x")
	}
	if got := sh(t, e.primary, "git", "rev-parse", "refs/heads/kingpin/x"); got != st.Reviewed {
		t.Errorf("after the merge refs/heads/kingpin/x = %q; want %q", got, st.Reviewed)
	}
	if !strings.HasPrefix(said, "Merged kingpin/x into main by merge") {
		t.Errorf("said = %q; want it to start with %q", said, "Merged kingpin/x into main by merge")
	}
	if _, err := os.Stat(filepath.Join(e.fakes, "gh.log")); !os.IsNotExist(err) {
		b, _ := os.ReadFile(filepath.Join(e.fakes, "gh.log"))
		t.Errorf("a local review or merge called gh:\n%s", b)
	}
}

func TestReviewABranchWithAFileQuotesIt(t *testing.T) {
	e := newEnv(t)
	sh(t, e.primary, "git", "remote", "remove", "origin")
	makeBranch(t, e, "kingpin/x",
		reviewCommit{subject: "feat: one", body: "Why one.", file: "feature.txt", content: "the feature\n"},
		reviewCommit{subject: "feat: two"})
	start := sh(t, e.primary, "git", "rev-parse", "refs/heads/kingpin/x")
	why := filepath.Join(t.TempDir(), "why.md")
	if err := os.WriteFile(why, []byte("Make login work\n\nThe form drops the session.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_MED", "1")
	code, out := runReview(t, "kingpin/x", "--file", why)
	if code != 0 {
		t.Fatalf("review kingpin/x --file: exit %d:\n%s", code, out)
	}
	dir, st := onlyRun(t)
	if st.Status != run.Ended || !st.Ready || st.Round != 2 || st.Kind != run.KindReview || st.Publish != run.PublishLocal {
		t.Fatalf("run = status %q, ready %v, round %d, kind %q, publish %q; want ended, ready, 2, review, local",
			st.Status, st.Ready, st.Round, st.Kind, st.Publish)
	}
	const desc = "The form drops the session.\n"
	got, err := os.ReadFile(dir.File(run.DescriptionFile))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != desc {
		t.Errorf("description.md = %q; want %q", got, desc)
	}

	var reviewer, fix string
	for _, p := range runPrompts(t, dir, st) {
		if reviewer == "" && strings.Contains(p, "## What you review") {
			reviewer = p
		}
		if fix == "" && strings.Contains(p, "## Step: fix the review's findings") {
			fix = p
		}
	}
	if reviewer == "" {
		t.Fatal("no reviewer prompt")
	}
	for _, want := range []string{
		"Title: Make login work",
		"> The form drops the session.",
		`The issue: the branch's title and description, quoted below under "## The description".`,
	} {
		if !strings.Contains(reviewer, want) {
			t.Errorf("the reviewer's first prompt lacks %q:\n%s", want, reviewer)
		}
	}
	if fix == "" {
		t.Fatal("no lead fix prompt")
	}
	for _, want := range []string{
		"You did not write this branch.",
		"Title: Make login work\n\n> The form drops the session.",
	} {
		if !strings.Contains(fix, want) {
			t.Errorf("the lead's fix prompt lacks %q:\n%s", want, fix)
		}
	}
	for _, unwanted := range []string{`"summary"`, `"description": true`, "pull request"} {
		if strings.Contains(fix, unwanted) {
			t.Errorf("the lead's fix prompt contains %q:\n%s", unwanted, fix)
		}
	}

	oldMain := sh(t, e.primary, "git", "rev-parse", "main")
	fg, lock := openBranchForeground(t, dir)
	_, err = fg.merge()
	lock.Release()
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	main := sh(t, e.primary, "git", "rev-parse", "main")
	parents := strings.Fields(sh(t, e.primary, "git", "rev-list", "--parents", "-n", "1", "main"))
	if len(parents) != 3 || parents[0] != main || parents[1] != oldMain || parents[2] != st.Reviewed {
		t.Errorf("main's parents = %v; want %s %s %s", parents, main, oldMain, st.Reviewed)
	}
	if st.Reviewed == start {
		t.Errorf("the fix left the branch at its original head %s", start)
	}
	if msg := sh(t, e.primary, "git", "log", "-1", "--format=%B", "main"); msg != "Merge branch 'kingpin/x' into main\n\nMake login work" {
		t.Errorf("main's message = %q, want %q", msg, "Merge branch 'kingpin/x' into main\n\nMake login work")
	}
	if after, err := os.ReadFile(dir.File(run.DescriptionFile)); err != nil || string(after) != desc {
		t.Errorf("description.md after the merge = %q, %v; want %q", after, err, desc)
	}
}

func TestReviewABranchOnOriginPushesItsFix(t *testing.T) {
	e := newEnv(t)
	branchOrigin(t, e)
	makeBranch(t, e, "kingpin/x",
		reviewCommit{subject: "feat: one", body: "Why one.", file: "feature.txt", content: "the feature\n"},
		reviewCommit{subject: "feat: two"})
	pushBranch(t, e, "kingpin/x")
	start := sh(t, e.primary, "git", "--git-dir", e.origin, "rev-parse", "refs/heads/kingpin/x")
	sh(t, e.primary, "git", "branch", "-D", "kingpin/x")
	t.Setenv("FAKE_MED", "1")
	code, out := runReview(t, "kingpin/x")
	if code != 0 {
		t.Fatalf("review kingpin/x: exit %d:\n%s", code, out)
	}
	dir, st := onlyRun(t)
	if st.Status != run.Ended || !st.Ready || st.Round != 2 || st.Kind != run.KindReview || st.Publish != run.PublishBranch {
		t.Fatalf("run = status %q, ready %v, round %d, kind %q, publish %q; want ended, ready, 2, review, branch",
			st.Status, st.Ready, st.Round, st.Kind, st.Publish)
	}
	originHead := sh(t, e.primary, "git", "--git-dir", e.origin, "rev-parse", "refs/heads/kingpin/x")
	if originHead != st.Reviewed {
		t.Errorf("origin's kingpin/x = %q; want Reviewed %q", originHead, st.Reviewed)
	}
	if st.Reviewed == start {
		t.Errorf("the fix left origin's branch at its original head %s", start)
	}
	sh(t, e.primary, "git", "--git-dir", e.origin, "merge-base", "--is-ancestor", start, st.Reviewed)
	feature, err := exec.Command("git", "--git-dir", e.origin, "show", "refs/heads/kingpin/x:feature.txt").Output()
	if err != nil || string(feature) != "the feature.\n" {
		t.Errorf("origin's feature.txt = %q, %v; want %q", feature, err, "the feature.\n")
	}
	if !strings.Contains(out, "pushed ") || !strings.Contains(out, "to kingpin/x") {
		t.Errorf("output lacks the pushed line:\n%s", out)
	}
	if !strings.Contains(out, "the branch kingpin/x was there before the run, so it stays") {
		t.Errorf("output lacks the branch-stays line:\n%s", out)
	}
	if got := sh(t, e.primary, "git", "--git-dir", e.origin, "rev-parse", "refs/heads/kingpin/x"); got != st.Reviewed {
		t.Errorf("after the run origin's refs/heads/kingpin/x = %q; want %q", got, st.Reviewed)
	}

	oldMain := sh(t, e.primary, "git", "--git-dir", e.origin, "rev-parse", "main")
	fg, lock := openBranchForeground(t, dir)
	_, err = fg.merge()
	lock.Release()
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	main := sh(t, e.primary, "git", "--git-dir", e.origin, "rev-parse", "main")
	parents := strings.Fields(sh(t, e.primary, "git", "--git-dir", e.origin, "rev-list", "--parents", "-n", "1", "main"))
	if len(parents) != 3 || parents[0] != main || parents[1] != oldMain || parents[2] != st.Reviewed {
		t.Errorf("origin main's parents = %v; want %s %s %s", parents, main, oldMain, st.Reviewed)
	}
	if msg := sh(t, e.primary, "git", "--git-dir", e.origin, "log", "-1", "--format=%B", "main"); msg != "Merge branch 'kingpin/x' into main\n\nkingpin/x" {
		t.Errorf("origin main's message = %q, want %q", msg, "Merge branch 'kingpin/x' into main\n\nkingpin/x")
	}
	if got := sh(t, e.primary, "git", "--git-dir", e.origin, "rev-parse", "refs/heads/kingpin/x"); got != st.Reviewed {
		t.Errorf("after the merge origin's refs/heads/kingpin/x = %q; want %q", got, st.Reviewed)
	}
	if _, err := os.Stat(filepath.Join(e.fakes, "gh.log")); !os.IsNotExist(err) {
		b, _ := os.ReadFile(filepath.Join(e.fakes, "gh.log"))
		t.Errorf("a branch review or merge called gh:\n%s", b)
	}
}

func TestReviewABranchWhenGitFails(t *testing.T) {
	for _, c := range []struct {
		name     string
		onOrigin bool
		fail     string
		want     string
	}{
		{"checked out", false, "worktree list", "injected failure of worktree list"},
		{"ahead", false, "rev-list --count", "injected failure of rev-list --count"},
		{"head", false, "^{commit}", "injected failure of ^{commit}"},
		{"messages", false, "log --reverse", "injected failure of log --reverse"},
		{"origin head", true, "ls-remote --symref", "injected failure of ls-remote --symref"},
		{"fetch branch", true, "+refs/heads/kingpin/x:", "fetching kingpin/x from origin:"},
		{"local branch head", true, "refs/heads/kingpin/x^{commit}", "injected failure of refs/heads/kingpin/x^{commit}"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			if c.onOrigin {
				branchOrigin(t, e)
				makeBranch(t, e, "kingpin/x", reviewCommit{subject: "feat: x"})
				pushBranch(t, e, "kingpin/x")
			} else {
				sh(t, e.primary, "git", "remote", "remove", "origin")
				makeBranch(t, e, "kingpin/x", reviewCommit{subject: "feat: x"})
			}
			t.Setenv("FAKE_GIT_FAIL", c.fail)
			fakeGitOnPath(t)
			code, out := runReview(t, "kingpin/x")
			if code != 1 || !strings.Contains(out, c.want) {
				t.Errorf("review with FAKE_GIT_FAIL=%q: exit %d:\n%s; want exit 1 holding %q", c.fail, code, out, c.want)
			}
			assertNoRuns(t, e)
		})
	}
}

func TestReviewABranchWithoutItsHarness(t *testing.T) {
	e := newEnv(t)
	sh(t, e.primary, "git", "remote", "remove", "origin")
	makeBranch(t, e, "kingpin/x", reviewCommit{subject: "feat: x"})
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.Symlink(realGit, filepath.Join(dir, "git")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	code, out := runReview(t, "kingpin/x")
	if code != 1 || !strings.Contains(out, "the lead's harness, claude, is not on PATH") {
		t.Errorf("review without claude on PATH: exit %d:\n%s; want exit 1 naming the lead's harness", code, out)
	}
	assertNoRuns(t, e)
}

func TestReviewABranchWithATakenWorktree(t *testing.T) {
	e := newEnv(t)
	sh(t, e.primary, "git", "remote", "remove", "origin")
	makeBranch(t, e, "kingpin/x", reviewCommit{subject: "feat: x"})
	worktree := filepath.Join(t.TempDir(), "taken")
	if err := os.MkdirAll(worktree, 0o700); err != nil {
		t.Fatal(err)
	}
	code, out := runReview(t, "kingpin/x", "--worktree", worktree)
	if code != 1 || !strings.Contains(out, "already exists") {
		t.Errorf("review with an existing --worktree: exit %d:\n%s; want exit 1 holding already exists", code, out)
	}
	assertNoRuns(t, e)
}

func TestReviewABranchWhoseLocalBranchDiffers(t *testing.T) {
	t.Run("behind", func(t *testing.T) {
		e := newEnv(t)
		branchOrigin(t, e)
		makeBranch(t, e, "kingpin/x",
			reviewCommit{subject: "feat: one"},
			reviewCommit{subject: "feat: two"})
		pushBranch(t, e, "kingpin/x")
		originHead := sh(t, e.primary, "git", "--git-dir", e.origin, "rev-parse", "refs/heads/kingpin/x")
		sh(t, e.primary, "git", "branch", "-f", "kingpin/x", "kingpin/x~1")
		localHead := sh(t, e.primary, "git", "rev-parse", "refs/heads/kingpin/x")
		code, out := runReview(t, "kingpin/x")
		if code != 1 ||
			!strings.Contains(out, "the local branch kingpin/x is at "+shortSHA(localHead)) ||
			!strings.Contains(out, "origin's is at "+shortSHA(originHead)) ||
			!strings.Contains(out, "git fetch origin kingpin/x:kingpin/x") {
			t.Errorf("review with a local branch behind: exit %d:\n%s; want exit 1 naming both heads and git fetch", code, out)
		}
		assertNoRuns(t, e)

		sh(t, e.primary, "git", "fetch", "origin", "kingpin/x:kingpin/x")
		code, out = runReview(t, "kingpin/x")
		if code != 0 {
			t.Fatalf("review after following the fetch advice: exit %d:\n%s", code, out)
		}
		_, st := onlyRun(t)
		if st.Status != run.Ended || !st.Ready || st.Reviewed != originHead {
			t.Errorf("after the fetch: status %q, ready %v, Reviewed %q; want ended, ready, %q", st.Status, st.Ready, st.Reviewed, originHead)
		}
	})
	t.Run("ahead", func(t *testing.T) {
		e := newEnv(t)
		branchOrigin(t, e)
		makeBranch(t, e, "kingpin/x", reviewCommit{subject: "feat: one"})
		pushBranch(t, e, "kingpin/x")
		sh(t, e.primary, "git", "switch", "--quiet", "kingpin/x")
		if err := os.WriteFile(filepath.Join(e.primary, "local.txt"), []byte("local\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		sh(t, e.primary, "git", "add", "local.txt")
		sh(t, e.primary, "git", "commit", "--quiet", "-m", "feat: local")
		sh(t, e.primary, "git", "switch", "--quiet", "main")
		localHead := sh(t, e.primary, "git", "rev-parse", "refs/heads/kingpin/x")
		code, out := runReview(t, "kingpin/x")
		if code != 1 || !strings.Contains(out, "git push origin kingpin/x") {
			t.Errorf("review with a local branch ahead: exit %d:\n%s; want exit 1 naming git push", code, out)
		}
		assertNoRuns(t, e)

		sh(t, e.primary, "git", "push", "origin", "kingpin/x")
		code, out = runReview(t, "kingpin/x")
		if code != 0 {
			t.Fatalf("review after pushing the local commits: exit %d:\n%s", code, out)
		}
		_, st := onlyRun(t)
		if st.Status != run.Ended || !st.Ready || st.Reviewed != localHead {
			t.Errorf("after the push: status %q, ready %v, Reviewed %q; want ended, ready, %q", st.Status, st.Ready, st.Reviewed, localHead)
		}
	})
}

func TestReviewABranchRecordsItsFlags(t *testing.T) {
	t.Run("branch", func(t *testing.T) {
		e := newEnv(t)
		makeBranch(t, e, "kingpin/x", reviewCommit{subject: "feat: x"})
		pushBranch(t, e, "kingpin/x")
		head := sh(t, e.primary, "git", "rev-parse", "refs/heads/kingpin/x")
		before := time.Now()
		code, out := runReview(t, "kingpin/x", "--publish", "branch", "--prompts", "strong-lead",
			"--max-rounds", "5", "--block-on", "high", "--unattended")
		if code != 0 {
			t.Fatalf("review kingpin/x: exit %d:\n%s", code, out)
		}
		_, st := onlyRun(t)
		if st.Publish != run.PublishBranch || st.PublishWhy != "--publish branch chose it" || st.Origin != "https://github.com/o/r.git" {
			t.Errorf("publish %q, why %q, origin %q; want branch, --publish branch chose it, https://github.com/o/r.git", st.Publish, st.PublishWhy, st.Origin)
		}
		if st.Prompts != "strong-lead" {
			t.Errorf("Prompts = %q; want strong-lead", st.Prompts)
		}
		if st.Limits.MaxRounds != 5 || st.Limits.BlockOn != "high" || !st.Unattended {
			t.Errorf("limits = max-rounds %d, block-on %q; unattended %v; want 5, high, true", st.Limits.MaxRounds, st.Limits.BlockOn, st.Unattended)
		}
		if got := st.Harnesses["claude"]; got != "2.1.337" {
			t.Errorf("Harnesses[claude] = %q; want 2.1.337", got)
		}
		if st.Bindings.Of("lead").Name != "claude:opus:high" || st.Bindings.Of("reviewer").Name != "claude:sonnet" {
			t.Errorf("bindings = lead %q, reviewer %q; want claude:opus:high, claude:sonnet", st.Bindings.Of("lead").Name, st.Bindings.Of("reviewer").Name)
		}
		if st.Pushed != head {
			t.Errorf("Pushed = %q; want branch head %q", st.Pushed, head)
		}
		if st.Created.Before(before) {
			t.Errorf("Created = %s; want it not before the run's start %s", st.Created, before)
		}
	})
	t.Run("local", func(t *testing.T) {
		e := newEnv(t)
		sh(t, e.primary, "git", "remote", "remove", "origin")
		makeBranch(t, e, "kingpin/x", reviewCommit{subject: "feat: x"})
		head := sh(t, e.primary, "git", "rev-parse", "refs/heads/kingpin/x")
		before := time.Now()
		code, out := runReview(t, "kingpin/x", "--base", "main", "--max-rounds", "4")
		if code != 0 {
			t.Fatalf("review kingpin/x: exit %d:\n%s", code, out)
		}
		_, st := onlyRun(t)
		if st.Publish != run.PublishLocal || st.PublishWhy != "this repository has no remote" || st.Origin != "" {
			t.Errorf("publish %q, why %q, origin %q; want local, this repository has no remote, empty", st.Publish, st.PublishWhy, st.Origin)
		}
		if st.Base != "main" || st.BaseWhy != "--base chose it" {
			t.Errorf("base %q, base why %q; want main, --base chose it", st.Base, st.BaseWhy)
		}
		if st.Limits.MaxRounds != 4 || st.Unattended {
			t.Errorf("limits = max-rounds %d, unattended %v; want 4, false", st.Limits.MaxRounds, st.Unattended)
		}
		if got := st.Harnesses["claude"]; got != "2.1.337" {
			t.Errorf("Harnesses[claude] = %q; want 2.1.337", got)
		}
		if st.Pushed != head {
			t.Errorf("Pushed = %q; want branch head %q", st.Pushed, head)
		}
		if st.Created.Before(before) {
			t.Errorf("Created = %s; want it not before the run's start %s", st.Created, before)
		}
	})
}

func TestReviewABranchWithACRLFCommit(t *testing.T) {
	e := newEnv(t)
	sh(t, e.primary, "git", "remote", "remove", "origin")
	sh(t, e.primary, "git", "switch", "--quiet", "-c", "kingpin/x")
	if err := os.WriteFile(filepath.Join(e.primary, "feature.txt"), []byte("the feature\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sh(t, e.primary, "git", "add", "feature.txt")
	msg := filepath.Join(t.TempDir(), "msg")
	if err := os.WriteFile(msg, []byte("feat: crlf\r\n\r\nline one\r\nline two\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sh(t, e.primary, "git", "commit", "--quiet", "--cleanup=verbatim", "-F", msg)
	sh(t, e.primary, "git", "switch", "--quiet", "main")
	if body := sh(t, e.primary, "git", "log", "-1", "--format=%b", "kingpin/x"); !strings.Contains(body, "\r") {
		t.Fatalf("premise failed: git log -1 --format=%%b kingpin/x = %q has no CR", body)
	}
	code, out := runReview(t, "kingpin/x")
	if code != 0 {
		t.Fatalf("review kingpin/x with a CRLF commit: exit %d:\n%s", code, out)
	}
	dir, _ := onlyRun(t)
	got, err := os.ReadFile(dir.File(run.DescriptionFile))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(got), "\r") || !strings.Contains(string(got), "line one\nline two") {
		t.Errorf("description.md = %q; want no CR and line one followed by line two", got)
	}
}

func TestReviewABranchRecordsItsHeadBeforeSetup(t *testing.T) {
	for _, c := range []struct {
		name  string
		local bool
	}{
		{"local", true},
		{"branch", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			var head string
			if c.local {
				sh(t, e.primary, "git", "remote", "remove", "origin")
				makeBranch(t, e, "kingpin/x", reviewCommit{subject: "feat: x"})
				head = sh(t, e.primary, "git", "rev-parse", "refs/heads/kingpin/x")
			} else {
				branchOrigin(t, e)
				makeBranch(t, e, "kingpin/x", reviewCommit{subject: "feat: x"})
				pushBranch(t, e, "kingpin/x")
				head = sh(t, e.primary, "git", "--git-dir", e.origin, "rev-parse", "refs/heads/kingpin/x")
			}
			t.Setenv("FAKE_GIT_FAIL", "worktree add")
			fakeGitOnPath(t)
			code, out := runReview(t, "kingpin/x")
			if code == 0 {
				t.Fatalf("review kingpin/x with worktree add failing: exit 0:\n%s", out)
			}
			_, st := onlyRun(t)
			if st.Status != run.Stopped {
				t.Fatalf("status = %q; want stopped: %s", st.Status, st.Reason)
			}
			if !strings.Contains(st.Reason, "injected failure of worktree add") {
				t.Errorf("reason = %q; want it holding injected failure of worktree add", st.Reason)
			}
			if st.Pushed != head {
				t.Errorf("Pushed = %q; want the branch head recorded before Setup %q", st.Pushed, head)
			}
		})
	}
}

func TestReviewALocalBranchThatMovedBeforeSetup(t *testing.T) {
	e := newEnv(t)
	sh(t, e.primary, "git", "remote", "remove", "origin")
	makeBranch(t, e, "kingpin/x", reviewCommit{subject: "feat: x"})
	t.Setenv("FAKE_GIT_FAIL", "worktree add")
	fakeGitOnPath(t)
	code, out := runReview(t, "kingpin/x")
	if code == 0 {
		t.Fatalf("review with worktree add failing: exit 0:\n%s", out)
	}
	_, st := onlyRun(t)
	if st.Status != run.Stopped {
		t.Fatalf("first run status = %q; want stopped: %s", st.Status, st.Reason)
	}
	handle := st.Handle()

	t.Setenv("FAKE_GIT_FAIL", "no-such-git-call")
	sh(t, e.primary, "git", "switch", "--quiet", "kingpin/x")
	if err := os.WriteFile(filepath.Join(e.primary, "moved.txt"), []byte("moved\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sh(t, e.primary, "git", "add", "moved.txt")
	sh(t, e.primary, "git", "commit", "--quiet", "-m", "feat: moved")
	sh(t, e.primary, "git", "switch", "--quiet", "main")

	code, out = kingpin(t, "resume", "--run", handle)
	if code != 1 {
		t.Fatalf("resume of the stopped review: exit %d:\n%s; want exit 1", code, out)
	}
	_, st = onlyRun(t)
	if st.Status != run.Ended || st.Ready {
		t.Fatalf("after resume: status %q, ready %v; want ended, not ready: %s", st.Status, st.Ready, st.Reason)
	}
	if want := "kingpin review kingpin/x --base main starts a new one on the branch as it is now"; !strings.Contains(st.Reason, want) {
		t.Errorf("reason = %q; want it to contain %q", st.Reason, want)
	}
	if _, err := os.Stat(st.Worktree); !os.IsNotExist(err) {
		t.Errorf("the ended run's worktree %s is still there: %v", st.Worktree, err)
	}
	if strings.Contains(out, "kingpin resume --run "+handle+" goes on") {
		t.Errorf("resume output still says the run goes on:\n%s", out)
	}
	list := sh(t, e.primary, "git", "worktree", "list", "--porcelain")
	for _, line := range strings.Split(list, "\n") {
		if line == "branch refs/heads/kingpin/x" {
			t.Errorf("the ended run left the branch kingpin/x checked out in a worktree:\n%s", list)
		}
	}
}
