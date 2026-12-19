package console

import (
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jvinet/kingpin/internal/flow"
	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/profile"
)

var (
	sgr = regexp.MustCompile(`\x1b\[([0-9;]*)m`)
	at  = time.Date(2026, 12, 7, 12, 54, 53, 0, time.Local)
)

// samples are events of every shape the console prints.
func samples() []harness.Event {
	used := &harness.Usage{InputTokens: 1500, OutputTokens: 20, CostUSD: 0.5}
	es := []harness.Event{
		{Kind: flow.KindLoop, Text: "loop started (pid 7) at step check-fix, round 2"},
		{Kind: flow.KindStep, Text: flow.StepClarify},
		{Kind: flow.KindTurn, Role: profile.Lead, Turn: 1, Text: "Clarify: read the issue and the code, change nothing, and end with your plan (ready) or questions"},
		{Kind: flow.KindTurn, Role: profile.Sidekick, Turn: 4, Text: "brief 2 from the lead"},
		{Kind: flow.KindTurn, Role: profile.Reviewer, Turn: 5, Text: "review round 3 of https://github.com/o/r/pull/9"},
		{Kind: harness.KindToolCall, Role: profile.Lead, Tool: "Bash", Text: "git log --oneline -3"},
		{Kind: harness.KindToolResult, Role: profile.Lead, Text: "90ad92df9 fix(go): split (+48 lines)"},
		{Kind: harness.KindText, Role: profile.Lead, Text: "Reading the code before planning."},
		{Kind: flow.KindTurnEnd, Role: profile.Lead, Turn: 1, Text: "finished", Usage: used},
		{Kind: flow.KindTurnEnd, Role: profile.Sidekick, Turn: 4, Text: "failed: exit status 1"},
		{Kind: flow.KindTurnEnd, Role: profile.Lead, Turn: 6, Text: "stopped by a person (ctrl-c)"},
		{Kind: flow.KindStatus, Role: profile.Lead, Turn: 1, Text: "ready"},
		{Kind: flow.KindPlan, Role: profile.Lead, Turn: 1, Text: "sidekick: probe.sh's scratch directory, and its tests"},
		{Kind: flow.KindPlan, Role: profile.Lead, Turn: 1, Text: "lead: the skills' paths (a brief would be longer than the change)"},
		{Kind: flow.KindChecks, Text: "checks on 90ad92d: 2 pass, 1 fail, 1 pending (failing: lint)"},
		{Kind: flow.KindCheck, Text: "check test: make check, on 90ad92d"},
		{Kind: flow.KindCheck, Tool: flow.CheckPassed, Text: "check test: pass after 3m12s"},
		{Kind: flow.KindCheck, Tool: flow.CheckFailed, Text: "check local/lint: fail (exit 2) after 41s; log: /r/checks/90ad92d/lint.log\nline 1\nline 2 pass fail"},
		{Kind: flow.KindVerdict, Text: "round 1: needs-work (1 finding blocking; checks: 3 pass)"},
		{Kind: flow.KindVerdict, Text: "round 2: ready-to-merge (0 findings blocking; checks: 3 pass)"},
		{Kind: harness.KindUsage, Role: profile.Reviewer, Usage: used},
		{Kind: flow.KindWarning, Text: "the sidekick's reply had no status"},
		{Kind: flow.KindStopped, Text: "max rounds reached (kingpin resume goes on)"},
		{Kind: flow.KindDismissed, Text: "a person dismissed R1-F1 [med], which the lead rejected in its fix of round 1's findings"},
		{Kind: harness.KindError, Role: profile.Lead, Text: "429 rate limited"},
		{Kind: harness.KindNotice, Role: profile.Lead, Tool: "Bash", Text: "asked to resend: no verdict · Bash: gh pr checks 9"},
		{Kind: flow.KindEnded, Text: "ready"},
		{Kind: flow.KindSteer, Role: profile.Lead, Tool: flow.SteerWaits, Text: "use the fixture"},
		{Kind: flow.KindAnswers, Role: profile.Lead, Tool: flow.AnsweredByPerson, Text: "question set 2 answered"},
		{Kind: flow.KindQuestions, Role: profile.Lead, Text: "1. Which?\n   A. a\n   B. b"},
		{Kind: flow.KindTakeover, Role: profile.Lead, Text: "back from the takeover"},
	}
	for i := range es {
		es[i].Time = at
	}
	return es
}

// codes are a style's SGR parameters.
func codes(s Style) []string { return strings.Split(ansiCode[s], ";") }

// styleOf returns the SGR parameters of the first place word is painted on
// its own in line, or nil.
func styleOf(line, word string) []string {
	m := regexp.MustCompile(`\x1b\[([0-9;]*)m` + regexp.QuoteMeta(word) + `\x1b\[0m`).FindStringSubmatch(line)
	if m == nil {
		return nil
	}
	return strings.Split(m[1], ";")
}

// render renders the one sample of kind whose text holds text.
func render(t *testing.T, kind, text string) string {
	t.Helper()
	for _, e := range samples() {
		if e.Kind == kind && strings.Contains(Render(e, 0, false), text) {
			return Render(e, 0, true)
		}
	}
	t.Fatalf("no %s sample holds %q", kind, text)
	return ""
}

// Styles change no character of a line, and every style a line opens it
// closes, so none runs on into the next line or the prompt.
func TestColorChangesNoCharacter(t *testing.T) {
	for _, e := range samples() {
		for _, width := range []int{0, 60} {
			plain, colored := Render(e, width, false), Render(e, width, true)
			if got := sgr.ReplaceAllString(colored, ""); got != plain {
				t.Errorf("%s, width %d: without its styles, the line is\n%q, not\n%q", e.Kind, width, got, plain)
			}
			if strings.Contains(plain, "\x1b") || !strings.Contains(colored, "\x1b[") {
				t.Errorf("%s: plain %q, colored %q", e.Kind, plain, colored)
			}
			for _, line := range strings.Split(colored, "\n") {
				open := false
				for _, m := range sgr.FindAllStringSubmatch(line, -1) {
					if m[1] == "0" {
						open = false
						continue
					}
					if open {
						t.Errorf("%s: a style opens inside another: %q", e.Kind, line)
					}
					open = true
				}
				if open {
					t.Errorf("%s: a style runs past the end of the line: %q", e.Kind, line)
				}
			}
		}
	}
}

func TestEachRoleHasItsOwnColor(t *testing.T) {
	seen := map[string]string{}
	for _, role := range []string{"", profile.Lead, profile.Sidekick, profile.Reviewer} {
		name := role
		if name == "" {
			name = "kingpin"
		}
		line := Render(harness.Event{Time: at, Role: role, Kind: harness.KindText, Text: "x"}, 0, true)
		style := strings.Join(styleOf(line, name), ";")
		if style == "" {
			t.Fatalf("%s is not colored: %q", name, line)
		}
		if other, ok := seen[style]; ok {
			t.Errorf("%s and %s have the same color", name, other)
		}
		seen[style] = name
	}
}

// The kinds a run prints most each look different, and trouble is red or
// yellow.
func TestKindColumn(t *testing.T) {
	seen := map[string]string{}
	for _, kind := range []string{flow.KindLoop, flow.KindStep, flow.KindTurn, harness.KindToolCall, harness.KindText} {
		e := harness.Event{Time: at, Kind: kind, Tool: "Bash", Turn: 1, Text: "x"}
		style := strings.Join(styleOf(Render(e, 0, true), Tag(e)), ";")
		if style == "" {
			t.Fatalf("%s is not styled", Tag(e))
		}
		if other, ok := seen[style]; ok {
			t.Errorf("%s and %s look the same", Tag(e), other)
		}
		seen[style] = Tag(e)
	}
	for kind, color := range map[string]Style{harness.KindError: StyleRed, flow.KindStopped: StyleRed, flow.KindWarning: StyleYellow, flow.KindQuestions: StyleYellow} {
		e := harness.Event{Time: at, Kind: kind, Text: "x"}
		if style := styleOf(Render(e, 0, true), Tag(e)); !slices.Contains(style, ansiCode[color]) {
			t.Errorf("%s is %v, not %s", Tag(e), style, ansiCode[color])
		}
	}
	// A notice is no failure, so it does not look like one.
	if style := styleOf(render(t, harness.KindNotice, "asked to resend"), "notice"); !slices.Equal(style, codes(StyleDim)) {
		t.Errorf("a notice is %v, not dim", style)
	}
	start, end := render(t, flow.KindTurn, "Clarify:"), render(t, flow.KindTurnEnd, "finished")
	if a, b := styleOf(start, "turn"), styleOf(end, "turn"); a == nil || !slices.Equal(a, b) {
		t.Errorf("a turn's start is %v and its end %v", a, b)
	}
	if style := styleOf(start, "12:54:53"); !slices.Equal(style, codes(StyleDim)) {
		t.Errorf("the clock is %v, not dim", style)
	}
}

// A reopen is tagged REOPEN, and looks as the run's end does: both change
// what the run is, not what a worker does.
func TestAReopenLooksLikeTheEnd(t *testing.T) {
	re := harness.Event{Time: at, Kind: flow.KindReopened, Text: "a person picked R2-F1 [low] from round 2's review"}
	end := harness.Event{Time: at, Kind: flow.KindEnded, Text: "ready to merge"}
	if a, b := styleOf(Render(re, 0, true), "REOPEN"), styleOf(Render(end, 0, true), "END"); a == nil || !slices.Equal(a, b) {
		t.Errorf("REOPEN is %v and END %v:\n%q", a, b, Render(re, 0, true))
	}
}

// A dismissal is tagged DISMISS, and looks as the run's end does.
func TestADismissalLooksLikeTheEnd(t *testing.T) {
	dis := harness.Event{Time: at, Kind: flow.KindDismissed, Text: "a person dismissed R1-F1 [med], which the lead rejected in its fix of round 1's findings"}
	end := harness.Event{Time: at, Kind: flow.KindEnded, Text: "ready to merge"}
	if a, b := styleOf(Render(dis, 0, true), "DISMISS"), styleOf(Render(end, 0, true), "END"); a == nil || !slices.Equal(a, b) {
		t.Errorf("DISMISS is %v and END is %v:\n%q", a, b, Render(dis, 0, true))
	}
}

// A span that starts inside an earlier one is left out, rather than
// printing its text twice.
func TestPaintSpans(t *testing.T) {
	got := paintSpans("abcdef", []span{{0, 4, StyleBold}, {2, 6, StyleDim}, {4, 5, StyleRed}}, ANSI)
	if want := "\x1b[1mabcd\x1b[0m\x1b[31me\x1b[0mf"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestMarks(t *testing.T) {
	step := styleOf(render(t, flow.KindStep, "clarify"), "step")
	for _, c := range []struct {
		kind, sample, word string
		want               []string
	}{
		{flow.KindStep, "clarify", "clarify", step},
		{flow.KindLoop, "at step", "check-fix", step},
		{flow.KindLoop, "at step", "round 2", codes(StyleBold)},
		{flow.KindTurn, "Clarify:", "turn 1:", codes(StyleBold)},
		{flow.KindTurn, "Clarify:", "Clarify:", step},
		{flow.KindTurn, "brief 2", "brief 2", codes(StyleBold)},
		{flow.KindTurn, "review round", "round 3", codes(StyleBold)},
		{harness.KindToolCall, "git log", "Bash:", codes(StyleBold)},
		{harness.KindToolResult, "90ad92df9", "90ad92df9 fix(go): split (+48 lines)", codes(StyleDim)},
		{flow.KindTurnEnd, "finished", "turn 1", codes(StyleBold)},
		{flow.KindTurnEnd, "finished", "finished", codes(StyleGreen)},
		{flow.KindTurnEnd, "finished", "· 1.5k in, 20 out, $0.50", codes(StyleDim)},
		{flow.KindTurnEnd, "failed", "failed", codes(StyleRed)},
		{flow.KindTurnEnd, "stopped", "stopped", codes(StyleYellow)},
		{flow.KindStatus, "ready", "ready", codes(StyleBold)},
		{flow.KindPlan, "sidekick: probe.sh", "plan", codes(StyleBold)},
		{flow.KindPlan, "sidekick: probe.sh", "sidekick:", codes(StyleMagenta)},
		{flow.KindPlan, "lead: the skills'", "lead:", codes(StyleCyan)},
		{flow.KindChecks, "checks on", "2 pass", codes(StyleGreen)},
		{flow.KindChecks, "checks on", "1 fail", codes(StyleRed)},
		{flow.KindChecks, "checks on", "1 pending", codes(StyleYellow)},
		{flow.KindCheck, "pass after", "pass", codes(StyleGreen)},
		{flow.KindCheck, "fail (exit 2)", "fail", codes(StyleRed)},
		{flow.KindVerdict, "needs-work", "round 1", codes(StyleBold)},
		{flow.KindVerdict, "needs-work", "needs-work", codes(StyleAsk)},
		{flow.KindVerdict, "needs-work", "3 pass", codes(StyleGreen)},
		{flow.KindVerdict, "ready-to-merge", "ready-to-merge", step},
		{harness.KindUsage, "1.5k in", "1.5k in, 20 out, $0.50", codes(StyleDim)},
	} {
		line := render(t, c.kind, c.sample)
		if got := styleOf(line, c.word); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q is styled %v, want %v:\n%q", c.kind, c.word, got, c.want, line)
		}
	}
}

// A worker's words are never marked, even where they hold the words that
// kingpin's own lines mark. A person's are painted whole in the person's
// style, with no word in them marked either.
func TestTheirWordsAreNotMarked(t *testing.T) {
	text := "turn 2: Clarify: at step fix, round 3, brief 4, 3 pass, needs-work, finished"
	for _, e := range []harness.Event{
		{Kind: harness.KindText, Role: profile.Lead, Text: text},
		{Kind: harness.KindError, Role: profile.Sidekick, Text: text},
		{Kind: flow.KindPlan, Role: profile.Lead, Text: "sidekick: " + text},
	} {
		e.Time = at
		if line := Render(e, 0, true); !strings.HasSuffix(line, text) {
			t.Errorf("%s: %q", e.Kind, line)
		}
	}
	e := harness.Event{Time: at, Kind: flow.KindSteer, Role: profile.Lead, Tool: flow.SteerWaits, Text: text}
	if line := Render(e, 0, true); !strings.HasSuffix(line, ANSI(text, StylePerson)) {
		t.Errorf("a person's words: %q", line)
	}
}

// A person's rows stand out among the workers': the role column says
// person, and the tag and the person's words are in the person's style,
// after kingpin's note, dim, on whom a message was for and what it did.
// Answers are a person's only when a person gave them: kingpin answers a
// set itself in an unattended run, and an event logged before the answers
// said who gave them is left as it was.
func TestAPersonsRowsStandOut(t *testing.T) {
	steer := func(tool string) harness.Event {
		return harness.Event{Time: at, Kind: flow.KindSteer, Role: profile.Sidekick, Tool: tool, Text: "use the  fixture"}
	}
	answers := func(by string) harness.Event {
		return harness.Event{Time: at, Kind: flow.KindAnswers, Role: profile.Lead, Tool: by, Text: "question set 2 answered"}
	}
	person := codes(StylePerson)
	for _, c := range []struct {
		e     harness.Event
		plain string
		note  string // kingpin's note, dim, or ""
		words string // what is in the person's style after the tag
	}{
		{steer(flow.SteerWaits), "12:54:53 person   steer   for the sidekick's next turn: use the fixture", "for the sidekick's next turn:", "use the fixture"},
		{steer(flow.SteerStopped), "12:54:53 person   steer   stopped the sidekick's turn: use the fixture", "stopped the sidekick's turn:", "use the fixture"},
		{steer(flow.SteerContinues), "12:54:53 person   steer   continues the sidekick's turn: use the fixture", "continues the sidekick's turn:", "use the fixture"},
		{steer(flow.SteerQueued), "12:54:53 person   steer   queued for the sidekick: use the fixture", "queued for the sidekick:", "use the fixture"},
		{steer("a word from a later kingpin"), "12:54:53 person   steer   for the sidekick (a word from a later kingpin): use the fixture", "for the sidekick (a word from a later kingpin):", "use the fixture"},
		{answers(flow.AnsweredByPerson), "12:54:53 person   answers question set 2 answered", "", "question set 2 answered"},
	} {
		line := Render(c.e, 0, true)
		if got := Render(c.e, 0, false); got != c.plain {
			t.Errorf("%s %q: the line is\n%q, want\n%q", c.e.Kind, c.e.Tool, got, c.plain)
		}
		for _, w := range []struct{ word, what string }{{Person, "who"}, {Tag(c.e), "the tag"}, {c.words, "the words"}} {
			if got := styleOf(line, w.word); !slices.Equal(got, person) {
				t.Errorf("%s %q: %s, %q, is styled %v, want the person's %v:\n%q", c.e.Kind, c.e.Tool, w.what, w.word, got, person, line)
			}
		}
		if c.note != "" {
			if got := styleOf(line, c.note); !slices.Equal(got, codes(StyleDim)) {
				t.Errorf("%s %q: the note %q is styled %v, want dim:\n%q", c.e.Kind, c.e.Tool, c.note, got, line)
			}
		}
	}
	// A note cut short by the width has no words after it: it is dim to
	// its end.
	if line := Render(steer(flow.SteerWaits), 40, true); !strings.HasSuffix(line, ANSI("for the sidekick's …", StyleDim)) {
		t.Errorf("a note cut short: %q", line)
	}
	for _, by := range []string{flow.AnsweredByKingpin, ""} {
		e := answers(by)
		if line := Render(e, 0, true); ByPerson(e) || styleOf(line, Person) != nil || styleOf(line, profile.Lead) == nil ||
			!strings.HasSuffix(line, "question set 2 answered") {
			t.Errorf("answers by %q are shown as a person's: %q", by, line)
		}
	}
}

func TestTheConsoleColorsOnlyWhenTold(t *testing.T) {
	for _, color := range []bool{false, true} {
		r := newRig(t)
		r.c.color = color
		r.event(harness.KindText, profile.Lead)
		if got := strings.Contains(r.out.String(), "\x1b["); got != color {
			t.Errorf("color %v: styles printed %v: %q", color, got, r.out.String())
		}
	}
}

// Text is an event's whole text, one line, with the same characters painted
// or not; a question set keeps its lines, and an empty done shows nothing.
func TestText(t *testing.T) {
	long := strings.Repeat("word ", 300)
	e := harness.Event{Time: at, Kind: harness.KindToolCall, Role: profile.Lead, Tool: "Bash", Text: long + "\n  end"}
	plain, ok := Text(e, Plain)
	if want := "Bash: " + strings.TrimSpace(long) + " end"; !ok || plain != want {
		t.Errorf("Text is %d runes (ok %v), want the whole %d", len([]rune(plain)), ok, len([]rune(want)))
	}
	if colored, _ := Text(e, ANSI); sgr.ReplaceAllString(colored, "") != plain || !strings.Contains(colored, "\x1b[") {
		t.Errorf("painted: %q", colored)
	}
	q, _ := Text(harness.Event{Time: at, Kind: flow.KindQuestions, Role: profile.Lead, Text: "1. Which?\n   A. a\n   B. b"}, Plain)
	if want := "the lead asks:\n    1. Which?\n       A. a\n       B. b"; q != want {
		t.Errorf("questions: %q, want %q", q, want)
	}
	if s, ok := Text(harness.Event{Time: at, Kind: harness.KindDone}, Plain); ok || s != "" {
		t.Errorf("an empty done shows %q (ok %v)", s, ok)
	}
}

func TestACheckStartIsNotMarked(t *testing.T) {
	text := "check test: pass after 1s fail (x), on 90ad92d"
	e := harness.Event{Time: at, Kind: flow.KindCheck, Text: text}
	if line := Render(e, 0, true); !strings.HasSuffix(line, text) {
		t.Errorf("check start event: %q", line)
	}
}

func TestACheckRendersItsFirstLine(t *testing.T) {
	var e harness.Event
	for _, s := range samples() {
		if s.Kind == flow.KindCheck && s.Tool == flow.CheckFailed {
			e = s
			break
		}
	}
	if e.Kind == "" {
		t.Fatal("no failing check sample")
	}
	first := "check local/lint: fail (exit 2) after 41s; log: /r/checks/90ad92d/lint.log"
	line := Render(e, 0, false)
	if !strings.HasSuffix(line, first) {
		t.Errorf("Render = %q, want it to end with %q", line, first)
	}
	if strings.Contains(line, "line 1") || strings.Contains(line, "\n") {
		t.Errorf("Render row holds more than the first line: %q", line)
	}
	text, ok := Text(e, Plain)
	if !ok || text != first {
		t.Errorf("Text = %q, %v; want %q, true", text, ok, first)
	}
}
