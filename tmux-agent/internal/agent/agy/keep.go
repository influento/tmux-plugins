package agy

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/internal/adapter"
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
	for _, line := range slices.Backward(adapter.TailLines(transcript, contextTail)) {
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

// WarmPrompt returns the shared warm ping prompt. Rewind takes each ping
// back; the readers of answers, titles and usage still skip it in case a
// ping stays (a user prompt arrived first).
func (Agy) WarmPrompt() string { return adapter.WarmPrompt }

// WarmFor: none, the user's choice (Dec 2026). agy drops about 8% of its
// caches at any ping interval, so the pings cost more than the cold reads
// they save; @agent_warm_for_agy turns warming on.
func (Agy) WarmFor() time.Duration { return 0 }

// RewindInput: /rewind opens agy's chat-only Rewind Conversation picker.
func (Agy) RewindInput() string { return "/rewind" }

const rewindTitle = "Rewind Conversation"

// RewindKey drives agy's Rewind Conversation picker (agy 1.5.32): a title
// line followed by prompt rows and "> (current)" at the bottom. Up/Down
// moves toward the last row holding prompt; Enter rewinds immediately and
// loads prompt into the input box.
func (Agy) RewindKey(screen, prompt string) string {
	lines := strings.Split(strings.TrimRight(screen, "\n"), "\n")
	top := -1
	for i, l := range slices.Backward(lines) {
		if strings.TrimSpace(adapter.StripSGR(l)) == rewindTitle {
			top = i
			break
		}
	}
	if top < 0 {
		return ""
	}
	at, ping := -1, -1
	for i, l := range lines[top+1:] {
		plain := strings.TrimSpace(adapter.StripSGR(l))
		if at < 0 && strings.HasPrefix(plain, promptMark) {
			at = i
		}
		if strings.Contains(plain, prompt) {
			ping = i
		}
	}
	switch {
	case at < 0 || ping < 0:
		return ""
	case at < ping:
		return "Down"
	case at > ping:
		return "Up"
	}
	return "Enter"
}

// isWarm reports whether a USER_INPUT's content is the warm ping.
func isWarm(content string) bool { return strings.TrimSpace(typed(content)) == adapter.WarmPrompt }
