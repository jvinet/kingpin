package tui

import (
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/pinpredict/kingpin/internal/harness"
	"github.com/pinpredict/kingpin/internal/profile"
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

// A reply's fenced code is colored in the language its fence names, and
// its prose is not.
func TestARepliesCodeBlocksAreColored(t *testing.T) {
	f := newFixture(t).running()
	if err := os.MkdirAll(f.dir.TurnDir(1), 0o700); err != nil {
		t.Fatal(err)
	}
	reply := "Ran the query:\n\n```sql\nSELECT count(*) FROM matchups;\n```\n\nSELECT is a word here.\n"
	if err := os.WriteFile(filepath.Join(f.dir.TurnDir(1), "reply.md"), []byte(reply), 0o600); err != nil {
		t.Fatal(err)
	}
	a := f.app(true, 120, 40)
	press(a, "]", "r")
	if a.detail == nil {
		t.Fatal("r opened no reply")
	}
	raw := a.detail.view.View()
	keyword := a.st.t.On(colorMauve).Render("SELECT")
	if strings.Count(raw, keyword) != 1 {
		t.Errorf("SELECT is colored %d times, want once: in the block, not the prose", strings.Count(raw, keyword))
	}
	if !strings.Contains(raw, a.st.t.On(colorOverlay1).Render("```sql")) {
		t.Error("the fence does not recede")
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
