package tui

import (
	"fmt"
	"image/color"
	"strconv"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/pinpredict/kingpin/internal/profile"
)

// navPane lists the run's parts: All, each group, and each group's turns and
// stretches. A group with no turn and at most one stretch is a single line.
type navPane struct {
	tl        *timeline
	st        *styles
	collapsed map[string]bool
	items     []navItem
	cursor    int
	top       int
	width     int
	height    int
	selected  string // the id of the item under the cursor, kept as items come
	now       func() time.Time
}

// navItem is a line of the list: All, a group, or a row.
type navItem struct {
	id string
	g  *group
	r  *row
}

const allID = "all"

func groupID(g *group) string { return "g:" + g.key }

func newNav(tl *timeline, st *styles, now func() time.Time) *navPane {
	return &navPane{tl: tl, st: st, collapsed: map[string]bool{}, selected: allID, now: now}
}

// rows are the rows of a group that are listed.
func (n *navPane) rows(g *group) []*row {
	var out []*row
	for _, r := range g.rows {
		if n.tl.shown(r) {
			out = append(out, r)
		}
	}
	return out
}

// leaf says whether a group is one line: it has no turn, and at most one
// stretch worth a row, which then names it.
func (n *navPane) leaf(g *group) bool {
	rs := n.rows(g)
	return len(rs) == 0 || len(rs) == 1 && rs[0].turn == 0
}

// rebuild lists the items, and keeps the cursor on the selected one, or on
// its group when the group is collapsed.
func (n *navPane) rebuild() {
	n.items = n.items[:0]
	n.items = append(n.items, navItem{id: allID})
	for _, g := range n.tl.groups {
		n.items = append(n.items, navItem{id: groupID(g), g: g})
		if n.leaf(g) || n.collapsed[g.key] {
			continue
		}
		for _, r := range n.rows(g) {
			n.items = append(n.items, navItem{id: r.id(), g: g, r: r})
		}
	}
	n.cursor = 0
	sel := n.find(n.selected)
	for i, it := range n.items {
		if it.id == n.selected {
			n.cursor = i
			break
		}
		if sel != nil && it.g == sel.g && it.r == nil {
			n.cursor = i // the selected row's group, collapsed
		}
	}
	n.reveal()
}

// find is the row with an id, or nil.
func (n *navPane) find(id string) *row {
	for _, g := range n.tl.groups {
		for _, r := range g.rows {
			if r.id() == id {
				return r
			}
		}
	}
	return nil
}

// item is the item under the cursor.
func (n *navPane) item() navItem {
	if n.cursor < len(n.items) {
		return n.items[n.cursor]
	}
	return navItem{id: allID}
}

// selection is the events of the item under the cursor.
func (n *navPane) selection() func() []int {
	it := n.item()
	switch {
	case it.r != nil:
		r := it.r
		return func() []int { return r.events }
	case it.g != nil:
		g := it.g
		return func() []int { return g.events }
	}
	tl := n.tl
	return func() []int {
		out := make([]int, len(tl.events))
		for i := range out {
			out[i] = i
		}
		return out
	}
}

// holds says whether the selection holds event i.
func (n *navPane) holds(i int) bool {
	it := n.item()
	switch {
	case it.r != nil:
		return len(it.r.events) > 0 && it.r.events[len(it.r.events)-1] == i
	case it.g != nil:
		return len(it.g.events) > 0 && it.g.events[len(it.g.events)-1] == i
	}
	return true
}

func (n *navPane) move(d int) {
	n.cursor = min(max(n.cursor+d, 0), max(len(n.items)-1, 0))
	n.selected = n.item().id
	n.reveal()
}

// selectID puts the cursor on an item, opening the group it is in.
func (n *navPane) selectID(id string) bool {
	if r := n.find(id); r != nil {
		delete(n.collapsed, r.g.key)
	}
	n.selected = id
	n.rebuild()
	return n.item().id == id
}

// toggle opens or collapses the group under the cursor, or the row's group.
func (n *navPane) toggle() {
	it := n.item()
	if it.g == nil || n.leaf(it.g) {
		return
	}
	if n.collapsed[it.g.key] {
		delete(n.collapsed, it.g.key)
	} else {
		n.collapsed[it.g.key] = true
		n.selected = groupID(it.g)
	}
	n.rebuild()
}

// collapse closes the group under the cursor; on a row, it goes to the row's
// group first.
func (n *navPane) collapse() {
	it := n.item()
	switch {
	case it.r != nil:
		n.selected = groupID(it.g)
		n.rebuild()
	case it.g != nil && !n.leaf(it.g) && !n.collapsed[it.g.key]:
		n.toggle()
	}
}

// expand opens the group under the cursor.
func (n *navPane) expand() {
	if it := n.item(); it.r == nil && it.g != nil && n.collapsed[it.g.key] {
		n.toggle()
	}
}

// turn moves to the turn d turns from the one under the cursor; from a group
// or All, to the first turn after it, or the last before it.
func (n *navPane) turn(d int) bool {
	turns := n.tl.turnRows()
	if len(turns) == 0 {
		return false
	}
	it := n.item()
	pos := -1 // the turn under the cursor, or a place between two turns
	switch {
	case it.r != nil && it.r.turn > 0:
		for i, r := range turns {
			if r == it.r {
				pos = i
			}
		}
	default:
		// Before the first turn that comes after the item.
		after := 0
		if it.g != nil {
			for i, r := range turns {
				if r.start.Before(it.g.start) || (it.r != nil && r.start.Before(it.r.start)) {
					after = i + 1
				}
			}
		}
		if d > 0 {
			pos = after - 1
		} else {
			pos = after
		}
	}
	next := pos + d
	if next < 0 || next >= len(turns) {
		return false
	}
	return n.selectID(turns[next].id())
}

// selectGroup puts the cursor on a group by key.
func (n *navPane) selectGroup(key string) bool {
	if n.tl.byKey[key] == nil {
		return false
	}
	return n.selectID("g:" + key)
}

// selectBrief puts the cursor on the first sidekick turn on brief k.
func (n *navPane) selectBrief(k int) bool {
	for _, r := range n.tl.turnRows() {
		if r.role == profile.Sidekick && r.task == k {
			return n.selectID(r.id())
		}
	}
	return false
}

func (n *navPane) resize(w, h int) {
	n.width, n.height = w, h
	n.reveal()
}

// reveal scrolls so that the cursor is on the screen, and so that no room is
// left under the last item while items above the top could take it.
func (n *navPane) reveal() {
	n.top = min(n.top, n.cursor)
	if n.cursor >= n.top+n.height {
		n.top = n.cursor - n.height + 1
	}
	n.top = max(min(n.top, len(n.items)-n.height), 0)
}

// view draws the list, each line exactly the pane's width. The cursor's line
// is a bar of its own color in the pane that has the keys, and gray in the
// other.
func (n *navPane) view(focused bool) string {
	var lines []string
	for i := n.top; i < len(n.items) && len(lines) < n.height; i++ {
		pn := pen{bg: colorBase}
		if i == n.cursor {
			pn = pen{bg: colorSurface1}
			if focused {
				pn = pen{bg: n.color(n.items[i]), bar: true}
			}
		}
		line := fill(n.line(n.items[i], pn), n.width, pn.bg)
		if i == n.cursor {
			line = n.st.markCursor(line, focused)
		}
		lines = append(lines, line)
	}
	for len(lines) < n.height {
		lines = append(lines, n.st.normal.Render(strings.Repeat(" ", n.width)))
	}
	return strings.Join(lines, "\n")
}

// line draws an item with pn.
func (n *navPane) line(it navItem, pn pen) string {
	text, muted, heading := pn.on(colorText), pn.on(colorOverlay1), pn.on(colorBlue).Bold(true)
	start := n.start()
	// right puts a time at the line's right edge.
	right := func(left string, t string) string {
		gap := n.width - ansi.StringWidth(left) - ansi.StringWidth(t)
		if gap < 1 {
			left = ansi.Truncate(left, max(n.width-ansi.StringWidth(t)-1, 1), "…")
			gap = n.width - ansi.StringWidth(left) - ansi.StringWidth(t)
		}
		return left + text.Render(strings.Repeat(" ", max(gap, 0))) + muted.Render(t)
	}
	switch {
	case it.g == nil:
		total := ""
		if !start.IsZero() {
			total = offset(n.end().Sub(start))
		}
		return right(heading.Render("▾ All"), total)
	case it.r == nil:
		g := it.g
		mark := "▾ "
		switch {
		case n.leaf(g):
			mark = "  "
		case n.collapsed[g.key]:
			mark = "▸ "
		}
		left := heading.Render(mark + g.title)
		if n.leaf(g) {
			if rs := n.rows(g); len(rs) == 1 {
				left += text.Render(" ") + pn.on(n.stretchColor(rs[0])).Render(n.tl.stretchLabel(rs[0]))
			}
		}
		return right(left, offset(g.start.Sub(start)))
	case it.r.turn == 0:
		return text.Render("    ") + pn.on(n.stretchColor(it.r)).Render(n.tl.stretchLabel(it.r))
	}
	r := it.r
	digits := len(strconv.Itoa(n.lastTurn()))
	left := text.Render("  ") + muted.Render(fmt.Sprintf("%*d ", max(digits, 2), r.turn)) +
		pn.on(roleColor(r.role)).Render(fmt.Sprintf("%-8s", r.role)) +
		text.Render(" ") + pn.on(n.labelColor(r)).Render(r.turnLabel())
	end := r.end
	if !r.ended {
		end = n.now()
	}
	return right(left, duration(end.Sub(r.start)))
}

// pen paints a line's pieces on its background: each in its own color, or,
// on a bar, all in crust, bold, as Hangman and k9s draw the cursor's row.
type pen struct {
	bg  color.Color
	bar bool
}

func (p pen) on(c color.Color) lipgloss.Style {
	if p.bar {
		return lipgloss.NewStyle().Foreground(colorCrust).Background(p.bg).Bold(true)
	}
	return lipgloss.NewStyle().Foreground(c).Background(p.bg)
}

// color is an item's own color: the cursor's bar on it.
func (n *navPane) color(it navItem) color.Color {
	switch {
	case it.r != nil && it.r.turn > 0:
		return roleColor(it.r.role)
	case it.r != nil:
		return n.stretchColor(it.r)
	}
	return colorBlue
}

// labelColor colors a turn's label by how the turn went.
func (n *navPane) labelColor(r *row) color.Color {
	switch {
	case !r.ended:
		return colorPeach
	case r.how == "failed" || r.how == "cut off":
		return colorRed
	case r.how == "stopped" && r.status == "":
		return colorYellow
	case r.status == "questions":
		return colorYellow
	case r.status == "delegate":
		return colorMauve
	}
	return colorText
}

// stretchColor colors a stretch's label by what names it.
func (n *navPane) stretchColor(r *row) color.Color {
	label := n.tl.stretchLabel(r)
	switch {
	case strings.HasSuffix(label, "ready-to-merge"), label == "merged":
		return colorGreen
	case strings.HasSuffix(label, "needs-work"), strings.HasPrefix(label, "asks "):
		return colorYellow
	case strings.HasPrefix(label, "stopped"):
		return colorRed
	}
	return colorOverlay1
}

func (n *navPane) start() time.Time {
	if len(n.tl.events) == 0 {
		return time.Time{}
	}
	return n.tl.events[0].Time
}

// end is when the run's last event happened, or now while a turn runs.
func (n *navPane) end() time.Time {
	if n.tl.open != nil {
		return n.now()
	}
	return n.tl.events[len(n.tl.events)-1].Time
}

func (n *navPane) lastTurn() int {
	turns := n.tl.turnRows()
	if len(turns) == 0 {
		return 0
	}
	return turns[len(turns)-1].turn
}
