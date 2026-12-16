package tui

import (
	"fmt"
	"image/color"
	"strings"

	"github.com/blairham/tuikit/chrome"

	"github.com/jvinet/kingpin/internal/console"
)

// The usage panel is the foot of the timeline's frame: a rule that names its
// columns, and a row for each role the run binds, with the tokens the role has
// read and written and what it has cost. run.json adds a turn's figures to its
// role's when the turn finishes, and the view reads run.json every second, so
// a row changes as each of its turns ends. The figures of the role whose turn
// runs are peach, as the timeline's running turn is.

const (
	// minNavRows are the fewest rows the panel leaves the timeline's list.
	// On a shorter pane it is not drawn, and the header's Cost line still
	// shows the run's total. At 80x24 the pane has 11 rows, so a run
	// with a sidekick keeps its panel there.
	minNavRows = 7
	// usageRoleWidth is the narrowest role column: "sidekick" and
	// "reviewer", and "─ usage " over them.
	usageRoleWidth = 8
	// minUsageWidth is the narrowest panel whose rule names every column
	// and whose figures stay apart. The timeline is never narrower inside
	// its frame.
	minUsageWidth = 30
)

// usageColumns are the names of the panel's figure columns, in the events
// pane's style of column header.
var usageColumns = [3]string{"IN", "OUT", "COST"}

// usageRows are the rows the panel takes from a timeline pane rows tall: its
// rule and a row per role. It takes none while it is hidden, or when it would
// leave the list fewer than minNavRows.
func (a *App) usageRows(rows int) int {
	if a.hideUsage {
		return 0
	}
	n := len(console.UsageRows(a.state, false))
	if n == 0 || rows-(n+1) < minNavRows {
		return 0
	}
	return n + 1
}

// usageWidths are the widths of the figure columns in a row w cells wide,
// and the role column's, which takes the rest: the figures stay together at
// the right, as the timeline's times do. A column holds a figure of 6 cells
// ("137.8M", "$44.49") and two spaces before it, or one on the narrowest
// panes.
func usageWidths(w int) (role int, figures [3]int) {
	figures = [3]int{8, 8, 9}
	if w < minUsageWidth+3 {
		figures = [3]int{7, 7, 8}
	}
	return max(w-figures[0]-figures[1]-figures[2], 0), figures
}

// usageRule is the panel's first row, w cells wide: a rule in the frame's
// color, with "usage" over the role column and each figure column's name
// over its right edge.
func (a *App) usageRule(w int, frame color.Color) string {
	dash := a.t.On(frame)
	if w < minUsageWidth {
		return fill(dash.Render(strings.Repeat("─", max(w, 0))), max(w, 0), colorBase)
	}
	space := a.st.normal.Render(" ")
	var b strings.Builder
	b.WriteString(dash.Render("─") + space + a.st.accent.Render("usage") + space)
	end, ws := usageWidths(w)
	at := usageRoleWidth // the end of "─ usage "
	for i, name := range usageColumns {
		end += ws[i]
		b.WriteString(dash.Render(strings.Repeat("─", max(end-len(name)-1-at, 0))))
		b.WriteString(space + a.st.header.Render(name))
		at = end
		if i < len(usageColumns)-1 {
			b.WriteString(space)
			at++
		}
	}
	return fill(b.String(), w, colorBase)
}

// usageLines are the panel's rows under its rule, each w cells wide: a role's
// name in its color, then its figures, each at the right of its column. The
// figures of the role whose turn runs are peach, and a figure the run does not
// have yet is dim.
func (a *App) usageLines(w int) []string {
	role, ws := usageWidths(w)
	running := a.turnRole()
	var out []string
	for _, r := range console.UsageRows(a.state, false) {
		var b strings.Builder
		b.WriteString(a.t.On(roleColor(r.Name)).Render(fmt.Sprintf("%-*s", role, r.Name)))
		for i, v := range [3]string{r.In, r.Out, r.Cost} {
			style := a.st.value
			switch {
			case r.Name == running:
				style = a.t.On(colorPeach)
			case v == console.Unknown:
				style = a.st.muted
			}
			b.WriteString(style.Render(fmt.Sprintf("%*s", ws[i], v)))
		}
		out = append(out, fill(b.String(), w, colorBase))
	}
	return out
}

// usageView is the panel, w cells wide, in a frame of the color frame: its
// rule, then its rows.
func (a *App) usageView(w int, frame color.Color) string {
	return strings.Join(append([]string{a.usageRule(w, frame)}, a.usageLines(w)...), "\n")
}

// joinRule draws a box's line i, which a rule crosses, with the frame's tees
// at its ends: ├ and ┤ in place of │.
func joinRule(box string, i int) string {
	lines := strings.Split(box, "\n")
	if i <= 0 || i >= len(lines)-1 {
		return box
	}
	l := strings.Replace(lines[i], "│", "├", 1)
	if j := strings.LastIndex(l, "│"); j >= 0 {
		l = l[:j] + "┤" + l[j+len("│"):]
	}
	lines[i] = l
	return strings.Join(lines, "\n")
}

// toggleUsage hides the usage panel, which gives its rows back to the
// timeline, or shows it again.
func (a *App) toggleUsage() {
	a.hideUsage = !a.hideUsage
	switch {
	case a.hideUsage:
		a.say(chrome.LevelInfo, true, "Usage hidden: the timeline takes its rows. u shows it again.")
	case a.hideNav:
		a.say(chrome.LevelInfo, true, "Usage shown under the timeline, which z shows.")
	case a.usageRows(a.paneRows()) == 0:
		a.say(chrome.LevelInfo, true, "The usage needs a taller pane. The header's Cost line shows the run's total.")
	default:
		a.say(chrome.LevelInfo, true, "Usage shown.")
	}
}

// turnRole is the role whose turn runs, or "" while none does: the turn the
// header's Now line names.
func (a *App) turnRole() string {
	st := a.state
	if a.running == "" || st.Turn == nil || st.Turn.Finished || (a.loopPID == 0 && !a.opts.Foreground) {
		return ""
	}
	return a.running
}
