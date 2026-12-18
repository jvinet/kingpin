package flow

import (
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

func TestACheckShownBesideItsNewRunIsDropped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = func(_ string, _ time.Duration) []review.CheckRun {
			return []review.CheckRun{
				{Name: "ci", Bucket: review.BucketFail, Link: oldCI},
				{Name: "ci", Bucket: review.BucketPass, Link: newCI},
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
		want := []review.CheckRun{{Name: "ci", Bucket: review.BucketPass, Link: newCI}}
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
		if _, err := l.waitPending(t.Context()); err == nil {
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

func TestReadChecksUsesTheWaitRecordAndFallsBackWhenMissing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		want := []review.CheckRun{{Name: "ci", Bucket: review.BucketPass, Link: newCI}}
		w.gh.checksFor = func(string, time.Duration) []review.CheckRun { return want }
		d := rerunRun(t, w, run.RerunCheck{Name: "ci", Link: oldCI, Run: 11, Attempt: 1})
		l, err := newLoop(d, w.state(d), w.deps())
		if err != nil {
			t.Fatal(err)
		}
		got, err := l.readChecks(t.Context())
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("readChecks without checks.json = %+v, %v; want %+v", got, err, want)
		}
		if err := os.MkdirAll(d.RoundDir(1), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d.RoundDir(1), "checks.json"), []byte("not json"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := l.readChecks(t.Context()); err == nil {
			t.Error("readChecks with a malformed checks.json returned nil")
		}
	})
}
