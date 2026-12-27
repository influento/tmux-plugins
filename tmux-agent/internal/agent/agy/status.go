package agy

import (
	"context"
	"time"
)

// IdleSince queries ConversationService/GetConversation for session and
// reports when it became idle (state.runState == "RUN_STATE_IDLE").
// ok is false while running/cancelling or when the language server is
// unreachable.
func (Agy) IdleSince(ctx context.Context, _ int, session string, getenv func(string) string) (time.Time, bool) {
	if session == "" {
		return time.Time{}, false
	}
	conv, ok := getConversation(ctx, session, lsEnv(session, getenv))
	if !ok || conv.State.RunState != "RUN_STATE_IDLE" {
		return time.Time{}, false
	}
	at, err := time.Parse(time.RFC3339Nano, conv.State.UpdateTime)
	if err != nil {
		return time.Time{}, false
	}
	return at, true
}

// StatusFile returns "" because agy has no per-process status file on disk;
// live run state is queried through ConversationService/GetConversation.
func (Agy) StatusFile(_ int, _ func(string) string) string { return "" }
