package flow

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/profile"
	"github.com/jvinet/kingpin/internal/run"
	"github.com/jvinet/kingpin/internal/status"
)

// branchReview makes st a review run of the branch kingpin/x, at head, in a
// run with no pull request: on origin or local.
func branchReview(head string, local bool) func(*run.State) {
	return func(st *run.State) {
		if local {
			localRun(st)
		} else {
			branchRun(st)
		}
		st.Kind, st.Issue, st.PR, st.Title, st.Branch = run.KindReview, nil, nil, "kingpin/x", "kingpin/x"
		st.Pushed, st.Round = head, 1
	}
}

func TestABranchReviewWritesItsDescriptionAtSetup(t *testing.T) {
	for _, c := range []struct {
		name  string
		local bool
		where string
	}{
		{"branch", false, "the description of kingpin/x on origin is "},
		{"local", true, "the description of kingpin/x (local) is "},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				w.noGH = true
				w.repo.branch = "kingpin/x"
				head, err := w.repo.Head(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				d := w.newRun(branchReview(head, c.local))
				if err := d.WriteFile("issue.md", []byte("# kingpin/x\n\nThe commits on kingpin/x.\n")); err != nil {
					t.Fatal(err)
				}
				deps := w.deps()
				sink := deps.Sink
				var atChecks string
				captured := false
				deps.Sink = func(e harness.Event) {
					if !captured && e.Kind == KindStep && e.Text == StepChecks {
						captured = true
						b, _ := os.ReadFile(d.File(run.DescriptionFile))
						atChecks = string(b)
					}
					sink(e)
				}
				l, err := New(d, deps)
				if err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithTimeout(t.Context(), 6*time.Hour)
				defer cancel()
				if err := l.Run(ctx); err != nil {
					t.Fatal(err)
				}
				st := w.state(d)
				if st.Status != run.Ended || !st.Ready {
					t.Fatalf("%s: %s", st.Status, st.Reason)
				}
				if atChecks != "The commits on kingpin/x.\n" {
					t.Errorf("description.md when Checks began = %q; want it written at Setup", atChecks)
				}
				body, err := os.ReadFile(d.File(run.DescriptionFile))
				if err != nil {
					t.Fatal(err)
				}
				if string(body) != "The commits on kingpin/x.\n" {
					t.Errorf("description.md = %q; want %q", body, "The commits on kingpin/x.\n")
				}
				want := c.where + d.File(run.DescriptionFile)
				found := false
				for _, e := range eventsOf(t, d, KindInfo) {
					if e.Text == want {
						found = true
						break
					}
				}
				if !found {
					t.Errorf("no info event %q: %+v", want, eventsOf(t, d, KindInfo))
				}
			})
		})
	}
}

func TestABranchReviewsDescriptionDropsCRs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.repo.branch = "kingpin/x"
		head, err := w.repo.Head(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		d := w.newRun(branchReview(head, false))
		if err := d.WriteFile("issue.md", []byte("# kingpin/x\r\n\r\nline one\r\nline two\r\n")); err != nil {
			t.Fatal(err)
		}
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		body, err := os.ReadFile(d.File(run.DescriptionFile))
		if err != nil {
			t.Fatal(err)
		}
		if string(body) != "line one\nline two\n" {
			t.Errorf("description.md = %q; want %q", body, "line one\nline two\n")
		}
	})
}

func TestABranchReviewStopsWhenItCannotWriteItsDescription(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.repo.branch = "kingpin/x"
		head, err := w.repo.Head(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		d := w.newRun(branchReview(head, false))
		if err := d.WriteFile("issue.md", []byte("# kingpin/x\n\nline one\n")); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(d.File(run.DescriptionFile), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(d.File(run.DescriptionFile, "keep"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped {
			t.Fatalf("status = %q; want stopped: %s", st.Status, st.Reason)
		}
		if !strings.HasPrefix(st.Reason, "writing the description") {
			t.Errorf("reason = %q; want it to start with writing the description", st.Reason)
		}
	})
}

func TestAReviewOnAMovedBranch(t *testing.T) {
	for _, c := range []struct {
		name   string
		mod    func(string) func(*run.State)
		status string
		ready  bool
		want   func(head, other string) string
	}{
		{
			name:   "branch",
			mod:    func(string) func(*run.State) { return branchReview(sha("other"), false) },
			status: run.Ended,
			want: func(head, other string) string {
				return fmt.Sprintf("the worktree's HEAD %s is not %s, the head of kingpin/x on origin as the run was created, so the run ends: kingpin review kingpin/x --base main starts a new one on the branch as it is now", short(head), short(other))
			},
		},
		{
			name:   "local",
			mod:    func(string) func(*run.State) { return branchReview(sha("other"), true) },
			status: run.Ended,
			want: func(head, other string) string {
				return fmt.Sprintf("the worktree's HEAD %s is not %s, the head of kingpin/x (local) as the run was created, so the run ends: kingpin review kingpin/x --base main starts a new one on the branch as it is now", short(head), short(other))
			},
		},
		{
			name: "pull request",
			mod: func(string) func(*run.State) {
				return func(st *run.State) {
					st.Kind, st.Issue, st.PR, st.Pushed, st.Round = run.KindReview, nil,
						&run.PR{Number: 7, URL: "https://github.com/o/r/pull/7"}, sha("other"), 1
				}
			},
			status: run.Stopped,
			want: func(head, other string) string {
				return fmt.Sprintf("the worktree's HEAD %s is not the pull request's head %s", short(head), short(other))
			},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				w.noGH = true
				w.repo.branch = "kingpin/x"
				head, err := w.repo.Head(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				d := w.newRun(c.mod(head))
				st := mustLoop(t, w, d)
				if st.Status != c.status || st.Ready != c.ready {
					t.Fatalf("status = %q, ready %v; want %q, %v", st.Status, st.Ready, c.status, c.ready)
				}
				if want := c.want(head, sha("other")); st.Reason != want {
					t.Errorf("reason = %q; want %q", st.Reason, want)
				}
				if c.status == run.Ended {
					if strings.Contains(st.Reason, "kingpin cancel") {
						t.Errorf("reason = %q; want no kingpin cancel", st.Reason)
					}
					if !strings.Contains(st.Reason, ReviewCommand(st)) {
						t.Errorf("reason = %q; want it to contain %q", st.Reason, ReviewCommand(st))
					}
					removed := false
					for _, info := range infos(w) {
						if strings.Contains(info, "removed the worktree") {
							removed = true
						}
					}
					if !removed {
						t.Errorf("no info event says the worktree was removed: %q", infos(w))
					}
				}
			})
		})
	}
}

func TestABranchReviewWithoutItsIssueStops(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.repo.branch = "kingpin/x"
		head, err := w.repo.Head(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		d := w.newRun(branchReview(head, false))
		if err := os.Remove(d.File("issue.md")); err != nil {
			t.Fatal(err)
		}
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped {
			t.Fatalf("status = %s; want stopped", st.Status)
		}
		if !strings.HasPrefix(st.Reason, "writing the description ") || !strings.Contains(st.Reason, "issue.md") {
			t.Errorf("reason = %q; want a stop writing the description of issue.md", st.Reason)
		}
	})
}

func TestABranchReviewsDescriptionCarriesItsDecisions(t *testing.T) {
	w := newWorld(t)
	w.noGH = true
	w.repo.branch = "kingpin/x"
	head, err := w.repo.Head(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	d := w.newRun(branchReview(head, false))
	if err := d.WriteFile("issue.md", []byte("# kingpin/x\n\nThe commits on kingpin/x.\n")); err != nil {
		t.Fatal(err)
	}
	st := w.state(d)
	st.Decisions = []run.Decision{{Decision: "Keep X", By: run.ByPerson}}
	l, err := newLoop(d, st, w.deps())
	if err != nil {
		t.Fatal(err)
	}
	section := DecisionsSection(st.Decisions)
	if err := l.syncDescription(); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(d.File(run.DescriptionFile))
	if err != nil {
		t.Fatal(err)
	}
	if want := "The commits on kingpin/x.\n\n" + section + "\n"; string(body) != want {
		t.Errorf("description.md = %q; want %q", body, want)
	}
	if err := d.WriteFile("issue.md", []byte("# kingpin/x\n")); err != nil {
		t.Fatal(err)
	}
	if err := l.syncDescription(); err != nil {
		t.Fatal(err)
	}
	body, err = os.ReadFile(d.File(run.DescriptionFile))
	if err != nil {
		t.Fatal(err)
	}
	if want := section + "\n"; string(body) != want {
		t.Errorf("description.md with no body = %q; want %q", body, want)
	}
	l.st.Decisions = nil
	if err := l.syncDescription(); err != nil {
		t.Fatal(err)
	}
	body, err = os.ReadFile(d.File(run.DescriptionFile))
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "" {
		t.Errorf("description.md with no body and no decisions = %q; want empty", body)
	}
}

func TestAPRReviewWritesNoDescription(t *testing.T) {
	w := newWorld(t)
	d := w.newRun(func(st *run.State) {
		st.Kind, st.Issue, st.Pushed, st.Round = run.KindReview, nil, sha("head"), 1
		st.PR = &run.PR{Number: 7, URL: "https://github.com/o/r/pull/7"}
		st.Publish = run.PublishPR
	})
	l, err := newLoop(d, w.state(d), w.deps())
	if err != nil {
		t.Fatal(err)
	}
	if err := l.syncDescription(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(d.File(run.DescriptionFile)); !os.IsNotExist(err) {
		t.Errorf("a PR review run wrote description.md: %v", err)
	}
}

// newBranchReview makes a branch review run of kingpin/x, with issue.md
// saying what the branch is for.
func newBranchReview(t *testing.T, local bool) (*world, *run.Dir) {
	t.Helper()
	w := newWorld(t)
	w.noGH = true
	w.repo.branch = "kingpin/x"
	head, err := w.repo.Head(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	d := w.newRun(branchReview(head, local))
	if err := d.WriteFile("issue.md", []byte("# kingpin/x\n\nThe commits on kingpin/x.\n")); err != nil {
		t.Fatal(err)
	}
	return w, d
}

func TestABranchReviewsLeadReadsWhatTheBranchIsFor(t *testing.T) {
	for _, c := range []struct {
		name    string
		local   bool
		baseRef string
	}{
		{"branch", false, "origin/main"},
		{"local", true, "refs/heads/main"},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w, d := newBranchReview(t, c.local)
				st := mustLoop(t, w, d)
				if st.Status != run.Ended || !st.Ready || st.Round != 2 {
					t.Fatalf("the branch review is %s in round %d (ready %v): %s", st.Status, st.Round, st.Ready, st.Reason)
				}
				fix := leadPrompt(t, w, "## Step: fix the review's findings")
				for _, want := range []string{
					fmt.Sprintf("You did not write this branch. Before you change anything, read what it is\nfor, below, and its whole diff (`git diff %s...HEAD`).", c.baseRef),
					"Title: kingpin/x\n\n> The commits on kingpin/x.",
					"- Branch under review: kingpin/x, written before this run.\n",
				} {
					if !strings.Contains(fix, want) {
						t.Errorf("the lead's fix prompt lacks %q:\n%s", want, fix)
					}
				}
				for _, unwanted := range []string{"gh pr view", "pull request #", "summary", `"description"`} {
					if strings.Contains(fix, unwanted) {
						t.Errorf("the lead's fix prompt contains %q:\n%s", unwanted, fix)
					}
				}
				body, err := os.ReadFile(d.File(run.DescriptionFile))
				if err != nil {
					t.Fatal(err)
				}
				if string(body) != "The commits on kingpin/x.\n" {
					t.Errorf("description.md = %q; want %q", body, "The commits on kingpin/x.\n")
				}
			})
		})
	}
}

func TestABranchReviewsReviewerQuotesItsTitleAndDescription(t *testing.T) {
	for _, c := range []struct {
		name  string
		local bool
	}{
		{"branch", false},
		{"local", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w, d := newBranchReview(t, c.local)
				st := mustLoop(t, w, d)
				if st.Status != run.Ended || !st.Ready || st.Round != 2 {
					t.Fatalf("the branch review is %s in round %d (ready %v): %s", st.Status, st.Round, st.Ready, st.Reason)
				}
				prompts := w.prompts[profile.Reviewer]
				if len(prompts) == 0 {
					t.Fatal("the reviewer got no prompt")
				}
				first := prompts[0]
				for _, want := range []string{
					"Title: kingpin/x\n\n> The commits on kingpin/x.",
					`The issue: the branch's title and description, quoted below under "## The description".`,
				} {
					if !strings.Contains(first, want) {
						t.Errorf("the reviewer's first prompt lacks %q:\n%s", want, first)
					}
				}
			})
		})
	}
}

func TestABranchReviewSendsBackASummary(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w, d := newBranchReview(t, false)
		sent := false
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			first := !sent && strings.Contains(prompt, "## Step: fix the review's findings")
			if role != profile.Lead || !first && !strings.Contains(prompt, "## kingpin could not accept your status") {
				return "", false, false
			}
			sent = true
			fs := status.FixedStatus{Status: "fixed", Fixes: []status.Fix{{Item: "R1-F1", Commit: w.repo.commit("fix: round 1")[:10]}}}
			if first {
				fs.Summary = "A better description."
			}
			return reply("Fixed.", fs), false, true
		}
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 2 {
			t.Fatalf("the branch review is %s in round %d (ready %v): %s", st.Status, st.Round, st.Ready, st.Reason)
		}
		correction := leadPrompt(t, w, "## kingpin could not accept your status")
		want := "- fixed: kingpin did not write this branch's description and does not rewrite it: send no \"summary\", " +
			"no \"requirements\" and no \"description\"; reject a finding about the description alone, and say what the description should say\n"
		if !strings.Contains(correction, want) {
			t.Errorf("the correction lacks %q:\n%s", want, correction)
		}
		if strings.Contains(correction, "pull request") {
			t.Errorf("the correction names a pull request:\n%s", correction)
		}
		body, err := os.ReadFile(d.File(run.DescriptionFile))
		if err != nil {
			t.Fatal(err)
		}
		if string(body) != "The commits on kingpin/x.\n" {
			t.Errorf("description.md = %q; want %q", body, "The commits on kingpin/x.\n")
		}
	})
}

func TestBranchPurposeWithoutADescription(t *testing.T) {
	w := newWorld(t)
	head, err := w.repo.Head(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	d := w.newRun(branchReview(head, false))
	if err := d.WriteFile(run.DescriptionFile, []byte("")); err != nil {
		t.Fatal(err)
	}
	l, err := newLoop(d, w.state(d), w.deps())
	if err != nil {
		t.Fatal(err)
	}
	if got, want := l.branchPurpose(), "Title: kingpin/x\n\n(no description)"; got != want {
		t.Errorf("branchPurpose = %q; want %q", got, want)
	}
	if err := os.Remove(d.File(run.DescriptionFile)); err != nil {
		t.Fatal(err)
	}
	if got := l.branchPurpose(); !strings.HasPrefix(got, "Title: kingpin/x\n\n") ||
		!strings.HasSuffix(got, "(description.md is missing from the run directory)") {
		t.Errorf("branchPurpose with no description.md = %q; want the missing-description text", got)
	}
}
