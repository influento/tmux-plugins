package agy_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/agy"
)

func TestReadHookEnvSubagents(t *testing.T) {
	t.Parallel()
	const (
		rootID  = "11111111-2222-4333-8444-555555555555"
		childA  = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
		childB  = "bbbbbbbb-cccc-4ddd-8eee-ffffffffffff"
		csrfTok = "test-token"
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Antigravity-Csrf-Token") != csrfTok {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/product.v1.ConversationService/GetConversation":
			var req struct {
				ConversationID string `json:"conversationId"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.ConversationID == childA {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"id": childA,
					"metadata": map[string]any{
						"parentConversationId": rootID,
						"rootConversationId":   rootID,
					},
					"state": map[string]any{"runState": "RUN_STATE_RUNNING"},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":       req.ConversationID,
				"metadata": map[string]any{},
				"state":    map[string]any{"runState": "RUN_STATE_IDLE"},
			})
		case "/product.v1.ConversationService/ListConversations":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"conversations": []map[string]any{
					{"id": childA, "state": map[string]any{"runState": "RUN_STATE_RUNNING"}},
					{"id": childB, "state": map[string]any{"runState": "RUN_STATE_IDLE"}},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	addr := strings.TrimPrefix(srv.URL, "http://")
	runtimeDir := t.TempDir()
	getenv := func(k string) string {
		switch k {
		case "ANTIGRAVITY_LS_ADDRESS":
			return addr
		case "ANTIGRAVITY_CSRF_TOKEN":
			return csrfTok
		case "XDG_RUNTIME_DIR":
			return runtimeDir
		}
		return ""
	}

	var a agy.Agy
	ctx := context.Background()

	t.Run("child SessionStart becomes SubagentStart", func(t *testing.T) {
		t.Parallel()
		ev, ok, err := a.ReadHook(ctx, []byte(`{
			"hookEventName": "SessionStart",
			"conversationId": "`+childA+`",
			"transcriptPath": "/brain/`+childA+`/transcript.jsonl"
		}`), getenv)
		if err != nil || !ok {
			t.Fatalf("ReadHookEnv = %+v, %v, %v", ev, ok, err)
		}
		if ev.Kind != agent.SubagentStart || ev.SessionID != rootID || ev.By != childA || ev.Transcript != "" {
			t.Errorf("unexpected event: %+v", ev)
		}
		if ev.Subagent == nil || ev.Subagent.ID != childA || ev.Subagent.Transcript != "/brain/"+childA+"/transcript.jsonl" {
			t.Errorf("unexpected subagent: %+v", ev.Subagent)
		}
	})

	t.Run("child PreInvocation does not submit or clobber parent", func(t *testing.T) {
		t.Parallel()
		ev, ok, err := a.ReadHook(ctx, []byte(`{
			"hookEventName": "PreInvocation",
			"conversationId": "`+childA+`",
			"invocationNum": 0,
			"lastUserInput": "subagent task"
		}`), getenv)
		if err != nil || !ok {
			t.Fatalf("ReadHookEnv = %+v, %v, %v", ev, ok, err)
		}
		if ev.Kind != agent.Working || ev.SessionID != rootID || ev.By != childA || ev.Submitted || ev.Prompt != "" {
			t.Errorf("unexpected event: %+v", ev)
		}
	})

	t.Run("child Stop becomes SubagentEnd", func(t *testing.T) {
		t.Parallel()
		ev, ok, err := a.ReadHook(ctx, []byte(`{
			"hookEventName": "Stop",
			"conversationId": "`+childA+`",
			"transcriptPath": "/brain/`+childA+`/transcript.jsonl",
			"terminationReason": "NO_TOOL_CALL"
		}`), getenv)
		if err != nil || !ok {
			t.Fatalf("ReadHookEnv = %+v, %v, %v", ev, ok, err)
		}
		if ev.Kind != agent.SubagentEnd || ev.SessionID != rootID || ev.By != childA || ev.Subagent == nil || ev.Subagent.ID != childA {
			t.Errorf("unexpected event: %+v", ev)
		}
	})

	t.Run("parent Stop with fullyIdle=false lists running children", func(t *testing.T) {
		t.Parallel()
		ev, ok, err := a.ReadHook(ctx, []byte(`{
			"hookEventName": "Stop",
			"conversationId": "`+rootID+`",
			"terminationReason": "NO_TOOL_CALL",
			"fullyIdle": false
		}`), getenv)
		if err != nil || !ok {
			t.Fatalf("ReadHookEnv = %+v, %v, %v", ev, ok, err)
		}
		if ev.Kind != agent.TurnEnd || !slices.Equal(ev.Subagents, []string{childA}) {
			t.Errorf("unexpected event: %+v (want Subagents=[%s])", ev, childA)
		}
		if ev.Awaits != 0 || len(ev.ActiveJobs) != 0 {
			t.Errorf("Awaits %d, jobs %+v; want none: the subagent explains fullyIdle", ev.Awaits, ev.ActiveJobs)
		}
	})

	t.Run("parent Stop keeps the transcript's task beside running children", func(t *testing.T) {
		t.Parallel()
		// "task" is also the ID of the job that stands for an unknown task.
		path := filepath.Join(t.TempDir(), "transcript.jsonl")
		lines := `{"type":"PLANNER_RESPONSE","tool_calls":[{"name":"run_command","args":{"CommandLine":"make test"}}]}
{"type":"RUN_COMMAND","content":"Tool is running as a background task with task id: task"}
`
		if err := os.WriteFile(path, []byte(lines), 0o600); err != nil {
			t.Fatal(err)
		}
		ev, ok, err := a.ReadHook(ctx, []byte(`{
			"hookEventName": "Stop",
			"conversationId": "`+rootID+`",
			"transcriptPath": "`+path+`",
			"fullyIdle": false
		}`), getenv)
		if err != nil || !ok {
			t.Fatalf("ReadHook = %+v, %v, %v", ev, ok, err)
		}
		if !slices.Equal(ev.Subagents, []string{childA}) {
			t.Errorf("Subagents = %v, want [%s]", ev.Subagents, childA)
		}
		if ev.Awaits != 1 || len(ev.ActiveJobs) != 1 || ev.ActiveJobs[0].Summary != "make test" {
			t.Errorf("Awaits %d, jobs %+v; want the make test task", ev.Awaits, ev.ActiveJobs)
		}
	})
}

// A failed lookup is no word that the conversation has no parent: the
// transcript tells a child's hook from a top-level one's.
func TestReadHookFailedLookup(t *testing.T) {
	t.Parallel()
	const (
		rootID       = "11111111-2222-4333-8444-555555555555"
		childID      = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
		grandchildID = "bbbbbbbb-cccc-4ddd-8eee-ffffffffffff"
	)
	brain := t.TempDir()
	path := func(id string) string {
		return filepath.Join(brain, id, ".system_generated", "logs", "transcript.jsonl")
	}
	message := func(sender string) string {
		return `{"type":"SYSTEM_MESSAGE","content":"[Message] timestamp=2026-12-07T11:12:38Z sender=` + sender + ` priority=MESSAGE_PRIORITY_HIGH content=task"}`
	}
	for id, line := range map[string]string{
		rootID:       `{"type":"USER_INPUT","content":"check tests"}`,
		childID:      message(rootID),
		grandchildID: message(childID),
	} {
		if err := os.MkdirAll(filepath.Dir(path(id)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path(id), []byte(line+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	servers := map[string]http.HandlerFunc{
		"error": func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		},
		"over 1 MiB": func(w http.ResponseWriter, _ *http.Request) {
			type meta struct {
				Parent string `json:"parentConversationId"`
				Root   string `json:"rootConversationId"`
			}
			if err := json.NewEncoder(w).Encode(struct {
				History  string `json:"history"`
				Metadata meta   `json:"metadata"`
			}{
				History:  strings.Repeat("x", 1<<20),
				Metadata: meta{Parent: rootID, Root: rootID},
			}); err != nil {
				t.Errorf("encode response: %v", err)
			}
		},
	}
	hooks := []struct {
		name, id, by string
		kind         agent.Kind
	}{
		{"SessionStart", childID, childID, agent.SubagentStart},
		{"PreInvocation", childID, childID, agent.Working},
		{"Stop", childID, childID, agent.SubagentEnd},
		{"Stop", grandchildID, grandchildID, agent.SubagentEnd},
		{"SessionStart", rootID, "", agent.SessionStart},
		{"Stop", rootID, "", agent.TurnEnd},
	}
	for name, handler := range servers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(handler)
			t.Cleanup(srv.Close)
			getenv := func(k string) string {
				switch k {
				case "ANTIGRAVITY_LS_ADDRESS":
					return strings.TrimPrefix(srv.URL, "http://")
				case "ANTIGRAVITY_CSRF_TOKEN":
					return "test-token"
				case "XDG_RUNTIME_DIR":
					return brain
				}
				return ""
			}
			for _, h := range hooks {
				payload, err := json.Marshal(map[string]any{
					"hookEventName":  h.name,
					"conversationId": h.id,
					"transcriptPath": path(h.id),
					"lastUserInput":  "task",
					"fullyIdle":      true,
				})
				if err != nil {
					t.Fatal(err)
				}
				ev, ok, err := agy.Agy{}.ReadHook(t.Context(), payload, getenv)
				if err != nil || !ok {
					t.Fatalf("%s of %s: ok %v, err %v", h.name, h.id, ok, err)
				}
				if ev.Kind != h.kind || ev.SessionID != rootID || ev.By != h.by {
					t.Errorf("%s of %s = kind %v, session %s, by %q; want %v, %s, %q",
						h.name, h.id, ev.Kind, ev.SessionID, ev.By, h.kind, rootID, h.by)
				}
			}
		})
	}
}

// Every tool call sends two hooks: only a conversation's first one asks the
// language server for its parent, and one that got no answer asks again.
func TestReadHookAsksParentOnce(t *testing.T) {
	t.Parallel()
	const (
		rootID  = "11111111-2222-4333-8444-555555555555"
		childID = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	)
	for _, tt := range []struct{ name, id, parent, by string }{
		{"top-level", rootID, "", ""},
		{"child", childID, rootID, childID},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var asked, listed atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/ListConversations") {
					listed.Add(1)
					_, _ = w.Write([]byte(`{}`))
					return
				}
				if asked.Add(1) == 1 {
					http.Error(w, "unavailable", http.StatusServiceUnavailable)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"id":       tt.id,
					"metadata": map[string]any{"parentConversationId": tt.parent, "rootConversationId": tt.parent},
				})
			}))
			t.Cleanup(srv.Close)
			runtimeDir := t.TempDir()
			getenv := func(k string) string {
				switch k {
				case "ANTIGRAVITY_LS_ADDRESS":
					return strings.TrimPrefix(srv.URL, "http://")
				case "ANTIGRAVITY_CSRF_TOKEN":
					return "test-token"
				case "XDG_RUNTIME_DIR":
					return runtimeDir
				}
				return ""
			}
			hook := func(name string) agent.Event {
				t.Helper()
				ev, ok, err := agy.Agy{}.ReadHook(t.Context(),
					[]byte(`{"hookEventName":"`+name+`","conversationId":"`+tt.id+`","fullyIdle":false}`), getenv)
				if err != nil || !ok {
					t.Fatalf("%s: ok %v, err %v", name, ok, err)
				}
				return ev
			}
			hook("PreInvocation") // the lookup fails
			for _, name := range []string{"PreToolUse", "PostToolUse", "PreToolUse", "Stop"} {
				if ev := hook(name); ev.SessionID != rootID || ev.By != tt.by {
					t.Errorf("%s = session %s, by %q; want %s, %q", name, ev.SessionID, ev.By, rootID, tt.by)
				}
			}
			if got := asked.Load(); got != 2 {
				t.Errorf("GetConversation requests = %d, want 2: the failed one and one more", got)
			}
			// Which subagents run changes: a top-level Stop always asks.
			wantListed := int32(1)
			if tt.parent != "" {
				wantListed = 0
			}
			if got := listed.Load(); got != wantListed {
				t.Errorf("ListConversations requests = %d, want %d", got, wantListed)
			}
		})
	}
}

func TestSubagentFilesAndReader(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	const (
		parentID = "11111111-2222-4333-8444-555555555555"
		childID  = "d677d80e-120d-4204-bd82-e4d767e596c5"
	)
	brain := filepath.Join(home, ".gemini", "antigravity-cli", "brain")
	parentPath := filepath.Join(brain, parentID, ".system_generated", "logs", "transcript.jsonl")
	childPath := filepath.Join(brain, childID, ".system_generated", "logs", "transcript.jsonl")
	for _, p := range []string{parentPath, childPath} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	parentLines := []string{
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-07T11:10:00Z","content":"check tests"}`,
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-07T11:12:26Z","model":"gemini-4-neon-medium","input_tokens":5000,"cache_read_tokens":0,"output_tokens":100,"tool_calls":[{"name":"invoke_subagent","args":{"Model":"\"flash_lite\"","Prompt":"\"Reply with only the word: ok\"","Role":"\"Subagent Probe\"","TypeName":"\"research\""}}]}`,
		`{"step_index":2,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-07T11:12:38Z","content":"Created the following subagent:\n{\n  \"conversationId\":  \"` + childID + `\",\n  \"logAbsoluteUri\":  \"file://` + childPath + `\"\n}"}`,
		`{"step_index":3,"source":"SYSTEM","type":"SYSTEM_MESSAGE","status":"DONE","created_at":"2026-12-07T11:12:40Z","content":"[Message] timestamp=2026-12-07T11:12:39Z sender=` + childID + ` priority=MESSAGE_PRIORITY_HIGH content=ok"}`,
	}
	if err := os.WriteFile(parentPath, []byte(strings.Join(parentLines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Child starts running (only incoming message + tool call, no final response yet).
	childRunning := []string{
		`{"step_index":0,"source":"SYSTEM","type":"SYSTEM_MESSAGE","status":"DONE","created_at":"2026-12-07T11:12:38Z","content":"[Message] timestamp=2026-12-07T11:12:38Z sender=` + parentID + ` priority=MESSAGE_PRIORITY_HIGH content=Reply with only the word: ok"}`,
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-07T11:12:38Z","model":"gemini-3.5-flash-lite","input_tokens":10871,"cache_read_tokens":0,"output_tokens":349,"tool_calls":[{"name":"send_message","args":{"Message":"\"ok\"","Recipient":"\"` + parentID + `\""}}]}`,
	}
	if err := os.WriteFile(childPath, []byte(strings.Join(childRunning, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var a agy.Agy
	getenv := func(k string) string {
		if k == "HOME" {
			return home
		}
		return ""
	}

	// Transcripts skips child subagent conversations so tokens does not double-count.
	tfs, err := a.Transcripts(getenv)
	if err != nil {
		t.Fatalf("Transcripts: %v", err)
	}
	if len(tfs) != 1 || tfs[0].Session != parentID {
		t.Fatalf("Transcripts = %+v, want only parent %s", tfs, parentID)
	}

	// SubagentSessions lists the parent session.
	sfs, err := a.SubagentSessions(getenv)
	if err != nil {
		t.Fatalf("SubagentSessions: %v", err)
	}
	if len(sfs) != 1 || sfs[0].Session != parentID {
		t.Fatalf("SubagentSessions = %+v, want parent %s", sfs, parentID)
	}

	// SubagentIDs extracts childID from parent transcript.
	ids, err := a.SubagentIDs(parentPath)
	if err != nil || !slices.Equal(ids, []string{childID}) {
		t.Fatalf("SubagentIDs = %v, %v; want [%s]", ids, err, childID)
	}

	// While running: SubagentEnded is "" and ReadSubagent returns Outcome == "".
	if got := a.SubagentEnded(parentPath, childID); got != "" {
		t.Fatalf("SubagentEnded(running) = %q, want empty", got)
	}
	if sub, err := a.ReadSubagent(parentPath, childID); err != nil || sub.Outcome != "" {
		t.Fatalf("ReadSubagent(running) = %+v, %v; want empty Outcome", sub, err)
	}

	// Child finishes with final PLANNER_RESPONSE (no tool_calls).
	childDone := append(childRunning,
		`{"step_index":2,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-07T11:12:39Z","model":"gemini-3.5-flash-lite","input_tokens":3129,"cache_read_tokens":8142,"output_tokens":1,"content":"ok"}`,
	)
	if err := os.WriteFile(childPath, []byte(strings.Join(childDone, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if got := a.SubagentEnded(parentPath, childID); got != agent.OutcomeDone {
		t.Fatalf("SubagentEnded(done) = %q, want %q", got, agent.OutcomeDone)
	}
	size, err := a.SubagentSize(parentPath, childID)
	if err != nil || size <= 0 {
		t.Fatalf("SubagentSize = %d, %v; want > 0", size, err)
	}

	sub, err := a.ReadSubagent(parentPath, childID)
	if err != nil {
		t.Fatalf("ReadSubagent(done): %v", err)
	}
	if sub.ID != childID || sub.Type != "research" || sub.Description != "Subagent Probe" ||
		sub.Prompt != "Reply with only the word: ok" || sub.Result != "ok" ||
		sub.Model != "gemini-3.5-flash-lite" || sub.Outcome != agent.OutcomeDone || sub.Depth != 1 || sub.Size != size {
		t.Errorf("ReadSubagent metadata = %+v", sub)
	}
	if sub.Tokens == nil || sub.Tokens.Input != 14000 || sub.Tokens.CacheRead != 8142 || sub.Tokens.Output != 350 {
		t.Errorf("ReadSubagent tokens = %+v, want Input=14000 CacheRead=8142 Output=350", sub.Tokens)
	}
}

// transcript_full.jsonl, the transcript agy's hooks name, writes tool args
// as JSON values of their own types; a child's file can hold them too.
func TestSubagentTypedArgs(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	const (
		parentID = "11111111-2222-4333-8444-666666666666"
		childID  = "22222222-3333-4444-8555-777777777777"
	)
	brain := filepath.Join(home, ".gemini", "antigravity-cli", "brain")
	parentPath := filepath.Join(brain, parentID, ".system_generated", "logs", "transcript_full.jsonl")
	childPath := filepath.Join(brain, childID, ".system_generated", "logs", "transcript.jsonl")
	write := func(path string, lines ...string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(parentPath,
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-10T11:10:00Z","content":"<USER_REQUEST>\ncheck tests\n</USER_REQUEST>"}`,
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-10T11:12:26Z","model":"gemini-4-neon-medium","input_tokens":5000,"output_tokens":100,"tool_calls":[{"name":"read_file","args":{"Path":"/work/proj-a/a.go","StartLine":1}},{"name":"invoke_subagent","args":{"Prompt":"Count the tests","Role":"Test Counter","TypeName":"research"}}]}`,
		`{"step_index":2,"source":"MODEL","type":"VIEW_FILE","status":"DONE","created_at":"2026-12-10T11:12:27Z","content":"package a"}`,
		`{"step_index":3,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-10T11:12:38Z","content":"Created the following subagent:\n{\n  \"conversationId\":  \"`+childID+`\"\n}"}`,
	)
	write(childPath,
		`{"step_index":0,"source":"SYSTEM","type":"SYSTEM_MESSAGE","status":"DONE","created_at":"2026-12-10T11:12:38Z","content":"[Message] timestamp=2026-12-10T11:12:38Z sender=`+parentID+` priority=MESSAGE_PRIORITY_HIGH content=Count the tests"}`,
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-10T11:12:39Z","model":"gemini-3.5-flash-lite","input_tokens":1000,"cache_read_tokens":0,"output_tokens":10,"tool_calls":[{"name":"run_command","args":{"CommandLine":"go test ./...","IsDaemon":false,"WaitMsBeforeAsync":500}}]}`,
		`{"step_index":2,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-10T11:12:40Z","model":"gemini-3.5-flash-lite","input_tokens":200,"cache_read_tokens":1000,"output_tokens":20,"tool_calls":[{"name":"send_message","args":{"Message":"42 tests","Recipient":"`+parentID+`","Urgent":true}}]}`,
		`{"step_index":3,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-10T11:12:41Z","model":"gemini-3.5-flash-lite","input_tokens":30,"cache_read_tokens":1200,"output_tokens":1,"content":"done"}`,
	)

	var a agy.Agy
	ids, err := a.SubagentIDs(parentPath)
	if err != nil || !slices.Equal(ids, []string{childID}) {
		t.Fatalf("SubagentIDs = %v, %v; want [%s]", ids, err, childID)
	}
	sub, err := a.ReadSubagent(parentPath, childID)
	if err != nil {
		t.Fatalf("ReadSubagent: %v", err)
	}
	if sub.Type != "research" || sub.Description != "Test Counter" || sub.Prompt != "Count the tests" ||
		sub.Result != "42 tests" || sub.Model != "gemini-3.5-flash-lite" {
		t.Errorf("ReadSubagent = %+v", sub)
	}
	if sub.Tokens == nil || sub.Tokens.Input != 1230 || sub.Tokens.CacheRead != 2200 || sub.Tokens.Output != 31 {
		t.Errorf("ReadSubagent tokens = %+v, want Input=1230 CacheRead=2200 Output=31", sub.Tokens)
	}
}

func TestSubagentTruncUTF8(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	const (
		parentID = "11111111-2222-4333-8444-888888888888"
		childID  = "22222222-3333-4444-8555-999999999999"
		limit    = 64 << 10
	)
	brain := filepath.Join(home, ".gemini", "antigravity-cli", "brain")
	parentPath := filepath.Join(brain, parentID, ".system_generated", "logs", "transcript.jsonl")
	childPath := filepath.Join(brain, childID, ".system_generated", "logs", "transcript.jsonl")
	for _, p := range []string{parentPath, childPath} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	// Place a 2-byte rune ("é") and a 4-byte rune ("😀") straddling the 64 KiB byte limit.
	longPrompt := strings.Repeat("a", limit-1) + "é" + "tail"
	longResult := strings.Repeat("b", limit-2) + "😀" + "tail"

	invokeLine, err := json.Marshal(map[string]any{
		"step_index": 1,
		"source":     "MODEL",
		"type":       "PLANNER_RESPONSE",
		"status":     "DONE",
		"created_at": "2026-12-10T11:12:26Z",
		"model":      "gemini-4-neon-medium",
		"tool_calls": []map[string]any{{
			"name": "invoke_subagent",
			"args": map[string]any{
				"Prompt":   longPrompt,
				"Role":     "UTF-8 Probe",
				"TypeName": "research",
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	resultLine, err := json.Marshal(map[string]any{
		"step_index": 3,
		"source":     "SYSTEM",
		"type":       "SYSTEM_MESSAGE",
		"status":     "DONE",
		"created_at": "2026-12-10T11:12:40Z",
		"content":    "[Message] timestamp=2026-12-10T11:12:39Z sender=" + childID + " priority=MESSAGE_PRIORITY_HIGH content=" + longResult,
	})
	if err != nil {
		t.Fatal(err)
	}
	parentLines := []string{
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-10T11:10:00Z","content":"check utf8"}`,
		string(invokeLine),
		`{"step_index":2,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-10T11:12:38Z","content":"Created the following subagent:\n{\n  \"conversationId\":  \"` + childID + `\"\n}"}`,
		string(resultLine),
	}
	if err := os.WriteFile(parentPath, []byte(strings.Join(parentLines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	childLines := []string{
		`{"step_index":0,"source":"SYSTEM","type":"SYSTEM_MESSAGE","status":"DONE","created_at":"2026-12-10T11:12:38Z","content":"[Message] timestamp=2026-12-10T11:12:38Z sender=` + parentID + ` priority=MESSAGE_PRIORITY_HIGH content=start"}`,
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-10T11:12:39Z","model":"gemini-3.5-flash-lite","content":"done"}`,
	}
	if err := os.WriteFile(childPath, []byte(strings.Join(childLines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var a agy.Agy
	sub, err := a.ReadSubagent(parentPath, childID)
	if err != nil {
		t.Fatalf("ReadSubagent: %v", err)
	}
	if !utf8.ValidString(sub.Prompt) {
		t.Errorf("sub.Prompt is invalid UTF-8 (len=%d)", len(sub.Prompt))
	}
	if want := strings.Repeat("a", limit-1); sub.Prompt != want {
		t.Errorf("len(sub.Prompt) = %d, want %d", len(sub.Prompt), len(want))
	}
	if !utf8.ValidString(sub.Result) {
		t.Errorf("sub.Result is invalid UTF-8 (len=%d)", len(sub.Result))
	}
	if want := strings.Repeat("b", limit-2); sub.Result != want {
		t.Errorf("len(sub.Result) = %d, want %d", len(sub.Result), len(want))
	}
}

func TestSubagentMultilineMessages(t *testing.T) {
	t.Parallel()
	const (
		parentID = "11111111-2222-4333-8444-aaaaaaaaaaaa"
		childID  = "22222222-3333-4444-8555-bbbbbbbbbbbb"
		prompt   = "Count the tests.\n\nReport the total."
		result   = "42 tests:\n\n- 40 pass\n- 2 fail"
	)
	brain := t.TempDir()
	parentPath := filepath.Join(brain, parentID, ".system_generated", "logs", "transcript.jsonl")
	childPath := filepath.Join(brain, childID, ".system_generated", "logs", "transcript.jsonl")
	write := func(path string, lines ...map[string]any) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		for _, line := range lines {
			if err := json.NewEncoder(&b).Encode(line); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// agy wraps each message in a SYSTEM_MESSAGE element.
	message := func(sender, text string) map[string]any {
		return map[string]any{
			"type": "SYSTEM_MESSAGE",
			"content": "The following is a <SYSTEM_MESSAGE> not actually sent by the user.\n<SYSTEM_MESSAGE>\n" +
				"[Message] timestamp=2026-12-10T11:12:39Z sender=" + sender +
				" priority=MESSAGE_PRIORITY_HIGH content=" + text + "\n</SYSTEM_MESSAGE>",
		}
	}
	// With no invoke_subagent call, the prompt comes from the child's message.
	write(parentPath,
		map[string]any{"type": "GENERIC", "content": "Created the following subagent:\n{\"conversationId\": \"" + childID + "\"}"},
		message(childID, result),
	)
	write(childPath,
		message(parentID, prompt),
		map[string]any{"type": "PLANNER_RESPONSE", "content": "done"},
	)

	sub, err := agy.Agy{}.ReadSubagent(parentPath, childID)
	if err != nil {
		t.Fatalf("ReadSubagent: %v", err)
	}
	if sub.Result != result {
		t.Errorf("Result = %q, want %q", sub.Result, result)
	}
	if sub.Prompt != prompt {
		t.Errorf("Prompt = %q, want %q", sub.Prompt, prompt)
	}
}

func TestReadSubagentCachesParentAndInvalidates(t *testing.T) {
	t.Parallel()
	const (
		parentID = "11111111-2222-4333-8444-cccccccccccc"
		childA   = "aaaaaaaa-1111-4222-8333-000000000001"
		childB   = "bbbbbbbb-1111-4222-8333-000000000002"
	)
	brain := t.TempDir()
	parentPath := filepath.Join(brain, parentID, ".system_generated", "logs", "transcript.jsonl")
	childPath := func(id string) string {
		return filepath.Join(brain, id, ".system_generated", "logs", "transcript.jsonl")
	}
	write := func(path string, lines ...string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	parentLines := []string{
		`{"step_index":0,"type":"PLANNER_RESPONSE","tool_calls":[{"name":"invoke_subagent","args":{"Prompt":"task A","Role":"Role A","TypeName":"research"}},{"name":"invoke_subagent","args":{"Prompt":"task B","Role":"Role B","TypeName":"self"}}]}`,
		`{"step_index":1,"type":"GENERIC","content":"Created the following subagent:\n{\"conversationId\": \"` + childA + `\"}"}`,
		`{"step_index":2,"type":"GENERIC","content":"Created the following subagent:\n{\"conversationId\": \"` + childB + `\"}"}`,
		`{"step_index":3,"type":"SYSTEM_MESSAGE","content":"[Message] timestamp=2026-12-10T11:12:39Z sender=` + childA + ` priority=MESSAGE_PRIORITY_HIGH content=ans A"}`,
	}
	write(parentPath, parentLines...)
	write(childPath(childA),
		`{"step_index":0,"type":"SYSTEM_MESSAGE","content":"[Message] timestamp=2026-12-10T11:12:38Z sender=`+parentID+` content=task A"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","model":"gemini-3.5-flash-lite","input_tokens":100,"output_tokens":10,"content":"done A"}`,
	)
	write(childPath(childB),
		`{"step_index":0,"type":"SYSTEM_MESSAGE","content":"[Message] timestamp=2026-12-10T11:12:38Z sender=`+parentID+` content=task B"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","model":"gemini-3.5-flash-lite","input_tokens":200,"output_tokens":20,"content":"done B"}`,
	)

	var a agy.Agy
	ids, err := a.SubagentIDs(parentPath)
	if err != nil || !slices.Equal(ids, []string{childA, childB}) {
		t.Fatalf("SubagentIDs = %v, %v; want [%s %s]", ids, err, childA, childB)
	}

	// Make parent unreadable while keeping stat working: ReadSubagent must use
	// the cached parent metadata without re-opening parentPath.
	if os.Geteuid() != 0 {
		if err := os.Chmod(parentPath, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(parentPath, 0o600) })
	}

	subA, err := a.ReadSubagent(parentPath, childA)
	if err != nil {
		t.Fatalf("ReadSubagent(A): %v", err)
	}
	if subA.Type != "research" || subA.Description != "Role A" || subA.Prompt != "task A" || subA.Result != "ans A" {
		t.Errorf("subA = %+v", subA)
	}
	subB, err := a.ReadSubagent(parentPath, childB)
	if err != nil {
		t.Fatalf("ReadSubagent(B): %v", err)
	}
	if subB.Type != "self" || subB.Description != "Role B" || subB.Prompt != "task B" || subB.Result != "done B" {
		t.Errorf("subB = %+v", subB)
	}

	// Appending to parentPath changes its size and invalidates the cache.
	if err := os.Chmod(parentPath, 0o600); err != nil {
		t.Fatal(err)
	}
	parentLines = append(parentLines,
		`{"step_index":4,"type":"SYSTEM_MESSAGE","content":"[Message] timestamp=2026-12-10T11:12:40Z sender=`+childB+` priority=MESSAGE_PRIORITY_HIGH content=ans B"}`,
	)
	write(parentPath, parentLines...)

	subB2, err := a.ReadSubagent(parentPath, childB)
	if err != nil {
		t.Fatalf("ReadSubagent(B after append): %v", err)
	}
	if subB2.Result != "ans B" {
		t.Errorf("subB2.Result = %q, want %q", subB2.Result, "ans B")
	}
}

func TestReadSubagentLargeChildTranscript(t *testing.T) {
	t.Parallel()
	const (
		parentID = "11111111-2222-4333-8444-dddddddddddd"
		childID  = "cccccccc-1111-4222-8333-000000000003"
	)
	brain := t.TempDir()
	parentPath := filepath.Join(brain, parentID, ".system_generated", "logs", "transcript.jsonl")
	childPath := filepath.Join(brain, childID, ".system_generated", "logs", "transcript.jsonl")
	for _, p := range []string{parentPath, childPath} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(parentPath, []byte(`{"step_index":0,"type":"GENERIC","content":"Created the following subagent:\n{\"conversationId\": \"`+childID+`\"}"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Exceed the 1 MiB contextTail so ReadSubagent checks the tail and then
	// streams from offset 0 to collect early prompt and tokens.
	var b strings.Builder
	b.WriteString(`{"step_index":0,"type":"SYSTEM_MESSAGE","created_at":"2026-12-10T11:12:38Z","content":"[Message] timestamp=2026-12-10T11:12:38Z sender=` + parentID + ` content=early prompt"}` + "\n")
	b.WriteString(`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-12-10T11:12:39Z","model":"gemini-3.5-flash-lite","input_tokens":500,"output_tokens":50,"tool_calls":[{"name":"read_file","args":{"Path":"/a"}}]}` + "\n")
	pad := `{"step_index":2,"type":"GENERIC","content":"` + strings.Repeat("x", 64<<10) + `"}` + "\n"
	for range 18 {
		b.WriteString(pad)
	}
	b.WriteString(`{"step_index":3,"type":"PLANNER_RESPONSE","created_at":"2026-12-10T11:12:40Z","model":"gemini-3.5-flash-lite","input_tokens":100,"output_tokens":5,"content":"final answer"}` + "\n")
	if err := os.WriteFile(childPath, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}

	sub, err := agy.Agy{}.ReadSubagent(parentPath, childID)
	if err != nil {
		t.Fatalf("ReadSubagent(large): %v", err)
	}
	if sub.Outcome != agent.OutcomeDone || sub.Prompt != "early prompt" || sub.Result != "final answer" {
		t.Errorf("sub = %+v", sub)
	}
	if sub.Tokens == nil || sub.Tokens.Input != 600 || sub.Tokens.Output != 55 {
		t.Errorf("sub.Tokens = %+v, want Input=600 Output=55", sub.Tokens)
	}
}

func TestSubagentPositionalMatching(t *testing.T) {
	t.Parallel()
	const (
		parentID = "11111111-2222-4333-8444-eeeeeeeeeeee"
		childB   = "bbbbbbbb-2222-4333-8444-000000000001"
		childC   = "cccccccc-2222-4333-8444-000000000002"
	)
	brain := t.TempDir()
	parentPath := filepath.Join(brain, parentID, ".system_generated", "logs", "transcript.jsonl")
	childPath := func(id string) string {
		return filepath.Join(brain, id, ".system_generated", "logs", "transcript.jsonl")
	}
	write := func(path string, lines ...string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Turn 1: failed invoke_subagent(A) followed by succeeding invoke_subagent(B),
	// with a SYSTEM_MESSAGE arriving between tool results.
	// Turn 2: canceled invoke_subagent(X) with no result step before next USER_INPUT.
	// Turn 3: read_file then invoke_subagent(C) whose Created JSON has nested braces
	// and a '}' inside a string value.
	write(parentPath,
		`{"step_index":0,"type":"PLANNER_RESPONSE","tool_calls":[{"name":"invoke_subagent","args":{"Prompt":"prompt A","Role":"Role A","TypeName":"research"}},{"name":"invoke_subagent","args":{"Prompt":"prompt B","Role":"Role B","TypeName":"self"}}]}`,
		`{"step_index":1,"type":"GENERIC","status":"ERROR","content":"Error: unknown subagent type"}`,
		`{"step_index":2,"type":"SYSTEM_MESSAGE","content":"[Message] timestamp=2026-12-10T11:12:30Z sender=00000000-0000-4000-8000-000000000000 content=noise"}`,
		`{"step_index":3,"type":"GENERIC","content":"Created the following subagent:\n{\"conversationId\": \"`+childB+`\"}"}`,
		`{"step_index":4,"type":"PLANNER_RESPONSE","tool_calls":[{"name":"invoke_subagent","args":{"Prompt":"prompt X","Role":"Role X","TypeName":"research"}}]}`,
		`{"step_index":5,"type":"USER_INPUT","content":"try again"}`,
		`{"step_index":6,"type":"PLANNER_RESPONSE","tool_calls":[{"name":"read_file","args":{"Path":"/a.go"}},{"name":"invoke_subagent","args":{"Prompt":"prompt C","Role":"Role C","TypeName":"self"}}]}`,
		`{"step_index":7,"type":"VIEW_FILE","content":"package a"}`,
		`{"step_index":8,"type":"GENERIC","content":"Created the following subagent:\n{\"meta\":{\"note\":\"a}b\"},\"conversationId\":\"`+childC+`\"}\ntrailing"}`,
	)
	write(childPath(childB),
		`{"step_index":0,"type":"SYSTEM_MESSAGE","content":"[Message] timestamp=2026-12-10T11:12:31Z sender=`+parentID+` content=prompt B"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","content":"done B"}`,
	)
	write(childPath(childC),
		`{"step_index":0,"type":"SYSTEM_MESSAGE","content":"[Message] timestamp=2026-12-10T11:12:35Z sender=`+parentID+` content=prompt C"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","content":"done C"}`,
	)

	var a agy.Agy
	ids, err := a.SubagentIDs(parentPath)
	if err != nil || !slices.Equal(ids, []string{childB, childC}) {
		t.Fatalf("SubagentIDs = %v, %v; want [%s %s]", ids, err, childB, childC)
	}
	subB, err := a.ReadSubagent(parentPath, childB)
	if err != nil {
		t.Fatalf("ReadSubagent(B): %v", err)
	}
	if subB.Type != "self" || subB.Description != "Role B" || subB.Prompt != "prompt B" {
		t.Errorf("subB = %+v, want Type=self Description='Role B' Prompt='prompt B'", subB)
	}
	subC, err := a.ReadSubagent(parentPath, childC)
	if err != nil {
		t.Fatalf("ReadSubagent(C): %v", err)
	}
	if subC.Type != "self" || subC.Description != "Role C" || subC.Prompt != "prompt C" {
		t.Errorf("subC = %+v, want Type=self Description='Role C' Prompt='prompt C'", subC)
	}
}

func TestNestedSubagents(t *testing.T) {
	t.Parallel()
	const (
		rootID     = "11111111-3333-4333-8444-000000000001"
		child      = "aaaaaaaa-3333-4333-8444-000000000002"
		grandchild = "bbbbbbbb-3333-4333-8444-000000000003"
	)
	brain := t.TempDir()
	write := func(id, name string, lines ...string) string {
		t.Helper()
		path := filepath.Join(brain, id, ".system_generated", "logs", name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	invoke := func(role string) string {
		return `{"step_index":1,"type":"PLANNER_RESPONSE","tool_calls":[{"name":"invoke_subagent","args":{"Prompt":"task","Role":"` + role + `","TypeName":"research"}}]}`
	}
	created := func(id string) string {
		return `{"step_index":2,"type":"GENERIC","content":"Created the following subagent:\n{\"conversationId\": \"` + id + `\"}"}`
	}
	message := func(sender, text string) string {
		return `{"step_index":0,"type":"SYSTEM_MESSAGE","content":"[Message] timestamp=2026-12-10T11:12:38Z sender=` + sender + ` content=` + text + `"}`
	}
	const done = `{"step_index":9,"type":"PLANNER_RESPONSE","model":"gemini-3.5-flash-lite","input_tokens":70,"output_tokens":7,"content":"done"}`

	// The hooks name transcript_full.jsonl, the scans transcript.jsonl.
	rootLines := []string{`{"step_index":0,"type":"USER_INPUT","content":"go"}`, invoke("Child"), created(child)}
	root := write(rootID, "transcript.jsonl", rootLines...)
	rootFull := write(rootID, "transcript_full.jsonl", rootLines...)
	// The grandchild's transcript names the child and the root as its own
	// subagents: the walk must still end, with each listed once.
	write(child, "transcript.jsonl", message(rootID, "task"), invoke("Grandchild"), created(grandchild), message(grandchild, "deep answer"), done)
	write(grandchild, "transcript.jsonl", message(child, "task"), created(child), created(rootID), done)

	var a agy.Agy
	for _, transcript := range []string{root, rootFull} {
		ids, err := a.SubagentIDs(transcript)
		if err != nil || !slices.Equal(ids, []string{child, grandchild}) {
			t.Fatalf("SubagentIDs = %v, %v; want [%s %s]", ids, err, child, grandchild)
		}
		sub, err := a.ReadSubagent(transcript, child)
		if err != nil || sub.Depth != 1 || sub.Description != "Child" {
			t.Errorf("ReadSubagent(child) = %+v, %v; want depth 1, role Child", sub, err)
		}
		sub, err = a.ReadSubagent(transcript, grandchild)
		if err != nil || sub.Depth != 2 || sub.Description != "Grandchild" || sub.Result != "deep answer" {
			t.Errorf("ReadSubagent(grandchild) = %+v, %v; want depth 2, role Grandchild, result from the child", sub, err)
		}
		if sub.Tokens == nil || sub.Tokens.Input != 70 || sub.Tokens.Output != 7 {
			t.Errorf("grandchild tokens = %+v, want Input=70 Output=7", sub.Tokens)
		}
	}
}

func TestReadSubagentDedupAfterRewind(t *testing.T) {
	t.Parallel()
	const (
		parentID = "11111111-4444-4333-8444-000000000001"
		childID  = "aaaaaaaa-4444-4333-8444-000000000002"
	)
	brain := t.TempDir()
	parentPath := filepath.Join(brain, parentID, ".system_generated", "logs", "transcript.jsonl")
	childPath := filepath.Join(brain, childID, ".system_generated", "logs", "transcript.jsonl")
	for _, p := range []string{parentPath, childPath} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(parentPath, []byte(`{"step_index":0,"type":"GENERIC","content":"Created the following subagent:\n{\"conversationId\": \"`+childID+`\"}"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dup := `{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-12-16T11:00:15Z","model":"gemini-3.5-flash-lite","input_tokens":1000,"cache_read_tokens":200,"output_tokens":10,"tool_calls":[{"name":"read_file","args":{"Path":"/a"}}]}`
	childLines := []string{
		`{"step_index":0,"type":"SYSTEM_MESSAGE","created_at":"2026-12-16T11:00:10Z","content":"[Message] timestamp=2026-12-16T11:00:10Z sender=` + parentID + ` content=check"}`,
		dup,
		dup,
		// Same step_index with a newer created_at (reused after rewind) counts.
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-12-16T11:05:15Z","model":"gemini-3.5-flash-lite","input_tokens":500,"cache_read_tokens":300,"output_tokens":20,"content":"done"}`,
	}
	if err := os.WriteFile(childPath, []byte(strings.Join(childLines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	sub, err := agy.Agy{}.ReadSubagent(parentPath, childID)
	if err != nil {
		t.Fatalf("ReadSubagent: %v", err)
	}
	if sub.Tokens == nil || sub.Tokens.Input != 1500 || sub.Tokens.CacheRead != 500 || sub.Tokens.Output != 30 {
		t.Errorf("sub.Tokens = %+v, want Input=1500 CacheRead=500 Output=30", sub.Tokens)
	}
}
