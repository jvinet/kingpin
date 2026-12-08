// Package highlight colors code for reading in the full-screen view: a
// shell command a worker ran, and the fenced code blocks of a reply, a
// prompt or a review. It is a port of Hangman's highlighter, so that code
// reads the same in kingpin as it does there.
//
//   - Bash is colored from the syntax tree of mvdan.cc/sh, so a
//     here-document ends where bash ends it.
//   - SQL is read by psql's rules: an E'...' string takes backslash escapes,
//     block comments nest, and a backslash command ends with its line.
//   - Python is read by its tokenizer's rules for strings and comments.
//
// Inside a bash command, the script that python, psql, sqlite3 or a shell is
// given in a here-document or after -c is colored in its own language.
//
// Every lexer here is linear in its input: there is no regular expression
// that a worker's text can make backtrack.
package highlight

import (
	"errors"
	"strings"
	"unicode/utf8"
)

// Class is what a run of source text is, for coloring.
type Class uint8

// Classes.
const (
	Plain    Class = iota // names, arguments, punctuation
	Keyword               // reserved words: if, then, def, SELECT
	Command               // a command, function or builtin name, or a psql backslash command
	String                // a quoted string or a here-document body
	Comment               // a comment, and a Markdown code fence
	Variable              // a variable or an expansion: $X, ${X}, :'var', $1
	Number                // a number
	Operator              // pipes, redirects, ;, && and the like
)

// Span is a run of source text in one class.
type Span struct {
	Text  string
	Class Class
}

// Lang is a language that can be colored.
type Lang string

// Languages.
const (
	None   Lang = ""
	Bash   Lang = "bash"
	Python Lang = "python"
	SQL    Lang = "sql"
)

// Reasons a text is not colored.
var (
	ErrNoParse  = errors.New("it does not parse")
	ErrSettings = errors.New("it changes a setting that decides how psql reads it")
	ErrNoLexer  = errors.New("there is no lexer for this language")
)

// Named returns the language a name stands for: a Markdown fence's info
// string, or the language a harness adapter gave a tool call. A name it does
// not know is None.
func Named(name string) Lang {
	if f := strings.Fields(name); len(f) > 0 {
		name = f[0]
	}
	switch strings.ToLower(name) {
	case "bash", "sh", "shell", "zsh", "ksh", "dash":
		return Bash
	case "python", "python3", "py", "py3":
		return Python
	case "sql", "psql", "postgresql", "postgres", "pgsql", "sqlite", "sqlite3":
		return SQL
	}
	return None
}

// Highlight splits src into runs that join back to exactly src, each with
// its class. When src can't be colored, it returns no runs and an error
// that says why.
func Highlight(lang Lang, src string) ([]Span, error) {
	p := &painter{src: src}
	if err := p.lang(lang, 0, len(src)); err != nil {
		return nil, err
	}
	return p.spans(), nil
}

// Markdown colors Markdown text: each fenced code block whose info string
// names a language this package colors is colored in it, and each fence is
// drawn as a comment. Everything else, and a block that does not color, is
// Plain. The runs join back to exactly src.
func Markdown(src string) []Span {
	p := &painter{src: src}
	var (
		open  bool
		fence string // the opening fence's marker: ``` or ~~~, or longer
		lang  Lang
		body  int // where the open block's body starts
	)
	for at := 0; at < len(src); {
		next := len(src)
		if nl := strings.IndexByte(src[at:], '\n'); nl >= 0 {
			next = at + nl + 1
		}
		line := strings.TrimSuffix(src[at:next], "\n")
		trimmed := strings.TrimLeft(line, " ")
		fenced := len(line)-len(trimmed) <= 3 // CommonMark: a fence is indented by at most 3 spaces
		switch {
		case !open && fenced:
			if marker, info, ok := opensFence(trimmed); ok {
				open, fence, lang, body = true, marker, Named(info), next
				p.paint(at, at+len(line), Comment)
			}
		case open && fenced && closesFence(trimmed, fence):
			_ = p.lang(lang, body, at) // a block that does not color stays Plain
			p.paint(at, at+len(line), Comment)
			open = false
		}
		at = next
	}
	if open { // an unclosed block runs to the end of the text
		_ = p.lang(lang, body, len(src))
	}
	return p.spans()
}

// opensFence reads a line that opens a fenced code block: three or more
// backticks or tildes, and an info string. A backtick fence's info string
// holds no backtick, or the line is inline code instead.
func opensFence(line string) (marker, info string, ok bool) {
	if !strings.HasPrefix(line, "```") && !strings.HasPrefix(line, "~~~") {
		return "", "", false
	}
	n := 0
	for n < len(line) && line[n] == line[0] {
		n++
	}
	marker, info = line[:n], strings.TrimSpace(line[n:])
	if line[0] == '`' && strings.Contains(info, "`") {
		return "", "", false
	}
	return marker, info, true
}

// closesFence reports whether a line closes the block marker opened: the
// same character, at least as many times, and nothing after it but blanks.
func closesFence(line, marker string) bool {
	n := 0
	for n < len(line) && line[n] == marker[0] {
		n++
	}
	return n >= len(marker) && strings.TrimSpace(line[n:]) == ""
}

// paintOp gives the bytes [from, to) a class.
type paintOp struct {
	from, to int
	class    Class
}

// painter collects classes for byte ranges of the source. A later paint
// wins, so a construct is painted first and what it contains over it.
type painter struct {
	src string
	ops []paintOp
}

func (p *painter) paint(from, to int, c Class) {
	from, to = max(from, 0), min(to, len(p.src))
	if from < to {
		p.ops = append(p.ops, paintOp{from: from, to: to, class: c})
	}
}

// lang colors src[from:to] in lang, over whatever was painted there. When
// it can't be colored, nothing is painted and the error says why.
func (p *painter) lang(lang Lang, from, to int) error {
	sub := &painter{src: p.src[from:to]}
	switch lang {
	case Bash:
		if err := paintBash(sub); err != nil {
			return err
		}
	case Python:
		lexPython(sub)
	case SQL:
		if changesSQLReading(sub.src) || !lexSQL(sub) {
			return ErrSettings
		}
	default:
		return ErrNoLexer
	}
	p.paint(from, to, Plain)
	for _, op := range sub.ops {
		p.paint(from+op.from, from+op.to, op.class)
	}
	return nil
}

// classes resolves the paints, last first: each byte takes the class of the
// last paint that covers it, Plain if none does. next skips the bytes
// already decided, so each byte is assigned once, however deeply the paints
// nest.
func (p *painter) classes() []Class {
	out := make([]Class, len(p.src))
	next := make([]int32, len(p.src)+1)
	for i := range next {
		next[i] = int32(i) // a text shown in the view is far below 2 GiB
	}
	find := func(i int32) int32 {
		for next[i] != i {
			next[i] = next[next[i]]
			i = next[i]
		}
		return i
	}
	for k := len(p.ops) - 1; k >= 0; k-- {
		op := p.ops[k]
		for i := find(int32(op.from)); int(i) < op.to; i = find(i) {
			out[i] = op.class
			next[i] = i + 1
		}
	}
	return out
}

// spans joins bytes of one class into runs. A run only ends where a
// character starts, so none splits a UTF-8 sequence.
func (p *painter) spans() []Span {
	classes := p.classes()
	var out []Span
	start := 0
	for i := 1; i <= len(p.src); i++ {
		if i < len(p.src) && (classes[i] == classes[start] || !utf8.RuneStart(p.src[i])) {
			continue
		}
		out = append(out, Span{Text: p.src[start:i], Class: classes[start]})
		start = i
	}
	return out
}
