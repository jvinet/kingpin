// Package markdown lays Markdown out as lines of styled text, for the
// full-screen view's whole texts: a turn's prompt and reply, a review, and
// what a worker says. The layout is mdterm's (https://github.com/bahdotsh/mdterm,
// MIT): a level-1 heading underlined with ━, a ─ rule before each level-1
// and level-2 heading, ▸ before the deeper ones, bullets of •, a ┃ bar down
// a quote, inline code between dim backticks, and code blocks and tables in
// rounded boxes.
//
// Render picks no colors: each span says what it is, by its Style, and the
// view colors it. Lines are laid out for a width, so the view lays a text out
// again when its width changes.
package markdown

import (
	"fmt"
	"math"
	"regexp"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	east "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"

	"github.com/pinpredict/kingpin/internal/highlight"
)

// Role is what a piece of a text is, which the view colors it by.
type Role uint8

// The roles.
const (
	Plain         Role = iota
	Heading            // a heading's text, at its Style's Level
	HeadingMarker      // the ▸ before a heading of level 3 to 6
	HeadingRule        // the ━ under a level-1 heading
	Separator          // the ─ before a level-1 or level-2 heading
	Rule               // a thematic break
	InlineCode         // code in a line of text
	Tick               // the backticks around inline code
	CodeBorder         // a code block's box
	CodeLabel          // a code block's language, in its box's top
	Code               // a code block's text and its padding, in its Style's Class
	Bullet             // a list item's bullet or number
	TaskDone           // a done task's ✓
	TaskPending        // a pending task's ○
	QuoteBar           // the ┃ down a quote
	Link               // a link's text
	LinkURL            // a link's destination, after its text
	TableBorder        // a table's box and rules
	TableHeader        // a table's header row
	Image              // an image's text, which a terminal cannot show
)

// Style is how a span is shown.
type Style struct {
	Role   Role
	Level  int             // a heading's level, 1 to 6
	Class  highlight.Class // a code block's syntax class
	Bold   bool
	Italic bool
	Strike bool
}

// Span is a piece of a line in one style.
type Span struct {
	Text  string
	Style Style
}

// Line is a line of spans.
type Line []Span

// String is the line's text, unstyled.
func (l Line) String() string {
	var b strings.Builder
	for _, s := range l {
		b.WriteString(s.Text)
	}
	return b.String()
}

// Width is how many cells the line takes in a terminal.
func (l Line) Width() int {
	w := 0
	for _, s := range l {
		w += ansi.StringWidth(s.Text)
	}
	return w
}

// MinWidth is the narrowest width Render lays a text out for.
const MinWidth = 20

const (
	separatorWidth = 60 // mdterm's rule before a level-1 or level-2 heading
	ruleWidth      = 40 // and a thematic break
	codeWidth      = 40 // the narrowest a code block's box is drawn
	quoteBar       = "  ┃ "
	tabWidth       = 4
)

var md = goldmark.New(goldmark.WithExtensions(extension.GFM))

// SeparatorLine is the rule drawn before a level-1 or level-2 heading that
// follows other text, laid out for width, which is at least MinWidth as in
// Render: for a heading laid out apart from the text before it.
func SeparatorLine(width int) Line {
	return Line{{strings.Repeat("─", min(max(width, MinWidth), separatorWidth)), Style{Role: Separator}}}
}

// Render lays src out in lines that fit width, which is at least MinWidth.
// A table too wide for it, even with each column cut to 3 cells, is wider,
// and so is a line nested in lists or quotes deeper than width leaves room
// for. src is text made safe to draw: valid UTF-8, with no control
// character but a newline or a tab.
func Render(src string, width int) []Line {
	width = max(width, MinWidth)
	r := &renderer{src: []byte(src)}
	doc := md.Parser().Parse(text.NewReader(r.src))
	lines := r.blocks(doc, width, false, false)
	for len(lines) > 0 && len(lines[len(lines)-1]) == 0 {
		lines = lines[:len(lines)-1]
	}
	for i, l := range lines {
		lines[i] = merge(l)
	}
	return lines
}

type renderer struct {
	src []byte
}

// blocks lays out a node's blocks, with a blank line between each two
// unless they are in a tight list, and a separator before a level-1 or
// level-2 heading that follows another block. In a quote, text is italic.
func (r *renderer) blocks(parent ast.Node, width int, quote, tight bool) []Line {
	var out []Line
	for n := parent.FirstChild(); n != nil; n = n.NextSibling() {
		ls := r.block(n, width, quote)
		if len(ls) == 0 {
			continue
		}
		if len(out) > 0 {
			if h, ok := n.(*ast.Heading); ok && h.Level <= 2 {
				out = append(out, nil, SeparatorLine(width), nil)
			} else if !tight {
				out = append(out, nil)
			}
		}
		out = append(out, ls...)
	}
	return out
}

func (r *renderer) block(n ast.Node, width int, quote bool) []Line {
	base := Style{Italic: quote}
	switch n := n.(type) {
	case *ast.Paragraph, *ast.TextBlock:
		return wrap(r.inlines(n, base), width)
	case *ast.Heading:
		return r.heading(n, width, quote)
	case *ast.FencedCodeBlock:
		return codeBlock(string(n.Language(r.src)), r.lines(n), width)
	case *ast.CodeBlock:
		return codeBlock("", r.lines(n), width)
	case *ast.List:
		return r.list(n, width, quote)
	case *ast.Blockquote:
		var out []Line
		for _, l := range r.blocks(n, width-ansi.StringWidth(quoteBar), true, false) {
			if len(l) == 0 {
				out = append(out, Line{{strings.TrimRight(quoteBar, " "), Style{Role: QuoteBar}}})
			} else {
				out = append(out, append(Line{{quoteBar, Style{Role: QuoteBar}}}, l...))
			}
		}
		return out
	case *ast.ThematicBreak:
		return []Line{{{strings.Repeat("─", min(width, ruleWidth)), Style{Role: Rule}}}}
	case *ast.HTMLBlock:
		return r.html(n, width, base)
	case *east.Table:
		return r.table(n, width, quote)
	}
	return r.blocks(n, width, quote, false)
}

// heading is a heading's text, after a ▸ indented by its level from level
// 3, and under a level-1 heading, a ━ as wide as its text.
func (r *renderer) heading(h *ast.Heading, width int, quote bool) []Line {
	st := Style{Role: Heading, Level: h.Level, Bold: h.Level <= 3, Italic: quote}
	marker := ""
	if h.Level >= 3 {
		marker = strings.Repeat("  ", h.Level-3) + "▸ "
	}
	lines := wrap(r.inlines(h, st), width-ansi.StringWidth(marker))
	if marker != "" {
		lines = hang(lines, Span{marker, Style{Role: HeadingMarker, Level: h.Level}})
	}
	if h.Level == 1 {
		w := 0
		for _, l := range lines {
			w = max(w, l.Width())
		}
		if w > 0 {
			lines = append(lines, Line{{strings.Repeat("━", w), Style{Role: HeadingRule}}})
		}
	}
	return lines
}

// list is a list's items, each after its bullet, its number or its task's
// mark, and its lines after the first under its text.
func (r *renderer) list(l *ast.List, width int, quote bool) []Line {
	var out []Line
	n := l.Start
	for item := l.FirstChild(); item != nil; item = item.NextSibling() {
		mark := Span{"  • ", Style{Role: Bullet}}
		if l.IsOrdered() {
			mark.Text = fmt.Sprintf("  %d. ", n)
			n++
		}
		if box := taskBox(item); box != nil {
			mark = Span{"  ○ ", Style{Role: TaskPending}}
			if box.IsChecked {
				mark = Span{"  ✓ ", Style{Role: TaskDone}}
			}
		}
		lines := r.blocks(item, width-ansi.StringWidth(mark.Text), quote, l.IsTight)
		if len(lines) == 0 {
			lines = []Line{nil}
		}
		out = append(out, hang(lines, mark)...)
		if !l.IsTight && item.NextSibling() != nil {
			out = append(out, nil)
		}
	}
	return out
}

// taskBox is a list item's task box, the first thing in its text, if it has one.
func taskBox(item ast.Node) *east.TaskCheckBox {
	if first := item.FirstChild(); first != nil {
		if box, ok := first.FirstChild().(*east.TaskCheckBox); ok {
			return box
		}
	}
	return nil
}

// hang puts lead before the first line, and as many spaces before every
// other line that is not blank.
func hang(lines []Line, lead Span) []Line {
	pad := Span{Text: strings.Repeat(" ", ansi.StringWidth(lead.Text))}
	out := make([]Line, len(lines))
	for i, l := range lines {
		switch {
		case i == 0:
			out[i] = append(Line{lead}, l...)
		case len(l) > 0:
			out[i] = append(Line{pad}, l...)
		}
	}
	return out
}

// lines is a block's text, as it is in the source.
func (r *renderer) lines(n ast.Node) string {
	var b strings.Builder
	segs := n.Lines()
	for i := range segs.Len() {
		seg := segs.At(i)
		b.Write(seg.Value(r.src))
	}
	return b.String()
}

var (
	htmlComment = regexp.MustCompile(`(?s)<!--.*?-->`)
	htmlTag     = regexp.MustCompile(`</?[A-Za-z][^>]*>`)
)

// html is the text of an HTML block, without its tags and comments: the
// summary of a <details>, and nothing of the marker kingpin puts at the top
// of a review comment.
func (r *renderer) html(n *ast.HTMLBlock, width int, st Style) []Line {
	src := r.lines(n)
	if n.HasClosure() {
		src += string(n.ClosureLine.Value(r.src))
	}
	src = htmlTag.ReplaceAllString(htmlComment.ReplaceAllString(src, ""), "")
	var spans []Span
	for l := range strings.SplitSeq(src, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			if len(spans) > 0 {
				spans = append(spans, Span{"\n", st})
			}
			spans = append(spans, Span{string(util.ResolveEntityNames(util.ResolveNumericReferences([]byte(l)))), st})
		}
	}
	if len(spans) == 0 {
		return nil
	}
	return wrap(spans, width)
}

// inlines is the text of a block, or of an inline node, in spans: each piece
// in st, but for the styles its own Markdown adds. An inline tag that is a
// placeholder shows as written, a <br> breaks the line, a list item starts a
// line with a bullet, and the other tags that format show nothing (see
// html.go). A block neither starts nor ends with a break a tag made.
func (r *renderer) inlines(parent ast.Node, st Style) []Span {
	var out []Span
	literal := literalTags(r.src, parent)
	for n := parent.FirstChild(); n != nil; n = n.NextSibling() {
		switch n := n.(type) {
		case *ast.Text:
			v := n.Segment.Value(r.src)
			if !n.IsRaw() {
				v = util.ResolveEntityNames(util.ResolveNumericReferences(util.UnescapePunctuations(v)))
			}
			out = append(out, Span{plainTabs(string(v)), st})
			switch {
			case n.HardLineBreak():
				out = append(out, Span{"\n", st})
			case n.SoftLineBreak():
				out = append(out, Span{" ", st})
			}
		case *ast.String:
			out = append(out, Span{plainTabs(string(n.Value)), st})
		case *ast.CodeSpan:
			var code strings.Builder
			for c := n.FirstChild(); c != nil; c = c.NextSibling() {
				if t, ok := c.(*ast.Text); ok {
					code.Write(t.Segment.Value(r.src))
				}
			}
			tick := Span{"`", Style{Role: Tick}}
			out = append(out, tick, Span{plainTabs(strings.ReplaceAll(code.String(), "\n", " ")), Style{Role: InlineCode}}, tick)
		case *ast.Emphasis:
			s := st
			if n.Level >= 2 {
				s.Bold = true
			} else {
				s.Italic = true
			}
			out = append(out, r.inlines(n, s)...)
		case *east.Strikethrough:
			s := st
			s.Strike = true
			out = append(out, r.inlines(n, s)...)
		case *ast.Link:
			s := st
			s.Role = Link
			label := r.inlines(n, s)
			out = append(out, label...)
			if dest := string(n.Destination); dest != "" && dest != Line(label).String() {
				out = append(out, Span{" ", st}, Span{dest, Style{Role: LinkURL}})
			}
		case *ast.AutoLink:
			s := st
			s.Role = Link
			out = append(out, Span{string(n.Label(r.src)), s})
		case *ast.Image:
			s := st
			s.Role, s.Italic = Image, true
			alt := r.inlines(n, s)
			if Line(alt).String() == "" {
				alt = []Span{{"image", s}}
			}
			out = append(out, alt...)
		case *ast.RawHTML:
			raw := rawText(r.src, n)
			switch t := parseTag(raw); {
			case literal[n]:
				out = append(out, Span{plainTabs(strings.ReplaceAll(raw, "\n", " ")), st})
			case t.name == "br":
				out = append(out, Span{"\n", st})
			case t.name == "li" && !t.closing:
				out = append(out, Span{"\n", st}, Span{"• ", Style{Role: Bullet}})
			}
		case *east.TaskCheckBox:
			// A task's box is its list item's mark.
		default:
			out = append(out, r.inlines(n, st)...)
		}
	}
	if parent.Type() == ast.TypeBlock {
		// A hard line break neither starts nor ends a block, so a break
		// here is a tag's, and so is the space around it.
		blank := func(s Span) bool { return strings.TrimSpace(s.Text) == "" }
		for len(out) > 0 && blank(out[0]) {
			out = out[1:]
		}
		for len(out) > 0 && blank(out[len(out)-1]) {
			out = out[:len(out)-1]
		}
	}
	return out
}

// plainTabs is text with each tab a space: a line of text has no columns
// for a tab to reach.
func plainTabs(s string) string { return strings.ReplaceAll(s, "\t", " ") }

// codeBlock is code in a rounded box, as wide as its widest line and at
// least codeWidth, with its language in the top border, and colored when
// highlight colors that language. A line too long for width goes on, cut,
// on the next.
func codeBlock(lang, code string, width int) []Line {
	lang = strings.TrimSpace(lang)
	code = strings.TrimRight(code, "\n")
	var src []highlight.Span
	if l := highlight.Named(lang); l != highlight.None {
		src, _ = highlight.Highlight(l, code)
	}
	if src == nil {
		src = []highlight.Span{{Text: code}}
	}
	var rows []Line
	if code != "" {
		rows = []Line{nil}
		col := 0
		for _, s := range src {
			for i, piece := range strings.Split(s.Text, "\n") {
				if i > 0 {
					rows = append(rows, nil)
					col = 0
				}
				var t strings.Builder
				for j, part := range strings.Split(piece, "\t") {
					if j > 0 {
						n := tabWidth - col%tabWidth
						t.WriteString(strings.Repeat(" ", n))
						col += n
					}
					t.WriteString(part)
					col += ansi.StringWidth(part)
				}
				if t.Len() > 0 {
					rows[len(rows)-1] = append(rows[len(rows)-1], Span{t.String(), Style{Role: Code, Class: s.Class}})
				}
			}
		}
	}
	widest := 0
	for _, l := range rows {
		widest = max(widest, l.Width())
	}
	content := max(min(max(widest, codeWidth), width-6), 1)
	inner := content + 2
	border := Style{Role: CodeBorder}
	label := ""
	if lang != "" {
		label = " " + lang + " "
	}
	if ansi.StringWidth(label) > inner-1 {
		label = ""
	}
	top := Line{{"  ╭─", border}}
	if label != "" {
		top = append(top, Span{label, Style{Role: CodeLabel}})
	}
	top = append(top, Span{strings.Repeat("─", inner-1-ansi.StringWidth(label)) + "╮", border})
	out := []Line{top}
	pad := Style{Role: Code}
	for _, row := range rows {
		for _, piece := range cut(row, content) {
			l := Line{{"  │", border}, {" ", pad}}
			l = append(l, piece...)
			l = append(l, Span{strings.Repeat(" ", content-piece.Width()+1), pad}, Span{"│", border})
			out = append(out, l)
		}
	}
	return append(out, Line{{"  ╰" + strings.Repeat("─", inner) + "╯", border}})
}

// cut is a line in pieces of at most width cells, cut anywhere: a code
// block's line, which has no place to break.
func cut(l Line, width int) []Line {
	var out []Line
	var cur Line
	w := 0
	for _, s := range l {
		var t strings.Builder
		for _, c := range s.Text {
			cw := ansi.StringWidth(string(c))
			if w+cw > width && w > 0 {
				if t.Len() > 0 {
					cur = append(cur, Span{t.String(), s.Style})
					t.Reset()
				}
				out = append(out, cur)
				cur, w = nil, 0
			}
			t.WriteRune(c)
			w += cw
		}
		if t.Len() > 0 {
			cur = append(cur, Span{t.String(), s.Style})
		}
	}
	return append(out, cur)
}

// table is a table in a rounded box, a rule between each two rows, its
// header in its own style. Columns that do not fit width are narrowed, the
// widest the most, and their cells wrap.
func (r *renderer) table(t *east.Table, width int, quote bool) []Line {
	cols := len(t.Alignments)
	if cols == 0 {
		return nil
	}
	var rows [][][]Span
	for row := t.FirstChild(); row != nil; row = row.NextSibling() {
		_, head := row.(*east.TableHeader)
		cells := make([][]Span, cols)
		i := 0
		for c := row.FirstChild(); c != nil && i < cols; c = c.NextSibling() {
			cells[i] = r.inlines(c, Style{Italic: quote})
			if head {
				for j := range cells[i] {
					cells[i][j].Style.Role, cells[i][j].Style.Bold = TableHeader, true
				}
			}
			i++
		}
		rows = append(rows, cells)
	}
	widths := make([]int, cols)
	for _, row := range rows {
		for i, c := range row {
			// A cell's widest line: a <br> or a list item breaks it.
			for _, l := range wrap(c, math.MaxInt) {
				widths[i] = max(widths[i], l.Width())
			}
		}
	}
	fit(widths, width-3-3*cols)
	border := Style{Role: TableBorder}
	rule := func(left, mid, right string) Line {
		var b strings.Builder
		b.WriteString("  " + left)
		for i, w := range widths {
			if i > 0 {
				b.WriteString(mid)
			}
			b.WriteString(strings.Repeat("─", w+2))
		}
		b.WriteString(right)
		return Line{{b.String(), border}}
	}
	out := []Line{rule("╭", "┬", "╮")}
	for ri, row := range rows {
		if ri > 0 {
			out = append(out, rule("├", "┼", "┤"))
		}
		wrapped := make([][]Line, cols)
		height := 1
		for i, c := range row {
			wrapped[i] = wrap(c, widths[i])
			height = max(height, len(wrapped[i]))
		}
		for v := range height {
			l := Line{{"  │", border}}
			for i, w := range widths {
				var piece Line
				if v < len(wrapped[i]) {
					piece = wrapped[i][v]
				}
				left, right := 0, w-piece.Width()
				switch t.Alignments[i] {
				case east.AlignRight:
					left, right = right, 0
				case east.AlignCenter:
					left, right = right/2, right-right/2
				}
				l = append(l, Span{Text: " " + strings.Repeat(" ", left)})
				l = append(l, piece...)
				l = append(l, Span{Text: strings.Repeat(" ", max(right, 0)) + " "}, Span{"│", border})
			}
			out = append(out, l)
		}
	}
	return append(out, rule("╰", "┴", "╯"))
}

// fit narrows the columns to room, as mdterm does: a column wider than an
// even share of it gives up room in proportion to its width. None is
// narrower than 3, and unlike mdterm's, a column is widened to 3 before the
// room is shared, so the columns fit when they can.
func fit(widths []int, room int) {
	total := 0
	for i := range widths {
		widths[i] = max(widths[i], 3)
		total += widths[i]
	}
	if room > 0 && total > room {
		share := room / len(widths)
		fixed, flex, wide := 0, 0, 0
		for _, w := range widths {
			if w <= share {
				fixed += w
			} else {
				flex += w
				wide++
			}
		}
		avail := max(room-fixed, 0)
		left := avail
		for i, w := range widths {
			if w <= share {
				continue
			}
			wide--
			if wide == 0 {
				widths[i] = left
				continue
			}
			widths[i] = max(w*avail/flex, 3)
			left = max(left-widths[i], 0)
		}
	}
	for i := range widths {
		widths[i] = max(widths[i], 3)
	}
}

// token is a word, a run of spaces, or a line break, in the spans it spans.
type token struct {
	spans []Span
	width int
	kind  byte // 'w' a word, ' ' spaces, '\n' a line break
}

// tokens splits spans into words, spaces and line breaks. A word can span
// styles, as **bold**ness does.
func tokens(spans []Span) []token {
	var out []token
	for _, s := range spans {
		for len(s.Text) > 0 {
			kind := byte('w')
			end := strings.IndexAny(s.Text, " \n")
			switch {
			case s.Text[0] == '\n':
				kind, end = '\n', 1
			case s.Text[0] == ' ':
				kind = ' '
				end = len(s.Text) - len(strings.TrimLeft(s.Text, " "))
			case end < 0:
				end = len(s.Text)
			}
			piece := Span{s.Text[:end], s.Style}
			s.Text = s.Text[end:]
			if n := len(out); n > 0 && kind != '\n' && out[n-1].kind == kind {
				out[n-1].spans = append(out[n-1].spans, piece)
				out[n-1].width += ansi.StringWidth(piece.Text)
				continue
			}
			out = append(out, token{[]Span{piece}, ansi.StringWidth(piece.Text), kind})
		}
	}
	return out
}

// wrap lays spans out in lines of at most width cells, breaking at spaces,
// which a break drops, and at line breaks. A word longer than a line is cut.
// There is always at least one line.
func wrap(spans []Span, width int) []Line {
	width = max(width, 1)
	var lines []Line
	var cur Line
	w := 0
	var gap *token
	for _, t := range tokens(spans) {
		switch t.kind {
		case '\n':
			lines = append(lines, cur)
			cur, w, gap = nil, 0, nil
		case ' ':
			gap = &t // dropped if a line starts after it
		default:
			gw := 0
			if gap != nil {
				gw = gap.width
			}
			switch {
			case len(cur) > 0 && w+gw+t.width <= width:
				if gap != nil {
					cur = append(cur, gap.spans...)
				}
				cur = append(cur, t.spans...)
				w += gw + t.width
			case t.width <= width:
				if len(cur) > 0 {
					lines = append(lines, cur)
				}
				cur, w = append(Line(nil), t.spans...), t.width
			default:
				if len(cur) > 0 {
					lines = append(lines, cur)
				}
				pieces := cut(t.spans, width)
				lines = append(lines, pieces[:len(pieces)-1]...)
				cur = pieces[len(pieces)-1]
				w = cur.Width()
			}
			gap = nil
		}
	}
	return append(lines, cur)
}

// merge joins the neighboring spans of a line that share a style.
func merge(l Line) Line {
	var out Line
	for _, s := range l {
		if s.Text == "" {
			continue
		}
		if n := len(out); n > 0 && out[n-1].Style == s.Style {
			out[n-1].Text += s.Text
			continue
		}
		out = append(out, s)
	}
	return out
}
