package agy_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/agy"
)

func TestIdleSince(t *testing.T) {
	t.Parallel()
	var a agy.Agy

	const wantToken = "csrf-test-token"
	const session = "11111111-2222-4333-8444-555555555555"
	idleAt := time.Date(2026, 12, 7, 13, 30, 0, 123456789, time.UTC)

	stateByID := map[string]struct {
		runState   string
		updateTime string
	}{
		"sess-idle": {
			runState:   "RUN_STATE_IDLE",
			updateTime: idleAt.Format(time.RFC3339Nano),
		},
		"sess-running": {
			runState:   "RUN_STATE_RUNNING",
			updateTime: idleAt.Format(time.RFC3339Nano),
		},
		"sess-cancelling": {
			runState:   "RUN_STATE_CANCELLING",
			updateTime: idleAt.Format(time.RFC3339Nano),
		},
		session: {
			runState:   "RUN_STATE_IDLE",
			updateTime: idleAt.Format(time.RFC3339Nano),
		},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/product.v1.ConversationService/GetConversation" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("X-Antigravity-Csrf-Token") != wantToken {
			http.Error(w, "bad token", http.StatusForbidden)
			return
		}
		var req struct {
			ConversationID string `json:"conversationId"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		st, ok := stateByID[req.ConversationID]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": req.ConversationID,
			"state": map[string]any{
				"runState":   st.runState,
				"updateTime": st.updateTime,
			},
		})
	}))
	defer srv.Close()

	addr := strings.TrimPrefix(srv.URL, "http://")
	runtimeDir := t.TempDir()
	directEnv := func(k string) string {
		switch k {
		case "ANTIGRAVITY_LS_ADDRESS":
			return addr
		case "ANTIGRAVITY_CSRF_TOKEN":
			return wantToken
		case "XDG_RUNTIME_DIR":
			return runtimeDir
		}
		return ""
	}

	t.Run("idle returns updateTime", func(t *testing.T) {
		got, ok := a.IdleSince(t.Context(), 42, "sess-idle", directEnv)
		if !ok || !got.Equal(idleAt) {
			t.Errorf("IdleSince = (%v, %v), want (%v, true)", got, ok, idleAt)
		}
	})

	t.Run("ends with the caller's context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if got, ok := a.IdleSince(ctx, 42, "sess-idle", directEnv); ok {
			t.Errorf("IdleSince(canceled) = (%v, true), want false", got)
		}
	})

	t.Run("running returns false", func(t *testing.T) {
		if got, ok := a.IdleSince(t.Context(), 42, "sess-running", directEnv); ok {
			t.Errorf("IdleSince(running) = (%v, true), want false", got)
		}
	})

	t.Run("cancelling returns false", func(t *testing.T) {
		if got, ok := a.IdleSince(t.Context(), 42, "sess-cancelling", directEnv); ok {
			t.Errorf("IdleSince(cancelling) = (%v, true), want false", got)
		}
	})

	t.Run("cached endpoint from ReadHook works for watcher without LS env", func(t *testing.T) {
		payload := []byte(`{"hookEventName":"SessionStart","conversationId":"` + session + `"}`)
		if _, ok, err := a.ReadHook(context.Background(), payload, directEnv); err != nil || !ok {
			t.Fatalf("ReadHook = (%v, %v)", ok, err)
		}
		watcherEnv := func(k string) string {
			if k == "XDG_RUNTIME_DIR" {
				return runtimeDir
			}
			return ""
		}
		got, ok := a.IdleSince(t.Context(), 42, session, watcherEnv)
		if !ok || !got.Equal(idleAt) {
			t.Errorf("IdleSince(cached) = (%v, %v), want (%v, true)", got, ok, idleAt)
		}
	})

	t.Run("missing env returns false", func(t *testing.T) {
		if got, ok := a.IdleSince(t.Context(), 42, "sess-idle", func(string) string { return "" }); ok {
			t.Errorf("IdleSince(empty env) = (%v, true), want false", got)
		}
	})

	if got := a.StatusFile(42, directEnv); got != "" {
		t.Errorf("StatusFile = %q, want empty", got)
	}
}
