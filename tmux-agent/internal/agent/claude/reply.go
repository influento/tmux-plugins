package claude

import (
	"encoding/json"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
)

// hookOutput is what a hook prints for Claude Code.
type hookOutput struct {
	Decision string       `json:"decision,omitempty"`
	Reason   string       `json:"reason,omitempty"`
	Specific hookSpecific `json:"hookSpecificOutput"`
}

type hookSpecific struct {
	Event          string `json:"hookEventName"`
	Context        string `json:"additionalContext,omitempty"`
	Suppress       bool   `json:"suppressOriginalPrompt,omitempty"`
	Decision       string `json:"permissionDecision,omitempty"`
	DecisionReason string `json:"permissionDecisionReason,omitempty"`
}

const (
	promptEvent    = "UserPromptSubmit"
	toolEndEvent   = "PostToolUse"
	toolStartEvent = "PreToolUse"
	startEvent     = "SessionStart"
)

// HoldReply: a blocked prompt is erased from the context, and no model is
// called; also in a running turn, for a message that joins it. Claude Code
// shows why in the pane. A prompt typed in comes back into the input box;
// a skill's does not (2.1.332).
func (Claude) HoldReply(why string) ([]byte, error) {
	return json.Marshal(hookOutput{Decision: "block", Reason: why, Specific: hookSpecific{Event: promptEvent, Suppress: true}})
}

// Tells: a prompt's hook adds text to its turn, also for one that joins a
// running turn; a tool call's, after its result (2.1.335); a session
// start's, also a compaction's, to the new context.
func (Claude) Tells(ev agent.Event) bool {
	return ev.Submitted || ev.ToolEnd || ev.Kind == agent.SessionStart || ev.Kind == agent.Compacted
}

// TellReply adds text beside the prompt, the tool call's result or the
// session's start.
func (Claude) TellReply(ev agent.Event, text string) ([]byte, error) {
	event := promptEvent
	switch {
	case ev.ToolEnd:
		event = toolEndEvent
	case ev.Kind == agent.SessionStart || ev.Kind == agent.Compacted:
		event = startEvent
	}
	return json.Marshal(hookOutput{Specific: hookSpecific{Event: event, Context: text}})
}

// RefuseReply: a tool call's hook that denies the call; the model gets why.
func (Claude) RefuseReply(_ agent.Event, why string) ([]byte, error) {
	return json.Marshal(hookOutput{Specific: hookSpecific{Event: toolStartEvent, Decision: "deny", DecisionReason: why}})
}

// ContextMax: Claude Code gives the model the first 2 KB of a hook's
// context of more than 10,000 characters, and a file for the rest (2.1.332).
func (Claude) ContextMax() int { return 9500 }
