package harness

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

type fixtureMeta struct {
	Exit   int    `json:"exit"`
	Stderr string `json:"stderr"`
}

func loadFixture(t *testing.T, name string) ([][]byte, fixtureMeta) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var lines [][]byte
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() {
		lines = append(lines, append([]byte(nil), sc.Bytes()...))
	}
	var meta fixtureMeta
	mb, err := os.ReadFile(filepath.Join("testdata", name+".meta.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(mb, &meta); err != nil {
		t.Fatal(err)
	}
	return lines, meta
}

func adapterFor(t *testing.T, h string) adapter {
	t.Helper()
	switch h {
	case Claude:
		return claudeAdapter{}
	case Pi:
		return piAdapter{}
	case Hax:
		return haxAdapter{}
	case Maki:
		return makiAdapter{}
	}
	t.Fatalf("no adapter %q", h)
	return nil
}

// replay feeds a recorded stream through an adapter's parser, as the first
// turn of its session.
func replay(t *testing.T, h, name string) (Result, []Event, []string, error) {
	t.Helper()
	return replaySpent(t, h, name, 0)
}

// replaySpent feeds a recorded stream through an adapter's parser, as a turn
// of a session that had cost spent before it.
func replaySpent(t *testing.T, h, name string, spent float64) (Result, []Event, []string, error) {
	t.Helper()
	lines, meta := loadFixture(t, name)
	var events []Event
	var ids []string
	p := adapterFor(t, h).newParser(func(e Event) { events = append(events, e) }, func(id string) { ids = append(ids, id) }, spent)
	for _, l := range lines {
		p.line(l)
	}
	res, err := p.finish(meta.Exit, meta.Stderr)
	return res, events, ids, err
}

func kinds(events []Event) []string {
	var out []string
	for _, e := range events {
		out = append(out, e.Kind)
	}
	return out
}

func hasEvent(events []Event, kind, tool, textPart string) bool {
	for _, e := range events {
		if e.Kind == kind && (tool == "" || e.Tool == tool) && strings.Contains(e.Text, textPart) {
			return true
		}
	}
	return false
}

func TestRecordedStreamsFinish(t *testing.T) {
	cases := []struct {
		harness, fixture, text string
		tool                   string
	}{
		{Claude, "claude-2.1.337-turn", "printed `probe-ok`", "Bash"},
		{Claude, "claude-2.1.337-resume", "printed `probe-ok`", ""},
		{Pi, "pi-1.8.0-turn", "printed `probe-ok`", "bash"},
		{Pi, "pi-1.8.0-resume", "probe-ok", ""},
		{Hax, "hax-0.7.0-turn", "printed `probe-ok`", "bash"},
		{Hax, "hax-0.7.0-resume", "probe-ok", ""},
		{Hax, "hax-0.7.0-mock", "You said: hello there", ""},
		{Maki, "maki-0.8.2-turn", "returned `probe-ok`", "bash"},
		{Maki, "maki-0.8.2-resume", "probe-ok", ""},
	}
	for _, c := range cases {
		t.Run(c.fixture, func(t *testing.T) {
			res, events, _, err := replay(t, c.harness, c.fixture)
			if err != nil {
				t.Fatalf("finish: %v", err)
			}
			if !strings.Contains(res.Text, c.text) {
				t.Errorf("text %q does not contain %q", res.Text, c.text)
			}
			if strings.Contains(c.fixture, "mock") {
				return
			}
			if !strings.HasSuffix(strings.TrimSpace(res.Text), "```") {
				t.Errorf("reply should end with the fenced status block: %q", res.Text)
			}
			if res.Usage.CostUSD <= 0 || res.Usage.OutputTokens <= 0 {
				t.Errorf("usage not read: %+v", res.Usage)
			}
			k := kinds(events)
			if len(k) < 2 || k[len(k)-2] != KindUsage || k[len(k)-1] != KindDone {
				t.Errorf("a finished turn's events end with usage, done; got %v", k)
			}
			if c.tool != "" {
				if !hasEvent(events, KindToolCall, c.tool, "echo probe-ok") {
					t.Errorf("no %s tool_call event for echo probe-ok in %v", c.tool, events)
				}
				for _, e := range events {
					if e.Kind == KindToolCall && (e.Lang != "bash" || e.Input != "") {
						t.Errorf("the shell command's event: lang %q, input %q; want bash, and no input for a line that is whole", e.Lang, e.Input)
					}
				}
				if !hasEvent(events, KindToolResult, c.tool, "probe-ok") {
					t.Errorf("no tool_result event with the output: %v", events)
				}
			}
		})
	}
}

func TestRecordedStreamsThatDidNotFinish(t *testing.T) {
	cases := []struct {
		harness, fixture string
		notFound         bool
		reason           string
	}{
		{Claude, "claude-2.1.337-unknown-session", true, ""},
		{Claude, "claude-2.1.337-stopped", false, "no result record"},
		{Pi, "pi-1.8.0-error-429", false, `stopped on "error": 429`},
		{Pi, "pi-1.8.0-unknown-session", true, ""},
		{Pi, "pi-1.8.0-other-dir", true, ""},
		{Pi, "pi-1.8.0-stopped", false, "before agent_settled"},
		{Hax, "hax-0.7.0-unknown-session", true, ""},
		{Hax, "hax-0.7.0-stopped", false, "outcome interrupted"},
		{Maki, "maki-0.8.2-unknown-session", true, ""},
		{Maki, "maki-0.8.2-stopped", false, `stopped on "cancelled"`}, //nolint:misspell // maki's word
		{Maki, "maki-0.8.2-error-429", false, "result error: rate limited"},
		{Maki, "maki-0.8.2-unknown-model", false, "result error: model 'opencode/kingpin-no-such-model' not found"},
		{Maki, "maki-0.8.2-max-tokens", false, "output token limit"},
		{Maki, "maki-0.8.2-dropped", false, "a maki plugin refused the prompt: That message holds an AWS key."},
		{Maki, "maki-0.8.2-killed", false, "no result record"},
		{Maki, "maki-0.8.2-session-locked", false, "no result record"},
		{Maki, "maki-0.8.2-bad-plugin", false, "no result record"},
	}
	for _, c := range cases {
		t.Run(c.fixture, func(t *testing.T) {
			_, events, _, err := replay(t, c.harness, c.fixture)
			if err == nil {
				t.Fatal("finish returned no error for a turn that did not finish")
			}
			if c.notFound {
				if !errors.Is(err, ErrSessionNotFound) {
					t.Fatalf("want ErrSessionNotFound, got %v", err)
				}
				return
			}
			var te *TurnError
			if !errors.As(err, &te) {
				t.Fatalf("want a *TurnError, got %T: %v", err, err)
			}
			if !strings.Contains(te.Reason, c.reason) {
				t.Errorf("reason %q does not contain %q", te.Reason, c.reason)
			}
			if _, meta := loadFixture(t, c.fixture); te.Exit != meta.Exit {
				t.Errorf("the error says exit %d, the harness exited %d", te.Exit, meta.Exit)
			}
			if !hasEvent(events, KindError, "", c.reason) {
				t.Errorf("no error event naming the reason: %v", events)
			}
			if hasEvent(events, KindDone, "", "") {
				t.Errorf("a turn that did not finish emitted done: %v", kinds(events))
			}
		})
	}
}

// pi and maki exit 0 when the model call fails, and maki when the reply was
// cut off: the exit status must not decide.
func TestExitZeroOnAFailedModelCallIsAFailure(t *testing.T) {
	for _, c := range []struct{ harness, fixture string }{
		{Pi, "pi-1.8.0-error-429"},
		{Maki, "maki-0.8.2-error-429"},
		{Maki, "maki-0.8.2-unknown-model"},
		{Maki, "maki-0.8.2-max-tokens"},
		{Maki, "maki-0.8.2-dropped"},
	} {
		t.Run(c.fixture, func(t *testing.T) {
			_, meta := loadFixture(t, c.fixture)
			if meta.Exit != 0 {
				t.Fatalf("fixture exit %d; it records %s exiting 0", meta.Exit, c.harness)
			}
			if _, _, _, err := replay(t, c.harness, c.fixture); err == nil {
				t.Fatal("a failed turn with exit 0 was read as a finished one")
			}
		})
	}
}

func TestSessionInUse(t *testing.T) {
	for _, c := range []struct{ harness, fixture string }{
		{Claude, "claude-2.1.337-session-in-use"},
		{Maki, "maki-0.8.2-session-in-use"},
	} {
		if _, _, _, err := replay(t, c.harness, c.fixture); !errors.Is(err, errSessionExists) {
			t.Errorf("%s: want errSessionExists, got %v", c.harness, err)
		}
	}
}

// A model that starts a background task and ends its turn makes claude write
// a result record and wait for the task. Stopped then, the stream still ends
// on that result; the session reports the stop as ctx's error, not the parse.
func TestClaudeResultBeforeBackgroundTaskStop(t *testing.T) {
	res, _, _, err := replay(t, Claude, "claude-2.1.337-stopped-background")
	if err != nil {
		t.Fatalf("the last result came after the last assistant record: %v", err)
	}
	if !strings.Contains(res.Text, "background") {
		t.Errorf("text %q", res.Text)
	}
}

// A model turn that starts after the last result and is cut off has no result
// of its own: the turn did not finish.
func TestClaudeAssistantAfterLastResultIsUnfinished(t *testing.T) {
	lines, _ := loadFixture(t, "claude-2.1.337-turn")
	p := claudeAdapter{}.newParser(func(Event) {}, nil, 0)
	for _, l := range lines {
		p.line(l)
	}
	p.line([]byte(`{"type":"assistant","message":{"content":[{"type":"text","text":"more work"}]}}`))
	if _, err := p.finish(143, ""); err == nil {
		t.Fatal("an assistant record after the last result was read as finished")
	}
}

// claudeLines feeds stream records to a claude parser, and returns the events.
func claudeLines(lines ...string) []Event {
	var events []Event
	p := claudeAdapter{}.newParser(func(e Event) { events = append(events, e) }, nil, 0)
	for _, l := range lines {
		p.line([]byte(l))
	}
	return events
}

// A call that claude refuses is logged once, as it happens, with the reason
// and the call. The records are from runs on claude 2.1.339 and
// 2.1.347, cut short.
func TestClaudeDenials(t *testing.T) {
	const (
		safetyUse    = `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"cp a.go $S/a.bak\nrm -f $S/*.bak"}}]}}`
		safetyDenied = `{"type":"system","subtype":"permission_denied","tool_name":"Bash","tool_use_id":"t1","decision_reason_type":"safetyCheck","decision_reason":"Dangerous rm operation on possibly-empty variable path: $S/*.bak","message":"Permission for this command was denied by a built-in Claude Code safety check, not by the user. The command was NOT run."}`
		safetyResult = `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","is_error":true,"content":"Permission for this command was denied by a built-in Claude Code safety check, not by the user. The command was NOT run."}]}}`
		safetyEnd    = `{"type":"result","subtype":"success","permission_denials":[{"tool_name":"Bash","tool_use_id":"t1","tool_input":{"command":"cp a.go $S/a.bak\nrm -f $S/*.bak"}}]}`

		resendUse    = `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t2","name":"Bash","input":{"command":"gh pr checks 1533"}}]}}`
		resendDenied = `{"type":"system","subtype":"permission_denied","tool_name":"Bash","tool_use_id":"t2","decision_reason_type":"classifier","decision_reason_code":"auto_mode_reissue_asked","decision_reason":"Classifier unavailable","message":"The server-side auto mode classifier gave no verdict for Bash: auto mode reviewed this call without its leading cd, and the shell has moved since, so the review does not cover what would run. This is not a judgment that the action is unsafe. In your next response, issue the Bash call once more with exactly this input so auto mode reviews it: {\"command\":\"cd /work && gh pr checks 1533\"}."}`
		resendEnd    = `{"type":"result","subtype":"success","permission_denials":[{"tool_name":"Bash","tool_use_id":"t2","tool_input":{"command":"gh pr checks 1533"}}]}`

		hookUse    = `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t3","name":"Bash","input":{"command":"uv run pre-commit run"}}]}}`
		hookResult = `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t3","is_error":true,"content":"PreToolUse:Bash hook error: Blocked by hangman: this command does not parse as bash.\nFix the syntax and run it again."}]}}`
		hookEnd    = `{"type":"result","subtype":"success","permission_denials":[{"tool_name":"Bash","tool_use_id":"t3","tool_input":{"command":"uv run pre-commit run"}}]}`
	)
	for _, c := range []struct {
		name  string
		lines []string
		kinds []string // every event's
		want  Event    // the denial's, without its time
	}{
		{
			"a safety check", []string{safetyUse, safetyDenied, safetyResult, safetyEnd},
			[]string{KindToolCall, KindError, KindToolResult},
			Event{Kind: KindError, Tool: "Bash", Lang: "bash", Input: "cp a.go $S/a.bak\nrm -f $S/*.bak",
				Text: "permission denied: Dangerous rm operation on possibly-empty variable path: $S/*.bak · Bash: cp a.go $S/a.bak rm -f $S/*.bak"},
		},
		{
			"asked to resend: no judgment on the call", []string{resendUse, resendDenied, resendEnd},
			[]string{KindToolCall, KindNotice},
			Event{Kind: KindNotice, Tool: "Bash", Lang: "bash",
				Text: "asked to resend: The server-side auto mode classifier gave no verdict for Bash: auto mode reviewed this call without its leading cd, and the shell has moved since, so the review does not cover what would run · Bash: gh pr checks 1533"},
		},
		{
			"a hook, which only the result record lists", []string{hookUse, hookResult, hookEnd},
			[]string{KindToolCall, KindToolResult, KindError},
			Event{Kind: KindError, Tool: "Bash", Lang: "bash",
				Text: "permission denied: PreToolUse:Bash hook error: Blocked by hangman: this command does not parse as bash. Fix the syntax and run it again. · Bash: uv run pre-commit run"},
		},
		{
			"a denial whose call and reason the stream does not hold", []string{hookEnd},
			[]string{KindError},
			Event{Kind: KindError, Tool: "Bash", Lang: "bash", Text: "permission denied: Bash: uv run pre-commit run"},
		},
		{
			"a denial with no reason but its message", []string{hookUse, `{"type":"system","subtype":"permission_denied","tool_name":"Bash","tool_use_id":"t3","message":"Not allowed here."}`},
			[]string{KindToolCall, KindError},
			Event{Kind: KindError, Tool: "Bash", Lang: "bash", Text: "permission denied: Not allowed here. · Bash: uv run pre-commit run"},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			events := claudeLines(c.lines...)
			if got := kinds(events); !slices.Equal(got, c.kinds) {
				t.Fatalf("events %v, want %v", got, c.kinds)
			}
			got := events[slices.Index(c.kinds, c.want.Kind)]
			if got.Time.IsZero() {
				t.Error("the denial has no time")
			}
			got.Time = time.Time{}
			if got != c.want {
				t.Errorf("got  %+v\nwant %+v", got, c.want)
			}
		})
	}
}

// Each denied call is logged, however many the result record lists, and one
// the stream reported is not logged again.
func TestClaudeDenialsAreLoggedOnceEach(t *testing.T) {
	const end = `{"type":"result","subtype":"success","permission_denials":[{"tool_name":"Bash","tool_use_id":"t1","tool_input":{"command":"one"}},{"tool_name":"Write","tool_use_id":"t2","tool_input":{"file_path":"/etc/two"}}]}`
	events := claudeLines(
		`{"type":"system","subtype":"permission_denied","tool_name":"Bash","tool_use_id":"t1","decision_reason":"no"}`,
		end, end, // a process can write several results
	)
	var got []string
	for _, e := range events {
		got = append(got, e.Text)
	}
	if want := []string{"permission denied: no · Bash", "permission denied: Write: /etc/two"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

// claudeResultOf is a claude fixture's last result record: its session and
// its total_cost_usd.
func claudeResultOf(t *testing.T, name string) (session string, total float64) {
	t.Helper()
	lines, _ := loadFixture(t, name)
	found := false
	for _, l := range lines {
		var r struct {
			Type      string  `json:"type"`
			SessionID string  `json:"session_id"`
			Total     float64 `json:"total_cost_usd"`
		}
		if json.Unmarshal(l, &r) == nil && r.Type == "result" {
			session, total, found = r.SessionID, r.Total, true
		}
	}
	if !found {
		t.Fatalf("%s has no result record", name)
	}
	return session, total
}

// claude's total_cost_usd is what the session has cost over every resume. A
// turn's cost is its own, or each lead turn adds its whole session's cost
// again: one lead's three turns read $69.47 in run.json on 2026-12-08,
// where claude's own total was $30.73.
func TestClaudeCostIsTheTurnsNotTheSessions(t *testing.T) {
	for _, v := range RecordedVersions[Claude] {
		t.Run(v, func(t *testing.T) {
			turnName, resumeName := "claude-"+v+"-turn", "claude-"+v+"-resume"
			s1, first := claudeResultOf(t, turnName)
			s2, second := claudeResultOf(t, resumeName)
			if s1 != s2 {
				t.Fatalf("%s resumes session %s, not %s's: record the resume from the turn's session", resumeName, s2, turnName)
			}
			if second <= first {
				t.Fatalf("claude %s: the resume's total_cost_usd ($%g) is not above its first turn's ($%g), so it may no longer be the session's running total; check claudeTurnCost against this version", v, second, first)
			}
			res, _, _, err := replay(t, Claude, turnName)
			if err != nil {
				t.Fatal(err)
			}
			if res.Usage.CostUSD != first || res.SessionCostUSD != first {
				t.Errorf("first turn: cost $%g, session $%g; want both $%g", res.Usage.CostUSD, res.SessionCostUSD, first)
			}
			res, events, _, err := replaySpent(t, Claude, resumeName, res.SessionCostUSD)
			if err != nil {
				t.Fatal(err)
			}
			if want := second - first; math.Abs(res.Usage.CostUSD-want) > 1e-12 {
				t.Errorf("resumed turn: cost $%g; want $%g, the total less the first turn's", res.Usage.CostUSD, want)
			}
			if res.SessionCostUSD != second {
				t.Errorf("resumed turn: session $%g; want claude's total, $%g", res.SessionCostUSD, second)
			}
			// The usage event, which the console and watch show, says the same.
			var shown *Usage
			for _, e := range events {
				if e.Kind == KindUsage {
					shown = e.Usage
				}
			}
			if shown == nil || shown.CostUSD != res.Usage.CostUSD {
				t.Errorf("the usage event shows %+v; want the turn's cost, $%g", shown, res.Usage.CostUSD)
			}
		})
	}
}

func TestClaudeTurnCost(t *testing.T) {
	cases := []struct {
		name                        string
		total, spent, turn, session float64
	}{
		{"a new session's turn costs the total", 0.5, 0, 0.5, 0.5},
		{"a resumed turn costs the total less what came before", 2, 0.5, 1.5, 2},
		{"a turn that adds nothing costs nothing", 0.5, 0.5, 0, 0.5},
		{"a total below what came before is taken whole", 0.25, 2, 0.25, 0.25},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			turn, session := claudeTurnCost(c.total, c.spent)
			if turn != c.turn || session != c.session {
				t.Errorf("claudeTurnCost(%g, %g) = %g, %g; want %g, %g", c.total, c.spent, turn, session, c.turn, c.session)
			}
		})
	}
}

// pi, hax and maki report a resumed turn's own cost, so the turn's cost does not
// depend on what came before, and the session's adds it to that.
func TestPerTurnCostsAddToTheSession(t *testing.T) {
	for _, c := range []struct{ harness, fixture string }{{Pi, "pi-1.8.0-resume"}, {Hax, "hax-0.7.0-resume"}, {Maki, "maki-0.8.2-resume"}} {
		t.Run(c.fixture, func(t *testing.T) {
			alone, _, _, err := replay(t, c.harness, c.fixture)
			if err != nil {
				t.Fatal(err)
			}
			res, _, _, err := replaySpent(t, c.harness, c.fixture, 1.25)
			if err != nil {
				t.Fatal(err)
			}
			if alone.Usage.CostUSD <= 0 || res.Usage.CostUSD != alone.Usage.CostUSD {
				t.Errorf("cost $%g after $1.25, $%g alone; want the same, above 0", res.Usage.CostUSD, alone.Usage.CostUSD)
			}
			if res.SessionCostUSD != 1.25+alone.Usage.CostUSD {
				t.Errorf("session $%g; want $1.25 + $%g", res.SessionCostUSD, alone.Usage.CostUSD)
			}
		})
	}
}

func TestHaxReportsSessionIDFromFirstRecord(t *testing.T) {
	_, _, ids, err := replay(t, Hax, "hax-0.7.0-turn")
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 || ids[0] != "f3b1bcf1-0650-4a5a-8a04-de2b58478009" {
		t.Fatalf("ids reported: %v", ids)
	}
}

var fixtureName = regexp.MustCompile(`^(claude|pi|hax|maki)-(\d+\.\d+\.\d+)-[a-z0-9-]+\.jsonl$`)

// RecordedVersions and the fixtures stay in step: every listed version has
// recorded streams, and every fixture's version is listed.
func TestRecordedVersionsMatchFixtures(t *testing.T) {
	ents, err := os.ReadDir("testdata")
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]map[string]bool{}
	for _, e := range ents {
		if !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		m := fixtureName.FindStringSubmatch(e.Name())
		if m == nil {
			t.Errorf("fixture %s is not named <harness>-<version>-<case>.jsonl", e.Name())
			continue
		}
		if found[m[1]] == nil {
			found[m[1]] = map[string]bool{}
		}
		found[m[1]][m[2]] = true
		if !Recorded(m[1], m[2]) {
			t.Errorf("fixture %s: version %s is not in RecordedVersions", e.Name(), m[2])
		}
	}
	for h, vs := range RecordedVersions {
		for _, v := range vs {
			if !found[h][v] {
				t.Errorf("RecordedVersions lists %s %s, which has no fixture", h, v)
			}
		}
	}
}

// Names is what an inline profile, harness:model, is read by, and what an error
// lists: it holds every harness that has an adapter, and no other.
func TestNamesListsEveryHarness(t *testing.T) {
	for _, h := range Names {
		if err := Valid(Profile{Harness: h}); err != nil {
			t.Errorf("Names lists %q: %v", h, err)
		}
	}
	for h := range RecordedVersions {
		if !slices.Contains(Names, h) {
			t.Errorf("Names does not list %q, which has recorded streams", h)
		}
	}
}

// A turn is missing from a maki session when maki was killed at once, never
// started it, or could not write it, and when a plugin refused its prompt. Any
// other turn that ended was saved, also one that failed or was stopped.
func TestUnsaved(t *testing.T) {
	for _, c := range []struct {
		harness, fixture string
		want             bool
	}{
		{Maki, "maki-0.8.2-killed", true},
		{Maki, "maki-0.8.2-session-locked", true},
		{Maki, "maki-0.8.2-bad-plugin", true},
		{Maki, "maki-0.8.2-dropped", true},
		{Maki, "maki-0.8.2-not-saved", true},
		{Maki, "maki-0.8.2-not-saved-stopped", true},
		{Maki, "maki-0.8.2-stopped", false},
		{Maki, "maki-0.8.2-error-429", false},
		{Maki, "maki-0.8.2-turn", false},
		{Claude, "claude-2.1.337-stopped", false}, // it has no result record either
		{Pi, "pi-1.8.0-stopped", false},
		{Hax, "hax-0.7.0-stopped", false},
	} {
		stream, err := os.ReadFile(filepath.Join("testdata", c.fixture+".jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		_, meta := loadFixture(t, c.fixture)
		if got := Unsaved(c.harness, stream, []byte(meta.Stderr)); got != c.want {
			t.Errorf("%s: unsaved %v, want %v", c.fixture, got, c.want)
		}
	}
}

func TestParseVersion(t *testing.T) {
	for in, want := range map[string]string{
		"2.1.337 (Claude Code)\n":  "2.1.337",
		"1.8.0\n":                  "1.8.0",
		"hax v0.7.0-8-g059d3ab+\n": "0.7.0",
		"maki 0.8.2\n":             "0.8.2",
		"no version here":          "",
	} {
		if got := parseVersion(in); got != want {
			t.Errorf("parseVersion(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestArgs(t *testing.T) {
	p := Profile{Harness: Claude, Model: "opus", Effort: "high", Args: []string{"--x"}}
	got := strings.Join(claudeAdapter{}.args(p, modeCreate, "ID", "t"), " ")
	want := "-p --output-format stream-json --verbose --permission-mode auto --permission-prompts none --session-id ID --name t --model opus --effort high --x"
	if got != want {
		t.Errorf("claude create:\n got %s\nwant %s", got, want)
	}
	if got := strings.Join(claudeAdapter{}.args(p, modeResume, "ID", "t"), " "); !strings.Contains(got, "--resume ID") || strings.Contains(got, "--session-id") {
		t.Errorf("claude resume: %s", got)
	}
	pp := Profile{Harness: Pi, Model: "opencode/deepseek-v4-pro", Effort: "high"}
	if got := strings.Join(piAdapter{}.args(pp, modeCreate, "ID", ""), " "); got != "-p --mode json --approve --session-id ID --model opencode/deepseek-v4-pro --thinking high" {
		t.Errorf("pi create: %s", got)
	}
	if got := strings.Join(piAdapter{}.args(pp, modeResume, "ID", ""), " "); !strings.Contains(got, "--session ID") {
		t.Errorf("pi resume: %s", got)
	}
	hp := Profile{Harness: Hax, Model: "deepseek-v4.1-flash", Args: []string{"--provider=opencode-zen"}}
	if got := strings.Join(haxAdapter{}.args(hp, modeNew, "", ""), " "); got != "--json --model=deepseek-v4.1-flash --provider=opencode-zen" {
		t.Errorf("hax new: %s", got)
	}
	if got := strings.Join(haxAdapter{}.args(hp, modeResume, "ID", ""), " "); !strings.Contains(got, "--resume=ID") {
		t.Errorf("hax resume: %s", got)
	}
	mp := Profile{Harness: Maki, Model: "opencode/deepseek-v4.1-flash", Args: []string{"--max-turns", "9"}}
	const makiEvery = "-p --output-format stream-json --yolo --trust --disallowed-tools memory "
	if got := strings.Join(makiAdapter{}.args(mp, modeCreate, "ID", "t"), " "); got != makiEvery+"--session-id ID --model opencode/deepseek-v4.1-flash --max-turns 9" {
		t.Errorf("maki create: %s", got)
	}
	if got := strings.Join(makiAdapter{}.args(mp, modeResume, "ID", "t"), " "); got != makiEvery+"--resume ID --model opencode/deepseek-v4.1-flash --max-turns 9" {
		t.Errorf("maki resume: %s", got)
	}
	// A takeover: a person is there, so maki asks them.
	if got := strings.Join(makiAdapter{}.resumeArgs(mp, "ID"), " "); got != "--resume ID --model opencode/deepseek-v4.1-flash" {
		t.Errorf("maki in its own interface: %s", got)
	}
}

func TestValidate(t *testing.T) {
	bad := []Profile{
		{Harness: "opencode"},
		{Harness: Claude, Effort: "extreme"},
		{Harness: Claude, Args: []string{"--bare"}},
		{Harness: Pi, Effort: "ultra"},
		{Harness: Maki, Effort: "high"}, // maki -p would ignore it, and these
		{Harness: Maki, Args: []string{"--effort", "high"}},
		{Harness: Maki, Args: []string{"--verbose", "--effort=high"}},
		{Harness: Maki, Args: []string{"--thinking", "high"}},
		{Harness: Maki, Model: "deepseek-v4.1-flash"}, // no provider
	}
	for _, p := range bad {
		if Valid(p) == nil {
			t.Errorf("Valid(%+v) accepted it", p)
		}
	}
	good := []Profile{
		{Harness: Claude, Model: "opus", Effort: "max"},
		{Harness: Pi, Model: "opencode/deepseek-v4-pro", Effort: "off"},
		{Harness: Hax, Effort: "whatever-hax-takes"},
		{Harness: Maki},
		{Harness: Maki, Model: "opencode/deepseek-v4.1-flash", Args: []string{"--max-turns", "9"}},
	}
	for _, p := range good {
		if err := Valid(p); err != nil {
			t.Errorf("Valid(%+v): %v", p, err)
		}
	}
}
