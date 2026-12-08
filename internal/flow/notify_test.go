package flow

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/pinpredict/kingpin/internal/notify"
	"github.com/pinpredict/kingpin/internal/profile"
	"github.com/pinpredict/kingpin/internal/review"
	"github.com/pinpredict/kingpin/internal/run"
	"github.com/pinpredict/kingpin/internal/status"
)

var running = notify.Notice{Event: notify.Running}

func wantNotices(t *testing.T, w *world, want ...notify.Notice) {
	t.Helper()
	if got := w.noticed(); !slices.Equal(got, want) {
		t.Fatalf("notices:\n got %+v\nwant %+v", got, want)
	}
}

func ended(st *run.State) notify.Notice {
	return notify.Notice{Event: notify.Ended, Reason: st.Reason, Ready: st.Ready}
}

// A run says it works once, however many turns, pushes and waits for checks
// it takes, and then that it ended.
func TestNoticesOfARunToReady(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		d := w.newRun(nil)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		wantNotices(t, w, running, notify.Notice{Event: notify.Ended, Reason: st.Reason, Ready: true})
	})
}

// Questions are news, with how many wait; the answers make the run work again.
func TestNoticesWhileQuestionsWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.question = status.Expensive
		d := w.newRun(nil)
		done := make(chan *run.State)
		go func() { done <- mustLoop(t, w, d) }()
		synctest.Wait()
		wantNotices(t, w, running, notify.Notice{Event: notify.Questions, Questions: 1})
		st := w.state(d)
		if err := d.Post(run.Message{Kind: run.MsgAnswers, Questions: st.Waiting.N, Answers: []run.Answer{{Default: true}}}); err != nil {
			t.Fatal(err)
		}
		st = <-done
		wantNotices(t, w, running, ended(st))
	})
}

// A loop that exits says the run stopped. A loop that resumes a run waiting
// on questions says so first, never that the run works.
func TestAResumedLoopNoticesTheQuestions(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.question = status.Expensive
		d := w.newRun(nil)
		ctx, cancel := context.WithCancel(context.Background())
		exited := make(chan error)
		go func() { _, err := w.loop(ctx, d); exited <- err }()
		synctest.Wait()
		cancel()
		if err := <-exited; !errors.Is(err, context.Canceled) {
			t.Fatalf("the loop returned %v", err)
		}
		wantNotices(t, w, running, notify.Notice{Event: notify.Questions, Questions: 1},
			notify.Notice{Event: notify.Stopped, Reason: "the loop exited before the run finished; kingpin resume goes on"})

		done := make(chan *run.State)
		go func() { done <- mustLoop(t, w, d) }()
		synctest.Wait()
		wantNotices(t, w, notify.Notice{Event: notify.Questions, Questions: 1})
		st := w.state(d)
		if err := d.Post(run.Message{Kind: run.MsgAnswers, Questions: st.Waiting.N, Answers: []run.Answer{{Default: true}}}); err != nil {
			t.Fatal(err)
		}
		st = <-done
		wantNotices(t, w, running, ended(st))
	})
}

// A loop that starts at a step with no turn, the wait for checks here, says
// the run works while it waits.
func TestALoopWaitingOnChecksNoticesRunning(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = func(string, time.Duration) []review.CheckRun {
			return []review.CheckRun{{Name: "slow", Bucket: review.BucketPending}}
		}
		w.agent.findings = map[int][]review.Finding{1: nil}
		d := w.newRun(nil)
		if st := mustLoop(t, w, d); st.Status != run.Stopped {
			t.Fatalf("%s at %s: %s", st.Status, st.Step, st.Reason)
		}
		w.noticed()
		turns := len(w.prompts[profile.Lead]) + len(w.prompts[profile.Reviewer])
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || !strings.Contains(st.Reason, "still pending") {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		if n := len(w.prompts[profile.Lead]) + len(w.prompts[profile.Reviewer]); n != turns {
			t.Fatalf("the resumed loop ran %d turns", n-turns)
		}
		wantNotices(t, w, running, notify.Notice{Event: notify.Stopped, Reason: st.Reason})
	})
}

// A stopped turn waits on a person, and says whose it was.
func TestNoticesOfAPause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		first := true
		w.agent.override = func(role, _ string) (string, bool, bool) {
			if role == profile.Lead && first {
				first = false
				return "", true, true
			}
			return "", false, false
		}
		d := w.newRun(nil)
		done := make(chan *run.State)
		go func() { done <- mustLoop(t, w, d) }()
		synctest.Wait()
		if err := d.Post(run.Message{Kind: run.MsgInterrupt}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Second)
		synctest.Wait()
		wantNotices(t, w, running, notify.Notice{Event: notify.Paused, Role: profile.Lead})
		if err := d.Post(run.Message{Kind: run.MsgContinue}); err != nil {
			t.Fatal(err)
		}
		st := <-done
		wantNotices(t, w, running, ended(st))
	})
}

// A takeover gives the terminal to the harness's own interface, which tells
// the terminal's plugin about itself. The turn after it says running again,
// though running was the last notice before it.
func TestATakeoverDuringATurnNoticesRunningAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		first := true
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			if role == profile.Lead && first && strings.Contains(prompt, "Step: Implement") {
				first = false
				return "", true, true
			}
			return "", false, false
		}
		d := w.newRun(nil)
		done := make(chan *run.State)
		go func() { done <- mustLoop(t, w, d) }()
		synctest.Wait()
		wantNotices(t, w, running)
		if err := d.Post(run.Message{Kind: run.MsgTakeover, To: profile.Lead}); err != nil {
			t.Fatal(err)
		}
		st := <-done
		if st.Status != run.Ended || w.takeovers != 1 {
			t.Fatalf("%s: %s, %d takeovers", st.Status, st.Reason, w.takeovers)
		}
		wantNotices(t, w, running, ended(st))
	})
}

// A run that stops says why, in the reason's first line; a canceled run
// ended, not ready.
func TestNoticesOfAStopAndACancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		d := w.newRun(func(st *run.State) { st.Limits.MaxRounds = 1 })
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		wantNotices(t, w, running, notify.Notice{Event: notify.Stopped, Reason: st.Reason})

		if err := d.Post(run.Message{Kind: run.MsgCancel}); err != nil {
			t.Fatal(err)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || st.Ready {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		wantNotices(t, w, running, notify.Notice{Event: notify.Ended, Reason: "canceled by a person"})
	})
}

// A failure of the notify command is a warning in the run, and the run goes
// on.
func TestAFailedNoticeIsAWarning(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.notifyErr = errors.New("pigeon running: exit status 1")
		d := w.newRun(nil)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		var warnings []string
		for _, e := range w.events {
			if e.Kind == KindWarning && strings.Contains(e.Text, "notify") {
				warnings = append(warnings, e.Text)
			}
		}
		want := "the notify command failed: pigeon running: exit status 1 (the run goes on, and kingpin reports no later failure of it)"
		if len(warnings) != 1 || warnings[0] != want {
			t.Fatalf("warnings %q", warnings)
		}
		if got := w.noticed(); len(got) != 2 {
			t.Errorf("notices after the failure: %+v", got)
		}
	})
}

// A loop with no notify command runs as before.
func TestNoNotifyCommand(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		deps := w.deps()
		deps.Notify = nil
		l, err := New(w.newRun(nil), deps)
		if err != nil {
			t.Fatal(err)
		}
		if err := l.Run(t.Context()); err != nil {
			t.Fatal(err)
		}
		if st := l.State(); st.Status != run.Ended {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		for _, e := range w.events {
			if e.Kind == KindWarning {
				t.Errorf("warning: %s", e.Text)
			}
		}
	})
}
