package tui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/blairham/tuikit/tail"
	"github.com/charmbracelet/x/ansi"

	"github.com/jvinet/kingpin/internal/console"
	"github.com/jvinet/kingpin/internal/flow"
	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/highlight"
	"github.com/jvinet/kingpin/internal/markdown"
	"github.com/jvinet/kingpin/internal/profile"
	"github.com/jvinet/kingpin/internal/run"
	"github.com/jvinet/kingpin/internal/status"
)

// detail shows one text whole, in place of the two panes: an event's text,
// a turn's prompt or reply, or a round's review. Markdown is laid out as
// mdterm lays it out, for the frame's width, and laid out again when the
// width changes. Code is colored: a tool call's shell command, and each
// code block in bash, python or sql.
type detail struct {
	title string // the frame's title
	crumb string // the breadcrumb's last step
	view  *tail.Model
	lines func(width int) []string // the text, laid out for a width
	width int                      // the width it is laid out for
	rows  int                      // the frame's rows
	// start is the line the text opens at, laid out for a width; nil opens
	// it at its top.
	start func(width int) int
}

func newDetail(st *styles, title, crumb string, lines func(width int) []string) *detail {
	m := tail.New()
	m.SetWrap(true)
	m.SetFollow(false)
	m.SetBackground(colorBase)
	m.SetSearchStyles(st.t.SearchMatch, st.t.SearchCurrent)
	return &detail{title: title, crumb: crumb, view: m, lines: lines}
}

// fixed is text that is the same at every width: the view wraps it.
func fixed(lines []string) func(int) []string {
	return func(int) []string { return lines }
}

// plainText is a text shown as it is, made safe to draw.
func plainText(text string) []highlight.Span {
	return []highlight.Span{{Text: safeTabs(text)}}
}

// markdownText is Markdown, made safe to draw and laid out for each width.
func markdownText(st *styles, text string) func(int) []string {
	text = strings.ToValidUTF8(safeTabs(text), "\uFFFD")
	return func(width int) []string { return st.markdown(text, width) }
}

// codeText is code in lang, colored when lang can color it.
func codeText(lang highlight.Lang, code string) []highlight.Span {
	code = safeTabs(strings.TrimRight(code, "\n"))
	if spans, err := highlight.Highlight(lang, code); err == nil {
		return spans
	}
	return []highlight.Span{{Text: code}}
}

// resize fits the text to the frame, laying it out again for a new width,
// and keeps a new view at its top.
func (d *detail) resize(w, h int) {
	first := !d.view.Ready()
	if w != d.width {
		d.width = w
		d.view.ReplaceLines(unstraddled(d.lines(w), w))
	}
	d.view.Resize(w, h)
	d.rows = h
	if first {
		top := 0
		if d.start != nil {
			top = d.start(w)
		}
		d.scrollTo(top)
	}
}

// unstraddled makes bubbles' viewport soft wrap and the frame measure a line
// the same way. The soft wrap cuts a plain opened text at fixed multiples of
// w with ansi.Cut, without moving a wide character to the next row, which
// makes the row one cell too wide; the frame then wraps it and the header
// scrolls off.
//
// An ASCII character followed by U+FE0F counts as one cell to
// ansi.DecodeSequence and to ansi.Cut, but as two to ansi.StringWidth, which
// the frame measures with; the keycap is "1", U+FE0F, U+20E3. On 2026-12-17,
// a sweep of every code point from U+0080 to U+10FFFF after "a" (also after
// "1" and "#") found 524 where they disagree: U+FE0F and 523 others,
// including 436 spacing combining marks, U+0E33, U+0EB3, U+FF9E, U+FF9F, and
// the skin-tone modifiers U+1F3FB to U+1F3FF. Each in a line of "a", the
// character and "b" six times then "END", with prefix "", "x", "xy" or "山",
// soft-wrapped at every width 2 to 13, gave 48 of 25,152 screens a row too
// wide without unstraddled (all with U+FE0F), and none with it, losing only
// the U+FE0F it drops. So only U+FE0F needs dropping, and unstraddled drops
// only U+FE0F. Each line first drops every U+FE0F that follows an ASCII
// character, then pads with spaces before a wide character that would
// straddle a fixed multiple of w.
var asciiFE0F = regexp.MustCompile("([\x00-\x7f])\ufe0f+")

func unstraddled(lines []string, w int) []string {
	if w < 2 {
		return lines
	}
	out := make([]string, len(lines))
	for i, l := range lines {
		l = asciiFE0F.ReplaceAllString(l, "$1")
		out[i] = l
		if ansi.StringWidth(l) <= w {
			continue
		}
		var b strings.Builder
		var state byte
		at := 0
		for rest := l; rest != ""; {
			seq, cells, n, next := ansi.DecodeSequence(rest, state, nil)
			if cells > 1 && at%w+cells > w {
				pad := w - at%w
				b.WriteString(strings.Repeat(" ", pad))
				at += pad
			}
			b.WriteString(seq)
			at += cells
			rest, state = rest[n:], next
		}
		out[i] = b.String()
	}
	return out
}

// scrollTo shows line at the top of the frame, or as near it as the end of
// the text allows. The view scrolls a row at a time, and the text is laid
// out for the frame's width, so each line is a row.
func (d *detail) scrollTo(line int) {
	d.view.HandleScrollKey("g")
	for range line {
		d.view.HandleScrollKey("j")
	}
}

// eventDetail is an event's whole text, under a line that says what it is.
// A tool call shows its argument whole, as the worker wrote it, colored in
// its language, and so does an error or a notice about a call that did not
// run, after what it says. What a worker writes for a person, its words, its plan and
// its questions, is Markdown, and a question set is laid out from its files
// in d, after the reply that asked it (questionsDetail), as are the answers
// it took (answersDetail). The rest is shown as it is: a tool's output, or
// kingpin's own words, would not read as Markdown, where a line that starts
// with # is a heading.
func eventDetail(st *styles, d *run.Dir, e harness.Event) *detail {
	raw := e
	e = clean(e)
	who := console.Who(e)
	var head []string
	head = append(head, e.Time.Local().Format("2006-01-02 15:04:05"), who, console.Tag(e))
	if e.Turn > 0 {
		head = append(head, fmt.Sprintf("turn %d", e.Turn))
	}
	if e.Step != "" {
		at := e.Step
		if e.Round > 0 {
			at += fmt.Sprintf(", round %d", e.Round)
		}
		head = append(head, at)
	}
	if e.Task > 0 {
		head = append(head, fmt.Sprintf("brief %d", e.Task))
	}
	lead := strings.Join(head, " · ") + "\n\n"
	title := fmt.Sprintf("%s %s", who, console.Tag(e))
	body := e.Text
	switch e.Kind {
	case harness.KindToolCall:
		if e.Tool != "" {
			lead += e.Tool + "\n\n"
		}
		code := raw.Input
		if code == "" {
			code = raw.Text
		}
		spans := append(plainText(lead), codeText(highlight.Named(raw.Lang), strings.TrimSpace(code))...)
		return newDetail(st, title, "event", fixed(st.code(spans)))
	case harness.KindError, harness.KindNotice:
		if code := strings.TrimSpace(raw.Input); code != "" {
			spans := append(plainText(lead+strings.TrimSpace(body)+"\n\n"), codeText(highlight.Named(raw.Lang), code)...)
			return newDetail(st, title, "event", fixed(st.code(spans)))
		}
	case harness.KindText, flow.KindPlan, flow.KindQuestions:
		head := st.code(plainText(strings.TrimSuffix(lead, "\n")))
		if e.Kind == flow.KindQuestions && e.Questions > 0 {
			if set, err := flow.LoadQuestions(d, e.Questions); err == nil {
				return questionsDetail(st, title, head, set)
			}
		}
		text := markdownText(st, strings.TrimSpace(body))
		return newDetail(st, title, "event", func(width int) []string { return slices.Concat(head, text(width)) })
	case flow.KindAnswers:
		if e.Questions > 0 {
			if set, err := flow.LoadQuestions(d, e.Questions); err == nil && set.Answered {
				return answersDetail(st, title, st.code(plainText(lead+strings.TrimSpace(body))), set)
			}
		}
	case flow.KindTurn, flow.KindTurnEnd, harness.KindUsage, flow.KindSteer:
		// What kingpin writes about these says more than their bare text:
		// a turn's number, its cost, where a message went.
		body, _ = console.Text(e, console.Plain)
	}
	return newDetail(st, title, "event", fixed(st.code(plainText(lead+strings.TrimSpace(body)))))
}

// questionsDetail is a question set's whole text: the event's head line, the
// lead's reply that asked, which the questions refer to, and then each
// question with its options under their letters, the recommendation and
// what a wrong guess would cost. It is laid out at most console.Measure
// wide, and opens where the questions start, after the reply.
func questionsDetail(st *styles, title string, head []string, set *flow.QuestionSet) *detail {
	v := setView{reply: set.Reply, p: &set.Pending, current: -1, choice: -1}
	start := 0
	lines := func(width int) []string {
		out, at := st.setLines(head, v, width)
		start = at.top
		return out
	}
	d := newDetail(st, title, "event", lines)
	d.start = func(width int) int {
		lines(width)
		return start
	}
	return d
}

// answersDetail is what an answered question set's answers came to: the
// event's head line and its text, then each question, and the answer it
// took, as the lead was told it. The options, the recommendation and the
// reply that asked are in the set's own detail. It is laid out at most
// console.Measure wide.
func answersDetail(st *styles, title string, head []string, set *flow.QuestionSet) *detail {
	return newDetail(st, title, "event", func(width int) []string {
		w := min(width, console.Measure)
		qs := set.Pending.Questions
		out := slices.Clone(head)
		for i, q := range qs {
			out = append(out, "")
			out = append(out, st.markdown(fmt.Sprintf("### Question %d of %d", i+1, len(qs)), w)...)
			out = append(append(out, ""), st.markdown(mdSafe(q.Question), w)...)
			out = append(append(out, ""), st.answer("Answer", q, set.Answer(i), w)...)
			if i < len(set.Pending.Auto) && set.Pending.Auto[i] != nil {
				out = append(append(out, ""), st.markdown("_Unattended: kingpin took the recommendation._", w)...)
			}
		}
		return out
	})
}

// answer is the answer a to q under a bold label: the option it picks, by
// its letter and its text, or its words, and whether it takes the lead's
// recommendation.
func (s *styles) answer(label string, q status.Question, a run.Answer, width int) []string {
	text, rec := flow.Says(q, a)
	switch {
	case rec && text == "":
		text = "the lead's recommendation"
	case rec:
		text += " (the lead's recommendation)"
	}
	return s.markdown("**"+label+":** "+mdSafe(text), width)
}

// setView is how a question set is laid out: in an event's detail, or on
// the question page, which marks the question being answered, puts the
// option an empty answer takes on a bar, and shows the answers given.
type setView struct {
	reply   string
	p       *run.Pending
	current int                // the question being answered, by its index, or -1
	choice  int                // the option an empty answer takes, by its index, or -1
	answers map[int]run.Answer // the answers given, by question
	review  bool               // every open question has an answer, to send
}

// mdSafe is text a worker wrote, made safe to lay out as Markdown.
func mdSafe(s string) string { return strings.ToValidUTF8(safeTabs(strings.TrimSpace(s)), "\uFFFD") }

// setAt is where the parts of a question set are, in its lines.
type setAt struct {
	top       int   // the rule over the questions
	questions []int // where each question starts
	bar       int   // the first line on the bar, or -1
}

// setLines lays a question set out for width, under head, which ends with a
// blank line: the reply, then under a rule each question. It returns the
// lines, and where their parts are.
func (s *styles) setLines(head []string, v setView, width int) (out []string, at setAt) {
	w := min(width, console.Measure)
	qs := v.p.Questions
	out = slices.Clone(head)
	if reply := mdSafe(v.reply); reply != "" {
		out = append(append(out, s.markdown(reply, w)...), "")
	}
	// The heading is laid out apart from the reply, so the rule that
	// Markdown draws over a heading after text is drawn here.
	at.top, at.bar = len(out), -1
	out = append(out, s.markdownLine(markdown.SeparatorLine(w)), "")
	out = append(out, s.markdown("## The lead asks "+plural(len(qs), "question", "questions"), w)...)
	if v.review {
		// The review opens here, at the top of the questions, and says
		// what to do before the answers it shows.
		out = append(append(out, ""), s.asked("Every question has an answer: enter sends them to the lead, shift-tab goes back.", w)...)
	}
	for i, q := range qs {
		out = append(out, "")
		at.questions = append(at.questions, len(out))
		heading := fmt.Sprintf("Question %d of %d", i+1, len(qs))
		if i == v.current {
			out = append(out, s.asked("▸ "+heading+" · yours to answer", w)...)
		} else {
			out = append(out, s.markdown("### "+heading, w)...)
		}
		out = append(append(out, ""), s.markdown(mdSafe(q.Question), w)...)
		if len(q.Options) > 0 {
			choice := -1
			if i == v.current {
				choice = v.choice
			}
			options, bar := s.options(q, w, choice)
			if bar >= 0 {
				at.bar = len(out) + 1 + bar
			}
			out = append(append(out, ""), options...)
		}
		out = append(append(out, ""), s.markdown("**Recommended:** "+mdSafe(flow.Recommended(q)), w)...)
		out = append(append(out, ""), s.markdown(mdSafe(flow.CostLine(q)), w)...)
		if i < len(v.p.Auto) && v.p.Auto[i] != nil {
			out = append(append(out, ""), s.markdown("_Unattended: kingpin took the recommendation._", w)...)
		}
		if a, ok := v.answers[i]; ok {
			out = append(append(out, ""), s.answer("Your answer", q, a, w)...)
		}
	}
	return out, at
}

// asked is kingpin's own words to the person it waits on, wrapped to width.
func (s *styles) asked(text string, width int) []string {
	lines := strings.Split(ansi.Wrap(text, max(width, 1), ""), "\n")
	for i, l := range lines {
		lines[i] = s.ask.Render(strings.TrimRight(l, " "))
	}
	return lines
}

// optionHang is how far an option's text is indented: past its letter.
const optionHang = "     "

// options lays out a question's options, each under its letter in bold, its
// text as Markdown hanging past the letter, and the option an empty answer
// takes, choice, on a bar. When an option takes more than one line, a blank
// line comes between two options. It returns the lines, and the first on
// the bar, or -1.
func (s *styles) options(q status.Question, width, choice int) (out []string, bar int) {
	var blocks [][]string
	wraps := false
	for k := range q.Options {
		text := s.markdown(mdSafe(q.Option(k)), max(width-len(optionHang), 10))
		if len(text) == 0 {
			text = []string{""}
		}
		wraps = wraps || len(text) > 1
		letter := s.markdownStyle(markdown.Style{Bold: true}).Render(status.Letter(k))
		for j, l := range text {
			if j == 0 {
				text[j] = "  " + letter + "  " + l
			} else {
				text[j] = optionHang + l
			}
			if k == choice {
				text[j] = s.bar(text[j], width)
			}
		}
		blocks = append(blocks, text)
	}
	bar = -1
	for k, b := range blocks {
		if k > 0 && wraps {
			out = append(out, "")
		}
		if k == choice {
			bar = len(out)
		}
		out = append(out, b...)
	}
	return out, bar
}

// bar draws a line as the cursor's row is drawn in the panes, width cells
// wide: on a bar of the lead's color, or, without colors, in reverse video.
func (s *styles) bar(line string, width int) string {
	plain := ansi.Strip(line)
	plain += strings.Repeat(" ", max(width-ansi.StringWidth(plain), 0))
	if s.mono {
		return s.markCursor(plain, true)
	}
	return pen{bg: roleColor(profile.Lead), bar: true}.on(nil).Render(plain)
}

// turnFile is a turn's prompt.md or reply.md.
func turnFile(st *styles, d *run.Dir, r *row, name string) (*detail, error) {
	b, err := os.ReadFile(filepath.Join(d.TurnDir(r.turn), name))
	if err != nil {
		return nil, fmt.Errorf("turn %d has no %s yet", r.turn, name)
	}
	what := strings.TrimSuffix(name, ".md")
	return newDetail(st, fmt.Sprintf("turn %d · %s · %s", r.turn, r.role, what), what, markdownText(st, string(b))), nil
}

// roundReview is a round's review comment, or its findings when the comment
// was not written.
func roundReview(st *styles, d *run.Dir, round int) (*detail, error) {
	dir := d.RoundDir(round)
	if b, err := os.ReadFile(filepath.Join(dir, "review.md")); err == nil {
		return newDetail(st, fmt.Sprintf("round %d · review", round), "review", markdownText(st, string(b))), nil
	}
	b, err := os.ReadFile(filepath.Join(dir, "findings.json"))
	if err != nil {
		return nil, fmt.Errorf("round %d has no review yet", round)
	}
	var v any
	if json.Unmarshal(b, &v) == nil {
		if pretty, err := json.MarshalIndent(v, "", "  "); err == nil {
			b = pretty
		}
	}
	return newDetail(st, fmt.Sprintf("round %d · findings", round), "findings", fixed(st.code(plainText(strings.TrimRight(string(b), "\n"))))), nil
}
