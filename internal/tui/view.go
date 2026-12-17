package tui

import (
	"fmt"
	"image/color"
	"regexp"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/blairham/tuikit/chrome"
	"github.com/blairham/tuikit/theme"
	"github.com/charmbracelet/x/ansi"

	"github.com/jvinet/kingpin/internal/flow"
	"github.com/jvinet/kingpin/internal/run"
)

const (
	// The header's info panel takes what the shortcuts leave, within these.
	minInfoWidth = 32
	maxInfoWidth = 120
	// minVerdict is the fewest cells of a verdict worth drawing: round 2: re…
	minVerdict = 12
	// inputRows are the rows of the input line's frame.
	inputRows = 3
	// minPaneRows are the fewest rows inside a pane worth drawing.
	minPaneRows = 3
	// minWidth is the narrowest terminal the frame fits.
	minWidth = 64
)

// View draws the screen.
func (a *App) View() tea.View {
	if a.width == 0 || a.height == 0 {
		return screenView("Starting kingpin…")
	}
	if w, h := a.minSize(); a.width < w || a.height < h {
		return screenView(a.tooSmallView(w, h))
	}
	frame := chrome.Frame{
		Width: a.width, Height: a.height,
		InfoLines:      a.sizeHeader(),
		Shortcuts:      a.shortcuts(),
		Content:        a.content(),
		StatusBar:      a.flash,
		StatusBarLevel: a.flashLvl,
		Breadcrumb:     a.breadcrumb(),
		HelpVisible:    a.showHelp,
		Help:           helpPanel(a.opts.Foreground),
		Modal:          a.modal,
	}
	switch {
	case a.command.Active():
		frame.Command = a.command.Input()
		if msg := a.command.ErrMsg(); msg != "" {
			frame.StatusBar, frame.StatusBarLevel = msg, chrome.LevelError
		}
	case a.filter.Active():
		frame.Filter = a.filter.Input()
	}
	frame.StatusBar = statusRow(frame.StatusBar, max(a.width-4, 20))
	return screenView(a.chrome.Render(frame))
}

// screenView fills the terminal with content, and asks the terminal to say
// when it gains and loses focus: tmux says so when its window is switched
// to and away from, too. Every screen asks, so the request is made once.
func screenView(content string) tea.View {
	v := tea.NewView(content)
	v.AltScreen = true
	v.ReportFocus = true
	return v
}

// statusRow cuts a status line to the one row tuikit reserves for it. tuikit
// wraps the line at n, measured in bytes rather than cells (chrome.WrapText
// takes len), so a line that fits in cells but holds "…" or "→" still
// wraps, and pushes the frame past the terminal.
func statusRow(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for w := min(ansi.StringWidth(s), n); w > 0; w-- {
		if cut := ansi.Truncate(s, w, "…"); len(cut) <= n {
			return cut
		}
	}
	return ""
}

// sizeHeader tells tuikit how many rows the info panel takes and how wide
// it may be, and returns its lines, each cut to one row. The panel takes
// what the shortcuts leave, up to maxInfoWidth.
func (a *App) sizeHeader() []string {
	grid := 0
	for _, l := range a.shortcuts() {
		grid = max(grid, ansi.StringWidth(l))
	}
	a.chrome.InfoLabelWidth = min(max(a.width-grid-1, minInfoWidth), maxInfoWidth)
	lines := a.infoLines(a.chrome.InfoLabelWidth)
	a.chrome.InfoPanelRows = len(lines)
	return lines
}

// contentRows is the rows the content takes: the panes and the input line,
// frames included.
func (a *App) contentRows() int {
	a.sizeHeader()
	_, h := a.chrome.ContentInnerSize(a.width, a.height, a.filter.Active(), a.command.Active(), false, a.flash != "")
	return h + 2
}

// minSize is the smallest terminal the frame fits, with a bar and the status
// line open, so neither can push it past the terminal later.
func (a *App) minSize() (int, int) {
	a.sizeHeader()
	const tall = 1000
	_, inner := a.chrome.ContentInnerSize(a.width, tall, false, true, false, true)
	return minWidth, tall - inner - 2 + inputRows + minPaneRows + 2
}

func (a *App) tooSmall() bool {
	w, h := a.minSize()
	return a.width < w || a.height < h
}

// tooSmallKey handles a key on a terminal too small for the frame: ctrl-e
// and ctrl-g hide the header and the breadcrumb, which can make it fit, and
// Ctrl-C does what it always does.
func (a *App) tooSmallKey(msg tea.KeyPressMsg) tea.Cmd {
	switch msg.String() {
	case chrome.KeyToggleHeader:
		a.chrome.ToggleHeader()
	case chrome.KeyToggleCrumbs:
		a.chrome.ToggleCrumbs()
	case "ctrl+c":
		return a.ctrlC()
	}
	return nil
}

func (a *App) tooSmallView(minW, minH int) string {
	rows := []string{
		a.st.warn.Render("terminal too small"),
		a.st.value.Render(fmt.Sprintf("%dx%d, kingpin needs %dx%d", a.width, a.height, minW, minH)),
		a.st.muted.Render("ctrl-e hides the header, ctrl-g the breadcrumbs"),
	}
	if a.flash != "" {
		rows = append(rows, a.st.muted.Render(a.flash))
	}
	var out []string
	for _, r := range rows {
		out = append(out, strings.Split(ansi.Wrap(r, a.width, ""), "\n")...)
	}
	out = out[:min(len(out), a.height)]
	box := lipgloss.NewStyle().Width(a.width).Height(a.height).Align(lipgloss.Center, lipgloss.Center).Background(colorBase)
	return theme.ReassertBackground(box.Render(strings.Join(out, "\n")), theme.BackgroundSeq(colorBase))
}

// navWidth is the timeline pane's width, its frame included.
func (a *App) navWidth() int { return min(max(a.width*3/10, 32), 44) }

// logWidth is the events pane's width, its frame included: what the
// timeline leaves, or the whole width while z hides the timeline.
func (a *App) logWidth() int {
	if a.hideNav {
		return a.width
	}
	return a.width - a.navWidth()
}

// paneRows are the rows inside the panes' frames.
func (a *App) paneRows() int { return max(a.contentRows()-inputRows-2, 1) }

// layout fits the panes, or the open text, to the screen. The timeline's
// list takes what the usage panel leaves of its pane. A hidden timeline
// keeps its size, so that it comes back as it was.
func (a *App) layout() {
	if a.width == 0 || a.height == 0 {
		return
	}
	paneRows := a.paneRows()
	navW := a.navWidth()
	a.input.setWidth(a.width - 4)
	a.nav.resize(navW-2, paneRows-a.usageRows(paneRows))
	a.log.resize(a.logWidth()-2, paneRows)
	if a.detail != nil {
		a.detail.resize(a.width-2, paneRows)
	}
}

// content draws the panes, or the open text, over the input line.
func (a *App) content() string {
	paneRows := a.paneRows()
	keys := !a.typing && !a.command.Active() && !a.filter.Active()
	var top string
	if a.detail != nil {
		body := a.detail.view.View()
		top = a.box(body, a.width, paneRows+2, a.detailTitle(), keys)
	} else {
		logKeys := keys && a.focus == focusLog
		top = a.box(a.log.view(logKeys), a.logWidth(), paneRows+2, a.logTitle(), logKeys)
		if !a.hideNav {
			top = lipgloss.JoinHorizontal(lipgloss.Top, a.navBox(paneRows, keys && a.focus == focusNav), top)
		}
	}
	line := a.input.view(a.width - 4)
	bottom := a.box(" "+line, a.width, inputRows, a.inputTitle(), a.typing)
	return top + "\n" + bottom
}

// navBox is the timeline's frame, with the usage panel at its foot.
func (a *App) navBox(paneRows int, focused bool) string {
	navW := a.navWidth()
	body := a.nav.view(focused)
	usage := a.usageRows(paneRows)
	if usage > 0 {
		body += "\n" + a.usageView(navW-2, frameColor(focused))
	}
	box := a.box(body, navW, paneRows+2, a.navTitle(), focused)
	if usage > 0 {
		// The panel's rule is the line after the list's, under the
		// frame's top.
		box = joinRule(box, paneRows-usage+1)
	}
	return box
}

// frameColor is a frame's color: blue when what it holds has the keys, gray
// when not.
func frameColor(focused bool) color.Color {
	if focused {
		return colorBlue
	}
	return colorFrame
}

// box frames content: blue when it has the keys, gray when not.
func (a *App) box(content string, w, h int, title string, focused bool) string {
	border := frameColor(focused)
	b := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).
		BorderForeground(border).BorderBackground(colorBase).Background(colorBase).
		Width(w).Height(h).Render(content)
	if title == "" {
		return b
	}
	return chrome.InjectBorderTitleColor(b, ansi.Truncate(title, max(w-6, 1), "…"), border, a.t)
}

// title is a frame's title, k9s's way: a name, and a count in brackets.
func (a *App) title(name string, count int) string {
	accent := a.t.On(colorBlue).Bold(true)
	alt := a.t.On(colorMauve).Bold(true)
	s := accent.Render(name)
	if count >= 0 {
		s += accent.Render("[") + alt.Render(fmt.Sprint(count)) + accent.Render("]")
	}
	return s
}

func (a *App) navTitle() string { return a.title("timeline", -1) }

// logTitle counts the events listed, as Hangman titles its list, and names
// the selection they are from and the filter they pass.
func (a *App) logTitle() string {
	s := a.title("events", len(a.log.rows)-a.log.queuedRows())
	if scope := a.scope(); scope != "" {
		s += a.t.On(colorOverlay1).Render(" › ") + a.t.On(colorBlue).Bold(true).Render(scope)
	}
	if a.log.expr != "" {
		s += a.t.On(colorTeal).Render(" </" + a.log.expr + ">")
	}
	if a.log.hideTools {
		s += a.t.On(colorOverlay1).Render(" · tools hidden")
	}
	return s
}

// scope names the selection: a turn, a stretch, a group, or "" for all.
func (a *App) scope() string {
	it := a.nav.item()
	switch {
	case it.r != nil && it.r.turn > 0:
		s := fmt.Sprintf("turn %d · %s", it.r.turn, it.r.role)
		if l := it.r.turnLabel(); l != "" {
			s += " · " + l
		}
		return s
	case it.r != nil:
		return strings.ToLower(it.g.title) + " · " + a.tl.stretchLabel(it.r)
	case it.g != nil:
		return strings.ToLower(it.g.title)
	}
	return ""
}

func (a *App) detailTitle() string {
	s := a.title(a.detail.title, -1)
	if q := a.detail.view.SearchExpr(); q != "" {
		s += a.t.On(colorTeal).Render(fmt.Sprintf(" </%s> %d/%d", q, a.detail.view.MatchIndex(), a.detail.view.Matches()))
	}
	return s
}

// inputTitle says who the line goes to, or the question it answers.
func (a *App) inputTitle() string {
	ask := a.t.On(colorYellow).Bold(true)
	switch {
	case a.asking() >= 0:
		i := a.asking()
		return ask.Render(fmt.Sprintf("%d. %s", i+1, safe(oneLine(a.pending.Questions[i].Question))))
	case a.reviewing():
		return ask.Render("Send your answers? enter sends them, shift-tab goes back")
	}
	return ""
}

// infoLines are the header's lines, for a panel w cells wide: the run, its
// issue or pull request with the last review's verdict and, while colleagues'
// comments are outstanding, their count, then the roles, the limits, where it
// stands and what it has cost. Each is cut to one row, which tuikit would
// otherwise wrap.
func (a *App) infoLines(w int) []string {
	st := a.state
	room := max(w-3-10, 8) // the panel's inset and gap, and the label
	kv := func(k string, v string) string {
		return a.st.label.Render(fmt.Sprintf("%-9s", k+":")) + " " + ansi.Truncate(v, room, "…")
	}
	val := a.st.value.Render
	what := ""
	if st.PR != nil && a.colleagues.Outstanding() {
		what = a.prRow(room)
	} else {
		switch {
		case st.PR != nil && st.Issue != nil && !st.Issue.Local:
			what = val(fmt.Sprintf("#%d, for issue #%d", st.PR.Number, st.Issue.Number))
		case st.PR != nil:
			what = val(fmt.Sprintf("#%d", st.PR.Number))
		case st.Issue != nil && st.Issue.Local:
			what = val(safe(st.Issue.Title) + " (local)")
		case st.Issue != nil:
			what = val(fmt.Sprintf("#%d %s", st.Issue.Number, safe(st.Issue.Title)))
		}
		if v := a.verdict(); v != "" {
			// A review is of the pull request, so its verdict goes on its row.
			if what != "" {
				what += a.st.muted.Render(" · ")
			}
			what += v
		}
	}
	label := "Issue"
	if st.PR != nil {
		label = "PR"
	}
	var bound []string
	for _, r := range roles {
		if b := st.Bindings.Of(r); b != nil {
			bound = append(bound, lipgloss.NewStyle().Foreground(roleColor(r)).Background(colorBase).Render(r)+val("="+b.Name))
		}
	}
	limits := fmt.Sprintf("rounds %d · block-on %s · tasks %d · %s prompts", st.Limits.MaxRounds, st.Limits.BlockOn, st.Limits.MaxTasks, st.Prompts)
	name := fmt.Sprintf("%s (%s)", st.Handle(), st.Kind)
	if st.Code != "" {
		// The code first, so a narrow terminal cuts the ID and keeps it.
		name += " · " + st.ID
	}
	return []string{
		kv("Run", val(name)),
		kv(label, what),
		kv("Roles", strings.Join(bound, val(" "))),
		kv("Limits", val(limits)),
		kv("Now", a.standing()),
		kv("Cost", a.cost()),
	}
}

// prRow is the PR row's value while colleagues' comments are outstanding:
// the count sits right of the verdict, and when the row is too long what
// stands left of it gives way, so the count stays in view.
func (a *App) prRow(room int) string {
	st := a.state
	val := a.st.value.Render
	short := fmt.Sprintf("#%d", st.PR.Number)
	issue := short
	if st.Issue != nil && !st.Issue.Local {
		issue = fmt.Sprintf("#%d, for issue #%d", st.PR.Number, st.Issue.Number)
	}
	verdict := a.verdict()
	sep := a.st.muted.Render(" · ")
	tail := sep + a.st.ask.Render(a.colleagues.Short())
	left := room - ansi.StringWidth(tail)

	whole := val(issue)
	base := val(short)
	if verdict != "" {
		whole += sep + verdict
		base += sep + verdict
	}
	if ansi.StringWidth(whole) <= left {
		return whole + tail
	}
	if ansi.StringWidth(base) <= left {
		return base + tail
	}
	if verdict != "" && left >= ansi.StringWidth(short+" · ")+minVerdict {
		return ansi.Truncate(base, left, "…") + tail
	}
	return val(short) + tail
}

// standing says where the run stands.
func (a *App) standing() string {
	st := a.state
	switch {
	case st.Status == run.Ended && st.Ready:
		return a.st.good.Render("ended: " + st.Reason)
	case st.Status == run.Ended:
		return a.st.bad.Render("ended: " + st.Reason)
	case a.mode == modeAnswering:
		return a.st.ask.Render(fmt.Sprintf("waits on your answers to %s", numbers(a.open)))
	case a.mode == modeStopped:
		return a.st.warn.Render(fmt.Sprintf("the %s's turn is stopped", a.stopped))
	case st.Status == run.Stopped:
		return a.st.warn.Render("stopped: " + st.Reason)
	case a.loopPID == 0 && !a.opts.Foreground:
		return a.st.warn.Render("no loop runs it: kingpin resume goes on")
	case a.turnRole() != "":
		return a.st.value.Render(fmt.Sprintf("turn %d, %s: %s", st.Turn.N, st.Turn.Role, safe(oneLine(st.Turn.Purpose))))
	}
	at := st.Step
	if st.Round > 0 {
		at += fmt.Sprintf(", round %d", st.Round)
	}
	return a.st.value.Render(at)
}

var verdictLine = regexp.MustCompile(`^round (\d+): ([a-z-]+) \((\d+) findings? blocking`)

// verdict is the last review's verdict, or "" before the first review.
func (a *App) verdict() string {
	for i := len(a.tl.events) - 1; i >= 0; i-- {
		e := a.tl.events[i]
		if e.Kind != flow.KindVerdict {
			continue
		}
		v := safe(e.Text)
		style := a.st.value
		if m := verdictLine.FindStringSubmatch(v); m != nil {
			v = fmt.Sprintf("round %s: %s, %s blocking", m[1], m[2], m[3])
			style = a.st.warn
			if m[2] == "ready-to-merge" {
				style = a.st.good
			}
		}
		return style.Render(v)
	}
	return ""
}

// cost is what the run has cost so far: every role's turns that have ended.
func (a *App) cost() string {
	var cost float64
	for _, u := range a.state.Usage {
		cost += u.CostUSD
	}
	return a.st.value.Render(fmt.Sprintf("$%.2f", cost))
}

// shortcuts are the keys the header lists, for what has the keys: what to
// look at in the first column, what to do in the second, as k9s lists views
// and actions.
func (a *App) shortcuts() []string {
	look := []chrome.Shortcut{
		{Key: "<tab>", Desc: "Pane"},
		{Key: "<[>/<]>", Desc: "Turn"},
		{Key: "<enter>", Desc: "Full text"},
		{Key: "<p>/<r>", Desc: "Prompt/reply"},
		{Key: "<f>", Desc: "Review"},
		{Key: "</>", Desc: "Filter"},
	}
	switch {
	case a.onPage() && a.typing:
		enter := "Answer"
		if a.reviewing() {
			enter = "Send"
		}
		look = []chrome.Shortcut{
			{Key: "<up>/<down>", Desc: "Choose"},
			{Key: "<enter>", Desc: enter},
			{Key: "<shift-tab>", Desc: "Back"},
			{Key: "<esc>", Desc: "Leave input"},
		}
	case a.detail != nil:
		look = []chrome.Shortcut{
			{Key: "<esc>", Desc: "Close"},
			{Key: "<j>/<k>", Desc: "Scroll"},
			{Key: "</>", Desc: "Search"},
			{Key: "<n>/<N>", Desc: "Next/prev match"},
		}
	}
	tools := "Hide tools"
	if a.log.hideTools {
		tools = "Show tools"
	}
	timeline := "Hide timeline"
	if a.hideNav {
		timeline = "Show timeline"
	}
	message := "Message"
	if a.mode == modeAnswering {
		message = "Answer"
	}
	do := []chrome.Shortcut{
		{Key: "<t>", Desc: tools},
		{Key: "<z>", Desc: timeline},
		{Key: "<i>", Desc: message},
		{Key: "<:>", Desc: "Command"},
		{Key: "<?>", Desc: "Help"},
	}
	switch {
	case !a.opts.Foreground || a.loopDone:
		do = append(do, chrome.Shortcut{Key: "<ctrl-c>", Desc: "Quit"})
	case a.mode == modeStopped || a.mode == modeExit:
		do = append(do, chrome.Shortcut{Key: "<ctrl-c>", Desc: "Leave the run"})
	default:
		do = append(do, chrome.Shortcut{Key: "<ctrl-c>", Desc: "Stop the turn"})
	}
	return a.chrome.ShortcutGrid(look, do)
}

// breadcrumb is where the screen is: the run, the selection, an open text.
func (a *App) breadcrumb() []chrome.Crumb {
	// tuikit draws a crumb lowercased with its spaces removed, as k9s
	// does: <round-1> reads better than <round1>.
	crumbs := []chrome.Crumb{{Label: "kingpin"}}
	it := a.nav.item()
	switch {
	case it.r != nil && it.r.turn > 0:
		crumbs = append(crumbs, chrome.Crumb{Label: it.g.key}, chrome.Crumb{Label: fmt.Sprintf("turn-%d", it.r.turn)})
	case it.g != nil:
		crumbs = append(crumbs, chrome.Crumb{Label: it.g.key})
	default:
		crumbs = append(crumbs, chrome.Crumb{Label: "all"})
	}
	if a.detail != nil {
		crumbs = append(crumbs, chrome.Crumb{Label: a.detail.crumb})
	}
	crumbs[len(crumbs)-1].Leaf = true
	return crumbs
}

// helpPanel is what ? shows. Every key in it works: TestHelpKeysWork
// presses each. A description longer than about 15 cells is cut on an
// 80-column terminal.
func helpPanel(foreground bool) chrome.HelpPanel {
	run := []chrome.HelpEntry{
		{Key: "<i>", Desc: "Message/answer"},
		{Key: "<@>", Desc: "Message a role"},
		{Key: "<ctrl-c>", Desc: "Stop turn/leave"},
		{Key: "<:>cancel", Desc: "End the run"},
		{Key: "<:>continue", Desc: "Continue turn"},
		{Key: "<:>q", Desc: "Leave"},
	}
	if foreground {
		run = slices.Insert(run, 3,
			chrome.HelpEntry{Key: "<:>takeover", Desc: "Open a session"},
			chrome.HelpEntry{Key: "<:>fix", Desc: "Fix after ready"},
			chrome.HelpEntry{Key: "<:>merge", Desc: "Merge the PR"},
			chrome.HelpEntry{Key: "<:>resume", Desc: "Resume the run"})
	}
	return chrome.HelpPanel{Sections: []chrome.HelpSection{
		{Title: "TIMELINE", Entries: []chrome.HelpEntry{
			{Key: "<tab>", Desc: "Other pane"},
			{Key: "<j>/<k>", Desc: "Move"},
			{Key: "<[>/<]>", Desc: "Prev/next turn"},
			{Key: "<h>/<l>", Desc: "Fold/unfold"},
			{Key: "<space>", Desc: "Fold or unfold"},
			{Key: "<u>", Desc: "Show/hide usage"},
			{Key: "<z>", Desc: "Show/hide pane"},
			{Key: "<:>round 2", Desc: "Round 2"},
			{Key: "<:>turn 3", Desc: "Turn 3"},
			{Key: "<:>brief 1", Desc: "Brief 1"},
			{Key: "<:>all", Desc: "Every event"},
		}},
		{Title: "LOG", Entries: []chrome.HelpEntry{
			{Key: "<enter>", Desc: "Full text"},
			{Key: "<p>", Desc: "Turn's prompt"},
			{Key: "<r>", Desc: "Turn's reply"},
			{Key: "<f>", Desc: "Round's review"},
			{Key: "<w>", Desc: "Wrap"},
			{Key: "<t>", Desc: "Show/hide tools"},
			{Key: "<h>/<l>", Desc: "Scroll sideways"},
			{Key: "<0>/<$>", Desc: "Line start/end"},
			{Key: "<g>/<G>", Desc: "Top/bottom"},
			{Key: "</term>", Desc: "Filter/search"},
			{Key: "<n>/<N>", Desc: "Next/prev match"},
		}},
		{Title: "RUN", Entries: run},
		{Title: "QUESTIONS", Entries: []chrome.HelpEntry{
			{Key: "<up>/<down>", Desc: "Choose option"},
			{Key: "<enter>", Desc: "Answer, send"},
			{Key: "<shift-tab>", Desc: "Prev question"},
			{Key: "<pgup>/<pgdn>", Desc: "Scroll page"},
		}},
		generalHelp(),
	}}
}

// unboundGeneral are the keys in tuikit's GENERAL column that kingpin does
// not bind, or binds to something else.
var unboundGeneral = map[string]bool{"<q>": true, "<tab>": true, "<backtab>": true, "<ctrl-r>": true, "</term>": true}

func generalHelp() chrome.HelpSection {
	g := chrome.GeneralHelp()
	g.Entries = slices.DeleteFunc(g.Entries, func(e chrome.HelpEntry) bool { return unboundGeneral[e.Key] })
	return g
}

// openTurnFile opens a turn's prompt or reply: the selected turn's, or the
// turn of the event under the log's cursor.
func (a *App) openTurnFile(name string) {
	r := a.selectedTurn()
	if r == nil {
		a.say(chrome.LevelWarn, true, "Select a turn first: [ and ] move between turns.")
		return
	}
	d, err := turnFile(&a.st, a.dir, r, name)
	if err != nil {
		a.say(chrome.LevelWarn, true, "%v", err)
		return
	}
	a.detail = d
}

// selectedTurn is the turn the selection is on.
func (a *App) selectedTurn() *row {
	if it := a.nav.item(); it.r != nil && it.r.turn > 0 {
		return it.r
	}
	if i := a.log.current(); i >= 0 {
		if t := a.tl.events[i].Turn; t > 0 {
			return a.tl.turns[t]
		}
	}
	return nil
}

// openReview opens the selected round's review.
func (a *App) openReview() {
	round := 0
	if it := a.nav.item(); it.g != nil {
		round = it.g.round
	}
	if round == 0 {
		if i := a.log.current(); i >= 0 {
			round = a.tl.events[i].Round
		}
	}
	if round == 0 {
		round = a.state.Round
	}
	if round == 0 {
		a.say(chrome.LevelWarn, true, "No round has started yet.")
		return
	}
	d, err := roundReview(&a.st, a.dir, round)
	if err != nil {
		a.say(chrome.LevelWarn, true, "%v", err)
		return
	}
	a.detail = d
}

// Key is one of the TUI's keys, as a command's help page lists it.
type Key struct {
	Keys string // what to press
	Does string // what it does
}

// Keys are the TUI's main keys, for the help pages of the commands that
// open it: in the foreground, or watching a run. ? lists every key. The
// keys that answer the lead's questions work on the question page, which
// opens by itself when the lead asks, and which i opens again.
func Keys(foreground bool) []Key {
	ctrlC := Key{"Ctrl-C", "Leave the view; the run goes on"}
	commands := Key{":", "A command: round 2, turn 3, brief 1, cancel, q"}
	if foreground {
		ctrlC = Key{"Ctrl-C", "Stop the running turn. Again: leave the run for kingpin resume"}
		commands = Key{":", "A command: round 2, takeover, fix, merge, resume, cancel, q"}
	}
	return []Key{
		{"i", "Message the lead; @sidekick <message> messages the sidekick"},
		{"↑, ↓, enter", "When the lead asks: choose an option, and answer"},
		{"shift-tab", "Go back a question, to change its answer"},
		ctrlC,
		{"j, k, tab", "Move in the timeline; tab moves to its events"},
		{"[ and ]", "The previous and the next turn"},
		{"h, l", "In the events, scroll sideways to read a cut line"},
		{"enter, p, r, f", "An event's text; a turn's prompt or reply; a round's review"},
		{"/", "Filter the events"},
		{"t", "Hide or show the tool calls, to read what the workers say"},
		{"z", "Hide or show the timeline: the events take the whole width"},
		commands,
		{"?", "Every key"},
	}
}
