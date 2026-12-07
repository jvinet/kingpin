package console

import (
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/pinpredict/kingpin/internal/flow"
	"github.com/pinpredict/kingpin/internal/harness"
	"github.com/pinpredict/kingpin/internal/profile"
)

// ANSI styles, as SGR parameters. The colors are the terminal's own 16, which
// its theme keeps readable on a dark or a light background.
const (
	styleBold    = "1"
	styleDim     = "2"
	styleRed     = "31"
	styleGreen   = "32"
	styleYellow  = "33"
	styleBlue    = "34"
	styleMagenta = "35"
	styleCyan    = "36"

	styleStep  = styleBold + ";" + styleGreen  // a step, and a ready verdict
	styleAsk   = styleBold + ";" + styleYellow // the run needs a person, or more work
	styleAlarm = styleBold + ";" + styleRed    // an error, or a stopped run
)

// roleStyle colors the role column: each role has its own color.
var roleStyle = map[string]string{
	"kingpin":        styleBlue,
	profile.Lead:     styleCyan,
	profile.Sidekick: styleMagenta,
	profile.Reviewer: styleYellow,
}

// kindStyle styles the kind column: the steps and the turns stand out, a
// tool's output and the bookkeeping recede, and trouble is red or yellow.
var kindStyle = map[string]string{
	flow.KindLoop:          styleDim,
	flow.KindStep:          styleStep,
	flow.KindTurn:          styleBold,
	flow.KindTurnEnd:       styleBold,
	harness.KindText:       styleGreen,
	harness.KindToolCall:   styleBlue,
	harness.KindToolResult: styleDim,
	harness.KindUsage:      styleDim,
	flow.KindStatus:        styleBold,
	flow.KindVerdict:       styleBold,
	flow.KindQuestions:     styleAsk,
	flow.KindWarning:       styleYellow,
	flow.KindRejected:      styleYellow,
	harness.KindError:      styleAlarm,
	flow.KindStopped:       styleAlarm,
	flow.KindEnded:         styleBold,
}

// wordStyle colors an outcome by what it means: how a turn ended, a
// verdict, and the checks' counts.
var wordStyle = map[string]string{
	"finished":       styleGreen,
	"stopped":        styleYellow,
	"failed":         styleRed,
	"ready-to-merge": styleStep,
	"needs-work":     styleAsk,
	"pass":           styleGreen,
	"pending":        styleYellow,
	"fail":           styleRed,
	"cancel":         styleRed,
}

var (
	turnStart  = regexp.MustCompile(`^(turn \d+:)(?: ([A-Z][a-z-]*:))?`)
	turnEnd    = regexp.MustCompile(`^(turn \d+) (finished|stopped|failed)\b`)
	numbered   = regexp.MustCompile(`\b(?:round|brief) \d+`)
	atStep     = regexp.MustCompile(`\bat step ([a-z-]+)`)
	verdict    = regexp.MustCompile(`\b(ready-to-merge|needs-work)\b`)
	checkCount = regexp.MustCompile(`\b\d+ (?:pass|pending|fail|cancel)\b`)
)

// A span styles text[start:end], counted in bytes.
type span struct {
	start, end int
	style      string
}

// marks finds the words in a line's text that get a style of their own: a
// step, a turn and how it ended, a round or a brief, the tool a worker
// calls, a verdict and the checks' counts. A tool's output and usage are
// dimmed whole. A worker's own words are never marked, so a step's name or a
// number in what it says stays plain.
func marks(e harness.Event, text string) []span {
	var s []span
	add := func(re *regexp.Regexp, group int, style func(string) string) {
		for _, m := range re.FindAllStringSubmatchIndex(text, -1) {
			if a, b := m[2*group], m[2*group+1]; a >= 0 {
				s = append(s, span{a, b, style(text[a:b])})
			}
		}
	}
	fixed := func(style string) func(string) string { return func(string) string { return style } }
	byLastWord := func(m string) string { f := strings.Fields(m); return wordStyle[f[len(f)-1]] }
	switch e.Kind {
	case flow.KindStep:
		s = append(s, span{0, len(text), styleStep})
	case flow.KindLoop:
		add(atStep, 1, fixed(styleStep))
		add(numbered, 0, fixed(styleBold))
	case flow.KindTurn:
		add(turnStart, 1, fixed(styleBold))
		add(turnStart, 2, fixed(styleStep))
		add(numbered, 0, fixed(styleBold))
	case flow.KindTurnEnd:
		add(turnEnd, 1, fixed(styleBold))
		add(turnEnd, 2, byLastWord)
		if i := strings.LastIndex(text, " · "); i >= 0 && e.Usage != nil {
			s = append(s, span{i + 1, len(text), styleDim})
		}
	case harness.KindToolCall:
		if e.Tool != "" && strings.HasPrefix(text, e.Tool+":") {
			s = append(s, span{0, len(e.Tool) + 1, styleBold})
		}
	case harness.KindToolResult, harness.KindUsage:
		s = append(s, span{0, len(text), styleDim})
	case flow.KindStatus:
		s = append(s, span{0, len(text), styleBold})
	case flow.KindVerdict:
		add(numbered, 0, fixed(styleBold))
		add(verdict, 1, byLastWord)
		add(checkCount, 0, byLastWord)
	case flow.KindChecks:
		add(checkCount, 0, byLastWord)
	}
	sort.SliceStable(s, func(i, j int) bool { return s[i].start < s[j].start })
	return s
}

// paint wraps s in a style, and resets it after, so that no style runs on
// into the next column, the next line or the prompt.
func paint(s, style string) string {
	if style == "" || s == "" {
		return s
	}
	return "\033[" + style + "m" + s + "\033[0m"
}

// pad fills a painted column out to n runes of the plain text it shows.
func pad(painted, plain string, n int) string {
	return painted + strings.Repeat(" ", max(n-utf8.RuneCountInString(plain), 0))
}

// paintSpans paints text's spans, which marks returns in order; a span that
// starts inside an earlier one is left out.
func paintSpans(text string, spans []span) string {
	var b strings.Builder
	at := 0
	for _, sp := range spans {
		if sp.start < at {
			continue
		}
		b.WriteString(text[at:sp.start])
		b.WriteString(paint(text[sp.start:sp.end], sp.style))
		at = sp.end
	}
	b.WriteString(text[at:])
	return b.String()
}
