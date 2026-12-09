package status

import (
	"strings"
	"testing"
)

// A label a lead put on an option itself is dropped when it names that
// option, as leads labeled them before kingpin lettered them. The labels
// are the ones four magellan runs used on 2026-12-07 and 08.
func TestOptionDropsTheLeadsOwnLabel(t *testing.T) {
	q := Question{Options: []string{
		"A: The stopgap. Write the books as generic rows.",
		"(b) Build a detach in both lanes.",
		"c) Hold the run until the issue is answered",
		"Option D: Approve as proposed",
		"5. Wait for trading",
		"F — Leave range legs as generic rows",
	}}
	want := []string{
		"The stopgap. Write the books as generic rows.",
		"Build a detach in both lanes.",
		"Hold the run until the issue is answered",
		"Approve as proposed",
		"Wait for trading",
		"Leave range legs as generic rows",
	}
	for i := range q.Options {
		if got := q.Option(i); got != want[i] {
			t.Errorf("option %s: %q, want %q", Letter(i), got, want[i])
		}
	}
	// Kept whole: a label that names another option, a letter that is a
	// word, an abbreviation, and a label with nothing after it.
	q = Question{Options: []string{"B: the second", "A sixth market type for range legs", "e.g. a total over N-0.5 rounds", "D:"}}
	for i, o := range q.Options {
		if got := q.Option(i); got != o {
			t.Errorf("option %s: %q, want it whole", Letter(i), got)
		}
	}
}

// The recommended option is Recommended's. Without it, it is the option the
// recommendation starts by naming, with a label or in the option's own
// words, and what names it is dropped from the text shown after it.
func TestRecommends(t *testing.T) {
	abc := []string{"Type the books now", "Ship the typing behind a setting", "Hold the issue"}
	for name, c := range map[string]struct {
		q    Question
		i    int
		text string
	}{
		"recommended":                         {Question{Options: abc, Recommended: "B", Recommendation: "no regression for traders"}, 1, "no regression for traders"},
		"recommended, and labeled the same":   {Question{Options: abc, Recommended: "B", Recommendation: "b: no regression"}, 1, "no regression"},
		"recommended, and labeled another":    {Question{Options: abc, Recommended: "B", Recommendation: "A: it is simpler"}, 1, "A: it is simpler"},
		"a lead's label":                      {Question{Options: abc, Recommendation: "A: it gets every book onto the bout now"}, 0, "it gets every book onto the bout now"},
		"a lead's label in parentheses":       {Question{Options: abc, Recommendation: "(c). The residue touches no trading path."}, 2, "The residue touches no trading path."},
		"the option's own words":              {Question{Options: []string{"Approve as proposed", "Approve with changes (say which)"}, Recommendation: "Approve as proposed: it is the proposal already put to trading"}, 0, "it is the proposal already put to trading"},
		"the option's words, whole":           {Question{Options: []string{"keep it", "drop it"}, Recommendation: "keep it"}, 0, ""},
		"an option's words, then a comma":     {Question{Options: []string{"Keep", "Keep both"}, Recommendation: "Keep both, since neither is used"}, 1, "since neither is used"},
		"the longest option that fits":        {Question{Options: []string{"Stop.", "Stop. Leave it blocked"}, Recommendation: "Stop. Leave it blocked: nothing else is safe"}, 1, "nothing else is safe"},
		"an option's words, then more words":  {Question{Options: []string{"Keep", "Keep both"}, Recommendation: "Keep both APIs"}, -1, "Keep both APIs"},
		"an ordinal":                          {Question{Options: abc, Recommendation: "The first option. It follows decision 5."}, -1, "The first option. It follows decision 5."},
		"a letter that is a word":             {Question{Options: abc, Recommendation: "A sixth type would be cleaner"}, -1, "A sixth type would be cleaner"},
		"a label past the options":            {Question{Options: abc, Recommendation: "D: none of these"}, -1, "D: none of these"},
		"no options":                          {Question{Recommendation: "401"}, -1, "401"},
		"no options, and a label-like answer": {Question{Recommendation: "A: the first"}, -1, "A: the first"},
	} {
		if i, text := c.q.Recommends(); i != c.i || text != c.text {
			t.Errorf("%s: option %d, %q; want %d, %q", name, i, text, c.i, c.text)
		}
	}
}

// An answer that is nothing but an option's letter, or its whole text,
// picks the option. Anything else is the person's own words.
func TestPicks(t *testing.T) {
	q := Question{Options: []string{"keep it", "drop it", "(c) wait"}}
	for answer, want := range map[string]int{
		"b": 1, "B": 1, " B. ": 1, "(b)": 1, "b)": 1, "option B": 1, "Option c": 2,
		"drop it": 1, "DROP IT": 1, "wait": 2,
		"d": -1, "b, but keep the flag off in prd": -1, "": -1, "bb": -1, "keep": -1,
	} {
		if got := q.Picks(answer); got != want {
			t.Errorf("%q picks %d, want %d", answer, got, want)
		}
	}
	if got := (Question{}).Picks("a"); got != -1 {
		t.Errorf("a question with no options: %q picks %d", "a", got)
	}
}

func TestCheckQuestionsRecommended(t *testing.T) {
	ask := func(q string) Reply {
		return parse(t, "x\n```json\n"+`{"status":"questions","questions":[`+q+`]}`+"\n```")
	}
	s, p := CheckQuestions(ask(`{"question":"q","options":["a","b","c"],"recommended":" (c) ","recommendation":"why","cost":"cheap"}`))
	if len(p) != 0 || s.Questions[0].Recommended != "C" {
		t.Errorf("a letter in parentheses: %q %v", s.Questions[0].Recommended, p)
	}
	for name, c := range map[string]struct{ q, want string }{
		"past the options": {`{"question":"q","options":["a","b","c"],"recommended":"D","recommendation":"why","cost":"cheap"}`, `the letter of one of the options, A to C, not "D"`},
		"not a letter":     {`{"question":"q","options":["a","b"],"recommended":"2","recommendation":"why","cost":"cheap"}`, `A to B, not "2"`},
		"no options":       {`{"question":"q","recommended":"A","recommendation":"401","cost":"cheap"}`, "this question has none"},
		"too many options": {`{"question":"q","options":[` + strings.Repeat(`"o",`, 26) + `"o"],"recommendation":"why","cost":"cheap"}`, "27 options; kingpin letters them A to Z"},
	} {
		if _, p := CheckQuestions(ask(c.q)); len(p) != 1 || !strings.Contains(p[0], c.want) {
			t.Errorf("%s: %v, want a problem with %q", name, p, c.want)
		}
	}
}

// A letter that names none of the options is refused, so that a slip is not
// sent to the lead as an answer. Anything else is taken.
func TestCheckAnswer(t *testing.T) {
	q := Question{Options: []string{"keep it", "drop it", "wait"}}
	for answer, want := range map[string]string{
		"b": "", "drop it": "", "": "", "d, but later": "", "keep": "",
		"d":   "there is no option D: the options are A to C, or answer in your own words",
		"(z)": "there is no option Z: the options are A to C, or answer in your own words",
	} {
		if got := q.CheckAnswer(answer); got != want {
			t.Errorf("%q: %q, want %q", answer, got, want)
		}
	}
	if got := (Question{}).CheckAnswer("d"); got != "" {
		t.Errorf("a question with no options refuses %q: %q", "d", got)
	}
}
