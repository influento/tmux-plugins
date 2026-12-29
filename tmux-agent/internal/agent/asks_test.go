package agent_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/agy"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/claude"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
)

const asksSession = "00000000-0000-4000-8000-0000000000a1"

// A turn whose last message ends with a Needs you section, or whose last
// command shows the user an item's summary, leaves the pane needs-you.
func TestTurnEndNeedsYou(t *testing.T) {
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	ctx := context.Background()
	var mu sync.Mutex
	var notified []string // the panes a needs-you was sent for
	core := &attention.Core{Tmux: s.Client}
	core.Notify = func(pane string, st attention.State) {
		// The notifier spawnNotify starts, minus its wait and the click.
		title, body, ok, err := core.Notification(ctx, pane, st)
		if err != nil || !ok {
			return
		}
		if err := s.Cmd(t, "notify-send", "-a", "tmux", title, body).Run(); err != nil {
			t.Errorf("notify-send: %v", err)
		}
		mu.Lock()
		notified = append(notified, pane)
		mu.Unlock()
	}
	dir := t.TempDir()

	// turnOf ends a turn of agent a in a new window named proj-a, with lines
	// as its transcript and stop as its Stop hook's payload for it, and
	// returns the pane's flag and reason.
	turnOf := func(t *testing.T, a interface {
		spec.Agent
		spec.HookReader
	}, stop func(transcript string) map[string]any, lines ...string,
	) (string, attention.State, string) {
		t.Helper()
		pane := s.MustTmux(t, "new-window", "-d", "-n", "proj-a", "-P", "-F", "#{pane_id}", "exec bash -c 'exec -a "+a.Command()+" sleep 600'")
		t.Cleanup(func() { _, _ = s.Tmux("kill-pane", "-t", pane) })
		tmuxtest.WaitFor(t, 5*time.Second, "the pane to run "+a.Command(), func() bool {
			return s.Display(t, pane, "#{pane_current_command}") == a.Command()
		})
		transcript := filepath.Join(dir, strings.ReplaceAll(t.Name(), "/", "-")+".jsonl")
		if err := os.WriteFile(transcript, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		e := &agent.Env{
			Tmux: s.Client, Core: core, Registry: agent.NewRegistry(a), Pane: pane,
			Nested:     func([]string, int) bool { return false },
			OtherHooks: func([]string, int) bool { return false },
			AgentArgs:  func([]string, int) ([]string, bool) { return nil, false },
		}
		payload, err := json.Marshal(stop(transcript))
		if err != nil {
			t.Fatal(err)
		}
		ev, ok, err := a.ReadHook(ctx, payload, nil)
		if err != nil || !ok {
			t.Fatalf("ReadHook = %v, %v", ok, err)
		}
		if err := e.Apply(ctx, a, ev); err != nil {
			t.Fatal(err)
		}
		st, reason, err := core.FlagOf(ctx, pane)
		if err != nil {
			t.Fatal(err)
		}
		return pane, st, reason
	}
	// turn ends a turn of Claude Code with message as its last message.
	turn := func(t *testing.T, message string, lines ...string) (string, attention.State, string) {
		t.Helper()
		return turnOf(t, claude.Claude{}, func(transcript string) map[string]any {
			return map[string]any{
				"hook_event_name": "Stop", "session_id": asksSession, "transcript_path": transcript,
				"last_assistant_message": message,
			}
		}, lines...)
	}
	want := func(t *testing.T, gotState attention.State, gotReason string, state attention.State, reason string) {
		t.Helper()
		if gotState != state || (reason != "" && gotReason != reason) {
			t.Errorf("flag = %s %q, want %s %q", gotState, gotReason, state, reason)
		}
	}
	const answer = "The entry is written.\n\n"
	const asks = "## 🔴 Needs you\n\n1. **Approve** the entry\n2. **Merge?**\n"

	t.Run("marker", func(t *testing.T) {
		_, st, reason := turn(t, answer+asks)
		want(t, st, reason, attention.NeedsYou, "2 asks: Approve the entry")
		status, err := s.Tmux("show-options", "-gv", "@attention_status")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(status, attention.NeedsYou.Glyph()+" 1 ") || strings.Contains(status, attention.Done.Glyph()+" ") {
			t.Errorf("status = %q, want one needs-you and no done", status)
		}
	})
	t.Run("shapes", func(t *testing.T) {
		for _, heading := range []string{"## Needs you", "### 🔴 Needs you:", "# Needs you"} {
			_, st, reason := turn(t, answer+heading+"\n\n- Pick a name for the flag\n")
			want(t, st, reason, attention.NeedsYou, "1 ask: Pick a name for the flag")
		}
	})
	t.Run("info only", func(t *testing.T) {
		_, st, reason := turn(t, answer+"## 🔵 Info\n\n- After your next unlock, tell me and I check the log.\n")
		if st != attention.Done || reason != "turn ended" {
			t.Errorf("flag %s %q, want done, turn ended", st, reason)
		}
	})
	t.Run("info before the asks", func(t *testing.T) {
		_, st, reason := turn(t, answer+"## 🔵 Info\n\n- The log is kept for a week.\n\n"+asks)
		if st != attention.NeedsYou || reason != "2 asks: Approve the entry" {
			t.Errorf("flag %s %q, want needs-you, 2 asks: Approve the entry", st, reason)
		}
	})
	t.Run("no_points", func(t *testing.T) {
		_, st, reason := turn(t, answer+"## 🔴 Needs you\n\nPick a colour for the label\n")
		want(t, st, reason, attention.NeedsYou, "Pick a colour for the label")
	})
	t.Run("empty", func(t *testing.T) {
		_, st, reason := turn(t, answer+"## 🔴 Needs you\n\n")
		want(t, st, reason, attention.Done, "")
	})
	t.Run("not_last", func(t *testing.T) {
		_, st, reason := turn(t, answer+asks+"\n## Notes\n\nNothing else.\n")
		want(t, st, reason, attention.Done, "")
	})
	t.Run("after_done", func(t *testing.T) {
		_, st, reason := turn(t, answer+"## ✅ Done\n\n- The entry is in.\n\n"+asks)
		want(t, st, reason, attention.NeedsYou, "2 asks: Approve the entry")
	})
	t.Run("bold_only", func(t *testing.T) {
		_, st, reason := turn(t, answer+"**Needs you**\n\n1. Approve the entry\n")
		want(t, st, reason, attention.Done, "")
	})
	t.Run("fence", func(t *testing.T) {
		_, st, reason := turn(t, answer+"```markdown\n"+asks+"```\n")
		want(t, st, reason, attention.Done, "")
	})
	t.Run("notify", func(t *testing.T) {
		pane, st, _ := turn(t, answer+asks)
		want(t, st, "", attention.NeedsYou, "")
		mu.Lock()
		sent := strings.Join(notified, " ")
		mu.Unlock()
		if !strings.Contains(" "+sent+" ", " "+pane+" ") {
			t.Fatalf("no notification for %s (sent for %q)", pane, sent)
		}
		var found bool
		for _, c := range s.Calls("notify-send") {
			n := len(c.Args)
			if n >= 2 && c.Args[n-2] == "proj-a needs you" && c.Args[n-1] == "2 asks: Approve the entry" {
				found = true
			}
		}
		if !found {
			t.Errorf("notify-send got %v, want the title %q and the body %q", s.Calls("notify-send"), "proj-a needs you", "2 asks: Approve the entry")
		}
	})
	t.Run("workbench_summary", func(t *testing.T) {
		_, st, reason := turn(t, "The item is done.", bashTurn(`workbench summary w-x "s"`)...)
		want(t, st, reason, attention.NeedsYou, "item summary waits for you")
	})
	t.Run("agy_workbench_summary", func(t *testing.T) {
		// transcript_full.jsonl, the transcript agy's hooks name, writes
		// tool args as JSON values of their own types.
		_, st, reason := turnOf(t, agy.Agy{}, func(transcript string) map[string]any {
			return map[string]any{
				"hookEventName": "Stop", "conversationId": asksSession, "transcriptPath": transcript,
				"terminationReason": "NO_TOOL_CALL", "fullyIdle": true,
			}
		},
			`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-10T10:00:00Z","content":"<USER_REQUEST>\nfinish the item\n</USER_REQUEST>"}`,
			`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-10T10:00:01Z","model":"gemini-4-neon-medium","input_tokens":100,"output_tokens":10,"tool_calls":[{"name":"run_command","args":{"CommandLine":"workbench summary w-x \"s\"","Cwd":"/work/proj-a","IsDaemon":false,"WaitMsBeforeAsync":500,"toolSummary":"Show the summary"}}]}`,
			`{"step_index":2,"source":"SYSTEM","type":"RUN_COMMAND","status":"DONE","created_at":"2026-12-10T10:00:02Z","content":"ok"}`,
			`{"step_index":3,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-10T10:00:03Z","model":"gemini-4-neon-medium","input_tokens":120,"output_tokens":10,"content":"The item is done."}`,
		)
		want(t, st, reason, attention.NeedsYou, "item summary waits for you")
	})
	t.Run("other_command", func(t *testing.T) {
		_, st, reason := turn(t, "The item is written.", bashTurn(`workbench new "t"`)...)
		want(t, st, reason, attention.Done, "")
	})
	t.Run("prose_question", func(t *testing.T) {
		_, st, reason := turn(t, "I wrote the rules and their checks.\n\nDo you approve these rules and checks?")
		want(t, st, reason, attention.NeedsYou, "Do you approve these rules and checks?")
	})
	t.Run("prose_question_in_a_list", func(t *testing.T) {
		_, st, reason := turn(t, "Two things are left:\n\n1. The docs are written.\n2. **Merge?**\n")
		want(t, st, reason, attention.NeedsYou, "Merge?")
	})
	t.Run("question_earlier", func(t *testing.T) {
		_, st, reason := turn(t, "Do you want the long form?\n\nI wrote the short one.")
		want(t, st, reason, attention.Done, "")
	})
	t.Run("question_in_fence", func(t *testing.T) {
		_, st, reason := turn(t, "The prompt now reads:\n\n```\nOverwrite the file?\n```\n")
		want(t, st, reason, attention.Done, "")
	})
	t.Run("section_before_question", func(t *testing.T) {
		_, st, reason := turn(t, answer+"## 🔴 Needs you\n\n1. **Approve** the entry\n2. Merge?\n")
		want(t, st, reason, attention.NeedsYou, "2 asks: Approve the entry")
	})
	t.Run("blocked_before_question", func(t *testing.T) {
		_, st, reason := turn(t, "Shall I stop the process?", blockedBashTurn(`kill -TERM 1234`)...)
		want(t, st, reason, attention.NeedsYou, "blocked: Bash(kill -TERM 1234)")
	})
	t.Run("summary_before_question", func(t *testing.T) {
		_, st, reason := turn(t, "The item is done. Merge?", bashTurn(`workbench summary w-x "s"`)...)
		want(t, st, reason, attention.NeedsYou, "item summary waits for you")
	})
	t.Run("automode_blocked", func(t *testing.T) {
		lines := blockedBashTurn(`kill -TERM 1234`)
		_, st, reason := turn(t, "What's left is to stop the process.", lines...)
		want(t, st, reason, attention.NeedsYou, "blocked: Bash(kill -TERM 1234)")
	})
}

// blockedBashTurn is a transcript of one turn whose last Bash call was
// blocked by Claude Code's auto mode and waits on the user to allow it.
func blockedBashTurn(command string) []string {
	line := func(v map[string]any) string {
		b, err := json.Marshal(v)
		if err != nil {
			panic(err)
		}
		return string(b)
	}
	at := "2026-12-02T20:00:00.000Z"
	return []string{
		line(map[string]any{
			"type": "user", "sessionId": asksSession, "timestamp": at,
			"message": map[string]any{"role": "user", "content": "stop the process"},
		}),
		line(map[string]any{
			"type": "assistant", "sessionId": asksSession, "timestamp": at,
			"message": map[string]any{"id": "msg_1", "role": "assistant", "stop_reason": "tool_use", "content": []any{
				map[string]any{"type": "tool_use", "id": "toolu_1", "name": "Bash", "input": map[string]any{"command": command}},
			}},
		}),
		line(map[string]any{
			"type": "user", "sessionId": asksSession, "timestamp": at,
			"toolDenialKind": "automode-blocked", "toolDenialAskedLater": true,
			"message": map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "tool_result", "tool_use_id": "toolu_1", "is_error": true, "content": "denied"},
			}},
		}),
		line(map[string]any{
			"type": "assistant", "sessionId": asksSession, "timestamp": at,
			"message": map[string]any{"id": "msg_2", "role": "assistant", "stop_reason": "end_turn", "content": []any{
				map[string]any{"type": "text", "text": "What's left is to stop the process."},
			}},
		}),
	}
}

// bashTurn is a transcript of one turn: a prompt, a Bash call of command,
// its result, and the answer.
func bashTurn(command string) []string {
	line := func(v map[string]any) string {
		b, err := json.Marshal(v)
		if err != nil {
			panic(err)
		}
		return string(b)
	}
	at := "2026-12-02T20:00:00.000Z"
	return []string{
		line(map[string]any{
			"type": "user", "sessionId": asksSession, "timestamp": at,
			"message": map[string]any{"role": "user", "content": "finish the item"},
		}),
		line(map[string]any{
			"type": "assistant", "sessionId": asksSession, "timestamp": at,
			"message": map[string]any{"id": "msg_1", "role": "assistant", "stop_reason": "tool_use", "content": []any{
				map[string]any{"type": "tool_use", "id": "toolu_1", "name": "Bash", "input": map[string]any{"command": command}},
			}},
		}),
		line(map[string]any{
			"type": "user", "sessionId": asksSession, "timestamp": at,
			"message": map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "tool_result", "tool_use_id": "toolu_1", "content": "ok"},
			}},
		}),
		line(map[string]any{
			"type": "assistant", "sessionId": asksSession, "timestamp": at,
			"message": map[string]any{"id": "msg_2", "role": "assistant", "stop_reason": "end_turn", "content": []any{
				map[string]any{"type": "text", "text": "The item is done."},
			}},
		}),
	}
}

// Only the marker that opened a code fence, as long or longer, closes it,
// and what a fence holds is neither a heading, nor a point, nor a question.
func TestReasonsSkipFences(t *testing.T) {
	for _, tt := range []struct {
		name, message, asks, question string
	}{
		{
			name:    "heading in a fence with the other marker inside",
			message: "```\n~~~\n## Needs you\n\n- Merge?\n```\n",
		},
		{
			name:    "heading after a closed fence",
			message: "~~~\n```\n~~~\n## Needs you\n\n- Pick a name\n",
			asks:    "1 ask: Pick a name",
		},
		{
			name:    "points in a fence of the section",
			message: "## Needs you\n\n- Pick a name\n\n```\n~~~\n- one\n## Info\n```\n\n- Pick a colour\n",
			asks:    "2 asks: Pick a name",
		},
		{
			name:     "question after a closed fence",
			message:  "```\n~~~\n```\nMerge it?\n",
			question: "Merge it?",
		},
		{
			name:    "question in an open fence",
			message: "```\n~~~\nMerge it?\n",
		},
		{
			name:    "heading in a fence with a shorter one inside",
			message: "````\n```\n## Needs you\n\n- Merge?\n```\n````\n",
		},
		{
			name:    "question in a tilde fence with a shorter one inside",
			message: "~~~~\n~~~\nMerge it?\n",
		},
		{
			name:    "heading after a fence closed by a longer marker",
			message: "```\n````\n## Needs you\n\n- Pick a name\n",
			asks:    "1 ask: Pick a name",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := agent.AsksReason(tt.message); got != tt.asks {
				t.Errorf("AsksReason = %q, want %q", got, tt.asks)
			}
			if tt.asks != "" {
				return // a message with asks is not read for a question
			}
			if got := agent.QuestionReason(tt.message); got != tt.question {
				t.Errorf("QuestionReason = %q, want %q", got, tt.question)
			}
		})
	}
}
