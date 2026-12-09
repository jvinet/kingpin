package markdown

import (
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/yuin/goldmark/ast"
	east "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"

	"github.com/pinpredict/kingpin/internal/highlight"
)

// texts is each line of src laid out for width, unstyled.
func texts(src string, width int) []string {
	var out []string
	for _, l := range Render(src, width) {
		out = append(out, l.String())
	}
	return out
}

// expectLines checks src's lines at width.
func expectLines(t *testing.T, src string, width int, want ...string) {
	t.Helper()
	if got := texts(src, width); !slices.Equal(got, want) {
		t.Errorf("%q at %d:\n%s\nwant:\n%s", src, width, strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// styleOf is the style of the first span whose text is text.
func styleOf(t *testing.T, lines []Line, text string) Style {
	t.Helper()
	for _, l := range lines {
		for _, s := range l {
			if s.Text == text {
				return s.Style
			}
		}
	}
	t.Fatalf("no span %q in %q", text, lines)
	return Style{}
}

// A level-1 heading is underlined with ━ as wide as it is; each level-1 or
// level-2 heading after another block has a ─ rule before it; from level
// 3, a ▸ marks a heading, indented by its level.
func TestHeadings(t *testing.T) {
	src := "# Title\n\nText.\n\n## Part\n\n### Sub\n\n#### Deeper\n"
	expectLines(t, src, 80,
		"Title", "━━━━━", "", "Text.", "", strings.Repeat("─", 60), "", "Part", "", "▸ Sub", "", "  ▸ Deeper")
	expectLines(t, "Text.\n\n# Title\n", 30, "Text.", "", strings.Repeat("─", 30), "", "Title", "━━━━━")
	lines := Render(src, 80)
	for text, want := range map[string]Style{
		"Title":  {Role: Heading, Level: 1, Bold: true},
		"━━━━━":  {Role: HeadingRule},
		"Part":   {Role: Heading, Level: 2, Bold: true},
		"▸ ":     {Role: HeadingMarker, Level: 3},
		"Sub":    {Role: Heading, Level: 3, Bold: true},
		"Deeper": {Role: Heading, Level: 4},
		"Text.":  {},
	} {
		if got := styleOf(t, lines, text); got != want {
			t.Errorf("%q: %+v, want %+v", text, got, want)
		}
	}
	if got := styleOf(t, lines, strings.Repeat("─", 60)); got.Role != Separator {
		t.Errorf("the rule before a heading: %+v", got)
	}
}

// A paragraph wraps at spaces, which a break drops; its lines join where
// the source broke them, unless the source broke them hard; and a word
// longer than a line is cut.
func TestParagraphsWrap(t *testing.T) {
	expectLines(t, "one two three four five six seven eight nine ten", 20,
		"one two three four", "five six seven eight", "nine ten")
	expectLines(t, "one\ntwo", 20, "one two")
	expectLines(t, "one  \ntwo", 20, "one", "two")
	expectLines(t, "one\\\ntwo", 20, "one", "two")
	expectLines(t, "a "+strings.Repeat("x", 25)+" b", 20, "a", strings.Repeat("x", 20), "xxxxx b")
	expectLines(t, "first\n\nsecond", 20, "first", "", "second")
	// A word that changes style is still one word: it is not broken where
	// its style changes.
	expectLines(t, strings.Repeat("x", 16)+" **bo**ld", 20, strings.Repeat("x", 16), "bold")
	// The width is at least MinWidth.
	expectLines(t, "one two three four five", 5, "one two three four", "five")
}

// Inline Markdown takes its style and leaves its marks behind, but for the
// backticks around inline code. A link shows its text, then its destination
// when that differs; a bare URL is a link; an escaped or encoded character
// is the character.
func TestInlineStyles(t *testing.T) {
	src := "**bold** *it* ~~gone~~ `code` [kingpin](https://x.y/z) https://a.b/c \\*lit\\* &amp; **bold**ness"
	lines := Render(src, 200)
	if got, want := lines[0].String(), "bold it gone `code` kingpin https://x.y/z https://a.b/c *lit* & boldness"; got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	for text, want := range map[string]Style{
		"bold":          {Bold: true},
		"it":            {Italic: true},
		"gone":          {Strike: true},
		"`":             {Role: Tick},
		"code":          {Role: InlineCode},
		"kingpin":       {Role: Link},
		"https://x.y/z": {Role: LinkURL},
		"https://a.b/c": {Role: Link},
	} {
		if got := styleOf(t, lines, text); got != want {
			t.Errorf("%q: %+v, want %+v", text, got, want)
		}
	}
	expectLines(t, "[https://x.y](https://x.y)", 40, "https://x.y")
	expectLines(t, "![a chart](chart.png)", 40, "a chart")
	if got := styleOf(t, Render("![a chart](chart.png)", 40), "a chart"); got != (Style{Role: Image, Italic: true}) {
		t.Errorf("an image: %+v", got)
	}
	expectLines(t, "![](chart.png)", 40, "image")
}

// A list item hangs under its text, behind its bullet, number or task mark;
// a nested list is indented under its item; an ordered list counts from its
// start; and a loose list keeps its blank lines.
func TestLists(t *testing.T) {
	expectLines(t, "- one\n- two\n  - nested\n\n3. three\n4. four\n\n- [x] done\n- [ ] todo\n", 40,
		"  • one", "  • two", "      • nested", "", "  3. three", "  4. four", "", "  ✓ done", "  ○ todo")
	expectLines(t, "- aaa bbb ccc ddd eee fff", 20, "  • aaa bbb ccc ddd", "    eee fff")
	expectLines(t, "- a\n\n- b\n", 20, "  • a", "", "  • b")
	expectLines(t, "- a\n\n  more\n", 20, "  • a", "", "    more")
	lines := Render("- [x] done\n- [ ] todo\n- plain\n", 40)
	for text, want := range map[string]Role{"  ✓ ": TaskDone, "  ○ ": TaskPending, "  • ": Bullet} {
		if got := styleOf(t, lines, text); got.Role != want {
			t.Errorf("%q: %+v, want role %d", text, got, want)
		}
	}
}

// A code block is in a rounded box at least 40 wide, its language in its
// top border, its tabs at stops of 4, and colored in its language. A line
// too long for the width is cut inside the box.
func TestCodeBlocks(t *testing.T) {
	expectLines(t, "```bash\necho hi\nx\ty\n```\n", 80,
		"  ╭─ bash "+strings.Repeat("─", 35)+"╮",
		"  │ echo hi"+strings.Repeat(" ", 34)+"│",
		"  │ x   y"+strings.Repeat(" ", 36)+"│",
		"  ╰"+strings.Repeat("─", 42)+"╯")
	lines := Render("```bash\necho hi\n```\n", 80)
	for text, want := range map[string]Style{
		"  ╭─":   {Role: CodeBorder},
		" bash ": {Role: CodeLabel},
		"echo":   {Role: Code, Class: highlight.Command},
	} {
		if got := styleOf(t, lines, text); got != want {
			t.Errorf("%q: %+v, want %+v", text, got, want)
		}
	}
	// The plain code and the padding after it are one span, on the block's
	// background.
	if pad := lines[1][len(lines[1])-2]; !strings.HasPrefix(pad.Text, " hi ") || pad.Style != (Style{Role: Code}) {
		t.Errorf("the code's padding: %+v", pad)
	}
	expectLines(t, "    indented\n", 50,
		"  ╭"+strings.Repeat("─", 42)+"╮", "  │ indented"+strings.Repeat(" ", 33)+"│", "  ╰"+strings.Repeat("─", 42)+"╯")
	expectLines(t, "```\n```\n", 50, "  ╭"+strings.Repeat("─", 42)+"╮", "  ╰"+strings.Repeat("─", 42)+"╯")
	// A language too long for the border is left out of it.
	expectLines(t, "```a-very-long-language\nx\n```\n", 20,
		"  ╭"+strings.Repeat("─", 16)+"╮", "  │ x              │", "  ╰"+strings.Repeat("─", 16)+"╯")
	long := strings.Repeat("0123456789", 3)
	expectLines(t, "```\n"+long+"\n```\n", 20,
		"  ╭"+strings.Repeat("─", 16)+"╮",
		"  │ 01234567890123 │", "  │ 45678901234567 │", "  │ 89             │",
		"  ╰"+strings.Repeat("─", 16)+"╯")
}

// A quote has a ┃ down its side, on its blank lines too, and its text is
// italic and wraps inside it.
func TestQuotes(t *testing.T) {
	expectLines(t, "> quoted text\n>\n> aaaa bbbb cccc dddd eeee", 22,
		"  ┃ quoted text", "  ┃", "  ┃ aaaa bbbb cccc", "  ┃ dddd eeee")
	lines := Render("> quoted", 40)
	if got := styleOf(t, lines, "  ┃ "); got.Role != QuoteBar {
		t.Errorf("the bar: %+v", got)
	}
	if got := styleOf(t, lines, "quoted"); got != (Style{Italic: true}) {
		t.Errorf("the text: %+v", got)
	}
}

// A table is in a rounded box with a rule between each two rows, its
// header in its own style, each column aligned as the table says, and
// narrowed to fit, its cells wrapping, when the table is too wide.
func TestTables(t *testing.T) {
	src := "| a | b | c |\n|:--|--:|:-:|\n| x | long cell | mid |\n| y | z | w |\n"
	expectLines(t, src, 60,
		"  ╭─────┬───────────┬─────╮",
		"  │ a   │         b │  c  │",
		"  ├─────┼───────────┼─────┤",
		"  │ x   │ long cell │ mid │",
		"  ├─────┼───────────┼─────┤",
		"  │ y   │         z │  w  │",
		"  ╰─────┴───────────┴─────╯")
	if got := styleOf(t, Render(src, 60), "a"); got != (Style{Role: TableHeader, Bold: true}) {
		t.Errorf("a header cell: %+v", got)
	}
	expectLines(t, "| aaaa bbbb cccc dddd | x |\n|---|---|\n", 20,
		"  ╭──────────┬─────╮",
		"  │ aaaa     │ x   │",
		"  │ bbbb     │     │",
		"  │ cccc     │     │",
		"  │ dddd     │     │",
		"  ╰──────────┴─────╯")
	// Two columns wider than an even share of the room give up room in
	// proportion to their widths, 19 to 9, and the table is as wide as the
	// width.
	expectLines(t, "| aaaa bbbb cccc dddd | eeee ffff | x |\n|---|---|---|\n", 30,
		"  ╭────────────┬───────┬─────╮",
		"  │ aaaa bbbb  │ eeee  │ x   │",
		"  │ cccc dddd  │ ffff  │     │",
		"  ╰────────────┴───────┴─────╯")
}

// HTML shows its text without its tags or comments: kingpin's marker at
// the top of a review is gone, and a <details> keeps its summary.
func TestHTML(t *testing.T) {
	expectLines(t, "<!-- kingpin run=x round=1 -->\n## Head\n\n<details><summary>Notes &amp; more</summary>\n\nBody <b>here</b>.\n\n</details>\n", 40,
		"Head", "", "Notes & more", "", "Body here.")
}

// An inline tag that formats nothing is a placeholder, and shows as written:
// an open tag never closed, a close never opened, a tag that closes itself.
// Its words are what the worker meant.
func TestAPlaceholderShowsAsWritten(t *testing.T) {
	expectLines(t, "side 'rounds_<a>_<b>' (e.g. rounds_1_3), line NULL.", 80,
		"side 'rounds_<a>_<b>' (e.g. rounds_1_3), line NULL.")
	expectLines(t, "aws --profile <Account>/<Role>, then \"Fury - <book>: <outcome>\".", 80,
		"aws --profile <Account>/<Role>, then \"Fury - <book>: <outcome>\".")
	expectLines(t, "A List<String>, a <Widget />, a stray </div> and <input>.", 80,
		"A List<String>, a <Widget />, a stray </div> and <input>.")
	// Only its match closes a tag, in any case, and an open tag inside a
	// pair is still a placeholder.
	expectLines(t, "<B>bold</b> and <span class=\"x\"><n> words</span>.", 80, "bold and <n> words.")
	// A tag across lines shows on one.
	expectLines(t, "a <file\npath> b", 80, "a <file path> b")
	// An <img> with no attributes is a placeholder too.
	expectLines(t, "run <img> and <img src=\"x.png\">.", 80, "run <img> and .")
}

// A <br> breaks the line, and a list item starts one with a bullet, closed
// or not, as in a table cell, where Markdown has no other way to break one.
// A cell is as wide as its widest line.
func TestTagsThatBreakLines(t *testing.T) {
	expectLines(t, "one<br>two<br/>three<BR />four", 80, "one", "two", "three", "four")
	expectLines(t, "**4 medium:** <ul><li>The mask lets a wrong clock pass.</li><li>A recording is never used.</ul>", 80,
		"4 medium:", "• The mask lets a wrong clock pass.", "• A recording is never used.")
	expectLines(t, "| commit | what |\n|---|---|\n| `abc` | moved to the background.<br>`6bb8a5e` adds needs-approval |", 80,
		"  ╭────────┬───────────────────────────────╮",
		"  │ commit │ what                          │",
		"  ├────────┼───────────────────────────────┤",
		"  │ `abc`  │ moved to the background.      │",
		"  │        │ `6bb8a5e` adds needs-approval │",
		"  ╰────────┴───────────────────────────────╯")
	// A cell that starts or ends with a break has no blank line for it.
	expectLines(t, "| a | b |\n|---|---|\n| <ul> <li>x</li><li>y</li> </ul> | z<br> |", 80,
		"  ╭─────┬─────╮",
		"  │ a   │ b   │",
		"  ├─────┼─────┤",
		"  │ • x │ z   │",
		"  │ • y │     │",
		"  ╰─────┴─────╯")
	expectLines(t, "| a | b |\n|---|---|\n| x | z<br> |", 80,
		"  ╭─────┬─────╮",
		"  │ a   │ b   │",
		"  ├─────┼─────┤",
		"  │ x   │ z   │",
		"  ╰─────┴─────╯")
	// At the start of a line, <li> opens an HTML block, which html lays
	// out: inline, its bullet is a list's.
	lines := Render("a <li>x", 80)
	if s := styleOf(t, lines, "• "); s.Role != Bullet {
		t.Errorf("a list item's bullet is in %+v", s)
	}
}

// A comment inline shows nothing.
func TestAnInlineCommentShowsNothing(t *testing.T) {
	expectLines(t, "a <!-- note --> b <?pi?> c", 80, "a  b  c")
}

// A text ends at its last line that is not blank.
func TestNoTrailingBlankLine(t *testing.T) {
	expectLines(t, "a\n\n&#32;\n", 40, "a")
}

func TestThematicBreak(t *testing.T) {
	expectLines(t, "a\n\n---\n\nb", 80, "a", "", strings.Repeat("─", 40), "", "b")
	expectLines(t, "a\n\n***\n\nb", 30, "a", "", strings.Repeat("─", 30), "", "b")
}

// nesting is how deep src nests lists and quotes, and whether it has a
// table: what can make a line wider than Render's width.
func nesting(src string) (depth int, table bool) {
	doc := md.Parser().Parse(text.NewReader([]byte(src)))
	var walk func(n ast.Node, d int)
	walk = func(n ast.Node, d int) {
		switch n.(type) {
		case *ast.List, *ast.Blockquote:
			d++
		case *east.Table:
			table = true
		}
		depth = max(depth, d)
		for c := n.FirstChild(); c != nil; c = c.NextSibling() {
			walk(c, d)
		}
	}
	walk(doc, 0)
	return depth, table
}

// FuzzRender: whatever text is safe to draw, Render does not panic, gives
// the same lines twice, and with no table, list or quote to indent it, fits
// every line to the width.
func FuzzRender(f *testing.F) {
	for _, seed := range []string{
		"", "# a\n\ntext", "- a\n  - b\n", "> q\n>\n> r", "```bash\necho $(x\n```", "| a | b |\n|---|---|\n| c |\n",
		"<!-- x -->\n<details><summary>s</summary>\n", "**a**b*c*`d` [e](f) https://g.h", "日本語の文章 " + strings.Repeat("長", 50),
		"\t\tx\ty", "1. a\n\n   ```\n   code\n   ```\n", "a\\\nb  \nc", "- [x] a\n- [ ] b", "***\n---\n___", "####### seven",
	} {
		f.Add(seed, 40)
	}
	f.Fuzz(func(t *testing.T, src string, width int) {
		if !utf8.ValidString(src) || strings.ContainsFunc(src, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' }) {
			return // the view makes a text safe to draw before Render sees it
		}
		width = min(max(width, 0), 300)
		lines := Render(src, width)
		if again := Render(src, width); len(again) != len(lines) {
			t.Fatalf("%d lines, then %d", len(lines), len(again))
		}
		if depth, table := nesting(src); depth > 0 || table {
			return
		}
		for _, l := range lines {
			if w := l.Width(); w > max(width, MinWidth) {
				t.Fatalf("a line of %d at width %d: %q", w, width, l.String())
			}
		}
	})
}
