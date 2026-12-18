package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jvinet/kingpin/internal/flow"
	"github.com/jvinet/kingpin/internal/review"
	"github.com/jvinet/kingpin/internal/run"
)

// A local ship runs end to end with no remote: it ships to a ready verdict in
// round 1, never calls gh, pushes nothing, keeps its branch, and records no
// warnings.
func TestShipALocalRunToReady(t *testing.T) {
	for _, c := range []struct {
		name    string
		prepare func(t *testing.T, e *env) (reason string, extra, missing []string)
	}{
		{
			name: "no remote",
			prepare: func(t *testing.T, e *env) (string, []string, []string) {
				sh(t, e.primary, "git", "remote", "remove", "origin")
				return "this repository has no remote", nil, nil
			},
		},
		{
			name: "--publish local, unreachable remote",
			prepare: func(t *testing.T, e *env) (string, []string, []string) {
				missing := filepath.Join(t.TempDir(), "missing.git")
				sh(t, e.primary, "git", "config", "--unset", "url."+e.origin+".insteadOf")
				sh(t, e.primary, "git", "config", "remote.origin.url", missing)
				return "--publish local chose it", []string{"--publish", "local"}, []string{missing}
			},
		},
		{
			name: "other remotes only",
			prepare: func(t *testing.T, e *env) (string, []string, []string) {
				missing := filepath.Join(t.TempDir(), "missing-upstream.git")
				sh(t, e.primary, "git", "remote", "remove", "origin")
				sh(t, e.primary, "git", "remote", "add", "upstream", missing)
				return "this repository has no origin; it has the remote upstream, and kingpin pushes to origin only, so the run pushes nothing", nil, []string{missing}
			},
		},
		{
			name: "a tag named main at an older commit",
			prepare: func(t *testing.T, e *env) (string, []string, []string) {
				sh(t, e.primary, "git", "remote", "remove", "origin")
				init := sh(t, e.primary, "git", "rev-parse", "HEAD")
				if err := os.WriteFile(filepath.Join(e.primary, "other.txt"), []byte("other\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				sh(t, e.primary, "git", "add", "other.txt")
				sh(t, e.primary, "git", "commit", "--quiet", "-m", "feat: other")
				sh(t, e.primary, "git", "tag", "main", init)
				return "this repository has no remote", nil, nil
			},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			reason, extra, missing := c.prepare(t, e)
			originRefs := sh(t, e.primary, "git", "--git-dir", e.origin, "for-each-ref")
			mainBefore := sh(t, e.primary, "git", "rev-parse", "refs/heads/main")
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
			dir, st := onlyRun(t)
			if st.Status != run.Ended || !st.Ready || st.Round != 1 || st.Publish != run.PublishLocal || st.Pushed != st.Reviewed {
				t.Fatalf("run: status %s, ready %v, round %d, publish %q, pushed %q, reviewed %q: %s",
					st.Status, st.Ready, st.Round, st.Publish, st.Pushed, st.Reviewed, st.Reason)
			}
			if want := fmt.Sprintf("  keeps the branch in this repository, with no remote: %s\n", reason); !strings.Contains(out, want) {
				t.Errorf("ship output lacks %q:\n%s", want, out)
			}
			if want := "branch " + st.Branch + " (local)"; !strings.Contains(out, want) {
				t.Errorf("ship output lacks %q:\n%s", want, out)
			}
			if want := "published " + short10(st.Pushed) + " on " + st.Branch + " (no remote)"; !strings.Contains(out, want) {
				t.Errorf("ship output lacks %q:\n%s", want, out)
			}
			if want := "ready to merge: " + st.Branch + " (local), round 1"; !strings.Contains(out, want) {
				t.Errorf("ship output lacks %q:\n%s", want, out)
			}
			// The required reason for other remotes names origin and pushing;
			// strip it so the check covers every line kingpin writes around it.
			checkLocalOutput(t, strings.ReplaceAll(out, reason, ""))

			watchCode, watchOut := kingpin(t, "watch", "--run", st.Code, "--plain", "--no-follow")
			if watchCode != 0 {
				t.Fatalf("watch: exit %d:\n%s", watchCode, watchOut)
			}
			checkLocalOutput(t, strings.ReplaceAll(watchOut, reason, ""))

			evs, err := dir.Events()
			if err != nil {
				t.Fatal(err)
			}
			for _, ev := range evs {
				if ev.Kind == flow.KindWarning {
					t.Errorf("a local ship logged a warning: %q", ev.Text)
				}
			}
			if _, err := os.Stat(filepath.Join(e.fakes, "gh.log")); !os.IsNotExist(err) {
				b, _ := os.ReadFile(filepath.Join(e.fakes, "gh.log"))
				t.Errorf("a local ship called gh:\n%s", b)
			}
			if afterRefs := sh(t, e.primary, "git", "--git-dir", e.origin, "for-each-ref"); afterRefs != originRefs {
				t.Errorf("origin's refs changed:\n%s\nwas\n%s", afterRefs, originRefs)
			}
			for _, path := range missing {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Errorf("the missing path %s was created: %v", path, err)
				}
			}
			if got := sh(t, e.primary, "git", "rev-parse", "refs/heads/main"); got != mainBefore {
				t.Errorf("refs/heads/main moved from %s to %s", mainBefore, got)
			}
			if _, err := os.Stat(st.Worktree); !os.IsNotExist(err) {
				t.Errorf("the worktree %s is still there: %v", st.Worktree, err)
			}
			if got := sh(t, e.primary, "git", "rev-parse", "refs/heads/"+st.Branch); got != st.Reviewed {
				t.Errorf("refs/heads/%s = %q, want the reviewed commit %q", st.Branch, got, st.Reviewed)
			}
			desc, err := os.ReadFile(dir.File(run.DescriptionFile))
			if err != nil {
				t.Fatalf("description.md: %v", err)
			}
			if !strings.Contains(string(desc), "Add the feature") {
				t.Errorf("description.md lacks the issue title:\n%s", desc)
			}
			comments, err := filepath.Glob(dir.File("rounds", "1", "comments", "*.md"))
			if err != nil || len(comments) == 0 {
				t.Fatalf("no review comment file: %v, %v", comments, err)
			}
			marked := false
			for _, path := range comments {
				b, err := os.ReadFile(path)
				if err == nil && review.HasMarker(string(b), st.ID, 1, review.KindReview) {
					marked = true
				}
			}
			if !marked {
				t.Errorf("round 1's comment files lack the review marker: %v", comments)
			}
			statusCode, statusOut := kingpin(t, "status", "--run", st.Code)
			if statusCode != 0 || !strings.Contains(statusOut, "none: "+st.Branch+" (local), with no remote") {
				t.Errorf("status: exit %d:\n%s", statusCode, statusOut)
			}

			promptPaths, err := filepath.Glob(dir.File("turns", "*", "prompt.md"))
			if err != nil || len(promptPaths) == 0 {
				t.Fatalf("prompts: %v, %v", promptPaths, err)
			}
			var reviewerPrompt, firstLead string
			for _, path := range promptPaths {
				b, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				text := string(b)
				for _, re := range []*regexp.Regexp{
					regexp.MustCompile(`origin`),
					regexp.MustCompile(`\bgh\s`),
					regexp.MustCompile(`pull request`),
				} {
					if got := re.FindString(text); got != "" {
						t.Errorf("%s matches %s (%q):\n%s", path, re, got, text)
					}
				}
				if strings.Contains(text, "# You are the lead in a kingpin run") && firstLead == "" {
					firstLead = text
				}
				if strings.Contains(text, "## What you review") && reviewerPrompt == "" {
					reviewerPrompt = text
				}
			}
			if !strings.Contains(firstLead, "refs/heads/main") {
				t.Errorf("the lead's first prompt lacks refs/heads/main:\n%s", firstLead)
			}
			if c.name == "a tag named main at an older commit" {
				if reviewerPrompt == "" {
					t.Fatal("no reviewer prompt")
				}
				i := strings.Index(reviewerPrompt, "## What you review")
				section := reviewerPrompt[i:]
				if j := strings.Index(section[len("## What you review"):], "\n## "); j >= 0 {
					section = section[:len("## What you review")+j]
				}
				if !strings.Contains(section, "feature.txt") || strings.Contains(section, "other.txt") {
					t.Errorf("reviewer's What you review section names the wrong files:\n%s", section)
				}
			}
		})
	}
}

// A second local run given only --worktree still gets a free branch name, so
// it starts at the base rather than on the earlier run's commits; its run ID
// comes from its own Now.
func TestASecondLocalRunWithAWorktreeStartsAtTheBase(t *testing.T) {
	e := newEnv(t)
	sh(t, e.primary, "git", "remote", "remove", "origin")
	const issueText = "Add the feature\n\nThe repository needs feature.txt.\n"
	issue := filepath.Join(t.TempDir(), "issue.md")
	if err := os.WriteFile(issue, []byte(issueText), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out := kingpin(t, "ship", "--file", issue, "--lead", "claude:opus:high", "--reviewer", "claude:sonnet"); code != 0 {
		claudeLog, _ := os.ReadFile(filepath.Join(e.fakes, "claude.log"))
		t.Fatalf("ship: exit %d:\n%s\nclaude calls:\n%s", code, out, claudeLog)
	}
	_, first := onlyRun(t)
	if first.Status != run.Ended || !first.Ready {
		t.Fatalf("first run: %s: %s", first.Status, first.Reason)
	}
	firstBranch, firstReviewed := first.Branch, first.Reviewed
	local, err := flow.ParseLocalIssue(issueText, false)
	if err != nil {
		t.Fatal(err)
	}
	secondWT := filepath.Join(t.TempDir(), "second")
	dir, err := flow.CreateShip(t.Context(), flow.ShipInput{
		Root: run.Root(), Primary: e.primary,
		Publish: run.PublishLocal, PublishWhy: "this repository has no remote",
		Base: "main", BaseWhy: first.BaseWhy,
		Local:    &local,
		Bindings: first.Bindings, Prompts: first.Prompts, Limits: first.Limits,
		Worktree: secondWT,
		Now:      first.Created.Add(time.Hour),
	})
	if err != nil {
		t.Fatalf("CreateShip: %v", err)
	}
	second, err := dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := flow.MakeWorktree(t.Context(), second); err != nil {
		t.Fatalf("MakeWorktree: %v", err)
	}
	if second.Branch != firstBranch+"-2" {
		t.Errorf("second branch = %q, want %q", second.Branch, firstBranch+"-2")
	}
	if _, err := os.Stat(secondWT); err != nil {
		t.Errorf("the second worktree is missing: %v", err)
	}
	if got := sh(t, secondWT, "git", "symbolic-ref", "--short", "HEAD"); got != second.Branch {
		t.Errorf("second worktree is on %q, want %q", got, second.Branch)
	}
	if got, want := sh(t, secondWT, "git", "rev-parse", "HEAD"), sh(t, e.primary, "git", "rev-parse", "refs/heads/main"); got != want {
		t.Errorf("second worktree HEAD = %q, want the base %q", got, want)
	}
	if err := exec.Command("git", "-C", secondWT, "merge-base", "--is-ancestor", firstReviewed, "HEAD").Run(); err == nil {
		t.Errorf("second run holds the first run's reviewed commit %s", firstReviewed[:10])
	}
	if got := sh(t, e.primary, "git", "rev-parse", "refs/heads/"+firstBranch); got != firstReviewed {
		t.Errorf("refs/heads/%s = %q, want %q", firstBranch, got, firstReviewed)
	}
	sh(t, e.primary, "git", "worktree", "remove", "--force", secondWT)
}
