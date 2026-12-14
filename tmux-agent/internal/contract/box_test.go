package contract

import (
	"encoding/json"
	"slices"
	"strconv"
	"testing"
)

// The launcher asks systemd for a box of its own under agents.slice, with
// its own pid in it. The sandbox's busctl answers nothing: no box, and the
// agent runs as before, with no box on its pane.
func TestRunAsksForABox(t *testing.T) {
	t.Parallel()
	for _, agent := range agents {
		t.Run(agent, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.launch(t, "rc", "STUB_MODE=wait tmux-agent run "+agent)
			e.args(t, "agent") // the agent started
			run := e.run(t)
			e.wantOpt(t, "@agent", agent)
			e.wantOpt(t, "@agent_box", "")
			var asked bool
			for _, c := range e.Calls("busctl") {
				if slices.Contains(c.Args, "StartTransientUnit") &&
					slices.Contains(c.Args, "agent-"+strconv.Itoa(run)+".scope") &&
					slices.Contains(c.Args, "agents.slice") && slices.Contains(c.Args, strconv.Itoa(run)) {
					asked = true
				}
			}
			if !asked {
				t.Errorf("the launcher %d asked for no box: busctl calls %v", run, e.Calls("busctl"))
			}
			e.release(t)
			if rc := e.number(t, "rc"); rc != 0 {
				t.Errorf("exit code = %d, want 0: the agent runs as before without a box", rc)
			}
		})
	}
}

// list --json names each agent's box.
func TestListBox(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	pane := e.startChat(t, "proj-a", sessionA)
	e.MustTmux(t, "set-option", "-p", "-t", pane, "@agent_box", "agent-42.scope")
	out, stderr, code := e.tmuxAgent(t, "list", "--json")
	if code != 0 {
		t.Fatalf("list --json: exit %d, %s", code, stderr)
	}
	var rows []struct {
		Pane string `json:"pane"`
		Box  string `json:"box"`
	}
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatalf("list --json: %v\n%s", err, out)
	}
	for _, r := range rows {
		if r.Pane == pane {
			if r.Box != "agent-42.scope" {
				t.Errorf("proj-a's row has box %q, want agent-42.scope", r.Box)
			}
			return
		}
	}
	t.Errorf("no row of %s in\n%s", pane, out)
}
