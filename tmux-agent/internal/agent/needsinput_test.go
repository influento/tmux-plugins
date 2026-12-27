package agent_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/claude"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
)

// A permission request flags the pane needs-you. The flag wakes a
// `prompt --wait` on the pane, which reads the agent's own state at once to
// tell a question to the user from a notice: the state is needs-you by the
// time the flag is.
func TestNeedsInputStateBeforeFlag(t *testing.T) {
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	ctx := context.Background()
	pane := s.MustTmux(t, "new-window", "-d", "-n", "proj-a", "-P", "-F", "#{pane_id}", "exec bash -c 'exec -a claude sleep 600'")
	tmuxtest.WaitFor(t, 5*time.Second, "the pane to run claude", func() bool {
		return s.Display(t, pane, "#{pane_current_command}") == "claude"
	})
	// tmux runs an after- hook right after its command, before the next
	// command: @state_at_flag is the agent's state when the flag was set.
	s.MustTmux(t, "set-hook", "-p", "-t", pane, "after-set-option",
		`if -F "#{&&:#{==:#{hook_argument_0},@attention},#{==:#{@attention},`+string(attention.NeedsYou)+`}}" `+
			`"set -pF -t `+pane+` @state_at_flag '#{@agent_state}'"`)
	e := &agent.Env{
		Tmux: s.Client, Core: &attention.Core{Tmux: s.Client}, Registry: agent.NewRegistry(claude.Claude{}), Pane: pane,
		Nested:     func([]string, int) bool { return false },
		OtherHooks: func([]string, int) bool { return false },
		AgentArgs:  func([]string, int) ([]string, bool) { return nil, false },
	}
	apply := func(payload map[string]any) {
		t.Helper()
		b, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		ev, ok, err := claude.Claude{}.ReadHook(ctx, b, nil)
		if err != nil || !ok {
			t.Fatalf("ReadHook = %v, %v", ok, err)
		}
		if err := e.Apply(ctx, claude.Claude{}, ev); err != nil {
			t.Fatal(err)
		}
	}
	apply(map[string]any{"hook_event_name": "UserPromptSubmit", "session_id": asksSession, "prompt": "ask"})
	apply(map[string]any{
		"hook_event_name": "PermissionRequest", "session_id": asksSession,
		"tool_name": "Bash", "tool_input": map[string]any{"command": "ls"},
	})
	if st := s.Display(t, pane, "#{@attention}"); st != string(attention.NeedsYou) {
		t.Fatalf("flag = %q, want needs-you", st)
	}
	if got := s.Display(t, pane, "#{@state_at_flag}"); got != string(attention.NeedsYou) {
		t.Errorf("the agent's state when the flag was set = %q, want needs-you", got)
	}
}
