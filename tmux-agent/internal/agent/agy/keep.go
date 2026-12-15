package agy

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"time"
)

var checkpointMark = []byte(`"CHECKPOINT"`)

// CompactInput: agy's own compaction, which writes a CHECKPOINT row into
// transcript.jsonl when it ends.
func (Agy) CompactInput() string { return "/compact" }

// Compacted reports whether transcript has a completed CHECKPOINT written at
// or after since. agy writes created_at at 1-second resolution (the second
// /compact started), so whole-second timestamps are rounded to the end of
// that second just like Answers.
func (Agy) Compacted(transcript string, since time.Time) bool {
	for _, line := range slices.Backward(tailLines(transcript)) {
		if !bytes.Contains(line, checkpointMark) {
			continue
		}
		var e struct {
			Type      string    `json:"type"`
			Status    string    `json:"status"`
			CreatedAt time.Time `json:"created_at"`
		}
		if json.Unmarshal(line, &e) != nil || e.Type != "CHECKPOINT" || e.Status != "DONE" || e.CreatedAt.IsZero() {
			continue
		}
		at := e.CreatedAt
		if at.Nanosecond() == 0 {
			at = at.Add(999 * time.Millisecond)
		}
		return !at.Before(since)
	}
	return false
}

// warmPrompt reads the whole context and writes almost nothing: its answer
// is one word. Its turns stay in the session (agy has no rewind), and the
// readers of answers, titles and usage tell them by it.
const warmPrompt = "Reply with only: ok"

func (Agy) WarmPrompt() string { return warmPrompt }

// WarmFor: the user's choice for agy, an experiment (Dec 2026).
func (Agy) WarmFor() time.Duration { return 12 * time.Hour }

// isWarm reports whether a USER_INPUT's content is the warm ping.
func isWarm(content string) bool { return strings.TrimSpace(typed(content)) == warmPrompt }
