// Package console is a run's foreground terminal, and the one-line event
// renderer that `kingpin watch` shares with it.
package console

import (
	"fmt"
	"strings"
	"time"

	"github.com/pinpredict/kingpin/internal/flow"
	"github.com/pinpredict/kingpin/internal/harness"
)

// Render formats an event as one line, tagged with its role; width bounds
// the line (0: at most maxText runes of its text). A question set is the one
// event that takes several lines. An event with nothing to show renders as
// "", and is not printed. With color, the line carries ANSI styles (see
// color.go); they change no character of it, so it is as wide either way.
func Render(e harness.Event, width int, color bool) string {
	if e.Kind == harness.KindDone && strings.TrimSpace(e.Text) == "" {
		return "" // the turn's end says it
	}
	who := e.Role
	if who == "" {
		who = "kingpin"
	}
	clock, label := e.Time.Local().Format("15:04:05"), tag(e)
	head := fmt.Sprintf("%s %-8s %-7s ", clock, who, label)
	room := maxText
	if width > 0 {
		room = max(width-len([]rune(head)), 20)
	}
	if color {
		head = paint(clock, styleDim) + " " + pad(paint(who, roleStyle[who]), who, 8) + " " +
			pad(paint(label, kindStyle[e.Kind]), label, 7) + " "
	}
	text := e.Text
	switch e.Kind {
	case flow.KindQuestions:
		return head + "the lead asks:\n" + indent(text, strings.Repeat(" ", 4))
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
		text = fmt.Sprintf("a person's message (%s): %s", e.Tool, text)
	}
	text = oneLine(text)
	if r := []rune(text); len(r) > room {
		text = string(r[:room-1]) + "…"
	}
	if color {
		text = paintSpans(text, marks(e, text))
	}
	return head + text
}

// maxText bounds an event's text when the output is not a terminal: one
// line per event, whatever a worker printed.
const maxText = 400

func tag(e harness.Event) string {
	switch e.Kind {
	case harness.KindText:
		return "says"
	case harness.KindToolCall:
		return "tool"
	case harness.KindToolResult:
		return "→"
	case harness.KindUsage:
		return "usage"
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
	case flow.KindWarning, flow.KindRejected:
		return "WARN"
	case flow.KindQuestions:
		return "ASK"
	}
	return e.Kind
}

func usage(u harness.Usage) string {
	s := fmt.Sprintf("%s in, %s out", tokens(u.InputTokens+u.CacheReadTokens+u.CacheWriteTokens), tokens(u.OutputTokens))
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

func indent(s, prefix string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i, l := range lines {
		lines[i] = prefix + l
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
