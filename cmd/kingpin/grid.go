package main

import (
	"io"
	"strings"
	"unicode/utf8"

	"github.com/pinpredict/kingpin/internal/console"
)

// grid lays out rows of painted cells in columns two spaces apart, as
// text/tabwriter does with a padding of 2: a column is as wide as its widest
// cell, and a row's last cell is not padded. It measures a cell by its
// text, as tabwriter does, so the styles painted on it do not move the
// columns, and the plain output is tabwriter's to the byte.
type grid struct {
	paint console.Painter
	rows  [][]piece
}

// piece is a cell, or part of one: its text, and the text painted.
type piece struct{ text, painted string }

// cell paints text in a style.
func (g *grid) cell(text string, s console.Style) piece {
	return piece{text: text, painted: g.paint(text, s)}
}

// join makes one cell of pieces painted in their own styles.
func join(pieces ...piece) piece {
	var c piece
	for _, p := range pieces {
		c.text += p.text
		c.painted += p.painted
	}
	return c
}

func (g *grid) row(cells ...piece) { g.rows = append(g.rows, cells) }

func (g *grid) write(w io.Writer) {
	var widths []int
	for _, r := range g.rows {
		for i, c := range r[:len(r)-1] {
			if i == len(widths) {
				widths = append(widths, 0)
			}
			widths[i] = max(widths[i], utf8.RuneCountInString(c.text))
		}
	}
	var b strings.Builder
	for _, r := range g.rows {
		for i, c := range r {
			b.WriteString(c.painted)
			if i < len(r)-1 {
				b.WriteString(strings.Repeat(" ", widths[i]-utf8.RuneCountInString(c.text)+2))
			}
		}
		b.WriteByte('\n')
	}
	_, _ = io.WriteString(w, b.String())
}
