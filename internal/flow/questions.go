package flow

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/pinpredict/kingpin/internal/run"
	"github.com/pinpredict/kingpin/internal/status"
)

// QuestionSet is a question set as the run directory holds it, for a
// reader: the questions, the answers kingpin took itself in an unattended
// run, the text of the lead's reply that asked, which the questions refer
// to, and once the set is answered, a person's answers.
type QuestionSet struct {
	Pending run.Pending
	Reply   string // "" when the reply has no text before its status
	// Answered is whether the set was answered, and Answers are a person's
	// answers, in the order of the open questions (Answer gives each
	// question's). A set kingpin answered whole has none.
	Answered bool
	Answers  []run.Answer
}

// Answer is the answer that question i took: kingpin's own in an unattended
// run, or a person's. Says tells what it comes to.
func (s *QuestionSet) Answer(i int) run.Answer { return answerFor(&s.Pending, s.Answers, i) }

// LoadQuestions reads question set n.
func LoadQuestions(d *run.Dir, n int) (*QuestionSet, error) {
	set := &QuestionSet{Pending: run.Pending{N: n}}
	if err := d.ReadJSON(filepath.Join(d.QuestionsDir(n), "questions.json"), &set.Pending.Questions); err != nil {
		return nil, fmt.Errorf("question set %d: %w", n, err)
	}
	// Only an unattended run writes auto.json.
	if err := d.ReadJSON(filepath.Join(d.QuestionsDir(n), "auto.json"), &set.Pending.Auto); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("question set %d: %w", n, err)
	}
	switch err := d.ReadJSON(filepath.Join(d.QuestionsDir(n), "answers.json"), &set.Answers); {
	case err == nil:
		set.Answered = true
	case !errors.Is(err, fs.ErrNotExist):
		return nil, fmt.Errorf("question set %d: %w", n, err)
	}
	b, err := os.ReadFile(filepath.Join(d.TurnDir(n), "reply.md"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("question set %d: %w", n, err)
	}
	if r, err := status.Parse(string(b)); err == nil {
		set.Reply = r.Text
	}
	return set, nil
}

// RenderQuestions lays a question set out as plain text, as the events
// pane, the console and kingpin watch show it (the design doc's "Questions
// for a person" has an example): each question's number and text, then each
// option under its letter, the recommendation by the option's letter, and
// what a wrong guess would cost. A blank line comes between two questions.
// Each paragraph of a question, each option and the recommendation is one
// line, which a reader wraps under the line's own indent and its number or
// letter (console.Wrap).
func RenderQuestions(p *run.Pending) string {
	var b strings.Builder
	for i, q := range p.Questions {
		if i > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(RenderQuestion(i+1, q))
		if i < len(p.Auto) && p.Auto[i] != nil {
			b.WriteString("\n" + strings.Repeat(" ", len(strconv.Itoa(i+1))+2) + "Unattended: kingpin took the recommendation.")
		}
	}
	return b.String()
}

// RenderQuestion lays out question n of a set as RenderQuestions does, with
// no newline after its last line.
func RenderQuestion(n int, q status.Question) string {
	var b strings.Builder
	num := strconv.Itoa(n) + ". "
	hang := strings.Repeat(" ", len(num))
	for k, para := range paragraphs(q.Question) {
		if k == 0 {
			b.WriteString(num + para + "\n")
		} else {
			b.WriteString(hang + para + "\n")
		}
	}
	for k := range q.Options {
		fmt.Fprintf(&b, "%s%s. %s\n", hang, status.Letter(k), oneLine(q.Option(k)))
	}
	b.WriteString(hang + "Recommended: " + Recommended(q) + "\n")
	b.WriteString(hang + CostLine(q))
	return b.String()
}

// Recommended is what the lead recommends, on one line: the option's letter
// and why, or, when it recommends none of the options, its answer.
func Recommended(q status.Question) string {
	k, why := q.Recommends()
	switch {
	case k < 0:
		return oneLine(why)
	case why == "":
		return status.Letter(k)
	}
	return status.Letter(k) + " — " + oneLine(why)
}

// CostLine says what a wrong guess would cost to undo, as a sentence.
func CostLine(q status.Question) string {
	s := "A wrong guess is " + q.Cost + " to undo"
	if why := oneLine(q.Why); why != "" {
		s += ": " + why
	}
	if !strings.ContainsAny(s[len(s)-1:], ".!?") {
		s += "."
	}
	return s
}

// paragraphBreak is a blank line, which ends a paragraph.
var paragraphBreak = regexp.MustCompile(`\n[ \t]*\n`)

// paragraphs are s's paragraphs, each on one line. There is at least one,
// which may be empty.
func paragraphs(s string) []string {
	var out []string
	for _, para := range paragraphBreak.Split(strings.TrimSpace(s), -1) {
		if para = oneLine(para); para != "" {
			out = append(out, para)
		}
	}
	if len(out) == 0 {
		return []string{""}
	}
	return out
}
