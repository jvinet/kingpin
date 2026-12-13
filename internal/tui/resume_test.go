package tui

import (
	"testing"
)

// When the loop stops at --max-rounds, the view says which --max-rounds goes
// on: with the one the run has, a resume reads the same review and stops
// again.
func TestTheStopNamesTheRoundsThatGoOn(t *testing.T) {
	a := newFixture(t).stoppedAtTheLimit().app(true, 120, 40)
	a.Update(loopDoneMsg{})
	want := "The run stopped: round 1 is needs-work, and --max-rounds is 1: no fix starts that no review would check. " +
		"kingpin resume --max-rounds 2 goes on with it. :q quits."
	if a.flash != want {
		t.Errorf("the flash is\n%q\nwant\n%q", a.flash, want)
	}
}
