package printable

import "testing"

func TestText(t *testing.T) {
	for _, c := range []struct {
		name, in string
		tab      rune
		want     string
	}{
		{name: "plain", in: "plain text", tab: ' ', want: "plain text"},
		{name: "esc", in: "a\x1bb", tab: ' ', want: "a\u241bb"},
		{name: "nul", in: "a\x00b", tab: ' ', want: "a\u2400b"},
		{name: "del", in: "a\x7fb", tab: ' ', want: "a\u2421b"},
		{name: "unit separator", in: "a\x1fb", tab: ' ', want: "a\u241fb"},
		{name: "c1", in: "a\u009bb", tab: ' ', want: "a\ufffdb"},
		{name: "tab as space", in: "a\tb", tab: ' ', want: "a b"},
		{name: "tab kept", in: "a\tb", tab: '\t', want: "a\tb"},
		{name: "newline kept", in: "a\nb", tab: ' ', want: "a\nb"},
		{name: "newline kept beside a control", in: "a\x1b\nb", tab: ' ', want: "a\u241b\nb"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := Text(c.in, c.tab); got != c.want {
				t.Errorf("Text(%q, %q) = %q, want %q", c.in, c.tab, got, c.want)
			}
		})
	}
}

func TestLine(t *testing.T) {
	for _, c := range []struct {
		name, in, want string
	}{
		{name: "plain", in: "plain text", want: "plain text"},
		{name: "esc", in: "a\x1bb", want: "a\u241bb"},
		{name: "nul", in: "a\x00b", want: "a\u2400b"},
		{name: "del", in: "a\x7fb", want: "a\u2421b"},
		{name: "unit separator", in: "a\x1fb", want: "a\u241fb"},
		{name: "c1", in: "a\u009bb", want: "a\ufffdb"},
		{name: "tab", in: "a\tb", want: "a b"},
		{name: "newline", in: "a\nb", want: "a\u240ab"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := Line(c.in); got != c.want {
				t.Errorf("Line(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}
