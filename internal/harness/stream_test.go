package harness

import (
	"strings"
	"testing"
)

// A tool call's event keeps its argument on one short line, and the
// argument whole beside it when the line cuts it short, so the full-screen
// view can show what the worker ran.
func TestToolCallKeepsTheArgumentWhole(t *testing.T) {
	script := "cd /x && python3 - <<'EOF'\nprint(1)\nEOF"
	long := "echo " + strings.Repeat("a", maxToolText)
	cases := []struct {
		name              string
		args              map[string]any
		text, input, lang string
	}{
		{"a short command", map[string]any{"command": "git status", "description": "status"}, "git status", "", "bash"},
		{"a command on lines", map[string]any{"command": script}, "cd /x && python3 - <<'EOF' print(1) EOF", script, "bash"},
		{"a long command", map[string]any{"cmd": long}, long[:maxToolText] + "…", long, "bash"},
		{"a file", map[string]any{"file_path": "/x/y.go", "content": "package y\n"}, "/x/y.go", "", ""},
		{"a query", map[string]any{"query": "kingpin\nharness"}, "kingpin harness", "kingpin\nharness", ""},
		{"no arguments", map[string]any{}, "", "", ""},
		{"no known argument", map[string]any{"a": 1}, `{"a":1}`, "", ""},
	}
	for _, c := range cases {
		e := toolCall("Bash", c.args)
		if e.Kind != KindToolCall || e.Tool != "Bash" || e.Text != c.text || e.Input != c.input || e.Lang != c.lang {
			t.Errorf("%s: kind %q, tool %q, text %q, input %q, lang %q; want text %q, input %q, lang %q",
				c.name, e.Kind, e.Tool, e.Text, e.Input, e.Lang, c.text, c.input, c.lang)
		}
	}
}

// Arguments no key names are kept whole as indented JSON, when their line
// is cut; and an argument past maxToolInput is cut too.
func TestToolCallBoundsTheArgument(t *testing.T) {
	args := map[string]any{"a": strings.Repeat("x", maxToolText)}
	e := toolCall("mcp", args)
	if !strings.HasSuffix(e.Text, "…") || !strings.HasPrefix(e.Input, "{\n  \"a\": \"xxx") {
		t.Errorf("text %q, input %q: want the line cut and the JSON whole, indented", e.Text, e.Input)
	}
	huge := strings.Repeat("y", maxToolInput+10)
	e = toolCall("Bash", map[string]any{"command": huge})
	if len(e.Input) != maxToolInput+len("…") || !strings.HasSuffix(e.Input, "…") {
		t.Errorf("an argument past %d bytes keeps %d bytes", maxToolInput, len(e.Input))
	}
}

// hax sends a call's arguments as a JSON string.
func TestToolCallStringReadsJSON(t *testing.T) {
	e := toolCallString("bash", `{"command":"ls\n-la"}`)
	if e.Text != "ls -la" || e.Input != "ls\n-la" || e.Lang != "bash" {
		t.Errorf("text %q, input %q, lang %q", e.Text, e.Input, e.Lang)
	}
	e = toolCallString("bash", "not json\nat all")
	if e.Text != "not json at all" || e.Input != "not json\nat all" || e.Lang != "" {
		t.Errorf("text %q, input %q, lang %q", e.Text, e.Input, e.Lang)
	}
}
