package agy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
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
	if session == "" || name == "" || getenv == nil {
		return false, nil
	}
	addr := getenv("ANTIGRAVITY_LS_ADDRESS")
	token := getenv("ANTIGRAVITY_CSRF_TOKEN")
	if addr == "" || token == "" {
		return false, nil
	}
	body, err := json.Marshal(updateConversationReq{
		ConversationID: session,
		Annotations:    updateConversationTitle{Title: name},
	})
	if err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(ctx, renameTimeout)
	defer cancel()
	url := "http://" + addr + "/product.v1.ConversationService/UpdateConversation"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connect-Protocol-Version", "1")
	req.Header.Set("x-antigravity-csrf-token", token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false, err
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("UpdateConversation: status %d", resp.StatusCode)
	}
	return true, nil
}
