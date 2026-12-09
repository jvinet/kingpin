package tui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/blairham/tuikit/tail"

	"github.com/pinpredict/kingpin/internal/console"
	"github.com/pinpredict/kingpin/internal/flow"
	"github.com/pinpredict/kingpin/internal/harness"
	"github.com/pinpredict/kingpin/internal/highlight"
	"github.com/pinpredict/kingpin/internal/markdown"
	"github.com/pinpredict/kingpin/internal/run"
	"github.com/pinpredict/kingpin/internal/status"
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
		d.view.ReplaceLines(d.lines(w))
	}
	d.view.Resize(w, h)
	if first {
		d.view.HandleScrollKey("g")
		if d.start != nil {
			// The view scrolls a line at a time, and stops at the end.
			for range d.start(w) {
				d.view.HandleScrollKey("j")
			}
		}
	}
}

// eventDetail is an event's whole text, under a line that says what it is.
// A tool call shows its argument whole, as the worker wrote it, colored in
// its language. What a worker writes for a person, its words, its plan and
// its questions, is Markdown, and a question set is laid out from its files
// in d, after the reply that asked it (questionsDetail). The rest is shown
// as it is: a tool's output, or kingpin's own words, would not read as
// Markdown, where a line that starts with # is a heading.
func eventDetail(st *styles, d *run.Dir, e harness.Event) *detail {
	raw := e
	e = clean(e)
	who := e.Role
	if who == "" {
		who = "kingpin"
	}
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
	case harness.KindText, flow.KindPlan, flow.KindQuestions:
		head := st.code(plainText(strings.TrimSuffix(lead, "\n")))
		if e.Kind == flow.KindQuestions && e.Questions > 0 {
			if set, err := flow.LoadQuestions(d, e.Questions); err == nil {
				return questionsDetail(st, title, head, set)
			}
		}
		text := markdownText(st, strings.TrimSpace(body))
		return newDetail(st, title, "event", func(width int) []string { return slices.Concat(head, text(width)) })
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
	md := func(s string) string { return strings.ToValidUTF8(safeTabs(strings.TrimSpace(s)), "\uFFFD") }
	reply := md(set.Reply)
	qs := set.Pending.Questions
	start := 0
	lines := func(width int) []string {
		w := min(width, console.Measure)
		out := slices.Clone(head) // it ends with a blank line
		if reply != "" {
			out = append(append(out, st.markdown(reply, w)...), "")
		}
		// The heading is laid out apart from the reply, so the rule that
		// Markdown draws over a heading after text is drawn here.
		start = len(out)
		out = append(out, st.markdownLine(markdown.SeparatorLine(w)), "")
		out = append(out, st.markdown("## The lead asks "+plural(len(qs), "question", "questions"), w)...)
		for i, q := range qs {
			out = append(append(out, ""), st.markdown(fmt.Sprintf("### Question %d of %d", i+1, len(qs)), w)...)
			out = append(append(out, ""), st.markdown(md(q.Question), w)...)
			if len(q.Options) > 0 {
				out = append(append(out, ""), st.options(q, w)...)
			}
			out = append(append(out, ""), st.markdown("**Recommended:** "+md(flow.Recommended(q)), w)...)
			out = append(append(out, ""), st.markdown(md(flow.CostLine(q)), w)...)
			if i < len(set.Pending.Auto) && set.Pending.Auto[i] != nil {
				out = append(append(out, ""), st.markdown("_Unattended: kingpin took the recommendation._", w)...)
			}
		}
		return out
	}
	d := newDetail(st, title, "event", lines)
	d.start = func(width int) int {
		lines(width)
		return start
	}
	return d
}

// optionHang is how far an option's text is indented: past its letter.
const optionHang = "     "

// options lays out a question's options, each under its letter in bold, its
// text as Markdown hanging past the letter. When an option takes more than
// one line, a blank line comes between two options.
func (s *styles) options(q status.Question, width int) []string {
	var blocks [][]string
	wraps := false
	for k := range q.Options {
		text := s.markdown(strings.ToValidUTF8(safeTabs(q.Option(k)), "\uFFFD"), max(width-len(optionHang), 10))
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
		}
		blocks = append(blocks, text)
	}
	var out []string
	for k, b := range blocks {
		if k > 0 && wraps {
			out = append(out, "")
		}
		out = append(out, b...)
	}
	return out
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
