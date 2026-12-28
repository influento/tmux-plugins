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
		// zero-width characters share the preceding cell, while visible Cf
		// characters (such as soft hyphen) occupy a cell of their own
		{"zero-width", []string{"a\u200bx"}, 2, 0, 0, 1},
		{"soft hyphen", []string{"a\u00adbx"}, 3, 0, 0, 3},
		{"visible cf arabic number sign", []string{"a\u0600bx"}, 3, 0, 0, 3},
		// wide runes still take one copy-mode cursor step
		{"wide rune", []string{"宽x"}, 1, 0, 0, 1},
		// ZWJ merges any non-ASCII rune into the preceding cell
		{"zwj emoji", []string{"👩\u200d💻x"}, 3, 0, 0, 1},
		{"zwj family", []string{"👨\u200d👩\u200d👧x"}, 5, 0, 0, 1},
		{"zwj with vs16", []string{"🏳\ufe0f\u200d🌈x"}, 4, 0, 0, 1},
		{"zwj symbol emoji", []string{"🏃\u200d♀\ufe0fx"}, 4, 0, 0, 1},
		{"zwj black bird", []string{"🐦\u200d⬛x"}, 3, 0, 0, 1},
		{"zwj head shaking horiz", []string{"🙂\u200d↔\ufe0fx"}, 4, 0, 0, 1},
		{"zwj head shaking vert", []string{"🙂\u200d↕\ufe0fx"}, 4, 0, 0, 1},
		{"zwj non-emoji non-ascii", []string{"👩\u200déx"}, 3, 0, 0, 1},
		{"zwj wide rune", []string{"👩\u200d宽x"}, 3, 0, 0, 1},
		{"zwj regional indicator", []string{"👩\u200d🇺x"}, 3, 0, 0, 1},
		// skin-tone modifiers merge only when the cell's first rune is a supported base
		{"skin tone emoji", []string{"👋🏽x"}, 2, 0, 0, 1},
		{"skin tone and zwj", []string{"👩🏽\u200d💻x"}, 4, 0, 0, 1},
		{"skin tone non-base peace", []string{"✌🏽x"}, 2, 0, 0, 2},
		{"skin tone non-base grin", []string{"😀🏽x"}, 2, 0, 0, 2},
		{"skin tone after zwj with non-base first rune", []string{"❤\ufe0f\u200d👨🏽x"}, 5, 0, 0, 2},
		// standalone or non-emoji skin-tone modifiers take their own cell
		{"skin tone standalone", []string{"🏽x"}, 1, 0, 0, 1},
		{"skin tone after ascii", []string{"a🏽x"}, 2, 0, 0, 2},
		// ZWJ before ASCII does not merge the following rune
		{"zwj before ascii", []string{"a\u200dbx"}, 3, 0, 0, 2},
		{"emoji zwj before ascii", []string{"👩\u200dax"}, 3, 0, 0, 2},
		// tmux caps a cell at 32 UTF-8 bytes; the 35-byte kiss couple spills its trailing tone
		{"cell byte limit 35 bytes", []string{"👩🏽\u200d❤\ufe0f\u200d💋\u200d👨🏿x"}, 10, 0, 0, 2},
		// regional-indicator flag pairs merge two by two
		{"flag pair", []string{"🇺🇸x"}, 2, 0, 0, 1},
		{"two flag pairs", []string{"🇺🇸🇬🇧x"}, 4, 0, 0, 2},
		{"three regional indicators", []string{"🇺🇸🇺x"}, 3, 0, 0, 2},
		// subdivision flag tag characters (Cf) share the preceding cell
		{"tag flag", []string{"🏴\U000e0067\U000e0062\U000e0065\U000e006e\U000e0067\U000e007fx"}, 7, 0, 0, 1},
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
		name      string
		out       string
		wantMode  bool
		wantCopy  bool
		wantRankX int
		wantRankY int
		wantErr   bool
	}{
		{"not in mode", "%1|/dev/pts/1|3|4||80|24|0|0||\n", false, false, 3, 4, false},
		{"single mode with copy cursor", "%1|/dev/pts/1|3|4|5|80|24|0|1|10|2\n", true, true, 10, 2, false},
		{"single mode copy cursor at origin", "%1|/dev/pts/1|3|4|5|80|24|0|1|0|0\n", true, true, 0, 0, false},
		{"single mode without copy cursor", "%1|/dev/pts/1|3|4|5|80|24|0|1||\n", true, false, 3, 4, false},
		{"stacked modes", "%1|/dev/pts/1|3|4|5|80|24|0|2|7|1\n", true, true, 7, 1, false},
		{"invalid mode count", "%1|/dev/pts/1|3|4||80|24|0|x||\n", false, false, 0, 0, true},
		{"invalid copy_cursor_x", "%1|/dev/pts/1|3|4|5|80|24|0|1|x|2\n", false, false, 0, 0, true},
		{"invalid copy_cursor_y", "%1|/dev/pts/1|3|4|5|80|24|0|1|2|\n", false, false, 0, 0, true},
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
			if ps.InCopyMode != tc.wantMode {
				t.Errorf("InCopyMode = %v, want %v", ps.InCopyMode, tc.wantMode)
			}
			if ps.HasCopyCursor != tc.wantCopy {
				t.Errorf("HasCopyCursor = %v, want %v", ps.HasCopyCursor, tc.wantCopy)
			}
			gotX, gotY := ps.rankCursor()
			if gotX != tc.wantRankX || gotY != tc.wantRankY {
				t.Errorf("rankCursor() = (%d, %d), want (%d, %d)", gotX, gotY, tc.wantRankX, tc.wantRankY)
			}
		})
	}
}
