package flow

import (
	"context"
	"errors"
	"maps"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jvinet/kingpin/internal/github"
	"github.com/jvinet/kingpin/internal/profile"
	"github.com/jvinet/kingpin/internal/review"
	"github.com/jvinet/kingpin/internal/run"
	"github.com/jvinet/kingpin/internal/status"
)

// mainMoved is where origin's main is once another PR merged into it.
var mainMoved = sha("main moved on")

// moveMain moves origin's main, and makes the PR conflict with it until its
// head holds a merge of it.
func moveMain(w *world) {
	w.repo.mu.Lock()
	w.repo.origin = mainMoved
	w.repo.conflict = true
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

// After a ready verdict, a person reopens the run with no finding picked and
// a request of their own. The lead's fix answers for it as the item
// "request", the findings below the gate stay as they are, and the next
// review is told what the person asked.
func TestReopenDoesWhatAPersonAsked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.agent.untested = map[int][]review.Untested{2: {{Path: "a.go", Line: 9, What: "the retry path", Why: "no input reaches it"}}}
		d, st := readyRun(t, w)
		pushes, reviews := w.repo.pushes, len(w.prompts["reviewer"])
		decisions := len(st.Decisions)

		const asked = "Keep the old flag as an alias.\nSay so in the help."
		r, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("none"), "  "+asked+"\n")
		if err != nil {
			t.Fatal(err)
		}
		if r.Picked != nil || r.Request != asked || r.Conflict != "" || r.String() != "does what you asked" {
			t.Errorf("reopened %+v: %q", r, r)
		}
		st = w.state(d)
		if st.Status != run.Stopped || st.Step != StepFix || st.Picked != nil || st.Request == nil ||
			*st.Request != (run.Request{Round: 2, Text: asked}) || st.Conflict != "" {
			t.Errorf("reopened: %s, step %s, picked %v, request %+v, conflict %q", st.Status, st.Step, st.Picked, st.Request, st.Conflict)
		}
		if re := eventsOf(t, d, KindReopened); len(re) != 1 || re[0].Text != "a person asked: Keep the old flag as an alias. Say so in the help." {
			t.Errorf("reopen events: %+v", re)
		}
		wantDecision := run.Decision{
			Decision: "After round 2's review found the pull request ready, a person asked for this: Keep the old flag as an alias.\nSay so in the help.",
			By:       run.ByPerson,
		}
		if len(st.Decisions) != decisions+1 {
			t.Errorf("decisions: %d, want %d", len(st.Decisions), decisions+1)
		} else if st.Decisions[decisions] != wantDecision {
			t.Errorf("the request's decision = %+v, want %+v", st.Decisions[decisions], wantDecision)
		}

		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 3 {
			t.Fatalf("after the fix: %s in round %d: %s", st.Status, st.Round, st.Reason)
		}
		if w.repo.pushes != pushes+1 || len(w.prompts["reviewer"]) != reviews+1 {
			t.Errorf("pushes %d (was %d), reviews %d (was %d)", w.repo.pushes, pushes, len(w.prompts["reviewer"]), reviews)
		}
		fix := leadPrompt(t, w, "## Step: do what a person asked (round 2)")
		for _, want := range []string{
			"asked you for this:\n\n> Keep the old flag as an alias.\n> Say so in the help.\n",
			"for it as the item `request`.",
			"The person left these findings as they are. Do not fix them:\n\n- R2-F1 [low] `a.go:5`",
			requestRules,
			"Then end your turn with `fixed`: one entry for `request`.",
		} {
			if !strings.Contains(fix, want) {
				t.Errorf("the fix prompt lacks %q:\n%s", want, fix)
			}
		}
		for _, not := range []string{"the retry path", "picked these", "block the merge", "kingpin has fetched"} {
			if strings.Contains(fix, not) {
				t.Errorf("the fix prompt has %q:\n%s", not, fix)
			}
		}
		if c := commentOf(w, "round=2 kind=fix-"); !strings.Contains(c, "## kingpin: a fix for what a person asked after round 2's review") || !strings.Contains(c, "| request | fixed in") {
			t.Errorf("fix comment:\n%s", c)
		}
		rp := w.prompts["reviewer"][reviews]
		if !strings.Contains(rp, "They asked the author for this:\n\n> Keep the old flag as an alias.\n> Say so in the help.\n") {
			t.Errorf("round 3's review prompt does not hold the request:\n%s", rp)
		}
		if strings.Contains(rp, "**Ledger.**") {
			t.Errorf("round 3's review prompt has a ledger, and no finding was picked:\n%s", rp)
		}
		if pr, _ := w.gh.PR(t.Context(), w.gh.prs[0].Number); !strings.Contains(pr.Body, "- After round 2's review found the pull request ready, a person asked for this: Keep the old flag as an alias. Say so in the help. _A person's decision._") {
			t.Errorf("the PR body lacks the request among the decisions:\n%s", pr.Body)
		}
	})
}

// A person's request is recorded among the PR's decisions, so a review whose
// prompt does not quote the request finds the requested change stated in
// "decisions": here a review of the whole pull request, which follows when
// kingpin cannot work out the change since the ready verdict, in a later round
// and after a later reopen.
func TestALaterReviewFindsTheRequestInTheDecisions(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := readyRun(t, w)
		w.agent.findings = maps.Clone(w.agent.findings)
		w.agent.findings[3] = []review.Finding{{Severity: "med", Path: "a.go", Line: 3, What: "nil map write", Trigger: "empty input", Consequence: "panic"}}
		w.agent.findings[4] = []review.Finding{{Severity: "low", Path: "a.go", Line: 5, What: "the error names the wrong flag"}}
		w.agent.findings[5] = []review.Finding{}
		const what = "an empty name is now an error"
		w.agent.behaviors = map[int][]review.Behavior{
			3: {{Path: "a.go", Line: 9, What: what, Stated: "request"}},
			4: {{Path: "a.go", Line: 9, What: what, Stated: "decisions"}},
			5: {{Path: "a.go", Line: 9, What: what, Stated: "decisions"}},
		}
		st.Limits.MaxRounds = 5
		// Once round 3's review has run, git cannot list the change, so
		// every later review covers the whole pull request.
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			if role == profile.Reviewer && strings.Contains(prompt, ", round 3. A program reads") {
				w.repo.mu.Lock()
				w.repo.changeErr = errors.New("git cannot list the change")
				w.repo.mu.Unlock()
			}
			return "", false, false
		}
		reviews := len(w.prompts[profile.Reviewer])
		if _, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("none"), "Make an empty name an error."); err != nil {
			t.Fatal(err)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 4 {
			t.Fatalf("after the first loop: %s in round %d (ready %v): %s", st.Status, st.Round, st.Ready, st.Reason)
		}
		if n := len(w.prompts[profile.Reviewer]); n != reviews+2 {
			t.Errorf("reviewer prompts %d (was %d), want 2 more", n, reviews)
		}
		rev, err := readFindings(d, 4)
		if err != nil {
			t.Fatal(err)
		}
		if len(rev.Behaviors) != 1 || rev.Behaviors[0].Stated != "decisions" {
			t.Errorf("round 4's changed behaviors: %+v", rev.Behaviors)
		}
		const decision = "After round 2's review found the pull request ready, a person asked for this: Make an empty name an error. _A person's decision._"
		for _, round := range []int{3, 4} {
			if body := w.agent.bodyAt[round]; !strings.Contains(body, decision) {
				t.Errorf("round %d's review ran without the request in the PR's decisions:\n%s", round, body)
			}
		}
		if r3 := w.prompts[profile.Reviewer][reviews]; !strings.Contains(r3, "> Make an empty name an error.") {
			t.Errorf("round 3's review prompt does not quote the request:\n%s", r3)
		}
		r4 := w.prompts[profile.Reviewer][reviews+1]
		if !strings.Contains(r4, "The ENTIRE pull request") || strings.Contains(r4, "Make an empty name an error.") {
			t.Errorf("round 4's review prompt is not a whole-PR review that quotes no request:\n%s", r4)
		}
		if _, err := Reopen(t.Context(), d, w.state(d), w.deps(), SplitPicks("low"), ""); err != nil {
			t.Fatal(err)
		}
		st = w.state(d)
		if st.Request != nil {
			t.Errorf("after the second reopen: request %+v, want nil", st.Request)
		}
		found := false
		for _, dec := range st.Decisions {
			if dec.Decision == "After round 2's review found the pull request ready, a person asked for this: Make an empty name an error." {
				found = true
			}
		}
		if !found {
			t.Errorf("after the second reopen: decisions %+v lack the first request", st.Decisions)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 5 {
			t.Fatalf("after the second loop: %s in round %d (ready %v): %s", st.Status, st.Round, st.Ready, st.Reason)
		}
		if r5 := w.prompts[profile.Reviewer][reviews+2]; !strings.Contains(r5, "The ENTIRE pull request") || strings.Contains(r5, "Make an empty name an error.") {
			t.Errorf("round 5's review prompt is not a whole-PR review that quotes no request:\n%s", r5)
		}
		if !strings.Contains(w.agent.bodyAt[5], decision) {
			t.Errorf("round 5's review ran without the request in the PR's decisions:\n%s", w.agent.bodyAt[5])
		}
	})
}

// A change the person's request asks for is stated by the request, and the
// review of its fix accepts it without a correction.
func TestARequestedChangeIsStatedByTheRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.agent.behaviors = map[int][]review.Behavior{3: {{Path: "a.go", Line: 9, What: "an empty name is now an error", Stated: "request"}}}
		d, st := readyRun(t, w)
		reviews := len(w.prompts[profile.Reviewer])
		if _, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("none"), "Make an empty name an error."); err != nil {
			t.Fatal(err)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 3 {
			t.Fatalf("after the fix: %s in round %d (ready %v): %s", st.Status, st.Round, st.Ready, st.Reason)
		}
		if n := len(w.prompts[profile.Reviewer]); n != reviews+1 {
			t.Errorf("reviews %d (was %d), want 1 more", n, reviews)
		}
		rev, err := readFindings(d, 3)
		if err != nil {
			t.Fatal(err)
		}
		if len(rev.Behaviors) != 1 || rev.Behaviors[0].Stated != "request" {
			t.Errorf("findings.json's changed behaviors: %+v", rev.Behaviors)
		}
	})
}

// In an ordinary review, whose prompt quotes no request, "request" is no
// place a change can be stated; the review is sent back, and two invalid
// replies stop the run.
func TestARequestIsNoStatedPlaceInAnOrdinaryReview(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.findings = map[int][]review.Finding{1: {}}
		w.agent.behaviors = map[int][]review.Behavior{1: {{Path: "a.go", Line: 9, What: "x", Stated: "request"}}}
		d := w.newRun(nil)
		st := mustLoop(t, w, d)
		if st.Status == run.Ended && st.Ready {
			t.Fatalf("the run ended ready with request as a stated place: %s", st.Reason)
		}
		if st.Status != run.Stopped {
			t.Errorf("status %q, want %s", st.Status, run.Stopped)
		}
		found := false
		for _, p := range w.prompts[profile.Reviewer][1:] {
			if strings.Contains(p, `"stated" is "request"`) {
				found = true
			}
		}
		if !found {
			t.Errorf("no reviewer prompt after the first names request as no place: %q", w.prompts[profile.Reviewer])
		}
	})
}

// A request the lead rejects leaves the code as the ready review read it: the
// run ends ready again, and the fix comment carries the rejection.
func TestARejectedRequestEndsReady(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := readyRun(t, w)
		pushes, reviews := w.repo.pushes, len(w.prompts["reviewer"])
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			if role == profile.Lead && strings.Contains(prompt, "asked you for this:") {
				return reply("An alias would hide the rename.", status.FixedStatus{Status: "fixed", Fixes: []status.Fix{{Item: ItemRequest, Rejected: "the old flag never shipped"}}}), false, true
			}
			return "", false, false
		}
		if _, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("none"), "Keep the old flag as an alias."); err != nil {
			t.Fatal(err)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 2 || !strings.HasSuffix(st.Reason, "; the lead's fix of what a person asked made no commit (1 item rejected)") {
			t.Fatalf("%s in round %d (ready %v): %s", st.Status, st.Round, st.Ready, st.Reason)
		}
		if w.repo.pushes != pushes || len(w.prompts["reviewer"]) != reviews {
			t.Errorf("pushes %d (was %d), reviews %d (was %d)", w.repo.pushes, pushes, len(w.prompts["reviewer"]), reviews)
		}
		if c := commentOf(w, "round=2 kind=fix-"); !strings.Contains(c, "| request | rejected: the old flag never shipped") {
			t.Errorf("fix comment:\n%s", c)
		}
	})
}

// A request can be about the description alone, which the lead cannot edit:
// its fix is there, kingpin writes the description again, and the next
// review reads it, though no commit was pushed.
func TestARequestFixedInTheDescription(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := readyRun(t, w)
		readyCommit := st.Reviewed
		reviews := len(w.prompts["reviewer"])
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			if role == profile.Lead && strings.Contains(prompt, "asked you for this:") {
				return reply("Said so.", status.FixedStatus{Status: "fixed",
					Fixes:   []status.Fix{{Item: ItemRequest, Description: true}},
					Summary: "Makes X work. The old flag stays as an alias."}), false, true
			}
			return "", false, false
		}
		if _, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("none"), "Say in the description that the old flag stays."); err != nil {
			t.Fatal(err)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 3 {
			t.Fatalf("%s in round %d: %s", st.Status, st.Round, st.Reason)
		}
		if rj := eventsOf(t, d, KindRejected); len(rj) != 0 {
			t.Errorf("rejected: %+v", rj)
		}
		if pr, _ := w.gh.PR(t.Context(), w.gh.prs[0].Number); !strings.Contains(pr.Body, "The old flag stays as an alias.") {
			t.Errorf("the description:\n%s", pr.Body)
		}
		if len(w.prompts["reviewer"]) != reviews+1 {
			t.Errorf("%d reviews after the fix, want 1", len(w.prompts["reviewer"])-reviews)
		}
		rp := w.prompts["reviewer"][reviews]
		if !strings.Contains(rp, "No commit was made since: a fix changed only the pull request's description.") {
			t.Errorf("round 3's review prompt lacks the no-commit paragraph:\n%s", rp)
		}
		if !strings.Contains(rp, "No commit was made since, so there is no hunk to walk.") {
			t.Errorf("round 3's review prompt lacks the empty-change Hunks pass:\n%s", rp)
		}
		if strings.Contains(rp, "commands above") {
			t.Errorf("round 3's review prompt names commands above:\n%s", rp)
		}
		rev, err := readFindings(d, 3)
		if err != nil {
			t.Fatal(err)
		}
		want := &review.Change{Ready: review.Ready{Round: 2, Commit: readyCommit}}
		if rev.Change == nil || rev.Change.Ready != want.Ready || rev.Change.Commits != 0 ||
			rev.Change.Additions != 0 || rev.Change.Deletions != 0 || len(rev.Change.Merges) != 0 {
			t.Errorf("round 3's change = %+v, want %+v", rev.Change, want)
		}
	})
}

// After a ready verdict, another PR merges into main and this one conflicts
// with it. A reopen with nothing picked and nothing asked finds the conflict
// on GitHub, fetches main, and the lead merges it in; the review of the merge
// finds the PR ready again.
func TestReopenMergesTheBaseInWhenThePRConflicts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := readyRun(t, w)
		moveMain(w)
		reviews := len(w.prompts["reviewer"])

		r, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("none"), "")
		if err != nil {
			t.Fatal(err)
		}
		if r.Conflict != mainMoved || r.String() != "merges main in, which the PR conflicts with" || w.repo.fetches != 1 {
			t.Errorf("reopened %+v: %q, fetches %d", r, r, w.repo.fetches)
		}
		st = w.state(d)
		if st.Conflict != mainMoved || st.Request != nil || st.Step != StepFix {
			t.Errorf("reopened: conflict %q, request %+v, step %s", st.Conflict, st.Request, st.Step)
		}
		if re := eventsOf(t, d, KindReopened); len(re) != 1 || !strings.Contains(re[0].Text, "conflicts with main at "+mainMoved[:10]+", so the lead merges it in") {
			t.Errorf("reopen events: %+v", re)
		}

		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 3 || st.Conflict != "" {
			t.Fatalf("after the merge: %s in round %d, conflict %q: %s", st.Status, st.Round, st.Conflict, st.Reason)
		}
		fix := leadPrompt(t, w, "## Step: merge origin/main in (round 2)")
		for _, want := range []string{
			"conflicts with its base branch, main, which is now at " + mainMoved[:10],
			"kingpin has fetched origin/main. Merge it in with `git merge origin/main`",
			"Do not rebase",
			"The person left these findings as they are. Do not fix them:",
			"Then end your turn with `fixed`: one entry for `conflict`.",
		} {
			if !strings.Contains(fix, want) {
				t.Errorf("the fix prompt lacks %q:\n%s", want, fix)
			}
		}
		if strings.Contains(fix, "asked you for this") {
			t.Errorf("the fix prompt holds a request:\n%s", fix)
		}
		if c := commentOf(w, "round=2 kind=fix-"); !strings.Contains(c, "## kingpin: a merge of main after round 2's review") || !strings.Contains(c, "| conflict | fixed in") {
			t.Errorf("fix comment:\n%s", c)
		}
		if len(w.prompts["reviewer"]) != reviews+1 {
			t.Errorf("%d reviews after the merge, want 1", len(w.prompts["reviewer"])-reviews)
		}
	})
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
		branch  bool
		fix     func(w *world) status.Fix
		problem string
	}{
		{name: "rejected", problem: `fixes: "conflict" has no commit: the pull request cannot merge while it conflicts with main. Merge origin/main in`,
			fix: func(*world) status.Fix { return status.Fix{Item: ItemConflict, Rejected: "the conflict is not ours"} }},
		{name: "no merge", problem: `fixes: "conflict": HEAD's history does not hold ` + mainMoved[:10] + `, the commit of main that the pull request conflicts with`,
			fix: func(w *world) status.Fix {
				return status.Fix{Item: ItemConflict, Commit: w.repo.commit("fix: resolve by hand")[:10]}
			}},
		{name: "branch rejected", branch: true, problem: `fixes: "conflict" has no commit: the branch cannot merge while it conflicts with main. Merge origin/main in`,
			fix: func(*world) status.Fix { return status.Fix{Item: ItemConflict, Rejected: "the conflict is not ours"} }},
		{name: "branch no merge", branch: true, problem: `fixes: "conflict": HEAD's history does not hold ` + mainMoved[:10] + `, the commit of main that the branch conflicts with`,
			fix: func(w *world) status.Fix {
				return status.Fix{Item: ItemConflict, Commit: w.repo.commit("fix: resolve by hand")[:10]}
			}},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				if c.branch {
					w.noGH = true
				}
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
				d := w.newRun(func(st *run.State) {
					if c.branch {
						branchRun(st)
					}
				})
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

// A branch run that still conflicts stops at --max-check-fixes naming the
// branch on origin.
func TestAConflictStopsAtMaxCheckFixesForABranchRun(t *testing.T) {
	w := newWorld(t)
	d := w.newRun(func(st *run.State) {
		branchRun(st)
		st.CheckFixes, st.Pushed = st.Limits.MaxCheckFixes, sha("pushed")
	})
	l, err := New(d, w.deps())
	if err != nil {
		t.Fatal(err)
	}
	want := "kingpin/1-do-x on origin still conflicts with main on " + sha("pushed")[:10] + " after 2 fixes in a row (--max-check-fixes 2)"
	if err := l.toCheckFix(context.Background(), nil, mainMoved); err == nil || err.Error() != want {
		t.Errorf("error %v, want %q", err, want)
	}
}

// A pr run whose verdict changes on a resume records the pull request's
// conflict line in the verdict comment.
func TestAChangedPRVerdictRecordsTheConflict(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.findings = map[int][]review.Finding{1: {}}
		d := w.newRun(nil)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 1 {
			t.Fatalf("before the edit: %s round %d: %s", st.Status, st.Round, st.Reason)
		}
		st.Status, st.Step, st.Ended, st.Ready = run.Stopped, StepReview, time.Time{}, false
		if err := d.Save(st); err != nil {
			t.Fatal(err)
		}
		moveMain(w)
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("after the resume: %s: %s", st.Status, st.Reason)
		}
		comment := commentOf(w, "round=1 kind=verdict")
		if want := "The pull request conflicts with main at `" + short(mainMoved) + "`."; !strings.Contains(comment, want) {
			t.Errorf("round 1's verdict comment lacks %q:\n%s", want, comment)
		}
	})
}
