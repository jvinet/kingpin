package tui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"github.com/pinpredict/kingpin/internal/flow"
	"github.com/pinpredict/kingpin/internal/harness"
	"github.com/pinpredict/kingpin/internal/profile"
	"github.com/pinpredict/kingpin/internal/run"
	"github.com/pinpredict/kingpin/internal/status"
)

// When the lead asks, the question page opens by itself in place of the
// panes, with the keys on the input line, and marks the question being
// answered.
func TestThePageOpensWhenTheLeadAsks(t *testing.T) {
	f := newFixture(t).clarifying()
	a := f.app(true, 120, 40)
	if a.onPage() {
		t.Fatal("the page is open before the lead asks")
	}
	f.asks(1, "Two things are unclear.")
	a.Update(changedMsg{})
	if !a.onPage() || !a.typing {
		t.Fatalf("on the page %v, the input line has the keys %v:\n%s", a.onPage(), a.typing, strings.Join(screen(a), "\n"))
	}
	text := strings.Join(screen(a), "\n")
	for _, want := range []string{
		"─ questions ─", "Two things are unclear.", "▸ Question 1 of 2 · yours to answer", "  A  keep it", "  B  drop it",
		"▸ Question 2 of 2", "─ 1. Keep the old API? ─", "answer 1> ",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the page lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "▸ Question 2 of 2 · yours") {
		t.Errorf("question 2 is marked as the one to answer:\n%s", text)
	}
	if !strings.Contains(a.flash, "↑/↓ choose, enter answers, shift-tab goes back") {
		t.Errorf("flash %q", a.flash)
	}
	// The header lists the page's keys.
	if head := strings.Join(screen(a)[:6], "\n"); !strings.Contains(head, "<up>/<down> Choose") || !strings.Contains(head, "<enter>     Answer") {
		t.Errorf("the header:\n%s", head)
	}
	// A view opened on a run that waits already opens on the page.
	b := newFixture(t).asking().app(true, 120, 40)
	b.Init()
	if !b.onPage() || !b.typing {
		t.Errorf("opened on a run that waits: on the page %v, typing %v", b.onPage(), b.typing)
	}
}

// The page never opens over a text being read, the command bar or the help:
// the lead's asking is flashed, and i opens the page.
func TestThePageWaitsForWhatIsOpen(t *testing.T) {
	for _, open := range []string{"detail", "command", "help"} {
		t.Run(open, func(t *testing.T) {
			f := newFixture(t).clarifying()
			a := f.app(true, 120, 40)
			switch open {
			case "detail":
				press(a, "tab", "enter")
			case "command":
				press(a, ":")
			case "help":
				press(a, "?")
			}
			before := a.detail
			f.asks(1, "Two things are unclear.")
			a.Update(changedMsg{})
			if a.onPage() || a.typing || a.detail != before {
				t.Fatalf("the page opened over the %s", open)
			}
			if !strings.Contains(a.flash, "press i to answer them") {
				t.Errorf("flash %q", a.flash)
			}
			switch open {
			case "command":
				press(a, "esc")
			case "help":
				press(a, "x") // any key closes the help
			}
			press(a, "i")
			if !a.onPage() || !a.typing {
				t.Errorf("i did not open the page, after the %s", open)
			}
			if !strings.Contains(a.flash, "↑/↓ choose, enter answers, shift-tab goes back") {
				t.Errorf("flash on the page %q", a.flash)
			}
		})
	}
}

// The bar stays in the frame: on a short terminal, ↓ to an option below the
// frame scrolls the page, and ↑ back to one above it does too.
func TestTheBarStaysInView(t *testing.T) {
	qs := []status.Question{{
		Question: "Which one?", Options: []string{"one", "two", "three", "four", "five", "six", "seven", "eight"},
		Recommended: "A", Recommendation: "one", Cost: status.Cheap,
	}}
	f := newFixture(t).clarifying().asks(1, "Pick one.", qs...)
	a := f.app(true, 80, 24)
	press(a, "i")
	if got := onBar(t, a, colorprofile.ASCII); got != "A  one" {
		t.Errorf("on the bar at first: %q", got)
	}
	for range 7 {
		press(a, "down")
	}
	if got := onBar(t, a, colorprofile.ASCII); got != "H  eight" {
		t.Errorf("on the bar after ↓: %q:\n%s", got, strings.Join(screen(a), "\n"))
	}
	for range 7 {
		press(a, "up")
	}
	if got := onBar(t, a, colorprofile.ASCII); got != "A  one" {
		t.Errorf("on the bar after ↑: %q:\n%s", got, strings.Join(screen(a), "\n"))
	}
}

// onBar is the text of the page's line on the bar, as a terminal shows it:
// with colors, on the lead's color, and without, in reverse video.
func onBar(t *testing.T, a *App, p colorprofile.Profile) string {
	t.Helper()
	a.Update(tea.ColorProfileMsg{Profile: p})
	var b strings.Builder
	w := &colorprofile.Writer{Forward: &b, Profile: p}
	if _, err := w.WriteString(a.detail.view.View()); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(b.String(), "\n")
	var at []int
	if p == colorprofile.ASCII {
		at = marked(lines, "7")
	} else {
		r, g, bl, _ := roleColor(profile.Lead).RGBA()
		lead := fmt.Sprintf("48;2;%d;%d;%d", r>>8, g>>8, bl>>8)
		for i, l := range lines {
			if strings.Contains(l, lead) {
				at = append(at, i)
			}
		}
	}
	if len(at) != 1 {
		return fmt.Sprintf("%d lines on the bar", len(at))
	}
	return strings.TrimSpace(ansi.Strip(lines[at[0]]))
}

// ↑ and ↓ move the bar over the options, from the recommended one, and an
// empty answer takes the option on the bar: the recommended one is the
// lead's recommendation, and any other is its letter. At a question with no
// options, they recall nothing that was typed before.
func TestTheBarPicksAnOption(t *testing.T) {
	for _, p := range []colorprofile.Profile{colorprofile.TrueColor, colorprofile.ASCII} {
		f := newFixture(t).asking()
		a := f.app(true, 120, 40)
		a.input.history = []string{"an old message"}
		press(a, "i")
		if got := onBar(t, a, p); got != "A  keep it" {
			t.Errorf("profile %v: on the bar at first: %q", p, got)
		}
		press(a, "down", "down") // the last option holds the bar
		if got := onBar(t, a, p); got != "B  drop it" {
			t.Errorf("profile %v: on the bar after ↓: %q", p, got)
		}
		if ph := a.input.in.Placeholder; !strings.HasPrefix(ph, "enter takes B; ↑/↓ choose") {
			t.Errorf("placeholder %q", ph)
		}
		press(a, "up", "up") // and so does the first
		if got := onBar(t, a, p); got != "A  keep it" {
			t.Errorf("profile %v: on the bar after ↑: %q", p, got)
		}
		if a.input.value() != "" {
			t.Errorf("the line holds %q", a.input.value())
		}
		press(a, "enter")
		press(a, "up")
		if a.input.value() != "" {
			t.Errorf("↑ at a question with no options recalled %q", a.input.value())
		}
		typeIn(a, "403")
		press(a, "enter", "enter")
		want := []run.Answer{{Answer: "", Default: true}, {Answer: "403"}}
		if ms := f.inbox(); len(ms) != 1 || !slices.Equal(ms[0].Answers, want) {
			t.Errorf("profile %v: inbox %+v, want the answers %+v", p, ms, want)
		}
	}
	// An option other than the recommended one is sent by its letter.
	f := newFixture(t).asking()
	a := f.app(true, 120, 40)
	press(a, "i", "down", "enter", "enter", "enter")
	want := []run.Answer{{Answer: "B"}, {Answer: "", Default: true}}
	if ms := f.inbox(); len(ms) != 1 || !slices.Equal(ms[0].Answers, want) {
		t.Errorf("inbox %+v, want the answers %+v", ms, want)
	}
}

// When the lead's recommendation names none of the options, an empty answer
// takes it until ↓ puts the bar on an option, and ↑ takes the bar off them
// again.
func TestTheBarStartsOffTheOptions(t *testing.T) {
	f := newFixture(t).clarifying().asks(1, "One thing.", status.Question{
		Question: "Which store?", Options: []string{"postgres", "sqlite"}, Recommendation: "neither: keep the files", Cost: status.Cheap,
	})
	a := f.app(true, 120, 40)
	press(a, "i")
	if got := onBar(t, a, colorprofile.ASCII); got != "0 lines on the bar" {
		t.Errorf("on the bar at first: %q", got)
	}
	if ph := a.input.in.Placeholder; !strings.HasPrefix(ph, "enter takes the recommendation; ↑/↓ choose") {
		t.Errorf("placeholder %q", ph)
	}
	press(a, "down")
	if got := onBar(t, a, colorprofile.ASCII); got != "A  postgres" {
		t.Errorf("on the bar after ↓: %q", got)
	}
	press(a, "up", "up", "enter", "enter")
	want := []run.Answer{{Answer: "", Default: true}}
	if ms := f.inbox(); len(ms) != 1 || !slices.Equal(ms[0].Answers, want) {
		t.Errorf("inbox %+v, want the answers %+v", ms, want)
	}
}

// Shift-Tab goes back a question, with its answer to change: the option it
// picked is on the bar again, or its words are on the line. What was typed
// for the question it leaves comes back with that question.
func TestShiftTabGoesBack(t *testing.T) {
	f := newFixture(t).asking()
	a := f.app(true, 120, 40)
	press(a, "i", "shift+tab")
	if !strings.Contains(a.flash, "This is the first open question") || a.asking() != 0 {
		t.Errorf("at the first question: flash %q, asking %d", a.flash, a.asking())
	}
	press(a, "down", "enter")
	typeIn(a, "40")
	press(a, "shift+tab")
	if a.asking() != 0 || len(a.answers) != 0 || a.input.value() != "" {
		t.Fatalf("back: asking %d, answers %+v, the line holds %q", a.asking(), a.answers, a.input.value())
	}
	if got := onBar(t, a, colorprofile.ASCII); got != "B  drop it" {
		t.Errorf("on the bar after going back: %q", got)
	}
	press(a, "enter")
	if a.asking() != 1 || a.input.value() != "40" {
		t.Fatalf("forward: asking %d, the line holds %q", a.asking(), a.input.value())
	}
	typeIn(a, "3")
	press(a, "enter", "shift+tab")
	if a.asking() != 1 || a.input.value() != "403" {
		t.Fatalf("back from the review: asking %d, the line holds %q", a.asking(), a.input.value())
	}
	// Words given to a question with options come back as words.
	press(a, "shift+tab")
	a.input.setValue("keep it a release")
	press(a, "enter")
	if a.input.value() != "403" {
		t.Errorf("question 2's draft is %q", a.input.value())
	}
	press(a, "shift+tab")
	if a.input.value() != "keep it a release" {
		t.Errorf("question 1's words came back as %q", a.input.value())
	}
	if got := onBar(t, a, colorprofile.ASCII); got != "A  keep it" {
		t.Errorf("on the bar with words on the line: %q", got)
	}
	if len(f.inbox()) != 0 {
		t.Errorf("sent %+v", f.inbox())
	}
}

// After the last answer, the page shows every answer, under a line that says
// what to do, and nothing is sent until Enter on an empty line sends them
// all. Then the page closes.
func TestTheAnswersAreReviewedBeforeTheyAreSent(t *testing.T) {
	f := newFixture(t).asking()
	a := f.app(true, 120, 50)
	press(a, "i", "enter")
	typeIn(a, "403")
	press(a, "enter")
	if len(f.inbox()) != 0 {
		t.Fatalf("sent before the review: %+v", f.inbox())
	}
	text := strings.Join(detailText(a), "\n")
	for _, want := range []string{
		"Your answer: A: keep it (the lead's recommendation)", "Your answer: 403",
		"Every question has an answer: enter sends them to the lead, shift-tab goes back.",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the review lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "yours to answer") {
		t.Errorf("the review marks a question to answer:\n%s", text)
	}
	// On a narrower terminal, the line wraps between words.
	a.Update(tea.WindowSizeMsg{Width: 64, Height: 50})
	if lines := detailText(a); !slices.Contains(lines, "shift-tab goes back.") {
		t.Errorf("the review's line wraps:\n%s", strings.Join(lines, "\n"))
	}
	a.Update(tea.WindowSizeMsg{Width: 120, Height: 50})
	if head := strings.Join(screen(a)[:6], "\n"); !strings.Contains(head, "<enter>     Send") {
		t.Errorf("the header at the review:\n%s", head)
	}
	if got := a.suggestInput(""); len(got) != 0 {
		t.Errorf("suggestions at the review: %q", got)
	}
	typeIn(a, "x")
	press(a, "enter")
	if len(f.inbox()) != 0 || a.input.value() != "x" || !strings.Contains(a.flash, "enter on an empty line sends them") {
		t.Fatalf("words at the review: inbox %+v, the line holds %q, flash %q", f.inbox(), a.input.value(), a.flash)
	}
	a.input.setValue("")
	press(a, "enter")
	want := []run.Answer{{Answer: "", Default: true}, {Answer: "403"}}
	if ms := f.inbox(); len(ms) != 1 || ms[0].Kind != run.MsgAnswers || !slices.Equal(ms[0].Answers, want) {
		t.Fatalf("inbox %+v, want the answers %+v", ms, want)
	}
	if a.onPage() || a.detail != nil || a.typing || a.mode != modeNormal {
		t.Errorf("after sending: on the page %v, detail %v, typing %v, mode %d", a.onPage(), a.detail != nil, a.typing, a.mode)
	}
	if a.flash != "Sent 2 answers to the lead." {
		t.Errorf("flash %q", a.flash)
	}
}

// Esc leaves the input line, and the page reads as any text does; Esc
// again returns to the panes. Enter on the questions' row, or i, opens the
// page again, with the answers given so far.
func TestThePageClosesAndOpensAgain(t *testing.T) {
	f := newFixture(t).asking()
	a := f.app(true, 120, 40)
	press(a, "i", "down", "enter", "esc")
	if !a.onPage() || a.typing {
		t.Fatalf("esc: on the page %v, typing %v", a.onPage(), a.typing)
	}
	if ph := a.input.in.Placeholder; ph != "press i to answer" {
		t.Errorf("placeholder %q", ph)
	}
	press(a, "esc")
	if a.detail != nil || a.typing {
		t.Fatalf("esc again: detail %v, typing %v", a.detail != nil, a.typing)
	}
	press(a, "tab", "enter")
	if !a.onPage() || !a.typing || a.asking() != 1 {
		t.Fatalf("enter on the questions: on the page %v, typing %v, asking %d", a.onPage(), a.typing, a.asking())
	}
	if text := strings.Join(detailText(a), "\n"); !strings.Contains(text, "Your answer: B: drop it") || !strings.Contains(text, "▸ Question 2 of 2 · yours to answer") {
		t.Errorf("the page opened again:\n%s", text)
	}
	press(a, "esc", "esc", "i")
	if !a.onPage() || !a.typing {
		t.Errorf("i: on the page %v, typing %v", a.onPage(), a.typing)
	}
}

// A set's row from before events named their set opens the page when it is
// the last set the lead asked, which is the one the run waits on, and its
// detail when it is not.
func TestAnUnnamedSetsRowOpensThePage(t *testing.T) {
	f := newFixture(t).clarifying()
	p := &run.Pending{N: 1, Questions: []status.Question{{Question: "Keep it?", Options: []string{"yes", "no"}, Recommendation: "yes", Cost: status.Cheap}}}
	f.log(harness.Event{Kind: flow.KindQuestions, Role: profile.Lead, Text: "an older set"})
	f.log(harness.Event{Kind: flow.KindQuestions, Role: profile.Lead, Text: flow.RenderQuestions(p)})
	f.st.Status, f.st.Waiting = run.Waiting, p
	f.save()
	a := f.app(true, 120, 40)
	press(a, "tab", "enter")
	if !a.onPage() || !a.typing {
		t.Fatalf("enter on the last set: on the page %v, typing %v", a.onPage(), a.typing)
	}
	press(a, "esc", "esc", "k", "enter")
	if a.detail == nil || a.onPage() {
		t.Errorf("enter on the older set: detail %v, on the page %v", a.detail != nil, a.onPage())
	}
}

// Only the row of the set the run waits on opens the page: an earlier set's
// row opens its detail.
func TestAnEarlierSetsRowOpensItsDetail(t *testing.T) {
	f := newFixture(t).asking().answered()
	f.turn(5, profile.Lead, "Clarify: go on", "One more thing.", "questions", time.Minute)
	f.asks(5, "One more thing.")
	a := f.app(true, 120, 40)
	press(a, "tab", "enter")
	if !a.onPage() || a.page.reply != "One more thing." {
		t.Fatalf("enter on set 5: on the page %v", a.onPage())
	}
	press(a, "esc", "esc")
	for e := a.tl.events[a.log.current()]; e.Kind != flow.KindQuestions || e.Questions != 1; e = a.tl.events[a.log.current()] {
		press(a, "k")
	}
	press(a, "enter")
	if a.detail == nil || a.onPage() {
		t.Errorf("enter on set 1: detail %v, on the page %v", a.detail != nil, a.onPage())
	}
}

// Watching a run that no loop runs, the answers wait in the run's inbox,
// and the status line says that kingpin resume delivers them.
func TestAnswersSentWithNoLoop(t *testing.T) {
	f := newFixture(t).asking()
	a := f.app(false, 120, 40)
	press(a, "i", "enter", "enter", "enter")
	if ms := f.inbox(); len(ms) != 1 || ms[0].Kind != run.MsgAnswers {
		t.Fatalf("inbox %+v", ms)
	}
	if want := "Sent 2 answers; no loop runs the run: kingpin resume delivers them."; a.flash != want {
		t.Errorf("flash %q, want %q", a.flash, want)
	}
}

// The page closes once the run waits on no answers: when they were sent
// from elsewhere, with kingpin answer.
func TestThePageClosesWhenTheRunGoesOn(t *testing.T) {
	f := newFixture(t).asking()
	a := f.app(true, 120, 40)
	press(a, "i", "enter")
	f.answered()
	a.Update(changedMsg{})
	if a.onPage() || a.detail != nil || a.typing || a.mode != modeNormal {
		t.Errorf("on the page %v, detail %v, typing %v, mode %d", a.onPage(), a.detail != nil, a.typing, a.mode)
	}
	if len(f.inbox()) != 0 {
		t.Errorf("sent %+v", f.inbox())
	}
}

// The page shows the question being answered at its top, and PgUp and PgDn
// scroll it while the input line has the keys.
func TestThePageFollowsTheQuestion(t *testing.T) {
	var reply strings.Builder
	for i := range 40 {
		fmt.Fprintf(&reply, "- point %d\n", i)
	}
	var qs []status.Question
	for i := range 3 {
		qs = append(qs, status.Question{
			Question: fmt.Sprintf("Question number %d?", i+1), Options: []string{"one", "two", "three", "four", "five", "six"},
			Recommended: "A", Recommendation: "one is enough", Cost: status.Cheap,
		})
	}
	f := newFixture(t).clarifying().asks(1, reply.String(), qs...)
	a := f.app(true, 120, 40)
	press(a, "i")
	if top := detailText(a)[0]; !strings.HasPrefix(top, "────") {
		t.Errorf("the page opens on %q, not the rule over the questions", top)
	}
	press(a, "enter")
	if top := detailText(a)[0]; top != "▸ Question 2 of 3 · yours to answer" {
		t.Errorf("after an answer, the page shows %q at its top", top)
	}
	press(a, "down")
	if top := detailText(a)[0]; top != "▸ Question 2 of 3 · yours to answer" {
		t.Errorf("after ↓, the page shows %q at its top", top)
	}
	press(a, "pgup")
	if top := detailText(a)[0]; top == "▸ Question 2 of 3 · yours to answer" || a.input.value() != "" {
		t.Errorf("pgup: the page shows %q at its top, and the line holds %q", top, a.input.value())
	}
	press(a, "pgdown")
	if top := detailText(a)[0]; top != "▸ Question 2 of 3 · yours to answer" {
		t.Errorf("pgdown: the page shows %q at its top", top)
	}
}
