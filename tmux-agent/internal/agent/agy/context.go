package agy

import (
	"bytes"
	"encoding/json"
	"slices"
)

// contextTail is how much of a transcript's end Context/Model/LastCommand read.
const contextTail = 1 << 20

// defaultContextWindow is the context window for Gemini models when no
// status line reports a smaller window.
const defaultContextWindow int64 = 1_000_000

// Context reads the total input tokens (uncached input + cache read) of the
// last PLANNER_RESPONSE in transcript.
func (Agy) Context(transcript, _, _ string, window int64, _ func(string) string) (used, limit int64, ok bool) {
	for _, line := range slices.Backward(tailLines(transcript, contextTail)) {
		if !bytes.Contains(line, plannerMark) {
			continue
		}
		var l plannerLine
		if json.Unmarshal(line, &l) != nil || l.Type != "PLANNER_RESPONSE" {
			continue
		}
		if n := l.InputTokens + l.CacheReadTokens; n > 0 {
			if window <= 0 {
				window = defaultContextWindow
			}
			return n, window, true
		}
	}
	return 0, 0, false
}
