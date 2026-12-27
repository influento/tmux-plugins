package agy

import (
	"bytes"
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/internal/adapter"
)

// contextTail is how much of a transcript's end Context/Model/LastCommand read.
const contextTail = 1 << 20

// defaultContextWindow is the context window for Gemini models when no
// status line reports a smaller window.
const defaultContextWindow int64 = 1_000_000

// ContextLimit is window (default 1M), capped by AGY_CLI_AUTO_COMPACT_OVERRIDE
// when set (tokens, K/M shorthand, or percentage, matching agy's own
// auto-compaction override).
func (Agy) ContextLimit(_, _, _ string, window int64, getenv func(string) string) int64 {
	if window <= 0 {
		window = defaultContextWindow
	}
	return contextLimit(window, getenv)
}

// ContextUsed reads the total input tokens (uncached input + cache read) of
// the last PLANNER_RESPONSE in transcript; a completed CHECKPOINT after the
// last response clears the reading until the next model call. Its model
// changes no limit.
func (Agy) ContextUsed(transcript string) (used int64, model string, ok bool) {
	for _, line := range slices.Backward(adapter.TailLines(transcript, contextTail)) {
		if bytes.Contains(line, checkpointMark) {
			var c struct {
				Type   string `json:"type"`
				Status string `json:"status"`
			}
			if json.Unmarshal(line, &c) == nil && c.Type == "CHECKPOINT" && c.Status == "DONE" {
				// What was before the compaction no longer counts.
				return 0, "", false
			}
		}
		if !bytes.Contains(line, plannerMark) {
			continue
		}
		var l plannerLine
		if json.Unmarshal(line, &l) != nil || l.Type != "PLANNER_RESPONSE" {
			continue
		}
		if n := l.InputTokens + l.CacheReadTokens; n > 0 {
			return n, "", true
		}
	}
	return 0, "", false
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
		if err != nil || math.IsNaN(p) || math.IsInf(p, 0) || p <= 0 || p > 100 {
			return window
		}
		override = int64(float64(window) * p / 100)
	case strings.HasSuffix(upper, "K"):
		n, err := strconv.ParseFloat(strings.TrimSuffix(upper, "K"), 64)
		if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || n <= 0 {
			return window
		}
		v := n * 1_000
		if math.IsInf(v, 0) || v >= float64(window) {
			return window
		}
		override = int64(v)
	case strings.HasSuffix(upper, "M"):
		n, err := strconv.ParseFloat(strings.TrimSuffix(upper, "M"), 64)
		if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || n <= 0 {
			return window
		}
		v := n * 1_000_000
		if math.IsInf(v, 0) || v >= float64(window) {
			return window
		}
		override = int64(v)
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
