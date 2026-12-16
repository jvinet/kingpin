// Package printable makes text from outside safe to draw: a control
// character that could move the cursor or restyle the screen shows as its
// Unicode picture.
package printable

import (
	"strings"
	"unicode"
)

// Text is s with each control character but a newline shown as its Unicode
// picture, and each tab as tab.
func Text(s string, tab rune) string {
	if !strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != tab }) {
		return s
	}
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n':
			return r
		case r == '\t':
			return tab
		case r < 0x20:
			return 0x2400 + r // U+2400 to U+241F: ESC is U+241B
		case r == 0x7f:
			return '\u2421'
		case unicode.IsControl(r):
			return '\ufffd'
		}
		return r
	}, s)
}

// Line is Text for a text that must stay on one line: a tab is a space and
// a newline is shown as its picture, U+240A.
func Line(s string) string {
	return Text(strings.ReplaceAll(s, "\n", "\u240a"), ' ')
}
