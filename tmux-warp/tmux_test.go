package main

import (
	"slices"
	"testing"

	"github.com/influento/tmux-plugins/internal/tmux"
)

func TestJumpSteps(t *testing.T) {
	content := []string{"abc", "", "fghi"}
	tests := []struct {
		name      string
		content   []string
		x, y      int
		wantDown  int
		wantRight int
	}{
		{"origin", content, 0, 0, 0, 0},
		{"after an empty row", content, 1, 2, 2, 1},
		// runes, not bytes: "é" is 2 bytes but 1 rune
		{"multibyte", []string{"éx"}, 1, 0, 0, 1},
		// a combining mark shares a cell: "e" + U+0301 + "x" is 3 runes but
		// 2 grid cells; 'x' (rune col 2) is 1 step right
		{"combining mark", []string{"éx"}, 2, 0, 0, 1},
		// zero-width characters share the preceding cell
		{"zero-width", []string{"a\u200bx"}, 2, 0, 0, 1},
		// wide runes still take one copy-mode cursor step
		{"wide rune", []string{"宽x"}, 1, 0, 0, 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			down, right := jumpSteps(tc.content, tc.x, tc.y)
			if down != tc.wantDown || right != tc.wantRight {
				t.Errorf("jumpSteps(%q, %d, %d) = %d, %d; want %d, %d",
					tc.content, tc.x, tc.y, down, right, tc.wantDown, tc.wantRight)
			}
		})
	}
}

func TestJumpArgs(t *testing.T) {
	tests := []struct {
		name      string
		scrollPos int
		down      int
		right     int
		want      [][]string
	}{
		{
			name: "origin without scroll",
			want: [][]string{
				{"copy-mode", "-t", "%7"},
				{"send-keys", "-X", "-t", "%7", "start-of-line"},
				{"send-keys", "-X", "-t", "%7", "top-line"},
				{"send-keys", "-X", "-t", "%7", "-N", "200", "cursor-right"},
				{"send-keys", "-X", "-t", "%7", "start-of-line"},
				{"send-keys", "-X", "-t", "%7", "top-line"},
				{"send-keys", "-X", "-t", "%7", "start-of-line"},
			},
		},
		{
			name:      "scroll and offset",
			scrollPos: 12,
			down:      4,
			right:     9,
			want: [][]string{
				{"copy-mode", "-t", "%7"},
				{"send-keys", "-X", "-t", "%7", "start-of-line"},
				{"send-keys", "-X", "-t", "%7", "top-line"},
				{"send-keys", "-X", "-t", "%7", "-N", "200", "cursor-right"},
				{"send-keys", "-X", "-t", "%7", "start-of-line"},
				{"send-keys", "-X", "-t", "%7", "top-line"},
				{"send-keys", "-X", "-t", "%7", "-N", "12", "cursor-up"},
				{"send-keys", "-X", "-t", "%7", "-N", "4", "cursor-down"},
				{"send-keys", "-X", "-t", "%7", "start-of-line"},
				{"send-keys", "-X", "-t", "%7", "-N", "9", "cursor-right"},
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			args := jumpArgs("%7", tc.scrollPos, tc.down, tc.right)
			if batches := tmux.Batches(args); len(batches) != 1 {
				t.Fatalf("Batches(jumpArgs) = %d batches, want 1", len(batches))
			}
			got := tmux.Commands(args)
			if !slices.EqualFunc(got, tc.want, slices.Equal) {
				t.Errorf("Commands(jumpArgs) =\n%q\nwant:\n%q", got, tc.want)
			}
		})
	}
}

func TestParsePaneStateInMode(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		out     string
		want    bool
		wantErr bool
	}{
		{"not in mode", "%1|/dev/pts/1|3|4||80|24|0|0\n", false, false},
		{"single mode", "%1|/dev/pts/1|3|4|5|80|24|0|1\n", true, false},
		{"stacked modes", "%1|/dev/pts/1|3|4|5|80|24|0|2\n", true, false},
		{"invalid mode count", "%1|/dev/pts/1|3|4||80|24|0|x\n", false, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ps, err := parsePaneState(tc.out)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("parsePaneState(%q) succeeded, want error", tc.out)
				}
				return
			}
			if err != nil {
				t.Fatalf("parsePaneState(%q) error = %v", tc.out, err)
			}
			if ps.InCopyMode != tc.want {
				t.Errorf("InCopyMode = %v, want %v", ps.InCopyMode, tc.want)
			}
		})
	}
}
