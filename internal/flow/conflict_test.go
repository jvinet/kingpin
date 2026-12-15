package flow

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/pinpredict/kingpin/internal/github"
	"github.com/pinpredict/kingpin/internal/profile"
	"github.com/pinpredict/kingpin/internal/review"
	"github.com/pinpredict/kingpin/internal/run"
	"github.com/pinpredict/kingpin/internal/status"
)

// mainMoved is where origin's main is once another PR merged into it.
var mainMoved = sha("main moved on")

// moveMain moves origin's main, and makes the PR conflict with it until its
// head holds a merge of it.
func moveMain(w *world) {
	w.repo.mu.Lock()
	w.repo.origin = mainMoved
	w.repo.mu.Unlock()
	w.gh.mu.Lock()
	w.gh.conflict = true
	w.gh.mu.Unlock()
}

// commentOf returns the PR comment whose marker holds mark.
func commentOf(w *world, mark string) string {
	w.gh.mu.Lock()
	defer w.gh.mu.Unlock()
	for _, c := range w.gh.comments {
		if strings.Contains(c.Body, mark) {
			return c.Body
		}
	}
	return ""
}

// A PR that conflicts with main as its checks are due goes to the lead at
// once: GitHub runs no pull_request checks on it, so there are none to wait
// for. The lead merges main in, and the run goes on to its checks and
// review.
func TestAConflictBeforeTheChecksGoesToTheLead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.findings = map[int][]review.Finding{1: {}}
		moveMain(w)
		d := w.newRun(nil)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 1 || st.CheckFixSeq != 1 || st.Conflict != "" {
			t.Fatalf("%s in round %d, %d check fixes, conflict %q: %s", st.Status, st.Round, st.CheckFixSeq, st.Conflict, st.Reason)
		}
		var first string
		for _, e := range eventsOf(t, d, KindChecks) {
			if first == "" {
				first = e.Text
			}
		}
		if !strings.Contains(first, "conflicts with main at "+mainMoved[:10]+": the lead merges origin/main in, before its checks") {
			t.Errorf("the first checks event: %q", first)
		}
		fix := leadPrompt(t, w, "## Step: merge origin/main in\n\n")
		if !strings.Contains(fix, "Then end your turn with `fixed`, with one entry: `conflict`.") || strings.Contains(fix, "These checks fail") {
			t.Errorf("the check fix prompt:\n%s", fix)
		}
		if c := commentOf(w, "round=1 kind=check-fix-"); !strings.Contains(c, "## kingpin: check fix 1, a merge of main, before round 1's review") {
			t.Errorf("check fix comment:\n%s", c)
		}
	})
}

// The conflict's entry must name a commit whose history holds the base
// branch's commit: a rejection, or a commit that merges nothing, is sent
// back.
func TestAConflictFixMustMergeTheBase(t *testing.T) {
	for _, c := range []struct {
		name    string
		fix     func(w *world) status.Fix
		problem string
	}{
		{name: "rejected", problem: `fixes: "conflict" has no commit: the pull request cannot merge while it conflicts with main. Merge origin/main in`,
			fix: func(*world) status.Fix { return status.Fix{Item: ItemConflict, Rejected: "the conflict is not ours"} }},
		{name: "no merge", problem: `fixes: "conflict": HEAD's history does not hold ` + mainMoved[:10] + `, the commit of main that the pull request conflicts with`,
			fix: func(w *world) status.Fix {
				return status.Fix{Item: ItemConflict, Commit: w.repo.commit("fix: resolve by hand")[:10]}
			}},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				w.gh.checksFor = passing
				w.agent.findings = map[int][]review.Finding{1: {}}
				moveMain(w)
				var correction string
				w.agent.override = func(role, prompt string) (string, bool, bool) {
					switch {
					case role != profile.Lead:
					case strings.Contains(prompt, "## Step: merge origin/main in"):
						return reply("Resolved.", status.FixedStatus{Status: "fixed", Fixes: []status.Fix{c.fix(w)}}), false, true
					case strings.Contains(prompt, "kingpin could not accept your status"):
						correction = prompt
						return reply("Merged.", status.FixedStatus{Status: "fixed", Fixes: []status.Fix{{Item: ItemConflict, Commit: w.repo.mergeOrigin()[:10]}}}), false, true
					}
					return "", false, false
				}
				d := w.newRun(nil)
				st := mustLoop(t, w, d)
				if st.Status != run.Ended || !st.Ready {
					t.Fatalf("%s: %s", st.Status, st.Reason)
				}
				if !strings.Contains(correction, c.problem) {
					t.Errorf("the correction lacks %q:\n%s", c.problem, correction)
				}
			})
		})
	}
}

// Main moves while round 1's review runs, which finds nothing: the PR is not
// ready, the review comment says why, and a check fix merges main in before
// round 2's review.
func TestAConflictAtTheVerdictIsNotReady(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.findings = map[int][]review.Finding{1: {}}
		moved := false
		w.agent.override = func(role, _ string) (string, bool, bool) {
			if role == profile.Reviewer && !moved {
				moved = true
				moveMain(w)
			}
			return "", false, false
		}
		d := w.newRun(nil)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 2 || st.CheckFixSeq != 1 {
			t.Fatalf("%s in round %d, %d check fixes: %s", st.Status, st.Round, st.CheckFixSeq, st.Reason)
		}
		if c := commentOf(w, "round=1 kind=review"); !strings.Contains(c, "Verdict: **needs-work**: it conflicts with its base branch at `"+mainMoved[:10]+"`.") {
			t.Errorf("round 1's review comment:\n%s", c)
		}
		if v := eventsOf(t, d, KindVerdict); len(v) != 2 || !strings.HasSuffix(v[0].Text, "; conflicts with main at "+mainMoved[:10]+")") {
			t.Errorf("verdicts: %+v", v)
		}
		if c := commentOf(w, "round=1 kind=check-fix-"); !strings.Contains(c, "## kingpin: check fix 1, a merge of main, after round 1's review") {
			t.Errorf("check fix comment:\n%s", c)
		}
	})
}

// GitHub answers UNKNOWN while it works out whether a PR merges, and for a
// moment after a push it still answers for the commit before. Neither is an
// answer: kingpin asks again, and goes on as though the PR merges once
// --checks-settle has passed with none.
func TestTheConflictWaitsForGitHubsAnswer(t *testing.T) {
	t.Run("unknown, then conflicting", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := newWorld(t)
			w.gh.checksFor = passing
			w.agent.findings = map[int][]review.Finding{1: {}}
			moveMain(w)
			// The first three reads that would say it conflicts say UNKNOWN.
			unknown := 3
			w.gh.onRead = func(c *github.PR) {
				if c.Mergeable == github.Conflicting && unknown > 0 {
					unknown--
					c.Mergeable = github.Unknown
				}
			}
			d := w.newRun(nil)
			st := mustLoop(t, w, d)
			if st.Status != run.Ended || !st.Ready || st.CheckFixSeq != 1 {
				t.Fatalf("%s, %d check fixes: %s", st.Status, st.CheckFixSeq, st.Reason)
			}
			if ev := eventsOf(t, d, KindChecks); len(ev) == 0 || !strings.HasSuffix(ev[0].Text, "before its checks") {
				t.Errorf("the conflict was not found before the checks: %+v", ev)
			}
			if ws := eventsOf(t, d, KindWarning); len(ws) != 0 {
				t.Errorf("warnings: %+v", ws)
			}
		})
	})
	t.Run("never known", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := newWorld(t)
			w.gh.checksFor = passing
			w.agent.findings = map[int][]review.Finding{1: {}}
			w.gh.unknown = 1 << 30
			d := w.newRun(nil)
			st := mustLoop(t, w, d)
			if st.Status != run.Ended || !st.Ready {
				t.Fatalf("%s: %s", st.Status, st.Reason)
			}
			ws := eventsOf(t, d, KindWarning)
			if len(ws) == 0 || !strings.Contains(ws[0].Text, "GitHub has not said whether "+w.gh.prs[0].URL+" merges cleanly into main after 1m0s: going on as though it does") {
				t.Errorf("warnings: %+v", ws)
			}
		})
	})
	t.Run("the head before the push", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := newWorld(t)
			w.gh.checksFor = passing
			w.agent.findings = map[int][]review.Finding{1: {}}
			moveMain(w)
			// After the merge is pushed, GitHub answers three times for the
			// head it had, which conflicts.
			var before string
			stale := 3
			w.gh.onRead = func(c *github.PR) {
				switch {
				case c.Mergeable == github.Conflicting && before == "":
					before = c.HeadRefOid
				case before != "" && c.HeadRefOid != before && stale > 0:
					stale--
					c.HeadRefOid, c.Mergeable = before, github.Conflicting
				}
			}
			d := w.newRun(nil)
			st := mustLoop(t, w, d)
			if st.Status != run.Ended || !st.Ready || st.CheckFixSeq != 1 || stale != 0 {
				t.Fatalf("%s, %d check fixes, %d stale answers left: %s", st.Status, st.CheckFixSeq, stale, st.Reason)
			}
		})
	})
}

// A run whose conflict fixes do not take stops at --max-check-fixes, and says
// that the conflict is what is left.
func TestAConflictStopsAtMaxCheckFixes(t *testing.T) {
	w := newWorld(t)
	d := w.newRun(func(st *run.State) { st.CheckFixes, st.Pushed = st.Limits.MaxCheckFixes, sha("pushed") })
	l, err := New(d, w.deps())
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		failing []review.CheckRun
		want    string
	}{
		{want: "the pull request still conflicts with main on " + sha("pushed")[:10] + " after 2 fixes in a row (--max-check-fixes 2)"},
		{failing: []review.CheckRun{{Name: "ci", Bucket: review.BucketFail}},
			want: "1 check still failing, and a conflict with main, on " + sha("pushed")[:10] + " after 2 fixes in a row (--max-check-fixes 2)"},
	} {
		if err := l.toCheckFix(context.Background(), c.failing, mainMoved); err == nil || err.Error() != c.want {
			t.Errorf("error %v, want %q", err, c.want)
		}
	}
}
