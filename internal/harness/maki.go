package harness

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/jvinet/kingpin/internal/status"
)

// makiAdapter runs `maki -p --output-format stream-json` (maki.sh). Its flags
// and its stream are modeled on Claude Code's, but they do not mean the same
// everywhere: see validate, args and makiParser.
//
// Like claude, maki refuses --session-id for a session that exists, and
// --resume for one that does not (measured, 0.8.2). It resumes a session from
// any directory.
type makiAdapter struct{}

func (makiAdapter) name() string    { return Maki }
func (makiAdapter) choosesID() bool { return true }

func (makiAdapter) validate(p Profile) error {
	// `maki -p` takes --effort and --thinking and ignores them, without a
	// warning (measured, 0.8.2): the request it sends is the same.
	const instead = "because maki -p ignores one: set the thinking level of every maki session with always_thinking in maki's init.lua"
	if p.Effort != "" {
		return fmt.Errorf("maki: a profile cannot set an effort (%q), %s, and leave effort out", p.Effort, instead)
	}
	for _, a := range p.Args {
		if flag, _, _ := strings.Cut(a, "="); flag == "--effort" || flag == "--thinking" {
			return fmt.Errorf("maki: a profile's args cannot set an effort (%s), %s, and leave %s out", a, instead, flag)
		}
	}
	if p.Model != "" && !strings.Contains(p.Model, "/") {
		return fmt.Errorf("maki: model %q does not name its provider: write it as provider/model-id, as in opencode/deepseek-v4.1-flash", p.Model)
	}
	return nil
}

func (makiAdapter) args(p Profile, mode turnMode, id, _ string) []string {
	// --yolo: with nobody to ask, maki denies every call that it has no allow
	// rule for, and it has none for a shell command. The deny rules in the
	// person's and the project's permissions.toml still hold.
	//
	// --trust loads the project's .maki directory. maki keeps its trust
	// decisions by path, and a run's worktree has a new one, so without the
	// flag the project's MCP servers and plugins would be left out.
	//
	// --disallowed-tools memory: maki keeps the notes of its memory tool by
	// directory, and names them to every new session there. A run's roles share
	// the run's worktree, so a reviewer would be offered what the lead, the
	// sidekick or an earlier round's reviewer wrote. A --disallowed-tools among
	// the profile's args adds to this one.
	argv := []string{"-p", "--output-format", "stream-json", "--yolo", "--trust", "--disallowed-tools", "memory"}
	if mode == modeResume {
		argv = append(argv, "--resume", id)
	} else {
		argv = append(argv, "--session-id", id)
	}
	if p.Model != "" {
		argv = append(argv, "--model", p.Model)
	}
	return append(argv, p.Args...)
}

func (makiAdapter) resumeArgs(p Profile, id string) []string {
	argv := []string{"--resume", id}
	if p.Model != "" {
		argv = append(argv, "--model", p.Model)
	}
	return argv
}

func (makiAdapter) newParser(emit func(Event), _ func(string), spent float64) parser {
	return &makiParser{emit: emitter(emit), calls: map[string]Event{}, spent: spent, now: time.Now, stop: make(chan struct{})}
}

// makiParser reads `maki -p --output-format stream-json`: an init record, the
// assistant and user messages, and one closing `result` record. Where it is not
// Claude Code's stream (all measured, 0.8.2):
//
//   - The result record's text is not the final message. It runs the model's
//     messages together, with nothing between them, down to the half of one
//     that was lost with its connection. So the parser builds the reply from
//     the assistant records (reply).
//   - When maki compacts the session, the summary is an assistant record like
//     any other, in the result's text too. Only the result's num_turns tells:
//     it does not count a summary.
//   - A reply that reaches the output limit goes on in a new assistant record,
//     up to max_continuation_turns times. When it is still cut off after that,
//     the result record says success, and only its stop_reason tells: a turn
//     finished only on end_turn.
//   - A failed model call is a result record of subtype error, whose text is
//     the error, and an exit status of 0. But maki tries a call that the server
//     or the connection failed again without limit, so the parser ends the turn
//     when nothing else has happened for makiOutage.
//   - A subagent's messages are in the stream, with the parent_tool_use_id of
//     the call that started it.
type makiParser struct {
	emit   emitter
	calls  map[string]Event // tool_use id -> the call's event
	result *makiResult
	said   []makiMessage
	woken  bool // a notice came after the last message
	// spent is what the session had cost before the turn: a result's cost is
	// the turn's own, subagents included.
	spent float64

	now     func() time.Time
	failing time.Time     // when the model calls began to fail, with no other record since
	retry   time.Time     // when maki tries the last one that failed again
	outage  string        // why the parser ended the turn
	stop    chan struct{} // closed when it does
}

// makiMessage is one of the model's messages, or a compaction's summary. A
// subagent's are left out.
type makiMessage struct {
	text   string
	called bool // it holds a tool call
	woken  bool // a notice came before it
}

// makiOutage is how long a turn may consist of failed model calls alone before
// the parser ends it. By then maki waits up to a minute between two tries, or as
// long as the server says, up to an hour.
var makiOutage = 10 * time.Minute

// makiStall is the longest that a call which gets no answer counts for. maki
// gives a connection up when nothing has come over it for 2 minutes (by
// default), and sets no limit to one that data comes over, so a call that ran
// for longer was getting an answer.
var makiStall = 3 * time.Minute

type makiResult struct {
	Subtype      string      `json:"subtype"`
	IsError      bool        `json:"is_error"`
	Result       string      `json:"result"`
	NumTurns     int         `json:"num_turns"`   // the model's messages, without the summaries
	StopReason   string      `json:"stop_reason"` // null after an error
	TotalCostUSD float64     `json:"total_cost_usd"`
	Usage        claudeUsage `json:"usage"` // the same fields as claude's
}

type makiBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     map[string]any  `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

// What maki says when it does not start a turn: a line of its own on stderr. An
// error of a plugin can hold the same words, so the line is matched whole. maki
// writes an unknown session's ID in its own form, base58.
var (
	makiSessionExists  = regexp.MustCompile(`(?m)^✖ --session-id names a session that already exists: `)
	makiUnknownSession = regexp.MustCompile(`(?m)^✖ not found: [1-9A-HJ-NP-Za-km-z]+$`)
)

// makiSaveFailed is what maki says on stderr when it could not write a turn to
// its session, and all that it says: the result record and the exit status are
// those of a turn that was saved.
var makiSaveFailed = regexp.MustCompile(`(?m)^maki: failed to save session \S+: (.+)$`)

// How a denied call's result opens, and the advice to the model that ends it.
const (
	makiDenied     = "Permission denied for "
	makiDenyAdvice = " Do not retry. Try a different approach or ask the user for guidance."
)

func (m *makiParser) line(b []byte) {
	var rec struct {
		Type    string `json:"type"`
		Subtype string `json:"subtype"`
		Parent  string `json:"parent_tool_use_id"`
		Message struct {
			Content []makiBlock `json:"content"`
		} `json:"message"`
		// A notice has a text, and an api_retry the other three.
		Text         string `json:"text"`
		Attempt      int    `json:"attempt"`
		RetryDelayMS int64  `json:"retry_delay_ms"`
		Error        string `json:"error"`
	}
	if json.Unmarshal(b, &rec) != nil {
		return
	}
	if rec.Type == "assistant" || rec.Type == "user" {
		m.failing = time.Time{}
	}
	switch rec.Type {
	case "assistant":
		var texts []string
		called := false
		for _, blk := range rec.Message.Content {
			switch blk.Type {
			case "text":
				if strings.TrimSpace(blk.Text) != "" {
					texts = append(texts, blk.Text)
					m.emit.emit(KindText, "", blk.Text)
				}
			case "tool_use":
				called = true
				call := makiCall(blk)
				m.calls[blk.ID] = call
				m.emit(call)
			}
		}
		if rec.Parent == "" {
			m.said = append(m.said, makiMessage{text: strings.Join(texts, "\n"), called: called, woken: m.woken})
			m.woken = false
		}
	case "user":
		for _, blk := range rec.Message.Content {
			if blk.Type == "tool_result" {
				m.toolResult(blk)
			}
		}
	case "system":
		switch rec.Subtype {
		case "api_retry":
			why := clip(oneLine(rec.Error), maxReason)
			delay := time.Duration(rec.RetryDelayMS) * time.Millisecond
			m.emit.emit(KindNotice, "", fmt.Sprintf("a model call failed (%s): retry %d in %s", why, rec.Attempt, delay.Round(time.Second/10)))
			m.failed(why, delay)
		case "notice":
			// With --background-timeout among the profile's args, a background
			// task that ends after the model's turn wakes it, with a notice.
			m.woken = true
			m.emit.emit(KindNotice, "", clip(oneLine(rec.Text), maxReason))
		}
	case "result":
		var r makiResult
		if json.Unmarshal(b, &r) == nil {
			m.result = &r
		}
	}
}

// makiCall is a tool call's event. The argument of code_execution is a Python
// script, which toolCall would show as JSON.
func makiCall(blk makiBlock) Event {
	if code, ok := blk.Input["code"].(string); ok && code != "" && blk.Name == "code_execution" {
		return argCall(blk.Name, code, "python")
	}
	return toolCall(blk.Name, blk.Input)
}

// toolResult logs what a call came to. A call that maki refused is an error of
// its own, with the reason, as it is under claude.
func (m *makiParser) toolResult(blk makiBlock) {
	call := m.calls[blk.ToolUseID]
	text := contentText(blk.Content)
	why, denied := strings.CutPrefix(text, makiDenied)
	switch {
	case blk.IsError && denied:
		why = oneLine(strings.TrimSuffix(why, makiDenyAdvice))
		m.emit(Event{Time: time.Now(), Kind: KindError, Tool: call.Tool, Text: "permission denied: " + clip(why, maxReason), Input: call.Input, Lang: call.Lang})
	case blk.IsError:
		m.emit.emit(KindToolResult, call.Tool, "error: "+summarizeOutput(text))
	default:
		m.emit.emit(KindToolResult, call.Tool, summarizeOutput(text))
	}
}

// failed ends the turn when, for makiOutage, the stream says only that model
// calls fail. The wait that maki announces counts at once, because the stream is
// silent until it is over: a server can name one of an hour.
//
// The time runs from the first failure, and any message or tool result, a
// subagent's too, starts it again: maki counts the tries of each call, and does
// not say which call a record is about. A call's own time counts up to makiStall:
// a long message that is cut off is one failure, and not minutes of them.
func (m *makiParser) failed(why string, wait time.Duration) {
	if m.outage != "" {
		return
	}
	now := m.now()
	if m.failing.IsZero() {
		m.failing = now
	} else if ran := now.Sub(m.retry); ran > makiStall {
		m.failing = m.failing.Add(ran - makiStall)
	}
	m.retry = now.Add(wait)
	if m.retry.Sub(m.failing) < makiOutage {
		return
	}
	what := fmt.Sprintf("a model call failed (%s)", why)
	if d := now.Sub(m.failing).Round(time.Second); d > 0 {
		what = fmt.Sprintf("model calls have only failed for %s (%s)", d, why)
	}
	m.outage = fmt.Sprintf("%s, so kingpin stopped maki, which was to try again in %s", what, wait.Round(time.Second))
	close(m.stop)
}

// ended is closed when the parser ends the turn (see session.run).
func (m *makiParser) ended() <-chan struct{} { return m.stop }

// reply builds the turn's reply from the model's messages. A message that
// follows another goes on where the output limit cut that one off, so the two
// are joined as they came, but not:
//
//   - after a tool call. The text beside the call says what the model is about
//     to do, and is in no reply;
//   - after a notice, which woke the model once it had ended its turn;
//   - after a reply that has its status. A plugin's stop hook had the model go
//     on, and no record says so.
//
// A model that writes nothing more leaves the reply as it is.
//
// A compaction's summary looks like a message that was cut off, so summaries,
// how many of the messages are one, decides whether to join. A summary calls no
// tool, and a message of the model's always follows it. When every message that
// could be a summary is one, the reply is what the model wrote last. ok is false
// when the stream does not say what the reply is, because a summary, or a reply
// with one in it or without its first half, can have a valid status:
//
//   - only some of those messages are summaries, and nothing says which;
//   - the model's last message holds no text, so the last text can be a summary.
func (m *makiParser) reply(summaries int) (text string, ok bool) {
	if n := len(m.said); summaries > 0 && n > 0 && m.said[n-1].text == "" {
		return "", false
	}
	var parts []string // the reply's messages
	others := 0        // the messages outside it that could be a summary
	fresh := false     // what the model writes next is another reply
	for _, s := range m.said {
		fresh = fresh || s.woken || s.called
		switch {
		case s.called:
			continue
		case s.text == "":
			others++
			continue
		case fresh:
			others += len(parts)
			parts = nil
		}
		parts = append(parts, s.text)
		_, err := status.Parse(strings.Join(parts, ""))
		fresh = err == nil
	}
	switch last := len(parts) - 1; {
	case summaries <= 0 || last < 1:
		return strings.Join(parts, ""), true
	case summaries >= others+last:
		return parts[last], true
	}
	return "", false
}

func (m *makiParser) finish(exit int, stderr string) (Result, error) {
	// maki colors its errors whether or not a terminal reads them, and
	// $NO_COLOR does not stop it.
	stderr = strings.TrimSpace(ansi.Strip(stderr))
	r := m.result
	if r == nil {
		switch {
		case makiSessionExists.MatchString(stderr):
			return Result{}, fmt.Errorf("maki: %w: %s", errSessionExists, clip(stderr, 300))
		case makiUnknownSession.MatchString(stderr):
			return Result{}, fmt.Errorf("maki: %w: %s", ErrSessionNotFound, clip(stderr, 300))
		case m.outage != "":
			return Result{}, m.fail(m.outage, exit, stderr)
		}
		return Result{}, m.fail("the stream has no result record", exit, stderr)
	}
	reason := m.unfinished(r)
	if failed := makiSaveFailed.FindStringSubmatch(stderr); reason == "" && failed != nil {
		// The next turn would go on without this one, or, after a session's first
		// turn, find no session, and so would every resume of the run.
		reason = "maki could not save the turn to its session: " + clip(failed[1], 300)
		stderr = strings.TrimSpace(makiSaveFailed.ReplaceAllString(stderr, ""))
	}
	var text, noReply string
	if reason == "" {
		var ok bool
		summaries := len(m.said) - r.NumTurns
		text, ok = m.reply(summaries)
		switch {
		case !ok:
			noReply = "the session was compacted during this turn, and the harness does not say which text is the summary and which is the reply"
			m.emit.emit(KindNotice, "", "maki compacted the session during this turn, and its stream does not tell the reply from the summary: the reply is left empty, to be written again")
		case summaries > 0:
			m.emit.emit(KindNotice, "", "maki compacted the session during this turn: the summary is among the texts above, and is not part of the reply")
		}
	}
	usage := Usage{
		InputTokens:      r.Usage.InputTokens,
		OutputTokens:     r.Usage.OutputTokens,
		CacheReadTokens:  r.Usage.CacheReadInputTokens,
		CacheWriteTokens: r.Usage.CacheCreationInputTokens,
		CostUSD:          r.TotalCostUSD,
	}
	m.emit.usage(usage)
	res := Result{Text: text, NoReply: noReply, Usage: usage, SessionCostUSD: m.spent + usage.CostUSD}
	if reason != "" {
		return res, m.fail(reason, exit, stderr)
	}
	m.emit.emit(KindDone, "", "")
	return res, nil
}

// unfinished says why the turn did not finish, by its result record, or "" when
// it did.
func (m *makiParser) unfinished(r *makiResult) string {
	switch {
	case r.StopReason == "end_turn" && r.Subtype == "success" && !r.IsError:
		if len(m.said) == 0 {
			return "the stream has no assistant message"
		}
		return ""
	case m.outage != "":
		return m.outage
	case r.StopReason == "max_tokens":
		return "the model hit its output token limit"
	case r.StopReason == "dropped":
		return "a maki plugin refused the prompt: " + clip(r.Result, 400)
	case r.StopReason != "" && r.StopReason != "end_turn":
		return fmt.Sprintf("the turn stopped on %q", r.StopReason)
	case r.Result != "":
		return "result " + r.Subtype + ": " + clip(r.Result, 400)
	}
	return "result " + r.Subtype
}

func (m *makiParser) fail(reason string, exit int, stderr string) error {
	m.emit.emit(KindError, "", reason)
	return &TurnError{Harness: Maki, Reason: reason, Exit: exit, Stderr: clip(stderr, 600)}
}

// makiSaved reports whether maki saved the turn with this stdout and stderr to
// its session. It saves a turn as the turn ends, also one that failed or was
// stopped, and then writes the result record. It does not save:
//
//   - a turn that it was killed in, or never started: it writes no result;
//   - a prompt that a plugin refused: the result says dropped;
//   - a turn that it could not write, which only stderr says.
func makiSaved(stream, stderr []byte) bool {
	if makiSaveFailed.Match(stderr) {
		return false
	}
	for line := range bytes.Lines(stream) {
		var rec struct {
			Type       string `json:"type"`
			StopReason string `json:"stop_reason"`
		}
		if json.Unmarshal(line, &rec) == nil && rec.Type == "result" {
			return rec.StopReason != "dropped"
		}
	}
	return false
}
