package agy

import (
	"context"
	"time"
)

const renameTimeout = time.Second

type updateConversationReq struct {
	ConversationID string                  `json:"conversationId"`
	Annotations    updateConversationTitle `json:"annotations"`
}

type updateConversationTitle struct {
	Title string `json:"title"`
}

// RenameSession updates an agy conversation's title via the local
// ConversationService Connect HTTP+JSON API using ANTIGRAVITY_LS_ADDRESS and
// ANTIGRAVITY_CSRF_TOKEN from the hook's environment.
func (Agy) RenameSession(ctx context.Context, session, name string, getenv func(string) string) (bool, error) {
	if session == "" || name == "" {
		return false, nil
	}
	return callConversationService(ctx, "UpdateConversation", renameTimeout, getenv, updateConversationReq{
		ConversationID: session,
		Annotations:    updateConversationTitle{Title: name},
	}, nil)
}
