package agy

import (
	"bytes"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
)

// contextTail is how much of a transcript's end Context/Model/LastCommand read.
const contextTail = 1 << 20

// defaultContextWindow is the context window for Gemini models when no
// status line reports a smaller window.
const defaultContextWindow int64 = 1_000_000

// Context reads the total input tokens (uncached input + cache read) of the
// last PLANNER_RESPONSE in transcript. The limit is window (default 1M),
// capped by AGY_CLI_AUTO_COMPACT_OVERRIDE when set (tokens, K/M shorthand,
// or percentage, matching agy's own auto-compaction override).
func (Agy) Context(transcript, _, _ string, window int64, getenv func(string) string) (used, limit int64, ok bool) {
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
			return n, contextLimit(window, getenv), true
		}
	}
	return 0, 0, false
}

// contextLimit applies AGY_CLI_AUTO_COMPACT_OVERRIDE (e.g. "400000", "400K",
// "0.5M", "80%"), capped by window.
func contextLimit(window int64, getenv func(string) string) int64 {
	if getenv == nil {
		return window
	}
	raw := strings.TrimSpace(getenv("AGY_CLI_AUTO_COMPACT_OVERRIDE"))
	if raw == "" {
		return window
	}
	var override int64
	upper := strings.ToUpper(raw)
	switch {
	case strings.HasSuffix(upper, "%"):
		p, err := strconv.ParseFloat(strings.TrimSuffix(upper, "%"), 64)
		if err != nil || p <= 0 || p > 100 {
			return window
		}
		override = int64(float64(window) * p / 100)
	case strings.HasSuffix(upper, "K"):
		n, err := strconv.ParseFloat(strings.TrimSuffix(upper, "K"), 64)
		if err != nil || n <= 0 {
			return window
		}
		override = int64(n * 1_000)
	case strings.HasSuffix(upper, "M"):
		n, err := strconv.ParseFloat(strings.TrimSuffix(upper, "M"), 64)
		if err != nil || n <= 0 {
			return window
		}
		override = int64(n * 1_000_000)
	default:
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n <= 0 {
			return window
		}
		override = n
	}
	if override <= 0 {
		return window
	}
	return min(window, override)
}
