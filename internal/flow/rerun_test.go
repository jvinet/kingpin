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
	"time"

	"github.com/jvinet/kingpin/internal/github"
	"github.com/jvinet/kingpin/internal/profile"
	"github.com/jvinet/kingpin/internal/review"
	"github.com/jvinet/kingpin/internal/run"
	"github.com/jvinet/kingpin/internal/status"
)

const (
	oldCI   = "https://github.com/o/r/actions/runs/11/job/1"
	newCI   = "https://github.com/o/r/actions/runs/11/job/2"
	oldLint = "https://github.com/o/r/actions/runs/12/job/5"
	newLint = "https://github.com/o/r/actions/runs/12/job/6"
)

// rerunRun seeds a review run at the checks step with an outstanding request
// to run the given checks again.
func rerunRun(t *testing.T, w *world, checks ...run.RerunCheck) *run.Dir {
	t.Helper()
	w.agent.findings = map[int][]review.Finding{1: {}}
	head := w.repo.commit("feat: X")
	if err := w.repo.Push(t.Context(), w.repo.branch); err != nil {
		t.Fatal(err)
	}
	pr := &github.PR{Number: 7, URL: "https://github.com/o/r/pull/7", Title: "feat: X", Body: "A description.\n", HeadRefName: w.repo.branch, BaseRefName: "main", State: "OPEN"}
	w.gh.prs = append(w.gh.prs, pr)
	return w.newRun(func(st *run.State) {
		st.Kind, st.Issue, st.Pushed, st.Round, st.Step = run.KindReview, nil, head, 1, StepChecks
		st.PR = &run.PR{Number: pr.Number, URL: pr.URL}
		st.CheckFixes = 1
		st.Rerun = &run.Rerun{Turn: 3, Checks: checks}
	})
}

func roundChecks(t *testing.T, d *run.Dir) []review.CheckRun {
	t.Helper()
	var checks []review.CheckRun
	if err := d.ReadJSON(filepath.Join(d.RoundDir(1), "checks.json"), &checks); err != nil {
		t.Fatal(err)
	}
	return checks
}

func TestTheWaitCountsACheckRunAgainAsPendingUntilItsLinkChanges(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = func(_ string, since time.Duration) []review.CheckRun {
			switch {
			case since < 30*time.Second:
				return []review.CheckRun{{Name: "ci", Bucket: review.BucketFail, Link: oldCI}}
			case since < 2*time.Minute:
				return []review.CheckRun{{Name: "ci", Bucket: review.BucketPending, Link: newCI}}
			default:
				return []review.CheckRun{{Name: "ci", Bucket: review.BucketPass, Link: newCI}}
			}
		}
		d := rerunRun(t, w, run.RerunCheck{Name: "ci", Link: oldCI, Run: 11, Attempt: 1})
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 1 {
			t.Fatalf("%s ready=%v round=%d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		if n := len(w.prompts[profile.Lead]); n != 0 {
			t.Errorf("the lead ran %d turns, want none", n)
		}
		if st.Rerun != nil {
			t.Errorf("Rerun = %+v, want nil", st.Rerun)
		}
		want := []review.CheckRun{{Name: "ci", Bucket: review.BucketPass, Link: newCI}}
		if got := roundChecks(t, d); !slices.Equal(got, want) {
			t.Errorf("checks.json = %+v, want %+v", got, want)
		}
		started := 0
		for _, e := range eventsOf(t, d, KindChecks) {
			if e.Text == "GitHub started the new run of ci" {
				started++
			}
		}
		if started != 1 {
			t.Errorf("%d events say GitHub started the new run of ci, want 1", started)
		}
	})
}

func TestASameNamedCheckOfAnotherWorkflowDoesNotEndTheWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const (
			oldBuild   = "https://github.com/o/r/actions/runs/11/job/1"
			newBuild   = "https://github.com/o/r/actions/runs/11/job/2"
			otherBuild = "https://github.com/o/r/actions/runs/20/job/9"
		)
		w := newWorld(t)
		w.gh.checksFor = func(_ string, since time.Duration) []review.CheckRun {
			if since < 30*time.Second {
				return []review.CheckRun{
					{Name: "build", Bucket: review.BucketPass, Link: otherBuild},
					{Name: "build", Bucket: review.BucketFail, Link: oldBuild},
				}
			}
			return []review.CheckRun{
				{Name: "build", Bucket: review.BucketPass, Link: otherBuild},
				{Name: "build", Bucket: review.BucketPass, Link: newBuild},
			}
		}
		d := rerunRun(t, w, run.RerunCheck{Name: "build", Link: oldBuild, Run: 11, Attempt: 1})
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 1 {
			t.Fatalf("%s ready=%v round=%d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		if n := len(w.prompts[profile.Lead]); n != 0 {
			t.Errorf("the lead ran %d turns, want none", n)
		}
		started := 0
		for _, e := range eventsOf(t, d, KindChecks) {
			if e.Text == "GitHub started the new run of build" {
				started++
			}
		}
		if started != 1 {
			t.Errorf("%d events say GitHub started the new run of build, want 1", started)
		}
		want := []review.CheckRun{
			{Name: "build", Bucket: review.BucketPass, Link: otherBuild},
			{Name: "build", Bucket: review.BucketPass, Link: newBuild},
		}
		if got := roundChecks(t, d); !slices.Equal(got, want) {
			t.Errorf("checks.json = %+v, want %+v", got, want)
		}
	})
}

func TestACheckRunAgainThatDoesNotStartStopsAtChecks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = func(_ string, since time.Duration) []review.CheckRun {
			checks := []review.CheckRun{{Name: "ci", Bucket: review.BucketFail, Link: oldCI}}
			if since < 10*time.Second {
				return append(checks, review.CheckRun{Name: "lint", Bucket: review.BucketFail, Link: oldLint})
			}
			return append(checks, review.CheckRun{Name: "lint", Bucket: review.BucketPending, Link: newLint})
		}
		d := rerunRun(t, w,
			run.RerunCheck{Name: "ci", Link: oldCI, Run: 11, Attempt: 1},
			run.RerunCheck{Name: "lint", Link: oldLint, Run: 12, Attempt: 1})
		start := time.Now()
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped {
			t.Fatalf("status %s, want stopped: %s", st.Status, st.Reason)
		}
		if st.Step != StepChecks {
			t.Errorf("step %q, want %q", st.Step, StepChecks)
		}
		if st.Rerun != nil {
			t.Errorf("Rerun = %+v, want nil", st.Rerun)
		}
		if n := len(w.prompts[profile.Lead]); n != 0 {
			t.Errorf("the lead ran %d turns, want none", n)
		}
		prefix := "GitHub did not start the new run of ci: after --checks-settle 1m0s, the pull request still shows the failed run (" + oldCI + ")"
		if !strings.HasPrefix(st.Reason, prefix) {
			t.Errorf("reason %q does not start with %q", st.Reason, prefix)
		}
		if strings.Contains(st.Reason, "lint") {
			t.Errorf("reason names lint, which had started: %q", st.Reason)
		}
		if took := time.Since(start); took < 60*time.Second || took >= 2*time.Minute {
			t.Errorf("the run stopped after %s of virtual time, want at least 1m and under 2m", took)
		}

		w.gh.checksFor = func(_ string, _ time.Duration) []review.CheckRun {
			return []review.CheckRun{
				{Name: "ci", Bucket: review.BucketPass, Link: newCI},
				{Name: "lint", Bucket: review.BucketPass, Link: newLint},
			}
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 1 {
			t.Fatalf("after resume: %s ready=%v round=%d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		if n := len(w.prompts[profile.Lead]); n != 0 {
			t.Errorf("after resume the lead ran %d turns, want none", n)
		}
	})
}

func TestARequestOutstandingDoesNotChangeTheWaitForOtherChecks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = func(_ string, _ time.Duration) []review.CheckRun {
			return []review.CheckRun{
				{Name: "ci", Bucket: review.BucketPass, Link: newCI},
				{Name: "lint", Bucket: review.BucketFail, Link: oldLint},
			}
		}
		d := rerunRun(t, w, run.RerunCheck{Name: "ci", Link: oldCI, Run: 11, Attempt: 1})
		bad := 2
		w.agent.override = func(role, _ string) (string, bool, bool) {
			if role == profile.Lead && bad > 0 {
				bad--
				return "no status block here", false, true
			}
			return "", false, false
		}
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || !strings.Contains(st.Reason, "failed validation twice") {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		p := leadPrompt(t, w, "## Step: fix failing checks")
		if !strings.Contains(p, "- lint (fail): "+oldLint) {
			t.Errorf("the check fix prompt does not name lint as failing:\n%s", p)
		}
		if strings.Contains(p, "- ci (") {
			t.Errorf("the check fix prompt names ci as a check:\n%s", p)
		}
		if st.Rerun != nil {
			t.Errorf("Rerun = %+v, want nil", st.Rerun)
		}
	})
}

func TestTheWaitPollsEverySettleIntervalWhileACheckIsStale(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = func(_ string, since time.Duration) []review.CheckRun {
			if since < 30*time.Second {
				return []review.CheckRun{{Name: "ci", Bucket: review.BucketFail, Link: oldCI}}
			}
			return []review.CheckRun{{Name: "ci", Bucket: review.BucketPass, Link: newCI}}
		}
		d := rerunRun(t, w, run.RerunCheck{Name: "ci", Link: oldCI, Run: 11, Attempt: 1})
		start := time.Now()
		if st := mustLoop(t, w, d); st.Status != run.Ended || !st.Ready {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		var started time.Time
		for _, e := range eventsOf(t, d, KindChecks) {
			if e.Text == "GitHub started the new run of ci" {
				started = e.Time
			}
		}
		if started.IsZero() {
			t.Fatal("no event says GitHub started the new run of ci")
		}
		if took := started.Sub(start); took < 25*time.Second || took > 35*time.Second {
			t.Errorf("the new run was seen after %s, want about 30s", took)
		}
	})
}

func TestAChecksWaitDeadlineDoesNotEndTheWaitWhileACheckIsStale(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = func(_ string, _ time.Duration) []review.CheckRun {
			return []review.CheckRun{{Name: "ci", Bucket: review.BucketFail, Link: oldCI}}
		}
		d := rerunRun(t, w, run.RerunCheck{Name: "ci", Link: oldCI, Run: 11, Attempt: 1})
		state, err := d.Load()
		if err != nil {
			t.Fatal(err)
		}
		state.Limits.ChecksWait = profile.Duration(10 * time.Second)
		if err := d.Save(state); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		st := mustLoop(t, w, d)
		prefix := "GitHub did not start the new run of ci: after --checks-settle 1m0s, the pull request still shows the failed run (" + oldCI + ")"
		if st.Status != run.Stopped || !strings.HasPrefix(st.Reason, prefix) {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		if took := time.Since(start); took < 60*time.Second || took >= 2*time.Minute {
			t.Errorf("the run stopped after %s, want about 1m", took)
		}
	})
}

func TestARerunCheckListedTwiceIsNamedOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = func(_ string, _ time.Duration) []review.CheckRun {
			return []review.CheckRun{{Name: "ci", Bucket: review.BucketFail, Link: oldCI}}
		}
		rec := run.RerunCheck{Name: "ci", Link: oldCI, Run: 11, Attempt: 1}
		d := rerunRun(t, w, rec, rec)
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || !strings.HasPrefix(st.Reason, "GitHub did not start the new run of ci:") {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		if n := strings.Count(st.Reason, oldCI); n != 1 {
			t.Errorf("the reason names %s %d times, want once: %q", oldCI, n, st.Reason)
		}
	})
}

func TestTheStartedEventNamesEveryRecordedCheckInOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = func(_ string, _ time.Duration) []review.CheckRun {
			return []review.CheckRun{
				{Name: "ci", Bucket: review.BucketPass, Link: newCI},
				{Name: "lint", Bucket: review.BucketPass, Link: newLint},
			}
		}
		d := rerunRun(t, w,
			run.RerunCheck{Name: "lint", Link: oldLint, Run: 12, Attempt: 1},
			run.RerunCheck{Name: "ci", Link: oldCI, Run: 11, Attempt: 1})
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 1 {
			t.Fatalf("%s ready=%v round=%d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		found := false
		for _, e := range eventsOf(t, d, KindChecks) {
			if e.Text == "GitHub started the new run of lint, ci" {
				found = true
			}
		}
		if !found {
			t.Errorf("no event names lint and ci in order: %+v", eventsOf(t, d, KindChecks))
		}
	})
}

func TestARerunSaveErrorIsReturned(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = func(_ string, _ time.Duration) []review.CheckRun {
			return []review.CheckRun{{Name: "ci", Bucket: review.BucketPass, Link: newCI}}
		}
		d := rerunRun(t, w, run.RerunCheck{Name: "ci", Link: oldCI, Run: 11, Attempt: 1})
		l, err := newLoop(d, w.state(d), w.deps())
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(d.File("run.json")); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(d.File("run.json"), 0o700); err != nil {
			t.Fatal(err)
		}
		if _, _, err := l.waitPending(t.Context(), time.Now(), nil, false); err == nil {
			t.Error("waitPending with an unwritable run.json returned nil")
		}
	})
}

func TestARerunDidNotStartSaveErrorIsReturned(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d := rerunRun(t, w, run.RerunCheck{Name: "ci", Link: oldCI, Run: 11, Attempt: 1})
		l, err := newLoop(d, w.state(d), w.deps())
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(d.File("run.json")); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(d.File("run.json"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := l.rerunDidNotStart([]run.RerunCheck{{Name: "ci", Link: oldCI}}); err == nil || strings.Contains(err.Error(), "GitHub did not start") {
			t.Errorf("rerunDidNotStart with an unwritable run.json = %v; want a save error", err)
		}
	})
}

// actionsCheck is a check of GitHub Actions workflow run id as the fake
// GitHub shows it. At attempt 1 it is pending, with link job/1, for the
// first `first` after the push, then buckets[0]. After each request to run it
// again, at attempt a, it shows attempt a-1's result and link for 10s, then
// pending with link job/a for a minute, then buckets[min(a-1, len-1)] with
// link job/a. Links are https://github.com/o/r/actions/runs/<id>/job/<attempt>.
func actionsCheck(w *world, name string, id int64, first time.Duration, buckets ...string) func(since time.Duration) review.CheckRun {
	link := func(attempt int) string {
		return fmt.Sprintf("https://github.com/o/r/actions/runs/%d/job/%d", id, attempt)
	}
	bucket := func(i int) string {
		if len(buckets) == 0 {
			return review.BucketPass
		}
		if i < 0 {
			i = 0
		}
		if i >= len(buckets) {
			i = len(buckets) - 1
		}
		return buckets[i]
	}
	return func(since time.Duration) review.CheckRun {
		a, err := w.gh.RunAttempt(context.Background(), id)
		if err != nil {
			a = 1
		}
		if a <= 1 {
			b := review.BucketPending
			if since >= first {
				b = bucket(0)
			}
			return review.CheckRun{Name: name, Bucket: b, Link: link(1)}
		}
		age, ok := w.gh.rerunAge(id)
		if !ok {
			age = 0
		}
		switch {
		case age < 10*time.Second:
			return review.CheckRun{Name: name, Bucket: bucket(a - 2), Link: link(a - 1)}
		case age < 70*time.Second:
			return review.CheckRun{Name: name, Bucket: review.BucketPending, Link: link(a)}
		default:
			return review.CheckRun{Name: name, Bucket: bucket(a - 1), Link: link(a)}
		}
	}
}

// checksRun seeds a review run at the checks step with no request outstanding
// and CheckFixes at 0.
func checksRun(t *testing.T, w *world) *run.Dir {
	t.Helper()
	w.agent.findings = map[int][]review.Finding{1: {}}
	head := w.repo.commit("feat: X")
	if err := w.repo.Push(t.Context(), w.repo.branch); err != nil {
		t.Fatal(err)
	}
	pr := &github.PR{Number: 7, URL: "https://github.com/o/r/pull/7", Title: "feat: X", Body: "A description.\n", HeadRefName: w.repo.branch, BaseRefName: "main", State: "OPEN"}
	w.gh.prs = append(w.gh.prs, pr)
	return w.newRun(func(st *run.State) {
		st.Kind, st.Issue, st.Pushed, st.Round, st.Step = run.KindReview, nil, head, 1, StepChecks
		st.PR = &run.PR{Number: pr.Number, URL: pr.URL}
	})
}

// rejectCheckFixes makes the lead reject every failing check of a check fix
// and commit nothing, recording the check-fix prompts it answered.
func rejectCheckFixes(w *world) *[]string {
	prompts := &[]string{}
	w.agent.override = func(role, prompt string) (string, bool, bool) {
		if role != profile.Lead || !strings.Contains(prompt, "## Step: fix failing checks") {
			return "", false, false
		}
		*prompts = append(*prompts, prompt)
		var fixes []status.Fix
		for _, m := range checkRE.FindAllStringSubmatch(prompt, -1) {
			fixes = append(fixes, status.Fix{Item: m[1], Rejected: "a flaky test: it passes on main"})
		}
		return reply("A flaky test.", status.FixedStatus{Status: "fixed", Fixes: fixes}), false, true
	}
	return prompts
}

func anyCommentContains(w *world, s string) bool {
	w.gh.mu.Lock()
	defer w.gh.mu.Unlock()
	for _, c := range w.gh.comments {
		if strings.Contains(c.Body, s) {
			return true
		}
	}
	return false
}

func commentContaining(w *world, s string) string {
	w.gh.mu.Lock()
	defer w.gh.mu.Unlock()
	for _, c := range w.gh.comments {
		if strings.Contains(c.Body, s) {
			return c.Body
		}
	}
	return ""
}

func TestACheckFixThatRejectsItsCheckRunsItAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		ci := actionsCheck(w, "ci", 11, time.Minute, "fail", "pass")
		w.gh.checksFor = func(_ string, since time.Duration) []review.CheckRun {
			return []review.CheckRun{ci(since)}
		}
		rejectCheckFixes(w)
		d := checksRun(t, w)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 1 {
			t.Fatalf("%s ready=%v round=%d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		if calls := w.gh.rerunCalls(); !slices.Equal(calls, []int64{11}) {
			t.Errorf("rerunCalls = %v, want [11]", calls)
		}
		if n := len(w.prompts[profile.Lead]); n != 1 {
			t.Errorf("the lead had %d turns, want 1", n)
		}
		if st.CheckFixSeq != 1 {
			t.Errorf("CheckFixSeq = %d, want 1", st.CheckFixSeq)
		}
		if st.Rerun != nil {
			t.Errorf("Rerun = %+v, want nil", st.Rerun)
		}
		comment := commentContaining(w, "kind=check-fix-t")
		for _, want := range []string{
			"nothing pushed",
			"a flaky test: it passes on main",
			"kingpin asked GitHub to run the failed jobs of ci again on `",
		} {
			if !strings.Contains(comment, want) {
				t.Errorf("the check fix comment lacks %q:\n%s", want, comment)
			}
		}
		wantEvent := fmt.Sprintf("kingpin asked GitHub to run ci again on %s, whose failures the lead rejected", short(st.Pushed))
		found := false
		for _, e := range eventsOf(t, d, KindChecks) {
			if e.Text == wantEvent {
				found = true
			}
		}
		if !found {
			t.Errorf("no KindChecks event %q: %+v", wantEvent, eventsOf(t, d, KindChecks))
		}
	})
}

func TestRejectedChecksOfOneWorkflowRunShareOneRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		ci := actionsCheck(w, "ci", 11, time.Minute, "fail", "pass")
		lint := actionsCheck(w, "lint", 11, time.Minute, "fail", "pass")
		test := actionsCheck(w, "test", 12, time.Minute, "fail", "pass")
		w.gh.checksFor = func(_ string, since time.Duration) []review.CheckRun {
			return []review.CheckRun{ci(since), lint(since), test(since)}
		}
		rejectCheckFixes(w)
		d := checksRun(t, w)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 1 {
			t.Fatalf("%s ready=%v round=%d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		if calls := w.gh.rerunCalls(); !slices.Equal(calls, []int64{11, 12}) {
			t.Errorf("rerunCalls = %v, want [11, 12]", calls)
		}
		wantEvent := fmt.Sprintf("kingpin asked GitHub to run ci, lint, test again on %s, whose failures the lead rejected", short(st.Pushed))
		found := false
		for _, e := range eventsOf(t, d, KindChecks) {
			if e.Text == wantEvent {
				found = true
			}
		}
		if !found {
			t.Errorf("no KindChecks event %q: %+v", wantEvent, eventsOf(t, d, KindChecks))
		}
	})
}

func TestACheckThatFailsAgainStartsAnotherCheckFixUntilTheLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		ci := actionsCheck(w, "ci", 11, time.Minute, "fail")
		w.gh.checksFor = func(_ string, since time.Duration) []review.CheckRun {
			return []review.CheckRun{ci(since)}
		}
		prompts := rejectCheckFixes(w)
		d := checksRun(t, w)
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || !strings.Contains(st.Reason, "still failing") || !strings.Contains(st.Reason, "--max-check-fixes 2") {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		if calls := w.gh.rerunCalls(); !slices.Equal(calls, []int64{11, 11}) {
			t.Errorf("rerunCalls = %v, want [11, 11]", calls)
		}
		if len(*prompts) != 2 {
			t.Fatalf("%d check fix turns, want 2", len(*prompts))
		}
		second := (*prompts)[1]
		if !strings.Contains(second, "runs/11/job/2") || strings.Contains(second, "runs/11/job/1") {
			t.Errorf("the second check fix prompt does not name job/2 alone:\n%s", second)
		}
	})
}

func TestACheckThatIsNotAnActionsJobStops(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		const link = "https://ci.example/1"
		w.gh.checksFor = func(_ string, since time.Duration) []review.CheckRun {
			bucket := review.BucketPending
			if since >= time.Minute {
				bucket = review.BucketFail
			}
			return []review.CheckRun{{Name: "ci", Bucket: bucket, Link: link}}
		}
		prompts := rejectCheckFixes(w)
		d := checksRun(t, w)
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped {
			t.Fatalf("status %s, want stopped: %s", st.Status, st.Reason)
		}
		if st.Step != StepChecks {
			t.Errorf("Step = %q, want %q", st.Step, StepChecks)
		}
		if st.Rerun != nil || st.Turn != nil || st.Failing != nil || st.LeadInput != "" {
			t.Errorf("state left behind: Rerun=%+v Turn=%+v Failing=%+v LeadInput=%q", st.Rerun, st.Turn, st.Failing, st.LeadInput)
		}
		if prefix := "kingpin runs only the GitHub Actions jobs of o/r again, and not ci (" + link + ")"; !strings.HasPrefix(st.Reason, prefix) {
			t.Errorf("reason %q does not start with %q", st.Reason, prefix)
		}
		if calls := w.gh.rerunCalls(); len(calls) != 0 {
			t.Errorf("rerunCalls = %v, want none", calls)
		}
		if comment := commentContaining(w, "kind=check-fix-t"); !strings.Contains(comment, "kingpin did not run the rejected checks again: kingpin runs only the GitHub Actions jobs of") {
			t.Errorf("the check fix comment lacks the rerun refusal:\n%s", comment)
		}
		before := len(w.prompts[profile.Lead])
		w.gh.checksFor = func(_ string, _ time.Duration) []review.CheckRun {
			return []review.CheckRun{{Name: "ci", Bucket: review.BucketPass, Link: newCI}}
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("after resume: %s: %s", st.Status, st.Reason)
		}
		if n := len(w.prompts[profile.Lead]); n != before {
			t.Errorf("after resume the lead ran %d more turns", n-before)
		}
		if n := len(*prompts); n != 1 {
			t.Errorf("the lead had %d check fix turns, want 1", n)
		}
	})
}

// A check fix that rejects both an Actions job and another app's check sends
// no rerun request and names only the check it cannot run again.
func TestARejectedActionsCheckBesideAnotherAppsCheckSendsNoRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		const extLink = "https://ci.example/1"
		w.gh.checksFor = func(_ string, since time.Duration) []review.CheckRun {
			bucket := review.BucketPending
			if since >= time.Minute {
				bucket = review.BucketFail
			}
			return []review.CheckRun{
				{Name: "ci", Bucket: bucket, Link: oldCI},
				{Name: "ext", Bucket: bucket, Link: extLink},
			}
		}
		rejectCheckFixes(w)
		d := checksRun(t, w)
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || st.Step != StepChecks {
			t.Fatalf("%s at %s, want stopped at checks: %s", st.Status, st.Step, st.Reason)
		}
		if calls := w.gh.rerunCalls(); len(calls) != 0 {
			t.Errorf("rerunCalls = %v, want none", calls)
		}
		if st.Rerun != nil {
			t.Errorf("Rerun = %+v, want nil", st.Rerun)
		}
		if !strings.Contains(st.Reason, "ext ("+extLink+")") {
			t.Errorf("reason %q does not name ext (%s)", st.Reason, extLink)
		}
		if strings.Contains(st.Reason, "ci (https://github.com") {
			t.Errorf("reason %q names the Actions check ci as invalid", st.Reason)
		}
		if comment := commentContaining(w, "kind=check-fix-t"); !strings.Contains(comment, "kingpin did not run the rejected checks again") {
			t.Errorf("the check fix comment lacks the rerun refusal:\n%s", comment)
		}
	})
}

func TestARefusedRequestStopsAndQuotesGitHub(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		ci := actionsCheck(w, "ci", 11, time.Minute, "fail", "pass")
		w.gh.checksFor = func(_ string, since time.Duration) []review.CheckRun {
			return []review.CheckRun{ci(since)}
		}
		const refused = "HTTP 403: Must have admin rights to Repository."
		w.gh.rerunErr = errors.New(refused)
		rejectCheckFixes(w)
		d := checksRun(t, w)
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || st.Step != StepChecks {
			t.Fatalf("%s at %s: %s", st.Status, st.Step, st.Reason)
		}
		if st.Rerun != nil {
			t.Errorf("Rerun = %+v, want nil", st.Rerun)
		}
		prefix := "GitHub did not run ci again: HTTP 403: Must have admin rights to Repository."
		if !strings.HasPrefix(st.Reason, prefix) || !strings.Contains(st.Reason, "a resume then reads the checks on") {
			t.Errorf("reason = %q, want prefix %q and resume text", st.Reason, prefix)
		}
		if calls := w.gh.rerunCalls(); !slices.Equal(calls, []int64{11}) {
			t.Errorf("rerunCalls = %v, want [11]", calls)
		}
		before := len(w.prompts[profile.Lead])
		w.gh.rerunErr = nil
		w.gh.checksFor = func(_ string, _ time.Duration) []review.CheckRun {
			return []review.CheckRun{{Name: "ci", Bucket: review.BucketPass, Link: newCI}}
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("after resume: %s: %s", st.Status, st.Reason)
		}
		if n := len(w.prompts[profile.Lead]); n != before {
			t.Errorf("after resume the lead ran %d more turns", n-before)
		}
	})
}

func TestARequestRefusedForOneRunKeepsTheOther(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		ci := actionsCheck(w, "ci", 11, time.Minute, "fail", "pass")
		w.gh.checksFor = func(_ string, since time.Duration) []review.CheckRun {
			return []review.CheckRun{
				ci(since),
				{Name: "lint", Bucket: review.BucketFail, Link: oldLint},
			}
		}
		w.gh.rerunErrs = map[int64]error{12: errors.New("run 12 is too old to rerun")}
		rejectCheckFixes(w)
		d := checksRun(t, w)
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || st.Step != StepChecks {
			t.Fatalf("%s at %s: %s", st.Status, st.Step, st.Reason)
		}
		if prefix := "GitHub did not run lint again: run 12 is too old to rerun"; !strings.HasPrefix(st.Reason, prefix) {
			t.Errorf("reason %q does not start with %q", st.Reason, prefix)
		}
		wantRerun := &run.Rerun{Turn: st.Rerun.Turn, Checks: []run.RerunCheck{{Name: "ci", Link: oldCI, Run: 11, Attempt: 1}}}
		if st.Rerun == nil || st.Rerun.Turn != 1 || !slices.Equal(st.Rerun.Checks, wantRerun.Checks) {
			t.Errorf("Rerun = %+v, want only ci's check", st.Rerun)
		}
		if calls := w.gh.rerunCalls(); !slices.Equal(calls, []int64{11, 12}) {
			t.Errorf("rerunCalls = %v, want [11, 12]", calls)
		}
		comment := commentContaining(w, "kind=check-fix-t")
		if !strings.Contains(comment, "kingpin could not run every rejected check again: GitHub did not run lint again") {
			t.Errorf("the check fix comment lacks the partial-refusal note:\n%s", comment)
		}
		if strings.Contains(comment, "did not run the rejected checks again") {
			t.Errorf("the check fix comment uses the single-run note after a partial send:\n%s", comment)
		}
		before := len(w.prompts[profile.Lead])
		w.gh.checksFor = func(_ string, since time.Duration) []review.CheckRun {
			return []review.CheckRun{
				ci(since),
				{Name: "lint", Bucket: review.BucketPass, Link: newLint},
			}
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 1 {
			t.Fatalf("after resume: %s ready=%v round=%d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		if n := len(w.prompts[profile.Lead]); n != before {
			t.Errorf("after resume the lead ran %d more turns", n-before)
		}
	})
}

func TestAnAttemptThatCannotBeReadStops(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = func(_ string, _ time.Duration) []review.CheckRun {
			return []review.CheckRun{{Name: "ci", Bucket: review.BucketFail, Link: oldCI}}
		}
		w.gh.attemptErr = errors.New("HTTP 502")
		rejectCheckFixes(w)
		d := checksRun(t, w)
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || st.Step != StepChecks {
			t.Fatalf("%s at %s: %s", st.Status, st.Step, st.Reason)
		}
		if prefix := "kingpin could not read workflow run 11 to run ci again: HTTP 502"; !strings.HasPrefix(st.Reason, prefix) {
			t.Errorf("reason %q does not start with %q", st.Reason, prefix)
		}
		if st.Rerun != nil {
			t.Errorf("Rerun = %+v, want nil", st.Rerun)
		}
		if calls := w.gh.rerunCalls(); len(calls) != 0 {
			t.Errorf("rerunCalls = %v, want none", calls)
		}
	})
}

func TestACheckFixAfterTheReviewThatPushesNothingStaysInItsRound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		ci := actionsCheck(w, "ci", 11, 6*time.Minute, "fail", "pass")
		w.gh.checksFor = func(_ string, since time.Duration) []review.CheckRun {
			return []review.CheckRun{ci(since)}
		}
		rejectCheckFixes(w)
		d := checksRun(t, w)
		st, err := d.Load()
		if err != nil {
			t.Fatal(err)
		}
		st.Limits.ChecksWait = profile.Duration(5 * time.Minute)
		if err := d.Save(st); err != nil {
			t.Fatal(err)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 1 {
			t.Fatalf("%s ready=%v round=%d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		if n := len(w.prompts[profile.Reviewer]); n != 1 {
			t.Errorf("the reviewer had %d turns, want 1", n)
		}
		if !anyCommentContains(w, "round 1's verdict is now ready-to-merge") {
			t.Errorf("no comment records the verdict changing to ready")
		}
		if calls := w.gh.rerunCalls(); !slices.Equal(calls, []int64{11}) {
			t.Errorf("rerunCalls = %v, want [11]", calls)
		}
	})
}

func TestKillAtEveryPointOfARerun(t *testing.T) {
	setup := func(t *testing.T, w *world) *run.Dir {
		t.Helper()
		ci := actionsCheck(w, "ci", 11, time.Minute, "fail", "pass")
		w.gh.checksFor = func(_ string, since time.Duration) []review.CheckRun {
			return []review.CheckRun{ci(since)}
		}
		rejectCheckFixes(w)
		return checksRun(t, w)
	}
	// normalizeMarker drops the turn number from a fix comment's marker: a
	// crash inside the check fix's turn resumes it as a new turn.
	normalizeMarker := func(m string) string {
		if i := strings.Index(m, "-t"); i >= 0 {
			j := i + 2
			for j < len(m) && m[j] >= '0' && m[j] <= '9' {
				j++
			}
			m = m[:i] + m[j:]
		}
		return m
	}
	normalized := func(m map[string]int) map[string]int {
		out := map[string]int{}
		for k, n := range m {
			out[normalizeMarker(k)] += n
		}
		return out
	}
	var baseline *world
	var baselineMarkers map[string]int
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d := setup(t, w)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 1 {
			t.Fatalf("baseline: %s ready=%v round=%d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		if !slices.Contains(w.points, "rerun:before") || !slices.Contains(w.points, "rerun:after") {
			t.Fatalf("baseline crash points lack rerun:before or rerun:after: %v", w.points)
		}
		if calls := w.gh.rerunCalls(); !slices.Equal(calls, []int64{11}) {
			t.Fatalf("baseline rerunCalls = %v, want [11]", calls)
		}
		baseline = w
		baselineMarkers = normalized(w.gh.markers())
	})
	if t.Failed() {
		return
	}
	t.Logf("%d crash points: %s", len(baseline.points), strings.Join(baseline.points, " "))
	for k := 1; k <= len(baseline.points); k++ {
		t.Run(fmt.Sprintf("%02d-%s", k, baseline.points[k-1]), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				d := setup(t, w)
				w.crashAt = k
				crashed, err := w.loop(t.Context(), d)
				if crashed == "" {
					t.Fatalf("no crash at point %d (err %v)", k, err)
				}
				w.crashAt = 0
				st := mustLoop(t, w, d)
				if st.Status != run.Ended || !st.Ready || st.Round != 1 {
					t.Fatalf("after a crash at %s: %s ready=%v round=%d: %s", crashed, st.Status, st.Ready, st.Round, st.Reason)
				}
				if calls := w.gh.rerunCalls(); !slices.Equal(calls, []int64{11}) {
					t.Errorf("after a crash at %s: rerunCalls = %v, want [11]", crashed, calls)
				}
				m := w.gh.markers()
				for marker, n := range m {
					if n != 1 {
						t.Errorf("after a crash at %s: comment %s posted %d times", crashed, marker, n)
					}
				}
				nm := normalized(m)
				if len(nm) != len(baselineMarkers) {
					t.Errorf("after a crash at %s: comments %v, baseline %v", crashed, nm, baselineMarkers)
				}
				for marker, n := range nm {
					if baselineMarkers[marker] != n {
						t.Errorf("after a crash at %s: comment %s = %d, baseline %d", crashed, marker, n, baselineMarkers[marker])
					}
				}
				if w.completed[profile.Lead] != baseline.completed[profile.Lead] {
					t.Errorf("after a crash at %s: lead completed %d turns, baseline %d", crashed, w.completed[profile.Lead], baseline.completed[profile.Lead])
				}
			})
		})
	}
}

type attemptFailer struct {
	*fakeGH
	calls  int
	failAt int
}

func (g *attemptFailer) RunAttempt(ctx context.Context, id int64) (int, error) {
	g.calls++
	if g.calls == g.failAt {
		return 0, errors.New("HTTP 502")
	}
	return g.fakeGH.RunAttempt(ctx, id)
}

func TestARerunFailingSaveErrorIsReturned(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d := checksRun(t, w)
		st := w.state(d)
		st.Failing = []review.CheckRun{{Name: "ci", Bucket: review.BucketFail, Link: oldCI}}
		st.Turn = &run.Turn{N: 1, Role: profile.Lead}
		st.Step = StepCheckFix
		l, err := newLoop(d, st, w.deps())
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(d.File("run.json")); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(d.File("run.json"), 0o700); err != nil {
			t.Fatal(err)
		}
		note, unsent, err := l.rerunFailing(t.Context())
		if err == nil || note != "" || unsent != nil {
			t.Errorf("rerunFailing = %q, %v, %v; want a save error with no note or unsent", note, unsent, err)
		}
	})
}

func TestAnAfterRerunSaveErrorIsReturned(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d := checksRun(t, w)
		st := w.state(d)
		st.Rerun = &run.Rerun{Turn: 1, Checks: []run.RerunCheck{{Name: "ci", Link: oldCI, Run: 11, Attempt: 1}}}
		st.Turn = &run.Turn{N: 1, Role: profile.Lead}
		st.Step = StepCheckFix
		l, err := newLoop(d, st, w.deps())
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(d.File("run.json")); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(d.File("run.json"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := l.afterRerun(t.Context(), false, nil, nil); err == nil {
			t.Error("afterRerun with an unwritable run.json returned nil")
		}
	})
}

func TestAfterRerunOfAConflictFixThatMadeNoCommit(t *testing.T) {
	for _, c := range []struct {
		name string
		mod  func(*run.State)
		want string
	}{
		{
			name: "local",
			mod:  localRun,
			want: fmt.Sprintf("the lead's fix of the conflict made no commit: %s already holds %s of %s, so kingpin checks the conflict again",
				short(sha("head")), short(sha("base moved")), "main"),
		},
		{
			name: "branch",
			mod:  branchRun,
			want: fmt.Sprintf("the lead's fix of the conflict pushed nothing: %s already holds %s of %s, so kingpin asks GitHub about the conflict again",
				short(sha("head")), short(sha("base moved")), "main"),
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				w.noGH = true
				d := w.newRun(c.mod)
				st := w.state(d)
				st.Step = StepCheckFix
				st.Turn = &run.Turn{N: 1, Role: profile.Lead}
				st.Failing = nil
				st.Rerun = nil
				st.Pushed = sha("head")
				st.Conflict = sha("base moved")
				l, err := newLoop(d, st, w.deps())
				if err != nil {
					t.Fatal(err)
				}
				if err := l.afterRerun(t.Context(), false, nil, nil); err != nil {
					t.Fatal(err)
				}
				evs := eventsOf(t, d, KindChecks)
				if len(evs) != 1 || evs[0].Text != c.want {
					t.Errorf("checks events = %+v; want one %q", evs, c.want)
				}
				if c.name == "local" && (strings.Contains(c.want, "pushed") || strings.Contains(c.want, "GitHub")) {
					t.Errorf("local text = %q; want neither pushed nor GitHub", c.want)
				}
			})
		})
	}
}

func TestAnAttemptReadWhileRecordingSendsNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d := checksRun(t, w)
		st := w.state(d)
		st.Failing = []review.CheckRun{{Name: "ci", Bucket: review.BucketFail, Link: oldCI}}
		st.Turn = &run.Turn{N: 1, Role: profile.Lead}
		st.Step = StepCheckFix
		deps := w.deps()
		gh := &attemptFailer{fakeGH: w.gh, failAt: 1}
		deps.GitHub = gh
		l, err := newLoop(d, st, deps)
		if err != nil {
			t.Fatal(err)
		}
		note, unsent, err := l.rerunFailing(t.Context())
		wantReason := "kingpin could not read workflow run 11 to run ci again: HTTP 502. Run the failed jobs again on GitHub; a resume then reads the checks on " + short(st.Pushed) + " again"
		if err == nil || err.Error() != wantReason {
			t.Fatalf("rerunFailing error = %v, want %q", err, wantReason)
		}
		if wantNote := "kingpin did not run the rejected checks again: " + wantReason; note != wantNote {
			t.Errorf("note = %q, want %q", note, wantNote)
		}
		if unsent != nil {
			t.Errorf("unsent = %v, want nil", unsent)
		}
		if l.st.Rerun != nil {
			t.Errorf("Rerun = %+v, want nil: nothing was recorded", l.st.Rerun)
		}
		if gh.calls != 1 {
			t.Errorf("RunAttempt called %d times, want 1", gh.calls)
		}
		if calls := w.gh.rerunCalls(); len(calls) != 0 {
			t.Errorf("rerunCalls = %v, want none", calls)
		}
	})
}

func TestAnAttemptReadWhenSendingStopsAndKeepsTheRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d := checksRun(t, w)
		st := w.state(d)
		st.Failing = []review.CheckRun{{Name: "ci", Bucket: review.BucketFail, Link: oldCI}}
		st.Turn = &run.Turn{N: 1, Role: profile.Lead}
		st.Step = StepCheckFix
		deps := w.deps()
		gh := &attemptFailer{fakeGH: w.gh, failAt: 2}
		deps.GitHub = gh
		l, err := newLoop(d, st, deps)
		if err != nil {
			t.Fatal(err)
		}
		note, unsent, err := l.rerunFailing(t.Context())
		if err == nil || err.Error() != "kingpin could not read workflow run 11 to run ci again: HTTP 502. Run the failed jobs again on GitHub, or fix what refused the request; a resume then reads the checks on "+short(st.Pushed)+" again" {
			t.Fatalf("rerunFailing error = %v", err)
		}
		if !slices.Equal(unsent, []int64{11}) {
			t.Errorf("unsent = %v, want [11]", unsent)
		}
		if want := "kingpin could not run every rejected check again: " + err.Error(); note != want {
			t.Errorf("note = %q, want %q", note, want)
		}
		if l.st.Rerun == nil || len(l.st.Rerun.Checks) != 1 || l.st.Rerun.Checks[0].Run != 11 {
			t.Errorf("Rerun = %+v, want the recorded ci check", l.st.Rerun)
		}
		if calls := w.gh.rerunCalls(); len(calls) != 0 {
			t.Errorf("rerunCalls = %v, want none", calls)
		}
	})
}

func TestAFailedFirstRunStillTriesTheNext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		ci := actionsCheck(w, "ci", 11, time.Minute, "fail", "pass")
		w.gh.checksFor = func(_ string, since time.Duration) []review.CheckRun {
			return []review.CheckRun{
				{Name: "lint", Bucket: review.BucketFail, Link: oldLint},
				ci(since),
			}
		}
		w.gh.rerunErrs = map[int64]error{12: errors.New("run 12 is too old to rerun")}
		rejectCheckFixes(w)
		d := checksRun(t, w)
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || st.Step != StepChecks {
			t.Fatalf("%s at %s: %s", st.Status, st.Step, st.Reason)
		}
		if prefix := "GitHub did not run lint again: run 12 is too old to rerun"; !strings.HasPrefix(st.Reason, prefix) {
			t.Errorf("reason %q does not start with %q", st.Reason, prefix)
		}
		if calls := w.gh.rerunCalls(); !slices.Equal(calls, []int64{12, 11}) {
			t.Errorf("rerunCalls = %v, want [12, 11]", calls)
		}
		if st.Rerun == nil || len(st.Rerun.Checks) != 1 || st.Rerun.Checks[0].Name != "ci" || st.Rerun.Checks[0].Run != 11 {
			t.Fatalf("Rerun = %+v, want only ci's check", st.Rerun)
		}
		w.gh.rerunErrs = nil
		w.gh.checksFor = func(_ string, since time.Duration) []review.CheckRun {
			return []review.CheckRun{
				{Name: "lint", Bucket: review.BucketPass, Link: newLint},
				ci(since),
			}
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 1 {
			t.Fatalf("after resume: %s ready=%v round=%d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
	})
}

func TestFailuresOfTwoRunsAreJoined(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = func(_ string, _ time.Duration) []review.CheckRun {
			return []review.CheckRun{
				{Name: "ci", Bucket: review.BucketFail, Link: oldCI},
				{Name: "lint", Bucket: review.BucketFail, Link: oldLint},
			}
		}
		w.gh.rerunErrs = map[int64]error{11: errors.New("run 11 broke"), 12: errors.New("run 12 broke")}
		rejectCheckFixes(w)
		d := checksRun(t, w)
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || st.Step != StepChecks {
			t.Fatalf("%s at %s: %s", st.Status, st.Step, st.Reason)
		}
		want := "GitHub did not run ci again: run 11 broke; GitHub did not run lint again: run 12 broke. Run the failed jobs again on GitHub"
		if !strings.HasPrefix(st.Reason, want) {
			t.Errorf("reason %q does not start with %q", st.Reason, want)
		}
		if st.Rerun != nil {
			t.Errorf("Rerun = %+v, want nil", st.Rerun)
		}
		if calls := w.gh.rerunCalls(); !slices.Equal(calls, []int64{11, 12}) {
			t.Errorf("rerunCalls = %v, want [11, 12]", calls)
		}
	})
}

func TestACheckFixThatPushesAFixDoesNotRerun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = func(_ string, _ time.Duration) []review.CheckRun {
			if len(w.repo.shas()) == 1 {
				return []review.CheckRun{{Name: "ci", Bucket: review.BucketFail, Link: oldCI}}
			}
			return []review.CheckRun{{Name: "ci", Bucket: review.BucketPass, Link: newCI}}
		}
		d := checksRun(t, w)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 1 {
			t.Fatalf("%s ready=%v round=%d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		if st.CheckFixSeq != 1 {
			t.Errorf("CheckFixSeq = %d, want 1", st.CheckFixSeq)
		}
		if calls := w.gh.rerunCalls(); len(calls) != 0 {
			t.Errorf("rerunCalls = %v, want none", calls)
		}
		if st.Rerun != nil {
			t.Errorf("Rerun = %+v, want nil", st.Rerun)
		}
	})
}

func TestAConflictFixThatPushesNothingKeepsAnOutstandingRerun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.agent.findings = map[int][]review.Finding{1: {}}
		ci := actionsCheck(w, "ci", 11, time.Minute, "fail", "pass")
		afterConflict := false
		w.gh.checksFor = func(_ string, since time.Duration) []review.CheckRun {
			if afterConflict {
				return []review.CheckRun{{Name: "ci", Bucket: review.BucketPass, Link: newCI}}
			}
			return []review.CheckRun{ci(since)}
		}
		w.gh.onRead = func(c *github.PR) {
			if w.gh.attempts[11] >= 2 && !afterConflict {
				c.Mergeable = github.Conflicting
			}
		}
		var head string
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			if role != profile.Lead {
				return "", false, false
			}
			switch {
			case strings.Contains(prompt, "## Step: fix failing checks"):
				return reply("A flaky test.", status.FixedStatus{Status: "fixed", Fixes: []status.Fix{
					{Item: "ci", Rejected: "a flaky test: it passes on main"},
				}}), false, true
			case strings.Contains(prompt, "## Step: merge origin/main in"):
				afterConflict = true
				return reply("Already merged.", status.FixedStatus{Status: "fixed", Fixes: []status.Fix{
					{Item: ItemConflict, Commit: head},
				}}), false, true
			}
			return "", false, false
		}
		d := checksRun(t, w)
		head = w.repo.shas()[len(w.repo.shas())-1]
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		if calls := w.gh.rerunCalls(); !slices.Equal(calls, []int64{11}) {
			t.Errorf("rerunCalls = %v, want [11]", calls)
		}
		for _, c := range w.gh.comments {
			if strings.Contains(c.Body, "kingpin asked GitHub to run the failed jobs of  again") {
				t.Errorf("the fix comment claims a request it did not make:\n%s", c.Body)
			}
		}
		found := false
		for _, e := range eventsOf(t, d, KindChecks) {
			if strings.Contains(e.Text, "already holds") {
				found = true
			}
		}
		if !found {
			t.Errorf("no event says the pushed commit already holds the base's commit: %+v", eventsOf(t, d, KindChecks))
		}
		for _, e := range eventsOf(t, d, KindChecks) {
			if strings.Contains(e.Text, "kingpin asked GitHub to run  again") {
				t.Errorf("an event claims a request it did not make: %q", e.Text)
			}
		}
		var failingPrompts, conflictPrompts int
		for _, p := range w.prompts[profile.Lead] {
			if strings.Contains(p, "## Step: fix failing checks") {
				failingPrompts++
			}
			if strings.Contains(p, "## Step: merge origin/main in") {
				conflictPrompts++
			}
		}
		if failingPrompts != 1 || conflictPrompts != 1 {
			t.Errorf("%d check fix prompts for ci and %d conflict prompts, want 1 each", failingPrompts, conflictPrompts)
		}
	})
}

func TestADecisionOfACheckFixThatPushesNothingReachesThePRBody(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		ci := actionsCheck(w, "ci", 11, time.Minute, "fail", "pass")
		w.gh.checksFor = func(_ string, since time.Duration) []review.CheckRun {
			return []review.CheckRun{ci(since)}
		}
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			if role == profile.Lead && strings.Contains(prompt, "## Step: fix failing checks") {
				return reply("A flaky test.", status.FixedStatus{Status: "fixed",
					Fixes: []status.Fix{{Item: "ci", Rejected: "a flaky test: it passes on main"}},
					Decisions: []status.Decision{
						{Decision: "ci's flaky test is tracked upstream", Why: "it fails on main too"},
					},
				}), false, true
			}
			return "", false, false
		}
		d := checksRun(t, w)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 1 {
			t.Fatalf("%s ready=%v round=%d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		if body := w.gh.prs[0].Body; !strings.Contains(body, "ci's flaky test is tracked upstream") {
			t.Errorf("the PR body lacks the check fix's decision:\n%s", body)
		}
	})
}

// A rerun that never starts leaves the run at the checks step, even when the
// wait for it began during the review's verdict.
func TestRerunDidNotStartLeavesTheRunAtChecks(t *testing.T) {
	w := newWorld(t)
	d := checksRun(t, w)
	st := w.state(d)
	st.Step = StepReview
	st.Rerun = &run.Rerun{Turn: 1, Checks: []run.RerunCheck{{Name: "ci", Link: oldCI, Run: 11, Attempt: 1}}}
	l, err := newLoop(d, st, w.deps())
	if err != nil {
		t.Fatal(err)
	}
	if err := l.rerunDidNotStart([]run.RerunCheck{{Name: "ci", Link: oldCI, Run: 11, Attempt: 1}}); err == nil {
		t.Fatal("rerunDidNotStart returned nil")
	}
	got, err := d.Load()
	if err != nil {
		t.Fatal(err)
	}
	if got.Step != StepChecks || got.Rerun != nil {
		t.Errorf("after rerunDidNotStart: step %q, Rerun %+v; want step checks and Rerun nil", got.Step, got.Rerun)
	}
}

// A new check fix turn records its own rerun request, replacing one left by
// an earlier turn.
func TestANewFixTurnRecordsItsOwnRerunRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d := checksRun(t, w)
		st := w.state(d)
		st.Failing = []review.CheckRun{{Name: "ci", Bucket: review.BucketFail, Link: oldCI}}
		st.Turn = &run.Turn{N: 2, Role: profile.Lead}
		st.Step = StepCheckFix
		st.Rerun = &run.Rerun{Turn: 1, Checks: []run.RerunCheck{{Name: "lint", Link: oldLint, Run: 12, Attempt: 1}}}
		l, err := newLoop(d, st, w.deps())
		if err != nil {
			t.Fatal(err)
		}
		_, unsent, err := l.rerunFailing(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if unsent != nil {
			t.Errorf("unsent = %v, want nil", unsent)
		}
		want := run.RerunCheck{Name: "ci", Link: oldCI, Run: 11, Attempt: 1}
		if l.st.Rerun == nil || l.st.Rerun.Turn != 2 || len(l.st.Rerun.Checks) != 1 || l.st.Rerun.Checks[0] != want {
			t.Errorf("Rerun = %+v, want turn 2 with %+v", l.st.Rerun, want)
		}
		if calls := w.gh.rerunCalls(); !slices.Equal(calls, []int64{11}) {
			t.Errorf("rerunCalls = %v, want [11]", calls)
		}
	})
}

// Two rejected checks of one workflow run share one request, and a refusal of
// that request is reported once.
func TestARefusedRequestForOneWorkflowRunIsMadeOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		const job2 = "https://github.com/o/r/actions/runs/11/job/2"
		w.gh.checksFor = func(_ string, _ time.Duration) []review.CheckRun {
			return []review.CheckRun{
				{Name: "ci", Bucket: review.BucketFail, Link: oldCI},
				{Name: "lint", Bucket: review.BucketFail, Link: job2},
			}
		}
		w.gh.rerunErr = errors.New("HTTP 403: refused")
		rejectCheckFixes(w)
		d := checksRun(t, w)
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || st.Step != StepChecks {
			t.Fatalf("%s at %s: %s", st.Status, st.Step, st.Reason)
		}
		if calls := w.gh.rerunCalls(); !slices.Equal(calls, []int64{11}) {
			t.Errorf("rerunCalls = %v, want [11]", calls)
		}
		if n := strings.Count(st.Reason, "GitHub did not run"); n != 1 {
			t.Errorf("reason reports the refusal %d times, want once: %q", n, st.Reason)
		}
		if st.Rerun != nil {
			t.Errorf("Rerun = %+v, want nil", st.Rerun)
		}
	})
}

// A workflow run already at a higher attempt is skipped, and the next run's
// request is still sent.
func TestARerunAlreadySentIsSkippedAndTheNextRunStillSent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d := checksRun(t, w)
		st := w.state(d)
		st.Turn = &run.Turn{N: 1, Role: profile.Lead}
		st.Step = StepCheckFix
		st.Rerun = &run.Rerun{Turn: 1, Checks: []run.RerunCheck{
			{Name: "ci", Link: oldCI, Run: 11, Attempt: 1},
			{Name: "lint", Link: oldLint, Run: 12, Attempt: 1},
		}}
		w.gh.attempts = map[int64]int{11: 2}
		l, err := newLoop(d, st, w.deps())
		if err != nil {
			t.Fatal(err)
		}
		_, unsent, err := l.rerunFailing(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if unsent != nil {
			t.Errorf("unsent = %v, want nil", unsent)
		}
		if calls := w.gh.rerunCalls(); !slices.Equal(calls, []int64{12}) {
			t.Errorf("rerunCalls = %v, want [12]", calls)
		}
	})
}

// A send-time attempt read failure for one run stops that run's request, and
// still sends the next run's request.
func TestARunAttemptErrorStillSendsTheNextRerun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d := checksRun(t, w)
		st := w.state(d)
		st.Turn = &run.Turn{N: 1, Role: profile.Lead}
		st.Step = StepCheckFix
		st.Rerun = &run.Rerun{Turn: 1, Checks: []run.RerunCheck{
			{Name: "ci", Link: oldCI, Run: 11, Attempt: 1},
			{Name: "lint", Link: oldLint, Run: 12, Attempt: 1},
		}}
		w.gh.attemptErrs = map[int64]error{11: errors.New("HTTP 502")}
		l, err := newLoop(d, st, w.deps())
		if err != nil {
			t.Fatal(err)
		}
		_, unsent, err := l.rerunFailing(t.Context())
		if err == nil || !strings.Contains(err.Error(), "workflow run 11 to run ci again: HTTP 502") {
			t.Fatalf("rerunFailing error = %v, want the attempt read error for run 11", err)
		}
		if !slices.Equal(unsent, []int64{11}) {
			t.Errorf("unsent = %v, want [11]", unsent)
		}
		if calls := w.gh.rerunCalls(); !slices.Equal(calls, []int64{12}) {
			t.Errorf("rerunCalls = %v, want [12]", calls)
		}
	})
}

// Both checks whose new runs do not start are named in the settle stop.
func TestTheRerunSettleStopNamesEveryStaleCheck(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = func(_ string, _ time.Duration) []review.CheckRun {
			return []review.CheckRun{
				{Name: "ci", Bucket: review.BucketFail, Link: oldCI},
				{Name: "lint", Bucket: review.BucketFail, Link: oldLint},
			}
		}
		d := rerunRun(t, w,
			run.RerunCheck{Name: "ci", Link: oldCI, Run: 11, Attempt: 1},
			run.RerunCheck{Name: "lint", Link: oldLint, Run: 12, Attempt: 1},
		)
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped {
			t.Fatalf("%s, want stopped: %s", st.Status, st.Reason)
		}
		wantPrefix := "GitHub did not start the new run of ci, lint: after --checks-settle 1m0s, the pull request still shows the failed run (" + oldCI + ", " + oldLint + ")"
		if !strings.HasPrefix(st.Reason, wantPrefix) {
			t.Errorf("reason %q does not start with %q", st.Reason, wantPrefix)
		}
	})
}

// A check fix that cannot run its check again still writes the decisions of
// its fixed status into the PR body when it stops.
func TestADecisionOfACheckFixThatCannotRunItsCheckAgainReachesThePRBody(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		const link = "https://ci.example/1"
		w.gh.checksFor = func(_ string, since time.Duration) []review.CheckRun {
			bucket := review.BucketPending
			if since >= time.Minute {
				bucket = review.BucketFail
			}
			return []review.CheckRun{{Name: "ext", Bucket: bucket, Link: link}}
		}
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			if role == profile.Lead && strings.Contains(prompt, "## Step: fix failing checks") {
				return reply("Keep it.", status.FixedStatus{Status: "fixed",
					Fixes: []status.Fix{{Item: "ext", Rejected: "a flaky test: it passes on main"}},
					Decisions: []status.Decision{
						{Decision: "keep ext as it is", Why: "it fails on main too"},
					},
				}), false, true
			}
			return "", false, false
		}
		d := checksRun(t, w)
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || st.Step != StepChecks {
			t.Fatalf("%s at %s, want stopped at checks: %s", st.Status, st.Step, st.Reason)
		}
		if body := w.gh.prs[0].Body; !strings.Contains(body, "keep ext as it is") {
			t.Errorf("the PR body lacks the check fix's decision:\n%s", body)
		}
	})
}
