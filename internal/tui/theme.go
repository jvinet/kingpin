package tui

import (
	"image/color"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/blairham/tuikit/theme"
	"github.com/charmbracelet/x/ansi"

	"github.com/pinpredict/kingpin/internal/console"
	"github.com/pinpredict/kingpin/internal/highlight"
	"github.com/pinpredict/kingpin/internal/markdown"
	"github.com/pinpredict/kingpin/internal/profile"
)

// The TUI keeps tuikit's k9s layout and takes Hangman's colors, which are
// mdterm's dark theme: Catppuccin Mocha, with mdterm's own grays for frames
// and rules. Each of k9s's saturated colors gives way to the pastel nearest
// its role: orange labels to peach, aqua and dodger blue to blue, fuchsia to
// mauve, yellow, red and green to Catppuccin's own.
var (
	colorCrust    = lipgloss.Color("#11111B") // the text on the cursor's bar
	colorBase     = lipgloss.Color("#1E1E2E") // the background
	colorSurface1 = lipgloss.Color("#45475A") // tuikit's selection; the cursor's row in the pane without the keys
	colorOverlay0 = lipgloss.Color("#6C7086")
	colorOverlay1 = lipgloss.Color("#7F849C") // muted text
	colorSubtext0 = lipgloss.Color("#A6ADC8")
	colorText     = lipgloss.Color("#CDD6F4")
	colorBlue     = lipgloss.Color("#89B4FA")
	colorSky      = lipgloss.Color("#89DCEB")
	colorTeal     = lipgloss.Color("#94E2D5")
	colorMauve    = lipgloss.Color("#CBA6F7")
	colorMaroon   = lipgloss.Color("#EBA0AC")
	colorRed      = lipgloss.Color("#F38BA8")
	colorPeach    = lipgloss.Color("#FAB387")
	colorYellow   = lipgloss.Color("#F9E2AF")
	colorGreen    = lipgloss.Color("#A6E3A1")
	colorPink     = lipgloss.Color("#F5C2E7")
	colorFrame    = lipgloss.Color("#6C7086") // the frame of a pane that does not have focus
	// colorPersonBg is the background of a person's row in the events pane:
	// the base with an eighth of pink in it, which a person's words are in.
	// It is darker than the cursor's gray, so the cursor's row still reads
	// as the cursor's.
	colorPersonBg = lipgloss.Color("#393245")

	// mdterm's own colors for Markdown, which Catppuccin has no match for.
	colorSurface0     = lipgloss.Color("#313244") // the rule before a heading
	colorCodeBg       = lipgloss.Color("#1E202A") // a code block
	colorInlineCode   = lipgloss.Color("#F2CD93")
	colorInlineCodeBg = lipgloss.Color("#282A36")
	colorQuoteBar     = lipgloss.Color("#748FC4")
)

// newTheme is Hangman's theme.
func newTheme() theme.Theme {
	t := theme.Default()
	t.Bg = colorBase
	t.Border = colorBlue
	t.BorderFocus = colorFrame
	t.Accent = colorBlue
	t.AccentAlt = colorMauve
	t.AccentBold = colorPeach
	t.Logo = colorPeach
	t.Label = colorPeach
	t.Value = colorText
	t.Muted = colorOverlay1
	t.Prompt = colorPeach
	t.PromptText = colorBase
	t.Filter = colorTeal
	t.CommandBorder = colorSky
	t.InputText = colorText
	t.Suggestion = colorOverlay0
	t.Selection = colorSurface1
	t.SelectionText = colorText
	t.Mark = colorGreen
	t.MenuKey = colorBlue
	t.MenuNumKey = colorMauve
	t.MenuText = colorOverlay1
	t.TableText = colorText
	t.TableHeader = colorBlue
	t.LogText = colorText
	t.BreadcrumbBg = colorBlue
	t.BreadcrumbFg = colorBase
	t.BreadcrumbActive = colorPeach
	t.ChartPrimary = colorGreen
	t.ChartSecondary = colorPeach
	t.HelpTitle = colorMaroon
	t.HelpSection = colorGreen
	t.HelpDesc = colorSubtext0
	t.HelpBorder = colorBlue
	t.DialogText = colorSubtext0
	t.DialogButtonFocus = colorBlue
	t.DialogButtonFocusText = colorBase
	t.DialogLabel = colorText
	t.DialogField = colorText
	t.Status = theme.StatusColors{OK: colorGreen, Warn: colorYellow, Error: colorRed, Info: colorBlue}
	t.Rebuild()
	return t
}

// paletteColor is the color the TUI shows each of the console's styles in:
// the one in Hangman's palette nearest the terminal color it is named for.
var paletteColor = map[console.Style]color.Color{
	console.StyleDim:     colorOverlay1,
	console.StyleRed:     colorRed,
	console.StyleGreen:   colorGreen,
	console.StyleYellow:  colorYellow,
	console.StyleBlue:    colorBlue,
	console.StyleMagenta: colorMauve,
	console.StyleCyan:    colorTeal,
	console.StyleStep:    colorGreen,
	console.StyleAsk:     colorYellow,
	console.StyleAlarm:   colorRed,
	console.StylePerson:  colorPink,
}

// bold are the console's styles that are bold.
var bold = map[console.Style]bool{
	console.StyleBold:   true,
	console.StyleStep:   true,
	console.StyleAsk:    true,
	console.StyleAlarm:  true,
	console.StylePerson: true,
}

type styles struct {
	t      theme.Theme
	normal lipgloss.Style
	muted  lipgloss.Style
	accent lipgloss.Style
	alt    lipgloss.Style
	label  lipgloss.Style
	value  lipgloss.Style
	header lipgloss.Style
	warn   lipgloss.Style
	bad    lipgloss.Style
	good   lipgloss.Style
	ask    lipgloss.Style
	// mono is a terminal that shows no colors, as under $NO_COLOR: the
	// cursor's row is marked with attributes, which Bubble Tea keeps when
	// it drops the colors.
	mono bool
}

func newStyles(t theme.Theme) styles {
	return styles{
		t:      t,
		normal: t.On(colorText),
		muted:  t.On(colorOverlay1),
		// Headings are bold, as in Hangman; text, values and warnings
		// are not, so they read softly.
		accent: t.On(colorBlue).Bold(true),
		alt:    t.On(colorMauve).Bold(true),
		label:  t.InfoLabel,
		value:  t.On(colorText),
		header: t.On(colorBlue).Bold(true),
		warn:   t.On(colorYellow),
		bad:    t.On(colorRed).Bold(true),
		good:   t.On(colorGreen),
		ask:    t.On(colorYellow).Bold(true),
	}
}

// painter paints the console's styles in the palette, on bg: the theme's
// background, or a cursor's.
func (s *styles) painter(bg color.Color) console.Painter {
	return func(text string, st console.Style) string {
		if text == "" {
			return ""
		}
		return s.style(st, bg).Render(text)
	}
}

// style is the lipgloss style of one of the console's styles, on bg.
func (s *styles) style(st console.Style, bg color.Color) lipgloss.Style {
	fg, ok := paletteColor[st]
	if !ok {
		fg = colorText
	}
	return lipgloss.NewStyle().Foreground(fg).Background(bg).Bold(bold[st])
}

// syntaxColors color code as Hangman does, the way Catppuccin colors it:
// keywords mauve, commands blue, strings green, comments a readable gray,
// variables pink, numbers peach, operators sky. Plain text keeps the
// text's own color.
var syntaxColors = map[highlight.Class]color.Color{
	highlight.Keyword:  colorMauve,
	highlight.Command:  colorBlue,
	highlight.String:   colorGreen,
	highlight.Comment:  colorOverlay1,
	highlight.Variable: colorPink,
	highlight.Number:   colorPeach,
	highlight.Operator: colorSky,
}

// headingColors are mdterm's heading colors, by level from 1.
var headingColors = []color.Color{colorText, colorBlue, colorMauve, colorGreen, colorYellow, colorOverlay1}

// markdownStyle is how the view shows a span of Markdown: in mdterm's colors,
// on the view's background, and a code block on its own. Text keeps the
// text's own color.
func (s *styles) markdownStyle(st markdown.Style) lipgloss.Style {
	l := lipgloss.NewStyle()
	heading := headingColors[min(max(st.Level, 1), len(headingColors))-1]
	switch st.Role {
	case markdown.Heading:
		l = s.t.On(heading).Faint(st.Level == 6)
	case markdown.HeadingMarker:
		l = s.t.On(heading).Faint(true)
	case markdown.HeadingRule:
		l = s.t.On(colorText).Faint(true)
	case markdown.Separator:
		l = s.t.On(colorSurface0)
	case markdown.Rule, markdown.CodeBorder, markdown.TableBorder:
		l = s.t.On(colorSurface1)
	case markdown.InlineCode:
		l = l.Foreground(colorInlineCode).Background(colorInlineCodeBg)
	case markdown.Tick:
		l = l.Foreground(colorSurface1).Background(colorInlineCodeBg)
	case markdown.CodeLabel, markdown.LinkURL, markdown.TaskPending:
		l = s.t.On(colorOverlay0)
	case markdown.Code:
		l = l.Background(colorCodeBg)
		if c, ok := syntaxColors[st.Class]; ok {
			l = l.Foreground(c)
		}
	case markdown.Bullet:
		l = s.t.On(colorOverlay1)
	case markdown.TaskDone:
		l = s.t.On(colorGreen)
	case markdown.QuoteBar:
		l = s.t.On(colorQuoteBar)
	case markdown.Link:
		l = s.t.On(colorBlue).Underline(true)
	case markdown.TableHeader:
		l = s.t.On(colorBlue)
	case markdown.Image:
		l = s.t.On(colorGreen).Faint(true)
	}
	return l.Bold(st.Bold).Italic(st.Italic).Strikethrough(st.Strike)
}

// markdown is Markdown laid out for width, in mdterm's colors.
func (s *styles) markdown(text string, width int) []string {
	var out []string
	for _, line := range markdown.Render(text, width) {
		out = append(out, s.markdownLine(line))
	}
	return out
}

// markdownLine draws a line of laid-out Markdown in mdterm's colors.
func (s *styles) markdownLine(line markdown.Line) string {
	var b strings.Builder
	for _, sp := range line {
		if sp.Style == (markdown.Style{}) {
			b.WriteString(sp.Text)
			continue
		}
		b.WriteString(s.markdownStyle(sp.Style).Render(sp.Text))
	}
	return b.String()
}

// tabWidth is how far apart the tab stops of a text are.
const tabWidth = 4

// code draws colored text as lines: the runs are split at each newline,
// each tab is laid out to the next tab stop, and each piece is drawn in its
// class's color.
func (s *styles) code(spans []highlight.Span) []string {
	var lines []string
	var line strings.Builder
	col := 0
	for _, sp := range spans {
		for i, piece := range strings.Split(sp.Text, "\n") {
			if i > 0 {
				lines = append(lines, line.String())
				line.Reset()
				col = 0
			}
			var text strings.Builder
			for j, part := range strings.Split(piece, "\t") {
				if j > 0 {
					n := tabWidth - col%tabWidth
					text.WriteString(strings.Repeat(" ", n))
					col += n
				}
				text.WriteString(part)
				col += ansi.StringWidth(part)
			}
			if c, ok := syntaxColors[sp.Class]; ok && text.Len() > 0 {
				line.WriteString(s.t.On(c).Render(text.String()))
			} else {
				line.WriteString(text.String())
			}
		}
	}
	return append(lines, line.String())
}

// markCursor marks the cursor's row when the terminal shows no colors:
// reverse video in the pane that has the keys, and an underline in the
// other. With colors, the row's background marks it.
func (s *styles) markCursor(line string, focused bool) string {
	if !s.mono {
		return line
	}
	seq := "\x1b[4m"
	if focused {
		seq = "\x1b[1;7m"
	}
	return theme.ReassertBackground(seq+line, seq) + "\x1b[m"
}

// roleColor is a role's color.
func roleColor(role string) color.Color {
	if role == "" {
		role = "kingpin"
	}
	if c, ok := paletteColor[console.RoleStyle(role)]; ok {
		return c
	}
	return colorText
}

// roles are the roles in the order the TUI lists them.
var roles = []string{profile.Lead, profile.Sidekick, profile.Reviewer}
