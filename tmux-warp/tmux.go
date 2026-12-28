package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/influento/tmux-plugins/internal/tmux"
)

// PaneState holds the captured state of the tmux pane.
type PaneState struct {
	PaneID          string
	TTYPath         string
	CursorX         int
	CursorY         int
	CopyCursorX     int
	CopyCursorY     int
	HasCopyCursor   bool
	ScrollPosition  int
	PaneWidth       int
	PaneHeight      int
	AlternateScreen bool
	InCopyMode      bool
}

// rankCursor returns the cursor position to rank match labels from: the
// copy-mode cursor when active, otherwise the pane's program cursor.
func (ps *PaneState) rankCursor() (x, y int) {
	if ps.InCopyMode && ps.HasCopyCursor {
		return ps.CopyCursorX, ps.CopyCursorY
	}
	return ps.CursorX, ps.CursorY
}

func capturePaneState(ctx context.Context) (*PaneState, error) {
	format := "#{pane_id}|#{pane_tty}|#{cursor_x}|#{cursor_y}|#{scroll_position}|#{pane_width}|#{pane_height}|#{alternate_on}|#{pane_in_mode}|#{copy_cursor_x}|#{copy_cursor_y}"
	out, err := tmuxCmd(ctx, "display-message", "-p", format)
	if err != nil {
		return nil, fmt.Errorf("display-message: %w", err)
	}
	return parsePaneState(out)
}

func parsePaneState(out string) (*PaneState, error) {
	parts := strings.Split(strings.TrimSpace(out), "|")
	if len(parts) != 11 {
		return nil, fmt.Errorf("unexpected display-message output: %q", out)
	}

	ps := &PaneState{
		PaneID:  parts[0],
		TTYPath: parts[1],
	}

	var err error
	ps.CursorX, err = strconv.Atoi(parts[2])
	if err != nil {
		return nil, fmt.Errorf("parse cursor_x: %w", err)
	}
	ps.CursorY, err = strconv.Atoi(parts[3])
	if err != nil {
		return nil, fmt.Errorf("parse cursor_y: %w", err)
	}
	if parts[4] != "" {
		ps.ScrollPosition, err = strconv.Atoi(parts[4])
		if err != nil {
			return nil, fmt.Errorf("parse scroll_position: %w", err)
		}
	}
	ps.PaneWidth, err = strconv.Atoi(parts[5])
	if err != nil {
		return nil, fmt.Errorf("parse pane_width: %w", err)
	}
	ps.PaneHeight, err = strconv.Atoi(parts[6])
	if err != nil {
		return nil, fmt.Errorf("parse pane_height: %w", err)
	}
	ps.AlternateScreen = parts[7] == "1"
	modes, err := strconv.Atoi(parts[8])
	if err != nil {
		return nil, fmt.Errorf("parse pane_in_mode: %w", err)
	}
	ps.InCopyMode = modes > 0
	if parts[9] != "" || parts[10] != "" {
		ps.CopyCursorX, err = strconv.Atoi(parts[9])
		if err != nil {
			return nil, fmt.Errorf("parse copy_cursor_x: %w", err)
		}
		ps.CopyCursorY, err = strconv.Atoi(parts[10])
		if err != nil {
			return nil, fmt.Errorf("parse copy_cursor_y: %w", err)
		}
		ps.HasCopyCursor = true
	}

	return ps, nil
}

// tmuxCmd runs one tmux command on the server this pane belongs to ($TMUX),
// with internal/tmux's timeout, and returns its stdout.
func tmuxCmd(ctx context.Context, args ...string) (string, error) {
	var c tmux.Client
	return c.Run(ctx, args...)
}

// firstLineNudge is how many cursor-right steps jumpArgs moves away from the
// top-left before it goes back there, its workaround for an empty first line.
const firstLineNudge = 200

func jumpToPosition(ctx context.Context, ps *PaneState, content []string, targetX, targetY int) error {
	debugLogf("jumpToPosition: entering copy mode and navigating to %d,%d", targetX, targetY)

	down, right := jumpSteps(content, targetX, targetY)
	debugLogf("jumpToPosition: down=%d right=%d", down, right)

	var c tmux.Client
	_, err := c.RunAll(ctx, jumpArgs(ps.PaneID, ps.ScrollPosition, down, right)...)
	return err
}

// jumpArgs builds the ";"-separated tmux command list that enters copy mode
// and moves the cursor to the target cell in a single server round-trip.
func jumpArgs(paneID string, scrollPos, down, right int) []string {
	args := []string{
		"copy-mode", "-t", paneID, ";",
		// Navigate: top-left first, then move to target.
		"send-keys", "-X", "-t", paneID, "start-of-line", ";",
		"send-keys", "-X", "-t", paneID, "top-line", ";",
		// Workaround for tmux quirk when first line is empty (from tmux-jump).
		"send-keys", "-X", "-t", paneID, "-N", strconv.Itoa(firstLineNudge), "cursor-right", ";",
		"send-keys", "-X", "-t", paneID, "start-of-line", ";",
		"send-keys", "-X", "-t", paneID, "top-line",
	}

	if scrollPos > 0 {
		args = append(args, ";", "send-keys", "-X", "-t", paneID, "-N", strconv.Itoa(scrollPos), "cursor-up")
	}

	// Down to the target row, then right to the target cell. Moving row by
	// row keeps line ends out of the count: how many cursor-right steps a line
	// break costs depends on mode-keys (vi stops on the last cell, emacs one
	// past it), so a single flat offset lands in the wrong column.
	if down > 0 {
		args = append(args, ";", "send-keys", "-X", "-t", paneID, "-N", strconv.Itoa(down), "cursor-down")
	}
	args = append(args, ";", "send-keys", "-X", "-t", paneID, "start-of-line")
	if right > 0 {
		args = append(args, ";", "send-keys", "-X", "-t", paneID, "-N", strconv.Itoa(right), "cursor-right")
	}

	return args
}

// jumpSteps returns the cursor-down and cursor-right steps that reach
// (targetX, targetY) from the top-left of the captured content. targetX is a
// rune index into content[targetY]; copy mode moves one grid cell per step, and
// a grid cell holds one base rune plus any combining marks or joined emoji
// sequence, so zero-width, combining, and merged emoji runes share the
// preceding cell and are not counted. Wide CJK and emoji runes occupy a single
// grid cell, so they count as one.
func jumpSteps(content []string, targetX, targetY int) (down, right int) {
	return targetY, cellCountPrefix(content[targetY], targetX)
}

// maxCellBytes matches tmux's UTF8_SIZE: once appending a rune would exceed
// this UTF-8 byte length, tmux stops merging into the current cell.
const maxCellBytes = 32

// cellCountPrefix counts grid cells among the first n runes of s.
// Zero-width/combining runes, any non-ASCII rune after a ZWJ, skin-tone
// modifiers on supported base runes, and the second rune of a
// regional-indicator flag pair merge into the preceding cell in tmux (up to
// maxCellBytes UTF-8 bytes) and do not add a cursor step.
func cellCountPrefix(s string, n int) int {
	cells, i := 0, 0
	cellBytes := 0
	afterZWJ := false
	cellSkinBase := false
	riOdd := false
	for _, r := range s {
		if i >= n {
			break
		}
		i++
		rLen := utf8.RuneLen(r)
		if isZeroWidth(r) {
			if cells > 0 && cellBytes+rLen <= maxCellBytes {
				cellBytes += rLen
				afterZWJ = r == '\u200d'
			} else {
				afterZWJ = false
			}
			continue
		}
		if afterZWJ && r >= 0x80 && cellBytes+rLen <= maxCellBytes {
			cellBytes += rLen
			afterZWJ = false
			riOdd = false
			continue
		}
		afterZWJ = false
		if isRegionalIndicator(r) {
			if riOdd && cellBytes+rLen <= maxCellBytes {
				cellBytes += rLen
				riOdd = false
				continue
			}
			cells++
			cellBytes = rLen
			cellSkinBase = false
			riOdd = true
			continue
		}
		riOdd = false
		if isSkinTone(r) && cellSkinBase && cellBytes+rLen <= maxCellBytes {
			cellBytes += rLen
			continue
		}
		cells++
		cellBytes = rLen
		cellSkinBase = isSkinToneBase(r)
	}
	return cells
}

// isZeroWidth reports whether r occupies no grid column of its own — combining
// marks (Unicode Mn/Me) and zero-width format characters (Unicode Cf except
// the format characters that take a grid cell in tmux 3.8a).
func isZeroWidth(r rune) bool {
	if unicode.In(r, unicode.Mn, unicode.Me) {
		return true
	}
	if !unicode.Is(unicode.Cf, r) {
		return false
	}
	return !isVisibleFormat(r)
}

func isVisibleFormat(r rune) bool {
	switch {
	case r == 0x00ad,
		r >= 0x0600 && r <= 0x0605,
		r == 0x06dd,
		r == 0x070f,
		r == 0x0890 || r == 0x0891,
		r == 0x08e2,
		r >= 0xfff9 && r <= 0xfffb,
		r == 0x110bd,
		r == 0x110cd,
		r >= 0x13430 && r <= 0x1343f:
		return true
	}
	return false
}

func isSkinTone(r rune) bool {
	return r >= 0x1f3fb && r <= 0x1f3ff
}

// isSkinToneBase reports whether r is a base code point that tmux 3.8a merges
// a following skin-tone modifier into (decided by the cell's first rune).
func isSkinToneBase(r rune) bool {
	switch {
	case r >= 0x1f44b && r <= 0x1f450,
		r >= 0x1f466 && r <= 0x1f469,
		r == 0x1f46e,
		r >= 0x1f470 && r <= 0x1f478,
		r == 0x1f47c,
		r >= 0x1f481 && r <= 0x1f483,
		r >= 0x1f485 && r <= 0x1f487,
		r == 0x1f4aa,
		r == 0x1f575,
		r == 0x1f57a,
		r == 0x1f590,
		r == 0x1f595 || r == 0x1f596,
		r >= 0x1f645 && r <= 0x1f647,
		r >= 0x1f64b && r <= 0x1f64f,
		r >= 0x1f6b4 && r <= 0x1f6b6,
		r == 0x1f926,
		r >= 0x1f937 && r <= 0x1f939,
		r == 0x1f93d || r == 0x1f93e,
		r == 0x1f9b5 || r == 0x1f9b6,
		r == 0x1f9b8 || r == 0x1f9b9,
		r >= 0x1f9cd && r <= 0x1f9cf,
		r >= 0x1f9d1 && r <= 0x1f9df:
		return true
	}
	return false
}

func isRegionalIndicator(r rune) bool {
	return r >= 0x1f1e6 && r <= 0x1f1ff
}
