package tui

import (
	"image/color"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/jvinet/kingpin/internal/flow"
	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/profile"
)

// enterOnLast opens the text of the log's last event.
func enterOnLast(t *testing.T, a *App) (raw, shown string) {
	t.Helper()
	press(a, "tab", "G", "enter")
	if a.detail == nil {
		t.Fatal("enter opened no text")
	}
	raw = a.detail.view.View()
	return raw, ansi.Strip(raw)
}

// A tool call's text is its command whole, on its own lines and colored as
// bash, with the python it feeds colored as python: not the line the
// events pane shows, which is cut short with "…".
func TestAToolCallShowsItsCommandWhole(t *testing.T) {
	script := "cd /work/r && python3 - <<'EOF'\nimport os\nfor p in ['a.go', 'b.go']:\n\tprint(len(open(p).read()))  # " +
		strings.Repeat("a long comment ", 20) + "\nEOF"
	f := newFixture(t).running()
	f.log(harness.Event{
		Kind: harness.KindToolCall, Turn: 1, Role: profile.Lead, Tool: "Bash",
		Text:  "cd /work/r && python3 - <<'EOF' import os for p in ['a.go', 'b.go']: print(len(open(p).read())) # a long…",
		Input: script, Lang: "bash",
	})
	a := f.app(true, 200, 40)
	raw, shown := enterOnLast(t, a)
	for _, line := range []string{"Bash", "cd /work/r && python3 - <<'EOF'", "import os", "for p in ['a.go', 'b.go']:", "    print(len(open(p).read()))", "EOF"} {
		if !strings.Contains(shown, "\n"+line+"\n") && !strings.Contains(shown, "\n"+line+" ") {
			t.Errorf("no line %q in the text:\n%s", line, shown)
		}
	}
	if strings.Contains(shown, "…") {
		t.Errorf("the text is cut:\n%s", shown)
	}
	for word, c := range map[string]color.Color{
		"python3": colorBlue, "<<": colorSky, "import": colorMauve, "print": colorBlue, "'a.go'": colorGreen,
	} {
		if !strings.Contains(raw, a.st.t.On(c).Render(word)) {
			t.Errorf("%q is not colored %v", word, c)
		}
	}
}

// A colleagues' event opens every line of its text on enter: each item's URL
// and the comments' words included.
func TestColleaguesEventShowsEveryLine(t *testing.T) {
	f := newFixture(t).running()
	text := "2 unanswered: C1 bob internal/x.go:336, C2 ann's comment; carol requests changes\n\n" +
		"C1 bob internal/x.go:336\nhttps://github.com/o/r/pull/9#discussion_r1\n\nplease fix the nil check\n\n" +
		"C2 ann's comment\nhttps://github.com/o/r/pull/9#issuecomment-2\n\nlooks good to me"
	f.log(harness.Event{Kind: flow.KindColleagues, Text: text})
	a := f.app(true, 160, 50)
	_, shown := enterOnLast(t, a)
	for _, want := range []string{
		"C1 bob internal/x.go:336", "https://github.com/o/r/pull/9#discussion_r1", "please fix the nil check",
		"C2 ann's comment", "https://github.com/o/r/pull/9#issuecomment-2", "looks good to me",
	} {
		if !strings.Contains(shown, want) {
			t.Errorf("the detail lacks %q:\n%s", want, shown)
		}
	}
}

// A denial's text is its reason, and then the refused command whole, colored,
// with the tool calls hidden too: the reason does not depend on a tool's
// result, which t hides.
func TestADenialShowsItsReasonAndCommand(t *testing.T) {
	for _, kind := range []string{harness.KindError, harness.KindNotice} {
		f := newFixture(t).running()
		f.log(harness.Event{
			Kind: kind, Turn: 1, Role: profile.Lead, Tool: "Bash",
			Text:  "permission denied: a dangerous rm · Bash: cp a.go $S/a.bak rm -f $S/*.bak",
			Input: "cp a.go $S/a.bak\nrm -f $S/*.bak", Lang: "bash",
		})
		f.log(harness.Event{Kind: harness.KindToolResult, Turn: 1, Role: profile.Lead, Tool: "Bash", Text: "error: denied"})
		a := f.app(true, 120, 40)
		press(a, "t")
		raw, shown := enterOnLast(t, a)
		for _, line := range []string{"permission denied: a dangerous rm · Bash: cp a.go $S/a.bak rm -f $S/*.bak", "cp a.go $S/a.bak", "rm -f $S/*.bak"} {
			if !strings.Contains(shown, "\n"+line+" ") && !strings.Contains(shown, "\n"+line+"\n") {
				t.Errorf("%s: no line %q in the text:\n%s", kind, line, shown)
			}
		}
		if !strings.Contains(raw, a.st.t.On(colorBlue).Render("rm")) {
			t.Errorf("%s: the command is not colored", kind)
		}
	}
}

// A short command, whole in its line, is colored too; an event with no
// language, as a run logged before events carried one, is shown as it is.
func TestAToolCallWithNoLanguageIsPlain(t *testing.T) {
	f := newFixture(t).running()
	f.log(harness.Event{Kind: harness.KindToolCall, Turn: 1, Role: profile.Lead, Tool: "Bash", Text: "go test ./...", Lang: "bash"})
	a := f.app(true, 120, 40)
	if raw, _ := enterOnLast(t, a); !strings.Contains(raw, a.st.t.On(colorBlue).Render("go")) {
		t.Error("a whole command is not colored")
	}
	f.log(harness.Event{Kind: harness.KindToolCall, Turn: 1, Role: profile.Lead, Tool: "Bash", Text: "go test ./..."})
	a = f.app(true, 120, 40)
	if raw, shown := enterOnLast(t, a); strings.Contains(raw, a.st.t.On(colorBlue).Render("go")) || !strings.Contains(shown, "go test ./...") {
		t.Errorf("an event with no language:\n%s", shown)
	}
}

// What a worker writes for a person is Markdown, laid out; what a tool
// writes is shown as it is, where a line that starts with # is no heading.
func TestAWorkersWordsAreMarkdown(t *testing.T) {
	f := newFixture(t).running()
	f.log(harness.Event{Kind: harness.KindText, Turn: 1, Role: profile.Lead, Text: "**Plan**: run `go test`."})
	a := f.app(true, 120, 40)
	if _, shown := enterOnLast(t, a); !strings.Contains(shown, "\nPlan: run `go test`.") {
		t.Errorf("the worker's words:\n%s", shown)
	}
	f.log(harness.Event{Kind: harness.KindToolResult, Turn: 1, Role: profile.Lead, Tool: "Bash", Text: "# not a heading\n**as written**"})
	a = f.app(true, 120, 40)
	if _, shown := enterOnLast(t, a); !strings.Contains(shown, "\n# not a heading ") || !strings.Contains(shown, "\n**as written**") {
		t.Errorf("the tool's output:\n%s", shown)
	}
}

// A reply is laid out as mdterm lays Markdown out: its code block in a box
// with its language, colored in it on the block's background, its prose
// not, and its inline code between backticks.
func TestARepliesMarkdownIsLaidOut(t *testing.T) {
	f := newFixture(t).running()
	if err := os.MkdirAll(f.dir.TurnDir(1), 0o700); err != nil {
		t.Fatal(err)
	}
	reply := "## Done\n\nRan the query in `psql`:\n\n```sql\nSELECT count(*) FROM matchups;\n```\n\nSELECT is a word here.\n"
	if err := os.WriteFile(filepath.Join(f.dir.TurnDir(1), "reply.md"), []byte(reply), 0o600); err != nil {
		t.Fatal(err)
	}
	a := f.app(true, 120, 40)
	press(a, "]", "r")
	if a.detail == nil {
		t.Fatal("r opened no reply")
	}
	raw := a.detail.view.View()
	shown := ansi.Strip(raw)
	for _, line := range []string{
		"Done",
		"Ran the query in `psql`:",
		"  ╭─ sql ─",
		"  │ SELECT count(*) FROM matchups;",
		"  ╰─",
		"SELECT is a word here.",
	} {
		if !strings.Contains("\n"+shown, "\n"+line) {
			t.Errorf("no line %q in\n%s", line, shown)
		}
	}
	if strings.Contains(shown, "```") || strings.Contains(shown, "##") {
		t.Errorf("the Markdown is shown as it is written:\n%s", shown)
	}
	keyword := lipgloss.NewStyle().Foreground(colorMauve).Background(colorCodeBg).Render("SELECT")
	if strings.Count(raw, keyword) != 1 {
		t.Errorf("SELECT is colored %d times, want once: in the block, not the prose", strings.Count(raw, keyword))
	}
	if code := lipgloss.NewStyle().Foreground(colorInlineCode).Background(colorInlineCodeBg).Render("psql"); !strings.Contains(raw, code) {
		t.Error("the inline code is not colored")
	}
	if h := a.st.t.On(colorBlue).Bold(true).Render("Done"); !strings.Contains(raw, h) {
		t.Error("the heading is not a level-2 heading's blue")
	}
}

// The text is laid out again for a new width: a list item that fits one
// line of a wide frame takes two of a narrow one.
func TestATextIsLaidOutForItsWidth(t *testing.T) {
	f := newFixture(t).running()
	if err := os.MkdirAll(f.dir.TurnDir(1), 0o700); err != nil {
		t.Fatal(err)
	}
	words := strings.Repeat("word ", 30)
	if err := os.WriteFile(filepath.Join(f.dir.TurnDir(1), "reply.md"), []byte("- "+words+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	a := f.app(true, 200, 40)
	press(a, "]", "r")
	wide := a.detail.view.LineCount()
	a.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	narrow := a.detail.view.LineCount()
	if wide != 1 || narrow != 2 {
		t.Errorf("%d lines at 200 columns, %d at 100: want 1 and 2", wide, narrow)
	}
	// The second line hangs under the item's text, not under its bullet.
	if lines := strings.Split(ansi.Strip(a.detail.view.View()), "\n"); !strings.HasPrefix(lines[1], "    word") {
		t.Errorf("the item's second line: %q", lines[1])
	}
}

// Search still finds and marks text in colored code.
func TestSearchingColoredCode(t *testing.T) {
	f := newFixture(t).running()
	f.log(harness.Event{Kind: harness.KindToolCall, Turn: 1, Role: profile.Lead, Tool: "Bash",
		Text: "echo one echo two", Input: "echo one\necho two", Lang: "bash"})
	a := f.app(true, 120, 40)
	enterOnLast(t, a)
	press(a, "/")
	typeIn(a, "echo")
	press(a, "enter")
	if got := ansi.Strip(a.detailTitle()); !strings.HasSuffix(got, "</echo> 1/2") {
		t.Errorf("title %q", got)
	}
}

// unstraddled pads before a wide character that would straddle a fixed
// multiple of the width, leaving every other line, including styled ones,
// as it is.
func TestUnstraddled(t *testing.T) {
	long := strings.Repeat("a", 20)
	cases := []struct {
		name string
		in   []string
		w    int
		want []string
	}{
		{name: "wide straddles", in: []string{"abc山d"}, w: 4, want: []string{"abc 山d"}},
		{name: "second wide after a pad", in: []string{"abc山de山"}, w: 4, want: []string{"abc 山de山"}},
		{name: "wide ends at edge", in: []string{"ab山x"}, w: 4, want: []string{"ab山x"}},
		{name: "line fits", in: []string{"abc"}, w: 4, want: []string{"abc"}},
		{name: "long ascii", in: []string{long}, w: 4, want: []string{long}},
		{name: "styled", in: []string{"\x1b[31mabc山d\x1b[0m"}, w: 4, want: []string{"\x1b[31mabc 山d\x1b[0m"}},
		{name: "emoji cluster", in: []string{"a👩‍💻b"}, w: 2, want: []string{"a 👩‍💻b"}},
		{name: "keycap", in: []string{"a1\ufe0f\u20e3b"}, w: 4, want: []string{"a1\u20e3b"}},
		{name: "ascii variation selector", in: []string{"ab#\ufe0fcd"}, w: 4, want: []string{"ab#cd"}},
		{name: "non-ascii keeps variation selector", in: []string{"a\u2764\ufe0fb"}, w: 4, want: []string{"a\u2764\ufe0fb"}},
		{name: "keycap line fits", in: []string{"1\ufe0f\u20e3"}, w: 8, want: []string{"1\u20e3"}},
		{name: "width one", in: []string{"abc山d"}, w: 1, want: []string{"abc山d"}},
		{name: "width zero", in: []string{"abc山d"}, w: 0, want: []string{"abc山d"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := unstraddled(c.in, c.w); !reflect.DeepEqual(got, c.want) {
				t.Errorf("unstraddled(%q, %d) = %q, want %q", c.in, c.w, got, c.want)
			}
		})
	}
}
