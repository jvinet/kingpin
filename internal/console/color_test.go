package console

import (
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pinpredict/kingpin/internal/flow"
	"github.com/pinpredict/kingpin/internal/harness"
	"github.com/pinpredict/kingpin/internal/profile"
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
		{Kind: flow.KindChecks, Text: "checks on 90ad92d: 2 pass, 1 fail, 1 pending (failing: lint)"},
		{Kind: flow.KindVerdict, Text: "round 1: needs-work (1 finding blocking; checks: 3 pass)"},
		{Kind: flow.KindVerdict, Text: "round 2: ready-to-merge (0 findings blocking; checks: 3 pass)"},
		{Kind: harness.KindUsage, Role: profile.Reviewer, Usage: used},
		{Kind: flow.KindWarning, Text: "the sidekick's reply had no status"},
		{Kind: flow.KindStopped, Text: "max rounds reached (kingpin resume goes on)"},
		{Kind: harness.KindError, Role: profile.Lead, Text: "429 rate limited"},
		{Kind: flow.KindEnded, Text: "ready"},
		{Kind: flow.KindSteer, Role: profile.Lead, Tool: "waits for its next turn", Text: "use the fixture"},
		{Kind: flow.KindQuestions, Role: profile.Lead, Text: "1. Which?\n   Options: a | b"},
		{Kind: flow.KindTakeover, Role: profile.Lead, Text: "back from the takeover"},
	}
	for i := range es {
		es[i].Time = at
	}
	return es
}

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
		style := strings.Join(styleOf(Render(e, 0, true), tag(e)), ";")
		if style == "" {
			t.Fatalf("%s is not styled", tag(e))
		}
		if other, ok := seen[style]; ok {
			t.Errorf("%s and %s look the same", tag(e), other)
		}
		seen[style] = tag(e)
	}
	for kind, color := range map[string]string{harness.KindError: styleRed, flow.KindStopped: styleRed, flow.KindWarning: styleYellow, flow.KindQuestions: styleYellow} {
		e := harness.Event{Time: at, Kind: kind, Text: "x"}
		if style := styleOf(Render(e, 0, true), tag(e)); !slices.Contains(style, color) {
			t.Errorf("%s is %v, not %s", tag(e), style, color)
		}
	}
	start, end := render(t, flow.KindTurn, "Clarify:"), render(t, flow.KindTurnEnd, "finished")
	if a, b := styleOf(start, "turn"), styleOf(end, "turn"); a == nil || !slices.Equal(a, b) {
		t.Errorf("a turn's start is %v and its end %v", a, b)
	}
	if style := styleOf(start, "12:54:53"); !slices.Equal(style, []string{styleDim}) {
		t.Errorf("the clock is %v, not dim", style)
	}
}

// A span that starts inside an earlier one is left out, rather than
// printing its text twice.
func TestPaintSpans(t *testing.T) {
	got := paintSpans("abcdef", []span{{0, 4, styleBold}, {2, 6, styleDim}, {4, 5, styleRed}})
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
		{flow.KindLoop, "at step", "round 2", []string{styleBold}},
		{flow.KindTurn, "Clarify:", "turn 1:", []string{styleBold}},
		{flow.KindTurn, "Clarify:", "Clarify:", step},
		{flow.KindTurn, "brief 2", "brief 2", []string{styleBold}},
		{flow.KindTurn, "review round", "round 3", []string{styleBold}},
		{harness.KindToolCall, "git log", "Bash:", []string{styleBold}},
		{harness.KindToolResult, "90ad92df9", "90ad92df9 fix(go): split (+48 lines)", []string{styleDim}},
		{flow.KindTurnEnd, "finished", "turn 1", []string{styleBold}},
		{flow.KindTurnEnd, "finished", "finished", []string{styleGreen}},
		{flow.KindTurnEnd, "finished", "· 1.5k in, 20 out, $0.50", []string{styleDim}},
		{flow.KindTurnEnd, "failed", "failed", []string{styleRed}},
		{flow.KindTurnEnd, "stopped", "stopped", []string{styleYellow}},
		{flow.KindStatus, "ready", "ready", []string{styleBold}},
		{flow.KindChecks, "checks on", "2 pass", []string{styleGreen}},
		{flow.KindChecks, "checks on", "1 fail", []string{styleRed}},
		{flow.KindChecks, "checks on", "1 pending", []string{styleYellow}},
		{flow.KindVerdict, "needs-work", "round 1", []string{styleBold}},
		{flow.KindVerdict, "needs-work", "needs-work", []string{styleBold, styleYellow}},
		{flow.KindVerdict, "needs-work", "3 pass", []string{styleGreen}},
		{flow.KindVerdict, "ready-to-merge", "ready-to-merge", step},
		{harness.KindUsage, "1.5k in", "1.5k in, 20 out, $0.50", []string{styleDim}},
	} {
		line := render(t, c.kind, c.sample)
		if got := styleOf(line, c.word); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q is styled %v, want %v:\n%q", c.kind, c.word, got, c.want, line)
		}
	}
}

// A worker's words, and a person's, are never marked, even where they hold
// the words that kingpin's own lines mark.
func TestTheirWordsAreNotMarked(t *testing.T) {
	text := "turn 2: Clarify: at step fix, round 3, brief 4, 3 pass, needs-work, finished"
	for _, e := range []harness.Event{
		{Kind: harness.KindText, Role: profile.Lead, Text: text},
		{Kind: flow.KindSteer, Role: profile.Lead, Tool: "waits for its next turn", Text: text},
		{Kind: harness.KindError, Role: profile.Sidekick, Text: text},
	} {
		e.Time = at
		if line := Render(e, 0, true); !strings.HasSuffix(line, text) {
			t.Errorf("%s: %q", e.Kind, line)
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
