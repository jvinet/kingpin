package harness

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jvinet/kingpin/internal/status"
)

// The result record's text runs the model's messages together, so the reply is
// built from the assistant records.
func TestMakiReply(t *testing.T) {
	const (
		done  = "```json\n{\"status\": \"done\"}\n```"
		brief = "Add the parser and its tests.\n\n```json\n{\"status\": \"delegate\", \"pieces\": [1]}\n```"
	)
	for _, c := range []struct{ name, fixture, want string }{
		{"a reply cut at the output limit is whole, and what came before a tool call is left out", "maki-0.8.2-cut-reply", "It printedone.\n\n" + done},
		{"so is a message that was cut before a tool call", "maki-0.8.2-cut-then-call", "It printed one.\n\n" + done},
		{"a subagent's words are not the reply", "maki-0.8.2-subagent", "The subagent ran `echo from-subagent` and reported the output \"from-subagent\".\n\n" + done},
		{"a woken model's reply replaces what it said before", "maki-0.8.2-background", "The background command printed background-done.\n\n" + done},
		{"a woken model that says nothing leaves its reply standing", "maki-0.8.2-wake-call-silence", "The command runs in the background.\n\n" + done},
		{"a reply after a stop hook replaces the one before it", "maki-0.8.2-stop-hook", "Checked: all of it is done.\n\n" + done},
		{"two blocks of one message are apart", "maki-0.8.2-text-blocks", "The work is done.\n" + done},
		{"a compaction's summary is left out", "maki-0.8.2-compacted", brief},
		{"so is one that maki asked for twice", "maki-0.8.2-compacted-retry", brief},
		{"so is the second of two", "maki-0.8.2-compacted-twice", brief},
	} {
		t.Run(c.name, func(t *testing.T) {
			res, _, _, err := replay(t, Maki, c.fixture)
			if err != nil {
				t.Fatal(err)
			}
			if res.Text != c.want {
				t.Errorf("reply %q\nwant  %q", res.Text, c.want)
			}
			if _, err := status.Parse(res.Text); err != nil {
				t.Errorf("the reply's status: %v", err)
			}
		})
	}
}

// A reply that was cut off after a compaction: the stream does not say whether
// the first or the second of three texts is the summary. A guess could drop half
// of a brief and keep a valid status, so there is no reply, and the loop has it
// written again.
func TestMakiCompactionBeforeACutReply(t *testing.T) {
	res, events, _, err := replay(t, Maki, "maki-0.8.2-compacted-cut")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := status.Parse(res.Text); res.Text != "" || err == nil {
		t.Errorf("reply %q, want none, which has no status (%v)", res.Text, err)
	}
	if !hasEvent(events, KindNotice, "", "does not tell the reply from the summary") || res.NoReply == "" {
		t.Errorf("nothing says why the reply is empty: %v, %q", kinds(events), res.NoReply)
	}
}

// After the summary, the model can end its turn with an empty message, or one
// that holds only its thinking. The summary, which can end in a status, is then
// the last text, and it is not the reply.
func TestMakiSummaryIsNoReply(t *testing.T) {
	res, events, _, err := replay(t, Maki, "maki-0.8.2-compacted-silent")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := status.Parse(events[2].Text); err != nil {
		t.Fatalf("the fixture's summary has no valid status: %v", err)
	}
	if res.Text != "" || res.NoReply == "" {
		t.Errorf("reply %q, no reply because %q", res.Text, res.NoReply)
	}
	// A turn with a reply has no reason to have none.
	for _, name := range []string{"maki-0.8.2-turn", "maki-0.8.2-compacted"} {
		if res, _, _, err := replay(t, Maki, name); err != nil || res.NoReply != "" {
			t.Errorf("%s: no reply because %q, %v", name, res.NoReply, err)
		}
	}
}

// The log shows a summary as the role's own words, so a notice says that maki
// compacted the session, and only then.
func TestMakiSaysThatItCompacted(t *testing.T) {
	names, err := filepath.Glob("testdata/maki-*.jsonl")
	if err != nil || len(names) == 0 {
		t.Fatalf("%d fixtures, %v", len(names), err)
	}
	for _, name := range names {
		name = strings.TrimSuffix(filepath.Base(name), ".jsonl")
		_, events, _, _ := replay(t, Maki, name)
		if got, want := hasEvent(events, KindNotice, "", "compacted"), strings.Contains(name, "compacted"); got != want {
			t.Errorf("%s: a notice of a compaction: %v, want %v", name, got, want)
		}
	}
}

// Which of the messages the reply is, by how many of them are summaries. "S" is
// a summary, a call has a "!", and "" is a message with no text.
func TestMakiReplyAmongSummaries(t *testing.T) {
	const end = "end\n```json\n{\"status\": \"done\"}\n```"
	for _, c := range []struct {
		name      string
		said      []string
		summaries int
		want      string // "" for none
	}{
		{"no summary: cut twice", []string{"a", "b", end}, 0, "ab" + end},
		{"more messages counted than seen", []string{"a", end}, -1, "a" + end},
		{"each text before the last is a summary", []string{"S", "S", end}, 2, end},
		{"one of two is", []string{"a", "S", end}, 1, ""},
		{"an empty first try at the summary", []string{"", "S", end}, 2, end},
		{"an empty message that may be the summary", []string{"", "a", end}, 1, ""},
		{"a text before a call that may be the summary", []string{"a", "look!", "b", end}, 1, ""},
		{"it is, and so is the last but one", []string{"S", "look!", "S", end}, 2, end},
		{"a call is no summary", []string{"look!", "S", end}, 1, end},
		{"nothing to join: whatever the summary was", []string{"a", "S", "look!", end}, 1, end},
		{"a reply before a stop hook may be the summary", []string{end, "a", end}, 1, ""},
		{"a summary, then a message with no text", []string{"look!", "S", ""}, 1, ""},
		{"one with a status, then a cut message with nothing to follow", []string{end, "a", ""}, 1, ""},
		{"a summary, a reply, and nothing more", []string{"S", "look!", end, ""}, 1, ""},
		{"no summary: a reply, and nothing more", []string{"look!", end, ""}, 0, end},
	} {
		m := &makiParser{}
		for _, s := range c.said {
			text, called := strings.CutSuffix(s, "!")
			m.said = append(m.said, makiMessage{text: text, called: called})
		}
		if got, ok := m.reply(c.summaries); got != c.want || ok != (c.want != "") {
			t.Errorf("%s: reply %q, %v; want %q", c.name, got, ok, c.want)
		}
	}
}

// A turn finished only when each of the result's three fields says so.
func TestMakiResultThatIsNoSuccess(t *testing.T) {
	lines, _ := loadFixture(t, "maki-0.8.2-resume")
	for _, c := range [][2]string{
		{`"is_error":false`, `"is_error":true`},
		{`"subtype":"success"`, `"subtype":"error"`},
		{`"stop_reason":"end_turn"`, `"stop_reason":null`},
	} {
		p := makiAdapter{}.newParser(func(Event) {}, nil, 0)
		n := 0
		for _, l := range lines {
			n += strings.Count(string(l), c[0])
			p.line([]byte(strings.Replace(string(l), c[0], c[1], 1)))
		}
		if _, err := p.finish(0, ""); n != 1 || err == nil {
			t.Errorf("%s: read as a finished turn (%d replaced)", c[1], n)
		}
	}
}

// A woken model's reply that is cut off is joined too: the notice sets apart only
// the first message after it.
func TestMakiCutReplyAfterANotice(t *testing.T) {
	lines, _ := loadFixture(t, "maki-0.8.2-background")
	const reply = `"text":"The background command printed background-done.`
	p := makiAdapter{}.newParser(func(Event) {}, nil, 0)
	for _, l := range lines {
		if s := string(l); strings.Contains(s, `"assistant"`) && strings.Contains(s, reply) {
			first, _, _ := strings.Cut(s, reply)
			p.line([]byte(first + `"text":"The first half, "}]}}`))
		}
		p.line([]byte(strings.Replace(string(l), `"num_turns":3`, `"num_turns":4`, 1)))
	}
	res, err := p.finish(0, "")
	if want := "The first half, The background command printed background-done."; err != nil || !strings.HasPrefix(res.Text, want) {
		t.Errorf("reply %q, %v; want it to begin with %q", res.Text, err, want)
	}
}

// A text block of white space is no message.
func TestMakiBlankText(t *testing.T) {
	lines, _ := loadFixture(t, "maki-0.8.2-text-blocks")
	var events []Event
	p := makiAdapter{}.newParser(func(e Event) { events = append(events, e) }, nil, 0)
	for _, l := range lines {
		p.line([]byte(strings.Replace(string(l), `"text":"The work is done."`, `"text":" \n"`, 1)))
	}
	res, err := p.finish(0, "")
	if got, want := kinds(events), []string{KindText, KindUsage, KindDone}; err != nil || !slices.Equal(got, want) || !strings.HasPrefix(res.Text, "```json") {
		t.Errorf("events %v, want %v; reply %q, %v", got, want, res.Text, err)
	}
}

// makiFailure is a model call that fails: when, after the first one, and how
// long maki then waits.
type makiFailure struct{ at, wait time.Duration }

// makiFailing feeds a parser a recorded retry for each failure, with a record of
// another fixture put in before one of them. It returns after which of them the
// parser had ended the turn.
func makiFailing(t *testing.T, failures []makiFailure, before int, other string) (*makiParser, []bool) {
	t.Helper()
	lines, _ := loadFixture(t, "maki-0.8.2-outage")
	const wait = `"retry_delay_ms":10,`
	i := slices.IndexFunc(lines, func(l []byte) bool { return strings.Contains(string(l), wait) })
	if i < 0 {
		t.Fatalf("the fixture has no retry with %s", wait)
	}
	start := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	p := makiAdapter{}.newParser(func(Event) {}, nil, 0).(*makiParser)
	var ended []bool
	for n, f := range failures {
		if n == before {
			p.line([]byte(other))
		}
		p.now = func() time.Time { return start.Add(f.at) }
		p.line([]byte(strings.Replace(string(lines[i]), wait, fmt.Sprintf(`"retry_delay_ms":%d,`, f.wait.Milliseconds()), 1)))
		select {
		case <-p.ended():
			ended = append(ended, true)
		default:
			ended = append(ended, false)
		}
	}
	return p, ended
}

// The parser ends a turn when the model calls have only failed for makiOutage.
func TestMakiOutage(t *testing.T) {
	const wait = time.Second
	at := []makiFailure{{0, wait}, {3 * time.Minute, wait}, {6 * time.Minute, wait}, {9 * time.Minute, wait}, {makiOutage - wait - time.Millisecond, wait}, {makiOutage - wait, wait}}
	lines, _ := loadFixture(t, "maki-0.8.2-subagent")
	records := map[string]string{"none": ""}
	for _, l := range lines {
		if strings.Contains(string(l), `"parent_tool_use_id"`) {
			for _, kind := range []string{"assistant", "user"} {
				if strings.Contains(string(l), `"type":"`+kind+`"`) {
					records["a subagent's "+kind+" record"] = string(l)
				}
			}
		}
	}
	if len(records) != 3 {
		t.Fatalf("records %v", records)
	}
	for name, other := range records {
		_, ended := makiFailing(t, at, 2, other)
		if want := []bool{false, false, false, false, false, other == ""}; !slices.Equal(ended, want) {
			t.Errorf("%s between the failures: ended %v, want %v", name, ended, want)
		}
	}
	// Killed after the grace period, maki writes no result.
	p, _ := makiFailing(t, at, -1, "")
	p.line([]byte(`{"type":"system","subtype":"api_retry","attempt":5}`)) // one more, on the way out
	const want = "model calls have only failed for 9m59s (Server error (500)), so kingpin stopped maki, which was to try again in 1s"
	if _, err := p.finish(137, ""); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("error %v, want %q", err, want)
	}
}

// A server can name the wait, up to an hour, and the stream says nothing until
// it is over. The turn ends as soon as the wait goes past the limit, and the
// error says how long it is.
func TestMakiAnnouncedWait(t *testing.T) {
	for _, c := range []struct {
		name     string
		failures []makiFailure
		ended    []bool
	}{
		{"past the limit", []makiFailure{{0, makiOutage}}, []bool{true}},
		{"short of it, and then past it", []makiFailure{{0, makiOutage - time.Second}, {makiOutage - time.Second, time.Second}}, []bool{false, true}},
		{"past it, late", []makiFailure{{0, time.Second}, {time.Minute, 9 * time.Minute}}, []bool{false, true}},
	} {
		if _, ended := makiFailing(t, c.failures, -1, ""); !slices.Equal(ended, c.ended) {
			t.Errorf("%s: ended %v, want %v", c.name, ended, c.ended)
		}
	}
	_, _, _, err := replay(t, Maki, "maki-0.8.2-retry-after")
	const want = "a model call failed (Rate limited), so kingpin stopped maki, which was to try again in 1h0m0s"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("error %v, want %q", err, want)
	}
}

// maki gives up on a connection that nothing comes over, so a call that ran for
// long was getting an answer. A message that is cut off after 11 minutes is one
// failure, and does not end the turn. A provider that cuts off every one does.
func TestMakiLongCallIsNoOutage(t *testing.T) {
	const wait = 2 * time.Second
	next := func(f makiFailure, ran time.Duration) makiFailure { return makiFailure{f.at + f.wait + ran, wait} }
	blip := []makiFailure{{0, wait}, {time.Minute, wait}}
	cut := next(blip[1], 11*time.Minute)
	again := next(cut, 11*time.Minute)
	if _, ended := makiFailing(t, append(blip, cut, again, next(again, 11*time.Minute)), -1, ""); !slices.Equal(ended, []bool{false, false, false, false, true}) {
		t.Errorf("ended %v", ended)
	}
	// A call that gets no answer runs until maki gives it up, and counts whole.
	silent := []makiFailure{{0, wait}}
	for len(silent) < 4 {
		silent = append(silent, next(silent[len(silent)-1], makiStall))
	}
	silent = append(silent, next(silent[3], time.Minute))
	if _, ended := makiFailing(t, silent, -1, ""); !slices.Equal(ended, []bool{false, false, false, false, true}) {
		t.Errorf("with no answer: ended %v at %v", ended, silent)
	}
}

// A call that got through as kingpin stopped the turn finished it.
func TestMakiFinishesDespiteAnOutage(t *testing.T) {
	p, ended := makiFailing(t, []makiFailure{{0, makiOutage}}, -1, "")
	if !ended[0] {
		t.Fatal("the parser did not end the turn")
	}
	lines, _ := loadFixture(t, "maki-0.8.2-turn")
	for _, l := range lines {
		p.line(l)
	}
	if res, err := p.finish(0, ""); err != nil || !strings.Contains(res.Text, "probe-ok") {
		t.Errorf("reply %q, %v", res.Text, err)
	}
}

// What another error says is no lost session, and is not one that exists.
func TestMakiErrorsAreNotTakenForASession(t *testing.T) {
	for _, stderr := range []string{
		"✖ load init.lua files\n└─ runtime error: ✖ not found: team_rules",
		"✖ load init.lua files\n└─ runtime error: ✖ not found: teams", // it could be a session's ID
		"✖ load init.lua files\n└─ ✖ --session-id names a session that already exists: x",
		"✖ not found: the rules of the team",
	} {
		_, err := makiAdapter{}.newParser(func(Event) {}, nil, 0).finish(1, stderr)
		if errors.Is(err, ErrSessionNotFound) || errors.Is(err, errSessionExists) {
			t.Errorf("%q read as %v", stderr, err)
		}
	}
}

// A turn that maki did not start says what maki said.
func TestMakiErrorHoldsItsStderr(t *testing.T) {
	_, _, _, err := replay(t, Maki, "maki-0.8.2-session-locked")
	if err == nil || !strings.Contains(err.Error(), "is open in another maki process") {
		t.Errorf("error %v", err)
	}
}

// maki says success, and exits 0, when it could not write the turn to its
// session. The turn is no finished one: the session's next turn would go on
// without it, or find no session at all.
func TestMakiTurnThatWasNotSaved(t *testing.T) {
	const want = "maki could not save the turn to its session: Permission denied (os error 13)"
	res, events, _, err := replay(t, Maki, "maki-0.8.2-not-saved")
	var te *TurnError
	if !errors.As(err, &te) || te.Reason != want || te.Stderr != "" {
		t.Errorf("error %v, want the reason %q, and not maki's lines again", err, want)
	}
	if hasEvent(events, KindDone, "", "") || !hasEvent(events, KindError, "", want) {
		t.Errorf("events %v", kinds(events))
	}
	if res.Usage.OutputTokens != 40 {
		t.Errorf("usage %+v: the turn cost what it cost", res.Usage)
	}
	// Another program's line that quotes maki's is not maki's.
	lines, _ := loadFixture(t, "maki-0.8.2-turn")
	p := makiAdapter{}.newParser(func(Event) {}, nil, 0)
	for _, l := range lines {
		p.line(l)
	}
	if _, err := p.finish(0, "a plugin's log: maki: failed to save session x: no"); err != nil {
		t.Errorf("a quoted line: %v", err)
	}
	// What else went wrong comes first.
	if _, _, _, err := replay(t, Maki, "maki-0.8.2-not-saved-stopped"); !errors.As(err, &te) || !strings.Contains(te.Reason, "stopped on") {
		t.Errorf("a stopped turn: error %v", err)
	}
}

// A result that says success with no message before it is not a finished turn:
// the stream is then not the one this parser knows.
func TestMakiResultWithNoMessage(t *testing.T) {
	lines, meta := loadFixture(t, "maki-0.8.2-resume")
	p := makiAdapter{}.newParser(func(Event) {}, nil, 0)
	for _, l := range lines {
		if !strings.Contains(string(l), `"type":"assistant"`) {
			p.line(l)
		}
	}
	if _, err := p.finish(meta.Exit, meta.Stderr); err == nil || !strings.Contains(err.Error(), "no assistant message") {
		t.Errorf("error %v", err)
	}
}

// The result record's figures are the turn's, subagents included: more than its
// own messages used.
func TestMakiUsage(t *testing.T) {
	res, _, _, err := replay(t, Maki, "maki-0.8.2-subagent")
	if err != nil {
		t.Fatal(err)
	}
	want := Usage{InputTokens: 5367, OutputTokens: 283, CacheReadTokens: 17664, CostUSD: 0.0008222736}
	if res.Usage != want {
		t.Errorf("usage %+v, want %+v", res.Usage, want)
	}
	// A turn that did not finish cost what it cost.
	if res, _, _, err := replay(t, Maki, "maki-0.8.2-max-tokens"); err == nil || res.Usage.OutputTokens != 40 {
		t.Errorf("a reply that was cut off: usage %+v, %v", res.Usage, err)
	}
	// No provider in the recorded streams reports a cache write.
	lines, _ := loadFixture(t, "maki-0.8.2-turn")
	p := makiAdapter{}.newParser(func(Event) {}, nil, 0)
	for _, l := range lines {
		p.line([]byte(strings.Replace(string(l), `"cache_creation_input_tokens":0`, `"cache_creation_input_tokens":512`, 1)))
	}
	if res, err := p.finish(0, ""); err != nil || res.Usage.CacheWriteTokens != 512 {
		t.Errorf("a cache write of 512: usage %+v, %v", res.Usage, err)
	}
}

// A call that maki refuses is logged as an error, once, with the reason and
// without maki's advice to the model.
func TestMakiDenial(t *testing.T) {
	_, events, _, err := replay(t, Maki, "maki-0.8.2-denied")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := kinds(events), []string{KindToolCall, KindError, KindText, KindUsage, KindDone}; !slices.Equal(got, want) {
		t.Fatalf("events %v, want %v", got, want)
	}
	got := events[1]
	if got.Time.IsZero() {
		t.Error("the denial has no time")
	}
	got.Time = time.Time{}
	want := Event{Kind: KindError, Tool: "bash", Lang: "bash",
		Text: "permission denied: `bash` (git push origin main): deny rule `git push*` for `bash` in the permissions config."}
	if got != want {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

// A command's own output is never a denial, whatever its first words.
func TestMakiOutputThatReadsLikeADenial(t *testing.T) {
	lines, _ := loadFixture(t, "maki-0.8.2-denied")
	var events []Event
	p := makiAdapter{}.newParser(func(e Event) { events = append(events, e) }, nil, 0)
	n := 0
	for _, l := range lines {
		s := strings.Replace(string(l), `,"is_error":true}`, "}", 1)
		if s != string(l) {
			n++
		}
		p.line([]byte(s))
	}
	if got, want := kinds(events), []string{KindToolCall, KindToolResult, KindText}; n != 1 || !slices.Equal(got, want) {
		t.Errorf("%d results changed, events %v, want 1 and %v", n, got, want)
	}
}

// A command that fails is a result, marked as an error.
func TestMakiFailedCommand(t *testing.T) {
	_, events, _, err := replay(t, Maki, "maki-0.8.2-failed-command")
	if err != nil {
		t.Fatal(err)
	}
	if e := events[1]; e.Kind != KindToolResult || e.Tool != "bash" || !strings.HasPrefix(e.Text, "error: err") {
		t.Errorf("event %+v", e)
	}
}

// The script that code_execution runs is shown as the Python it is.
func TestMakiScript(t *testing.T) {
	_, events, _, err := replay(t, Maki, "maki-0.8.2-code")
	if err != nil {
		t.Fatal(err)
	}
	e := events[0]
	const first = "content = await read(path='words.txt', offset=1, limit=0)"
	if e.Kind != KindToolCall || e.Tool != "code_execution" || e.Lang != "python" ||
		!strings.HasPrefix(e.Text, first+" lines = ") || !strings.HasPrefix(e.Input, first+"\nlines = ") {
		t.Errorf("kind %q, tool %q, lang %q\ntext  %q\ninput %q", e.Kind, e.Tool, e.Lang, e.Text, e.Input)
	}
	// Another tool's code may be in any language.
	other := makiCall(makiBlock{Name: "db__run", Input: map[string]any{"code": "select 1"}})
	if other.Lang != "" || other.Text != `{"code":"select 1"}` {
		t.Errorf("another tool's code: lang %q, text %q", other.Lang, other.Text)
	}
}

// What woke the model is in the log, before what it then wrote.
func TestMakiShowsANotice(t *testing.T) {
	_, events, _, err := replay(t, Maki, "maki-0.8.2-background")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := kinds(events), []string{KindToolCall, KindToolResult, KindText, KindNotice, KindText, KindUsage, KindDone}; !slices.Equal(got, want) || events[3].Text != "Background bash finished" {
		t.Errorf("events %v, want %v; the notice says %q", got, want, events[3].Text)
	}
}

// maki tries a failed model call again, for some failures without limit. A
// person has to see that, or a turn that is stuck looks like one that works.
func TestMakiShowsEachRetry(t *testing.T) {
	_, events, _, _ := replay(t, Maki, "maki-0.8.2-error-429")
	var got []string
	for _, e := range events {
		if e.Kind == KindNotice {
			got = append(got, e.Text)
		}
	}
	if want := []string{"a model call failed (Rate limited): retry 1 in 0s", "a model call failed (Rate limited): retry 2 in 0s"}; !slices.Equal(got, want) {
		t.Errorf("notices %q, want %q", got, want)
	}
}

// maki colors its errors even when no terminal reads them. A person reads them
// in kingpin's, where the codes would show.
func TestMakiErrorsLoseTheirColors(t *testing.T) {
	_, meta := loadFixture(t, "maki-0.8.2-unknown-session")
	if !strings.Contains(meta.Stderr, "\x1b[") {
		t.Fatalf("the fixture's stderr has no color: %q", meta.Stderr)
	}
	_, _, _, err := replay(t, Maki, "maki-0.8.2-unknown-session")
	if err == nil || strings.Contains(err.Error(), "\x1b") || !strings.Contains(err.Error(), "✖ not found: ") {
		t.Errorf("error %q", err)
	}
}
