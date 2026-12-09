package markdown

import (
	"regexp"
	"strings"

	"github.com/yuin/goldmark/ast"
)

// An inline tag is HTML that Markdown finds inside a paragraph, a heading or
// a table cell. Workers write two kinds. A placeholder, such as <repo>,
// <Account>/<Role> or rounds_<a>_<b>, means the words, and Markdown would
// hide it as a tag. Formatting, such as a <br> or a <ul><li>…</li></ul> list
// in a table cell, means what HTML makes of it. They are told apart by their
// shape: formatting is a comment, a <br>, <hr> or <wbr>, an <img> with
// attributes, a list item, or a tag closed by its match among the same
// node's children. Every other tag is a placeholder, and shows as written.
// A list item counts whether it is closed or not, because HTML lets a list
// item go unclosed.
//
// HTML blocks, a <details> or kingpin's own marker on lines of their own,
// are not inline tags: they keep their text and lose their tags (html).

// tag is an inline tag's shape: its name in lower case, "" for a comment, a
// processing instruction, a declaration or CDATA; whether it closes, or
// closes itself; and whether it has attributes.
type tag struct {
	name                 string
	closing, self, attrs bool
}

var tagName = regexp.MustCompile(`^<(/?)([A-Za-z][A-Za-z0-9-]*)`)

func parseTag(raw string) tag {
	m := tagName.FindStringSubmatch(raw)
	if m == nil {
		return tag{}
	}
	rest := strings.TrimSpace(strings.TrimSuffix(strings.TrimSuffix(raw[len(m[0]):], ">"), "/"))
	return tag{name: strings.ToLower(m[2]), closing: m[1] == "/", self: strings.HasSuffix(raw, "/>"), attrs: rest != ""}
}

// formats reports whether a tag formats whatever its neighbors: the tags that
// are never a placeholder.
func (t tag) formats() bool {
	switch t.name {
	case "", "br", "hr", "wbr", "li":
		return true
	case "img":
		return t.attrs
	}
	return false
}

// rawText is an inline tag as it was written.
func rawText(src []byte, n *ast.RawHTML) string {
	var b strings.Builder
	for i := range n.Segments.Len() {
		seg := n.Segments.At(i)
		b.Write(seg.Value(src))
	}
	return b.String()
}

// literalTags returns the inline tags among parent's children that are
// placeholders, which show as written. A tag that formats, an open tag
// closed by a later tag of its name, and that closing tag, are formatting.
func literalTags(src []byte, parent ast.Node) map[ast.Node]bool {
	var literal map[ast.Node]bool
	type open struct {
		name string
		n    ast.Node
	}
	var stack []open
	for n := parent.FirstChild(); n != nil; n = n.NextSibling() {
		h, ok := n.(*ast.RawHTML)
		if !ok {
			continue
		}
		if literal == nil {
			literal = map[ast.Node]bool{}
		}
		t := parseTag(rawText(src, h))
		switch {
		case t.formats():
		case t.self:
			literal[n] = true
		case !t.closing:
			stack = append(stack, open{t.name, n})
			literal[n] = true
		default:
			literal[n] = true
			for i := len(stack) - 1; i >= 0; i-- {
				if stack[i].name == t.name {
					delete(literal, stack[i].n)
					delete(literal, n)
					stack = stack[:i]
					break
				}
			}
		}
	}
	return literal
}
