package dashboard

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

// seg is a run of text in one look.
type seg struct {
	text   string
	fg, bg string // #rrggbb; bg "" is the screen's
	bold   bool
	click  string // what a click on it picks (Hit.Pick), or ""
}

// line is a row of the screen.
type line []seg

func s(text, fg string) seg    { return seg{text: text, fg: fg} }
func bold(text, fg string) seg { return seg{text: text, fg: fg, bold: true} }
func runes(text string) int    { return utf8.RuneCountInString(text) }
func spaces(n int) seg         { return seg{text: strings.Repeat(" ", max(0, n))} }
func (l line) width() (n int) {
	for _, x := range l {
		n += runes(x.text)
	}
	return n
}

// fit cuts or pads the line to w cells.
func (l line) fit(w int) line {
	var out line
	n := 0
	for _, x := range l {
		if n >= w {
			break
		}
		if r := []rune(x.text); n+len(r) > w {
			x.text = string(r[:w-n])
		}
		out = append(out, x)
		n += runes(x.text)
	}
	if n < w {
		out = append(out, spaces(w-n))
	}
	return out
}

// right puts the line at the right of w cells.
func (l line) right(w int) line { return append(line{spaces(w - l.width())}, l...) }

// beside puts blocks of lines side by side, gap cells apart; a short block
// is padded with blank lines of its width.
func beside(gap int, blocks ...[]line) []line {
	n := 0
	for _, b := range blocks {
		n = max(n, len(b))
	}
	out := make([]line, n)
	for i := range n {
		for j, b := range blocks {
			if j > 0 {
				out[i] = append(out[i], spaces(gap))
			}
			w := 0
			if len(b) > 0 {
				w = b[0].width()
			}
			if i < len(b) {
				out[i] = append(out[i], b[i]...)
			} else {
				out[i] = append(out[i], spaces(w))
			}
		}
	}
	return out
}

// ansi is the line in a terminal's escapes, on the base colour.
func (l line) ansi(base string) string {
	var b strings.Builder
	for _, x := range l {
		b.WriteString("\x1b[0;48;2;" + rgb(or(x.bg, base)))
		if x.bold {
			b.WriteString(";1")
		}
		b.WriteString(";38;2;" + rgb(x.fg) + "m" + x.text)
	}
	b.WriteString("\x1b[0;48;2;" + rgb(base) + "m\x1b[K\x1b[0m")
	return b.String()
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// rgb is #rrggbb as an escape's r;g;b; white for anything else.
func rgb(hex string) string {
	v, err := strconv.ParseUint(strings.TrimPrefix(hex, "#"), 16, 32)
	if err != nil || len(hex) != 7 {
		return "255;255;255"
	}
	return strconv.Itoa(int(v>>16)) + ";" + strconv.Itoa(int(v>>8&0xff)) + ";" + strconv.Itoa(int(v&0xff))
}

// The eighths of a cell that bars fill.
var (
	eighthsH = []rune(" ▏▎▍▌▋▊▉█")
	eighthsV = []rune(" ▁▂▃▄▅▆▇█")
)

// part is a value of a stacked bar and its colour.
type part struct {
	v      float64
	colour string
}

// hbar is a bar of parts from the left, scale cells a unit, at most width
// cells, to an eighth of a cell. Where two parts meet in a cell, the first
// is the glyph and the second its background.
func hbar(parts []part, scale float64, width int) line {
	type span struct {
		from, to float64
		colour   string
	}
	var spans []span
	pos := 0.0
	for _, p := range parts {
		e := p.v * scale * 8
		spans = append(spans, span{pos, pos + e, p.colour})
		pos += e
	}
	cells := min(width, int(pos+7)/8)
	var out line
	for c := range cells {
		lo, hi := float64(c*8), float64(c*8+8)
		var cover []span
		for _, x := range spans {
			if a, b := max(x.from, lo), min(x.to, hi); b > a {
				cover = append(cover, span{a - lo, b - lo, x.colour})
			}
		}
		switch {
		case len(cover) == 0:
			out = append(out, spaces(1))
		case len(cover) == 1:
			out = append(out, s(string(eighthsH[max(1, min(8, int(cover[0].to-cover[0].from+0.5)))]), cover[0].colour))
		default:
			out = append(out, seg{text: string(eighthsH[max(1, min(7, int(cover[0].to-cover[0].from+0.5)))]), fg: cover[0].colour, bg: cover[1].colour})
		}
	}
	return out
}

// braille is a canvas of braille dots, two by four in a cell, each cell in
// the colour of its dot with the highest rank.
type braille struct {
	w, h   int
	bits   [][]rune
	colour [][]string
	rank   [][]int
	labels map[[2]int]line
}

func newBraille(w, h int) *braille {
	b := &braille{w: w, h: h, labels: map[[2]int]line{}}
	for range h {
		b.bits = append(b.bits, make([]rune, w))
		b.colour = append(b.colour, make([]string, w))
		r := make([]int, w)
		for i := range r {
			r[i] = -1
		}
		b.rank = append(b.rank, r)
	}
	return b
}

var dotBits = [4][2]rune{{0x01, 0x08}, {0x02, 0x10}, {0x04, 0x20}, {0x40, 0x80}}

func (b *braille) dot(x, y float64, colour string, rank int) {
	xi, yi := int(x+0.5), int(y+0.5)
	if xi < 0 || yi < 0 || xi >= b.w*2 || yi >= b.h*4 {
		return
	}
	cx, cy := xi/2, yi/4
	b.bits[cy][cx] |= dotBits[yi%4][xi%2]
	if rank >= b.rank[cy][cx] {
		b.rank[cy][cx], b.colour[cy][cx] = rank, colour
	}
}

// line draws from (x0, y0) to (x1, y1) in dots; dash leaves every other
// run of dash dots out.
func (b *braille) line(x0, y0, x1, y1 float64, colour string, rank, dash int) {
	n := int(max(abs(x1-x0), abs(y1-y0))) + 1
	for i := range n + 1 {
		if dash > 0 && (i/dash)%2 == 1 {
			continue
		}
		t := float64(i) / float64(n)
		b.dot(x0+(x1-x0)*t, y0+(y1-y0)*t, colour, rank)
	}
}

func abs(x float64) float64 {
	if x < 0 {
		return -x
	}
	return x
}

// label writes text over the canvas from cell (cx, cy), moved left to fit.
func (b *braille) label(cx, cy int, l line) {
	if cy >= 0 && cy < b.h {
		b.labels[[2]int{max(0, min(cx, b.w-l.width())), cy}] = l
	}
}

func (b *braille) lines() []line {
	out := make([]line, b.h)
	for cy := range b.h {
		var l line
		for cx := 0; cx < b.w; {
			if lab, ok := b.labels[[2]int{cx, cy}]; ok {
				l = append(l, lab...)
				cx += lab.width()
				continue
			}
			if bits := b.bits[cy][cx]; bits != 0 {
				l = append(l, s(string(0x2800+bits), b.colour[cy][cx]))
			} else {
				l = append(l, spaces(1))
			}
			cx++
		}
		out[cy] = l.fit(b.w)
	}
	return out
}
