package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

func run() error {
	ps, err := capturePaneState()
	if err != nil {
		return fmt.Errorf("capture pane: %w", err)
	}

	debugLog("paneID=%s tty=%s alt=%v copyMode=%v %dx%d cursor=%d,%d",
		ps.PaneID, ps.TTYPath, ps.AlternateScreen, ps.InCopyMode,
		ps.PaneWidth, ps.PaneHeight, ps.CursorX, ps.CursorY)

	// Read the search query from the @warp_query tmux option, set by the shell
	// wrapper's command-prompt. Using a tmux option (not run-shell) means query
	// characters like $ ; " ` are stored literally and never run through a shell.
	debugLog("waiting for query from %s", optQuery)
	queryCtx, queryCancel := context.WithTimeout(context.Background(), inputTimeout)
	query, ok, err := readOptionValue(queryCtx, ps.PaneID, optQuery, nil)
	queryCancel()
	if err != nil {
		return fmt.Errorf("read query: %w", err)
	}
	if !ok || query == "" {
		return nil
	}
	if _, err := tmuxCmd("set-option", "-pu", "-t", ps.PaneID, optQuery); err != nil { // clear after reading
		debugLog("clear %s: %v", optQuery, err)
	}

	// Cancel existing copy mode if active.
	if ps.InCopyMode {
		if _, err := tmuxCmd("send-keys", "-X", "-t", ps.PaneID, "cancel"); err != nil {
			debugLog("cancel copy mode: %v", err)
		}
	}

	// Capture pane content.
	content, err := captureContent(ps)
	if err != nil {
		return err
	}
	positions := FindMatches(content, query)

	debugLog("query=%q matches=%d", query, len(positions))

	if len(positions) == 0 {
		return nil
	}
	if len(positions) == 1 {
		return jumpToPosition(ps, content, positions[0].Col, positions[0].Row)
	}

	// Show overlay with labels and prompt for selection.
	renderer, err := newRenderer(ps.TTYPath)
	if err != nil {
		return err
	}
	defer renderer.Close()

	target, err := pickLabel(renderer, ps, content, query, positions, func(prompt string) (byte, bool, error) {
		ctx, cancel := context.WithTimeout(context.Background(), inputTimeout)
		defer cancel()
		return promptChar(ctx, ps.PaneID, prompt)
	})
	if err != nil || target == nil {
		return err
	}
	debugLog("jumping to row=%d col=%d", target.Pos.Row, target.Pos.Col)
	return jumpToPosition(ps, content, target.Pos.Col, target.Pos.Row)
}

// pickLabel shows the labelled overlay and reads label keys from readKey
// until they name a match: nil when the user cancels or types no label. The
// pane's screen is back as it was when pickLabel returns, also on a panic, so
// the caller's jump moves the cursor on the real content.
func pickLabel(renderer *Renderer, ps *PaneState, content []string, query string, positions []Position,
	readKey func(prompt string) (byte, bool, error)) (*Match, error) {
	if ps.AlternateScreen {
		// Capture with ANSI colors for proper restore.
		out, err := tmuxCmd("capture-pane", "-ep", "-t", ps.PaneID)
		if err != nil {
			return nil, fmt.Errorf("capture-pane colors: %w", err)
		}
		savedScreen := strings.TrimSuffix(out, "\n")
		renderer.write("\x1b[2J\x1b[H") // clear screen
		defer func() {
			renderer.write(colorRst + "\x1b[2J\x1b[H")
			// Raw-mode programs turn off output processing, so a bare \n
			// would not return to column 0.
			renderer.write(strings.ReplaceAll(savedScreen, "\n", "\r\n"))
			renderer.write(fmt.Sprintf("\x1b[%d;%dH", ps.CursorY+1, ps.CursorX+1))
			renderer.write(colorRst)
		}()
	} else {
		renderer.EnterAltScreen()
		defer renderer.ExitAltScreen()
		renderer.write("\x1b[H")
	}

	// Render with labels and wait for label key.
	cursorX, cursorY := ps.rankCursor()
	matches := AssignLabels(labelable(content, positions), cursorX, cursorY)
	renderer.RenderOverlay(content, matches, utf8.RuneCountInString(query), ps.PaneWidth, ps.PaneHeight)

	maxLabelLen := 0
	for _, m := range matches {
		if len(m.Label) > maxLabelLen {
			maxLabelLen = len(m.Label)
		}
	}

	debugLog("showing %d labels (maxLen=%d), waiting for label key", len(matches), maxLabelLen)

	// Collect label chars one at a time, up to the max label length.
	var label string
	for len(label) < maxLabelLen {
		ch, ok, err := readKey("label:")
		if err != nil {
			return nil, fmt.Errorf("label prompt: %w", err)
		}
		if !ok {
			debugLog("label prompt timeout/cancel")
			return nil, nil
		}
		label += string(ch)
		debugLog("label input so far: %q", label)

		// Exact match: the caller jumps there.
		if target := findMatchByLabel(matches, label); target != nil {
			return target, nil
		}

		// Check if any labels still have this prefix — if not, bail.
		hasPrefix := false
		for _, m := range matches {
			if len(m.Label) > len(label) && m.Label[:len(label)] == label {
				hasPrefix = true
				break
			}
		}
		if !hasPrefix {
			break
		}
	}

	debugLog("no match for label %q", label)
	return nil, nil
}

func findMatchByLabel(matches []Match, label string) *Match {
	for i := range matches {
		if matches[i].Label == label {
			return &matches[i]
		}
	}
	return nil
}

func captureContent(ps *PaneState) ([]string, error) {
	start := -ps.ScrollPosition
	end := start + ps.PaneHeight - 1
	out, err := tmuxCmd("capture-pane", "-p", "-t", ps.PaneID,
		"-S", strconv.Itoa(start), "-E", strconv.Itoa(end))
	if err != nil {
		return nil, fmt.Errorf("capture-pane: %w", err)
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	return lines, nil
}
