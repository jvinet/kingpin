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

// answersTemplate is the file `kingpin answer` opens in the editor: the
// lead's reply that asked, quoted, for the questions refer to it; then each
// open question under a "## n." heading, numbered as the lead numbered them
// and laid out as everywhere else, with room for its answer.
func answersTemplate(p *run.Pending, reply string) string {
	var b strings.Builder
	if reply = strings.TrimSpace(reply); reply != "" {
		// Quoted, so that no line of it reads as a question's heading.
		b.WriteString("> The lead's reply, which its questions refer to:\n>\n")
		for _, l := range strings.Split(reply, "\n") {
			b.WriteString(strings.TrimRight("> "+l, " \t") + "\n")
		}
		b.WriteString("\n")
	}
	for _, i := range p.Open() {
		fmt.Fprintf(&b, "## %s\n\n%s\n\n\n", flow.RenderQuestion(i+1, p.Questions[i]), answerMark)
	}
	b.WriteString(flow.Scissors + "\n")
	b.WriteString("# Answer each question below its \"" + answerMark + "\" line.\n")
	b.WriteString("# A letter picks that option, and an answer left blank takes the lead's\n")
	b.WriteString("# recommendation. Everything from the line above down is dropped. Delete\n")
	b.WriteString("# every heading to send no answers.\n")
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

// answersFile is the answers file for the set p of the run in dir, with the
// reply that asked it when the run directory still has it.
func answersFile(dir *run.Dir, p *run.Pending) string {
	reply := ""
	if set, err := flow.LoadQuestions(dir, p.N); err == nil {
		reply = set.Reply
	}
	return answersTemplate(p, reply)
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
		if bad := p.Questions[i].CheckAnswer(a); bad != "" {
			return nil, fmt.Errorf("question %d: %s", i+1, bad)
		}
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
