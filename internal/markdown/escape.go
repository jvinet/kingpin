package markdown

import (
	"slices"
	"strings"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

// EscapeLiteralTags puts a backslash before each inline tag in src that is a
// placeholder, so that GitHub shows it as written, as the view does, rather
// than hiding it as HTML or, for an unclosed <b>, making the rest of its
// paragraph bold. Code, HTML blocks and the tags that format are left as
// they are. A tag already escaped is text, so the result escapes nothing
// more a second time.
func EscapeLiteralTags(src string) string {
	b := []byte(src)
	doc := md.Parser().Parse(text.NewReader(b))
	var at []int
	seen := map[ast.Node]bool{}
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		h, ok := n.(*ast.RawHTML)
		if !entering || !ok || seen[h.Parent()] {
			return ast.WalkContinue, nil
		}
		seen[h.Parent()] = true
		for t := range literalTags(b, h.Parent()) {
			at = append(at, t.(*ast.RawHTML).Segments.At(0).Start)
		}
		return ast.WalkContinue, nil
	})
	if len(at) == 0 {
		return src
	}
	var out strings.Builder
	last := 0
	slices.Sort(at)
	for _, i := range at {
		out.Write(b[last:i])
		out.WriteByte('\\')
		last = i
	}
	out.Write(b[last:])
	return out.String()
}
