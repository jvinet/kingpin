// Package console is a run's foreground terminal, and the one-line event
// renderer that `kingpin watch` shares with it.
package console

import (
	"fmt"
	"strings"
	"time"

	"github.com/jvinet/kingpin/internal/flow"
	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/profile"
)

// Render formats an event as one line, tagged with its role; width bounds
// the line (0: at most maxText runes of its text). A question set is the one
// event that takes several lines, each wrapped to width under its own indent
// (0: left whole). An event with nothing to show renders as
// "", and is not printed. With color, the line carries ANSI styles (see
// color.go); they change no character of it, so it is as wide either way.
func Render(e harness.Event, width int, color bool) string {
	p := Plain
	if color {
		p = ANSI
	}
	return RenderWith(e, width, p)
}

// RenderWith is Render with the pieces of the line painted by p.
func RenderWith(e harness.Event, width int, p Painter) string {
	clock, who, label, text, ok := columns(e)
	if !ok {
		return ""
	}
	head := paintHead(e, clock, who, label, p)
	if e.Kind == flow.KindQuestions {
		// The set's lines, under "the lead asks:", wrapped to the measure.
		lines := strings.Split(text, "\n")
		out := []string{lines[0]}
		for _, l := range lines[1:] {
			out = append(out, Wrap(l, min(width, len(setIndent)+Measure))...)
		}
		return head + strings.Join(out, "\n")
	}
	room := maxText
	if width > 0 {
		room = max(width-len([]rune(paintHead(e, clock, who, label, Plain))), 20)
	}
	if r := []rune(text); len(r) > room {
		text = string(r[:room-1]) + "…"
	}
	return head + paintSpans(text, marks(e, text), p)
}

// Text is an event's text as Render shows it, painted by p and with no bound
// on its width: one line, except a question set's, which keeps its lines.
// ok is false for an event with nothing to show.
func Text(e harness.Event, p Painter) (text string, ok bool) {
	_, _, _, text, ok = columns(e)
	if !ok {
		return "", false
	}
	return paintSpans(text, marks(e, text), p), true
}

// columns are an event's columns, unpainted: the clock, who it is from, its
// tag and its text, whole.
func columns(e harness.Event) (clock, who, label, text string, ok bool) {
	if e.Kind == harness.KindDone && strings.TrimSpace(e.Text) == "" {
		return "", "", "", "", false // the turn's end says it
	}
	who = Who(e)
	clock, label, text = e.Time.Local().Format("15:04:05"), Tag(e), e.Text
	switch e.Kind {
	case flow.KindQuestions:
		return clock, who, label, "the lead asks:\n" + indent(text, setIndent), true
	case harness.KindUsage:
		if e.Usage != nil {
			text = usage(*e.Usage)
		}
	case flow.KindTurnEnd:
		if e.Usage != nil {
			text += " · " + usage(*e.Usage)
		}
		text = fmt.Sprintf("turn %d %s", e.Turn, text)
	case flow.KindTurn:
		text = fmt.Sprintf("turn %d: %s", e.Turn, text)
	case harness.KindToolCall:
		if e.Tool != "" {
			text = e.Tool + ": " + text
		}
	case flow.KindSteer:
		text = steerNote(e) + ": " + text
	case flow.KindCheck:
		// A failure's log tail follows its first line: a row shows the first
		// line, and the view's text of the event all of it.
		text, _, _ = strings.Cut(text, "\n")
	}
	return clock, who, label, oneLine(text), true
}

// Person is who an event is from when a person said it to a worker: a
// message, or the answers to the lead's questions.
const Person = "person"

// ByPerson reports whether a person said what e carries to a worker: a
// message, or answers to the lead's questions that a person gave. kingpin
// answers a set itself in an unattended run, and an answers event logged
// before it said who answered is not counted as a person's.
func ByPerson(e harness.Event) bool {
	return e.Kind == flow.KindSteer || (e.Kind == flow.KindAnswers && e.Tool == flow.AnsweredByPerson)
}

// Who is who an event is from, as its role column shows it: a role, kingpin,
// or a person.
func Who(e harness.Event) string {
	switch {
	case ByPerson(e):
		return Person
	case e.Role == "":
		return "kingpin"
	}
	return e.Role
}

// steerNote is kingpin's note on a person's message, before its words: whom
// it is for, and what it did.
func steerNote(e harness.Event) string {
	role := e.Role
	if role == "" {
		role = profile.Lead
	}
	switch e.Tool {
	case flow.SteerStopped:
		return "stopped the " + role + "'s turn"
	case flow.SteerContinues:
		return "continues the " + role + "'s turn"
	case flow.SteerWaits:
		return "for the " + role + "'s next turn"
	case flow.SteerQueued:
		return "queued for the " + role
	case "":
		return "for the " + role
	}
	return fmt.Sprintf("for the %s (%s)", role, e.Tool)
}

// paintHead paints the columns before an event's text, each padded to its
// width.
func paintHead(e harness.Event, clock, who, label string, p Painter) string {
	return p(clock, StyleDim) + " " + pad(p(who, roleStyle[who]), who, 8) + " " + pad(p(label, TagStyle(e)), label, 7) + " "
}

// setIndent is how far a question set's lines are indented, under "the
// lead asks:".
const setIndent = "    "

// maxText bounds an event's text when the output is not a terminal: one
// line per event, whatever a worker printed.
const maxText = 400

// Tag is the word that says what kind of event e is.
func Tag(e harness.Event) string {
	switch e.Kind {
	case harness.KindText:
		return "says"
	case harness.KindToolCall:
		return "tool"
	case harness.KindToolResult:
		return "→"
	case harness.KindUsage:
		return "usage"
	case harness.KindNotice:
		return "notice"
	case harness.KindError:
		return "ERROR"
	case harness.KindDone:
		return "done"
	case flow.KindTurn, flow.KindTurnEnd:
		return "turn"
	case flow.KindStopped:
		return "STOP"
	case flow.KindEnded:
		return "END"
	case flow.KindReopened:
		return "REOPEN"
	case flow.KindDismissed:
		return "DISMISS"
	case flow.KindMerged:
		return "MERGE"
	case flow.KindWarning, flow.KindRejected:
		return "WARN"
	case flow.KindQuestions:
		return "ASK"
	}
	return e.Kind
}

func usage(u harness.Usage) string {
	s := fmt.Sprintf("%s in, %s out", tokens(tokensIn(u)), tokens(u.OutputTokens))
	if u.CostUSD > 0 {
		s += fmt.Sprintf(", $%.2f", u.CostUSD)
	}
	return s
}

func tokens(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 1000:
		return fmt.Sprintf("%.1fk", float64(n)/1e3)
	}
	return fmt.Sprint(n)
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// indent puts prefix before each line of s that is not empty.
func indent(s, prefix string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i, l := range lines {
		if l != "" {
			lines[i] = prefix + l
		}
	}
	return strings.Join(lines, "\n")
}

// Since formats how long ago t was, for status.
func Since(t time.Time) string {
	d := time.Since(t).Round(time.Second)
	switch {
	case d < time.Minute:
		return d.String() + " ago"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh%02dm ago", int(d.Hours()), int(d.Minutes())%60)
	}
	return t.Local().Format("2006-01-02 15:04")
}

// Usage formats a role's token use and cost, for status.
func Usage(u harness.Usage) string { return usage(u) }
