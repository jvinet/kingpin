package console

import (
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/jvinet/kingpin/internal/flow"
	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/profile"
)

// Style is how a piece of a line is shown, named for the terminal's 16
// colors. A Painter shows it: ANSI in the terminal's own colors, which its
// theme keeps readable on a dark or a light background, and the TUI in its
// theme's.
type Style uint8

// The styles a line uses.
const (
	StyleNone Style = iota
	StyleBold
	StyleDim
	StyleRed
	StyleGreen
	StyleYellow
	StyleBlue
	StyleMagenta
	StyleCyan
	StyleStep  // bold green: a step, and a ready verdict
	StyleAsk   // bold yellow: the run needs a person, or more work
	StyleAlarm // bold red: an error, or a stopped run
	// StylePerson is what a person said to a worker: bold here, where the 16
	// colors have none to spare, and in a color of its own in the view.
	StylePerson
)

// Painter paints a piece of a line in a style.
type Painter func(text string, s Style) string

// Plain paints nothing.
func Plain(text string, _ Style) string { return text }

// ansiCode is each style's SGR parameters.
var ansiCode = map[Style]string{
	StyleBold:    "1",
	StyleDim:     "2",
	StyleRed:     "31",
	StyleGreen:   "32",
	StyleYellow:  "33",
	StyleBlue:    "34",
	StyleMagenta: "35",
	StyleCyan:    "36",
	StyleStep:    "1;32",
	StyleAsk:     "1;33",
	StyleAlarm:   "1;31",
	StylePerson:  "1",
}

// ANSI paints in the terminal's 16 colors, and resets the style after each
// piece, so that none runs on into the next column, the next line or the
// prompt.
func ANSI(text string, s Style) string {
	if s == StyleNone || text == "" {
		return text
	}
	return "\033[" + ansiCode[s] + "m" + text + "\033[0m"
}

// RoleStyle is the color of a role's name, or of kingpin's or a person's:
// each has its own.
func RoleStyle(role string) Style { return roleStyle[role] }

// TagStyle is the style of the tag that says what kind of event e is.
func TagStyle(e harness.Event) Style {
	if ByPerson(e) {
		return StylePerson
	}
	return kindStyle[e.Kind]
}

// roleStyle colors the role column: each role has its own color, and so do
// kingpin and a person.
var roleStyle = map[string]Style{
	"kingpin":        StyleBlue,
	Person:           StylePerson,
	profile.Lead:     StyleCyan,
	profile.Sidekick: StyleMagenta,
	profile.Reviewer: StyleYellow,
}

// kindStyle styles the kind column: the steps and the turns stand out, a
// tool's output and the bookkeeping recede, and trouble is red or yellow.
var kindStyle = map[string]Style{
	flow.KindLoop:          StyleDim,
	flow.KindStep:          StyleStep,
	flow.KindTurn:          StyleBold,
	flow.KindTurnEnd:       StyleBold,
	harness.KindText:       StyleGreen,
	harness.KindToolCall:   StyleBlue,
	harness.KindToolResult: StyleDim,
	harness.KindUsage:      StyleDim,
	flow.KindStatus:        StyleBold,
	flow.KindPlan:          StyleBold,
	flow.KindVerdict:       StyleBold,
	flow.KindQuestions:     StyleAsk,
	harness.KindNotice:     StyleDim,
	flow.KindWarning:       StyleYellow,
	flow.KindRejected:      StyleYellow,
	harness.KindError:      StyleAlarm,
	flow.KindStopped:       StyleAlarm,
	flow.KindEnded:         StyleBold,
	flow.KindReopened:      StyleBold,
	flow.KindDismissed:     StyleBold,
	flow.KindMerged:        StyleBold,
}

// wordStyle colors an outcome by what it means: how a turn ended, a
// verdict, and the checks' counts.
var wordStyle = map[string]Style{
	"finished":       StyleGreen,
	"stopped":        StyleYellow,
	"failed":         StyleRed,
	"ready-to-merge": StyleStep,
	"needs-work":     StyleAsk,
	"pass":           StyleGreen,
	"pending":        StyleYellow,
	"fail":           StyleRed,
	"cancel":         StyleRed,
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
	style      Style
}

// marks finds the words in a line's text that get a style of their own: a
// step, a turn and how it ended, a round or a brief, the tool a worker
// calls, who does a piece of the plan, a verdict, the checks' counts and how
// a check ended. A
// tool's output and usage are dimmed whole. A worker's own words are never
// marked, so a step's name or a number in what it says stays plain. A
// person's are painted whole in the person's style, and no word in them is
// marked either: what a person said stands out from what the workers say.
func marks(e harness.Event, text string) []span {
	var s []span
	add := func(re *regexp.Regexp, group int, style func(string) Style) {
		for _, m := range re.FindAllStringSubmatchIndex(text, -1) {
			if a, b := m[2*group], m[2*group+1]; a >= 0 {
				s = append(s, span{a, b, style(text[a:b])})
			}
		}
	}
	fixed := func(style Style) func(string) Style { return func(string) Style { return style } }
	byLastWord := func(m string) Style { f := strings.Fields(m); return wordStyle[f[len(f)-1]] }
	switch e.Kind {
	case flow.KindStep:
		s = append(s, span{0, len(text), StyleStep})
	case flow.KindLoop:
		add(atStep, 1, fixed(StyleStep))
		add(numbered, 0, fixed(StyleBold))
	case flow.KindTurn:
		add(turnStart, 1, fixed(StyleBold))
		add(turnStart, 2, fixed(StyleStep))
		add(numbered, 0, fixed(StyleBold))
	case flow.KindTurnEnd:
		add(turnEnd, 1, fixed(StyleBold))
		add(turnEnd, 2, byLastWord)
		if i := strings.LastIndex(text, " · "); i >= 0 && e.Usage != nil {
			s = append(s, span{i + 1, len(text), StyleDim})
		}
	case harness.KindToolCall:
		if e.Tool != "" && strings.HasPrefix(text, e.Tool+":") {
			s = append(s, span{0, len(e.Tool) + 1, StyleBold})
		}
	case harness.KindToolResult, harness.KindUsage:
		s = append(s, span{0, len(text), StyleDim})
	case flow.KindStatus:
		s = append(s, span{0, len(text), StyleBold})
	case flow.KindPlan:
		// "lead:" or "sidekick:" is kingpin's word, in the role's color; the
		// piece and the reason after it are the lead's own.
		if who, _, ok := strings.Cut(text, ": "); ok {
			if style, ok := roleStyle[who]; ok && who != "kingpin" {
				s = append(s, span{0, len(who) + 1, style})
			}
		}
	case flow.KindVerdict:
		add(numbered, 0, fixed(StyleBold))
		add(verdict, 1, byLastWord)
		add(checkCount, 0, byLastWord)
	case flow.KindChecks:
		add(checkCount, 0, byLastWord)
	case flow.KindCheck:
		// How the check ended, right after its name; a start event's command
		// is never marked. A name holds no ": ", so the first one ends it.
		if e.Tool == flow.CheckPassed || e.Tool == flow.CheckFailed {
			if i := strings.Index(text, ": "); i >= 0 && strings.HasPrefix(text[i+2:], e.Tool+" ") {
				s = append(s, span{i + 2, i + 2 + len(e.Tool), wordStyle[e.Tool]})
			}
		}
	case flow.KindSteer:
		// kingpin's note on what the message did, then the person's words.
		// A note cut short has no words after it.
		if note, _, ok := strings.Cut(text, ": "); ok {
			s = append(s, span{0, len(note) + 1, StyleDim}, span{len(note) + 2, len(text), StylePerson})
		} else {
			s = append(s, span{0, len(text), StyleDim})
		}
	case flow.KindAnswers:
		if ByPerson(e) {
			s = append(s, span{0, len(text), StylePerson})
		}
	}
	sort.SliceStable(s, func(i, j int) bool { return s[i].start < s[j].start })
	return s
}

// pad fills a painted column out to n runes of the plain text it shows.
func pad(painted, plain string, n int) string {
	return painted + strings.Repeat(" ", max(n-utf8.RuneCountInString(plain), 0))
}

// paintSpans paints text's spans, which marks returns in order; a span that
// starts inside an earlier one is left out.
func paintSpans(text string, spans []span, p Painter) string {
	var b strings.Builder
	at := 0
	for _, sp := range spans {
		if sp.start < at {
			continue
		}
		b.WriteString(text[at:sp.start])
		b.WriteString(p(text[sp.start:sp.end], sp.style))
		at = sp.end
	}
	b.WriteString(text[at:])
	return b.String()
}
