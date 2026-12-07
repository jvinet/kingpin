package main

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/pinpredict/kingpin/internal/flow"
	"github.com/pinpredict/kingpin/internal/run"
)

// answerMark ends a question's text in the answers file; the answer goes
// below it.
const answerMark = "Your answer (blank takes the recommendation):"

// answersTemplate is the file `kingpin answer` opens in the editor: each open
// question under a "## n." heading, numbered as the lead numbered them, with
// room for its answer.
func answersTemplate(p *run.Pending) string {
	var b strings.Builder
	for _, i := range p.Open() {
		q := p.Questions[i]
		fmt.Fprintf(&b, "## %d. %s\n\n", i+1, strings.TrimSpace(q.Question))
		if len(q.Options) > 0 {
			fmt.Fprintf(&b, "Options: %s\n", strings.Join(q.Options, " | "))
		}
		fmt.Fprintf(&b, "Recommendation: %s\n", strings.TrimSpace(q.Recommendation))
		cost := "A wrong guess is " + q.Cost + " to undo"
		if q.Why != "" {
			cost += ": " + strings.TrimSpace(q.Why)
		}
		fmt.Fprintf(&b, "%s.\n\n%s\n\n\n", strings.TrimSuffix(cost, "."), answerMark)
	}
	b.WriteString(flow.Scissors + "\n")
	b.WriteString("# Answer each question below its \"" + answerMark + "\" line.\n")
	b.WriteString("# An answer left blank takes the lead's recommendation. Everything from the\n")
	b.WriteString("# line above down is dropped. Delete every heading to send no answers.\n")
	if auto := len(p.Questions) - len(p.Open()); auto > 0 {
		fmt.Fprintf(&b, "#\n# kingpin took the recommendation on %d question(s) marked cheap to undo:\n", auto)
		for i, q := range p.Questions {
			if i < len(p.Auto) && p.Auto[i] != nil {
				fmt.Fprintf(&b, "#   %d. %s\n", i+1, oneLine(q.Question))
			}
		}
	}
	return b.String()
}

var answerHeading = regexp.MustCompile(`(?m)^## (\d+)\.`)

// parseAnswers reads an answers file back, in the order of the open
// questions. It returns nil, and no error, when every heading was deleted.
func parseAnswers(p *run.Pending, text string) ([]run.Answer, error) {
	if i := strings.Index(text, flow.Scissors); i >= 0 {
		text = text[:i]
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	locs := answerHeading.FindAllStringSubmatchIndex(text, -1)
	if len(locs) == 0 {
		return nil, nil
	}
	got := map[int]string{}
	for k, loc := range locs {
		end := len(text)
		if k+1 < len(locs) {
			end = locs[k+1][0]
		}
		n, _ := strconv.Atoi(text[loc[2]:loc[3]])
		section := text[loc[0]:end]
		_, ans, ok := strings.Cut(section, answerMark)
		if !ok {
			return nil, fmt.Errorf("question %d: the %q line is missing, so kingpin cannot tell the answer from the question", n, answerMark)
		}
		if _, dup := got[n]; dup {
			return nil, fmt.Errorf("question %d appears twice", n)
		}
		got[n] = strings.TrimSpace(ans)
	}
	var out []run.Answer
	for _, i := range p.Open() {
		a, ok := got[i+1]
		if !ok {
			return nil, fmt.Errorf("question %d is missing: answer every question, or delete every heading to send none", i+1)
		}
		delete(got, i+1)
		out = append(out, run.Answer{Answer: a, Default: a == ""})
	}
	for n := range got {
		return nil, fmt.Errorf("there is no open question %d", n)
	}
	return out, nil
}

// defaultAnswers takes the recommendation on every open question.
func defaultAnswers(p *run.Pending) []run.Answer {
	out := make([]run.Answer, len(p.Open()))
	for k := range out {
		out[k] = run.Answer{Default: true}
	}
	return out
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
