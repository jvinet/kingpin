package tui

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/pinpredict/kingpin/internal/harness"
	"github.com/pinpredict/kingpin/internal/profile"
)

// says logs n lines the lead says in turn 1: "<what> 0", "<what> 1", ….
func (f *fixture) says(what string, n int) *fixture {
	for i := range n {
		f.log(harness.Event{Kind: harness.KindText, Turn: 1, Role: profile.Lead, Text: fmt.Sprintf("%s %d", what, i)})
	}
	return f
}

// The log follows the run while its cursor is on the last row, and holds
// still once a person moves it up.
func TestLogFollowsTheRun(t *testing.T) {
	f := newFixture(t).running().says("old", 40)
	a := f.app(true, 120, 40)
	press(a, "tab")
	last := func() string { return a.tl.events[a.log.current()].Text }
	if got := last(); got != "old 39" {
		t.Fatalf("cursor on %q, want the last row", got)
	}
	f.says("new", 1)
	a.Update(changedMsg{})
	if got := last(); got != "new 0" {
		t.Errorf("following: cursor on %q, want the new last row", got)
	}
	if pane := ansi.Strip(a.log.view(true)); !strings.Contains(pane, "new 0") {
		t.Errorf("the new row is not on the screen:\n%s", pane)
	}
	press(a, "k", "k")
	f.says("later", 3)
	a.Update(changedMsg{})
	if got := last(); got != "old 38" {
		t.Errorf("scrolled up: cursor on %q, want it to stay on old 38", got)
	}
	press(a, "G")
	if got := last(); got != "later 2" {
		t.Errorf("G: cursor on %q, want the last row", got)
	}
}

// The filter keeps the rows whose time, role, kind or text match it, and esc
// clears it.
func TestLogFilter(t *testing.T) {
	a := newFixture(t).shipRun().app(true, 120, 40)
	press(a, "/")
	typeIn(a, "go test")
	press(a, "enter")
	got := logTexts(a)
	if len(got) != 7 {
		t.Errorf("filtered to %d rows, want the 7 tool calls: %q", len(got), got)
	}
	for _, l := range got {
		if !strings.HasPrefix(l, "tool_call bash: go test") {
			t.Errorf("filtered row %q", l)
		}
	}
	if title := ansi.Strip(a.logTitle()); title != "events[7] </go test>" {
		t.Errorf("title %q", title)
	}
	press(a, "esc")
	if n := len(a.log.rows); n <= 7 || a.log.expr != "" {
		t.Errorf("after esc: %d rows, filter %q", n, a.log.expr)
	}
	// A role is a field too.
	press(a, "/")
	typeIn(a, "sidekick")
	press(a, "enter")
	for _, i := range a.log.rows {
		if e := a.tl.events[i]; e.Role != profile.Sidekick && !strings.Contains(e.Text, "sidekick") {
			t.Errorf("filtered on sidekick: %s %s %q", e.Role, e.Kind, e.Text)
		}
	}
}

// A worker's text never reaches the terminal as control sequences: an
// escape shows as its picture.
func TestWorkerTextCannotStyleTheScreen(t *testing.T) {
	f := newFixture(t).running()
	f.log(harness.Event{Kind: harness.KindText, Turn: 1, Role: profile.Lead, Text: "clear \x1b[2J\x1b]0;owned\x07 tab\there"})
	f.log(harness.Event{Kind: harness.KindToolCall, Turn: 1, Role: profile.Lead, Tool: "bash\x1b[31m", Text: "echo \u009b31m"})
	a := f.app(true, 120, 40)
	for _, open := range []func(){
		func() {},
		func() { press(a, "tab", "k", "enter") }, // the event's whole text
	} {
		open()
		v := a.View().Content
		// U+009B is CSI, in a terminal that reads C1 controls.
		for _, bad := range []string{"\x1b[2J", "\x1b]0;", "\x07", "bash\x1b[31m", "\u009b", "\t"} {
			if strings.Contains(v, bad) {
				t.Errorf("the screen carries %q", bad)
			}
		}
		if !strings.Contains(ansi.Strip(v), "clear ␛[2J␛]0;owned␇ tab here") {
			t.Errorf("the text does not show, made safe:\n%s", ansi.Strip(v))
		}
	}
	// The tool call's name and text, in the log and whole.
	for _, open := range []func(){
		func() { press(a, "esc", "G") },
		func() { press(a, "enter") },
	} {
		open()
		v := a.View().Content
		if strings.Contains(v, "bash\x1b[31m") || strings.Contains(v, "\u009b") {
			t.Error("the screen carries the tool call's escapes")
		}
		for _, want := range []string{"bash␛[31m", "echo �31m"} {
			if !strings.Contains(ansi.Strip(v), want) {
				t.Errorf("%q does not show, made safe:\n%s", want, ansi.Strip(v))
			}
		}
	}
}

// Wrapped, a row shows its whole text under its head; unwrapped, it is cut
// at the pane's edge. Either way every line is the pane's width.
func TestLogWraps(t *testing.T) {
	f := newFixture(t).running()
	long := strings.Repeat("word ", 60)
	f.log(harness.Event{Kind: harness.KindText, Turn: 1, Role: profile.Lead, Text: long})
	a := f.app(true, 120, 40)
	lines := func() []string {
		var out []string
		for _, l := range strings.Split(a.log.view(false), "\n") {
			if w := ansi.StringWidth(l); w != a.log.width {
				t.Errorf("a line is %d cells wide, want %d: %q", w, a.log.width, ansi.Strip(l))
			}
			out = append(out, ansi.Strip(l))
		}
		return out
	}
	cut := lines()
	if n := strings.Count(strings.Join(cut, "\n"), "word"); n >= 60 {
		t.Errorf("unwrapped, %d words show", n)
	}
	press(a, "w")
	wrapped := lines()
	if n := strings.Count(strings.Join(wrapped, "\n"), "word"); n != 60 {
		t.Errorf("wrapped, %d of 60 words show", n)
	}
	// The continuation lines sit under the message column.
	i := slices.IndexFunc(wrapped, func(l string) bool { return strings.Contains(l, "says") && strings.Contains(l, "word") })
	if i < 0 || !strings.HasPrefix(wrapped[i+1], strings.Repeat(" ", headWidth)+"word") {
		t.Errorf("continuation line: %q", wrapped[min(i+1, len(wrapped)-1)])
	}
}

// Questions always show whole, one line each, wrapped or not.
func TestQuestionsShowWhole(t *testing.T) {
	a := newFixture(t).asking().app(true, 120, 40)
	text := strings.Join(screen(a), "\n")
	for _, want := range []string{
		"1. Keep the old API?", "Options: keep it | drop it", "Recommendation: keep it",
		"(a wrong guess is cheap to undo)", "2. Which error code?", "Recommendation: 401",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the screen lacks %q:\n%s", want, text)
		}
	}
}
