package tui

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/jvinet/kingpin/internal/console"
	"github.com/jvinet/kingpin/internal/flow"
	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/profile"
	"github.com/jvinet/kingpin/internal/run"
	"github.com/jvinet/kingpin/internal/status"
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
	// A colleagues event's text, hostile in its first line and in a later
	// one, is safe in its row and in its whole text.
	g := newFixture(t).running()
	g.log(harness.Event{Kind: flow.KindColleagues, Text: "clear \x1b]0;owned\x07 peer\nlater \x1b]0;owned\x07 line"})
	b := g.app(true, 120, 40)
	v := b.View().Content
	for _, bad := range []string{"\x1b]0;", "\x07"} {
		if strings.Contains(v, bad) {
			t.Errorf("the colleagues row carries %q", bad)
		}
	}
	if !strings.Contains(ansi.Strip(v), "clear ␛]0;owned␇ peer") {
		t.Errorf("the colleagues row does not show, made safe:\n%s", ansi.Strip(v))
	}
	raw, shown := enterOnLast(t, b)
	for _, bad := range []string{"\x1b]0;", "\x07"} {
		if strings.Contains(raw, bad) || strings.Contains(shown, bad) {
			t.Errorf("the colleagues text carries %q", bad)
		}
	}
	for _, want := range []string{"clear ␛]0;owned␇ peer", "later ␛]0;owned␇ line"} {
		if !strings.Contains(shown, want) {
			t.Errorf("the colleagues text lacks %q:\n%s", want, shown)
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

// Unwrapped, the text of a line too long for the pane scrolls sideways,
// half the room for it at a time, under the time, the role and the tag,
// which stay. A "…" takes the cell at each edge that text is hidden past,
// and the text stops where the longest line on the screen ends.
func TestLogScrollsSideways(t *testing.T) {
	// Every cell of the line says where it is: "000 001 002 …", four cells
	// a number.
	var b strings.Builder
	for i := range 150 {
		fmt.Fprintf(&b, "%03d ", i)
	}
	text := strings.TrimSpace(b.String())
	f := newFixture(t).running()
	f.log(harness.Event{Kind: harness.KindText, Turn: 1, Role: profile.Lead, Text: text})
	a := f.app(true, 120, 40)
	press(a, "tab") // the events have the keys
	w, step := a.log.textWidth(), a.log.textWidth()/2
	e := a.tl.events[a.log.rows[len(a.log.rows)-1]]
	if e.Text != text {
		t.Fatalf("the log's last row is %q", e.Text)
	}
	// line is the text of the long line on the screen, plain. The line is
	// found by the columns before its text, so it is not found when they do
	// not stay.
	head := e.Time.Local().Format("15:04:05") + " lead     says     "
	line := func() string {
		t.Helper()
		for _, l := range strings.Split(a.log.view(true), "\n") {
			if n := ansi.StringWidth(l); n != a.log.width {
				t.Errorf("a line is %d cells wide, want %d: %q", n, a.log.width, ansi.Strip(l))
			}
			if l = ansi.Strip(l); strings.HasPrefix(l, head) {
				return l[headWidth:]
			}
		}
		t.Fatalf("no line on the screen starts %q:\n%s", head, ansi.Strip(a.log.view(true)))
		return ""
	}
	end := len(text) - w // how far the text scrolls: its last cell at the pane's edge
	for _, c := range []struct {
		keys []string
		want string
	}{
		{nil, text[:w-1] + "…"},
		{[]string{"l"}, "…" + text[step+1:step+w-1] + "…"},
		{[]string{"right"}, "…" + text[2*step+1:2*step+w-1] + "…"},
		{[]string{"left", "h"}, text[:w-1] + "…"},
		{[]string{"h"}, text[:w-1] + "…"}, // the start: no further
		{[]string{"$"}, "…" + text[end+1:]},
		{[]string{"l"}, "…" + text[end+1:]}, // the end: no further
		{[]string{"h"}, "…" + text[end-step+1:end-step+w-1] + "…"},
		{[]string{"0"}, text[:w-1] + "…"},
	} {
		press(a, c.keys...)
		if msg := line(); msg != c.want {
			t.Errorf("after %v: the text shows\n%q, want\n%q", c.keys, msg, c.want)
		}
	}

	// Past the end, the text shows to its end, and h goes back from there.
	for range end/step + 3 {
		press(a, "l")
	}
	if msg := line(); msg != "…"+text[end+1:] {
		t.Errorf("l past the end: the text shows %q", msg)
	}
	press(a, "h")
	if msg := line(); msg != "…"+text[end-step+1:end-step+w-1]+"…" {
		t.Errorf("h after l past the end: the text shows %q", msg)
	}

	// Wrapped, nothing is cut, so nothing scrolls.
	press(a, "w", "l")
	if wrapped := strings.Join(screen(a), ""); a.log.shown() != 0 || !strings.Contains(wrapped, "149") {
		t.Errorf("wrapped: scrolled %d cells, and the line's end shows: %v", a.log.shown(), strings.Contains(wrapped, "149"))
	}
	press(a, "w")

	// What the timeline selects shows from the start of its lines.
	press(a, "$", ":")
	typeIn(a, "all")
	press(a, "enter")
	if msg := line(); a.log.left != 0 || msg != text[:w-1]+"…" {
		t.Errorf("a new selection: scrolled %d cells, the text shows %q", a.log.left, msg)
	}
}

// Only the lines on the screen count: the text scrolls as far as the
// longest of them needs and no further, and stays where it shows as other
// lines come on the screen.
func TestLogScrollsOnlyToWhatIsOnTheScreen(t *testing.T) {
	f := newFixture(t).running()
	f.log(harness.Event{Kind: harness.KindText, Turn: 1, Role: profile.Lead, Text: "far " + strings.Repeat("away ", 100)})
	f.says("short", 60)
	a := f.app(true, 120, 40)
	const more = 30 // how far the last line runs past the room for text
	f.log(harness.Event{Kind: harness.KindText, Turn: 1, Role: profile.Lead, Text: strings.Repeat("m", a.log.textWidth()+more)})
	a.Update(changedMsg{})
	press(a, "tab", "l", "l", "l", "l", "l")
	if got := a.log.shown(); got != more {
		t.Errorf("scrolled %d cells, want the %d that the longest line on the screen runs past", got, more)
	}
	press(a, "g") // the far line comes on the screen, and the last goes off
	if got := a.log.shown(); got != more {
		t.Errorf("at the top: scrolled %d cells, want it to stay at %d", got, more)
	}
	press(a, "l")
	if got, want := a.log.shown(), more+a.log.textWidth()/2; got != want {
		t.Errorf("l at the top: scrolled %d cells, want %d", got, want)
	}
	// Scrolled to the end of the far line, the screen shows no further
	// than its own lines need once that line is off it.
	press(a, "$", "G")
	if got := a.log.shown(); got != more {
		t.Errorf("back at the bottom: scrolled %d cells, want the %d that the lines there need", got, more)
	}
}

// A question set's lines scroll with the rest, so a long question can be
// read to its end.
func TestQuestionsScrollSideways(t *testing.T) {
	f := newFixture(t).running()
	q := "Should the cache " + strings.Repeat("really ", 40) + "be dropped at the end?"
	p := &run.Pending{N: 1, Questions: []status.Question{{Question: q, Recommendation: "keep it", Cost: status.Cheap}}}
	f.log(harness.Event{Kind: flow.KindQuestions, Role: profile.Lead, Text: flow.RenderQuestions(p)})
	a := f.app(true, 120, 40)
	if strings.Contains(strings.Join(screen(a), "\n"), "at the end?") {
		t.Fatal("the question's end shows before the text is scrolled")
	}
	press(a, "tab", "$")
	text := strings.Join(screen(a), "\n")
	for _, want := range []string{"lead     ASK      …", "really be dropped at the end?"} {
		if !strings.Contains(text, want) {
			t.Errorf("the screen lacks %q:\n%s", want, text)
		}
	}
}

// Questions always show whole, one line each, wrapped or not: each option
// under its letter, and the recommendation by the option's letter.
func TestQuestionsShowWhole(t *testing.T) {
	a := newFixture(t).asking().app(true, 120, 40)
	text := strings.Join(screen(a), "\n")
	for _, want := range []string{
		"1. Keep the old API?", "   A. keep it", "   B. drop it", "   Recommended: A",
		"   A wrong guess is cheap to undo.", "2. Which error code?", "   Recommended: 401",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the screen lacks %q:\n%s", want, text)
		}
	}
}

// t hides the tool calls and their results, so that what the workers say
// reads on its own, and t again shows them. The cursor stays on the event it
// was on, or moves to the next one listed; a tool call that arrives while
// they are hidden is not listed.
func TestHidingToolCalls(t *testing.T) {
	f := newFixture(t).running()
	f.log(harness.Event{Kind: harness.KindToolCall, Turn: 1, Role: profile.Lead, Tool: "Bash", Text: "go test ./..."})
	f.log(harness.Event{Kind: harness.KindToolResult, Turn: 1, Role: profile.Lead, Tool: "Bash", Text: "ok (+3 lines)"})
	f.log(harness.Event{Kind: harness.KindError, Turn: 1, Role: profile.Lead, Tool: "Bash", Text: "permission denied: rm -rf /"})
	f.log(harness.Event{Kind: harness.KindText, Turn: 1, Role: profile.Lead, Text: "The tests pass."})
	a := f.app(true, 120, 40)
	all := logTexts(a)
	on := func() string { return logTexts(a)[a.log.cursor] }
	press(a, "tab", "k") // on the error, which stays listed
	press(a, "t")
	if got := on(); got != "error permission denied: rm -rf /" {
		t.Errorf("t: the cursor moved from the error to %q", got)
	}
	press(a, "t")
	if got := on(); got != "error permission denied: rm -rf /" {
		t.Errorf("t again: the cursor moved from the error to %q", got)
	}
	press(a, "k", "k") // on the tool call
	if got := on(); got != "tool_call Bash: go test ./..." {
		t.Fatalf("the cursor is on %q", got)
	}
	press(a, "t")
	want := []string{"loop loop started at step setup, round 0", "step clarify", "turn Clarify: read the issue", "text Reading.",
		"error permission denied: rm -rf /", "text The tests pass."}
	if got := logTexts(a); !slices.Equal(got, want) {
		t.Errorf("with the tools hidden:\n%q\nwant\n%q", got, want)
	}
	if got := on(); got != "error permission denied: rm -rf /" {
		t.Errorf("the cursor moved to %q, want the next event listed", got)
	}
	if title := ansi.Strip(a.logTitle()); !strings.Contains(title, "events[6]") || !strings.Contains(title, "tools hidden") {
		t.Errorf("title %q", title)
	}
	if !strings.Contains(a.flash, "Tool calls hidden") {
		t.Errorf("flash %q", a.flash)
	}
	f.log(harness.Event{Kind: harness.KindToolCall, Turn: 1, Role: profile.Lead, Tool: "Bash", Text: "git diff"})
	f.log(harness.Event{Kind: harness.KindText, Turn: 1, Role: profile.Lead, Text: "Done."})
	a.Update(changedMsg{})
	if got := logTexts(a); got[len(got)-1] != "text Done." || slices.Contains(got, "tool_call Bash: git diff") {
		t.Errorf("events that arrived with the tools hidden:\n%q", got)
	}
	press(a, ":")
	typeIn(a, "tools")
	press(a, "enter")
	if got := logTexts(a); len(got) != len(all)+2 || strings.Contains(ansi.Strip(a.logTitle()), "tools hidden") {
		t.Errorf(":tools shows them again: %d rows, title %q", len(got), ansi.Strip(a.logTitle()))
	}
}

// With the tool calls hidden, a row that tool calls follow ends with how
// many, up to the next event that is neither a tool call nor a result: the
// row of what the worker said before them, or of a turn that starts with
// them. The count is kingpin's word, dimmed, and a tool call that arrives
// adds to it. With the tool calls shown, no row is counted.
func TestHiddenToolCallsAreCounted(t *testing.T) {
	f := newFixture(t).running() // turn 1 starts, and the lead says "Reading."
	call := func(turn int, cmd string) {
		f.log(harness.Event{Kind: harness.KindToolCall, Turn: turn, Role: profile.Lead, Tool: "Bash", Text: cmd})
		f.log(harness.Event{Kind: harness.KindToolResult, Turn: turn, Role: profile.Lead, Tool: "Bash", Text: "ok"})
	}
	says := func(turn int, text string) {
		f.log(harness.Event{Kind: harness.KindText, Turn: turn, Role: profile.Lead, Text: text})
	}
	call(1, "go test ./...")
	call(1, "git diff")
	says(1, "Now the fix:")
	call(1, "sed -i s/a/b/ main.go")
	says(1, "Fixed.")
	f.log(harness.Event{Kind: flow.KindTurnEnd, Turn: 1, Role: profile.Lead, Text: "finished"})
	f.log(harness.Event{Kind: flow.KindTurn, Turn: 2, Role: profile.Lead, Text: "Implement: do the work"})
	call(2, "make check")
	says(2, "It passes.")
	a := f.app(true, 120, 40)
	counted := func(m string) bool { return strings.Contains(m, " · ") }
	press(a, "tab")
	if got := messages(t, a); slices.ContainsFunc(got, counted) {
		t.Errorf("with the tool calls shown, a row is counted:\n%s", strings.Join(got, "\n"))
	}
	press(a, "t")
	want := []string{
		"loop started at step setup, round 0",
		"clarify",
		"turn 1: Clarify: read the issue",
		"Reading. · 2 tools",
		"Now the fix: · 1 tool",
		"Fixed.",
		"turn 1 finished",
		"turn 2: Implement: do the work · 1 tool",
		"It passes.",
	}
	if got := messages(t, a); !slices.Equal(got, want) {
		t.Errorf("with the tool calls hidden:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if dim := a.log.st.painter(colorBase)(toolCount(2), console.StyleDim); !strings.Contains(a.log.view(true), dim) {
		t.Errorf("the count on a row off the cursor is not dimmed:\n%q", a.log.view(true))
	}
	// The filter matches what the events say, not kingpin's count.
	press(a, "/")
	typeIn(a, "tool")
	press(a, "enter")
	if got := messages(t, a); slices.ContainsFunc(got, counted) {
		t.Errorf("the filter matches a count:\n%s", strings.Join(got, "\n"))
	}
	press(a, "esc")
	call(2, "git status")
	a.Update(changedMsg{})
	call(2, "git log")
	a.Update(changedMsg{})
	if got := messages(t, a); got[len(got)-1] != "It passes. · 2 tools" {
		t.Errorf("after two more tool calls, the last row is %q", got[len(got)-1])
	}
	press(a, "t")
	if got := messages(t, a); slices.ContainsFunc(got, counted) {
		t.Errorf("with the tool calls shown again, a row is counted:\n%s", strings.Join(got, "\n"))
	}
}

// Unwrapped, a row too long for the pane keeps its count in view: its text
// is cut before the count, and scrolls sideways beside it, to its end.
func TestToolCountStaysInView(t *testing.T) {
	var b strings.Builder
	for i := range 150 {
		fmt.Fprintf(&b, "%03d ", i)
	}
	text := strings.TrimSpace(b.String())
	f := newFixture(t).running()
	f.log(harness.Event{Kind: harness.KindText, Turn: 1, Role: profile.Lead, Text: text})
	for range 3 {
		f.log(harness.Event{Kind: harness.KindToolCall, Turn: 1, Role: profile.Lead, Tool: "Bash", Text: "go test ./..."})
	}
	a := f.app(true, 120, 40)
	press(a, "tab", "t")
	tail := " · 3 tools"
	w, step := a.log.textWidth(), a.log.textWidth()/2
	room := w - ansi.StringWidth(tail)
	end := len(text) - room // how far the text scrolls: its last cell beside the count
	for _, c := range []struct {
		keys []string
		want string
	}{
		{nil, text[:room-1] + "…" + tail},
		{[]string{"l"}, "…" + text[step+1:step+room-1] + "…" + tail},
		{[]string{"$"}, "…" + text[end+1:] + tail},
		{[]string{"0"}, text[:room-1] + "…" + tail},
	} {
		press(a, c.keys...)
		got := messages(t, a)
		if msg := got[len(got)-1]; msg != c.want {
			t.Errorf("after %v: the row shows\n%q, want\n%q", c.keys, msg, c.want)
		}
	}
}

// Wrapped, the count ends a row's last line, or goes to the next line whole.
// A hidden tool call that takes the last row onto another line keeps that
// line on the screen while the log follows the run.
func TestToolCountWraps(t *testing.T) {
	f := newFixture(t).running().says("filler", 60)
	a := f.app(true, 120, 40)
	press(a, "tab", "t", "w")
	text := strings.Repeat("x", a.log.textWidth()-3) // fits on its line; with its count, does not
	f.log(harness.Event{Kind: harness.KindText, Turn: 1, Role: profile.Lead, Text: text})
	a.Update(changedMsg{})
	if got := messages(t, a); got[len(got)-1] != text {
		t.Fatalf("the screen ends %q, want the new row", got[len(got)-1])
	}
	f.log(harness.Event{Kind: harness.KindToolCall, Turn: 1, Role: profile.Lead, Tool: "Bash", Text: "go test ./..."})
	a.Update(changedMsg{})
	got := messages(t, a)
	if n := len(got); got[n-2] != text || got[n-1] != "· 1 tool" {
		t.Errorf("the screen ends\n%s\nwant the row's text, then its count on the next line", strings.Join(got[len(got)-3:], "\n"))
	}
}

// messages is the MESSAGE column of each line on the events pane's screen,
// a wrapped row's later lines included, as plain text with its no-break
// spaces shown as spaces. Every line must be the pane's width.
func messages(t *testing.T, a *App) []string {
	t.Helper()
	var out []string
	for _, l := range strings.Split(a.log.view(true), "\n")[1:] { // under the header line
		if n := ansi.StringWidth(l); n != a.log.width {
			t.Errorf("a line is %d cells wide, want %d: %q", n, a.log.width, ansi.Strip(l))
		}
		l = ansi.Strip(l)
		msg := strings.ReplaceAll(ansi.Cut(l, headWidth, ansi.StringWidth(l)), "\u00a0", " ")
		out = append(out, strings.TrimRight(msg, " "))
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return out
}

// A person's row is drawn on a background of its own, and who says it is a
// person, in the person's color; the cursor's row keeps the cursor's colors.
func TestAPersonsRowStandsOut(t *testing.T) {
	f := newFixture(t).running()
	f.log(harness.Event{Kind: flow.KindSteer, Role: profile.Lead, Tool: flow.SteerStopped, Text: "use the fixture"})
	f.log(harness.Event{Kind: harness.KindText, Turn: 1, Role: profile.Lead, Text: "Using it."})
	a := f.app(true, 120, 40)
	tint := sgrBg(colorPersonBg)
	var person, worker string
	for _, l := range strings.Split(a.log.view(false), "\n") {
		switch {
		case strings.Contains(ansi.Strip(l), "use the fixture"):
			person = l
		case strings.Contains(ansi.Strip(l), "Using it."):
			worker = l
		}
	}
	if !strings.Contains(person, tint) || !strings.Contains(person, sgrFg(colorPink)) {
		t.Errorf("the person's row is not on its background, or not pink:\n%q", person)
	}
	if strings.Contains(worker, tint) {
		t.Errorf("the worker's row is on the person's background:\n%q", worker)
	}
	// On the cursor's row, the cursor's colors win.
	press(a, "tab", "k")
	if i := a.log.current(); i < 0 || a.tl.events[i].Kind != flow.KindSteer {
		t.Fatalf("the cursor is not on the person's row")
	}
	for _, l := range strings.Split(a.log.view(false), "\n") {
		if strings.Contains(ansi.Strip(l), "use the fixture") && strings.Contains(l, tint) {
			t.Errorf("the cursor's row is on the person's background:\n%q", l)
		}
	}
}
