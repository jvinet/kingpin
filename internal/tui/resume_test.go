package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

// When the loop stops at --max-rounds, the view says which --max-rounds goes
// on: with the one the run has, a resume reads the same review and stops
// again. The way on comes before the reason, which is longer than a screen
// is wide.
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
