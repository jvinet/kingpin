package flow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/profile"
	"github.com/jvinet/kingpin/internal/review"
	"github.com/jvinet/kingpin/internal/run"
	"github.com/jvinet/kingpin/internal/status"
)

// belowTheGate are round 2's findings in these tests: none blocks at the
// default gate, so round 2 is ready. Check sorts them: R2-F1 is the low.
var belowTheGate = map[int][]review.Finding{2: {
	{Severity: "nit", Path: "b.go", Line: 1, What: "a typo in a comment"},
	{Severity: "low", Path: "a.go", Line: 5, What: "the error names the wrong flag"},
}}

// readyRun runs a run to a ready verdict in round 2, with belowTheGate's
// findings left open, at --max-rounds 2.
func readyRun(t *testing.T, w *world) (*run.Dir, *run.State) {
	t.Helper()
	w.gh.checksFor = passing
	w.agent.findings = belowTheGate
	d := w.newRun(func(st *run.State) { st.Limits.MaxRounds = 2 })
	st := mustLoop(t, w, d)
	if st.Status != run.Ended || !st.Ready || st.Round != 2 {
		t.Fatalf("the run is %s in round %d (ready %v): %s", st.Status, st.Round, st.Ready, st.Reason)
	}
	if _, err := os.Stat(w.wt); err == nil {
		t.Fatal("the run's end left the worktree")
	}
	return d, st
}

func ids(fs []review.Finding) []string {
	var out []string
	for _, f := range fs {
		out = append(out, f.ID)
	}
	return out
}

func eventsOf(t *testing.T, d *run.Dir, kind string) []harness.Event {
	t.Helper()
	evs, err := d.Events()
	if err != nil {
		t.Fatal(err)
	}
	var out []harness.Event
	for _, e := range evs {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

func TestPickFindings(t *testing.T) {
	w := newWorld(t)
	d := w.newRun(func(st *run.State) { st.Round = 2 })
	rev := review.Reviewed{Findings: []review.Finding{
		{ID: "R2-F1", Severity: "low"}, {ID: "R2-F2", Severity: "low"}, {ID: "R2-F3", Severity: "nit"},
	}}
	if err := os.MkdirAll(d.RoundDir(2), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := d.WriteJSON(filepath.Join(d.RoundDir(2), "findings.json"), rev); err != nil {
		t.Fatal(err)
	}
	st := w.state(d)
	for _, c := range []struct {
		in   string
		want []string
		err  string
	}{
		{in: "", want: []string{"R2-F1", "R2-F2", "R2-F3"}},
		{in: "all", want: []string{"R2-F1", "R2-F2", "R2-F3"}},
		{in: "nit", want: []string{"R2-F3"}},
		{in: "LOW", want: []string{"R2-F1", "R2-F2"}},
		{in: "r2-f3, R2-F1", want: []string{"R2-F1", "R2-F3"}},
		{in: "R2-F3,nit low", want: []string{"R2-F1", "R2-F2", "R2-F3"}},
		{in: "med", err: "round 2's review has no med finding; its findings are R2-F1 [low], R2-F2 [low] and R2-F3 [nit]"},
		{in: "R2-F9", err: "round 2's review has no finding R2-F9"},
		{in: "R1-F1", err: "R1-F1 is from round 1's review; a fix takes findings from the last review, round 2's"},
		{in: "R2F1", err: `"R2F1" is neither a finding's ID, such as R2-F1, nor a severity (high, med, low, nit), nor all`},
	} {
		got, err := PickFindings(d, st, SplitPicks(c.in))
		switch {
		case c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)):
			t.Errorf("%q: error %v, want %q", c.in, err, c.err)
		case c.err == "" && (err != nil || !slices.Equal(ids(got), c.want)):
			t.Errorf("%q: %v, %v; want %v", c.in, ids(got), err, c.want)
		}
	}
	if got, err := PickFindings(d, st, SplitPicks("NONE")); got != nil || err != nil {
		t.Errorf("none: %v, %v", ids(got), err)
	}
	if _, err := PickFindings(d, st, SplitPicks("none low")); err == nil || !strings.Contains(err.Error(), "none picks no finding, so it takes no other word") {
		t.Errorf("none low: %v", err)
	}
	// A review with no findings gives none for all and for no word, and
	// refuses a pick of something it does not have.
	if err := d.WriteJSON(filepath.Join(d.RoundDir(2), "findings.json"), review.Reviewed{}); err != nil {
		t.Fatal(err)
	}
	for _, in := range []string{"", "all", "none"} {
		if got, err := PickFindings(d, st, SplitPicks(in)); got != nil || err != nil {
			t.Errorf("an empty review, %q: %v, %v", in, ids(got), err)
		}
	}
	if _, err := PickFindings(d, st, SplitPicks("low")); err == nil || !strings.Contains(err.Error(), "round 2's review has no findings, so there are none to pick") {
		t.Errorf("an empty review, low: %v", err)
	}
}

// After a ready verdict, a person picks a finding below the gate. The run
// comes back at step Fix with its worktree, the lead fixes that finding and
// leaves the other, and a review of the fix follows, though the round is at
// --max-rounds, with the picked finding in its ledger.
func TestReopenFixesThePickedFindings(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		// The reviewer lists its nit first: its second finding is R2-F1.
		w.agent.untested = map[int][]review.Untested{2: {
			{Path: "b.go", Line: 1, What: "the first name", Finding: 1},
			{Path: "b.go", Line: 2, What: "the second name", Finding: 1},
			{Path: "a.go", Line: 5, What: "the short flag", Finding: 2},
			{Path: "a.go", Line: 6, What: "the long flag", Finding: 2},
			{Path: "a.go", Line: 9, What: "the retry path", Why: "no input reaches it"},
		}}
		d, st := readyRun(t, w)
		pushes, reviews := w.repo.pushes, len(w.prompts["reviewer"])
		decisions := len(st.Decisions)

		picked, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("low"), "")
		if err != nil {
			t.Fatal(err)
		}
		if got := ids(picked.Picked); !slices.Equal(got, []string{"R2-F1"}) || picked.Request != "" || picked.Conflict != "" {
			t.Errorf("picked %v", got)
		}
		st = w.state(d)
		if st.Status != run.Stopped || st.Ready || !st.Ended.IsZero() || st.Step != StepFix || st.Round != 2 || !slices.Equal(st.Picked, []string{"R2-F1"}) {
			t.Errorf("reopened: %s, ready %v, ended %v, step %s, round %d, picked %v", st.Status, st.Ready, st.Ended, st.Step, st.Round, st.Picked)
		}
		if len(st.Decisions) != decisions {
			t.Errorf("decisions: %d after a reopen with no request, was %d", len(st.Decisions), decisions)
		}
		if _, err := os.Stat(w.wt); err != nil || w.restored != 1 || w.repo.branchDeleted() {
			t.Errorf("the worktree is not back: %v, restored %d, branch deleted %v", err, w.restored, w.repo.branchDeleted())
		}
		re := eventsOf(t, d, KindReopened)
		if len(re) != 1 || !strings.Contains(re[0].Text, "R2-F1 [low]") || re[0].Step != StepFix || re[0].Round != 2 {
			t.Errorf("reopen events: %+v", re)
		}

		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 3 {
			t.Fatalf("after the fix: %s in round %d: %s", st.Status, st.Round, st.Reason)
		}
		if want := "ready to merge: " + w.gh.prs[0].URL + ", round 3"; st.Reason != want {
			t.Errorf("reason %q, want %q", st.Reason, want)
		}
		if w.repo.pushes != pushes+1 || len(w.prompts["reviewer"]) != reviews+1 || w.removed != 2 {
			t.Errorf("pushes %d (was %d), reviews %d (was %d), worktree removed %d times", w.repo.pushes, pushes, len(w.prompts["reviewer"]), reviews, w.removed)
		}

		var fix string
		for _, p := range w.prompts["lead"] {
			if strings.Contains(p, "findings for you to fix") {
				fix = p
			}
		}
		for _, want := range []string{
			"picked these\nfindings for you to fix, though they do not block (--block-on med):\n\n- R2-F1 [low] `a.go:5`",
			"The person left these findings as they are. Do not fix them:\n\n- R2-F2 [nit] `b.go:1`",
			"\n  The paths it says have no test:\n  - `a.go:5`: the short flag\n  - `a.go:6`: the long flag\n\nThe person left",
			review.PickedFixRules(),
			"one entry for each finding the person picked",
		} {
			if !strings.Contains(fix, want) {
				t.Errorf("the fix prompt lacks %q:\n%s", want, fix)
			}
		}
		for _, not := range []string{"the retry path", "the second name", "These findings rank below the gate", "block the merge"} {
			if strings.Contains(fix, not) {
				t.Errorf("the fix prompt has %q:\n%s", not, fix)
			}
		}

		var comment, review3 string
		for _, c := range w.gh.comments {
			switch {
			case strings.Contains(c.Body, "round=2 kind=fix-"):
				comment = c.Body
			case strings.Contains(c.Body, "round=3 kind=review"):
				review3 = c.Body
			}
		}
		if !strings.Contains(comment, "## kingpin: fixes for the findings a person picked from round 2's review") || !strings.Contains(comment, "| R2-F1 | fixed in") {
			t.Errorf("fix comment:\n%s", comment)
		}
		rp := w.prompts["reviewer"][reviews]
		ledger := rp[strings.Index(rp, "**Ledger.**"):]
		ledger = ledger[:strings.Index(ledger, "\nEvery finding must survive")]
		if !strings.Contains(ledger, "The previous round's fix was for the findings below.") || !strings.Contains(ledger, "R2-F1 [low] `a.go:5`") || strings.Contains(ledger, "R2-F2") {
			t.Errorf("round 3's ledger:\n%s", ledger)
		}
		if !strings.Contains(review3, "### The findings the previous round's fix was for\n\n- R2-F1 [low] `a.go:5`: fixed") {
			t.Errorf("round 3's review comment:\n%s", review3)
		}
	})
}

// A picked fix that pushes nothing leaves the code as the ready review read
// it, so the run ends ready again, with the rejection in the fix comment.
func TestAPickedFixThatPushesNothingEndsReady(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := readyRun(t, w)
		pushes, reviews := w.repo.pushes, len(w.prompts["reviewer"])
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			if role == profile.Lead && strings.Contains(prompt, "findings for you to fix") {
				return reply("It names the right flag.", status.FixedStatus{Status: "fixed", Fixes: []status.Fix{{Item: "R2-F1", Rejected: "--fix is the flag's name"}}}), false, true
			}
			return "", false, false
		}
		if _, err := Reopen(t.Context(), d, st, w.deps(), []string{"R2-F1"}, ""); err != nil {
			t.Fatal(err)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 2 || !strings.Contains(st.Reason, "the lead's fix of the findings a person picked made no commit (1 item rejected)") {
			t.Fatalf("%s in round %d (ready %v): %s", st.Status, st.Round, st.Ready, st.Reason)
		}
		if w.repo.pushes != pushes || len(w.prompts["reviewer"]) != reviews || w.removed != 2 {
			t.Errorf("pushes %d (was %d), reviews %d (was %d), worktree removed %d times", w.repo.pushes, pushes, len(w.prompts["reviewer"]), reviews, w.removed)
		}
		var comment string
		for _, c := range w.gh.comments {
			if strings.Contains(c.Body, "round=2 kind=fix-") {
				comment = c.Body
			}
		}
		if !strings.Contains(comment, "rejected: --fix is the flag's name") || !strings.Contains(comment, "nothing pushed") {
			t.Errorf("fix comment:\n%s", comment)
		}
	})
}

// Reopen changes nothing unless the run ended ready, its PR is open and at
// the reviewed commit, and the worktree comes back on that commit.
func TestReopenRefuses(t *testing.T) {
	for _, c := range []struct {
		name string
		mod  func(w *world, d *run.Dir, st *run.State, deps *Deps)
		err  string
		// restored: the worktree was made, then removed again.
		restored bool
	}{
		{name: "not ended", err: "has not ended, so there is nothing to reopen",
			mod: func(_ *world, _ *run.Dir, st *run.State, _ *Deps) { st.Status = run.Stopped }},
		{name: "canceled", err: "ended without a ready verdict (canceled by a person)",
			mod: func(_ *world, _ *run.Dir, st *run.State, _ *Deps) {
				st.Ready, st.Reason = false, "canceled by a person"
			}},
		{name: "closed", err: "is closed, so there is nothing to fix",
			mod: func(w *world, _ *run.Dir, _ *run.State, _ *Deps) { w.gh.prs[0].State = "CLOSED" }},
		{name: "pushed since", err: "and round 2's review read",
			mod: func(w *world, _ *run.Dir, _ *run.State, _ *Deps) {
				w.repo.commit("fix: by hand")
				_ = w.repo.Push(context.Background(), w.repo.branch)
			}},
		{name: "on another commit", err: "A fix starts clean, from the commit that review read", restored: true,
			mod: func(w *world, _ *run.Dir, _ *run.State, deps *Deps) {
				deps.RestoreWorktree = func(_ context.Context, st *run.State) (string, error) {
					w.mu.Lock()
					w.restored++
					w.mu.Unlock()
					return sha("elsewhere"), os.MkdirAll(st.Worktree, 0o700)
				}
			}},
		{name: "no such finding", err: "round 2's review has no finding R2-F7",
			mod: func(*world, *run.Dir, *run.State, *Deps) {}},
		{name: "nothing to do", err: "there is nothing for the lead to do: you picked no finding of round 2's review and asked for nothing, and https://github.com/o/r/pull/",
			mod: func(*world, *run.Dir, *run.State, *Deps) {}},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				d, st := readyRun(t, w)
				deps := w.deps()
				c.mod(w, d, st, &deps)
				words := []string{"low"}
				switch c.name {
				case "no such finding":
					words = []string{"R2-F7"}
				case "nothing to do":
					words = []string{"none"}
				}
				_, err := Reopen(t.Context(), d, st, deps, words, "")
				if err == nil || !strings.Contains(err.Error(), c.err) {
					t.Fatalf("error %v, want %q", err, c.err)
				}
				if c.name == "on another commit" {
					wantEnd := fmt.Sprintf("or start a new run with kingpin review %d", w.gh.prs[0].Number)
					if !strings.HasSuffix(err.Error(), wantEnd) {
						t.Errorf("error %q; want suffix %q", err, wantEnd)
					}
				}
				after := w.state(d)
				if after.Status != run.Ended || !after.Ready || after.Step == StepFix || after.Picked != nil {
					t.Errorf("the run changed: %s, ready %v, step %s, picked %v", after.Status, after.Ready, after.Step, after.Picked)
				}
				if n := len(eventsOf(t, d, KindReopened)); n != 0 {
					t.Errorf("%d reopen events", n)
				}
				if _, err := os.Stat(w.wt); err == nil {
					t.Error("a worktree was left behind")
				}
				if c.restored != (w.restored == 1) || (c.restored && (w.removed != 2 || !w.repo.branchDeleted())) {
					t.Errorf("worktree made %d times, removed %d times, branch deleted %v", w.restored, w.removed, w.repo.branchDeleted())
				}
			})
		})
	}
}

// A pr run's reopen refuses a missing PR pointer and wraps a failed PR read.
func TestReopenPRGuards(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := readyRun(t, w)
		st.PR = nil
		_, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("low"), "")
		want := "run " + st.Handle() + " has no pull request"
		if err == nil || err.Error() != want {
			t.Errorf("Reopen with no PR = %v, want %q", err, want)
		}
	})
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := readyRun(t, w)
		w.gh.prErr = errors.New("gh read boom")
		_, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("low"), "")
		want := "reading " + st.PR.URL + ": gh read boom"
		if err == nil || err.Error() != want {
			t.Errorf("Reopen with a failed PR read = %v, want %q", err, want)
		}
	})
}

// A reopen refused because the PR moved names the command that reviews it as
// it is now.
func TestReopenAMovedPRNamesItsReviewCommand(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := readyRun(t, w)
		w.repo.commit("fix: by hand")
		if err := w.repo.Push(t.Context(), w.repo.branch); err != nil {
			t.Fatal(err)
		}
		_, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("low"), "")
		if err == nil {
			t.Fatal("Reopen succeeded")
		}
		want := fmt.Sprintf("kingpin review %d starts a new run on the PR as it is now", w.gh.prs[0].Number)
		if !strings.HasSuffix(err.Error(), want) {
			t.Errorf("error %q; want suffix %q", err, want)
		}
	})
}
