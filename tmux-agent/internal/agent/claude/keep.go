package claude

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// CompactInput: Claude Code's own compaction, which writes a compact
// boundary row into the transcript when it ends.
func (Claude) CompactInput() string { return "/compact" }

func (Claude) Compacted(transcript string, since time.Time) bool {
	for _, line := range slices.Backward(tailLines(transcript, contextTail)) {
		if !bytes.Contains(line, []byte(`"compact_boundary"`)) {
			continue
		}
		var e struct {
			Type      string    `json:"type"`
			Subtype   string    `json:"subtype"`
			Timestamp time.Time `json:"timestamp"`
		}
		if json.Unmarshal(line, &e) == nil && e.Type == "system" && e.Subtype == "compact_boundary" {
			return !e.Timestamp.Before(since)
		}
	}
	return false
}

// warmPrompt reads the whole context and writes almost nothing: its answer
// is one word.
const warmPrompt = "Reply with only: ok"

func (Claude) WarmPrompt() string { return warmPrompt }

// WarmFor: the user's choice for Claude Code (Dec 2026).
func (Claude) WarmFor() time.Duration { return 24 * time.Hour }

// RewindInput: /rewind opens what Esc Esc opens, without the timing of two
// keys.
func (Claude) RewindInput() string { return "/rewind" }

// The rewind as Claude Code 2.1.337 draws it: a dialog titled Rewind that
// lists the session's prompts, the one under the cursor marked ❯ (the last
// row, the current point, at its start), then the ways to restore to
// before the prompt picked, Restore conversation alone when no file
// changed since.
const (
	rewindTitle   = "Rewind"
	currentRow    = "(current)" // on the list only
	restoreChoice = "Restore conversation"
)

// RewindKey: on the list, the arrow towards the last row that shows the
// prompt, Enter on it; on the ways, the arrow towards Restore
// conversation, Enter on it.
func (Claude) RewindKey(screen, prompt string) string {
	lines := strings.Split(strings.TrimRight(screen, "\n"), "\n")
	top := -1
	for i, l := range slices.Backward(lines) {
		if strings.Trim(sgr.ReplaceAllString(l, ""), " │╭╮─") == rewindTitle {
			top = i
			break
		}
	}
	if top < 0 {
		return ""
	}
	at, restore, ping, onList := -1, -1, -1, false
	for i, l := range lines[top+1:] {
		l = strings.Trim(sgr.ReplaceAllString(l, ""), " │")
		if at < 0 && strings.HasPrefix(l, promptMark) {
			at = i
		}
		row := strings.TrimSpace(strings.TrimPrefix(l, promptMark))
		switch {
		case row == currentRow:
			onList = true
		case strings.TrimLeft(row, "0123456789. ") == restoreChoice: // a menu can number its rows
			restore = i
		case strings.Contains(l, prompt):
			ping = i
		}
	}
	to := ping
	if restore >= 0 && !onList {
		to = restore
	}
	switch {
	case at < 0 || to < 0:
		return ""
	case at < to:
		return "Down"
	case at > to:
		return "Up"
	}
	return "Enter"
}
