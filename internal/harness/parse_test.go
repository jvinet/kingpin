package harness

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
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
	}
	t.Fatalf("no adapter %q", h)
	return nil
}

// replay feeds a recorded stream through an adapter's parser.
func replay(t *testing.T, h, name string) (Result, []Event, []string, error) {
	t.Helper()
	lines, meta := loadFixture(t, name)
	var events []Event
	var ids []string
	p := adapterFor(t, h).newParser(func(e Event) { events = append(events, e) }, func(id string) { ids = append(ids, id) })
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
			if !hasEvent(events, KindError, "", c.reason) {
				t.Errorf("no error event naming the reason: %v", events)
			}
			if hasEvent(events, KindDone, "", "") {
				t.Errorf("a turn that did not finish emitted done: %v", kinds(events))
			}
		})
	}
}

// pi exits 0 on a provider error: the exit status must not decide.
func TestPiExitZeroOnModelErrorIsAFailure(t *testing.T) {
	_, meta := loadFixture(t, "pi-1.8.0-error-429")
	if meta.Exit != 0 {
		t.Fatalf("fixture exit %d; it records pi exiting 0 on a 429", meta.Exit)
	}
	if _, _, _, err := replay(t, Pi, "pi-1.8.0-error-429"); err == nil {
		t.Fatal("a 429 with exit 0 was read as a finished turn")
	}
}

func TestClaudeSessionInUse(t *testing.T) {
	_, _, _, err := replay(t, Claude, "claude-2.1.337-session-in-use")
	if !errors.Is(err, errSessionExists) {
		t.Fatalf("want errSessionExists, got %v", err)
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
	p := claudeAdapter{}.newParser(func(Event) {}, nil)
	for _, l := range lines {
		p.line(l)
	}
	p.line([]byte(`{"type":"assistant","message":{"content":[{"type":"text","text":"more work"}]}}`))
	if _, err := p.finish(143, ""); err == nil {
		t.Fatal("an assistant record after the last result was read as finished")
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

var fixtureName = regexp.MustCompile(`^(claude|pi|hax)-(\d+\.\d+\.\d+)-[a-z0-9-]+\.jsonl$`)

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

func TestParseVersion(t *testing.T) {
	for in, want := range map[string]string{
		"2.1.337 (Claude Code)\n":  "2.1.337",
		"1.8.0\n":                  "1.8.0",
		"hax v0.7.0-8-g059d3ab+\n": "0.7.0",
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
}

func TestValidate(t *testing.T) {
	bad := []Profile{
		{Harness: "opencode"},
		{Harness: Claude, Effort: "extreme"},
		{Harness: Claude, Args: []string{"--bare"}},
		{Harness: Pi, Effort: "ultra"},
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
	}
	for _, p := range good {
		if err := Valid(p); err != nil {
			t.Errorf("Valid(%+v): %v", p, err)
		}
	}
}
