package harness

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// The event log keeps a summary of each tool call and result; the full stream
// is in the turn's directory.
const (
	maxToolText = 300
)

// argKeys are the arguments that best say what a tool call does, in order.
var argKeys = []string{"command", "cmd", "file_path", "filePath", "path", "pattern", "url", "query", "description", "prompt"}

// summarizeArgs renders a tool call's arguments as one short line.
func summarizeArgs(args map[string]any) string {
	for _, k := range argKeys {
		if v, ok := args[k].(string); ok && v != "" {
			return clip(oneLine(v), maxToolText)
		}
	}
	if len(args) == 0 {
		return ""
	}
	b, _ := json.Marshal(args)
	return clip(string(b), maxToolText)
}

// summarizeArgString does the same for arguments that arrive as a JSON string.
func summarizeArgString(raw string) string {
	var args map[string]any
	if json.Unmarshal([]byte(raw), &args) == nil {
		return summarizeArgs(args)
	}
	return clip(oneLine(raw), maxToolText)
}

// summarizeOutput renders a tool's output as its first non-empty line and a
// count of the rest.
func summarizeOutput(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "(no output)"
	}
	lines := strings.Split(s, "\n")
	first := clip(strings.TrimSpace(lines[0]), maxToolText)
	if len(lines) > 1 {
		return fmt.Sprintf("%s (+%d lines)", first, len(lines)-1)
	}
	return first
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

// emitter stamps events with the time.
type emitter func(Event)

func (e emitter) emit(kind, tool, text string) {
	e(Event{Time: time.Now(), Kind: kind, Tool: tool, Text: text})
}

func (e emitter) usage(u Usage) {
	e(Event{Time: time.Now(), Kind: KindUsage, Usage: &u})
}

// contentText joins the text of a content value that is either a string or a
// list of {type, text} blocks.
func contentText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	var parts []string
	for _, b := range blocks {
		if b.Type == "text" && b.Text != "" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}
