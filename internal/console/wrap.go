package console

import (
	"regexp"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/pinpredict/kingpin/internal/flow"
	"github.com/pinpredict/kingpin/internal/harness"
	"github.com/pinpredict/kingpin/internal/run"
)

// Measure is the widest that kingpin lays out a block of prose, such as a
// question set: lines much wider are hard to read, on a wide terminal.
const Measure = 100

// hanging is what starts a line before its text: its indent, the bars of a
// quote, and a list marker ("1. ", "A. ", "- ").
var hanging = regexp.MustCompile(`^[ │]*(?:(?:[0-9]{1,3}|[A-Z])\. +|[-*+] +)?`)

// Wrap wraps line to width cells, at spaces where it can. Its continuation
// lines start where its text does, so that a wrapped option or paragraph
// reads as one block under its number or letter, and a quote's bars go on
// down its lines. line may carry ANSI styles. A width of 0, or a line that
// fits, leaves line whole.
func Wrap(line string, width int) []string {
	if width <= 0 || ansi.StringWidth(line) <= width {
		return []string{line}
	}
	lead := hanging.FindString(ansi.Strip(line))
	hang := ansi.StringWidth(lead)
	if hang > width/2 {
		lead, hang = "", 0
	}
	// The continuation lines keep a quote's bars, and blank the rest.
	cont := strings.Map(func(r rune) rune {
		if r == '│' {
			return r
		}
		return ' '
	}, lead)
	body := strings.Split(ansi.Wrap(ansi.Cut(line, hang, ansi.StringWidth(line)), width-hang, ""), "\n")
	out := make([]string, len(body))
	for i, l := range body {
		l = strings.TrimRight(l, " ")
		if i == 0 {
			out[i] = ansi.Cut(line, 0, hang) + l
		} else {
			out[i] = cont + l
		}
	}
	return out
}

// WithReply is a question set's event e with the text of the lead's reply
// that asked quoted before the questions, which refer to it, as the console
// and kingpin watch show it. Any other event, or a set whose reply cannot be
// read or has no text, is e as it is.
func WithReply(d *run.Dir, e harness.Event) harness.Event {
	if e.Kind != flow.KindQuestions || e.Questions == 0 {
		return e
	}
	set, err := flow.LoadQuestions(d, e.Questions)
	if err != nil || strings.TrimSpace(set.Reply) == "" {
		return e
	}
	lines := strings.Split(strings.TrimSpace(set.Reply), "\n")
	for i, l := range lines {
		if l = strings.TrimRight(l, " \t"); l == "" {
			lines[i] = "│"
		} else {
			lines[i] = "│ " + l
		}
	}
	e.Text = strings.Join(lines, "\n") + "\n\n" + e.Text
	return e
}
