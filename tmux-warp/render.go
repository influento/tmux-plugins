package main

import (
	"fmt"
	"os"
	"strings"
	"syscall"

	"github.com/influento/tmux-plugins/internal/cells"
)

// Catppuccin Mocha palette.
const (
	colorDim = "\x1b[0m\x1b[38;2;88;91;112m" // surface2 #585b70
	colorHit = "\x1b[1;38;2;166;227;161m"    // green #a6e3a1 bold
	colorRst = "\x1b[0m"
)

// Rainbow label colors (Catppuccin Mocha).
var labelColors = []string{
	"\x1b[1;38;2;243;139;168m", // red
	"\x1b[1;38;2;250;179;135m", // peach
	"\x1b[1;38;2;249;226;175m", // yellow
	"\x1b[1;38;2;166;227;161m", // green
	"\x1b[1;38;2;137;220;235m", // sky
	"\x1b[1;38;2;203;166;247m", // mauve
	"\x1b[1;38;2;245;194;231m", // pink
}

// Renderer writes ANSI-rendered pane content to a TTY.
type Renderer struct {
	ttyFile *os.File
}

func newRenderer(ttyPath string) (*Renderer, error) {
	f, err := os.OpenFile(ttyPath, os.O_WRONLY|os.O_APPEND|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, fmt.Errorf("open tty %s: %w", ttyPath, err)
	}
	return &Renderer{ttyFile: f}, nil
}

func (r *Renderer) Close() error {
	return r.ttyFile.Close()
}

// write draws on the pane's terminal. A failed write leaves a stale overlay
// at worst, so it is logged, not returned.
func (r *Renderer) write(s string) {
	if _, err := r.ttyFile.WriteString(s); err != nil {
		debugLog("write tty: %v", err)
	}
}

func (r *Renderer) EnterAltScreen() {
	r.write("\x1b[?1049h")
}

func (r *Renderer) ExitAltScreen() {
	r.write("\x1b[?1049l")
}

// RenderOverlay renders pane content with matches highlighted and labels overlaid.
// This follows tmux-jump's approach: write directly to TTY with \n\r line endings.
// The frame goes out in one write: the terminal can draw between two.
func (r *Renderer) RenderOverlay(content []string, matches []Match, queryLen, width, height int) {
	const cursorHome = "\x1b[H"
	r.write(cursorHome + renderOverlayBuffer(content, matches, queryLen, width, height) + colorRst)
}

// renderOverlayBuffer builds the ANSI overlay string: content dimmed, matches
// highlighted, and labels drawn on top. Every screen column of a row is drawn
// once, so the text keeps its place: a label replaces the head of its match
// and the rest of the match stays. A label character takes one column, so a
// wide rune it covers gives up both of its columns (the other is a space),
// and a combining mark goes with its base rune. Label characters that extend
// past the end of a short line are still emitted, while a label that would
// extend past width is shifted left to fit so it does not wrap and shift rows
// below. A label that would overlap an earlier label is skipped.
func renderOverlayBuffer(content []string, matches []Match, queryLen, width, height int) string {
	// Label characters by screen column, plus the furthest column a label
	// reaches on each row (so we can render past end-of-line).
	type screenCell struct{ row, col int }
	type labelCell struct {
		ch    byte
		color string
	}
	labelOverlay := make(map[screenCell]labelCell)
	labelRowEnd := make(map[int]int) // row -> exclusive max column reached by a label
	shown := 0
	for _, m := range matches {
		if m.Label == "" {
			continue
		}
		start := screenCol(content, m.Pos)
		if width > 0 {
			if len(m.Label) > width {
				continue
			}
			if start+len(m.Label) > width {
				start = width - len(m.Label)
			}
		}
		overlap := false
		for j := range len(m.Label) {
			if _, taken := labelOverlay[screenCell{row: m.Pos.Row, col: start + j}]; taken {
				overlap = true
				break
			}
		}
		if overlap {
			continue
		}
		color := labelColors[shown%len(labelColors)]
		shown++
		for j := 0; j < len(m.Label); j++ {
			labelOverlay[screenCell{row: m.Pos.Row, col: start + j}] = labelCell{ch: m.Label[j], color: color}
		}
		labelRowEnd[m.Pos.Row] = max(labelRowEnd[m.Pos.Row], start+len(m.Label))
	}

	// Runes covered by a match, its first rune included.
	inMatch := make(map[Position]bool)
	for _, m := range matches {
		for c := range queryLen {
			inMatch[Position{Row: m.Pos.Row, Col: m.Pos.Col + c}] = true
		}
	}

	var buf strings.Builder
	color := "" // the colour last written, so runs of one colour share it
	setColor := func(c string) {
		if c != color {
			buf.WriteString(c)
			color = c
		}
	}
	// writeLabels draws the columns [from, to) of a row that a label covers
	// in part or past the line's end: the label's characters, and a space
	// in each column no label has.
	writeLabels := func(row, from, to int) {
		for col := from; col < to; col++ {
			if lc, ok := labelOverlay[screenCell{row: row, col: col}]; ok {
				setColor(lc.color)
				buf.WriteByte(lc.ch)
			} else {
				buf.WriteByte(' ')
			}
		}
	}

	for row := range height {
		line := ""
		if row < len(content) {
			line = content[row]
		}

		col := 0            // the screen column of the next rune
		underLabel := false // the last base rune gave its columns to a label
		for i, r := range []rune(line) {
			width := cells.RuneWidth(r)
			if width == 0 {
				if !underLabel {
					buf.WriteRune(r)
				}
				continue
			}
			underLabel = false
			for c := col; c < col+width; c++ {
				if _, ok := labelOverlay[screenCell{row: row, col: c}]; ok {
					underLabel = true
				}
			}
			switch {
			case underLabel:
				writeLabels(row, col, col+width)
			case inMatch[Position{Row: row, Col: i}]:
				setColor(colorHit)
				buf.WriteRune(r)
			default:
				setColor(colorDim)
				buf.WriteRune(r)
			}
			col += width
		}
		// Past end-of-line a label's tail spills over.
		writeLabels(row, col, labelRowEnd[row])

		// Use \n\r for proper TTY line wrapping (like tmux-jump).
		if row < height-1 {
			buf.WriteString("\n\r")
		}
	}

	return buf.String()
}

// screenCol is the screen column where the rune at p starts: a wide rune
// before it takes two columns, a combining mark none.
func screenCol(content []string, p Position) int {
	if p.Row >= len(content) {
		return p.Col
	}
	col, runes := 0, 0
	for _, r := range content[p.Row] {
		if runes == p.Col {
			break
		}
		col += cells.RuneWidth(r)
		runes++
	}
	return col + p.Col - runes
}
