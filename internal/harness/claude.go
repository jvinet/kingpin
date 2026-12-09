package harness

import (
	"encoding/json"
	"fmt"
	"strings"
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
	// waiting, and the result record lists the denials.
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
	return &claudeParser{emit: emitter(emit), tools: map[string]string{}, spent: spent}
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
	tools       map[string]string // tool_use id -> tool name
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
		ToolInput map[string]any `json:"tool_input"`
	} `json:"permission_denials"`
}

type claudeUsage struct {
	InputTokens              int64 `json:"input_tokens"`
	OutputTokens             int64 `json:"output_tokens"`
	CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
	CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
}

type claudeRecord struct {
	Type    string `json:"type"`
	Subtype string `json:"subtype"`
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
	var rec claudeRecord
	if json.Unmarshal(b, &rec) != nil {
		return
	}
	switch rec.Type {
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
				c.tools[blk.ID] = blk.Name
				c.emit(toolCall(blk.Name, blk.Input))
			}
		}
	case "user":
		for _, blk := range rec.Message.Content {
			if blk.Type != "tool_result" {
				continue
			}
			text := summarizeOutput(contentText(blk.Content))
			if blk.IsError {
				text = "error: " + text
			}
			c.emit.emit(KindToolResult, c.tools[blk.ToolUseID], text)
		}
	case "result":
		var r claudeResult
		if json.Unmarshal(b, &r) != nil {
			return
		}
		c.result = &r
		c.afterResult = false
		for _, d := range r.PermissionDenials {
			c.emit.emit(KindError, d.ToolName, "permission denied: "+summarizeArgs(d.ToolInput))
		}
	}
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
