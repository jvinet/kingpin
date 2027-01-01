package flow

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jvinet/kingpin/internal/checkrun"
	"github.com/jvinet/kingpin/internal/profile"
	"github.com/jvinet/kingpin/internal/review"
	"github.com/jvinet/kingpin/internal/run"
)

// earlyReviews turns review_during_checks on.
func earlyReviews(st *run.State) { st.Limits.ReviewDuringChecks = new(true) }

// startsNow is in the event of a review that starts while checks still run.
const startsNow = "the review starts now, and its verdict waits for the checks"

// slowCI is a check, ci, that runs for d after each push, and then ends as
// result says for the nth commit pushed, counting from 1.
func slowCI(d time.Duration, result func(n int) string) func(string, time.Duration) []review.CheckRun {
	var commits []string
	return func(sha string, since time.Duration) []review.CheckRun {
		if !slices.Contains(commits, sha) {
			commits = append(commits, sha)
		}
		c := review.CheckRun{Name: "ci", Bucket: review.BucketPending, Link: "https://ci/1"}
		if since >= d {
			c.Bucket = result(slices.Index(commits, sha) + 1)
		}
		return []review.CheckRun{c}
	}
}

// failsOn is a result for slowCI: the check fails on the given commits and
// passes on the others.
func failsOn(commits ...int) func(int) string {
	return func(n int) string {
		if slices.Contains(commits, n) {
			return review.BucketFail
		}
		return review.BucketPass
	}
}

// reviewsTake makes every review take d, and records how long after the push
// of the commit it reads each one began. Call it after any other override.
func reviewsTake(w *world, d time.Duration) *[]time.Duration {
	began := &[]time.Duration{}
	next := w.agent.override
	w.agent.override = func(role, prompt string) (string, bool, bool) {
		if role == profile.Reviewer {
			w.repo.mu.Lock()
			at := w.repo.pushedAt[w.repo.remote[w.repo.branch]]
			w.repo.mu.Unlock()
			*began = append(*began, time.Since(at))
			time.Sleep(d)
		}
		if next == nil {
			return "", false, false
		}
		return next(role, prompt)
	}
	return began
}

// earlyStarts counts the events of a review that started while checks ran.
func earlyStarts(t *testing.T, d *run.Dir) int {
	t.Helper()
	n := 0
	for _, e := range eventsOf(t, d, KindChecks) {
		if strings.Contains(e.Text, startsNow) {
			n++
		}
	}
	return n
}

// With review_during_checks, a round's review starts while the checks run and
// is told not to wait for them, and its verdict comes once they finish.
// Without it, the review starts once they finish.
func TestAReviewStartsWhileTheChecksRun(t *testing.T) {
	const note = "This review started while the checks ran. Do not wait for one that still runs:\n" +
		"kingpin waits for every check before it decides the verdict, and gives the\n" +
		"author each one that failed. So that a check still runs, or fails, is no\n" +
		"finding by itself. A defect in the code that makes it fail is one.\n"
	for _, on := range []bool{true, false} {
		t.Run(fmt.Sprintf("review_during_checks %v", on), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				w.gh.checksFor = slowCI(10*time.Minute, failsOn())
				w.agent.findings = map[int][]review.Finding{1: {}}
				began := reviewsTake(w, 4*time.Minute)
				d := w.newRun(func(st *run.State) { st.Limits.ReviewDuringChecks = &on })
				st := mustLoop(t, w, d)
				if st.Status != run.Ended || !st.Ready || st.Round != 1 || st.EarlyReview {
					t.Fatalf("%s ready %v round %d early %v: %s", st.Status, st.Ready, st.Round, st.EarlyReview, st.Reason)
				}
				commit := short(st.Pushed)
				waiting, passed := "waiting for 1 pending check on "+commit+" (at most 30m0s)", "checks on "+commit+": 1 pass"
				starts, verdict := 10*time.Minute, 14*time.Minute
				events := []string{waiting, passed}
				line := "The checks on " + commit + ": 1 passing: ci.\n"
				if on {
					starts, verdict = 0, 10*time.Minute
					events = []string{"1 pending check on " + commit + ": " + startsNow, waiting, passed}
					line = "The checks on " + commit + ": still running: ci.\n" + note
				}
				if len(*began) != 1 || (*began)[0] < starts || (*began)[0] > starts+time.Minute {
					t.Errorf("the reviews began %v after the push, want one at %v", *began, starts)
				}
				if p := w.prompts[profile.Reviewer][0]; !strings.Contains(p, line) || strings.Contains(p, note) != on {
					t.Errorf("the reviewer's prompt lacks %q:\n%s", line, p)
				}
				var got []string
				for _, e := range eventsOf(t, d, KindChecks) {
					got = append(got, e.Text)
				}
				if !slices.Equal(got, events) {
					t.Errorf("the checks' events are %q, want %q", got, events)
				}
				at := eventsOf(t, d, KindVerdict)[0].Time.Sub(w.repo.pushedAt[st.Pushed])
				if at < verdict || at > verdict+time.Minute {
					t.Errorf("the verdict came %v after the push, want %v", at, verdict)
				}
			})
		})
	}
}

// A review that began only once --checks-wait had passed is not early: with a
// finding that blocks, its verdict does not wait for the checks again, and its
// prompt has nothing on them but that they run.
func TestAReviewAfterChecksWaitIsNotEarly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = slowCI(50*time.Minute, failsOn())
		began := reviewsTake(w, 5*time.Minute)
		d := w.newRun(func(st *run.State) { st.Limits.MaxRounds = 1 })
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || !strings.Contains(st.Reason, "round 1 is needs-work") {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		if len(*began) != 1 || (*began)[0] < 30*time.Minute {
			t.Errorf("the reviews began %v after the push, want one, after 30m", *began)
		}
		if at := eventsOf(t, d, KindVerdict)[0].Time.Sub(w.repo.pushedAt[st.Pushed]); at > 36*time.Minute {
			t.Errorf("the verdict came %v after the push: it waited for the checks", at)
		}
		if p := w.prompts[profile.Reviewer][0]; !strings.Contains(p, ": still running: ci.\n") || strings.Contains(p, "This review started") {
			t.Errorf("the reviewer's prompt on the checks:\n%s", p)
		}
	})
}

// The lead gets the review's findings and the check that failed in one fix,
// whether the check failed while the review ran or after it: the verdict waits
// for the checks though a finding blocks.
func TestOneFixGetsTheFindingsAndTheCheckThatFailedMeanwhile(t *testing.T) {
	for name, runs := range map[string]time.Duration{"during the review": 3 * time.Minute, "after the review": 8 * time.Minute} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				w.gh.checksFor = slowCI(runs, failsOn(1))
				began := reviewsTake(w, 5*time.Minute)
				d := w.newRun(earlyReviews)
				st := mustLoop(t, w, d)
				if st.Status != run.Ended || !st.Ready || st.Round != 2 || st.CheckFixSeq != 0 {
					t.Fatalf("%s ready %v round %d, %d check fixes: %s", st.Status, st.Ready, st.Round, st.CheckFixSeq, st.Reason)
				}
				if len(*began) != 2 || (*began)[0] > time.Minute || (*began)[1] > time.Minute {
					t.Errorf("the reviews began %v after their pushes, want two at once", *began)
				}
				if got := verdictText(t, d, "round 1: needs-work"); !strings.Contains(got, "1 finding blocking; checks: 1 fail (failing: ci)") {
					t.Errorf("round 1's verdict did not wait for the check: %q", got)
				}
				fix := leadPrompt(t, w, "## Step: fix the review's findings")
				for _, want := range []string{"- R1-F1 [med] ", "- ci (fail)"} {
					if !strings.Contains(fix, want) {
						t.Errorf("the fix prompt lacks %q:\n%s", want, fix)
					}
				}
			})
		})
	}
}

// A check that fails during a review that finds nothing to block goes to a
// check fix, and the next round reviews that fix.
func TestACheckThatFailsDuringACleanReview(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = slowCI(3*time.Minute, failsOn(1))
		w.agent.findings = map[int][]review.Finding{1: {}}
		began := reviewsTake(w, 5*time.Minute)
		d := w.newRun(earlyReviews)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 2 || st.CheckFixSeq != 1 || st.CheckFixes != 0 {
			t.Fatalf("%s ready %v round %d, %d check fixes, %d in a row: %s", st.Status, st.Ready, st.Round, st.CheckFixSeq, st.CheckFixes, st.Reason)
		}
		if len(*began) != 2 || earlyStarts(t, d) != 2 {
			t.Errorf("%d reviews, %d of them early, want 2 and 2", len(*began), earlyStarts(t, d))
		}
		if !anyCommentContains(w, "kingpin: check fix 1, after round 1's review") {
			t.Error("no comment says that the check fix came after round 1's review")
		}
	})
}

// A check that has failed already is fixed before any review, as without the
// setting: kingpin waits for the others, and the review of the fix is early.
func TestAFailedCheckHoldsTheEarlyReviewBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		ci := slowCI(10*time.Minute, failsOn())
		lint := slowCI(0, failsOn(1))
		w.gh.checksFor = func(sha string, since time.Duration) []review.CheckRun {
			l := lint(sha, since)[0]
			l.Name = "lint"
			return append(ci(sha, since), l)
		}
		w.agent.findings = map[int][]review.Finding{1: {}}
		began := reviewsTake(w, 5*time.Minute)
		start := time.Now()
		d := w.newRun(earlyReviews)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 1 || st.CheckFixSeq != 1 {
			t.Fatalf("%s ready %v round %d, %d check fixes: %s", st.Status, st.Ready, st.Round, st.CheckFixSeq, st.Reason)
		}
		if len(*began) != 1 || (*began)[0] > time.Minute || earlyStarts(t, d) != 1 {
			t.Errorf("the reviews began %v after their pushes, %d of them early, want one, early", *began, earlyStarts(t, d))
		}
		if !anyCommentContains(w, "kingpin: check fix 1, before round 1's review") {
			t.Error("no comment says that the check fix came before round 1's review")
		}
		// ci runs for 10 minutes on each of the two commits.
		if took := time.Since(start); took < 20*time.Minute {
			t.Errorf("the run took %v: the check fix did not wait for ci", took)
		}
	})
}

// The last round's review waits for the checks: one that fails is fixed
// within the round. After an early review it would stop the run, because no
// round is left to review its fix.
func TestTheLastRoundsReviewWaitsForTheChecks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = slowCI(3*time.Minute, failsOn(1))
		w.agent.findings = map[int][]review.Finding{1: {}}
		began := reviewsTake(w, 5*time.Minute)
		d := w.newRun(func(st *run.State) {
			earlyReviews(st)
			st.Limits.MaxRounds = 1
		})
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 1 || st.CheckFixSeq != 1 {
			t.Fatalf("%s ready %v round %d, %d check fixes: %s", st.Status, st.Ready, st.Round, st.CheckFixSeq, st.Reason)
		}
		if len(*began) != 1 || (*began)[0] < 3*time.Minute || earlyStarts(t, d) != 0 {
			t.Errorf("the reviews began %v after their pushes, %d of them early, want one, once ci passed", *began, earlyStarts(t, d))
		}
	})
}

// .kingpin.yaml's checks run in the worktree that the reviewer reads, so they
// finish before an early review, and one that fails goes to a check fix first.
func TestTheRepositorysChecksFinishBeforeAnEarlyReview(t *testing.T) {
	for _, fails := range []bool{false, true} {
		t.Run(fmt.Sprintf("one fails %v", fails), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				w.gh.checksFor = slowCI(10*time.Minute, failsOn())
				w.agent.findings = map[int][]review.Finding{1: {}}
				base, err := w.repo.Resolve(t.Context(), "origin/main")
				if err != nil {
					t.Fatal(err)
				}
				setBaseFile(w, base, "checks:\n  - name: test\n    run: make test\n")
				w.checkOutcome = func(_ context.Context, _ checkrun.Spec, head string) (checkrun.Outcome, error) {
					time.Sleep(2 * time.Minute)
					if fails && head == sha("feat: implement X") {
						return checkrun.Outcome{Exit: 2, Duration: 2 * time.Minute}, nil
					}
					return checkrun.Outcome{Duration: 2 * time.Minute}, nil
				}
				began := reviewsTake(w, 4*time.Minute)
				start := time.Now()
				d := w.newRun(earlyReviews)
				st := mustLoop(t, w, d)
				// ci runs for 10 minutes on each commit, and a check fix waits
				// for it, so that it gets every check that failed.
				fixes, least := 0, 10*time.Minute
				if fails {
					fixes, least = 1, 20*time.Minute
				}
				if st.Status != run.Ended || !st.Ready || st.Round != 1 || st.CheckFixSeq != fixes {
					t.Fatalf("%s ready %v round %d, %d check fixes: %s", st.Status, st.Ready, st.Round, st.CheckFixSeq, st.Reason)
				}
				if len(*began) != 1 || (*began)[0] < 2*time.Minute || (*began)[0] > 3*time.Minute {
					t.Errorf("the reviews began %v after their pushes, want one, as make test ended", *began)
				}
				if took := time.Since(start); took < least {
					t.Errorf("the run took %v, want at least %v", took, least)
				}
				if p := w.prompts[profile.Reviewer][0]; !strings.Contains(p, ": still running: ci; 1 passing: local/test.\n") {
					t.Errorf("the reviewer's prompt does not give both checks:\n%s", p)
				}
				if got := verdictText(t, d, "round 1: ready"); !strings.Contains(got, "checks: 2 pass") {
					t.Errorf("the verdict does not count both checks: %q", got)
				}
			})
		})
	}
}

// A check that fails on every commit stops the run at --max-check-fixes,
// whatever --max-rounds allows: an early review does not start the count of
// check fixes again, and a fix of its findings that has the failing check too
// counts as one.
func TestACheckThatKeepsFailingAfterEarlyReviews(t *testing.T) {
	finding := []review.Finding{{Severity: "med", Path: "a.go", Line: 3, What: "nil map write", Trigger: "empty input", Consequence: "panic"}}
	for _, c := range []struct {
		name     string
		findings map[int][]review.Finding
		rounds   int // --max-rounds
		reviews  int
		fixes    int // check fixes, of the two fixes in a row
	}{
		{"clean reviews", map[int][]review.Finding{1: {}, 2: {}, 3: {}}, 10, 3, 2},
		{"a finding in each", map[int][]review.Finding{1: finding, 2: finding, 3: finding}, 10, 3, 0},
		{"a finding, then clean", map[int][]review.Finding{1: finding, 2: {}, 3: {}}, 10, 3, 1},
		// The last round waits for the checks, and stops before its review.
		{"a finding in each, the third round the last", map[int][]review.Finding{1: finding, 2: finding}, 3, 2, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				w.gh.checksFor = slowCI(3*time.Minute, func(int) string { return review.BucketFail })
				w.agent.findings = c.findings
				began := reviewsTake(w, 5*time.Minute)
				d := w.newRun(func(st *run.State) {
					earlyReviews(st)
					st.Limits.MaxRounds = c.rounds
				})
				st := mustLoop(t, w, d)
				if want := "1 check still failing on " + short(st.Pushed) + " after 2 fixes in a row (--max-check-fixes 2)"; st.Status != run.Stopped || st.Reason != want {
					t.Fatalf("%s: %q, want %q", st.Status, st.Reason, want)
				}
				if len(*began) != c.reviews || st.Round != 3 || st.CheckFixSeq != c.fixes {
					t.Errorf("%d reviews in %d rounds, %d check fixes, want %d in 3 and %d", len(*began), st.Round, st.CheckFixSeq, c.reviews, c.fixes)
				}
			})
		})
	}
}

// Without the setting, a fix of findings is no check fix, though a check that
// outlasted --checks-wait failed during their review: the next check to fail
// has all of --max-check-fixes.
func TestAFixOfFindingsCountsOnlyWithReviewDuringChecks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		slow, fast := slowCI(32*time.Minute, failsOn(1)), slowCI(3*time.Minute, failsOn(2))
		first := ""
		w.gh.checksFor = func(sha string, since time.Duration) []review.CheckRun {
			if first == "" {
				first = sha
			}
			s, f := slow(sha, since), fast(sha, since)
			if sha == first {
				return s
			}
			return f
		}
		reviewsTake(w, 5*time.Minute)
		d := w.newRun(func(st *run.State) { st.Limits.MaxCheckFixes = 1 })
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 2 || st.CheckFixSeq != 1 {
			t.Fatalf("%s ready %v round %d, %d check fixes: %s", st.Status, st.Ready, st.Round, st.CheckFixSeq, st.Reason)
		}
		leadPrompt(t, w, "## Step: fix the review's findings", "- R1-F1 [med] ", "- ci (fail)")
	})
}

// A run that stopped on a check at --max-check-fixes, and resumes once
// somebody has made the check pass, starts the count again: after a reopen,
// the next check to fail has all its fixes.
func TestAResumeAfterTheCheckPassesEndsTheCount(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		passes := false
		w.gh.checksFor = slowCI(3*time.Minute, func(int) string {
			if passes {
				return review.BucketPass
			}
			return review.BucketFail
		})
		w.agent.findings = map[int][]review.Finding{1: {}, 2: {}}
		reviewsTake(w, 5*time.Minute)
		d := w.newRun(func(st *run.State) {
			earlyReviews(st)
			st.Limits.MaxCheckFixes = 1
		})
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || !strings.HasSuffix(st.Reason, "after 1 fix in a row (--max-check-fixes 1)") || st.CheckFixes != 1 {
			t.Fatalf("%s, %d fixes in a row: %s", st.Status, st.CheckFixes, st.Reason)
		}
		passes = true
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 2 || st.CheckFixes != 0 {
			t.Fatalf("%s ready %v round %d, %d fixes in a row: %s", st.Status, st.Ready, st.Round, st.CheckFixes, st.Reason)
		}
	})
}

// Checks that pass after an early review do start it again: the next check to
// fail has all of --max-check-fixes.
func TestPassingChecksAfterAnEarlyReviewEndTheCount(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = slowCI(3*time.Minute, failsOn(1, 3))
		w.agent.findings = map[int][]review.Finding{1: {}, 2: {
			{Severity: "med", Path: "a.go", Line: 3, What: "nil map write", Trigger: "empty input", Consequence: "panic"},
		}}
		reviewsTake(w, 5*time.Minute)
		d := w.newRun(func(st *run.State) {
			earlyReviews(st)
			st.Limits.MaxRounds, st.Limits.MaxCheckFixes = 10, 1
		})
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 4 || st.CheckFixSeq != 2 {
			t.Fatalf("%s ready %v round %d, %d check fixes: %s", st.Status, st.Ready, st.Round, st.CheckFixSeq, st.Reason)
		}
	})
}

// A check fix that pushes nothing after an early review stays in its round.
// The round has its review, so the checks step waits for the check's new run,
// and starts no review.
func TestARerunAfterAnEarlyReviewIsWaitedFor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		ci := actionsCheck(w, "ci", 11, 3*time.Minute, "fail", "pass")
		w.gh.checksFor = func(_ string, since time.Duration) []review.CheckRun { return []review.CheckRun{ci(since)} }
		rejectCheckFixes(w)
		began := reviewsTake(w, 5*time.Minute)
		d := checksRun(t, w)
		st := w.state(d)
		earlyReviews(st)
		if err := d.Save(st); err != nil {
			t.Fatal(err)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 1 || st.EarlyReview {
			t.Fatalf("%s ready %v round %d early %v: %s", st.Status, st.Ready, st.Round, st.EarlyReview, st.Reason)
		}
		if len(*began) != 1 || earlyStarts(t, d) != 1 {
			t.Errorf("%d reviews, %d starts of an early one, want 1 and 1", len(*began), earlyStarts(t, d))
		}
		if !anyCommentContains(w, "round 1's verdict is now ready-to-merge") {
			t.Error("no comment records the verdict changing to ready")
		}
	})
}

// A check that kingpin runs again before the review holds an early review back
// only until GitHub starts the new run: until then it shows the failed one.
func TestAnEarlyReviewWaitsForARerunToStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		ci := actionsCheck(w, "ci", 11, 0, "fail", "pass")
		w.gh.checksFor = func(_ string, since time.Duration) []review.CheckRun { return []review.CheckRun{ci(since)} }
		rejectCheckFixes(w)
		began := reviewsTake(w, 5*time.Minute)
		d := checksRun(t, w)
		st := w.state(d)
		earlyReviews(st)
		if err := d.Save(st); err != nil {
			t.Fatal(err)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 1 || st.Rerun != nil {
			t.Fatalf("%s ready %v round %d rerun %+v: %s", st.Status, st.Ready, st.Round, st.Rerun, st.Reason)
		}
		var got []string
		for _, e := range eventsOf(t, d, KindChecks) {
			got = append(got, e.Text)
		}
		started := slices.Index(got, "GitHub started the new run of ci")
		early := slices.Index(got, "1 pending check on "+short(st.Pushed)+": "+startsNow)
		if len(*began) != 1 || started < 0 || early < started {
			t.Errorf("%d reviews; the checks' events are %q, want the new run's start, then the review's", len(*began), got)
		}
	})
}

// A loop killed at any point of a run with early reviews resumes and finishes
// with nothing done twice: a check that fails after a review with a finding,
// where one fix gets both, and a check that fails after a clean review. The
// two fixes are all that --max-check-fixes allows, so one that is counted
// twice stops the run.
func TestKillAtEveryPointOfAnEarlyReview(t *testing.T) {
	setup := func(w *world) *run.Dir {
		w.gh.checksFor = slowCI(8*time.Minute, failsOn(1, 2))
		w.agent.findings = map[int][]review.Finding{1: {
			{Severity: "med", Path: "a.go", Line: 3, What: "nil map write", Trigger: "empty input", Consequence: "panic"},
		}, 2: {}}
		reviewsTake(w, 5*time.Minute)
		return w.newRun(func(st *run.State) {
			earlyReviews(st)
			st.Limits.MaxRounds = 5
		})
	}
	// A turn that a crash cut short is run again under the next number, which
	// a fix's comment has in its marker.
	turn := regexp.MustCompile(`-t\d+`)
	comments := func(w *world) string {
		m := map[string]int{}
		for k, n := range w.gh.markers() {
			m[turn.ReplaceAllString(k, "")] += n
		}
		return fmt.Sprint(m)
	}
	finished := func(st *run.State) bool {
		return st.Status == run.Ended && st.Ready && st.Round == 3 && st.CheckFixSeq == 1 && st.CheckFixes == 0 && !st.EarlyReview
	}
	// Every loop that reads round 1's verdict waits for ci first, so each turn
	// of the fix has the finding and the check. The turn's purpose names both,
	// in the event of a turn that was cut off too.
	oneFix := func(t *testing.T, d *run.Dir) {
		t.Helper()
		turns := 0
		for _, e := range eventsOf(t, d, KindTurn) {
			if !strings.HasPrefix(e.Text, "fix round 1's findings (") {
				continue
			}
			turns++
			if !strings.Contains(e.Text, " (R1-F1, ci), ") {
				t.Errorf("turn %d has the finding without the check that failed after the review: %q", e.Turn, e.Text)
			}
		}
		if turns == 0 {
			t.Error("no turn fixed round 1's findings")
		}
	}
	var baseline *world
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d := setup(w)
		if st := mustLoop(t, w, d); !finished(st) || earlyStarts(t, d) != 3 {
			t.Fatalf("baseline: %s ready %v round %d, %d check fixes, %d early reviews: %s", st.Status, st.Ready, st.Round, st.CheckFixSeq, earlyStarts(t, d), st.Reason)
		}
		leadPrompt(t, w, "## Step: fix the review's findings", "- R1-F1 [med] ", "- ci (fail)")
		oneFix(t, d)
		baseline = w
	})
	if t.Failed() {
		return
	}
	t.Logf("%d crash points: %s", len(baseline.points), strings.Join(baseline.points, " "))
	for k := 1; k <= len(baseline.points); k++ {
		t.Run(fmt.Sprintf("%02d-%s", k, baseline.points[k-1]), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				d := setup(w)
				w.crashAt = k
				crashed, err := w.loop(t.Context(), d)
				if crashed == "" {
					t.Fatalf("no crash at point %d (err %v)", k, err)
				}
				w.crashAt = 0
				if st := mustLoop(t, w, d); !finished(st) {
					t.Fatalf("after a crash at %s: %s ready %v round %d, %d check fixes, %d in a row, early %v: %s",
						crashed, st.Status, st.Ready, st.Round, st.CheckFixSeq, st.CheckFixes, st.EarlyReview, st.Reason)
				}
				oneFix(t, d)
				if got, want := comments(w), comments(baseline); got != want {
					t.Errorf("after a crash at %s: comments %s, baseline %s", crashed, got, want)
				}
				if w.gh.creates != 1 || fmt.Sprint(w.completed) != fmt.Sprint(baseline.completed) {
					t.Errorf("after a crash at %s: %d PRs, finished turns %v, baseline %v", crashed, w.gh.creates, w.completed, baseline.completed)
				}
				if got, want := w.repo.shas(), baseline.repo.shas(); !slices.Equal(got, want) {
					t.Errorf("after a crash at %s: commits %v, baseline %v", crashed, got, want)
				}
			})
		})
	}
}
