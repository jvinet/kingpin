package tui

import (
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/blairham/tuikit/theme"
	"github.com/charmbracelet/x/ansi"
)

// inputLimit is how many messages the input line remembers.
const inputLimit = 100

// inputLine is the line at the bottom of the screen: what a person types to
// the lead or the sidekick, or as an answer to the lead's questions. It
// edits like a shell's line (ctrl-a, ctrl-e, ctrl-w, ctrl-u, alt-b, …),
// recalls what was sent with up and down, and completes a suggestion with
// tab or →; ctrl-n and ctrl-p go through the suggestions.
//
// While a role's turn runs, a spinner turns before the prompt. The prompt is
// dimmed while the line does not have the keys, but the spinner never is: it
// is drawn as the prompt is when the line has them.
type inputLine struct {
	in        textinput.Model
	history   []string
	recall    int    // the history entry shown, or len(history)
	draft     string // what was typed before a recall began
	suggest   func(value string) []string
	spin      string // the spinner's frame, or "" for none
	spinStyle lipgloss.Style
}

func newInput(t theme.Theme) *inputLine {
	in := textinput.New()
	in.ShowSuggestions = true
	in.CharLimit = 0
	in.KeyMap.NextSuggestion = key.NewBinding(key.WithKeys("ctrl+n"))
	in.KeyMap.PrevSuggestion = key.NewBinding(key.WithKeys("ctrl+p"))
	s := in.Styles()
	for _, st := range []*textinput.StyleState{&s.Focused, &s.Blurred} {
		st.Prompt = t.On(colorPeach).Bold(true)
		st.Text = t.On(colorText)
		st.Placeholder = t.On(colorOverlay1)
		st.Suggestion = t.On(colorOverlay0)
	}
	s.Blurred.Prompt = t.On(colorOverlay1).Bold(true)
	in.SetStyles(s)
	return &inputLine{in: in, spinStyle: s.Focused.Prompt}
}

func (l *inputLine) focus() tea.Cmd     { return l.in.Focus() }
func (l *inputLine) blur()              { l.in.Blur() }
func (l *inputLine) value() string      { return l.in.Value() }
func (l *inputLine) setPrompt(p string) { l.in.Prompt = p }

// setSpin draws a spinner's frame before the prompt, or no spinner for "".
func (l *inputLine) setSpin(frame string) { l.spin = frame }

// spinner is the spinner and the space after it, as drawn, or "".
func (l *inputLine) spinner() string {
	if l.spin == "" {
		return ""
	}
	return l.spinStyle.Render(l.spin + " ")
}

// setValue replaces what is typed, with the cursor at its end.
func (l *inputLine) setValue(s string) {
	l.in.SetValue(s)
	l.in.CursorEnd()
	l.refresh()
}

// refresh offers the suggestions for what is typed.
func (l *inputLine) refresh() {
	if l.suggest != nil {
		l.in.SetSuggestions(l.suggest(l.in.Value()))
	}
}

// key edits the line. On enter it returns what was typed, and clears the
// line: sent is true then, even for an empty line, which means something
// in some modes.
func (l *inputLine) key(msg tea.KeyPressMsg) (text string, sent bool, cmd tea.Cmd) {
	switch msg.String() {
	case "enter":
		text = strings.TrimSpace(l.in.Value())
		if text != "" && (len(l.history) == 0 || l.history[len(l.history)-1] != text) {
			l.history = append(l.history, text)
			if len(l.history) > inputLimit {
				l.history = l.history[len(l.history)-inputLimit:]
			}
		}
		l.recall, l.draft = len(l.history), ""
		l.in.SetValue("")
		l.refresh()
		return text, true, nil
	case "up", "down":
		l.recallEntry(msg.String() == "up")
		return "", false, nil
	case "right":
		// → at the end of the line takes the suggestion, as tab does.
		if l.in.Position() == len([]rune(l.in.Value())) && l.in.CurrentSuggestion() != "" {
			msg = tea.KeyPressMsg{Code: tea.KeyTab}
		}
	}
	l.in, cmd = l.in.Update(msg)
	if msg.String() != "tab" {
		l.recall = len(l.history)
	}
	l.refresh()
	return "", false, cmd
}

// recallEntry shows an older entry, or a newer one; past the newest, what
// was typed before the recall began.
func (l *inputLine) recallEntry(older bool) {
	if l.recall > len(l.history) {
		l.recall = len(l.history)
	}
	switch {
	case older && l.recall > 0:
		if l.recall == len(l.history) {
			l.draft = l.in.Value()
		}
		l.recall--
		l.setValue(l.history[l.recall])
	case !older && l.recall < len(l.history)-1:
		l.recall++
		l.setValue(l.history[l.recall])
	case !older && l.recall == len(l.history)-1:
		l.recall++
		l.setValue(l.draft)
	}
}

// setWidth fits the line, its spinner and prompt included, to w cells. The
// input scrolls what is typed within its width, but works the scrolling out
// only as it edits: the width has to be set before the keys reach it, and
// the scrolling worked out again when the width changes.
func (l *inputLine) setWidth(w int) {
	if iw := max(w-ansi.StringWidth(l.spinner())-ansi.StringWidth(l.in.Prompt)-1, 1); iw != l.in.Width() {
		l.in.SetWidth(iw)
		l.in.SetCursor(l.in.Position())
	}
}

// view draws the line in w cells, at most.
func (l *inputLine) view(w int) string {
	return ansi.Truncate(l.spinner()+l.in.View(), w, "")
}

// update passes a message that is not a key, such as the cursor's blink.
func (l *inputLine) update(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	l.in, cmd = l.in.Update(msg)
	return cmd
}
