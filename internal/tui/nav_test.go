package tui

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/pinpredict/kingpin/internal/flow"
	"github.com/pinpredict/kingpin/internal/harness"
	"github.com/pinpredict/kingpin/internal/profile"
)

// navText is the list as plain text, without the blank lines under it.
func navText(a *App) []string {
	lines := strings.Split(ansi.Strip(a.nav.view(true)), "\n")
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// The list shows the run's parts with how far into the run each began, and
// each turn with what it ended on and how long it took. Every line is the
// pane's width.
func TestListShowsTheRun(t *testing.T) {
	a := newFixture(t).shipRun().app(true, 120, 40)
	want := []string{
		"▾ All                        24:55",
		"  Setup                      00:00",
		"▾ Clarify                    00:03",
		"   1 lead     ready          5m03s",
		"▾ Implement                  05:09",
		"   2 lead     delegate       1m03s",
		"   3 sidekick brief 1        7m03s",
		"   4 lead     done           2m03s",
		"  Publish PR #9              15:26",
		"▾ Round 1                    15:29",
		"    checks: 3 pass                ",
		"   5 reviewer reviewed       4m03s",
		"    verdict: needs-work           ",
		"   6 lead     fixed          3m03s",
		"    pushed abc1234567..def4567890 ",
		"▾ Round 2                    22:46",
		"    checks: 3 pass                ",
		"   7 reviewer reviewed       2m03s",
		"    verdict: ready-to-merge       ",
	}
	if got := navText(a); !slices.Equal(got, want) {
		t.Fatalf("list:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	for i, l := range strings.Split(a.nav.view(true), "\n") {
		if w := ansi.StringWidth(l); w != a.nav.width {
			t.Errorf("line %d is %d cells wide, want %d", i, w, a.nav.width)
		}
	}
}

// A running turn's time counts up to now.
func TestListTimesARunningTurnToNow(t *testing.T) {
	f := newFixture(t).running()
	a := f.app(true, 120, 40)
	a.now = func() time.Time { return f.at.Add(2 * time.Minute) }
	if got := navText(a); !slices.Contains(got, "   1 lead     running        2m01s") {
		t.Errorf("list:\n%s", strings.Join(got, "\n"))
	}
}

// [ and ] go from turn to turn, from wherever the cursor is, and the log
// shows the turn's events.
func TestBracketsMoveBetweenTurns(t *testing.T) {
	a := newFixture(t).shipRun().app(true, 120, 40)
	steps := []struct {
		key  string
		want string
	}{
		{"]", "t1"}, {"]", "t2"}, {"]", "t3"}, {"[", "t2"}, {"]", "t3"},
		{"]", "t4"}, {"]", "t5"}, {"]", "t6"}, {"]", "t7"}, {"]", "t7"},
	}
	for i, s := range steps {
		press(a, s.key)
		if got := a.nav.item().id; got != s.want {
			t.Fatalf("step %d, %s: on %s, want %s", i, s.key, got, s.want)
		}
	}
	// From a group, ] goes to the first turn in or after it.
	press(a, "esc", ":")
	typeIn(a, "round 1")
	press(a, "enter", "]")
	if got := a.nav.item().id; got != "t5" {
		t.Errorf("] from round 1: on %s, want t5", got)
	}
	press(a, ":")
	typeIn(a, "publish")
	press(a, "enter", "[")
	if got := a.nav.item().id; got != "t4" {
		t.Errorf("[ from publish: on %s, want t4", got)
	}
	// The log shows what the cursor is on.
	if got, want := logTexts(a), []string{
		"turn Implement: do the work", "text Verified the sidekick's work.", "tool_call bash: go test ./...",
		"turn_end finished", "status done",
	}; !slices.Equal(got, want) {
		t.Errorf("log on turn 4:\n%q\nwant\n%q", got, want)
	}
}

// A collapsed group hides its rows; selecting a row in it opens it again.
func TestGroupsCollapse(t *testing.T) {
	a := newFixture(t).shipRun().app(true, 120, 40)
	all := len(a.nav.items)
	press(a, ":")
	typeIn(a, "round 1")
	press(a, "enter", "h")
	if got := len(a.nav.items); got != all-5 {
		t.Errorf("round 1 collapsed: %d items, want %d", got, all-5)
	}
	if got := navText(a)[9]; got != "▸ Round 1                    15:29" {
		t.Errorf("collapsed line: %q", got)
	}
	press(a, "l")
	if got := len(a.nav.items); got != all {
		t.Errorf("round 1 opened: %d items, want %d", got, all)
	}
	press(a, "space")
	press(a, ":")
	typeIn(a, "turn 6")
	press(a, "enter")
	if got := a.nav.item().id; got != "t6" || len(a.nav.items) != all {
		t.Errorf(":turn 6 in a collapsed round: on %s with %d items, want t6 with %d", got, len(a.nav.items), all)
	}
	// h on a turn goes to its group.
	press(a, "h")
	if got := a.nav.item().id; got != "g:round-1" {
		t.Errorf("h on turn 6: on %s, want g:round-1", got)
	}
}

// The cursor stays on what it is on while the run goes on, and the log
// grows only with what the selection holds.
func TestListKeepsItsPlaceAsTheRunGoesOn(t *testing.T) {
	f := newFixture(t).running()
	a := f.app(true, 120, 40)
	press(a, "]")
	if got := a.nav.item().id; got != "t1" {
		t.Fatalf("on %s, want t1", got)
	}
	f.log(harness.Event{Kind: flow.KindTurnEnd, Turn: 1, Role: profile.Lead, Text: "finished"})
	f.log(harness.Event{Kind: flow.KindStatus, Turn: 1, Role: profile.Lead, Text: "delegate"})
	f.in(flow.StepImplement, 0)
	f.log(harness.Event{Kind: flow.KindTurn, Turn: 2, Role: profile.Sidekick, Text: "brief 1 from the lead"})
	a.Update(changedMsg{})
	if got := a.nav.item().id; got != "t1" {
		t.Errorf("after the run went on: on %s, want t1", got)
	}
	if got := logTexts(a); len(got) != 4 || got[3] != "status delegate" {
		t.Errorf("log on turn 1: %q", got)
	}
}
