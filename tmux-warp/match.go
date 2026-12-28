package main

import (
	"cmp"
	"math"
	"slices"
	"strings"
	"unicode/utf8"
)

// Position represents a match location in the pane (rune-based column).
type Position struct {
	Row int
	Col int
}

// Match represents a found match with its position and assigned label.
type Match struct {
	Pos   Position
	Label string
}

var labelKeys = []byte("jfhgkdlsa")

// FindMatches finds all positions where query appears in the pane content.
func FindMatches(content []string, query string) []Position {
	if query == "" {
		return nil
	}
	lowerQuery := strings.ToLower(query)
	var positions []Position
	for row, line := range content {
		lowerLine := strings.ToLower(line)
		byteStart := 0
		for {
			idx := strings.Index(lowerLine[byteStart:], lowerQuery)
			if idx < 0 {
				break
			}
			bytePos := byteStart + idx
			// Count runes in lowerLine, not line: ToLower can change byte
			// lengths (e.g. İ→i, K→k), so bytePos is only valid against
			// lowerLine. Rune count is preserved, so the column matches.
			runeCol := utf8.RuneCountInString(lowerLine[:bytePos])
			positions = append(positions, Position{Row: row, Col: runeCol})
			byteStart = bytePos + 1
		}
	}
	return positions
}

// AssignLabels assigns labels to matches sorted by distance from cursor.
// A match whose multi-char label would overlap a closer match's label is left
// unlabelled so labels stay readable.
func AssignLabels(positions []Position, cursorX, cursorY int) []Match {
	if len(positions) == 0 {
		return nil
	}

	type posWithDist struct {
		pos  Position
		dist float64
	}

	items := make([]posWithDist, len(positions))
	for i, p := range positions {
		dx := float64(p.Col - cursorX)
		dy := float64(p.Row - cursorY)
		items[i] = posWithDist{pos: p, dist: math.Sqrt(dx*dx + dy*dy)}
	}
	// Stable, so matches at the same distance keep reading order and get the
	// same labels on every run.
	slices.SortStableFunc(items, func(a, b posWithDist) int {
		return cmp.Compare(a.dist, b.dist)
	})

	labels := generateLabels(len(items), labelKeys)

	matches := make([]Match, len(items))
	occupied := make(map[Position]struct{})
	labelIdx := 0
	for i, item := range items {
		label := ""
		if labelIdx < len(labels) && !labelOverlaps(occupied, item.pos, len(labels[labelIdx])) {
			label = labels[labelIdx]
			labelIdx++
			for j := range len(label) {
				occupied[Position{Row: item.pos.Row, Col: item.pos.Col + j}] = struct{}{}
			}
		}
		matches[i] = Match{Pos: item.pos, Label: label}
	}
	return matches
}

func labelOverlaps[T any](occupied map[Position]T, pos Position, width int) bool {
	for j := range width {
		if _, taken := occupied[Position{Row: pos.Row, Col: pos.Col + j}]; taken {
			return true
		}
	}
	return false
}

// labelable returns the matches that get a label, in reading order. Labels of
// two or more characters cover the screen columns after their match, so a
// match that starts under the label of the match before it on its row is left
// out: the two labels would overwrite each other, and neither could be read.
func labelable(content []string, positions []Position) []Position {
	width := labelWidth(len(positions))
	if width == 1 {
		return positions
	}
	var kept []Position
	row, free := -1, 0 // the last labelled row, and its first column past that label
	for _, p := range positions {
		col := screenCol(content, p)
		if p.Row == row && col < free {
			continue
		}
		kept = append(kept, p)
		row, free = p.Row, col+width
	}
	return kept
}

// labelWidth is the length of the labels generateLabels gives n matches.
func labelWidth(n int) int {
	width := 1
	for room := len(labelKeys); room < n; room *= len(labelKeys) {
		width++
	}
	return width
}

func generateLabels(n int, keys []byte) []string {
	if len(keys) == 0 {
		return nil
	}
	// All labels must be the same length so a single keypress never
	// matches early when multi-char labels exist (matches tmux-jump).
	labels := make([]string, len(keys))
	for i, k := range keys {
		labels[i] = string(k)
	}
	for len(labels) < n {
		var next []string
		for _, prefix := range labels {
			for _, k := range keys {
				next = append(next, prefix+string(k))
			}
		}
		labels = next
	}
	return labels[:n]
}
