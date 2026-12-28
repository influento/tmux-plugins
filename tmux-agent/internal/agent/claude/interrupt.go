package claude

import (
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/internal/adapter"
)

// interruptTail is how much of a transcript's end Interrupted reads: the
// last turn's closing lines are there.
const interruptTail = 256 << 10

// interruptMark starts the line Claude Code writes as the user's when the
// user cuts a turn short: "[Request interrupted by user]" for Esc, "… for
// tool use]" for a declined permission.
const interruptMark = "[Request interrupted by user"

// Interrupted reports when the transcript's last turn was cut short by the
// user: the last message, a subagent's left out, is the interrupt mark.
func (Claude) Interrupted(transcript string) (time.Time, bool) {
	lines := adapter.TailLines(transcript, interruptTail)
	for _, line := range slices.Backward(lines) {
		var e transcriptRow
		if json.Unmarshal(line, &e) != nil || (e.Type != "user" && e.Type != "assistant") || e.Sidechain || e.Meta {
			continue
		}
		if e.Type == "user" && strings.HasPrefix(firstText(e.Message.Content), interruptMark) && !e.Timestamp.IsZero() {
			return e.Timestamp, true
		}
		return time.Time{}, false
	}
	return time.Time{}, false
}

// firstText is a message's text: the content when it is a string, else its
// first text part.
func firstText(content json.RawMessage) string {
	var s string
	if json.Unmarshal(content, &s) == nil {
		return s
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(content, &parts) != nil {
		return ""
	}
	for _, p := range parts {
		if p.Type == "text" {
			return p.Text
		}
	}
	return ""
}
