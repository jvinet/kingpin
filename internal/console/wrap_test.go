package console

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/pinpredict/kingpin/internal/flow"
	"github.com/pinpredict/kingpin/internal/harness"
	"github.com/pinpredict/kingpin/internal/profile"
	"github.com/pinpredict/kingpin/internal/run"
	"github.com/pinpredict/kingpin/internal/status"
)

// A wrapped line's continuation lines start where its text does: past its
// indent and its number or letter, and with a quote's bars.
func TestWrap(t *testing.T) {
	for name, c := range map[string]struct {
		line  string
		width int
		want  []string
	}{
		"an option": {"   B. Ship the typing behind a setting in both lanes", 24,
			[]string{"   B. Ship the typing", "      behind a setting", "      in both lanes"}},
		"a question": {"10. Which store should the cache use?", 20,
			[]string{"10. Which store", "    should the cache", "    use?"}},
		"a quote": {"│ - one two three four five", 14,
			[]string{"│ - one two", "│   three four", "│   five"}},
		"a blank quote line": {"│", 4, []string{"│"}},
		"no marker":          {"one two three", 8, []string{"one two", "three"}},
		"fits":               {"   A. keep it", 13, []string{"   A. keep it"}},
		"no width":           {"   A. keep it", 0, []string{"   A. keep it"}},
		// An indent of more than half the width would leave too little
		// room: the line wraps from the edge.
		"a deep indent": {"          A. one two three", 20, []string{"          A. one two", "three"}},
		"a long word":   {"   A. abcdefghijklmnop", 12, []string{"   A. abcdef", "      ghijkl", "      mnop"}},
	} {
		if got := Wrap(c.line, c.width); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
	// A styled line wraps at the same places, and keeps its styles.
	styled := "   B. " + ANSI("Ship the typing behind a setting", StyleBold) + " in both lanes"
	got := Wrap(styled, 24)
	var plain []string
	for _, l := range got {
		plain = append(plain, ansi.Strip(l))
	}
	if want := []string{"   B. Ship the typing", "      behind a setting", "      in both lanes"}; !slices.Equal(plain, want) {
		t.Errorf("styled: %q, want %q", plain, want)
	}
	if !strings.Contains(got[0], "\x1b[") {
		t.Errorf("the styles are gone: %q", got)
	}
}

// writeSet writes question set n and the reply that asked it, as the loop
// does.
func writeSet(t *testing.T, d *run.Dir, n int, reply string, qs ...status.Question) harness.Event {
	t.Helper()
	if err := d.WriteJSON(filepath.Join(d.QuestionsDir(n), "questions.json"), qs); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(d.TurnDir(n), 0o700); err != nil {
		t.Fatal(err)
	}
	status := "```json\n{\"status\":\"questions\"}\n```"
	if err := os.WriteFile(filepath.Join(d.TurnDir(n), "reply.md"), []byte(reply+"\n\n"+status), 0o600); err != nil {
		t.Fatal(err)
	}
	p := &run.Pending{N: n, Questions: qs}
	return harness.Event{Time: time.Unix(0, 0), Kind: flow.KindQuestions, Role: profile.Lead, Text: flow.RenderQuestions(p), Questions: n}
}

// The console and kingpin watch show the reply that asked a question set,
// quoted, before its questions, which refer to it; and wrap each line to the
// width under its own indent.
func TestRenderShowsTheReplyBeforeTheQuestions(t *testing.T) {
	d, err := run.Create(t.TempDir(), "r-1")
	if err != nil {
		t.Fatal(err)
	}
	e := writeSet(t, d, 3, "I read the issue.\n\nTwo ways to go:\n- the cache in postgres",
		status.Question{Question: "Which store?", Options: []string{"postgres", "a file on the local disk"}, Recommended: "A", Recommendation: "it is there", Cost: status.Cheap})
	got := ansi.Strip(Render(WithReply(d, e), 46, false))
	want := strings.Join([]string{
		"01:00:00 lead     ASK     the lead asks:",
		"    │ I read the issue.",
		"    │",
		"    │ Two ways to go:",
		"    │ - the cache in postgres",
		"",
		"    1. Which store?",
		"       A. postgres",
		"       B. a file on the local disk",
		"       Recommended: A — it is there",
		"       A wrong guess is cheap to undo.",
	}, "\n")
	// The clock is local time: compare from the role on.
	if _, after, _ := strings.Cut(got, " lead "); after != want[strings.Index(want, " lead ")+len(" lead "):] {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	// Narrower, the lines wrap under their indents.
	got = ansi.Strip(Render(WithReply(d, e), 30, false))
	for _, want := range []string{"\n       B. a file on the local\n          disk\n", "\n       A wrong guess is cheap\n       to undo."} {
		if !strings.Contains(got, want) {
			t.Errorf("at 30 columns, %q is not in:\n%s", want, got)
		}
	}
	// On a wide terminal, the lines wrap at the measure.
	long := writeSet(t, d, 5, "", status.Question{Question: strings.Repeat("word ", 60), Recommendation: "r", Cost: status.Cheap})
	for _, l := range strings.Split(ansi.Strip(Render(long, 300, false)), "\n")[1:] {
		if w := ansi.StringWidth(l); w > len(setIndent)+Measure {
			t.Errorf("at 300 columns, a line of %d cells: %q", w, l)
		}
	}
	// No width, as in a pipe, leaves every line whole.
	if got := Render(WithReply(d, e), 0, false); !strings.Contains(got, "\n       A wrong guess is cheap to undo.") {
		t.Errorf("with no width:\n%s", got)
	}
	// A set with no reply text, or from before events named their set,
	// shows only its questions.
	for name, e := range map[string]harness.Event{
		"no reply text": writeSet(t, d, 4, "", status.Question{Question: "Q?", Recommendation: "r", Cost: status.Cheap}),
		"no set":        {Time: time.Unix(0, 0), Kind: flow.KindQuestions, Role: profile.Lead, Text: "1. Q?"},
	} {
		if got := Render(WithReply(d, e), 0, false); strings.Contains(got, "│") {
			t.Errorf("%s: a quote shows:\n%s", name, got)
		}
	}
}

// The console prints the reply before the questions, and refuses a letter
// that names none of the options, so that a slip is not sent to the lead.
func TestTheConsoleAsksWithTheReply(t *testing.T) {
	r := newRig(t)
	q := status.Question{Question: "Which store?", Options: []string{"postgres", "sqlite", "a file"}, Recommendation: "postgres", Cost: status.Expensive}
	e := writeSet(t, r.dir, 2, "I read the issue.", q)
	st, _ := r.dir.Load()
	st.Waiting = &run.Pending{N: 2, Questions: []status.Question{q}}
	if err := r.dir.Save(st); err != nil {
		t.Fatal(err)
	}
	r.c.Sink(e)
	out := r.out.String()
	if i, j := strings.Index(out, "│ I read the issue."), strings.Index(out, "1. Which store?"); i < 0 || j < i {
		t.Errorf("the reply is not before the questions:\n%s", out)
	}
	if !strings.Contains(out, "a letter picks that option") {
		t.Errorf("the console did not say a letter picks an option:\n%s", out)
	}
	r.c.Line("d")
	if msgs := r.take(t); len(msgs) != 0 {
		t.Fatalf("a letter that names no option was sent: %+v", msgs)
	}
	if !strings.Contains(r.out.String(), "kingpin: there is no option D: the options are A to C, or answer in your own words.") {
		t.Errorf("the console did not refuse it:\n%s", r.out)
	}
	r.c.Line("c")
	if m := one(t, r.take(t)); len(m.Answers) != 1 || m.Answers[0].Answer != "c" {
		t.Errorf("answers %+v", m.Answers)
	}
}
