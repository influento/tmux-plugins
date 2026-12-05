package contract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// A hook sent from outside its pane counts no agent above it as its own:
// tests that send hooks to a private server run under the agent that runs
// them, a claude -p of a review inside an agent's session. The pane's
// session is the hook's, with a resume command and no role, working.
func TestHookOutsideItsPane(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	hooks := e.hooks(t, "inner.jsonl",
		hookEvent("SessionStart", sessionA, "source", "startup", "cwd", e.Home),
		hookEvent("UserPromptSubmit", sessionA, "prompt", "go"),
	)
	if err := os.WriteFile(filepath.Join(e.dir, "release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := e.Command(t, e.pane, "claude")
	cmd.Env = append(cmd.Env, "STUB_MODE=nested", "STUB_INNER_HOOK="+hooks, "STUB_INNER=claude -p inner --agent role-r")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("claude: %v: %s", err, out)
	}
	if got := e.file(t, "inner.rc"); got != "0" {
		t.Fatalf("the inner agent's exit code = %s, want 0", got)
	}
	e.wantOpt(t, "@agent_session", sessionA)
	e.wantOpt(t, "@revive_cmd", "tmux-agent revive claude "+sessionA)
	e.wantOpt(t, "@agent_role", "")
	e.wantOpt(t, "@agent_state", "working")
}

// A hook whose pane closed before it came notes what it can and fails at
// nothing: tmux 3.8 answers a read of a missing pane with empty fields.
func TestHookGonePane(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		event map[string]any
	}{
		{"end", hookEvent("SessionEnd", sessionA, "reason", "prompt_input_exit")},
		{"stop", hookEvent("Stop", sessionA)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			pane := e.MustTmux(t, "new-window", "-d", "-t", "proj-a:", "-n", "proj-b", "-P", "-F", "#{pane_id}")
			// hook sends ev; quiet: its hook prints nothing.
			hook := func(ev map[string]any, quiet bool) {
				t.Helper()
				payload, err := json.Marshal(ev)
				if err != nil {
					t.Fatal(err)
				}
				if out, errOut, code := e.tmuxAgentIn(t, pane, string(payload), "hook", "claude"); code != 0 || quiet && out != "" {
					t.Fatalf("hook %s: exit %d, stdout %q, stderr %q", ev["hook_event_name"], code, out, errOut)
				}
			}
			hook(hookEvent("SessionStart", sessionA, "source", "startup", "cwd", e.Home), false)
			log := filepath.Join(e.StateHome, "tmux-agent", "log")
			before, _ := os.ReadFile(log)
			e.MustTmux(t, "kill-pane", "-t", pane)

			hook(tc.event, true)

			if after, _ := os.ReadFile(log); len(after) > len(before) {
				t.Errorf("the log got:\n%s", after[len(before):])
			}
			if tc.name == "end" {
				if got := e.record(t, sessionA).End; got != "exited" {
					t.Errorf("the record's end = %q, want exited", got)
				}
			}
		})
	}
}
