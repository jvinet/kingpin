package harness

import (
	"encoding/json"
	"fmt"
	"strings"
)

// piAdapter runs `pi -p --mode json` (pi.dev).
//
// pi's two session flags differ: --session-id uses "the current directory's
// existing session with the ID, creating it otherwise" (pi 1.8.0's help), so a
// wrong ID starts an empty conversation with only a warning, while --session
// exits 1 on an unknown ID (measured: "No session found matching"). So a
// session is created with --session-id and resumed with --session, as
// ship_issue.py does. pi keeps a session with the directory it was made in:
// resumed from another directory it asks whether to fork, and with no terminal
// exits 0 having done nothing (measured).
type piAdapter struct{}

// The levels `pi --thinking` takes. It only warns about any other value and
// runs as if none was given, so kingpin refuses one up front.
var piThinking = []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"}

func (piAdapter) name() string    { return Pi }
func (piAdapter) choosesID() bool { return true }

func (piAdapter) validate(p Profile) error {
	if p.Effort != "" && !oneOf(p.Effort, piThinking) {
		return fmt.Errorf("pi: effort %q is not one of %v", p.Effort, piThinking)
	}
	return nil
}

func (piAdapter) args(p Profile, mode turnMode, id, title string) []string {
	// --approve answers the project-trust question, so every run loads the same
	// project resources whatever trust decision is saved.
	argv := []string{"-p", "--mode", "json", "--approve"}
	if mode == modeResume {
		argv = append(argv, "--session", id)
	} else {
		argv = append(argv, "--session-id", id)
		if title != "" {
			argv = append(argv, "--name", title)
		}
	}
	if p.Model != "" {
		argv = append(argv, "--model", p.Model)
	}
	if p.Effort != "" {
		argv = append(argv, "--thinking", p.Effort)
	}
	return append(argv, p.Args...)
}

func (piAdapter) resumeArgs(p Profile, id string) []string {
	argv := []string{"--session", id}
	if p.Model != "" {
		argv = append(argv, "--model", p.Model)
	}
	if p.Effort != "" {
		argv = append(argv, "--thinking", p.Effort)
	}
	return argv
}

func (piAdapter) newParser(emit func(Event), _ func(string), spent float64) parser {
	return &piParser{emit: emitter(emit), spent: spent}
}

// piParser reads pi's JSON event stream (pi 1.8.0's docs/json.md). JSON mode
// exits 0 when the model call fails (measured: a provider's 429 shows only as
// `stopReason: error` in the last assistant message), so the events decide:
// the stream must reach `agent_settled`, not aborted; the last assistant
// message must stop on `stop` or `toolUse`; and no `auto_retry_end` may have
// failed after the last such stop.
type piParser struct {
	emit     emitter
	session  string
	last     *piMessage
	retryErr string
	settled  bool
	aborted  bool
	// usage adds up the turn's messages. A resumed stream carries only the
	// turn's own messages (measured, 1.8.0), so it is the turn's cost, and
	// spent is what the session had cost before it.
	usage Usage
	spent float64
}

type piMessage struct {
	Role         string          `json:"role"`
	Content      json.RawMessage `json:"content"`
	StopReason   string          `json:"stopReason"`
	ErrorMessage string          `json:"errorMessage"`
	ToolName     string          `json:"toolName"`
	IsError      bool            `json:"isError"`
	Usage        *piUsage        `json:"usage"`
}

type piUsage struct {
	Input      int64 `json:"input"`
	Output     int64 `json:"output"`
	CacheRead  int64 `json:"cacheRead"`
	CacheWrite int64 `json:"cacheWrite"`
	Cost       struct {
		Total float64 `json:"total"`
	} `json:"cost"`
}

func (u *piUsage) usage() Usage {
	if u == nil {
		return Usage{}
	}
	return Usage{
		InputTokens:      u.Input,
		OutputTokens:     u.Output,
		CacheReadTokens:  u.CacheRead,
		CacheWriteTokens: u.CacheWrite,
		CostUSD:          u.Cost.Total,
	}
}

type piBlock struct {
	Type      string         `json:"type"`
	Text      string         `json:"text"`
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments"`
}

var piOKStops = []string{"stop", "toolUse"}

func (p *piParser) line(b []byte) {
	var ev struct {
		Type       string     `json:"type"`
		ID         string     `json:"id"`
		Message    *piMessage `json:"message"`
		Success    *bool      `json:"success"`
		FinalError string     `json:"finalError"`
		Aborted    bool       `json:"aborted"`
		Result     *struct {
			Usage *piUsage `json:"usage"`
		} `json:"result"`
	}
	if json.Unmarshal(b, &ev) != nil {
		return
	}
	switch ev.Type {
	case "session":
		if p.session == "" {
			p.session = ev.ID
		}
	case "message_end":
		m := ev.Message
		if m == nil {
			return
		}
		p.usage.Add(m.Usage.usage())
		switch m.Role {
		case "assistant":
			p.last = m
			if oneOf(m.StopReason, piOKStops) {
				p.retryErr = ""
			}
			var blocks []piBlock
			_ = json.Unmarshal(m.Content, &blocks)
			for _, blk := range blocks {
				switch blk.Type {
				case "text":
					if strings.TrimSpace(blk.Text) != "" {
						p.emit.emit(KindText, "", blk.Text)
					}
				case "toolCall":
					p.emit(toolCall(blk.Name, blk.Arguments))
				}
			}
			if m.StopReason == "error" && m.ErrorMessage != "" {
				p.emit.emit(KindError, "", clip(m.ErrorMessage, 400))
			}
		case "toolResult":
			text := summarizeOutput(contentText(m.Content))
			if m.IsError {
				text = "error: " + text
			}
			p.emit.emit(KindToolResult, m.ToolName, text)
		}
	case "compaction_end":
		if ev.Result != nil {
			p.usage.Add(ev.Result.Usage.usage())
		}
	case "auto_retry_end":
		if ev.Success != nil && !*ev.Success {
			p.retryErr = ev.FinalError
			if p.retryErr == "" {
				p.retryErr = "no finalError given"
			}
		}
	case "agent_settled":
		p.settled = true
		p.aborted = ev.Aborted
	}
}

func (p *piParser) finish(exit int, stderr string) (Result, error) {
	if p.session == "" {
		switch {
		case strings.Contains(stderr, "No session found matching"):
			return Result{}, fmt.Errorf("pi: %w: %s", ErrSessionNotFound, clip(stderr, 300))
		case strings.Contains(stderr, "Session found in different project"):
			return Result{}, fmt.Errorf("pi: %w (it was made in another directory): %s", ErrSessionNotFound, clip(stderr, 300))
		}
		return Result{}, p.fail("the stream has no session header", exit, stderr)
	}
	res := Result{Usage: p.usage, SessionCostUSD: p.spent + p.usage.CostUSD}
	if p.last != nil {
		res.Text = piText(p.last.Content)
	}
	if p.settled || p.last != nil {
		p.emit.usage(p.usage)
	}
	switch {
	case !p.settled:
		return res, p.fail("the stream ends before agent_settled", exit, stderr)
	case p.last == nil:
		return res, p.fail("the stream has no assistant message", exit, stderr)
	case !oneOf(p.last.StopReason, piOKStops):
		why := p.last.ErrorMessage
		if why == "" && p.last.StopReason == "length" {
			why = "the model hit its output token limit"
		}
		return res, p.fail(fmt.Sprintf("the last assistant message stopped on %q: %s", p.last.StopReason, clip(why, 400)), exit, stderr)
	case p.retryErr != "":
		return res, p.fail("auto-retry gave up: "+clip(p.retryErr, 400), exit, stderr)
	case p.aborted:
		return res, p.fail("the run was aborted (agent_settled has aborted: true)", exit, stderr)
	}
	p.emit.emit(KindDone, "", "")
	return res, nil
}

func (p *piParser) fail(reason string, exit int, stderr string) error {
	p.emit.emit(KindError, "", reason)
	return &TurnError{Harness: Pi, Reason: reason, Exit: exit, Stderr: clip(stderr, 600)}
}

// piText is the text of a message's text blocks; thinking blocks are left out.
func piText(raw json.RawMessage) string {
	var blocks []piBlock
	if json.Unmarshal(raw, &blocks) != nil {
		return contentText(raw)
	}
	var parts []string
	for _, b := range blocks {
		if b.Type == "text" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}
