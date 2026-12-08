package main

import (
	"io"
	"strings"

	"github.com/pinpredict/kingpin/internal/console"
)

// grid lays out rows of painted cells in columns two spaces apart, as
// text/tabwriter does with a padding of 2: a column is as wide as its widest
// cell, and a row's last cell is not padded. It measures a cell by its
// text, as tabwriter does, so the styles painted on it do not move the
// columns, and with no width, the plain output is tabwriter's to the byte.
//
// Given the terminal's width, it wraps a row's last cell within its own
// column, so that a long value goes on under itself rather than under the
// columns before it.
type grid struct {
	paint console.Painter
	width int // the terminal's width, to wrap the last cells to; 0 wraps nothing
	rows  [][]piece
}

// piece is a cell, or part of one: each rune of its text with its style, and
// where a line may break.
type piece struct {
	text   []rune
	styles []console.Style
	// breaks marks the spaces a line may break at: every space of a text, but
	// in a command only the spaces between its words.
	breaks []bool
	// command is a shell command: a line of it that breaks ends in " \", so
	// that its lines, pasted, are still one command.
	command bool
}

// cell is text in a style.
func (g *grid) cell(text string, s console.Style) piece {
	var p piece
	for _, r := range text {
		p.text = append(p.text, r)
		p.styles = append(p.styles, s)
		p.breaks = append(p.breaks, r == ' ')
	}
	return p
}

// command is a shell command of words already quoted, which a line breaks
// only between.
func (g *grid) command(words ...string) piece {
	var p piece
	for i, w := range words {
		if i > 0 {
			p = join(p, g.cell(" ", console.StyleNone))
		}
		c := g.cell(w, console.StyleNone)
		clear(c.breaks)
		p = join(p, c)
	}
	p.command = true
	return p
}

// join makes one cell of pieces painted in their own styles.
func join(pieces ...piece) piece {
	var c piece
	for _, p := range pieces {
		c.text = append(c.text, p.text...)
		c.styles = append(c.styles, p.styles...)
		c.breaks = append(c.breaks, p.breaks...)
		c.command = c.command || p.command
	}
	return c
}

func (g *grid) row(cells ...piece) { g.rows = append(g.rows, cells) }

// minWrap is the narrowest column a cell is wrapped to. Narrower, a value
// would take a line for every few words, and the terminal's own wrapping
// reads better.
const minWrap = 20

func (g *grid) write(w io.Writer) {
	var widths []int
	for _, r := range g.rows {
		for i, c := range r[:len(r)-1] {
			if i == len(widths) {
				widths = append(widths, 0)
			}
			widths[i] = max(widths[i], len(c.text))
		}
	}
	var b strings.Builder
	for _, r := range g.rows {
		at := 0
		for i, c := range r[:len(r)-1] {
			b.WriteString(g.painted(c, 0, len(c.text)))
			b.WriteString(strings.Repeat(" ", widths[i]-len(c.text)+2))
			at += widths[i] + 2
		}
		last := r[len(r)-1]
		for n, l := range g.lines(last, g.width-at) {
			if n > 0 {
				b.WriteString("\n" + strings.Repeat(" ", at))
			}
			b.WriteString(g.painted(last, l.from, l.to))
			if l.cont {
				b.WriteString(" \\")
			}
		}
		b.WriteByte('\n')
	}
	_, _ = io.WriteString(w, b.String())
}

// line is a cell's runes from from to to, and whether a command goes on
// after them.
type line struct {
	from, to int
	cont     bool
}

// lines breaks a cell into lines of at most room runes, at its breaks, and
// drops the spaces it breaks at. A word longer than a line is cut, but not a
// command's, which would then be two words: the terminal wraps it. With
// less room than minWrap, or no width, the cell is one line.
func (g *grid) lines(c piece, room int) []line {
	n := len(c.text)
	if g.width <= 0 || room < minWrap || n <= room {
		return []line{{0, n, false}}
	}
	if c.command {
		room -= len(" \\")
	}
	var ls []line
	for from := 0; from < n; {
		if n-from <= room {
			ls = append(ls, line{from, n, false})
			break
		}
		end := -1
		for i := from + room; i > from && end < 0; i-- {
			if c.breaks[i] {
				end = i
			}
		}
		switch {
		case end >= 0:
		case c.command:
			end = n
			for i := from + room; i < n; i++ {
				if c.breaks[i] {
					end = i
					break
				}
			}
		default:
			end = from + room
		}
		next := end
		for next < n && c.breaks[next] {
			next++
		}
		for end > from && c.breaks[end-1] {
			end--
		}
		ls = append(ls, line{from, end, c.command && next < n})
		from = next
	}
	return ls
}

// painted is a cell's runes from from to to, each run of one style painted
// in it.
func (g *grid) painted(c piece, from, to int) string {
	var b strings.Builder
	for i := from; i < to; {
		j := i
		for j < to && c.styles[j] == c.styles[i] {
			j++
		}
		b.WriteString(g.paint(string(c.text[i:j]), c.styles[i]))
		i = j
	}
	return b.String()
}
