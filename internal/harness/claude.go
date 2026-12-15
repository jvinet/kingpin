package harness

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// claudeAdapter runs the unmodified `claude` binary, signed in by the user.
// kingpin never reads, stores or forwards Claude credentials, and never passes
// --bare, which reads only an API key: "OAuth and keychain are never read"
// (Claude Code 2.1.337's help).
type claudeAdapter struct{}

var claudeEfforts = []string{"low", "medium", "high", "xhigh", "max"}

func (claudeAdapter) name() string    { return Claude }
func (claudeAdapter) choosesID() bool { return true }

func (claudeAdapter) validate(p Profile) error {
	if p.Effort != "" && !oneOf(p.Effort, claudeEfforts) {
		return fmt.Errorf("claude: effort %q is not one of %v", p.Effort, claudeEfforts)
	}
	for _, a := range p.Args {
		if a == "--bare" || strings.HasPrefix(a, "--bare=") {
			return fmt.Errorf("claude: --bare reads only an API key, so a plan-backed worker cannot use it")
		}
	}
	return nil
}

func (claudeAdapter) args(p Profile, mode turnMode, id, title string) []string {
	// --permission-prompts none: anything that would prompt is denied instead of
	// waiting. The stream says so as it happens, and the result record lists
	// the denials (claudeParser.denied).
	argv := []string{
		"-p", "--output-format", "stream-json", "--verbose",
		"--permission-mode", "auto", "--permission-prompts", "none",
	}
	if mode == modeResume {
		argv = append(argv, "--resume", id)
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
		argv = append(argv, "--effort", p.Effort)
	}
	return append(argv, p.Args...)
}

func (claudeAdapter) resumeArgs(p Profile, id string) []string {
	argv := []string{"--resume", id}
	if p.Model != "" {
		argv = append(argv, "--model", p.Model)
	}
	if p.Effort != "" {
		argv = append(argv, "--effort", p.Effort)
	}
	return argv
}

func (claudeAdapter) newParser(emit func(Event), _ func(string), spent float64) parser {
	return &claudeParser{
		emit: emitter(emit), calls: map[string]Event{}, failed: map[string]string{}, denials: map[string]bool{},
		spent: spent,
	}
}

// claudeParser reads `claude -p --output-format stream-json --verbose`.
//
// A turn finishes with a `result` record. One process can write several: when
// the model ends its turn while a background task it started is running,
// claude writes a result, waits for the task, and starts another model turn
// when the task's notification arrives (measured, 2.1.337). So the turn
// finished only if the last result record comes after the last assistant
// record and says success.
//
// A result's total_cost_usd is what the session has cost in all, over every
// --resume, not what the turn cost: a resume of claude 2.1.337 that wrote 30
// tokens reported $0.00366, after its session's first turn reported $0.00339,
// and a magellan lead on 2.1.339 reported $9.48, $29.26 and $30.73 for turns
// of 48,620, 114,953 and 14,662 output tokens. So the turn's cost is the total
// less spent, what the session had cost before the turn.
type claudeParser struct {
	emit        emitter
	calls       map[string]Event  // tool_use id -> the call's event
	failed      map[string]string // tool_use id -> what its error result said
	denials     map[string]bool   // the tool_use ids of the denials logged
	result      *claudeResult
	afterResult bool // an assistant record came after the last result
	spent       float64
}

type claudeResult struct {
	Subtype           string          `json:"subtype"`
	IsError           bool            `json:"is_error"`
	Result            string          `json:"result"`
	Errors            []string        `json:"errors"`
	APIErrorStatus    json.RawMessage `json:"api_error_status"`
	StartupFailure    string          `json:"startup_failure_reason"`
	TotalCostUSD      float64         `json:"total_cost_usd"`
	Usage             claudeUsage     `json:"usage"`
	PermissionDenials []struct {
		ToolName  string         `json:"tool_name"`
		ToolUseID string         `json:"tool_use_id"`
		ToolInput map[string]any `json:"tool_input"`
	} `json:"permission_denials"`
}

// claudeDenial is a system/permission_denied record: claude refused a call.
// Reason is why, and Message is what it told the model.
type claudeDenial struct {
	ToolName  string `json:"tool_name"`
	ToolUseID string `json:"tool_use_id"`
	Code      string `json:"decision_reason_code"`
	Reason    string `json:"decision_reason"`
	Message   string `json:"message"`
}

// reissueAsked is the code of a denial that is no judgment on the call: a
// hook changed the call, or claude put back a cd, after auto mode reviewed
// it, so claude did not run it and told the model to issue it again.
const reissueAsked = "auto_mode_reissue_asked"

// maxReason bounds a denial's reason, which is a sentence or two.
const maxReason = 600

type claudeUsage struct {
	InputTokens              int64 `json:"input_tokens"`
	OutputTokens             int64 `json:"output_tokens"`
	CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
	CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
}

// claudeRecord is an assistant or a user record.
type claudeRecord struct {
	Message struct {
		Content []struct {
			Type      string          `json:"type"`
			Text      string          `json:"text"`
			ID        string          `json:"id"`
			Name      string          `json:"name"`
			Input     map[string]any  `json:"input"`
			ToolUseID string          `json:"tool_use_id"`
			Content   json.RawMessage `json:"content"`
			IsError   bool            `json:"is_error"`
		} `json:"content"`
	} `json:"message"`
}

func (c *claudeParser) line(b []byte) {
	// What message holds depends on the record: an object with the content,
	// or a denial's words. So only the type is read first.
	var head struct {
		Type    string `json:"type"`
		Subtype string `json:"subtype"`
	}
	if json.Unmarshal(b, &head) != nil {
		return
	}
	var rec claudeRecord
	if (head.Type == "assistant" || head.Type == "user") && json.Unmarshal(b, &rec) != nil {
		return
	}
	switch head.Type {
	case "system":
		var d claudeDenial
		if head.Subtype == "permission_denied" && json.Unmarshal(b, &d) == nil {
			c.denied(d)
		}
	case "assistant":
		if c.result != nil {
			c.afterResult = true
		}
		for _, blk := range rec.Message.Content {
			switch blk.Type {
			case "text":
				if strings.TrimSpace(blk.Text) != "" {
					c.emit.emit(KindText, "", blk.Text)
				}
			case "tool_use":
				call := toolCall(blk.Name, blk.Input)
				c.calls[blk.ID] = call
				c.emit(call)
			}
		}
	case "user":
		for _, blk := range rec.Message.Content {
			if blk.Type != "tool_result" {
				continue
			}
			said := contentText(blk.Content)
			text := summarizeOutput(said)
			if blk.IsError {
				text = "error: " + text
				c.failed[blk.ToolUseID] = clip(oneLine(said), maxReason)
			}
			c.emit.emit(KindToolResult, c.calls[blk.ToolUseID].Tool, text)
		}
	case "result":
		var r claudeResult
		if json.Unmarshal(b, &r) != nil {
			return
		}
		c.result = &r
		c.afterResult = false
		for _, d := range r.PermissionDenials {
			// A PreToolUse hook's denial has no record of its own (measured,
			// 2.1.347): its reason is in the call's result.
			if _, ok := c.calls[d.ToolUseID]; !ok {
				c.calls[d.ToolUseID] = toolCall(d.ToolName, d.ToolInput)
			}
			c.denied(claudeDenial{ToolName: d.ToolName, ToolUseID: d.ToolUseID, Reason: c.failed[d.ToolUseID]})
		}
	}
}

// denied logs a call that claude refused, once, with the reason and the call:
// as an error, or as a notice when claude only asked for the call again. The
// stream reports most denials as they happen, and its result record lists
// them all.
func (c *claudeParser) denied(d claudeDenial) {
	if c.denials[d.ToolUseID] {
		return
	}
	c.denials[d.ToolUseID] = true
	kind, what, why := KindError, "permission denied", d.Reason
	if d.Code == reissueAsked {
		// The reason says "Classifier unavailable", and the message's first
		// sentence what happened. The rest of the message repeats the call.
		kind, what = KindNotice, "asked to resend"
		why, _, _ = strings.Cut(oneLine(d.Message), ". ")
	}
	if why == "" {
		why = d.Message
	}
	call := c.calls[d.ToolUseID]
	text := what + ": "
	if why = clip(oneLine(why), maxReason); why != "" {
		text += why + " · "
	}
	text += d.ToolName
	if call.Text != "" {
		text += ": " + call.Text
	}
	c.emit(Event{Time: time.Now(), Kind: kind, Tool: d.ToolName, Text: text, Input: call.Input, Lang: call.Lang})
}

func (c *claudeParser) finish(exit int, stderr string) (Result, error) {
	r := c.result
	if r == nil {
		if strings.Contains(stderr, "is already in use") {
			return Result{}, errSessionExists
		}
		return Result{}, c.fail("the stream has no result record", exit, stderr)
	}
	cost, total := claudeTurnCost(r.TotalCostUSD, c.spent)
	usage := Usage{
		InputTokens:      r.Usage.InputTokens,
		OutputTokens:     r.Usage.OutputTokens,
		CacheReadTokens:  r.Usage.CacheReadInputTokens,
		CacheWriteTokens: r.Usage.CacheCreationInputTokens,
		CostUSD:          cost,
	}
	res := Result{Text: r.Result, Usage: usage, SessionCostUSD: total}
	if r.StartupFailure == "resume_target_not_found" {
		return res, fmt.Errorf("claude: %w: %s", ErrSessionNotFound, strings.Join(r.Errors, "; "))
	}
	c.emit.usage(usage)
	if c.afterResult {
		return res, c.fail("the stream ends in a model turn that has no result record", exit, stderr)
	}
	if r.IsError || r.Subtype != "success" {
		why := strings.Join(r.Errors, "; ")
		if why == "" {
			why = clip(r.Result, 400)
		}
		if s := strings.TrimSpace(string(r.APIErrorStatus)); s != "" && s != "null" {
			why = "HTTP " + s + ": " + why
		}
		return res, c.fail(fmt.Sprintf("result %s: %s", r.Subtype, why), exit, stderr)
	}
	c.emit.emit(KindDone, "", "")
	return res, nil
}

func (c *claudeParser) fail(reason string, exit int, stderr string) error {
	c.emit.emit(KindError, "", reason)
	return &TurnError{Harness: Claude, Reason: reason, Exit: exit, Stderr: clip(stderr, 600)}
}

// claudeTurnCost is what a turn cost and what its session has cost in all,
// from a result's total_cost_usd and what the session had cost before the
// turn. A turn that was stopped before it finished leaves no result, and the
// next turn's total still holds its cost, so that turn's cost includes it. A
// total below spent cannot be this session's running total as kingpin
// recorded it, so it is taken whole: as the turn's cost and the new total.
func claudeTurnCost(total, spent float64) (turn, session float64) {
	if total < spent {
		return total, total
	}
	return total - spent, total
}
