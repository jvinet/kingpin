package tui

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/pinpredict/kingpin/internal/console"
	"github.com/pinpredict/kingpin/internal/flow"
	"github.com/pinpredict/kingpin/internal/harness"
	"github.com/pinpredict/kingpin/internal/profile"
	"github.com/pinpredict/kingpin/internal/run"
	"github.com/pinpredict/kingpin/internal/status"
)

// The detail of a question set shows the reply that asked it, then each
// question: its options under their letters, the recommendation by the
// option's letter, and what a wrong guess would cost.
func TestTheDetailOfAQuestionSet(t *testing.T) {
	a := newFixture(t).asking().answered().app(true, 120, 40)
	press(a, "tab", "k", "enter")
	if a.detail == nil || a.onPage() {
		t.Fatalf("enter on the questions opened no detail, or the page:\n%s", strings.Join(screen(a), "\n"))
	}
	text := strings.Join(screen(a), "\n")
	at := -1
	for _, want := range []string{
		"Two things are unclear.", "The lead asks 2 questions", "▸ Question 1 of 2", "Keep the old API?",
		"  A  keep it", "  B  drop it", "Recommended: A", "A wrong guess is cheap to undo.",
		"▸ Question 2 of 2", "Which error code?", "Recommended: 401", "A wrong guess is expensive to undo.",
	} {
		i := strings.Index(text, want)
		if i < 0 {
			t.Errorf("the detail lacks %q:\n%s", want, text)
			continue
		}
		if i < at {
			t.Errorf("%q is out of order:\n%s", want, text)
		}
		at = i
	}
	// Options that each fit on a line have no blank line between them.
	lines := detailText(a)
	if i := slices.Index(lines, "  A  keep it"); i < 0 || i+1 >= len(lines) || lines[i+1] != "  B  drop it" {
		t.Errorf("a blank line between options that fit:\n%s", strings.Join(lines, "\n"))
	}
}

// detailText is the text in the detail's frame, each line without the
// frame and the spaces after it.
func detailText(a *App) []string {
	var out []string
	in := false
	for _, l := range screen(a) {
		switch {
		case strings.HasPrefix(l, "╭") && !in:
			in = true
		case strings.HasPrefix(l, "╰") && in:
			return out
		case in:
			out = append(out, strings.TrimRight(strings.TrimSuffix(strings.TrimPrefix(l, "│"), "│"), " "))
		}
	}
	return out
}

// The detail is laid out at most console.Measure wide, and a long option
// hangs under its text, past its letter, with a blank line before the next
// option. A question kingpin answered itself in an unattended run says so.
func TestTheDetailOfALongQuestion(t *testing.T) {
	f := newFixture(t).running()
	long := strings.Repeat("word ", 40) + "end"
	qs := []status.Question{{Question: strings.Repeat("Which way? ", 30), Options: []string{long, "short"}, Recommendation: "r", Cost: status.Cheap}}
	if err := f.dir.WriteJSON(filepath.Join(f.dir.QuestionsDir(1), "questions.json"), qs); err != nil {
		t.Fatal(err)
	}
	if err := f.dir.WriteJSON(filepath.Join(f.dir.QuestionsDir(1), "auto.json"), []*run.Answer{{Answer: "r", Default: true}}); err != nil {
		t.Fatal(err)
	}
	f.log(harness.Event{Kind: flow.KindQuestions, Role: profile.Lead, Text: flow.RenderQuestions(&run.Pending{N: 1, Questions: qs}), Questions: 1})
	a := f.app(true, 160, 50)
	press(a, "tab", "$", "enter", "g")
	lines := detailText(a)
	if len(lines) == 0 {
		t.Fatalf("no detail:\n%s", strings.Join(screen(a), "\n"))
	}
	var option []string
	for i, l := range lines {
		if w := ansi.StringWidth(l); w > console.Measure {
			t.Errorf("a line of %d cells, past the measure: %q", w, l)
		}
		if strings.HasPrefix(l, "  A  word") {
			for _, o := range lines[i:] {
				if o == "" {
					break
				}
				option = append(option, o)
			}
			if i+len(option)+1 >= len(lines) || lines[i+len(option)+1] != "  B  short" {
				t.Errorf("no blank line between a long option and the next:\n%s", strings.Join(lines, "\n"))
			}
		}
	}
	if len(option) < 2 {
		t.Fatalf("the long option did not wrap:\n%s", strings.Join(lines, "\n"))
	}
	for _, l := range option[1:] {
		if !strings.HasPrefix(l, optionHang+"word") && !strings.HasPrefix(l, optionHang+"end") {
			t.Errorf("a line of the option does not hang past its letter: %q", l)
		}
	}
	if !slices.Contains(lines, "Unattended: kingpin took the recommendation.") {
		t.Errorf("the unattended mark is missing:\n%s", strings.Join(lines, "\n"))
	}
}

// The questions refer to the reply that asked them, which can be long: the
// detail opens where the questions start, under a rule, and the reply is
// above them.
func TestTheDetailOpensAtTheQuestions(t *testing.T) {
	var reply strings.Builder
	reply.WriteString("The first line of the reply.\n\n")
	for i := range 60 {
		fmt.Fprintf(&reply, "- point %d\n", i)
	}
	// At 30 rows, the questions take more than the frame: it opens on them.
	a := newFixture(t).askingAfter(reply.String()).answered().app(true, 120, 30)
	press(a, "tab", "k", "enter")
	// The frame's first line is the rule over the questions' heading.
	lines := screen(a)
	frame := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "╭") })
	if frame < 0 || frame+3 >= len(lines) || !strings.Contains(lines[frame+1], "│────") || !strings.Contains(lines[frame+3], "│The lead asks 2 questions") {
		t.Errorf("the detail does not open at the questions:\n%s", strings.Join(lines, "\n"))
	}
	if strings.Contains(strings.Join(lines, "\n"), "The first line of the reply.") {
		t.Error("the reply's first line shows")
	}
	press(a, "g")
	if text := strings.Join(screen(a), "\n"); !strings.Contains(text, "The first line of the reply.") {
		t.Errorf("the reply is not above the questions:\n%s", text)
	}
	// Questions shorter than the frame end it, under the reply's last lines.
	a = newFixture(t).askingAfter(reply.String()).answered().app(true, 120, 40)
	press(a, "tab", "k", "enter")
	text := strings.Join(screen(a), "\n")
	if !strings.Contains(text, "point 59") || !strings.Contains(text, "A wrong guess is expensive to undo.") || strings.Contains(text, "point 30") {
		t.Errorf("the questions do not end the frame:\n%s", text)
	}
	// A short reply and its questions fit: the detail shows them all.
	a = newFixture(t).asking().answered().app(true, 120, 40)
	press(a, "tab", "k", "enter")
	if text := strings.Join(screen(a), "\n"); !strings.Contains(text, "Two things are unclear.") {
		t.Errorf("a short reply is scrolled off:\n%s", text)
	}
}

// A set from before events named their set, or whose files are gone, shows
// its event's text.
func TestTheDetailOfAnUnnamedSet(t *testing.T) {
	f := newFixture(t).running()
	p := &run.Pending{N: 1, Questions: []status.Question{{Question: "Keep it?", Options: []string{"yes", "no"}, Recommendation: "yes", Cost: status.Cheap}}}
	f.log(harness.Event{Kind: flow.KindQuestions, Role: profile.Lead, Text: flow.RenderQuestions(p)})
	a := f.app(true, 120, 40)
	press(a, "tab", "$", "enter")
	text := strings.Join(screen(a), "\n")
	if !strings.Contains(text, "Keep it?") || strings.Contains(text, "The lead asks") {
		t.Errorf("the detail:\n%s", text)
	}
}

// The detail of a set's answers event shows what each question was
// answered: an option by its letter and its text, a person's own words, and
// the lead's recommendation, marked, when an empty answer took it.
func TestTheDetailOfTheAnswers(t *testing.T) {
	cases := map[string]struct {
		answers []run.Answer
		want    []string
	}{
		"a letter and the recommendation": {
			answers: []run.Answer{{Answer: "b"}, {Default: true}},
			want:    []string{"Answer: B: drop it", "Answer: 401 (the lead's recommendation)"},
		},
		"words and the recommended option": {
			answers: []run.Answer{{Default: true}, {Answer: "403, as the spec says"}},
			want:    []string{"Answer: A: keep it (the lead's recommendation)", "Answer: 403, as the spec says"},
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			a := newFixture(t).asking().answered(c.answers...).app(true, 120, 40)
			press(a, "tab", "enter")
			lines := detailText(a)
			if len(lines) == 0 || !strings.Contains(lines[0], "lead · answers") {
				t.Fatalf("enter on the answers opened no detail:\n%s", strings.Join(screen(a), "\n"))
			}
			text := strings.Join(lines, "\n")
			at := -1
			for _, want := range []string{
				"question set 1 answered", "Question 1 of 2", "Keep the old API?", c.want[0],
				"Question 2 of 2", "Which error code?", c.want[1],
			} {
				i := strings.Index(text, want)
				if i < 0 {
					t.Errorf("the detail lacks %q:\n%s", want, text)
					continue
				}
				if i < at {
					t.Errorf("%q is out of order:\n%s", want, text)
				}
				at = i
			}
			// The set's own detail has the reply and the options.
			for _, not := range []string{"Two things are unclear.", "Recommended:"} {
				if strings.Contains(text, not) {
					t.Errorf("the answers' detail shows %q:\n%s", not, text)
				}
			}
		})
	}
}

// In an unattended run, the answers' detail marks the question kingpin
// answered itself, and a person's answer goes to the question left open.
func TestTheDetailOfUnattendedAnswers(t *testing.T) {
	f := newFixture(t).asking()
	if err := f.dir.WriteJSON(filepath.Join(f.dir.QuestionsDir(1), "auto.json"), []*run.Answer{{Answer: "keep it", Default: true}, nil}); err != nil {
		t.Fatal(err)
	}
	a := f.answered(run.Answer{Answer: "418"}).app(true, 120, 40)
	press(a, "tab", "enter")
	text := strings.Join(detailText(a), "\n")
	at := -1
	for _, want := range []string{
		"Keep the old API?", "Answer: A: keep it (the lead's recommendation)", "Unattended: kingpin took the recommendation.",
		"Which error code?", "Answer: 418",
	} {
		i := strings.Index(text, want)
		if i < 0 {
			t.Errorf("the detail lacks %q:\n%s", want, text)
			continue
		}
		if i < at {
			t.Errorf("%q is out of order:\n%s", want, text)
		}
		at = i
	}
	if strings.Count(text, "Unattended:") != 1 {
		t.Errorf("not one question marked unattended:\n%s", text)
	}
}

// An answers event from before events named their set, or whose set has no
// answers file, shows its event's text.
func TestTheDetailOfAnswersWithNoFile(t *testing.T) {
	f := newFixture(t).asking()
	f.log(harness.Event{Kind: flow.KindAnswers, Role: profile.Lead, Text: "question set 1 answered", Questions: 1})
	a := f.app(true, 120, 40)
	press(a, "tab", "enter")
	text := strings.Join(detailText(a), "\n")
	if !strings.Contains(text, "question set 1 answered") || strings.Contains(text, "Question 1 of 2") {
		t.Errorf("the detail:\n%s", text)
	}
}

// Wrapped, a long option's lines hang under its text, past its letter.
func TestALongOptionWrapsUnderItsLetter(t *testing.T) {
	f := newFixture(t).running()
	long := strings.Repeat("word ", 40) + "end"
	p := &run.Pending{N: 1, Questions: []status.Question{{Question: "Which?", Options: []string{"short", long}, Recommendation: "r", Cost: status.Cheap}}}
	f.log(harness.Event{Kind: flow.KindQuestions, Role: profile.Lead, Text: flow.RenderQuestions(p)})
	a := f.app(true, 120, 40)
	press(a, "tab", "w")
	var option []string
	for _, l := range screen(a) {
		if strings.Contains(l, "B. word") || len(option) > 0 && strings.Contains(l, "word") {
			option = append(option, l)
		}
	}
	if len(option) < 2 {
		t.Fatalf("the long option did not wrap:\n%s", strings.Join(screen(a), "\n"))
	}
	col := strings.Index(option[0], "word")
	for _, l := range option[1:] {
		if i := strings.Index(l, "word"); i != col && !strings.Contains(l, " end") {
			t.Errorf("a line of the option starts at %d, not %d under its text:\n%s", i, col, strings.Join(option, "\n"))
		}
	}
}

// A letter that names none of the options is refused, and stays in the line
// to be put right; the placeholder names the option an empty answer takes.
func TestALetterThatNamesNoOptionIsRefused(t *testing.T) {
	f := newFixture(t).asking()
	a := f.app(true, 120, 40)
	press(a, "i")
	if ph := a.input.in.Placeholder; ph != "enter takes A; ↑/↓ choose; or type a letter or your own words" {
		t.Errorf("placeholder %q", ph)
	}
	typeIn(a, "c")
	press(a, "enter")
	if !strings.Contains(a.flash, "There is no option C: the options are A to B, or answer in your own words.") {
		t.Errorf("flash %q", a.flash)
	}
	if len(a.answers) != 0 || a.input.value() != "c" {
		t.Errorf("answers %+v, the line holds %q", a.answers, a.input.value())
	}
	a.input.setValue("b")
	press(a, "enter")
	if len(a.answers) != 1 || a.answers[0].Answer != "b" {
		t.Errorf("answers %+v", a.answers)
	}
	// Question 2 has no options: its suggestion is the recommendation.
	if got := a.suggestInput(""); len(got) != 1 || got[0] != "401" {
		t.Errorf("suggestions %q", got)
	}
}
