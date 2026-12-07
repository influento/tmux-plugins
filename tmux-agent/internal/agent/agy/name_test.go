package agy_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/agy"
)

func TestRenameSession(t *testing.T) {
	t.Parallel()
	var a agy.Agy

	t.Run("missing env returns false without error", func(t *testing.T) {
		t.Parallel()
		ok, err := a.RenameSession(context.Background(), "sess-1", "proj-a-agy", func(string) string { return "" })
		if err != nil || ok {
			t.Fatalf("RenameSession = (%v, %v), want (false, nil)", ok, err)
		}
	})

	t.Run("posts UpdateConversation with title and headers", func(t *testing.T) {
		t.Parallel()
		var gotPath, gotProto, gotCSRF string
		var gotBody struct {
			ConversationID string `json:"conversationId"`
			Annotations    struct {
				Title string `json:"title"`
			} `json:"annotations"`
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			gotProto = r.Header.Get("Connect-Protocol-Version")
			gotCSRF = r.Header.Get("X-Antigravity-Csrf-Token")
			_ = json.NewDecoder(r.Body).Decode(&gotBody)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
		}))
		defer srv.Close()

		addr := strings.TrimPrefix(srv.URL, "http://")
		env := func(k string) string {
			switch k {
			case "ANTIGRAVITY_LS_ADDRESS":
				return addr
			case "ANTIGRAVITY_CSRF_TOKEN":
				return "secret-token"
			}
			return ""
		}
		ok, err := a.RenameSession(context.Background(), "sess-1", "proj-a-agy", env)
		if err != nil || !ok {
			t.Fatalf("RenameSession = (%v, %v), want (true, nil)", ok, err)
		}
		if gotPath != "/product.v1.ConversationService/UpdateConversation" ||
			gotProto != "1" || gotCSRF != "secret-token" ||
			gotBody.ConversationID != "sess-1" || gotBody.Annotations.Title != "proj-a-agy" {
			t.Errorf("unexpected request: path=%q proto=%q csrf=%q body=%+v", gotPath, gotProto, gotCSRF, gotBody)
		}
	})

	t.Run("non-200 returns error", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srv.Close()

		addr := strings.TrimPrefix(srv.URL, "http://")
		env := func(k string) string {
			if k == "ANTIGRAVITY_LS_ADDRESS" {
				return addr
			}
			if k == "ANTIGRAVITY_CSRF_TOKEN" {
				return "tok"
			}
			return ""
		}
		ok, err := a.RenameSession(context.Background(), "sess-1", "proj-a-agy", env)
		if err == nil || ok {
			t.Fatalf("RenameSession = (%v, %v), want (false, error)", ok, err)
		}
	})
}
