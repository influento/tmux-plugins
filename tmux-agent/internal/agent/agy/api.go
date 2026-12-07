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

const apiTimeout = 500 * time.Millisecond

type conversation struct {
	ID       string `json:"id"`
	Metadata struct {
		ParentConversationID string `json:"parentConversationId"`
		RootConversationID   string `json:"rootConversationId"`
	} `json:"metadata"`
	State struct {
		RunState   string `json:"runState"`
		UpdateTime string `json:"updateTime"`
	} `json:"state"`
}

// callConversationService invokes one method on the local Antigravity
// language server's ConversationService over Connect HTTP+JSON. ok is false
// when the server address or CSRF token is absent from getenv.
func callConversationService(ctx context.Context, method string, timeout time.Duration, getenv func(string) string, reqBody, respBody any) (ok bool, err error) {
	if getenv == nil {
		return false, nil
	}
	addr := getenv("ANTIGRAVITY_LS_ADDRESS")
	token := getenv("ANTIGRAVITY_CSRF_TOKEN")
	if addr == "" || token == "" {
		return false, nil
	}
	body, err := json.Marshal(reqBody)
	if err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	url := "http://" + addr + "/product.v1.ConversationService/" + method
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
		return false, fmt.Errorf("%s: status %d", method, resp.StatusCode)
	}
	if respBody != nil {
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(respBody); err != nil {
			return false, err
		}
	}
	return true, nil
}

func getConversation(ctx context.Context, id string, getenv func(string) string) (conversation, bool) {
	var conv conversation
	ok, err := callConversationService(ctx, "GetConversation", apiTimeout, getenv,
		struct {
			ConversationID string `json:"conversationId"`
		}{ConversationID: id},
		&conv,
	)
	if err != nil || !ok {
		return conversation{}, false
	}
	return conv, true
}

func listChildConversations(ctx context.Context, parentID string, getenv func(string) string) ([]conversation, bool) {
	var resp struct {
		Conversations []conversation `json:"conversations"`
	}
	ok, err := callConversationService(ctx, "ListConversations", apiTimeout, getenv,
		struct {
			ParentConversationID string `json:"parentConversationId"`
			PageSize             int    `json:"pageSize"`
		}{ParentConversationID: parentID, PageSize: 100},
		&resp,
	)
	if err != nil || !ok {
		return nil, false
	}
	return resp.Conversations, true
}
