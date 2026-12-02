package claude

import (
	"bytes"
	"encoding/json"
	"slices"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
)

var _ agent.LastCommander = Claude{}

// LastCommand is the command of the last tool call the main agent made
// since the user's last prompt, when that call is Bash. A tool's result
// comes back as a user line too; a prompt is a user line without one.
func (Claude) LastCommand(transcript string) string {
	for _, line := range slices.Backward(tailLines(transcript, contextTail)) {
		if !bytes.Contains(line, []byte(`"user"`)) && !bytes.Contains(line, []byte(`"tool_use"`)) {
			continue
		}
		var e struct {
			Type      string `json:"type"`
			Sidechain bool   `json:"isSidechain"`
			Meta      bool   `json:"isMeta"`
			Message   struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &e) != nil || e.Sidechain || e.Meta {
			continue
		}
		var blocks []block
		_ = json.Unmarshal(e.Message.Content, &blocks) // a string: a prompt
		switch e.Type {
		case "assistant":
			for _, b := range slices.Backward(blocks) {
				if b.Type == "tool_use" {
					if b.Name == "Bash" {
						return b.Input.Command
					}
					return ""
				}
			}
		case "user":
			if !slices.ContainsFunc(blocks, func(b block) bool { return b.Type == "tool_result" }) {
				return "" // the prompt: the turn made no call before it
			}
		}
	}
	return ""
}
