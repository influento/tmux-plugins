// Package draw lays out lines of coloured text, cell by cell, for the
// dashboard, the resume popup and the panel.
package draw

import (
	"strconv"
	"strings"

	"github.com/influento/tmux-plugins/internal/cells"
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

// Width is how many cells text takes.
func Width(text string) int { return cells.Width(text) }

// Cut cuts text to w cells, the last an ellipsis when it cuts.
func Cut(text string, w int) string {
	if Width(text) <= w {
		return text
	}
	if w < 1 {
		return ""
	}
	return cells.Cut(text, w-1) + "…"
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
			head := cells.Cut(word, w)
			if head == "" { // a character wider than the line
				break
			}
			out, word = append(out, head), word[len(head):]
		}
		cur = word
	}
	return append(out, cur)
}

// Text is a run of text in fg.
func Text(text, fg string) Seg { return Seg{Text: text, Fg: fg} }

// Bold is a bold run of text in fg.
func Bold(text, fg string) Seg { return Seg{Text: text, Fg: fg, Bold: true} }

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
		x.Text = cells.Cut(x.Text, w-n)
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
