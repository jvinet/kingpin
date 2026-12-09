package tui

import (
	"image/color"
	"strings"
	"unicode"

	"github.com/blairham/tuikit/table"
	"github.com/blairham/tuikit/theme"
	"github.com/charmbracelet/x/ansi"

	"github.com/pinpredict/kingpin/internal/console"
	"github.com/pinpredict/kingpin/internal/flow"
	"github.com/pinpredict/kingpin/internal/harness"
)

// The log's columns: the time, who, and the kind's tag, each with the space
// after it. The message takes the rest of the row.
const (
	timeWidth = 9
	roleWidth = 9
	tagWidth  = 9
	headWidth = timeWidth + roleWidth + tagWidth
)

// logPane lists the selection's events, one row each, under a header: the
// time, the role, the kind's tag and the text. Wrapped, a row takes as many
// lines as its text needs; a question set always takes all of its lines.
// Unwrapped, a line too long for the pane is cut with "…", and the text
// scrolls sideways under the time, the role and the tag, which stay.
type logPane struct {
	tl     *timeline
	st     *styles
	rows   []int // the events shown: the selection's, that pass the filter
	cursor int   // a row
	top    int   // the first row on the screen
	wrap   bool
	left   int // how far the text is scrolled sideways: the cells of each line hidden off its left edge
	filter table.RowFilter
	expr   string
	// hideTools leaves the tool calls and their results out, so that what
	// the workers say reads on its own.
	hideTools bool
	width     int // inside the frame
	height    int // inside the frame, the header line included
	// The selection: every event, or a group's, or a row's.
	sel func() []int
}

// show selects what the log lists, puts the cursor on its last row, and
// scrolls back to the start of the lines.
func (p *logPane) show(sel func() []int) {
	p.sel = sel
	p.rebuild()
	p.cursor = max(len(p.rows)-1, 0)
	p.left = 0
	p.reveal()
}

// setFilter filters the rows by expr, a tuikit filter expression, and keeps
// the cursor on the event it was on when it still passes.
func (p *logPane) setFilter(expr string) {
	p.expr = expr
	p.filter = table.ParseFilter(expr)
	p.relist()
}

// setTools hides the tool calls and their results, or shows them again, and
// keeps the cursor where it was as setFilter does.
func (p *logPane) setTools(hide bool) {
	p.hideTools = hide
	p.relist()
}

// relist lists the rows again after what passes has changed. The cursor
// stays on the event it was on when that one still passes, and otherwise
// moves to the next one that does, or to the last row.
func (p *logPane) relist() {
	at := -1
	if p.cursor < len(p.rows) {
		at = p.rows[p.cursor]
	}
	p.rebuild()
	p.cursor = max(len(p.rows)-1, 0)
	for i, ev := range p.rows {
		if ev >= at {
			p.cursor = i
			break
		}
	}
	p.reveal()
}

// rebuild lists the selection's events that are shown and pass the filter.
func (p *logPane) rebuild() {
	p.rows = p.rows[:0]
	if p.sel == nil {
		return
	}
	for _, i := range p.sel() {
		if p.passes(i) {
			p.rows = append(p.rows, i)
		}
	}
	p.cursor = min(p.cursor, max(len(p.rows)-1, 0))
}

// passes says whether event i has something to show, is not a hidden tool
// call or result, and passes the filter.
func (p *logPane) passes(i int) bool {
	e := p.tl.events[i]
	if p.hideTools && (e.Kind == harness.KindToolCall || e.Kind == harness.KindToolResult) {
		return false
	}
	e = clean(e)
	text, ok := console.Text(e, console.Plain)
	if !ok {
		return false
	}
	if p.filter.Empty() {
		return true
	}
	who := e.Role
	if who == "" {
		who = "kingpin"
	}
	return p.filter.MatchesAny(e.Time.Local().Format("15:04:05"), who, console.Tag(e), text)
}

// added takes event i, just added to the timeline: when the selection holds
// it and it passes the filter, it gets a row, and a cursor on the last row
// moves to it.
func (p *logPane) added(i int, inSelection bool) {
	if !inSelection || !p.passes(i) {
		return
	}
	following := p.cursor >= len(p.rows)-1
	p.rows = append(p.rows, i)
	if following {
		p.cursor = len(p.rows) - 1
		p.reveal()
	}
}

// current is the event under the cursor, or -1.
func (p *logPane) current() int {
	if p.cursor < len(p.rows) {
		return p.rows[p.cursor]
	}
	return -1
}

func (p *logPane) resize(w, h int) {
	p.width, p.height = w, h
	p.reveal()
}

// body is the room for rows, under the header line.
func (p *logPane) body() int { return max(p.height-1, 1) }

// move moves the cursor by n rows.
func (p *logPane) move(n int) {
	p.cursor = min(max(p.cursor+n, 0), max(len(p.rows)-1, 0))
	p.reveal()
}

// home and end put the cursor on the first and the last row.
func (p *logPane) home() { p.cursor, p.top = 0, 0 }
func (p *logPane) end()  { p.move(len(p.rows)) }

// reveal scrolls so that the cursor's row is on the screen, whole if it
// fits, and so that no room is left under the last row while rows above the
// top could take it.
func (p *logPane) reveal() {
	p.top = min(p.top, p.cursor)
	for p.top < p.cursor && p.span(p.top, p.cursor) > p.body() {
		p.top++
	}
	for p.top > 0 && p.span(p.top-1, len(p.rows)-1) <= p.body() {
		p.top--
	}
}

// span is how many lines rows from to to take.
func (p *logPane) span(from, to int) int {
	h := 0
	for i := from; i <= to && h <= p.body(); i++ {
		h += p.lineCount(i)
	}
	return h
}

// lineCount is how many lines row i takes.
func (p *logPane) lineCount(i int) int {
	e := p.tl.events[p.rows[i]]
	if !p.wrap && e.Kind != flow.KindQuestions {
		return 1
	}
	text, _ := console.Text(clean(e), console.Plain)
	return len(p.split(text, 0))
}

// split cuts a row's text into its lines: a question set's own lines, each
// wrapped to the room for text under its own indent, or cut to the room from
// x cells in.
func (p *logPane) split(text string, x int) []string {
	w := p.textWidth()
	var out []string
	for _, l := range strings.Split(text, "\n") {
		if p.wrap {
			out = append(out, console.Wrap(l, w)...)
		} else {
			out = append(out, window(l, x, w))
		}
	}
	return out
}

// window is line l cut to the w cells from cell x on. A "…" takes the last
// of them where the line goes on past them, and the first where it starts
// before them.
func window(l string, x, w int) string {
	if x <= 0 {
		return ansi.Truncate(l, w, "…")
	}
	switch n := ansi.StringWidth(l); {
	case n == 0:
		return l
	case n <= x+1:
		return "…" // all of it is off the left edge
	}
	return ansi.Truncate(ansi.TruncateLeft(l, x+1, "…"), w, "…")
}

// textWidth is the room for a row's text.
func (p *logPane) textWidth() int { return max(p.width-headWidth, 10) }

// scroll moves the text sideways by n steps of half the room for it, to the
// right for n > 0, from where it shows. It stops at the start of the lines,
// and where the longest line on the screen ends.
func (p *logPane) scroll(n int) {
	p.left = min(max(p.shown()+n*max(p.textWidth()/2, 1), 0), p.overflow())
}

// shown is how far the text shows scrolled: left, but no further than the
// longest line on the screen needs, so that the screen is never scrolled to
// nothing.
func (p *logPane) shown() int { return min(p.left, p.overflow()) }

// overflow is how far the longest line on the screen runs past the room for
// text. Wrapped, none does.
func (p *logPane) overflow() int {
	if p.wrap {
		return 0
	}
	longest, room := 0, p.body()
	for i := p.top; i < len(p.rows) && room > 0; i++ {
		text, _ := console.Text(clean(p.tl.events[p.rows[i]]), console.Plain)
		for _, l := range strings.Split(text, "\n") {
			if room == 0 {
				break
			}
			longest = max(longest, ansi.StringWidth(l))
			room--
		}
	}
	return max(longest-p.textWidth(), 0)
}

// lines draws row i, each line exactly the pane's width. The cursor's row is
// a bar of its role's color in the pane that has the keys, and gray in the
// other.
func (p *logPane) lines(i int, cursor, focused bool, x int) []string {
	e := clean(p.tl.events[p.rows[i]])
	who := e.Role
	if who == "" {
		who = "kingpin"
	}
	bg := colorBase
	if cursor {
		bg = colorSurface1
	}
	paint := p.st.painter(bg)
	if cursor && focused {
		bg = roleColor(who)
		bar := pen{bg: bg, bar: true}.on(nil)
		paint = func(text string, _ console.Style) string { return bar.Render(text) }
	}
	text, _ := console.Text(e, paint)
	tag := console.Tag(e)
	head := paint(e.Time.Local().Format("15:04:05"), console.StyleDim) + paint(" ", console.StyleNone) +
		pad(paint(who, console.RoleStyle(who)), who, roleWidth, paint) +
		pad(paint(tag, console.KindStyle(e.Kind)), tag, tagWidth, paint)
	body := p.split(text, x)
	out := make([]string, len(body))
	indent := paint(strings.Repeat(" ", headWidth), console.StyleNone)
	for j, l := range body {
		lead := indent
		if j == 0 {
			lead = head
		}
		out[j] = fill(lead+l, p.width, bg)
	}
	return out
}

// view draws the pane: the header line and the rows from the top one down,
// each line exactly the pane's width.
func (p *logPane) view(focused bool) string {
	lines := make([]string, 0, p.height)
	header := p.st.header.Render(fitWidth("TIME     ROLE     TYPE     MESSAGE", p.width))
	lines = append(lines, header)
	x := p.shown()
	for i := p.top; i < len(p.rows) && len(lines) < p.height; i++ {
		for _, l := range p.lines(i, i == p.cursor, focused, x) {
			if i == p.cursor {
				l = p.st.markCursor(l, focused)
			}
			if len(lines) < p.height {
				lines = append(lines, l)
			}
		}
	}
	if len(p.rows) == 0 && len(lines) < p.height {
		msg := "no events yet"
		if !p.filter.Empty() {
			msg = "no event matches the filter"
		}
		lines = append(lines, p.st.muted.Render(fitWidth(msg, p.width)))
	}
	for len(lines) < p.height {
		lines = append(lines, p.st.normal.Render(strings.Repeat(" ", p.width)))
	}
	return strings.Join(lines, "\n")
}

// pad fills a painted column out to n cells of the plain text it shows.
func pad(painted, plain string, n int, paint console.Painter) string {
	return painted + paint(strings.Repeat(" ", max(n-ansi.StringWidth(plain), 1)), console.StyleNone)
}

// fill makes a painted line exactly w cells wide on bg: cut, or padded with
// spaces. bg is set at its start and again after every reset inside it, so
// that text drawn with no style of its own is on bg too, and reset at its
// end, so that bg runs into nothing after it.
func fill(s string, w int, bg color.Color) string {
	if ansi.StringWidth(s) > w {
		s = ansi.Truncate(s, w, "")
	}
	s += strings.Repeat(" ", max(w-ansi.StringWidth(s), 0))
	seq := theme.BackgroundSeq(bg)
	return theme.ReassertBackground(seq+s, seq) + "\x1b[m"
}

// fitWidth cuts or pads plain text to exactly w cells.
func fitWidth(s string, w int) string {
	if ansi.StringWidth(s) > w {
		return ansi.Truncate(s, w, "…")
	}
	return s + strings.Repeat(" ", w-ansi.StringWidth(s))
}

// clean is e with what a worker wrote made safe to draw: a control
// character, which could move the cursor or restyle the screen, is shown as
// its Unicode picture, and a tab as a space.
func clean(e harness.Event) harness.Event {
	e.Text, e.Tool, e.Input = safe(e.Text), safe(e.Tool), safe(e.Input)
	return e
}

func safe(s string) string { return shown(s, ' ') }

// safeTabs is safe, but keeps each tab, for a text that lays its tabs out
// itself.
func safeTabs(s string) string { return shown(s, '\t') }

// shown is s with each control character but a newline shown as its
// picture, and each tab as tab.
func shown(s string, tab rune) string {
	if !strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != tab }) {
		return s
	}
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n':
			return r
		case r == '\t':
			return tab
		case r < 0x20:
			return 0x2400 + r // ␀ to ␟: ESC is ␛
		case r == 0x7f:
			return '␡'
		case unicode.IsControl(r):
			return '�'
		}
		return r
	}, s)
}
