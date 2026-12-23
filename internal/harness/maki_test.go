package harness

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jvinet/kingpin/internal/status"
)

// The result record's text runs the model's messages together, so the reply is
// built from the assistant records.
func TestMakiReply(t *testing.T) {
	const done = "```json\n{\"status\": \"done\"}\n```"
	for _, c := range []struct{ name, fixture, want string }{
		{"a reply cut at the output limit is whole, and what came before a tool call is left out", "maki-0.8.2-cut-reply", "It printedone.\n\n" + done},
		{"so is a message that was cut before a tool call", "maki-0.8.2-cut-then-call", "It printed one.\n\n" + done},
		{"a subagent's words are not the reply", "maki-0.8.2-subagent", "The subagent ran `echo from-subagent` and reported the output \"from-subagent\".\n\n" + done},
		{"a woken model's reply replaces what it said before", "maki-0.8.2-background", "The background command printed background-done.\n\n" + done},
		{"a woken model that says nothing leaves its reply standing", "maki-0.8.2-wake-call-silence", "The command runs in the background.\n\n" + done},
		{"a reply after a stop hook replaces the one before it", "maki-0.8.2-stop-hook", "Checked: all of it is done.\n\n" + done},
		{"two blocks of one message are apart", "maki-0.8.2-text-blocks", "The work is done.\n" + done},
	} {
		t.Run(c.name, func(t *testing.T) {
			res, _, _, err := replay(t, Maki, c.fixture)
			if err != nil {
				t.Fatal(err)
			}
			if res.Text != c.want {
				t.Errorf("reply %q\nwant  %q", res.Text, c.want)
			}
			if r, err := status.Parse(res.Text); err != nil || r.Name != "done" {
				t.Errorf("the reply's status: %q, %v", r.Name, err)
			}
		})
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
