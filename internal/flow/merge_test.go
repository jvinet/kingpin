package flow

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/jvinet/kingpin/internal/github"
	"github.com/jvinet/kingpin/internal/run"
)

// After a ready verdict, a person merges the PR: kingpin merges the commit
// the ready review read, by the person's default method, with a ship run's
// branch, and records the merge in run.json and as an event in the ready
// review's round. Once merged, nothing merges or reopens the run again, and
// GitHub is not asked.
func TestMergeMergesTheCommitTheReviewRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := readyRun(t, w)
		if why := CanMerge(st); why != "" {
			t.Fatalf("CanMerge: %s", why)
		}
		said, err := Merge(t.Context(), d, st, w.deps())
		if err != nil {
			t.Fatal(err)
		}
		pr := w.gh.prs[0]
		if got, want := w.gh.mergeCalls(), []mergeCall{{pr.Number, "squash", st.Reviewed, true}}; !slices.Equal(got, want) {
			t.Errorf("merges %+v, want %+v", got, want)
		}
		what := pr.URL + " into main by squash, as " + short(mergedAs)
		if said != "Merged "+what+"." {
			t.Errorf("said %q", said)
		}
		st = w.state(d)
		if st.Status != run.Ended || !st.Ready || st.Reason != "merged: "+what {
			t.Errorf("after the merge: %s, ready %v: %s", st.Status, st.Ready, st.Reason)
		}
		if m := st.Merged; m == nil || m.At.IsZero() || *m != (run.Merge{At: m.At, Base: "main", Commit: mergedAs, Method: "squash"}) {
			t.Errorf("merged %+v", m)
		}
		ev := eventsOf(t, d, KindMerged)
		if len(ev) != 1 || ev[0].Text != "a person merged "+what || ev[0].Step != StepReview || ev[0].Round != 2 {
			t.Errorf("merge events: %+v", ev)
		}

		if why := CanMerge(st); why != "run r-1's PR is merged: "+pr.URL {
			t.Errorf("CanMerge after the merge: %q", why)
		}
		if _, err := Merge(t.Context(), d, st, w.deps()); err == nil || !strings.Contains(err.Error(), "PR is merged") {
			t.Errorf("a second merge: %v", err)
		}
		if _, err := Reopen(t.Context(), d, st, w.deps(), []string{"low"}, ""); err == nil || !strings.Contains(err.Error(), "is merged ("+pr.URL+"), so there is nothing to reopen") {
			t.Errorf("a reopen after the merge: %v", err)
		}
		if n := len(w.gh.mergeCalls()); n != 1 || w.restored != 0 {
			t.Errorf("after the merge: %d merges, worktree made again %d times", n, w.restored)
		}
	})
}

// A review run's branch is the PR's, and was there before the run, so the
// merge keeps it, as the run's end does.
func TestMergeKeepsAReviewRunsBranch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.method = github.MethodRebase
		d, st := readyRun(t, w)
		st.Kind = run.KindReview
		if _, err := Merge(t.Context(), d, st, w.deps()); err != nil {
			t.Fatal(err)
		}
		if got, want := w.gh.mergeCalls(), []mergeCall{{w.gh.prs[0].Number, "rebase", st.Reviewed, false}}; !slices.Equal(got, want) {
			t.Errorf("merges %+v, want %+v", got, want)
		}
	})
}

// Merge records nothing unless GitHub merged: it asks nothing of GitHub
// unless the run ended ready and its PR is open at the reviewed commit, and
// a merge GitHub refuses changes nothing.
func TestMergeRefuses(t *testing.T) {
	for _, c := range []struct {
		name   string
		mod    func(w *world, st *run.State)
		err    string
		merges int
	}{
		{name: "not ended", err: "has not ended: kingpin merges a PR only once a review finds it ready to merge",
			mod: func(_ *world, st *run.State) { st.Status = run.Stopped }},
		{name: "canceled", err: "ended without a ready verdict (canceled by a person)",
			mod: func(_ *world, st *run.State) { st.Ready, st.Reason = false, "canceled by a person" }},
		{name: "no reviewed commit", err: "does not record the commit its last review read",
			mod: func(_ *world, st *run.State) { st.Reviewed = "" }},
		{name: "closed", err: "is closed, so there is nothing to merge",
			mod: func(w *world, _ *run.State) { w.gh.prs[0].State = "CLOSED" }},
		{name: "pushed since", err: "and round 2's review read",
			mod: func(w *world, _ *run.State) {
				w.repo.commit("fix: by hand")
				_ = w.repo.Push(context.Background(), w.repo.branch)
			}},
		{name: "conflicting", err: "conflicts with main, so GitHub cannot merge it: :fix reopens the run, the lead merges main in",
			mod: func(w *world, _ *run.State) { w.repo.origin, w.gh.conflict = sha("main moved on"), true }},
		{name: "no method", err: "reading how to merge a PR in o/r: HTTP 502",
			mod: func(w *world, _ *run.State) { w.gh.methodErr = errors.New("HTTP 502") }},
		{name: "GitHub refuses", err: "the base branch policy prohibits the merge", merges: 1,
			mod: func(w *world, _ *run.State) {
				w.gh.onMerge = func(*github.PR) error { return errors.New("the base branch policy prohibits the merge") }
			}},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				d, st := readyRun(t, w)
				reason := st.Reason
				c.mod(w, st)
				_, err := Merge(t.Context(), d, st, w.deps())
				if err == nil || !strings.Contains(err.Error(), c.err) {
					t.Fatalf("error %v, want %q", err, c.err)
				}
				if n := len(w.gh.mergeCalls()); n != c.merges {
					t.Errorf("%d merges, want %d", n, c.merges)
				}
				after := w.state(d)
				if after.Merged != nil || after.Reason != reason {
					t.Errorf("the run changed: merged %+v, reason %q", after.Merged, after.Reason)
				}
				if n := len(eventsOf(t, d, KindMerged)); n != 0 {
					t.Errorf("%d merge events", n)
				}
			})
		})
	}
}

// A merge refused because the PR moved names the command that reviews it as
// it is now.
func TestMergeAMovedPRNamesItsReviewCommand(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := readyRun(t, w)
		w.repo.commit("fix: by hand")
		if err := w.repo.Push(t.Context(), w.repo.branch); err != nil {
			t.Fatal(err)
		}
		_, err := Merge(t.Context(), d, st, w.deps())
		if err == nil {
			t.Fatal("Merge succeeded")
		}
		want := fmt.Sprintf("kingpin review %d starts a new run on the PR as it is now", w.gh.prs[0].Number)
		if !strings.HasSuffix(err.Error(), want) {
			t.Errorf("error %q; want suffix %q", err, want)
		}
	})
}

// What the run records is what GitHub did, which is not always what gh
// said: a PR merged before is recorded as merged, gh can fail after GitHub
// merged, and gh can succeed with the PR still open under a merge queue.
func TestMergeRecordsWhatGitHubDid(t *testing.T) {
	elsewhere := sha("merged on GitHub")
	for _, c := range []struct {
		name   string
		mod    func(w *world)
		said   string
		merged *run.Merge // without At
		reason string     // after the PR's URL; "" when unchanged
		events []string   // the kinds Merge logged
	}{
		{name: "merged before", said: " was already merged into main: the run records it.",
			mod: func(w *world) {
				w.gh.prs[0].State, w.gh.prs[0].MergeCommit = "MERGED", &github.Commit{Oid: elsewhere}
			},
			merged: &run.Merge{Base: "main", Commit: elsewhere}, reason: " into main, as " + short(elsewhere),
			events: []string{KindMerged}},
		{name: "gh fails after the merge", said: " into main by squash, as " + short(mergedAs) + ". gh then failed: failed to delete remote branch.",
			mod: func(w *world) {
				w.gh.onMerge = func(p *github.PR) error {
					p.State, p.MergeCommit = "MERGED", &github.Commit{Oid: mergedAs}
					return errors.New("failed to delete remote branch")
				}
			},
			merged: &run.Merge{Base: "main", Commit: mergedAs, Method: "squash"}, reason: " into main by squash, as " + short(mergedAs),
			events: []string{KindMerged, KindWarning}},
		{name: "queued", said: ": it is still open, so the base branch's merge queue or auto-merge holds it. :merge again records the merge once it lands.",
			mod:    func(w *world) { w.gh.onMerge = func(*github.PR) error { return nil } },
			events: []string{KindInfo}},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				d, st := readyRun(t, w)
				before, _ := d.Events()
				reason := st.Reason
				c.mod(w)
				said, err := Merge(t.Context(), d, st, w.deps())
				if err != nil {
					t.Fatal(err)
				}
				url := w.gh.prs[0].URL
				if !strings.HasSuffix(said, c.said) || !strings.Contains(said, url) {
					t.Errorf("said %q, want it to end %q", said, c.said)
				}
				st = w.state(d)
				switch {
				case c.merged == nil && (st.Merged != nil || st.Reason != reason):
					t.Errorf("recorded a merge: %+v, %q", st.Merged, st.Reason)
				case c.merged != nil && (st.Merged == nil || *st.Merged != (run.Merge{At: st.Merged.At, Base: c.merged.Base, Commit: c.merged.Commit, Method: c.merged.Method})):
					t.Errorf("merged %+v, want %+v", st.Merged, c.merged)
				case c.merged != nil && st.Reason != "merged: "+url+c.reason:
					t.Errorf("reason %q, want %q", st.Reason, "merged: "+url+c.reason)
				}
				all, _ := d.Events()
				var kinds []string
				for _, e := range all[len(before):] {
					kinds = append(kinds, e.Kind)
				}
				if !slices.Equal(kinds, c.events) {
					t.Errorf("events %v, want %v", kinds, c.events)
				}
			})
		})
	}
}
