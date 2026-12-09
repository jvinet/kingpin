package harness

import (
	"encoding/json"
	"fmt"
	"strings"
)

// haxAdapter runs `hax --json` (hax(1), hax-sessions(5)).
//
// hax has no flag that fixes a new session's ID, so the adapter records the ID
// from the `session` record that opens the stream, before any of the turn's
// work. A profile names hax's provider or preset in its Args, for example
// ["--provider=opencode-zen"], since a hax model ID does not carry one.
type haxAdapter struct{}

func (haxAdapter) name() string           { return Hax }
func (haxAdapter) choosesID() bool        { return false }
func (haxAdapter) validate(Profile) error { return nil }
func (haxAdapter) resumeArgs(_ Profile, id string) []string {
	// --resume restores the session's recorded settings.
	return []string{"--resume=" + id}
}

func (haxAdapter) args(p Profile, mode turnMode, id, _ string) []string {
	argv := []string{"--json"}
	if mode == modeResume {
		argv = append(argv, "--resume="+id)
	}
	if p.Model != "" {
		argv = append(argv, "--model="+p.Model)
	}
	if p.Effort != "" {
		argv = append(argv, "--effort="+p.Effort)
	}
	return append(argv, p.Args...)
}

func (haxAdapter) newParser(emit func(Event), onID func(string), spent float64) parser {
	return &haxParser{emit: emitter(emit), onID: onID, tools: map[string]string{}, spent: spent}
}

// haxParser reads hax's --json stream: a `session` record, the conversation
// items the run appends, and a closing `result` record whose outcome says how
// the run ended (complete, error, interrupted, paused or max_turns).
type haxParser struct {
	emit    emitter
	onID    func(string)
	tools   map[string]string // call_id -> tool name
	session string
	result  *haxResult
	// usage is the turn's: a resumed run's turn_usage records and result cost
	// are its own (measured, 0.7.0). spent is what the session had cost
	// before the turn.
	usage Usage
	spent float64
}

type haxResult struct {
	Outcome   string  `json:"outcome"`
	Text      string  `json:"text"`
	Error     string  `json:"error"`
	Cost      float64 `json:"cost"`
	SessionID string  `json:"session_id"`
}

func (h *haxParser) line(b []byte) {
	var rec struct {
		Type      string `json:"type"`
		Kind      string `json:"kind"`
		ID        string `json:"id"`
		Text      string `json:"text"`
		CallID    string `json:"call_id"`
		ToolName  string `json:"tool_name"`
		Arguments string `json:"arguments"`
		Output    string `json:"output"`
		Origin    string `json:"origin"`
		Usage     struct {
			Output     int64   `json:"output"`
			Cached     int64   `json:"cached"`
			CacheWrite int64   `json:"cache_write"`
			InTokens   int64   `json:"in_tokens"`
			CostTotal  float64 `json:"cost_total"`
		} `json:"usage"`
	}
	if json.Unmarshal(b, &rec) != nil {
		return
	}
	switch {
	case rec.Type == "session":
		if rec.ID != "" && h.session == "" {
			h.session = rec.ID
			if h.onID != nil {
				h.onID(rec.ID)
			}
		}
	case rec.Type == "result":
		var r haxResult
		if json.Unmarshal(b, &r) == nil {
			h.result = &r
		}
	case rec.Kind == "assistant":
		if strings.TrimSpace(rec.Text) != "" {
			h.emit.emit(KindText, "", rec.Text)
		}
	case rec.Kind == "tool_call":
		h.tools[rec.CallID] = rec.ToolName
		h.emit(toolCallString(rec.ToolName, rec.Arguments))
	case rec.Kind == "tool_result":
		text := summarizeOutput(rec.Output)
		if rec.Origin != "" {
			text = rec.Origin + ": " + text
		}
		h.emit.emit(KindToolResult, h.tools[rec.CallID], text)
	case rec.Kind == "turn_usage":
		h.usage.Add(Usage{
			InputTokens:      rec.Usage.InTokens,
			OutputTokens:     rec.Usage.Output,
			CacheReadTokens:  rec.Usage.Cached,
			CacheWriteTokens: rec.Usage.CacheWrite,
			CostUSD:          rec.Usage.CostTotal,
		})
	}
}

func (h *haxParser) finish(exit int, stderr string) (Result, error) {
	r := h.result
	if r == nil {
		if strings.Contains(stderr, "no session matching") {
			return Result{}, fmt.Errorf("hax: %w: %s", ErrSessionNotFound, clip(stderr, 300))
		}
		if h.session != "" {
			h.emit.usage(h.usage)
		}
		return Result{Usage: h.usage, SessionCostUSD: h.spent + h.usage.CostUSD}, h.fail("the stream has no result record", exit, stderr)
	}
	usage := h.usage
	if r.Cost > 0 {
		usage.CostUSD = r.Cost
	}
	h.emit.usage(usage)
	res := Result{Text: r.Text, Usage: usage, SessionCostUSD: h.spent + usage.CostUSD}
	if r.Outcome != "complete" {
		reason := "outcome " + r.Outcome
		if r.Error != "" {
			reason += ": " + clip(r.Error, 400)
		}
		return res, h.fail(reason, exit, stderr)
	}
	h.emit.emit(KindDone, "", "")
	return res, nil
}

func (h *haxParser) fail(reason string, exit int, stderr string) error {
	h.emit.emit(KindError, "", reason)
	return &TurnError{Harness: Hax, Reason: reason, Exit: exit, Stderr: clip(stderr, 600)}
}
