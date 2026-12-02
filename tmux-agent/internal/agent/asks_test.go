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
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/claude"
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

	// turn ends a turn of Claude Code in a new window named proj-a, with
	// message as its last message and lines as its transcript, and returns
	// the pane's flag and reason.
	turn := func(t *testing.T, message string, lines ...string) (string, attention.State, string) {
		t.Helper()
		pane := s.MustTmux(t, "new-window", "-d", "-n", "proj-a", "-P", "-F", "#{pane_id}", "exec bash -c 'exec -a claude sleep 600'")
		t.Cleanup(func() { _, _ = s.Tmux("kill-pane", "-t", pane) })
		tmuxtest.WaitFor(t, 5*time.Second, "the pane to run claude", func() bool {
			return s.Display(t, pane, "#{pane_current_command}") == "claude"
		})
		transcript := filepath.Join(dir, strings.ReplaceAll(t.Name(), "/", "-")+".jsonl")
		if err := os.WriteFile(transcript, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		e := &agent.Env{
			Tmux: s.Client, Core: core, Registry: agent.NewRegistry(claude.Claude{}), Pane: pane,
			Nested:     func([]string, int) bool { return false },
			OtherHooks: func([]string, int) bool { return false },
			AgentArgs:  func([]string, int) ([]string, bool) { return nil, false },
		}
		payload, err := json.Marshal(map[string]any{
			"hook_event_name": "Stop", "session_id": asksSession, "transcript_path": transcript,
			"last_assistant_message": message,
		})
		if err != nil {
			t.Fatal(err)
		}
		ev, ok, err := claude.Claude{}.ReadHook(payload)
		if err != nil || !ok {
			t.Fatalf("ReadHook = %v, %v", ok, err)
		}
		if err := e.Apply(ctx, claude.Claude{}, ev); err != nil {
			t.Fatal(err)
		}
		st, reason, err := core.FlagOf(ctx, pane)
		if err != nil {
			t.Fatal(err)
		}
		return pane, st, reason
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
	t.Run("other_command", func(t *testing.T) {
		_, st, reason := turn(t, "The item is written.", bashTurn(`workbench new "t"`)...)
		want(t, st, reason, attention.Done, "")
	})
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
