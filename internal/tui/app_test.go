package tui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/jvinet/kingpin/internal/flow"
	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/profile"
	"github.com/jvinet/kingpin/internal/run"
)

// quits says whether a command quits the program.
func quits(cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	_, ok := cmd().(tea.QuitMsg)
	return ok
}

// drain runs a command and every command its messages answer with, as the
// program would, until none is left. A command that waits for a message from
// outside, such as the next event, must not be passed.
func drain(a *App, cmd tea.Cmd) {
	for cmd != nil {
		msg := cmd()
		if b, ok := msg.(tea.BatchMsg); ok {
			for _, c := range b {
				drain(a, c)
			}
			return
		}
		if msg == nil {
			return
		}
		cmd = update(a, msg)
	}
}

// update sends a message, and returns the command the TUI answers with.
func update(a *App, msg tea.Msg) tea.Cmd {
	_, cmd := a.Update(msg)
	return cmd
}

// steers are the messages the TUI left for roles, as "role: text".
func steers(ms []run.Message) []string {
	var out []string
	for _, m := range ms {
		if m.Kind == run.MsgSteer {
			out = append(out, m.To+": "+m.Text)
		}
	}
	return out
}

// A line typed at the bottom goes to the lead, or to the role it names.
func TestTheInputLineMessagesARole(t *testing.T) {
	f := newFixture(t).running()
	a := f.app(true, 120, 40)
	press(a, "i")
	typeIn(a, "keep the old API")
	press(a, "enter")
	typeIn(a, "@sidekick run the race tests")
	press(a, "enter")
	typeIn(a, "@reviewer look again")
	press(a, "enter")
	if !strings.Contains(a.flash, "reviewer takes no messages") {
		t.Errorf("@reviewer: flash %q", a.flash)
	}
	want := []string{"lead: keep the old API", "sidekick: run the race tests"}
	if got := steers(f.inbox()); !slices.Equal(got, want) {
		t.Errorf("inbox %q, want %q", got, want)
	}
	// Up recalls what was sent.
	press(a, "up")
	if got := a.input.value(); got != "@reviewer look again" {
		t.Errorf("up: %q", got)
	}
	press(a, "up", "up", "down")
	if got := a.input.value(); got != "@sidekick run the race tests" {
		t.Errorf("up, up, up, down: %q", got)
	}
	// Esc gives the keys back to the panes; what was typed stays.
	press(a, "esc", "j")
	if a.typing || a.input.value() != "@sidekick run the race tests" {
		t.Errorf("after esc: typing %v, line %q", a.typing, a.input.value())
	}
}

func TestARunWithNoSidekickRefusesItMessages(t *testing.T) {
	f := newFixture(t)
	f.st.Bindings.Sidekick = nil
	f.save()
	f.running()
	a := f.app(true, 120, 40)
	press(a, "@")
	typeIn(a, "sidekick hello")
	press(a, "enter")
	if len(f.inbox()) != 0 || !strings.Contains(a.flash, "no sidekick") {
		t.Errorf("inbox %v, flash %q", f.inbox(), a.flash)
	}
}

// The lead's questions are answered one at a time; an empty answer takes
// the recommendation, and the answers go together after the last, once
// Enter on an empty line sends them.
func TestAnsweringTheLeadsQuestions(t *testing.T) {
	f := newFixture(t).asking()
	a := f.app(true, 120, 40)
	if a.mode != modeAnswering || !strings.Contains(a.flash, "The lead asks questions 1 and 2: press i to answer them.") {
		t.Fatalf("mode %d, flash %q", a.mode, a.flash)
	}
	press(a, "i")
	if p := a.input.in.Prompt; p != "answer 1> " {
		t.Errorf("prompt %q", p)
	}
	if title := ansi.Strip(a.inputTitle()); title != "1. Keep the old API?" {
		t.Errorf("title %q", title)
	}
	// The options and the recommendation complete what is typed.
	typeIn(a, "dr")
	press(a, "tab")
	if got := a.input.value(); got != "drop it" {
		t.Errorf("completed %q", got)
	}
	press(a, "enter")
	if len(f.inbox()) != 0 {
		t.Fatalf("sent before the last answer: %v", f.inbox())
	}
	if p := a.input.in.Prompt; p != "answer 2> " {
		t.Errorf("prompt %q", p)
	}
	press(a, "enter")
	if len(f.inbox()) != 0 {
		t.Fatalf("sent before Enter sent them: %v", f.inbox())
	}
	if p, title := a.input.in.Prompt, ansi.Strip(a.inputTitle()); p != "send> " || !strings.HasPrefix(title, "Send your answers?") {
		t.Errorf("prompt %q, title %q", p, title)
	}
	press(a, "enter")
	ms := f.inbox()
	if len(ms) != 1 || ms[0].Kind != run.MsgAnswers || ms[0].Questions != 1 {
		t.Fatalf("inbox %+v", ms)
	}
	want := []run.Answer{{Answer: "drop it"}, {Answer: "", Default: true}}
	if !slices.Equal(ms[0].Answers, want) {
		t.Errorf("answers %+v, want %+v", ms[0].Answers, want)
	}
	if a.mode != modeNormal || a.input.in.Prompt != "kingpin> " {
		t.Errorf("after the answers: mode %d, prompt %q", a.mode, a.input.in.Prompt)
	}
}

// The options of a question, and its recommendation, are offered once each.
func TestAnswerSuggestions(t *testing.T) {
	a := newFixture(t).asking().app(true, 120, 40)
	if got, want := a.suggestInput(""), []string{"keep it", "drop it"}; !slices.Equal(got, want) {
		t.Errorf("suggestions %q, want %q", got, want)
	}
}

// Ctrl-C stops the running turn; then a message continues it, and a second
// Ctrl-C leaves.
func TestCtrlCInTheForeground(t *testing.T) {
	f := newFixture(t).running()
	left := 0
	a := New(Options{Dir: f.dir, Foreground: true, Leave: func() { left++ }})
	a.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	if quits(update(a, keyMsg("ctrl+c"))) {
		t.Fatal("the first Ctrl-C quit")
	}
	ms := f.inbox()
	if len(ms) != 1 || ms[0].Kind != run.MsgInterrupt || a.mode != modeStopped || a.stopped != profile.Lead {
		t.Fatalf("inbox %+v, mode %d, stopped %q", ms, a.mode, a.stopped)
	}
	if p := a.input.in.Prompt; p != "lead (stopped)> " || !a.typing {
		t.Errorf("prompt %q, the input line has the keys: %v", p, a.typing)
	}
	typeIn(a, "use the new client: v2")
	press(a, "enter")
	if got := steers(f.inbox()); !slices.Equal(got, []string{"lead: use the new client: v2"}) {
		t.Errorf("inbox %q", got)
	}
	// The loop goes on with it, and a new turn starts.
	f.log(harness.Event{Kind: flow.KindTurnEnd, Turn: 1, Role: profile.Lead, Text: "stopped: a person's message"})
	f.log(harness.Event{Kind: flow.KindTurn, Turn: 2, Role: profile.Lead, Text: "Clarify: read the issue"})
	a.Update(changedMsg{})
	if a.mode != modeNormal || a.running != profile.Lead {
		t.Errorf("after the new turn: mode %d, running %q", a.mode, a.running)
	}
	press(a, "ctrl+c", "ctrl+c")
	if left != 1 || !a.leaving {
		t.Errorf("two Ctrl-Cs: left %d times, leaving %v", left, a.leaving)
	}
	// The view ends once the loop has.
	if !quits(update(a, loopDoneMsg{err: errors.New("context canceled")})) {
		t.Error("the loop returned while leaving, and the view stayed")
	}
}

// While a session has the terminal, a Ctrl-C is the session's: the SIGINT
// that kingpin gets too sends the TUI nothing, and one already on its way
// stops nothing when it arrives.
func TestCtrlCDuringATakeoverIsTheSessions(t *testing.T) {
	f := newFixture(t).running()
	a := New(Options{Dir: f.dir, Foreground: true})
	a.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	a.handing.Store(true)
	sent := make(chan struct{})
	go func() {
		a.Interrupt()
		close(sent)
	}()
	select {
	case <-sent:
	case m := <-a.msgs: // Interrupt sends on an unbuffered channel: it returns only once this takes it
		t.Errorf("a Ctrl-C during a takeover sent %T", m)
	}
	if update(a, interruptMsg{}) != nil || update(a, keyMsg("ctrl+c")) != nil || len(f.inbox()) != 0 || a.mode != modeNormal {
		t.Errorf("a Ctrl-C during a takeover: inbox %v, mode %d", f.inbox(), a.mode)
	}
}

// With no turn running, a first Ctrl-C warns, and a second leaves.
func TestCtrlCWithNoTurnRunning(t *testing.T) {
	f := newFixture(t).asking()
	left := 0
	a := New(Options{Dir: f.dir, Foreground: true, Leave: func() { left++ }})
	a.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	press(a, "ctrl+c")
	if a.mode != modeExit || left != 0 || len(f.inbox()) != 0 {
		t.Fatalf("mode %d, left %d, inbox %v", a.mode, left, f.inbox())
	}
	press(a, "ctrl+c")
	if left != 1 {
		t.Errorf("left %d times", left)
	}
}

// Watching a run, Ctrl-C and q leave the view, and touch nothing.
func TestCtrlCLeavesAWatch(t *testing.T) {
	f := newFixture(t).running()
	for _, k := range []string{"ctrl+c", "q"} {
		a := f.app(false, 120, 40)
		if !quits(update(a, keyMsg(k))) {
			t.Errorf("%s did not quit", k)
		}
	}
	if len(f.inbox()) != 0 {
		t.Errorf("inbox %v", f.inbox())
	}
}

// When the foreground loop returns, the view stays open on how the run came
// out, and q leaves it.
func TestTheViewOutlivesTheLoop(t *testing.T) {
	f := newFixture(t).shipRun()
	a := f.app(true, 120, 40)
	if quits(update(a, keyMsg("q"))) {
		t.Fatal("q quit while the loop runs")
	}
	if quits(update(a, loopDoneMsg{})) {
		t.Fatal("the view closed when the loop returned")
	}
	if !strings.Contains(a.flash, "ready to merge: https://github.com/o/r/pull/9.") || !strings.Contains(a.flash, ":q quits") {
		t.Errorf("flash %q", a.flash)
	}
	if !quits(update(a, keyMsg("q"))) {
		t.Error("q did not quit after the loop returned")
	}
}

// The : commands move the selection, and say what they cannot find.
func TestCommands(t *testing.T) {
	a := newFixture(t).shipRun().app(true, 120, 40)
	run := func(cmd string) string {
		press(a, ":")
		typeIn(a, cmd)
		press(a, "enter")
		msg := a.command.ErrMsg()
		if a.command.Active() {
			press(a, "esc")
		}
		return msg
	}
	for _, c := range []struct{ cmd, on string }{
		{"turn 6", "t6"}, {"round 2", "g:round-2"}, {"brief 1", "t3"}, {"clarify", "g:clarify"},
		{"publish", "g:publish"}, {"all", allID},
	} {
		if msg := run(c.cmd); msg != "" || a.nav.item().id != c.on {
			t.Errorf(":%s: on %s, error %q; want %s", c.cmd, a.nav.item().id, msg, c.on)
		}
	}
	for cmd, want := range map[string]string{
		"turn 99":  "the run has no turn 99 yet",
		"round x":  ":round takes a number",
		"frobnick": `unknown command "frobnick"`,
		"continue": "no turn is stopped",
	} {
		if msg := run(cmd); !strings.Contains(msg, want) {
			t.Errorf(":%s: error %q, want %q", cmd, msg, want)
		}
	}
}

// :takeover asks the loop for a role's session, from the foreground only.
func TestTakeover(t *testing.T) {
	f := newFixture(t).running()
	a := f.app(false, 120, 40)
	press(a, ":")
	typeIn(a, "takeover")
	press(a, "enter")
	if msg := a.command.ErrMsg(); !strings.Contains(msg, "needs the terminal that runs the loop") || len(f.inbox()) != 0 {
		t.Errorf("watching: error %q, inbox %v", msg, f.inbox())
	}
	a = f.app(true, 120, 40)
	for _, c := range []struct{ arg, err, to string }{
		{"reviewer", "the reviewer cannot be taken over", ""},
		{"sidekick", "", profile.Sidekick},
		{"", "", profile.Lead}, // the running turn's role
	} {
		press(a, ":")
		typeIn(a, strings.TrimSpace("takeover "+c.arg))
		press(a, "enter")
		if msg := a.command.ErrMsg(); c.err != "" && !strings.Contains(msg, c.err) {
			t.Errorf(":takeover %s: error %q, want %q", c.arg, msg, c.err)
		}
		if a.command.Active() {
			press(a, "esc")
		}
	}
	var to []string
	for _, m := range f.inbox() {
		if m.Kind == run.MsgTakeover {
			to = append(to, m.To)
		}
	}
	if !slices.Equal(to, []string{profile.Sidekick, profile.Lead}) {
		t.Errorf("takeovers asked for %q", to)
	}
}

// Once the loop has returned, :takeover says so, and leaves no request in
// inbox/ for a later loop to act on.
func TestTakeoverAfterTheLoopReturned(t *testing.T) {
	f := newFixture(t).running()
	a := f.app(true, 120, 40)
	a.Update(loopDoneMsg{})
	press(a, ":")
	typeIn(a, "takeover")
	press(a, "enter")
	if msg := a.command.ErrMsg(); !strings.Contains(msg, "the loop has returned, so no session runs to take over") {
		t.Errorf(":takeover: %q", msg)
	}
	if len(f.inbox()) != 0 {
		t.Errorf("inbox %v", f.inbox())
	}
}

// :cancel asks first, and ends the run only on yes.
func TestCancelAsksFirst(t *testing.T) {
	f := newFixture(t).running()
	calls := 0
	a := New(Options{Dir: f.dir, Foreground: true, Cancel: func() (string, error) {
		calls++
		return "Ending the run.", nil
	}})
	a.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	open := func() {
		press(a, ":")
		typeIn(a, "cancel")
		press(a, "enter")
	}
	open()
	if !a.modal.Active() {
		t.Fatal("no confirmation")
	}
	if text := strings.Join(screen(a), "\n"); !strings.Contains(text, "End run K7QX?") {
		t.Errorf("the confirmation does not name the run by its code:\n%s", text)
	}
	press(a, "n")
	if calls != 0 || a.modal.Active() {
		t.Fatalf("no: %d calls, modal %v", calls, a.modal.Active())
	}
	open()
	cmd := update(a, keyMsg("y"))
	if cmd == nil {
		t.Fatal("yes returned no command")
	}
	a.Update(cmd())
	if calls != 1 || a.flash != "Ending the run." {
		t.Errorf("yes: %d calls, flash %q", calls, a.flash)
	}
}

// p and r open the selected turn's prompt and reply, f the round's review,
// enter an event's whole text; esc closes each.
func TestOpeningTexts(t *testing.T) {
	f := newFixture(t).shipRun()
	a := f.app(true, 120, 40)
	press(a, "]", "]", "]")
	press(a, "p")
	if a.detail != nil || !strings.Contains(a.flash, "turn 3 has no prompt.md yet") {
		t.Fatalf("no prompt: detail %v, flash %q", a.detail != nil, a.flash)
	}
	write := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(f.dir.TurnDir(3), "prompt.md"), "# The brief\n\nWrite the handler.")
	write(filepath.Join(f.dir.TurnDir(3), "reply.md"), "Done.")
	write(filepath.Join(f.dir.RoundDir(1), "findings.json"), `[{"severity":"high","title":"A leak"}]`)
	shown := func() string { return ansi.Strip(a.detail.view.View()) }
	press(a, "p")
	if a.detail == nil || !strings.Contains(shown(), "Write the handler.") || ansi.Strip(a.detailTitle()) != "turn 3 · sidekick · prompt" {
		t.Fatalf("prompt: %v", a.detail != nil)
	}
	press(a, "esc", "r")
	if a.detail == nil || !strings.Contains(shown(), "Done.") {
		t.Fatal("reply")
	}
	press(a, "esc", ":")
	typeIn(a, "round 1")
	press(a, "enter", "f")
	if a.detail == nil || !strings.Contains(shown(), `"title": "A leak"`) {
		t.Fatal("findings, when there is no review comment")
	}
	write(filepath.Join(f.dir.RoundDir(1), "review.md"), "## Review\n\nNeeds work.")
	press(a, "esc", "f")
	if a.detail == nil || !strings.Contains(shown(), "Needs work.") || strings.Contains(shown(), "## Review") {
		t.Fatalf("the review, laid out as Markdown:\n%s", shown())
	}
	// On round 1, the log's last row is the fix's push.
	press(a, "esc", "tab", "enter")
	if a.detail == nil {
		t.Fatal("enter opened no text")
	}
	if got := shown(); !strings.Contains(got, "kingpin · push · fix, round 1") || !strings.Contains(got, "pushed abc1234567..def4567890") {
		t.Errorf("the push's text:\n%s", got)
	}
	press(a, "esc")
	if a.detail != nil {
		t.Error("esc did not close the text")
	}
}

// / in an open text searches it, and n and N move between the matches; esc
// clears the search before it closes the text.
func TestSearchingAText(t *testing.T) {
	f := newFixture(t).shipRun()
	if err := os.MkdirAll(f.dir.TurnDir(5), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.dir.TurnDir(5), "reply.md"), []byte("a leak\n\nno leak\n\nleak again"), 0o600); err != nil {
		t.Fatal(err)
	}
	a := f.app(true, 120, 40)
	press(a, ":")
	typeIn(a, "turn 5")
	press(a, "enter", "r", "/")
	typeIn(a, "leak")
	press(a, "enter")
	if got := ansi.Strip(a.detailTitle()); got != "turn 5 · reviewer · reply </leak> 1/3" {
		t.Errorf("title %q", got)
	}
	press(a, "n")
	if got := ansi.Strip(a.detailTitle()); !strings.HasSuffix(got, "2/3") {
		t.Errorf("after n: %q", got)
	}
	press(a, "esc")
	if a.detail == nil || a.detail.view.SearchExpr() != "" {
		t.Fatal("the first esc should clear the search and keep the text")
	}
	press(a, "esc")
	if a.detail != nil {
		t.Error("the second esc should close the text")
	}
}

// Every key and command the help lists does what it says.
func TestHelpKeysWork(t *testing.T) {
	newApp := func(t *testing.T) (*App, *fixture) {
		f := newFixture(t).shipRun()
		return f.app(true, 120, 40), f
	}
	on := func(a *App) string { return a.nav.item().id }
	command := func(a *App, c string) {
		press(a, ":")
		typeIn(a, c)
		press(a, "enter")
	}
	checks := map[string]func(t *testing.T){
		"<tab>": func(t *testing.T) {
			a, _ := newApp(t)
			press(a, "tab")
			if a.focus != focusLog {
				t.Error("tab")
			}
		},
		"<j>/<k>": func(t *testing.T) {
			a, _ := newApp(t)
			press(a, "j", "j", "k")
			if on(a) != "g:setup" {
				t.Errorf("on %s", on(a))
			}
		},
		"<[>/<]>": func(t *testing.T) {
			a, _ := newApp(t)
			press(a, "]", "]", "[")
			if on(a) != "t1" {
				t.Errorf("on %s", on(a))
			}
		},
		"TIMELINE <h>/<l>": func(t *testing.T) {
			a, _ := newApp(t)
			command(a, "implement")
			n := len(a.nav.items)
			press(a, "h")
			m := len(a.nav.items)
			press(a, "l")
			if m != n-3 || len(a.nav.items) != n {
				t.Errorf("%d items, collapsed %d, opened %d", n, m, len(a.nav.items))
			}
		},
		"<space>": func(t *testing.T) {
			a, _ := newApp(t)
			command(a, "implement")
			press(a, "space")
			if !a.nav.collapsed["implement"] {
				t.Error("space")
			}
		},
		"<u>": func(t *testing.T) {
			a, _ := newApp(t)
			press(a, "u")
			if usagePanel(a) != nil || a.nav.height != a.paneRows() {
				t.Errorf("u: the panel shows %q, the timeline has %d of %d rows", usagePanel(a), a.nav.height, a.paneRows())
			}
		},
		"<z>": func(t *testing.T) {
			a, _ := newApp(t)
			press(a, "z")
			if !a.hideNav || a.log.width != a.width-2 {
				t.Errorf("z: hidden %v, the events %d cells wide", a.hideNav, a.log.width)
			}
			press(a, "z")
			if a.hideNav || a.log.width != a.width-a.navWidth()-2 {
				t.Errorf("z again: hidden %v, the events %d cells wide", a.hideNav, a.log.width)
			}
		},
		"<:>round 2": func(t *testing.T) {
			a, _ := newApp(t)
			command(a, "round 2")
			if on(a) != "g:round-2" {
				t.Errorf("on %s", on(a))
			}
		},
		"<:>turn 3": func(t *testing.T) {
			a, _ := newApp(t)
			command(a, "turn 3")
			if on(a) != "t3" {
				t.Errorf("on %s", on(a))
			}
		},
		"<:>brief 1": func(t *testing.T) {
			a, _ := newApp(t)
			command(a, "brief 1")
			if on(a) != "t3" {
				t.Errorf("on %s", on(a))
			}
		},
		"<:>all": func(t *testing.T) {
			a, _ := newApp(t)
			press(a, "]")
			command(a, "all")
			if on(a) != allID || len(a.log.rows) < 40 {
				t.Errorf("on %s, %d rows", on(a), len(a.log.rows))
			}
		},
		"LOG <enter>": func(t *testing.T) {
			a, _ := newApp(t)
			press(a, "tab", "enter")
			if a.detail == nil {
				t.Error("enter")
			}
		},
		"<up>/<down>": func(t *testing.T) {
			a := newFixture(t).asking().app(true, 120, 40)
			press(a, "i", "down")
			if a.choice != 1 {
				t.Errorf("down: the bar is on %d", a.choice)
			}
			press(a, "up")
			if a.choice != 0 {
				t.Errorf("up: the bar is on %d", a.choice)
			}
		},
		"QUESTIONS <enter>": func(t *testing.T) {
			f := newFixture(t).asking()
			a := f.app(true, 120, 40)
			press(a, "i", "enter", "enter")
			if !a.reviewing() || len(f.inbox()) != 0 {
				t.Fatalf("enter answers: reviewing %v, inbox %v", a.reviewing(), f.inbox())
			}
			press(a, "enter")
			if ms := f.inbox(); len(ms) != 1 || ms[0].Kind != run.MsgAnswers {
				t.Errorf("enter sends: inbox %v", ms)
			}
		},
		"<shift-tab>": func(t *testing.T) {
			a := newFixture(t).asking().app(true, 120, 40)
			press(a, "i", "enter", "shift+tab")
			if a.asking() != 0 || len(a.answers) != 0 {
				t.Errorf("shift-tab: asking %d, answers %v", a.asking(), a.answers)
			}
		},
		"<pgup>/<pgdn>": func(t *testing.T) {
			var reply strings.Builder
			for i := range 60 {
				fmt.Fprintf(&reply, "line %d\n\n", i)
			}
			a := newFixture(t).askingAfter(reply.String()).app(true, 120, 40)
			press(a, "i")
			top := detailText(a)[0]
			press(a, "pgup")
			up := detailText(a)[0]
			press(a, "pgdown")
			if up == top || detailText(a)[0] != top {
				t.Errorf("pgup shows %q at the top, and pgdn %q, from %q", up, detailText(a)[0], top)
			}
		},
		"<p>": func(t *testing.T) {
			a, f := newApp(t)
			_ = os.MkdirAll(f.dir.TurnDir(1), 0o700)
			_ = os.WriteFile(filepath.Join(f.dir.TurnDir(1), "prompt.md"), []byte("the prompt"), 0o600)
			press(a, "]", "p")
			if a.detail == nil || a.detail.crumb != "prompt" {
				t.Error("p")
			}
		},
		"<r>": func(t *testing.T) {
			a, f := newApp(t)
			_ = os.MkdirAll(f.dir.TurnDir(1), 0o700)
			_ = os.WriteFile(filepath.Join(f.dir.TurnDir(1), "reply.md"), []byte("the reply"), 0o600)
			press(a, "]", "r")
			if a.detail == nil || a.detail.crumb != "reply" {
				t.Error("r")
			}
		},
		"<f>": func(t *testing.T) {
			a, f := newApp(t)
			_ = os.MkdirAll(f.dir.RoundDir(2), 0o700)
			_ = os.WriteFile(filepath.Join(f.dir.RoundDir(2), "review.md"), []byte("the review"), 0o600)
			press(a, "f")
			if a.detail == nil || a.detail.crumb != "review" {
				t.Error("f, on All, opens the run's last round")
			}
		},
		"<w>": func(t *testing.T) {
			a, _ := newApp(t)
			press(a, "w")
			if !a.log.wrap {
				t.Error("w")
			}
		},
		"<t>": func(t *testing.T) {
			a, _ := newApp(t)
			press(a, "t")
			for _, text := range logTexts(a) {
				if strings.HasPrefix(text, harness.KindToolCall) {
					t.Errorf("t: %q is listed", text)
				}
			}
			if !a.log.hideTools {
				t.Error("t")
			}
		},
		"LOG <h>/<l>": func(t *testing.T) {
			a := longLine(t)
			press(a, "tab", "l", "l")
			twice := a.log.shown()
			press(a, "h")
			if twice == 0 || a.log.shown() != twice/2 {
				t.Errorf("l twice: %d cells, then h: %d", twice, a.log.shown())
			}
		},
		"<0>/<$>": func(t *testing.T) {
			a := longLine(t)
			press(a, "tab", "$")
			end := a.log.shown()
			press(a, "0")
			if end == 0 || end != a.log.overflow() || a.log.shown() != 0 {
				t.Errorf("$: %d cells of %d, then 0: %d", end, a.log.overflow(), a.log.shown())
			}
		},
		"<g>/<G>": func(t *testing.T) {
			a, _ := newApp(t)
			press(a, "tab", "g")
			top := a.log.cursor
			press(a, "G")
			if top != 0 || a.log.cursor != len(a.log.rows)-1 {
				t.Errorf("g: %d, G: %d of %d", top, a.log.cursor, len(a.log.rows))
			}
		},
		"</term>": func(t *testing.T) {
			a, _ := newApp(t)
			press(a, "/")
			typeIn(a, "verdict")
			press(a, "enter")
			if len(a.log.rows) != 2 {
				t.Errorf("%d rows", len(a.log.rows))
			}
		},
		"<n>/<N>": func(t *testing.T) {
			a, f := newApp(t)
			_ = os.MkdirAll(f.dir.TurnDir(1), 0o700)
			_ = os.WriteFile(filepath.Join(f.dir.TurnDir(1), "reply.md"), []byte("x\n\nx\n\nx"), 0o600)
			press(a, "]", "r", "/", "x", "enter", "n", "n", "N")
			if got := a.detail.view.MatchIndex(); got != 2 {
				t.Errorf("match %d", got)
			}
		},
		"<i>": func(t *testing.T) {
			a, f := newApp(t)
			f.st.Status = run.Running
			f.save()
			a.loadState()
			press(a, "i")
			typeIn(a, "hi")
			press(a, "enter")
			if got := steers(f.inbox()); !slices.Equal(got, []string{"lead: hi"}) {
				t.Errorf("inbox %q", got)
			}
			// When the lead asks, it opens the questions to answer.
			a = newFixture(t).asking().app(true, 120, 40)
			press(a, "i")
			if !a.onPage() || !a.typing {
				t.Errorf("i, when the lead asks: on the page %v, typing %v", a.onPage(), a.typing)
			}
		},
		"<:>fix": func(t *testing.T) {
			f := newFixture(t).shipRun().lowFindings()
			var got []string
			a := New(Options{Dir: f.dir, Foreground: true, Fix: func(ids []string, _ string) (string, error) {
				got = ids
				return "Reopened the run.", nil
			}})
			a.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
			a.Update(loopDoneMsg{})
			command(a, "fix nit")
			drain(a, update(a, keyMsg("enter")))
			if !slices.Equal(got, []string{"R2-F2"}) || a.loopDone {
				t.Errorf(":fix nit reopened the run for %v; loop done %v", got, a.loopDone)
			}
		},
		"<:>dismiss": func(t *testing.T) {
			f := newFixture(t).rejected()
			var got []string
			a := New(Options{Dir: f.dir, Foreground: true, Dismiss: func(ids []string) (string, error) {
				got = append(got, ids...)
				return "Dismissed.", nil
			}})
			a.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
			a.Update(loopDoneMsg{})
			command(a, "dismiss all")
			drain(a, update(a, keyMsg("y")))
			if !slices.Equal(got, []string{"R1-F1", "R1-F2"}) || a.loopDone {
				t.Errorf(":dismiss all dismissed %v; loop done %v", got, a.loopDone)
			}
		},
		"<:>merge": func(t *testing.T) {
			f := newFixture(t).shipRun()
			calls := 0
			a := New(Options{Dir: f.dir, Foreground: true, Merge: func() (string, error) {
				calls++
				return "Merged it.", nil
			}})
			a.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
			a.Update(loopDoneMsg{})
			command(a, "merge")
			drain(a, update(a, keyMsg("y")))
			if calls != 1 {
				t.Errorf(":merge, then yes: %d merges", calls)
			}
		},
		"<:>resume": func(t *testing.T) {
			f := newFixture(t).stoppedAtTheLimit()
			var got []int
			a := New(Options{Dir: f.dir, Foreground: true, Resume: func(maxRounds int) (string, error) {
				got = append(got, maxRounds)
				return "Resumed the run.", nil
			}})
			a.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
			a.Update(loopDoneMsg{})
			press(a, ":")
			typeIn(a, "resume")
			drain(a, update(a, keyMsg("enter")))
			if !slices.Equal(got, []int{2}) || a.loopDone {
				t.Errorf(":resume resumed the run at %v; loop done %v", got, a.loopDone)
			}
		},
		"<@>": func(t *testing.T) {
			a, f := newApp(t)
			f.st.Status = run.Running
			f.save()
			a.loadState()
			press(a, "@")
			typeIn(a, "sidekick hi")
			press(a, "enter")
			if got := steers(f.inbox()); !slices.Equal(got, []string{"sidekick: hi"}) {
				t.Errorf("inbox %q", got)
			}
		},
		"<ctrl-c>": func(t *testing.T) {
			f := newFixture(t).running()
			a := f.app(true, 120, 40)
			press(a, "ctrl+c")
			if a.mode != modeStopped {
				t.Error("ctrl-c")
			}
		},
		"<:>takeover": func(t *testing.T) {
			f := newFixture(t).running()
			a := f.app(true, 120, 40)
			command(a, "takeover")
			if ms := f.inbox(); len(ms) != 1 || ms[0].Kind != run.MsgTakeover {
				t.Errorf("inbox %v", ms)
			}
		},
		"<:>cancel": func(t *testing.T) {
			a, _ := newApp(t)
			command(a, "cancel")
			if !a.modal.Active() {
				t.Error(":cancel")
			}
		},
		"<:>continue": func(t *testing.T) {
			f := newFixture(t).running()
			a := f.app(true, 120, 40)
			press(a, "ctrl+c")
			command(a, "continue")
			if ms := f.inbox(); len(ms) != 2 || ms[1].Kind != run.MsgContinue {
				t.Errorf("inbox %v", ms)
			}
		},
		"<:>q": func(t *testing.T) {
			a, _ := newApp(t)
			left := false
			a.opts.Leave = func() { left = true }
			command(a, "q")
			if !left {
				t.Error(":q")
			}
		},
		// tuikit's GENERAL column.
		"<:cmd>": func(t *testing.T) {
			a, _ := newApp(t)
			press(a, ":")
			if !a.command.Active() {
				t.Error(":")
			}
		},
		"<?>": func(t *testing.T) {
			a, _ := newApp(t)
			press(a, "?")
			if !a.showHelp {
				t.Error("?")
			}
		},
		"<esc>": func(t *testing.T) {
			a, _ := newApp(t)
			press(a, "/")
			typeIn(a, "x")
			press(a, "esc")
			if a.filter.Active() || a.log.expr != "" {
				t.Error("esc")
			}
		},
		"<ctrl-u>": func(t *testing.T) {
			a, _ := newApp(t)
			press(a, ":")
			typeIn(a, "round")
			press(a, "ctrl+u")
			if v := a.command.Input().Value(); v != "" {
				t.Errorf("command line %q", v)
			}
		},
		"<ctrl-g>": func(t *testing.T) {
			a, _ := newApp(t)
			press(a, "ctrl+g")
			if !a.chrome.CrumbsHidden {
				t.Error("ctrl-g")
			}
		},
		"<ctrl-e>": func(t *testing.T) {
			a, _ := newApp(t)
			press(a, "ctrl+e")
			if !a.chrome.HeaderHidden {
				t.Error("ctrl-e")
			}
		},
		"<:q>": func(t *testing.T) {
			a, _ := newApp(t)
			left := false
			a.opts.Leave = func() { left = true }
			command(a, "q")
			if !left {
				t.Error(":q")
			}
		},
	}
	sections := helpPanel(true).Sections
	listed := map[string]int{}
	for _, s := range sections {
		for _, e := range s.Entries {
			listed[e.Key]++
		}
	}
	for _, s := range sections {
		for _, e := range s.Entries {
			name := e.Key
			if listed[e.Key] > 1 {
				name = s.Title + " " + e.Key // a key that does something else in each pane
			}
			check, ok := checks[name]
			if !ok {
				t.Errorf("the help lists %s (%s), and no test presses it", name, e.Desc)
				continue
			}
			t.Run(name, check)
		}
	}
}

// The help shows every entry whole, in the foreground and in a watch: a cut
// entry no longer says what its key does.
func TestTheHelpShowsEveryEntryWhole(t *testing.T) {
	for _, foreground := range []bool{true, false} {
		for _, w := range []int{120, 100, 80} {
			a := newFixture(t).shipRun().app(foreground, w, 40)
			press(a, "?")
			shown := strings.Join(screen(a), "\n")
			for _, s := range helpPanel(foreground).Sections {
				for _, e := range s.Entries {
					if !strings.Contains(shown, e.Key) || !strings.Contains(shown, e.Desc) {
						t.Errorf("foreground %v, %d columns: the help does not show %s %q whole", foreground, w, e.Key, e.Desc)
					}
				}
			}
		}
	}
}

// longLine is a view on a run whose lead says one line far too long for the
// events pane.
func longLine(t *testing.T) *App {
	t.Helper()
	f := newFixture(t).running()
	f.log(harness.Event{Kind: harness.KindText, Turn: 1, Role: profile.Lead, Text: strings.Repeat("a long line, ", 40)})
	return f.app(true, 120, 40)
}
