package tui

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/jvinet/kingpin/internal/run"
)

// When the loop stops at --max-rounds, the view says which --max-rounds goes
// on: with the one the run has, a resume reads the same review and stops
// again. A view that runs no new loop names kingpin resume. The way on comes
// before the reason, which is longer than a screen is wide.
func TestTheStopNamesTheRoundsThatGoOn(t *testing.T) {
	a := newFixture(t).stoppedAtTheLimit().app(true, 120, 40)
	a.Update(loopDoneMsg{})
	want := "The run stopped. kingpin resume --max-rounds 2 goes on with it, and :q quits. " +
		"Why: round 1 is needs-work, and --max-rounds is 1: no fix starts that no review would check."
	if a.flash != want {
		t.Errorf("the flash is\n%q\nwant\n%q", a.flash, want)
	}
	shows(t, a, "kingpin resume --max-rounds 2 goes on with it")
}

// shows checks that the screen shows text, at its size and at 80 columns.
func shows(t *testing.T, a *App, text string) {
	t.Helper()
	for _, w := range []int{a.width, 80} {
		a.Update(tea.WindowSizeMsg{Width: w, Height: 40})
		if !slices.ContainsFunc(screen(a), func(row string) bool { return strings.Contains(row, text) }) {
			t.Errorf("at %d columns, the screen does not show %q:\n%s", w, text, strings.Join(screen(a), "\n"))
		}
	}
	a.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
}

// A loop that fails leaves the run for kingpin resume, which the view names
// before the error, however long the error is.
func TestTheFailedLoopNamesTheWayOn(t *testing.T) {
	f := newFixture(t).stoppedAtTheLimit()
	f.st.ResumeRounds = 0
	f.save()
	a := f.app(true, 120, 40)
	err := errors.New("saving run.json: open /home/someone/.local/state/kingpin/runs/repo-123-fix-the-feed-20261213-114519/run.json.tmp: no space left on device")
	a.Update(loopDoneMsg{err: err})
	if want := "The loop failed. kingpin resume goes on with the run, and :q quits. The error: " + err.Error() + "."; a.flash != want {
		t.Errorf("the flash is\n%q\nwant\n%q", a.flash, want)
	}
	shows(t, a, "kingpin resume goes on with the run")
}

// resumeApp is the foreground view of the fixture's run, before its loop has
// returned. Its Resume records each call, and answers with err.
func resumeApp(t *testing.T, f *fixture, err error) (*App, *[]int) {
	t.Helper()
	var calls []int
	a := New(Options{Dir: f.dir, Foreground: true, Resume: func(maxRounds int) (string, error) {
		calls = append(calls, maxRounds)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Resumed the run, at --max-rounds %d.", maxRounds), nil
	}})
	a.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	return a, &calls
}

// resume types :resume with its words, and returns the command the view
// answers with, which asks for the new loop.
func resume(a *App, words string) tea.Cmd {
	press(a, ":")
	typeIn(a, strings.TrimSpace("resume "+words))
	return update(a, keyMsg("enter"))
}

// :resume waits for the loop to return, and then goes on with a run that
// stopped at --max-rounds: with no number, at one more round; with a number,
// at that many, but never at fewer than the stop needs.
func TestResumeGoesOnPastTheRoundLimit(t *testing.T) {
	a, calls := resumeApp(t, newFixture(t).stoppedAtTheLimit(), nil)
	if msg := colon(a, "resume"); !strings.Contains(msg, "the loop is running the run") {
		t.Errorf(":resume while the loop runs: %q", msg)
	}
	a.Update(loopDoneMsg{})
	want := "The run stopped. :resume 2 goes on with it, and :q quits. " +
		"Why: round 1 is needs-work, and --max-rounds is 1: no fix starts that no review would check."
	if a.flash != want {
		t.Errorf("the flash when the loop returns is\n%q\nwant\n%q", a.flash, want)
	}
	shows(t, a, ":resume 2 goes on with it")
	if s := a.suggestCommands(""); !slices.Contains(s, "resume 2") {
		t.Errorf("the commands offered: %v", s)
	}
	for words, want := range map[string]string{
		"1":   "round 1's review stopped the run at --max-rounds 1: :resume 2 or more goes on",
		"x":   `:resume takes the run's new --max-rounds, a number above 0, not "x"`,
		"0":   `:resume takes the run's new --max-rounds, a number above 0, not "0"`,
		"2 3": ":resume takes one number: the run's new --max-rounds",
	} {
		if msg := colon(a, "resume "+words); msg != want {
			t.Errorf(":resume %s: %q, want %q", words, msg, want)
		}
	}
	if msg := colon(a, "fix"); msg != "run K7QX has not ended, so there is nothing to reopen: :resume 2 goes on with it" {
		t.Errorf(":fix on the stopped run: %q", msg)
	}
	if len(*calls) != 0 || !a.loopDone {
		t.Fatalf("a refused command called Resume %v, or started a loop (loop done %v)", *calls, a.loopDone)
	}
	drain(a, resume(a, ""))
	if !slices.Equal(*calls, []int{2}) || a.loopDone || a.flash != "Resumed the run, at --max-rounds 2." {
		t.Errorf(":resume: calls %v, loop done %v, flash %q", *calls, a.loopDone, a.flash)
	}
	if msg := colon(a, "resume"); !strings.Contains(msg, "the loop is running the run") {
		t.Errorf(":resume while the new loop runs: %q", msg)
	}
	// The new loop returns like the first, and a number above the need is
	// the new limit.
	a.Update(loopDoneMsg{})
	drain(a, resume(a, "5"))
	if !slices.Equal(*calls, []int{2, 5}) {
		t.Errorf(":resume 5: calls %v", *calls)
	}
}

// A run that stopped for another reason keeps its limit, unless a number
// gives a new one. A loop that failed is resumed too.
func TestResumeOfAnotherStop(t *testing.T) {
	f := newFixture(t).stoppedAtTheLimit()
	f.st.Reason, f.st.ResumeRounds = "the lead's fix made no commit, so nothing was pushed (1 item rejected); a person settles it", 0
	f.save()
	a, calls := resumeApp(t, f, nil)
	a.Update(loopDoneMsg{})
	if want := "The run stopped. :resume goes on with it, and :q quits. " +
		"Why: the lead's fix made no commit, so nothing was pushed (1 item rejected); a person settles it."; a.flash != want {
		t.Errorf("the flash when the loop returns is\n%q\nwant\n%q", a.flash, want)
	}
	drain(a, resume(a, ""))
	a.Update(loopDoneMsg{err: errors.New("saving run.json: no space left on device")})
	if want := "The loop failed. :resume goes on with the run, and :q quits. " +
		"The error: saving run.json: no space left on device."; a.flash != want {
		t.Errorf("the flash when the loop fails is\n%q\nwant\n%q", a.flash, want)
	}
	drain(a, resume(a, "4"))
	if !slices.Equal(*calls, []int{0, 4}) {
		t.Errorf("calls %v, want [0 4]", *calls)
	}
}

// A loop that stops at once can return before the view hears that it
// started. Its return stands: the view does not wait for another, and keeps
// what the stop said.
func TestAResumedLoopThatReturnsFirst(t *testing.T) {
	f := newFixture(t).stoppedAtTheLimit()
	a, calls := resumeApp(t, f, nil)
	a.Update(loopDoneMsg{})
	cmd := resume(a, "")
	// The new loop stops at once, for its own reason, and returns.
	f.st.Reason, f.st.ResumeRounds = "the worktree's HEAD 1234567890 is not the pushed abcdef1234", 0
	f.save()
	a.Update(loopDoneMsg{})
	stopped := a.flash
	if want := "The run stopped. :resume goes on with it, and :q quits. " +
		"Why: the worktree's HEAD 1234567890 is not the pushed abcdef1234."; stopped != want {
		t.Fatalf("the flash when the new loop returns is\n%q\nwant\n%q", stopped, want)
	}
	drain(a, cmd)
	if !slices.Equal(*calls, []int{2}) || !a.loopDone || a.flash != stopped {
		t.Errorf("after the answer: calls %v, loop done %v, flash %q", *calls, a.loopDone, a.flash)
	}
	drain(a, resume(a, ""))
	if !slices.Equal(*calls, []int{2, 0}) {
		t.Errorf("a resume after it: calls %v", *calls)
	}
}

// A resume that starts no loop leaves the view on the run as it was, and
// says why; a person who left meanwhile is let go.
func TestAResumeThatFailsSaysWhy(t *testing.T) {
	a, calls := resumeApp(t, newFixture(t).stoppedAtTheLimit(), errors.New("the view is closing"))
	a.Update(loopDoneMsg{})
	drain(a, resume(a, ""))
	if len(*calls) != 1 || !a.loopDone || a.flash != "resume: the view is closing" {
		t.Errorf("calls %v, loop done %v, flash %q", *calls, a.loopDone, a.flash)
	}
	if a.detail != nil {
		t.Errorf("a refused resume opened a detail: %+v", a.detail)
	}
	a.Update(loopStartedMsg{cmd: "resume", err: errors.New("x")})
	if a.detail != nil || a.flash != "resume: x" {
		t.Errorf("a refused resume: detail %+v, flash %q; want no detail and resume: x", a.detail, a.flash)
	}
	cmd := resume(a, "")
	colon(a, "q")
	if !a.leaving {
		t.Fatal(":q while the resume starts does not leave")
	}
	quit := update(a, cmd())
	if quit == nil {
		t.Fatal("the view stays open after a failed resume, though the person left")
	}
	if _, ok := quit().(tea.QuitMsg); !ok {
		t.Errorf("the failed resume answers %T, want a quit", quit())
	}
}

// :resume goes on only with a run that has not ended, and a view that runs
// no loop gives the command that does, or names the loop that runs it.
func TestResumeRefuses(t *testing.T) {
	f := newFixture(t).shipRun()
	a, calls := resumeApp(t, f, nil)
	a.Update(loopDoneMsg{})
	if msg := colon(a, "resume"); msg != "run K7QX has ended ready to merge: :fix reopens it, for its lead to fix findings of its last review, do what you ask, or merge main in" {
		t.Errorf("a ready run: %q", msg)
	}
	f.st.Ready, f.st.Reason = false, "canceled by a person"
	f.save()
	a.loadState()
	if msg := colon(a, "resume"); msg != "run K7QX has ended (canceled by a person), so nothing goes on with it" {
		t.Errorf("a canceled run: %q", msg)
	}
	if s := a.suggestCommands(""); slices.ContainsFunc(s, func(c string) bool { return strings.HasPrefix(c, "resume") }) {
		t.Errorf("an ended run offers %v", s)
	}
	if len(*calls) != 0 {
		t.Errorf("Resume called with %v", *calls)
	}

	f = newFixture(t).stoppedAtTheLimit()
	a = f.app(false, 120, 40)
	if s := a.suggestCommands(""); !slices.Contains(s, "resume 2") {
		t.Errorf("watching, the commands offered: %v", s)
	}
	for words, want := range map[string]string{
		"":  "a resume needs a loop to run it: kingpin resume --run K7QX --max-rounds 2",
		"4": "a resume needs a loop to run it: kingpin resume --run K7QX --max-rounds 4",
	} {
		if msg := colon(a, strings.TrimSpace("resume "+words)); msg != want {
			t.Errorf("watching, :resume %s: %q, want %q", words, msg, want)
		}
	}
	lock, err := f.dir.Lock()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	a.loadState()
	if msg, want := colon(a, "resume"), fmt.Sprintf("a loop runs the run (pid %d)", os.Getpid()); msg != want {
		t.Errorf("watching a run that a loop runs: %q, want %q", msg, want)
	}
	if len(f.inbox()) != 0 || a.state.Status != run.Stopped {
		t.Errorf("watching: inbox %v, run %s", f.inbox(), a.state.Status)
	}
}
