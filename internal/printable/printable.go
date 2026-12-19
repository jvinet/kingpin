// Package printable makes text from outside safe to draw. Each C0 control,
// U+0000 to U+001F, shows as its Unicode picture, U+2400 to U+241F (ESC is
// U+241B); DEL shows as U+2421; a C1 control, U+0080 to U+009F, has no
// picture and shows as U+FFFD.
package printable

import (
	"strings"
	"unicode"
)

// Text is s with each C0 control shown as its Unicode picture, U+2400 to
// U+241F (ESC is U+241B), except a newline, which is kept, and a tab, which
// becomes tab; DEL shows as U+2421, and each C1 control, U+0080 to U+009F,
// shows as U+FFFD.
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
