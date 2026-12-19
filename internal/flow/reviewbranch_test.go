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
	"github.com/jvinet/kingpin/internal/review"
	"github.com/jvinet/kingpin/internal/run"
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
				// No blocking finding, so the review ends without a fix turn,
				// whose prompt is not yet written for a branch review run.
				w.agent.findings = map[int][]review.Finding{1: {}}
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

func TestABranchReviewStopsOnAMovedBranch(t *testing.T) {
	for _, c := range []struct {
		name string
		mod  func(string) func(*run.State)
		want func(head, other string) string
	}{
		{
			name: "branch",
			mod:  func(string) func(*run.State) { return branchReview(sha("other"), false) },
			want: func(head, other string) string {
				return fmt.Sprintf("the worktree's HEAD %s is not %s, the head of kingpin/x on origin as the run was created", short(head), short(other))
			},
		},
		{
			name: "local",
			mod:  func(string) func(*run.State) { return branchReview(sha("other"), true) },
			want: func(head, other string) string {
				return fmt.Sprintf("the worktree's HEAD %s is not %s, the head of kingpin/x (local) as the run was created", short(head), short(other))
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
				if st.Status != run.Stopped {
					t.Fatalf("status = %s; want stopped", st.Status)
				}
				if want := c.want(head, sha("other")); st.Reason != want {
					t.Errorf("reason = %q; want %q", st.Reason, want)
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
