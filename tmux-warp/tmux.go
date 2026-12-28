package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"unicode"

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

func capturePaneState() (*PaneState, error) {
	format := "#{pane_id}|#{pane_tty}|#{cursor_x}|#{cursor_y}|#{scroll_position}|#{pane_width}|#{pane_height}|#{alternate_on}|#{pane_in_mode}|#{copy_cursor_x}|#{copy_cursor_y}"
	out, err := tmuxCmd("display-message", "-p", format)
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
func tmuxCmd(args ...string) (string, error) {
	var c tmux.Client
	return c.Run(context.Background(), args...)
}

// firstLineNudge is how many cursor-right steps jumpArgs moves away from the
// top-left before it goes back there, its workaround for an empty first line.
const firstLineNudge = 200

func jumpToPosition(ps *PaneState, content []string, targetX, targetY int) error {
	debugLog("jumpToPosition: entering copy mode and navigating to %d,%d", targetX, targetY)

	down, right := jumpSteps(content, targetX, targetY)
	debugLog("jumpToPosition: down=%d right=%d", down, right)

	var c tmux.Client
	_, err := c.RunAll(context.Background(), jumpArgs(ps.PaneID, ps.ScrollPosition, down, right)...)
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

// cellCountPrefix counts grid cells among the first n runes of s.
// Zero-width/combining runes, ZWJ-joined emoji, skin-tone modifiers on emoji,
// and the second rune of a regional-indicator flag pair merge into the
// preceding cell in tmux and do not add a cursor step.
func cellCountPrefix(s string, n int) int {
	cells, i := 0, 0
	afterZWJ := false
	prevEmoji := false
	riOdd := false
	for _, r := range s {
		if i >= n {
			break
		}
		i++
		if isZeroWidth(r) {
			afterZWJ = cells > 0 && r == '\u200d'
			continue
		}
		if isRegionalIndicator(r) {
			if riOdd {
				riOdd = false
			} else {
				cells++
				riOdd = true
			}
			afterZWJ = false
			prevEmoji = false
			continue
		}
		riOdd = false
		if afterZWJ && isEmoji(r) {
			afterZWJ = false
			prevEmoji = true
			continue
		}
		afterZWJ = false
		if isSkinTone(r) && prevEmoji {
			continue
		}
		cells++
		prevEmoji = isEmoji(r)
	}
	return cells
}

// isZeroWidth reports whether r occupies no grid column of its own — combining
// marks (Unicode Mn/Me) and format characters (Unicode Cf: ZWSP, ZWNJ, ZWJ,
// BOM, tag characters) merge into the preceding cell.
func isZeroWidth(r rune) bool {
	return unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf)
}

func isSkinTone(r rune) bool {
	return r >= 0x1f3fb && r <= 0x1f3ff
}

func isRegionalIndicator(r rune) bool {
	return r >= 0x1f1e6 && r <= 0x1f1ff
}

func isEmoji(r rune) bool {
	if !unicode.Is(unicode.So, r) {
		return false
	}
	return (r >= 0x2600 && r <= 0x27bf) ||
		(r >= 0x2b00 && r <= 0x2bff) ||
		(r >= 0x1f000 && r <= 0x1faff)
}
