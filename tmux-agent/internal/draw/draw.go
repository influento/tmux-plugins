// Package draw lays out lines of coloured text, cell by cell, for what
// tmux-agent draws on a whole terminal: the dashboard and the resume popup.
package draw

import (
	"strconv"
	"strings"
	"unicode"
)

// Seg is a run of text in one look.
type Seg struct {
	Text   string
	Fg, Bg string // #rrggbb; Bg "" is the screen's
	Bold   bool
	Click  string // what a click on it picks, or ""
}

// Line is a row of the screen.
type Line []Seg

// wide are the characters a terminal draws two cells wide: East Asian ones
// and the emoji that are so without a variation selector.
var wide = &unicode.RangeTable{
	R16: []unicode.Range16{
		{Lo: 0x1100, Hi: 0x115f, Stride: 1},
		{Lo: 0x231a, Hi: 0x231b, Stride: 1},
		{Lo: 0x23e9, Hi: 0x23ec, Stride: 1},
		{Lo: 0x23f0, Hi: 0x23f3, Stride: 3},
		{Lo: 0x25fd, Hi: 0x25fe, Stride: 1},
		{Lo: 0x2614, Hi: 0x2615, Stride: 1},
		{Lo: 0x2648, Hi: 0x2653, Stride: 1},
		{Lo: 0x267f, Hi: 0x2693, Stride: 20},
		{Lo: 0x26a1, Hi: 0x26a1, Stride: 1},
		{Lo: 0x26aa, Hi: 0x26ab, Stride: 1},
		{Lo: 0x26bd, Hi: 0x26be, Stride: 1},
		{Lo: 0x26c4, Hi: 0x26c5, Stride: 1},
		{Lo: 0x26ce, Hi: 0x26d4, Stride: 6},
		{Lo: 0x26ea, Hi: 0x26ea, Stride: 1},
		{Lo: 0x26f2, Hi: 0x26f3, Stride: 1},
		{Lo: 0x26f5, Hi: 0x26fa, Stride: 5},
		{Lo: 0x26fd, Hi: 0x2705, Stride: 8},
		{Lo: 0x270a, Hi: 0x270b, Stride: 1},
		{Lo: 0x2728, Hi: 0x274c, Stride: 36},
		{Lo: 0x274e, Hi: 0x274e, Stride: 1},
		{Lo: 0x2753, Hi: 0x2755, Stride: 1},
		{Lo: 0x2757, Hi: 0x2757, Stride: 1},
		{Lo: 0x2795, Hi: 0x2797, Stride: 1},
		{Lo: 0x27b0, Hi: 0x27bf, Stride: 15},
		{Lo: 0x2b1b, Hi: 0x2b1c, Stride: 1},
		{Lo: 0x2b50, Hi: 0x2b55, Stride: 5},
		{Lo: 0x2e80, Hi: 0x303e, Stride: 1},
		{Lo: 0x3041, Hi: 0xa4cf, Stride: 1},
		{Lo: 0xa960, Hi: 0xa97f, Stride: 1},
		{Lo: 0xac00, Hi: 0xd7a3, Stride: 1},
		{Lo: 0xf900, Hi: 0xfaff, Stride: 1},
		{Lo: 0xfe30, Hi: 0xfe6f, Stride: 1},
		{Lo: 0xff00, Hi: 0xff60, Stride: 1},
		{Lo: 0xffe0, Hi: 0xffe6, Stride: 1},
	},
	R32: []unicode.Range32{
		{Lo: 0x1f004, Hi: 0x1f004, Stride: 1},
		{Lo: 0x1f0cf, Hi: 0x1f0cf, Stride: 1},
		{Lo: 0x1f18e, Hi: 0x1f19a, Stride: 1},
		{Lo: 0x1f200, Hi: 0x1f320, Stride: 1},
		{Lo: 0x1f32d, Hi: 0x1f64f, Stride: 1},
		{Lo: 0x1f680, Hi: 0x1f6fc, Stride: 1},
		{Lo: 0x1f7e0, Hi: 0x1f7eb, Stride: 1},
		{Lo: 0x1f90c, Hi: 0x1faff, Stride: 1},
		{Lo: 0x20000, Hi: 0x3fffd, Stride: 1},
	},
}

// cells is how many cells the terminal gives r.
func cells(r rune) int {
	switch {
	case r < 0x300:
		return 1
	case unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf):
		return 0
	case unicode.Is(wide, r):
		return 2
	}
	return 1
}

// Width is how many cells text takes.
func Width(text string) (n int) {
	for _, r := range text {
		n += cells(r)
	}
	return n
}

// cut is the start of text that fits in w cells.
func cut(text string, w int) string {
	n := 0
	for i, r := range text {
		if n += cells(r); n > w {
			return text[:i]
		}
	}
	return text
}

// Cut cuts text to w cells, the last an ellipsis when it cuts.
func Cut(text string, w int) string {
	if Width(text) <= w {
		return text
	}
	if w < 1 {
		return ""
	}
	return cut(text, w-1) + "…"
}

// Wrap breaks text at spaces into lines of at most w cells; a word longer
// than a line is cut into lines.
func Wrap(text string, w int) []string {
	var out []string
	cur := ""
	for word := range strings.FieldsSeq(text) {
		if cur != "" && Width(cur)+1+Width(word) <= w {
			cur += " " + word
			continue
		}
		if cur != "" {
			out = append(out, cur)
		}
		for Width(word) > w {
			head := cut(word, w)
			if head == "" { // a character wider than the line
				break
			}
			out, word = append(out, head), word[len(head):]
		}
		cur = word
	}
	return append(out, cur)
}

// Spaces is n blank cells.
func Spaces(n int) Seg { return Seg{Text: strings.Repeat(" ", max(0, n))} }

// Width is how many cells the line takes.
func (l Line) Width() (n int) {
	for _, x := range l {
		n += Width(x.Text)
	}
	return n
}

// Fit cuts or pads the line to w cells.
func (l Line) Fit(w int) Line {
	var out Line
	n := 0
	for _, x := range l {
		if n >= w {
			break
		}
		x.Text = cut(x.Text, w-n)
		out = append(out, x)
		n += Width(x.Text)
	}
	if n < w {
		out = append(out, Spaces(w-n))
	}
	return out
}

// Cut cuts the line to w cells, the last an ellipsis when it cuts.
func (l Line) Cut(w int) Line {
	if l.Width() <= w {
		return l
	}
	if w < 1 {
		return nil
	}
	out := l.Fit(w - 1)
	last := l[min(max(len(out), 1), len(l))-1] // Fit can add blank cells
	last.Text = "…"
	return append(out, last)
}

// Right puts the line at the right of w cells.
func (l Line) Right(w int) Line { return append(Line{Spaces(w - l.Width())}, l...) }

// ANSI is the line in a terminal's escapes, on the base colour.
func (l Line) ANSI(base string) string {
	var b strings.Builder
	for _, x := range l {
		bg := x.Bg
		if bg == "" {
			bg = base
		}
		b.WriteString("\x1b[0;48;2;" + rgb(bg))
		if x.Bold {
			b.WriteString(";1")
		}
		b.WriteString(";38;2;" + rgb(x.Fg) + "m" + x.Text)
	}
	b.WriteString("\x1b[0;48;2;" + rgb(base) + "m\x1b[K\x1b[0m")
	return b.String()
}

// rgb is #rrggbb as an escape's r;g;b; white for anything else.
func rgb(hex string) string {
	v, err := strconv.ParseUint(strings.TrimPrefix(hex, "#"), 16, 32)
	if err != nil || len(hex) != 7 {
		return "255;255;255"
	}
	return strconv.Itoa(int(v>>16)) + ";" + strconv.Itoa(int(v>>8&0xff)) + ";" + strconv.Itoa(int(v&0xff))
}
