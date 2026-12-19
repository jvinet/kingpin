// Package tui is kingpin's full-screen terminal interface to a run: the
// run's timeline in one pane, its events in another, and a line at the
// bottom to talk to the lead and the sidekick. `kingpin ship`, `review` and
// `resume` open it on a terminal to drive the run they start; `kingpin
// watch` opens it on any run.
package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"github.com/blairham/tuikit/chrome"
	"github.com/blairham/tuikit/theme"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"github.com/jvinet/kingpin/internal/flow"
	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/profile"
	"github.com/jvinet/kingpin/internal/review"
	"github.com/jvinet/kingpin/internal/run"
	"github.com/jvinet/kingpin/internal/status"
)

// Options attach the TUI to a run.
type Options struct {
	Dir *run.Dir
	// Foreground says the TUI runs in the process that runs the run's loop:
	// Ctrl-C stops the running turn, :takeover hands the terminal to a
	// session, and leaving stops the loop. Otherwise the TUI watches a run
	// that another process may be running, and leaving ends only the TUI.
	Foreground bool
	// Leave stops the loop, in the foreground. The run stops, and kingpin
	// resume goes on with it.
	Leave func()
	// Cancel ends the run, and says what it did: through the loop when one
	// runs the run, or itself when none does.
	Cancel func() (string, error)
	// Fix reopens a run that ended ready, in the foreground, once its loop
	// has returned: the lead fixes the findings with these IDs, none when
	// there are none, and does what the message asks, and a new loop runs
	// the run. It says what it did. Nil when the TUI runs no loop.
	Fix func(ids []string, message string) (string, error)
	// Resume goes on with a run that has not ended, in the foreground, once
	// its loop has returned, as kingpin resume does: with maxRounds as its
	// --max-rounds when that is above 0, and a new loop runs the run. It says
	// what it did. Nil when the TUI runs no loop.
	Resume func(maxRounds int) (string, error)
	// Dismiss accepts the lead's rejections of these findings in the
	// foreground, once the loop has returned, as kingpin resume --dismiss
	// does: a new loop runs the run. It says what it did. Nil when the TUI
	// runs no loop.
	Dismiss func(ids []string) (string, error)
	// Merge merges the PR of a run that ended ready, or the branch of a run
	// with no PR, in the foreground, once its loop has returned, for a person
	// who confirmed it. It says what it did. Nil when the TUI runs no loop.
	Merge func() (string, error)
	// BaseCheckout returns the worktree that has a local run's base branch
	// checked out, or "". Nil when the TUI runs no loop.
	BaseCheckout func() (string, error)
}

// Modes of the input line, as the line console has them.
const (
	modeNormal    = iota
	modeAnswering // answers to the lead's questions, one per line
	modeStopped   // a Ctrl-C stopped a turn: a message, Enter, :takeover or :cancel
	modeExit      // a Ctrl-C with no turn running: a second one leaves
	modeFix       // :fix picked findings, or none: a request, or Enter, reopens the run; esc drops it
)

// Panes that take keys.
const (
	focusNav = iota
	focusLog
)

type (
	changedMsg  struct{}
	tickMsg     struct{}
	pollMsg     struct{}
	spinMsg     struct{}
	takeoverMsg struct {
		ctx  context.Context
		argv []string
		dir  string
		done chan error
	}
	takeoverDoneMsg struct {
		err  error
		done chan error
	}
	interruptMsg struct{}
	loopDoneMsg  struct{ err error }
	canceledMsg  struct {
		said string
		err  error
	}
	// loopStartedMsg answers :fix or :resume: a new loop runs the run, or
	// none does, and err says why.
	loopStartedMsg struct {
		cmd  string
		said string
		err  error
	}
	// mergedMsg answers :merge.
	mergedMsg struct {
		said string
		err  error
	}
)

// App is the TUI's Bubble Tea model.
type App struct {
	opts   Options
	dir    *run.Dir
	t      theme.Theme
	st     styles
	chrome chrome.Chrome
	now    func() time.Time

	tl      *timeline
	nav     *navPane
	log     *logPane
	feed    feed
	state   *run.State // run.json, as last read
	loopPID int        // the loop running the run, or 0

	input     *inputLine
	command   *chrome.CommandBar
	filter    *chrome.FilterBar
	modal     *chrome.Modal
	onModal   func() (string, tea.Cmd)
	detail    *detail
	searching bool // the filter bar searches the detail view
	focus     int
	typing    bool // the input line has the keys
	showHelp  bool
	hideUsage bool // u gives the usage panel's rows to the timeline
	hideNav   bool // z gives the timeline's width to the events

	mode    int
	running string // the role whose turn runs
	stopped string // the role a Ctrl-C stopped
	pending *run.Pending
	fixing  []string // the findings :fix picked, by their IDs, while the input line asks for a request
	merging bool     // :merge asked GitHub to merge, and has not heard back
	open    []int
	answers []run.Answer
	choice  int            // the option an empty answer takes, by its index, or -1
	drafts  map[int]string // what was typed for a question before Shift-Tab left it
	page    *questionPage  // the question page, while a.detail is its detail

	spinFrame int  // the input line's spinner's frame
	spinning  bool // a spinMsg is on its way: the spinner turns
	blurred   bool // the terminal lost focus: the spinner turns with the clock

	flash    string
	flashLvl chrome.StatusBarLevel
	flashEnd time.Time // when the flash goes; zero: when another replaces it
	// queuedNote is the sticky flash that said a message is queued until
	// the run goes on: it goes once no message waits in inbox/.
	queuedNote string

	width, height int
	leaving       bool // the loop is stopping, and the TUI ends when it has
	loopDone      bool // the foreground loop has returned
	loopErr       error

	handing  atomic.Bool   // the terminal is handed to a session
	changed  chan struct{} // the loop logged an event
	wake     chan struct{} // to the loop: a message waits in inbox/
	msgs     chan tea.Msg  // from other goroutines: Takeover, Interrupt, LoopDone
	finished chan struct{} // closed when Run returns

	progOpts []tea.ProgramOption // tests run the program on pipes, not a terminal
}

// New builds the TUI for a run and reads what the run has logged so far.
func New(opts Options) *App {
	t := newTheme()
	a := &App{
		opts:     opts,
		dir:      opts.Dir,
		t:        t,
		st:       newStyles(t),
		chrome:   chrome.New(chrome.Config{Theme: t, InfoLabelWidth: maxInfoWidth}),
		now:      time.Now,
		tl:       newTimeline(),
		feed:     feed{path: opts.Dir.File("events.jsonl")},
		input:    newInput(t),
		filter:   chrome.NewFilterBar(t, chrome.FilterBarOpts{Prompt: "/"}),
		modal:    chrome.NewModal(t),
		changed:  make(chan struct{}, 1),
		wake:     make(chan struct{}, 1),
		msgs:     make(chan tea.Msg),
		finished: make(chan struct{}),
	}
	a.nav = newNav(a.tl, &a.st, func() time.Time { return a.now() })
	a.log = &logPane{tl: a.tl, st: &a.st, live: a.live}
	a.command = chrome.NewCommandBar(t, chrome.CommandBarOpts{SuggestFn: a.suggestCommands})
	a.input.suggest = a.suggestInput
	a.loadState()
	evs, _ := a.feed.read()
	for _, e := range evs {
		a.follow(e, a.tl.add(e), false)
	}
	a.nav.rebuild()
	a.log.show(a.nav.selection())
	// Again, now that the events are read: one the loop logged for a
	// message it has not removed yet takes the message's place.
	a.syncQueued()
	if a.loopPID == 0 && !opts.Foreground {
		// No loop runs a turn, or waits on a stopped one.
		a.running, a.mode = "", modeNormal
	}
	a.checkQuestions(false)
	return a
}

// Init starts the clock, and the reading of the run's events.
func (a *App) Init() tea.Cmd {
	cmds := []tea.Cmd{tick(), a.listen()}
	if a.opts.Foreground {
		cmds = append(cmds, a.waitChange())
	} else {
		cmds = append(cmds, poll())
	}
	if a.mode == modeAnswering {
		cmds = append(cmds, a.openPage())
	}
	return tea.Batch(cmds...)
}

func tick() tea.Cmd {
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return tickMsg{} })
}

// pollEvery is how often a TUI that watches a run reads its events.
const pollEvery = 250 * time.Millisecond

func poll() tea.Cmd {
	return tea.Tick(pollEvery, func(time.Time) tea.Msg { return pollMsg{} })
}

// spinEvery is how often the input line's spinner turns. Each frame draws the
// whole screen again: on a run of 1,652 events that took 5.6ms at 120×40 and
// 11ms at 250×70, so the 12 frames a second of a usual spinner would keep 7
// to 13% of a core busy for as long as a turn runs. Drawn whether anyone sees
// it or not, these frames cost about 4% of a core, so while the terminal is
// out of focus the spinner turns with the clock's tick instead, once a second:
// that tick draws the screen anyway. A terminal that never says it lost focus
// keeps it at this pace.
const spinEvery = 200 * time.Millisecond

// spinFrames are the spinner's frames, each one cell wide.
var spinFrames = spinner.MiniDot.Frames

func spin() tea.Cmd {
	return tea.Tick(spinEvery, func(time.Time) tea.Msg { return spinMsg{} })
}

// turnSpinner shows the spinner's next frame.
func (a *App) turnSpinner() { a.spinFrame = (a.spinFrame + 1) % len(spinFrames) }

func (a *App) waitChange() tea.Cmd {
	ch, finished := a.changed, a.finished
	return func() tea.Msg {
		select {
		case <-ch:
			return changedMsg{}
		case <-finished:
			return nil
		}
	}
}

// Update handles a message, then fits the panes to the screen.
func (a *App) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	cmd := a.update(msg)
	a.syncPage()
	a.syncInput()
	a.layout()
	if a.input.spin != "" && !a.spinning && !a.blurred {
		// One spinMsg at a time turns the spinner: the one that arrives
		// after the turn has ended, or the terminal lost focus, starts no
		// other.
		a.spinning = true
		cmd = tea.Batch(cmd, spin())
	}
	return a, cmd
}

func (a *App) update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case outsideMsg:
		return tea.Batch(a.update(msg.m), a.listen())
	case tea.WindowSizeMsg:
		a.width, a.height = msg.Width, msg.Height
		return nil
	case tea.ColorProfileMsg:
		a.st.mono = msg.Profile <= colorprofile.ASCII
		return nil
	case changedMsg:
		a.pull()
		return a.waitChange()
	case pollMsg:
		a.pull()
		return poll()
	case spinMsg:
		a.spinning = false
		if !a.blurred {
			a.turnSpinner()
		}
		return nil
	case tea.FocusMsg:
		a.blurred = false
		return nil
	case tea.BlurMsg:
		a.blurred = true
		return nil
	case tickMsg:
		a.loadState()
		if a.blurred {
			a.turnSpinner()
		}
		if !a.flashEnd.IsZero() && a.now().After(a.flashEnd) {
			a.flash, a.flashEnd = "", time.Time{}
		}
		return tick()
	case takeoverMsg:
		return a.takeover(msg)
	case takeoverDoneMsg:
		a.handing.Store(false)
		// The person was in the session, in this terminal: a focus change
		// meanwhile went to the harness.
		a.blurred = false
		msg.done <- msg.err
		a.say(chrome.LevelInfo, true, "Back in kingpin.")
		return nil
	case interruptMsg:
		return a.ctrlC()
	case canceledMsg:
		if msg.err != nil {
			a.say(chrome.LevelError, true, "cancel: %v", msg.err)
			return nil
		}
		a.say(chrome.LevelInfo, true, "%s", oneLine(msg.said))
		a.nudge()
		return nil
	case loopDoneMsg:
		a.loopDone, a.loopErr = true, msg.err
		a.pull()
		a.loadState()
		if a.leaving {
			return tea.Quit
		}
		a.say(chrome.LevelInfo, false, "%s", a.outcome())
		return nil
	case loopStartedMsg:
		if msg.err != nil {
			// No loop started: the run is as the last loop left it.
			a.loopDone = true
			if msg.cmd == "fix" || msg.cmd == "dismiss" {
				a.refused(msg.cmd, msg.err)
			} else {
				a.say(chrome.LevelError, false, "%s: %v", msg.cmd, msg.err)
			}
			if a.leaving {
				return tea.Quit
			}
			return nil
		}
		// A new loop runs the run: its events arrive as the first loop's
		// did, and it tells the view when it returns. A loop that stops at
		// once can return before this message arrives, and then what it
		// said as it returned stays.
		a.pull()
		a.loadState()
		if !a.loopDone {
			a.say(chrome.LevelInfo, true, "%s", oneLine(msg.said))
		}
		return nil
	case mergedMsg:
		a.merging = false
		a.pull()
		a.loadState()
		if msg.err != nil {
			a.refused("merge", msg.err)
			return nil
		}
		a.say(chrome.LevelInfo, false, "%s :q quits.", oneLine(msg.said))
		return nil
	case tea.KeyPressMsg:
		if a.tooSmall() {
			return a.tooSmallKey(msg)
		}
		return a.key(msg)
	case tea.PasteMsg:
		switch {
		case a.command.Active():
			_, cmd := a.command.Update(msg, a.runCommand)
			return cmd
		case a.filter.Active():
			_, cmd := a.filter.Update(msg, a.onFilter)
			return cmd
		case a.typing:
			return a.input.update(msg)
		}
		return nil
	}
	return a.forward(msg)
}

// forward passes a message that is not a key, such as a cursor's blink, to
// what has the keys.
func (a *App) forward(msg tea.Msg) tea.Cmd {
	switch {
	case a.command.Active():
		_, cmd := a.command.Update(msg, a.runCommand)
		return cmd
	case a.filter.Active():
		_, cmd := a.filter.Update(msg, a.onFilter)
		return cmd
	case a.typing:
		return a.input.update(msg)
	}
	return nil
}

// pull reads the events the run logged since the last read.
func (a *App) pull() {
	evs, err := a.feed.read()
	if err != nil {
		a.say(chrome.LevelError, true, "reading the run's events: %v", err)
		return
	}
	if len(evs) == 0 {
		return
	}
	questions := false
	for _, e := range evs {
		i := a.tl.add(e)
		a.log.added(i, a.nav.holds(i))
		a.follow(e, i, true)
		questions = questions || e.Kind == flow.KindQuestions
	}
	a.nav.rebuild()
	a.loadState()
	if questions {
		a.checkQuestions(true)
	}
}

// follow follows the run in its events: which role's turn runs, and when
// the run waits on a stopped turn.
func (a *App) follow(e harness.Event, _ int, live bool) {
	switch e.Kind {
	case flow.KindTurn:
		// A turn starts: the run waits neither on answers nor on a
		// stopped turn.
		a.running = e.Role
		if a.mode != modeNormal {
			a.mode = modeNormal
			a.clearSticky()
		}
	case flow.KindTurnEnd:
		a.running = ""
	case flow.KindAnswers:
		if a.mode == modeAnswering {
			a.mode = modeNormal
			a.clearSticky()
		}
	case flow.KindPaused:
		if a.mode != modeStopped {
			a.mode, a.stopped = modeStopped, e.Role
			if live {
				a.say(chrome.LevelWarn, false, "%s", stoppedHelp(e.Role, a.opts.Foreground))
			}
		}
	case flow.KindLoop, flow.KindStopped, flow.KindEnded:
		a.running = ""
		if e.Kind != flow.KindLoop && a.mode != modeNormal {
			a.mode = modeNormal
			a.clearSticky()
		}
	}
}

// checkQuestions starts answering when the run waits on open questions it
// was not already answered on.
func (a *App) checkQuestions(live bool) {
	p := a.state.Waiting
	if p == nil || len(p.Open()) == 0 || a.state.Status == run.Ended {
		return
	}
	if a.mode == modeAnswering && a.pending != nil && a.pending.N == p.N {
		return
	}
	a.closePage() // an earlier set's
	a.pending, a.open, a.answers, a.drafts = p, p.Open(), nil, map[int]string{}
	a.mode = modeAnswering
	a.toQuestion()
	if live && a.detail == nil && !a.command.Active() && !a.filter.Active() && !a.modal.Active() && !a.showHelp {
		a.openPage()
		return
	}
	a.say(chrome.LevelWarn, false, "The lead asks %s: press i to answer them. :takeover lead talks it through.", numbers(a.open))
}

// loadState reads run.json, whether a loop runs the run, and the messages
// that wait in inbox/.
func (a *App) loadState() {
	if st, err := a.dir.Load(); err == nil {
		a.state = st
	} else if a.state == nil {
		a.state = &run.State{ID: a.dir.ID}
	}
	a.loopPID = a.dir.LoopPID()
	a.syncQueued()
}

// live reports whether the timeline's selection is the run's live end: the
// selection that holds the last event, which the events a loop logs next
// join.
func (a *App) live() bool {
	n := len(a.tl.events)
	return n == 0 || a.nav.holds(n-1)
}

// syncQueued lists the messages that wait in inbox/ for a loop to read
// them, after the events. A note that said a message is queued goes once
// none is.
func (a *App) syncQueued() {
	ms, err := a.dir.Inbox()
	if err != nil {
		return // the next read tries again
	}
	q := a.queuedEvents(ms)
	a.log.queue(q)
	if len(q) == 0 && a.queuedNote != "" {
		if a.flash == a.queuedNote {
			a.flash = ""
		}
		a.queuedNote = ""
	}
}

// queuedEvents are the steer events the view shows for the messages in ms,
// oldest first. A message for the reviewer, or for a sidekick the run does
// not have, is left out, since the loop drops it. So is one whose event the
// loop has logged: it logs the event just before it removes the message.
func (a *App) queuedEvents(ms []run.Message) []harness.Event {
	var out []harness.Event
	used := map[int]bool{} // the events that stand for a message
	for _, m := range ms {
		if m.Kind != run.MsgSteer {
			continue
		}
		to := m.To
		if to == "" {
			to = profile.Lead
		}
		switch {
		case to == profile.Reviewer, to == profile.Sidekick && a.state.Bindings.Sidekick == nil:
			continue
		case a.logged(to, m, used):
			continue
		}
		out = append(out, harness.Event{Kind: flow.KindSteer, Role: to, Tool: flow.SteerQueued, Text: m.Text, Time: m.Time})
	}
	return out
}

// logged reports whether the loop has logged the event of message m, for
// role to: a steer event with its text, since it was sent, that stands for
// no other message in used. It adds the one it finds to used, so that one
// event never stands for two messages with the same words.
func (a *App) logged(to string, m run.Message, used map[int]bool) bool {
	for i := len(a.tl.events) - 1; i >= 0; i-- {
		e := a.tl.events[i]
		if e.Time.Before(m.Time) {
			return false
		}
		if e.Kind == flow.KindSteer && e.Role == to && e.Text == m.Text && !used[i] {
			used[i] = true
			return true
		}
	}
	return false
}

// say flashes a line in the status bar: for a while, or, sticky, until
// another replaces it.
func (a *App) say(level chrome.StatusBarLevel, brief bool, format string, args ...any) {
	a.flash, a.flashLvl = fmt.Sprintf(format, args...), level
	a.flashEnd = time.Time{}
	if brief {
		a.flashEnd = a.now().Add(flashFor)
	}
}

// flashFor is how long a brief flash stays.
const flashFor = 8 * time.Second

// clearSticky clears a flash that stays until it is replaced: what it said
// about a mode no longer holds.
func (a *App) clearSticky() {
	if a.flashEnd.IsZero() {
		a.flash = ""
	}
}

func (a *App) key(msg tea.KeyPressMsg) tea.Cmd {
	k := msg.String()
	if k == "ctrl+c" && !a.modal.Active() {
		return a.ctrlC()
	}
	switch {
	case a.modal.Active():
		_, cmd := a.modal.Update(msg, a.modalDispatch)
		return cmd
	case a.command.Active():
		_, cmd := a.command.Update(msg, a.runCommand)
		return cmd
	case a.filter.Active():
		_, cmd := a.filter.Update(msg, a.onFilter)
		return cmd
	case a.typing:
		return a.inputKey(msg)
	}
	switch k {
	case chrome.KeyToggleHeader:
		a.chrome.ToggleHeader()
		return nil
	case chrome.KeyToggleCrumbs:
		a.chrome.ToggleCrumbs()
		return nil
	}
	if a.showHelp {
		a.showHelp = false // any other key closes the help
		return nil
	}
	switch k {
	case "?":
		a.showHelp = true
		return nil
	case ":":
		return a.command.Open()
	case "/":
		a.searching = a.detail != nil
		if a.searching {
			return a.filter.OpenWith(a.detail.view.SearchExpr())
		}
		return a.filter.OpenWith(a.log.expr)
	case "i":
		if a.mode == modeAnswering {
			return a.openPage()
		}
		return a.startTyping("")
	case "@":
		return a.startTyping("@")
	}
	if a.detail != nil {
		return a.detailKey(k)
	}
	switch k {
	case "tab", "shift+tab":
		if a.hideNav {
			a.say(chrome.LevelInfo, true, "The timeline is hidden: z shows it again.")
			return nil
		}
		a.focus = 1 - a.focus
	case "[", "]":
		d := 1
		if k == "[" {
			d = -1
		}
		if a.nav.turn(d) {
			a.selected()
		}
	case "w":
		a.log.wrap = !a.log.wrap
		a.log.reveal()
	case "t":
		a.toggleTools()
	case "u":
		a.toggleUsage()
	case "z":
		a.toggleNav()
	case "p":
		a.openTurnFile("prompt.md")
	case "r":
		a.openTurnFile("reply.md")
	case "f":
		a.openReview()
	case "esc":
		if a.log.expr != "" {
			a.filter.Clear()
			a.log.setFilter("")
		}
	case "q":
		return a.quitKey()
	default:
		if a.focus == focusNav {
			a.navKey(k)
		} else {
			return a.logKey(k)
		}
	}
	return nil
}

// navKey moves in the timeline; the log follows the selection.
func (a *App) navKey(k string) {
	half := max(a.nav.height/2, 1)
	switch k {
	case "j", "down":
		a.nav.move(1)
	case "k", "up":
		a.nav.move(-1)
	case "g", "home":
		a.nav.move(-len(a.nav.items))
	case "G", "end":
		a.nav.move(len(a.nav.items))
	case "ctrl+d", "ctrl+f", "pgdown":
		a.nav.move(half)
	case "ctrl+u", "ctrl+b", "pgup":
		a.nav.move(-half)
	case "h", "left":
		a.nav.collapse()
	case "l", "right":
		a.nav.expand()
	case "space":
		a.nav.toggle()
	case "enter":
		if it := a.nav.item(); it.g != nil && it.r == nil && !a.nav.leaf(it.g) {
			a.nav.toggle()
		} else {
			a.focus = focusLog
		}
		return
	default:
		return
	}
	a.selected()
}

// selected shows the selection's events in the log.
func (a *App) selected() { a.log.show(a.nav.selection()) }

func (a *App) logKey(k string) tea.Cmd {
	page := a.log.body()
	switch k {
	case "j", "down":
		a.log.move(1)
	case "k", "up":
		a.log.move(-1)
	case "g", "home":
		a.log.home()
	case "G", "end":
		a.log.end()
	case "ctrl+f", "pgdown":
		a.log.move(page)
	case "ctrl+b", "pgup":
		a.log.move(-page)
	case "ctrl+d":
		a.log.move(max(page/2, 1))
	case "ctrl+u":
		a.log.move(-max(page/2, 1))
	case "h", "left":
		a.log.scroll(-1)
	case "l", "right":
		a.log.scroll(1)
	case "0":
		a.log.left = 0
	case "$":
		a.log.left = a.log.overflow()
	case "enter":
		if i := a.log.current(); i >= 0 {
			// The questions the run waits on open on their page, to answer.
			if a.waitsOn(i) {
				return a.openPage()
			}
			a.detail = eventDetail(&a.st, a.dir, a.tl.events[i])
		}
	}
	return nil
}

func (a *App) detailKey(k string) tea.Cmd {
	switch k {
	case "esc", "q":
		if a.detail.view.SearchExpr() != "" && k == "esc" {
			a.detail.view.SetSearch("")
			return nil
		}
		a.detail = nil
	case "n":
		a.detail.view.NextMatch()
	case "N":
		a.detail.view.PrevMatch()
	default:
		a.detail.view.HandleScrollKey(k)
	}
	return nil
}

// onFilter filters the log, or searches the open text, as it is typed.
func (a *App) onFilter(v string) {
	if a.searching && a.detail != nil {
		a.detail.view.SetSearch(v)
		if v != "" {
			a.detail.view.NextMatch()
		}
		return
	}
	a.log.setFilter(v)
}

// startTyping gives the keys to the input line, with text typed.
func (a *App) startTyping(text string) tea.Cmd {
	a.typing = true
	if text != "" {
		a.input.setValue(a.input.value() + text)
	}
	return a.input.focus()
}

func (a *App) inputKey(msg tea.KeyPressMsg) tea.Cmd {
	switch msg.String() {
	case "esc":
		a.typing = false
		a.input.blur()
		if a.mode == modeFix {
			a.mode, a.fixing = modeNormal, nil
			a.input.setValue("")
			a.say(chrome.LevelInfo, true, "No fix: the run stays as it ended.")
		}
		return nil
	case ":":
		// On an empty line, a colon starts a command, as it does when the
		// line does not have the keys: after a Ctrl-C, :takeover and
		// :cancel are typed with the line open. Later in a line, it is
		// text.
		if a.input.value() == "" {
			return a.command.Open()
		}
	}
	if a.pageKey(msg.String()) {
		return nil
	}
	text, sent, cmd := a.input.key(msg)
	if sent && a.mode == modeFix {
		return tea.Batch(cmd, a.startFix(text))
	}
	if sent {
		a.submit(text)
	}
	return cmd
}

// consoleCommands are the line console's commands, which the TUI takes
// after : instead.
var consoleCommands = map[string]bool{"/cancel": true, "/exit": true, "/quit": true, "/takeover": true, "/help": true}

// submit acts on a line typed in the input line, as the line console acts on
// a line typed at its prompt.
func (a *App) submit(text string) {
	if f := strings.Fields(text); len(f) > 0 && consoleCommands[f[0]] {
		a.input.setValue(text)
		a.say(chrome.LevelWarn, true, "Commands go after a colon: press esc, then type :%s", strings.TrimPrefix(text, "/"))
		return
	}
	if a.state.Status == run.Ended {
		if text != "" {
			a.say(chrome.LevelError, true, "The run has ended: %s", a.state.Reason)
		}
		return
	}
	switch a.mode {
	case modeAnswering:
		a.answer(text)
		return
	case modeStopped:
		a.continueStopped(text)
		return
	}
	a.mode = modeNormal
	if text == "" {
		return
	}
	to := profile.Lead
	for _, r := range roles {
		if rest, ok := strings.CutPrefix(text, "@"+r); ok && (rest == "" || rest[0] == ' ') {
			to, text = r, strings.TrimSpace(rest)
		}
	}
	switch {
	case to == profile.Reviewer:
		a.say(chrome.LevelError, true, "The reviewer takes no messages: a review a person steered is no longer an independent sample.")
		return
	case to == profile.Sidekick && a.state.Bindings.Sidekick == nil:
		a.say(chrome.LevelError, true, "This run has no sidekick.")
		return
	case text == "":
		return
	}
	if !a.post(run.Message{Kind: run.MsgSteer, To: to, Text: text}) {
		return
	}
	switch {
	case (a.loopPID == 0 && !a.opts.Foreground) || (a.opts.Foreground && a.loopDone):
		// No loop reads inbox/ until the run goes on, so the note stays
		// for as long as the message waits there.
		a.queuedNote = fmt.Sprintf("→ %s: queued, since no loop runs the run. %s goes on with it, and the message goes at the top of the %s's next turn.",
			to, a.resumeWord(), to)
		a.say(chrome.LevelInfo, false, "%s", a.queuedNote)
	case a.running == to:
		a.say(chrome.LevelInfo, true, "→ %s: its turn stops, and goes on with your message", to)
	default:
		a.say(chrome.LevelInfo, true, "→ %s: the message waits at the top of its next turn", to)
	}
}

// continueStopped goes on with a stopped turn: with a message, or with only
// the note that it was stopped.
func (a *App) continueStopped(text string) {
	if text == "" {
		if a.post(run.Message{Kind: run.MsgContinue}) {
			a.mode = modeNormal
			a.say(chrome.LevelInfo, true, "The %s goes on.", a.stopped)
		}
		return
	}
	if a.stopped == profile.Reviewer {
		a.say(chrome.LevelError, true, "The reviewer takes no messages: press Enter on an empty line to continue its turn, or type :cancel.")
		return
	}
	if a.post(run.Message{Kind: run.MsgSteer, To: a.stopped, Text: text}) {
		a.mode = modeNormal
		a.say(chrome.LevelInfo, true, "The %s goes on with your message.", a.stopped)
	}
}

// post leaves a message for the loop in inbox/, wakes it, and lists a
// message for a role among the events, as queued.
func (a *App) post(m run.Message) bool {
	if err := a.dir.Post(m); err != nil {
		a.say(chrome.LevelError, true, "kingpin: %v", err)
		return false
	}
	a.nudge()
	a.syncQueued()
	return true
}

// nudge wakes a foreground loop: a message waits in inbox/.
func (a *App) nudge() {
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

// ctrlC stops the running turn, and a second one leaves, as at the line
// console. A TUI that watches a run, or whose loop has returned, leaves at
// once.
func (a *App) ctrlC() tea.Cmd {
	if a.handing.Load() {
		return nil // it was for the session that has the terminal
	}
	switch {
	case !a.opts.Foreground || a.loopDone:
		return tea.Quit
	case a.leaving:
		return nil
	case a.mode == modeStopped || a.mode == modeExit:
		return a.leave()
	case a.running != "":
		if !a.post(run.Message{Kind: run.MsgInterrupt}) {
			return nil
		}
		a.mode, a.stopped = modeStopped, a.running
		a.say(chrome.LevelWarn, false, "%s", stoppedHelp(a.stopped, true))
		// The input line takes the keys, as the console's prompt does: a
		// message, or Enter, goes on with the turn.
		return a.startTyping("")
	default:
		a.mode = modeExit
		a.say(chrome.LevelWarn, false, "No turn is running. Ctrl-C again leaves the run for kingpin resume.")
	}
	return nil
}

func stoppedHelp(role string, foreground bool) string {
	if role == profile.Reviewer {
		return "The reviewer's turn is stopped: Enter on an empty line continues it, or :cancel ends the run. The reviewer takes no messages. Ctrl-C again leaves the run for kingpin resume."
	}
	takeover := ""
	if foreground {
		takeover = ", :takeover hands it to you"
	}
	return fmt.Sprintf("The %s's turn is stopped: a message continues it with the message, Enter on an empty line continues it%s, and :cancel ends the run. Ctrl-C again leaves the run for kingpin resume.", role, takeover)
}

// leave leaves: in the foreground, it stops the loop, and the TUI ends once
// the loop has.
func (a *App) leave() tea.Cmd {
	if !a.opts.Foreground || a.loopDone {
		return tea.Quit
	}
	if !a.leaving {
		a.leaving = true
		a.say(chrome.LevelWarn, false, "Leaving: stopping the loop. kingpin resume goes on with the run.")
		if a.opts.Leave != nil {
			a.opts.Leave()
		}
	}
	return nil
}

// toggleTools hides the tool calls and their results in the events, or
// shows them again, and says which.
func (a *App) toggleTools() {
	a.log.setTools(!a.log.hideTools)
	if a.log.hideTools {
		a.say(chrome.LevelInfo, true, "Tool calls hidden: the events show what the workers say. t shows them again.")
	} else {
		a.say(chrome.LevelInfo, true, "Tool calls shown.")
	}
}

// toggleNav hides the timeline, which gives its width to the events, or
// shows it again, and says which. The events have the keys while it is
// hidden; [ and ] and the commands still move its selection.
func (a *App) toggleNav() {
	a.hideNav = !a.hideNav
	if a.hideNav {
		a.focus = focusLog
		a.say(chrome.LevelInfo, true, "Timeline hidden: the events take the whole width. z shows it again.")
	} else {
		a.say(chrome.LevelInfo, true, "Timeline shown.")
	}
}

// quitKey quits on q when quitting stops nothing.
func (a *App) quitKey() tea.Cmd {
	if !a.opts.Foreground || a.loopDone {
		return tea.Quit
	}
	a.say(chrome.LevelInfo, true, "The loop is running: :q leaves the run for kingpin resume, and Ctrl-C stops the running turn.")
	return nil
}

// runCommand runs a command typed after the colon.
func (a *App) runCommand(value string) (string, tea.Cmd) {
	f := strings.Fields(value)
	arg := ""
	if len(f) > 1 {
		arg = f[1]
	}
	n, numErr := strconv.Atoi(arg)
	switch f[0] {
	case "q", "quit", "exit", "q!":
		return "", a.leave()
	case "help", "?":
		a.showHelp = true
	case "cancel":
		a.confirmCancel()
	case "takeover":
		return a.takeoverCommand(arg)
	case "fix":
		return a.fixCommand(f[1:])
	case "dismiss":
		return a.dismissCommand(f[1:])
	case "resume":
		return a.resumeCommand(f[1:])
	case "merge":
		return a.mergeCommand(f[1:])
	case "continue":
		if a.mode != modeStopped {
			return "no turn is stopped", nil
		}
		a.continueStopped("")
	case "all":
		a.nav.selectID(allID)
		a.selected()
	case "round", "turn", "brief":
		if numErr != nil {
			return fmt.Sprintf(":%s takes a number", f[0]), nil
		}
		ok := false
		switch f[0] {
		case "round":
			ok = a.nav.selectGroup(fmt.Sprintf("round-%d", n))
		case "turn":
			ok = a.nav.selectID("t" + strconv.Itoa(n))
		case "brief":
			ok = a.nav.selectBrief(n)
		}
		if !ok {
			return fmt.Sprintf("the run has no %s %d yet", f[0], n), nil
		}
		a.selected()
	case flow.StepSetup, flow.StepClarify, flow.StepImplement, flow.StepPublish:
		if !a.nav.selectGroup(f[0]) {
			return fmt.Sprintf("the run has no %s step yet", f[0]), nil
		}
		a.selected()
	case "wrap":
		a.log.wrap = !a.log.wrap
	case "tools":
		a.toggleTools()
	case "usage":
		a.toggleUsage()
	case "timeline":
		a.toggleNav()
	default:
		return fmt.Sprintf("unknown command %q (try round 2, turn 3, brief 1, all, tools, takeover, fix, dismiss, merge, resume, cancel, q)", f[0]), nil
	}
	return "", nil
}

// dismissalID names a finding that a fix can reject, in :dismiss suggestions.
var dismissalID = regexp.MustCompile(`^R\d+-F\d+$`)

// dismissCommand accepts the lead's rejections of the findings a stopped fix
// rejected, after a person confirms it. It asks, then runs a new loop on the
// run, or gives the command that does when the view runs no loop.
func (a *App) dismissCommand(words []string) (string, tea.Cmd) {
	if a.opts.Foreground && !a.loopDone {
		return "the loop has not returned yet: try again in a moment", nil
	}
	if !a.opts.Foreground && a.loopPID != 0 {
		return fmt.Sprintf("a loop runs the run (pid %d)", a.loopPID), nil
	}
	if flow.CanDismiss(a.state) != "" {
		return fmt.Sprintf(":dismiss accepts the lead's rejections only after its fix of a review's findings made no commit and stopped the run, and run %s did not stop that way", a.state.Handle()), nil
	}
	if len(words) == 0 {
		all, err := flow.PickDismissed(a.dir, a.state, []string{"all"})
		if err != nil {
			return err.Error(), nil
		}
		findings := make([]review.Finding, len(all))
		for i, rf := range all {
			findings[i] = rf.Finding
		}
		return ":dismiss takes the findings the lead rejected, or all: " + flow.ListFindings(findings), nil
	}
	picked, err := flow.PickDismissed(a.dir, a.state, flow.SplitPicks(strings.Join(words, " ")))
	if err != nil {
		return err.Error(), nil
	}
	ids := make([]string, len(picked))
	for i, rf := range picked {
		ids[i] = rf.Finding.ID
	}
	if a.opts.Dismiss == nil {
		return fmt.Sprintf("a dismissal needs a loop to run it: kingpin resume --run %s --dismiss %s", a.state.Handle(), strings.Join(ids, ",")), nil
	}
	a.ask(dismissPrompt(a.state.Rejected.Round, picked), "Dismiss", func() (string, tea.Cmd) {
		return "", a.startDismiss(ids)
	})
	return "", nil
}

// dismissPrompt is the question a :dismiss asks before it accepts a
// rejection. tuikit joins every line with strings.Fields, so it is one
// paragraph.
func dismissPrompt(round int, picked []flow.RejectedFinding) string {
	items := make([]string, len(picked))
	for i, rf := range picked {
		what := cutAt(strings.TrimSuffix(oneLine(rf.Finding.What), "."), 80)
		reason := cutAt(strings.TrimSuffix(oneLine(rf.Reason), "."), 80)
		sep := ". "
		if strings.HasSuffix(what, "…") {
			sep = " "
		}
		item := fmt.Sprintf("%s [%s] %s%sThe lead: %s", rf.Finding.ID, rf.Finding.Severity, what, sep, reason)
		if !strings.HasSuffix(item, "…") {
			item += "."
		}
		items[i] = item
	}
	if len(picked) == 1 {
		return fmt.Sprintf("Dismiss this finding of round %d's review, which the lead rejected? %s kingpin records that you accept the rejection, and round %d's review step decides again.", round, items[0], round)
	}
	return fmt.Sprintf("Dismiss these findings of round %d's review, which the lead rejected? %s kingpin records that you accept each rejection, and round %d's review step decides again.", round, strings.Join(items, " "), round)
}

// cutAt cuts s to n runes at the last space before the limit, ending with
// "…", or returns s unchanged when it is no longer.
func cutAt(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	cut := 0
	for i := 0; i < n && i < len(r); i++ {
		if r[i] == ' ' {
			cut = i
		}
	}
	if cut == 0 {
		cut = n
	}
	return string(r[:cut]) + "…"
}

// startDismiss asks for a new loop on the run after a dismissal, off the
// event loop. From now on the view counts a loop as running.
func (a *App) startDismiss(ids []string) tea.Cmd {
	dismiss := a.opts.Dismiss
	a.loopDone, a.loopErr = false, nil
	a.syncQueued()
	said := "Dismissing " + strings.Join(ids, ", ")
	if c := a.carried(); c != "" {
		said += ", with " + c
	}
	a.say(chrome.LevelInfo, false, "%s…", said)
	return func() tea.Msg {
		said, err := dismiss(ids)
		return loopStartedMsg{cmd: "dismiss", said: said, err: err}
	}
}

// suggestCommands completes what is typed after the colon.
func (a *App) suggestCommands(string) []string {
	s := []string{"cancel", "help", "quit", "wrap", "tools", "usage", "timeline", "all"}
	if a.state.Status == run.Ended && a.state.Ready && a.state.Merged == nil {
		s = append(s, "fix", "merge")
	}
	if a.state.Status != run.Ended && (a.loopDone || (!a.opts.Foreground && a.loopPID == 0)) {
		s = append(s, a.resumeArgs())
	}
	if flow.CanDismiss(a.state) == "" && (a.loopDone || (!a.opts.Foreground && a.loopPID == 0)) {
		s = append(s, "dismiss all")
		if a.state.Rejected != nil {
			for _, it := range a.state.Rejected.Items {
				if dismissalID.MatchString(it.Item) {
					s = append(s, "dismiss "+it.Item)
				}
			}
		}
	}
	if a.opts.Foreground {
		s = append(s, "takeover lead")
		if a.state.Bindings.Sidekick != nil {
			s = append(s, "takeover sidekick")
		}
	}
	if a.mode == modeStopped {
		s = append(s, "continue")
	}
	for _, g := range a.tl.groups {
		if g.round > 0 {
			s = append(s, fmt.Sprintf("round %d", g.round))
		} else {
			s = append(s, g.key)
		}
	}
	for _, r := range a.tl.turnRows() {
		s = append(s, fmt.Sprintf("turn %d", r.turn))
		if r.role == profile.Sidekick && r.task > 0 {
			s = append(s, fmt.Sprintf("brief %d", r.task))
		}
	}
	return s
}

// suggestInput completes the input line: a role to address, or an answer's
// options, or, for a question with none, the lead's recommendation.
func (a *App) suggestInput(string) []string {
	if a.mode == modeFix {
		return nil
	}
	if a.mode == modeAnswering {
		i := a.asking()
		if i < 0 {
			return nil
		}
		q := a.pending.Questions[i]
		var s []string
		for k := range q.Options {
			s = append(s, q.Option(k))
		}
		if len(s) == 0 && strings.TrimSpace(q.Recommendation) != "" {
			s = append(s, strings.TrimSpace(q.Recommendation))
		}
		return s
	}
	s := []string{"@lead "}
	if a.state.Bindings.Sidekick != nil {
		s = append(s, "@sidekick ")
	}
	return s
}

// syncInput names what Enter on the input line does, and turns the spinner
// before the prompt while the role it names works.
func (a *App) syncInput() {
	p, spin := "kingpin> ", ""
	ph := "press i to message the lead"
	if a.typing {
		ph = "a message for the lead; @sidekick for the sidekick"
	}
	switch {
	case a.mode == modeFix:
		p = "fix> "
		ph = "what the lead is to do, or Enter on an empty line, starts the fix; esc drops it"
	case a.state.Status == run.Ended:
		ph = "the run has ended"
	case a.asking() >= 0:
		i := a.asking()
		q := a.pending.Questions[i]
		p = fmt.Sprintf("answer %d> ", i+1)
		switch {
		case !a.typing:
			ph = "press i to answer"
		case a.choice >= 0:
			ph = fmt.Sprintf("enter takes %s; ↑/↓ choose; or type a letter or your own words", status.Letter(a.choice))
		case len(q.Options) > 0:
			ph = "enter takes the recommendation; ↑/↓ choose; or type a letter or your own words"
		default:
			ph = "your own words; enter takes the recommendation: " + oneLine(q.Recommendation)
		}
	case a.reviewing():
		p = "send> "
		ph = "enter sends your answers; shift-tab goes back to change one"
		if !a.typing {
			ph = "press i, then enter, to send your answers"
		}
	case a.mode == modeStopped:
		p = a.stopped + " (stopped)> "
		ph = "a message continues the turn; Enter on an empty line continues it"
	case a.running != "":
		p = a.running + "> "
		if a.turnRole() != "" {
			spin = spinFrames[a.spinFrame]
		}
	}
	a.input.setPrompt(p)
	a.input.setSpin(spin)
	a.input.in.Placeholder = ph
}

// confirmCancel asks before it ends the run. The run ends off the event
// loop: with no loop to ask, ending it removes the worktree, which takes git
// a moment.
func (a *App) confirmCancel() {
	a.ask(fmt.Sprintf("End run %s? It cannot be resumed after.", a.state.Handle()), "End the run", func() (string, tea.Cmd) {
		cancel := a.opts.Cancel
		if cancel == nil {
			return "kingpin cannot cancel this run from here", nil
		}
		a.say(chrome.LevelInfo, false, "Ending the run…")
		return "", func() tea.Msg {
			said, err := cancel()
			return canceledMsg{said: said, err: err}
		}
	})
}

func (a *App) ask(prompt, ok string, onYes func() (string, tea.Cmd)) {
	a.onModal = onYes
	a.modal.Open(prompt, chrome.ModalOpts{Title: "Confirm", OkLabel: ok, CancelLabel: "Cancel"})
}

func (a *App) modalDispatch(yes bool) (string, tea.Cmd) {
	f := a.onModal
	a.onModal = nil
	if yes && f != nil {
		return f()
	}
	return "", nil
}

// takeoverCommand asks the loop to hand the terminal to a role's session.
func (a *App) takeoverCommand(role string) (string, tea.Cmd) {
	if !a.opts.Foreground {
		return "a takeover needs the terminal that runs the loop: kingpin ship, review or resume", nil
	}
	if a.loopDone {
		// A request now would wait in inbox/ for a later loop to act on.
		return "the loop has returned, so no session runs to take over", nil
	}
	if role == "" {
		switch {
		case a.mode == modeStopped:
			role = a.stopped
		case a.running != "":
			role = a.running
		default:
			role = profile.Lead
		}
	}
	if role != profile.Lead && role != profile.Sidekick {
		return "takeover takes lead or sidekick: the reviewer cannot be taken over", nil
	}
	if !a.post(run.Message{Kind: run.MsgTakeover, To: role}) {
		return "", nil
	}
	if a.mode == modeStopped {
		a.mode = modeNormal
	}
	a.say(chrome.LevelInfo, true, "Handing the terminal to the %s's session…", role)
	return "", nil
}

// fixCommand picks findings of the run's last review for its lead to fix,
// after a ready verdict, or none, and opens the input line for what else the
// lead is to do: a request that it answers for. Whether the PR conflicts with
// its base branch is for the reopen to find out, on GitHub. In a view that
// runs no loop, it gives the command that does.
func (a *App) fixCommand(words []string) (string, tea.Cmd) {
	if a.merging {
		return "the merge is under way", nil
	}
	if a.loopDone && a.state.Status != run.Ended && a.opts.Resume != nil {
		return fmt.Sprintf("run %s has not ended, so there is nothing to reopen: %s goes on with it", a.state.Handle(), a.resumeWord()), nil
	}
	if why := flow.CanReopen(a.state); why != "" {
		return why, nil
	}
	picked, err := flow.PickFindings(a.dir, a.state, flow.SplitPicks(strings.Join(words, " ")))
	if err != nil {
		return err.Error(), nil
	}
	ids := make([]string, len(picked))
	for i, f := range picked {
		ids[i] = f.ID
	}
	if a.opts.Fix == nil {
		pick := strings.Join(ids, ",")
		if pick == "" {
			pick = "none"
		}
		return fmt.Sprintf("a fix needs a loop to run it: kingpin resume --run %s --fix %s --message '<what the lead is to do>'", a.state.Handle(), pick), nil
	}
	if !a.loopDone {
		return "the loop has not returned yet: try again in a moment", nil
	}
	a.mode, a.fixing = modeFix, ids
	if len(picked) == 0 {
		who := "the PR"
		if a.state.NoPR() {
			who = "the branch"
		}
		a.say(chrome.LevelInfo, false, "Fix: type what the lead is to do. Enter on an empty line reopens the run only if %s conflicts with %s, for the lead to merge it in. esc drops it.", who, a.state.Base)
	} else {
		a.say(chrome.LevelInfo, false, "Fix %s: type anything else the lead is to do, or press Enter on an empty line to reopen the run. esc drops it.", flow.ListFindings(picked))
	}
	return "", a.startTyping("")
}

// startFix reopens the run with the findings :fix picked, off the event
// loop: it reads the PR on GitHub, or origin's branch for a run with no PR, or
// the local branch for a run with no remote, and makes the worktree again,
// which takes a moment. From now on the view counts a loop as running, as
// startResume says.
func (a *App) startFix(message string) tea.Cmd {
	fix, ids := a.opts.Fix, a.fixing
	a.mode, a.fixing = modeNormal, nil
	a.typing = false
	a.input.blur()
	a.loopDone, a.loopErr = false, nil
	a.say(chrome.LevelInfo, false, "Reopening the run…")
	return func() tea.Msg {
		said, err := fix(ids, message)
		return loopStartedMsg{cmd: "fix", said: said, err: err}
	}
}

// mergeCommand asks, then merges the PR of a run that ended ready, or the
// branch of a run with no PR, once the view's loop has returned. A view that
// runs no loop gives the command that does.
func (a *App) mergeCommand(words []string) (string, tea.Cmd) {
	st := a.state
	noPR := st.NoPR()
	switch {
	case len(words) > 0:
		if noPR {
			return ":merge takes nothing: a run with no pull request merges with a merge commit", nil
		}
		return ":merge takes nothing: it merges by your own default method on GitHub", nil
	case a.merging:
		return "the merge is under way", nil
	case st.Status != run.Ended && a.loopDone && a.opts.Resume != nil:
		what := "PR"
		if noPR {
			what = "branch"
		}
		return fmt.Sprintf("run %s has not ended: a %s is merged once a review finds it ready, and %s goes on with the run", st.Handle(), what, a.resumeWord()), nil
	}
	if why := flow.CanMerge(st); why != "" {
		return why, nil
	}
	if a.opts.Merge == nil {
		if noPR {
			text := fmt.Sprintf("kingpin watch runs no loop, so it does not merge. These commands merge %s as round %d's review read it, at %s, with a merge commit. Run them in the primary checkout, `%s`; kingpin records nothing.\n\n```sh\n%s\n```\n",
				st.Branch, st.Round, shortSHA(st.Reviewed), st.Repo, flow.MergeByHand(st))
			a.detail = newDetail(&a.st, "merge by hand", "merge", markdownText(&a.st, text))
			a.say(chrome.LevelInfo, false, "a merge needs the view that runs the run's loop: the commands that merge by hand are open")
			return "", nil
		}
		return fmt.Sprintf("a merge needs the view that runs the run's loop: gh pr merge %s --match-head-commit %s", st.PR.URL, st.Reviewed), nil
	}
	if !a.loopDone {
		return "the loop has not returned yet: try again in a moment", nil
	}
	if st.Local() {
		how := fmt.Sprintf("moves %s to the merge commit", st.Base)
		if a.opts.BaseCheckout != nil {
			// git worktree list takes milliseconds, so it runs here to name
			// the worktree in the dialog.
			checkout, err := a.opts.BaseCheckout()
			if err != nil {
				return fmt.Sprintf("listing the worktrees to merge into %s failed: %v", st.Base, err), nil
			}
			if checkout != "" {
				how = fmt.Sprintf("fast-forwards %s in %s to the merge commit", st.Base, checkout)
			}
		}
		a.ask(fmt.Sprintf("Merge %s into %s? kingpin merges only %s, the commit round %d's review read, and %s.",
			st.Branch, st.Base, shortSHA(st.Reviewed), st.Round, how), "Merge", a.startMerge)
		return "", nil
	}
	if noPR {
		a.ask(fmt.Sprintf("Merge %s into %s on origin? kingpin merges only %s, the commit round %d's review read, and pushes the merge commit to origin.",
			st.Branch, st.Base, shortSHA(st.Reviewed), st.Round), "Merge", a.startMerge)
		return "", nil
	}
	a.ask(fmt.Sprintf("Merge PR #%d into %s? GitHub merges it only at %s, the commit round %d's review read.",
		st.PR.Number, st.Base, shortSHA(st.Reviewed), st.Round), "Merge", a.startMerge)
	return "", nil
}

// refused shows the error of a merge that failed after its confirmation, or of
// a fix or dismissal whose loop failed to start after its request was typed,
// whole in a detail, as well as in the flash, which is one row cut to the
// terminal's width: a refusal can end with the git command that puts origin's
// branch back. A refusal that mergeCommand, fixCommand or dismissCommand
// returns becomes the command bar's error, which View draws in the same
// one-row status line, and opens no detail.
func (a *App) refused(cmd string, err error) {
	a.say(chrome.LevelError, false, "%s: %v", cmd, err)
	a.detail = newDetail(&a.st, cmd+" refused", cmd, func(width int) []string {
		return wrapAtSpaces(safeTabs(err.Error()), width)
	})
}

// wrapAtSpaces lays text out at width cells, breaking each line only at
// spaces, never at a hyphen as ansi.Wordwrap does, so a git command's
// arguments stay whole; a word longer than width stays whole for the viewport
// to wrap.
func wrapAtSpaces(text string, width int) []string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		if ansi.StringWidth(line) <= width {
			out = append(out, line)
			continue
		}
		cur := ""
		for _, word := range strings.Fields(line) {
			switch {
			case cur == "":
				cur = word
			case ansi.StringWidth(cur)+1+ansi.StringWidth(word) <= width:
				cur += " " + word
			default:
				out = append(out, cur)
				cur = word
			}
		}
		out = append(out, cur)
	}
	return out
}

// startMerge merges off the event loop: it asks GitHub for a PR, or makes
// and pushes a merge commit for a branch, which takes a moment.
func (a *App) startMerge() (string, tea.Cmd) {
	merge := a.opts.Merge
	a.merging = true
	if a.state.NoPR() {
		a.say(chrome.LevelInfo, false, "Merging the branch…")
	} else {
		a.say(chrome.LevelInfo, false, "Merging the PR…")
	}
	return "", func() tea.Msg {
		said, err := merge()
		return mergedMsg{said: said, err: err}
	}
}

// shortSHA is a commit's ID cut to 10 characters, as kingpin's events give
// it.
func shortSHA(sha string) string {
	if len(sha) > 10 {
		return sha[:10]
	}
	return sha
}

// resumeCommand goes on with a run that has not ended, as kingpin resume
// does, once the view's loop has returned: a new loop runs the run, in this
// process. A number is the run's new --max-rounds. With none, a run that
// stopped at --max-rounds gets one more round, and any other keeps its
// limit. A view that runs no loop gives the command that does.
func (a *App) resumeCommand(words []string) (string, tea.Cmd) {
	st := a.state
	switch {
	case st.Status == run.Ended && st.Ready:
		return fmt.Sprintf("run %s has ended ready to merge: :fix reopens it, for its lead to fix findings of its last review, do what you ask, or merge %s in", st.Handle(), st.Base), nil
	case st.Status == run.Ended:
		return fmt.Sprintf("run %s has ended (%s), so nothing goes on with it", st.Handle(), st.Reason), nil
	case a.opts.Foreground && !a.loopDone:
		return "the loop is running the run: :resume goes on with it once the loop has returned", nil
	case !a.opts.Foreground && a.loopPID != 0:
		return fmt.Sprintf("a loop runs the run (pid %d)", a.loopPID), nil
	case len(words) > 1:
		return ":resume takes one number: the run's new --max-rounds", nil
	}
	rounds := st.ResumeRounds
	if len(words) == 1 {
		n, err := strconv.Atoi(words[0])
		switch {
		case err != nil || n < 1:
			return fmt.Sprintf(":resume takes the run's new --max-rounds, a number above 0, not %q", words[0]), nil
		case n < st.ResumeRounds:
			return fmt.Sprintf("round %d's review stopped the run at --max-rounds %d: :resume %d or more goes on",
				st.Round, st.Limits.MaxRounds, st.ResumeRounds), nil
		}
		rounds = n
	}
	if a.opts.Resume == nil {
		cmd := "kingpin resume --run " + st.Handle()
		if rounds > 0 {
			cmd += fmt.Sprintf(" --max-rounds %d", rounds)
		}
		return "a resume needs a loop to run it: " + cmd, nil
	}
	return "", a.startResume(rounds)
}

// startResume asks for a new loop on the run, off the event loop. From now
// on the view counts a loop as running: one that stops at once can return
// before the answer arrives, and its return must not be lost.
func (a *App) startResume(rounds int) tea.Cmd {
	resume := a.opts.Resume
	a.loopDone, a.loopErr = false, nil
	said := "Resuming the run"
	if rounds > 0 && rounds != a.state.Limits.MaxRounds {
		said += fmt.Sprintf(" at --max-rounds %d", rounds)
	}
	a.syncQueued()
	if c := a.carried(); c != "" {
		said += ", with " + c
	}
	a.say(chrome.LevelInfo, false, "%s…", said)
	return func() tea.Msg {
		said, err := resume(rounds)
		return loopStartedMsg{cmd: "resume", said: said, err: err}
	}
}

// carried says which messages a new loop puts in the workers' next prompts:
// the ones queued in inbox/, and the ones an earlier loop read and kept for a
// turn that had not come. It is "" when there are none.
func (a *App) carried() string {
	n := map[string]int{}
	for _, e := range a.log.queued {
		n[e.Role]++
	}
	for role, ms := range a.state.Queued {
		n[role] += len(ms)
	}
	var parts []string
	for _, role := range roles {
		switch {
		case n[role] == 0:
		case len(parts) == 0:
			parts = append(parts, fmt.Sprintf("%s for the %s", plural(n[role], "message", "messages"), role))
		default:
			parts = append(parts, fmt.Sprintf("%d for the %s", n[role], role))
		}
	}
	return strings.Join(parts, " and ")
}

// resumeArgs is the view's resume command for the run: with the
// --max-rounds that a run stopped at that limit needs.
func (a *App) resumeArgs() string {
	if n := a.state.ResumeRounds; n > 0 {
		return fmt.Sprintf("resume %d", n)
	}
	return "resume"
}

// resumeWord is what goes on with the run once no loop runs it: :resume in a
// view that can start a loop, and kingpin resume otherwise.
func (a *App) resumeWord() string {
	if a.opts.Resume == nil {
		return flow.ResumeCommand(a.state)
	}
	return ":" + a.resumeArgs()
}

// takeover hands the terminal to a session until it exits.
func (a *App) takeover(m takeoverMsg) tea.Cmd {
	a.handing.Store(true)
	h := &handover{ctx: m.ctx, argv: m.argv, dir: m.dir}
	return tea.Exec(h, func(err error) tea.Msg { return takeoverDoneMsg{err: err, done: m.done} })
}

// handover runs a session's own interface on the terminal.
type handover struct {
	ctx            context.Context
	argv           []string
	dir            string
	stdin          io.Reader
	stdout, stderr io.Writer
}

func (h *handover) SetStdin(r io.Reader)  { h.stdin = r }
func (h *handover) SetStdout(w io.Writer) { h.stdout = w }
func (h *handover) SetStderr(w io.Writer) { h.stderr = w }

func (h *handover) Run() error {
	if len(h.argv) == 0 {
		return errors.New("the session has no command to open it")
	}
	fmt.Fprintf(h.stdout, "\n--- %s, in %s. Exit it to give the terminal back to kingpin. ---\n", strings.Join(h.argv, " "), h.dir)
	cmd := exec.CommandContext(h.ctx, h.argv[0], h.argv[1:]...)
	cmd.Dir = h.dir
	cmd.Stdin, cmd.Stdout, cmd.Stderr = h.stdin, h.stdout, h.stderr
	return cmd.Run()
}

// outcome is the view's line as its loop returns: how the run ended, or
// what goes on with it.
func (a *App) outcome() string {
	st := a.state
	switch {
	case st.Status == run.Ended && st.Ready && st.Merged == nil && (a.opts.Merge != nil || a.opts.Fix != nil):
		// The ways on come first, as after a stop: the reason is often
		// longer than the screen is wide, and the header shows it too.
		var ways []string
		if a.opts.Merge != nil {
			if st.NoPR() {
				ways = append(ways, ":merge merges the branch")
			} else {
				ways = append(ways, ":merge merges the PR")
			}
		}
		if a.opts.Fix != nil {
			ways = append(ways, ":fix reopens it for the lead")
		}
		return fmt.Sprintf("The run ended ready. %s, and :q quits. %s.", strings.Join(ways, ", "), upperFirst(st.Reason))
	case st.Status == run.Ended && st.Ready:
		return st.Reason + ". :q quits."
	case st.Status == run.Ended:
		return "The run ended: " + st.Reason + ". :q quits."
	case a.loopErr != nil && !errors.Is(a.loopErr, context.Canceled):
		// What goes on with the run comes before the error, which can be
		// long: the screen's edge cuts the end of the line.
		return fmt.Sprintf("The loop failed. %s goes on with the run, and :q quits. The error: %v.", a.resumeWord(), a.loopErr)
	case flow.CanDismiss(st) == "" && a.opts.Dismiss != nil:
		return fmt.Sprintf("The run stopped. :dismiss <findings|all> accepts the lead's rejections, %s sends them back to the lead, and :q quits. Why: %s.", a.resumeWord(), st.Reason)
	}
	// The reason is often longer than the screen is wide, and the header
	// shows it too, so it comes last.
	return fmt.Sprintf("The run stopped. %s goes on with it, and :q quits. Why: %s.", a.resumeWord(), st.Reason)
}

func numbers(idx []int) string {
	if len(idx) == 1 {
		return fmt.Sprintf("question %d", idx[0]+1)
	}
	var s []string
	for _, i := range idx {
		s = append(s, strconv.Itoa(i+1))
	}
	return "questions " + strings.Join(s[:len(s)-1], ", ") + " and " + s[len(s)-1]
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// upperFirst is s with its first letter in upper case, to start a sentence.
func upperFirst(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(r)) + s[n:]
}
