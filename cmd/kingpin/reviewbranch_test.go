package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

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

type reviewCommit struct{ subject, body string }

// makeBranch creates branch name from main in the primary checkout, commits
// each message on it, and switches back to main.
func makeBranch(t *testing.T, e *env, name string, commits ...reviewCommit) {
	t.Helper()
	sh(t, e.primary, "git", "switch", "--quiet", "-c", name)
	for i, c := range commits {
		file := fmt.Sprintf("branch-%d.txt", i)
		if err := os.WriteFile(filepath.Join(e.primary, file), []byte(c.subject+"\n"), 0o600); err != nil {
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
