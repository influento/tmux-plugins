package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

func run(ctx context.Context) error {
	ps, err := capturePaneState(ctx)
	if err != nil {
		return fmt.Errorf("capture pane: %w", err)
	}

	debugLogf("paneID=%s tty=%s alt=%v copyMode=%v %dx%d cursor=%d,%d",
		ps.PaneID, ps.TTYPath, ps.AlternateScreen, ps.InCopyMode,
		ps.PaneWidth, ps.PaneHeight, ps.CursorX, ps.CursorY)

	// Read the search query from the @warp_query tmux option, set by the shell
	// wrapper's command-prompt. Using a tmux option (not run-shell) means query
	// characters like $ ; " ` are stored literally and never run through a shell.
	debugLogf("waiting for query from %s", optQuery)
	queryCtx, queryCancel := context.WithTimeout(ctx, inputTimeout)
	query, ok, err := readOptionValue(queryCtx, ps.PaneID, optQuery, nil)
	queryCancel()
	if err != nil {
		return fmt.Errorf("read query: %w", err)
	}
	if !ok || query == "" {
		return nil
	}
	if _, err := tmuxCmd(ctx, "set-option", "-pu", "-t", ps.PaneID, optQuery); err != nil { // clear after reading
		debugLogf("clear %s: %v", optQuery, err)
	}

	// Cancel existing copy mode if active.
	if ps.InCopyMode {
		if _, err := tmuxCmd(ctx, "send-keys", "-X", "-t", ps.PaneID, "cancel"); err != nil {
			debugLogf("cancel copy mode: %v", err)
		}
	}

	// Capture pane content.
	content, err := captureContent(ctx, ps)
	if err != nil {
		return err
	}
	positions := FindMatches(content, query)

	debugLogf("query=%q matches=%d", query, len(positions))

	if len(positions) == 0 {
		return nil
	}
	if len(positions) == 1 {
		return jumpToPosition(ctx, ps, content, positions[0].Col, positions[0].Row)
	}

	// Show overlay with labels and prompt for selection.
	renderer, err := newRenderer(ps.TTYPath)
	if err != nil {
		return err
	}
	defer func() {
		if err := renderer.Close(); err != nil {
			debugLogf("close tty: %v", err)
		}
	}()

	target, ok, err := pickLabel(ctx, renderer, ps, content, query, positions, func(prompt string) (byte, bool, error) {
		ctx, cancel := context.WithTimeout(ctx, inputTimeout)
		defer cancel()
		return promptChar(ctx, ps.PaneID, prompt)
	})
	if err != nil || !ok {
		return err
	}
	debugLogf("jumping to row=%d col=%d", target.Pos.Row, target.Pos.Col)
	return jumpToPosition(ctx, ps, content, target.Pos.Col, target.Pos.Row)
}

// pickLabel shows the labelled overlay and reads label keys from readKey
// until they name a match: ok is false when the user cancels or types no
// label. The pane's screen is back as it was when pickLabel returns, also on
// a panic, so the caller's jump moves the cursor on the real content.
func pickLabel(ctx context.Context, renderer *Renderer, ps *PaneState, content []string, query string, positions []Position,
	readKey func(prompt string) (byte, bool, error),
) (target Match, ok bool, err error) {
	if ps.AlternateScreen {
		// Capture with ANSI colors for proper restore.
		out, err := tmuxCmd(ctx, "capture-pane", "-ep", "-t", ps.PaneID)
		if err != nil {
			return Match{}, false, fmt.Errorf("capture-pane colors: %w", err)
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

	debugLogf("showing %d labels (maxLen=%d), waiting for label key", len(matches), maxLabelLen)

	// Collect label chars one at a time, up to the max label length.
	var label string
	for len(label) < maxLabelLen {
		ch, ok, err := readKey("label:")
		if err != nil {
			return Match{}, false, fmt.Errorf("label prompt: %w", err)
		}
		if !ok {
			debugLogf("label prompt timeout/cancel")
			return Match{}, false, nil
		}
		label += string(ch)
		debugLogf("label input so far: %q", label)

		// Exact match: the caller jumps there.
		if target, ok := findMatchByLabel(matches, label); ok {
			return target, true, nil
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

	debugLogf("no match for label %q", label)
	return Match{}, false, nil
}

func findMatchByLabel(matches []Match, label string) (Match, bool) {
	for _, m := range matches {
		if m.Label == label {
			return m, true
		}
	}
	return Match{}, false
}

func captureContent(ctx context.Context, ps *PaneState) ([]string, error) {
	start := -ps.ScrollPosition
	end := start + ps.PaneHeight - 1
	out, err := tmuxCmd(ctx, "capture-pane", "-p", "-t", ps.PaneID,
		"-S", strconv.Itoa(start), "-E", strconv.Itoa(end))
	if err != nil {
		return nil, fmt.Errorf("capture-pane: %w", err)
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	return lines, nil
}
