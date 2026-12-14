package claude

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
)

var _ agent.BlockedReader = Claude{}

const automodeBlocked = "automode-blocked"

// Blocked reports why the last turn's last tool call is waiting on the user
// to allow and retry it: Claude Code's auto mode shows the retry banner at
// turn end only when the last tool call of the turn was blocked. "" when
// the turn ended without one.
func (Claude) Blocked(transcript string) string {
	var (
		found    bool
		toolID   string
		category string
	)
	for _, line := range slices.Backward(tailLines(transcript, contextTail)) {
		if !found && !bytes.Contains(line, []byte(`"user"`)) {
			continue
		}
		if found && !bytes.Contains(line, []byte(`"user"`)) && !bytes.Contains(line, []byte(`"tool_use"`)) {
			continue
		}
		var e struct {
			Type       string `json:"type"`
			Sidechain  bool   `json:"isSidechain"`
			Meta       bool   `json:"isMeta"`
			DenialKind string `json:"toolDenialKind"`
			AskedLater bool   `json:"toolDenialAskedLater"`
			Decision   struct {
				Category string `json:"classifierCategory"`
			} `json:"permissionDecision"`
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &e) != nil || e.Sidechain || e.Meta {
			continue
		}
		switch e.Type {
		case "user":
			var blocks []struct {
				Type      string `json:"type"`
				ToolUseID string `json:"tool_use_id"`
			}
			_ = json.Unmarshal(e.Message.Content, &blocks) // a string: a prompt
			lastID, hasResult := "", false
			for _, b := range blocks {
				if b.Type == "tool_result" {
					lastID, hasResult = b.ToolUseID, true
				}
			}
			if !hasResult {
				// The user's prompt: stop at this turn's boundary.
				if !found {
					return ""
				}
				return blockedFallback(category)
			}
			if found {
				continue
			}
			if e.DenialKind != automodeBlocked || !e.AskedLater {
				return ""
			}
			found, toolID, category = true, lastID, e.Decision.Category
			if toolID == "" {
				return blockedFallback(category)
			}
		case "assistant":
			if !found {
				continue
			}
			var blocks []struct {
				Type  string `json:"type"`
				ID    string `json:"id"`
				Name  string `json:"name"`
				Input fields `json:"input"`
			}
			if json.Unmarshal(e.Message.Content, &blocks) != nil {
				continue
			}
			for _, b := range slices.Backward(blocks) {
				if b.Type == "tool_use" && b.ID == toolID {
					return "blocked: " + label(or(b.Name, "tool"), b.Input)
				}
			}
		}
	}
	if found {
		return blockedFallback(category)
	}
	return ""
}

func blockedFallback(category string) string {
	if category != "" {
		return "blocked: " + strings.ReplaceAll(category, "_", " ")
	}
	return "blocked by auto mode"
}
