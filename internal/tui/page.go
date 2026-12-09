package tui

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/blairham/tuikit/chrome"

	"github.com/pinpredict/kingpin/internal/flow"
	"github.com/pinpredict/kingpin/internal/harness"
	"github.com/pinpredict/kingpin/internal/run"
	"github.com/pinpredict/kingpin/internal/status"
)

// The question page is the set the run waits on, laid out as its detail is,
// with the question being answered marked, the option that an empty answer
// takes on a bar, and the answers given so far. The input line keeps the
// keys: ↑ and ↓ move the bar, Enter answers, and Shift-Tab goes back a
// question. After the last answer the page shows them all, and Enter sends
// them.

// questionPage is the page of the set the run waits on. It is open while
// a.detail is its detail.
type questionPage struct {
	d     *detail
	reply string // the lead's reply that asked
	// What it was last laid out for, and where: the answering state, the
	// question being answered, and where the parts of the set are.
	shown string
	asked int
	at    setAt
}

// asking is the question being answered, by its index in the set: -1 when
// the run waits on no answers, or every open question has one.
func (a *App) asking() int {
	if a.mode != modeAnswering || len(a.answers) >= len(a.open) {
		return -1
	}
	return a.open[len(a.answers)]
}

// reviewing says every open question has an answer, which Enter sends.
func (a *App) reviewing() bool {
	return a.mode == modeAnswering && len(a.answers) == len(a.open)
}

// onPage says the question page is open.
func (a *App) onPage() bool { return a.page != nil && a.detail == a.page.d }

// waitsOn says the run waits on the answers to the questions of event i:
// the set the event names, or, for an event from before events named their
// set, the last set the lead asked.
func (a *App) waitsOn(i int) bool {
	e := a.tl.events[i]
	switch {
	case a.mode != modeAnswering || e.Kind != flow.KindQuestions:
		return false
	case e.Questions > 0:
		return e.Questions == a.pending.N
	}
	return !slices.ContainsFunc(a.tl.events[i+1:], func(l harness.Event) bool { return l.Kind == flow.KindQuestions })
}

// openPage opens the question page, in place of the panes or of an open
// text, and gives the keys to the input line.
func (a *App) openPage() tea.Cmd {
	if !a.onPage() {
		pg := &questionPage{}
		if set, err := flow.LoadQuestions(a.dir, a.pending.N); err == nil {
			pg.reply = set.Reply
		}
		pg.d = newDetail(&a.st, "questions", "questions", func(w int) []string { return a.pageLines(pg, w) })
		pg.d.start = func(w int) int {
			a.pageLines(pg, w)
			return pg.focus()
		}
		a.page, a.detail = pg, pg.d
	}
	a.say(chrome.LevelWarn, false, "The lead asks %s: ↑/↓ choose, enter answers, shift-tab goes back. :takeover lead talks it through.", numbers(a.open))
	return a.startTyping("")
}

// closePage closes the question page, and gives the keys back to the panes.
func (a *App) closePage() {
	if a.onPage() {
		a.detail = nil
		a.typing = false
		a.input.blur()
	}
	a.page = nil
}

// pageLines lays the page out for width, from the answering state.
func (a *App) pageLines(pg *questionPage, width int) []string {
	v := setView{reply: pg.reply, p: a.pending, current: a.asking(), choice: a.choice, review: a.reviewing()}
	v.answers = make(map[int]run.Answer, len(a.answers))
	for j, ans := range a.answers {
		v.answers[a.open[j]] = ans
	}
	out, at := a.st.setLines(nil, v, width)
	pg.shown, pg.asked, pg.at = a.pageState(), v.current, at
	return out
}

// pageState is what the page shows of the answering state, and whether the
// terminal shows colors, which changes how the bar is drawn: when it
// changes, the page is laid out again.
func (a *App) pageState() string { return fmt.Sprint(len(a.open), a.choice, a.answers, a.st.mono) }

// focus is the line the page shows at its top: the question being
// answered, or where the questions start, for the first one and for the
// review of the answers; but never so far up that the option on the bar is
// below the frame.
func (pg *questionPage) focus() int {
	top := pg.at.top
	if pg.asked > 0 && pg.asked < len(pg.at.questions) {
		top = pg.at.questions[pg.asked]
	}
	if rows := pg.d.rows; pg.at.bar >= 0 && rows > 0 && pg.at.bar >= top+rows {
		top = pg.at.bar - rows + 1
	}
	return top
}

// syncPage keeps the page in step with the answering state. It closes the
// page once the run waits on no answers, and lays it out again when an
// answer or the bar has moved, at the question being answered, with the bar
// in the frame.
func (a *App) syncPage() {
	pg := a.page
	switch {
	case pg == nil:
		return
	case a.mode != modeAnswering:
		a.closePage()
		return
	case a.detail != pg.d:
		a.page = nil // another text took its place
		return
	case !pg.d.view.Ready() || a.pageState() == pg.shown:
		return
	}
	pg.d.view.ReplaceLines(pg.d.lines(pg.d.width))
	pg.d.scrollTo(pg.focus())
}

// toQuestion sets up the question being answered: the bar on the option the
// lead recommends, and what was typed for it before a Shift-Tab left it.
func (a *App) toQuestion() {
	a.choice = -1
	i := a.asking()
	if i < 0 {
		return
	}
	a.choice, _ = a.pending.Questions[i].Recommends()
	if d, ok := a.drafts[i]; ok {
		a.input.setValue(d)
		delete(a.drafts, i)
	}
}

// choose moves the bar to the option above, for d -1, or below, for d 1.
// Above the first option is the recommendation, when it names none of them.
func (a *App) choose(d int) {
	q := a.pending.Questions[a.asking()]
	lo := 0
	if k, _ := q.Recommends(); k < 0 {
		lo = -1
	}
	a.choice = min(max(a.choice+d, lo), len(q.Options)-1)
}

// back goes back to the question answered last, to change its answer: the
// option it picked is on the bar again, or the words it gave are on the
// input line. What was typed for the question it leaves comes back with it.
func (a *App) back() {
	if len(a.answers) == 0 {
		a.say(chrome.LevelWarn, true, "This is the first open question: there is none to go back to.")
		return
	}
	if i := a.asking(); i >= 0 && a.input.value() != "" {
		a.drafts[i] = a.input.value()
	}
	last := a.answers[len(a.answers)-1]
	a.answers = a.answers[:len(a.answers)-1]
	q := a.pending.Questions[a.asking()]
	a.choice, _ = q.Recommends()
	text := strings.TrimSpace(last.Answer)
	if k := q.Picks(text); k >= 0 {
		a.choice, text = k, ""
	}
	a.input.setValue(text)
}

// answer takes an answer to the question being answered: an empty one takes
// the option on the bar, which starts on the lead's recommendation. After
// the last, Enter on an empty line sends them all.
func (a *App) answer(text string) {
	if a.reviewing() {
		if text != "" {
			a.input.setValue(text)
			a.say(chrome.LevelWarn, true, "Every question has an answer: enter on an empty line sends them, and shift-tab goes back to change one.")
			return
		}
		a.sendAnswers()
		return
	}
	q := a.pending.Questions[a.asking()]
	if bad := q.CheckAnswer(text); bad != "" {
		a.input.setValue(text)
		a.say(chrome.LevelError, true, "%s.", upperFirst(bad))
		return
	}
	ans := run.Answer{Answer: text, Default: text == ""}
	if k, _ := q.Recommends(); text == "" && a.choice != k {
		ans = run.Answer{Answer: status.Letter(a.choice)}
	}
	a.answers = append(a.answers, ans)
	a.toQuestion()
}

// sendAnswers sends the answers, once every open question has one.
func (a *App) sendAnswers() {
	if !a.post(run.Message{Kind: run.MsgAnswers, Questions: a.pending.N, Answers: a.answers}) {
		return
	}
	a.mode = modeNormal // and syncPage closes the page
	where := " to the lead"
	if a.loopPID == 0 && !a.opts.Foreground {
		where = "; no loop runs the run: kingpin resume delivers them"
	}
	a.say(chrome.LevelInfo, true, "Sent %s%s.", plural(len(a.answers), "answer", "answers"), where)
}

// pageKey handles a key that means something else on the question page
// than on the input line, and says whether it did.
func (a *App) pageKey(k string) bool {
	switch k {
	case "shift+tab":
		if a.mode == modeAnswering {
			a.back()
			return true
		}
	case "up", "down":
		// They move the bar on a question's options, and scroll the page
		// at a question with none: an answer has no history to recall.
		switch i := a.asking(); {
		case i >= 0 && len(a.pending.Questions[i].Options) > 0:
			d := 1
			if k == "up" {
				d = -1
			}
			a.choose(d)
			return true
		case a.onPage():
			a.detail.view.HandleScrollKey(k)
			return true
		}
	case "pgup", "pgdown":
		if a.onPage() {
			a.detail.view.HandleScrollKey(k)
			return true
		}
	}
	return false
}
