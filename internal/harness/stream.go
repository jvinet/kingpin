package harness

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// The event log keeps a summary of each tool call and result: a line of each
// result, and each call's argument on one line, with the argument whole
// beside it when the line cuts it short. The full stream is in the turn's
// directory.
const (
	maxToolText  = 300
	maxToolInput = 64 * 1024
)

// argKeys are the arguments that best say what a tool call does, in order.
var argKeys = []string{"command", "cmd", "file_path", "filePath", "path", "pattern", "url", "query", "description", "prompt"}

// shellKeys are the arguments that hold a shell command.
var shellKeys = map[string]bool{"command": true, "cmd": true}

// toolCall is a tool call's event: its arguments, summarized on one short
// line, and the argument whole, with its language, when the line cuts it
// short.
func toolCall(tool string, args map[string]any) Event {
	e := Event{Time: time.Now(), Kind: KindToolCall, Tool: tool}
	for _, k := range argKeys {
		if v, ok := args[k].(string); ok && v != "" {
			e.Text = clip(oneLine(v), maxToolText)
			if e.Text != v {
				e.Input = clip(v, maxToolInput)
			}
			if shellKeys[k] {
				e.Lang = "bash"
			}
			return e
		}
	}
	if len(args) == 0 {
		return e
	}
	b, _ := json.Marshal(args)
	e.Text = clip(string(b), maxToolText)
	if e.Text != string(b) {
		pretty, _ := json.MarshalIndent(args, "", "  ")
		e.Input = clip(string(pretty), maxToolInput)
	}
	return e
}

// toolCallString is toolCall, for arguments that arrive as a JSON string.
func toolCallString(tool, raw string) Event {
	var args map[string]any
	if json.Unmarshal([]byte(raw), &args) == nil {
		return toolCall(tool, args)
	}
	e := Event{Time: time.Now(), Kind: KindToolCall, Tool: tool, Text: clip(oneLine(raw), maxToolText)}
	if e.Text != raw {
		e.Input = clip(raw, maxToolInput)
	}
	return e
}

// summarizeArgs renders a tool call's arguments as one short line.
func summarizeArgs(args map[string]any) string { return toolCall("", args).Text }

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
