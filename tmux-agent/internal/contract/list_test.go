package contract

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
)

// listRow is a row of list --json, the fields these tests read.
type listRow struct {
	Pane       string `json:"pane"`
	State      string `json:"state"`
	AgentState string `json:"agent_state"`
	Asks       string `json:"asks"`
	Visible    bool   `json:"visible"`
}

// list is list --json's version and rows by pane.
func (e *env) list(t *testing.T) (int, map[string]listRow) {
	t.Helper()
	out, stderr, code := e.tmuxAgent(t, "list", "--json")
	var got struct {
		Version *int      `json:"version"`
		Panes   []listRow `json:"panes"`
	}
	if err := json.Unmarshal([]byte(out), &got); code != 0 || err != nil || got.Version == nil {
		t.Fatalf("list --json: exit %d, %v, %s\n%s", code, err, stderr, out)
	}
	rows := map[string]listRow{}
	for _, r := range got.Panes {
		rows[r.Pane] = r
	}
	return *got.Version, rows
}

// list --json is an object with the contract's version and a row per
// pane. A row is visible while it is the pane on screen of a focused
// client: not in a window the client does not show, nor once the client
// lost focus.
func TestListVisible(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.MustTmux(t, "set-option", "-g", "focus-events", "on")
	hidden := e.startChat(t, "agent-a", sessionA) // a window of its own, not the active one
	c := e.Attach(t, "proj-a", 120, 40)
	c.Focus(t)
	tmuxtest.WaitFor(t, 2*time.Second, "focus", func() bool {
		return strings.Contains(e.MustTmux(t, "list-clients", "-F", "#{client_flags}"), "focused")
	})
	version, rows := e.list(t)
	if version != 1 {
		t.Errorf("version = %d, want 1", version)
	}
	if !rows[e.pane].Visible || rows[hidden].Visible {
		t.Errorf("visible: shown pane %v, other window's pane %v; want true, false", rows[e.pane].Visible, rows[hidden].Visible)
	}
	c.Blur(t)
	tmuxtest.WaitFor(t, 2*time.Second, "blur", func() bool {
		return !strings.Contains(e.MustTmux(t, "list-clients", "-F", "#{client_flags}"), "focused")
	})
	if _, rows := e.list(t); rows[e.pane].Visible {
		t.Errorf("the shown pane of a client without focus is visible")
	}
}

// Each agent row tells the agent's own state and the turn's asks: a
// permission prompt, which send holds, has the agent wait on the user
// with no asks; a turn that ends with a Needs you section has asks; one
// that ends with a question leaves the agent done.
func TestListAgentState(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	perm := e.startChat(t, "agent-perm", sessionA)
	asks := e.startChat(t, "agent-asks", sessionB)
	question := e.startChat(t, "agent-q", sessionC)
	for name, text := range map[string]string{"agent-perm": "ask", "agent-asks": "asks Approve the entry", "agent-q": "question"} {
		if _, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", name, text); code != 0 {
			t.Fatalf("send %s: exit %d, %s", name, code, stderr)
		}
	}
	for _, pane := range []string{perm, asks, question} {
		tmuxtest.WaitFor(t, 10*time.Second, pane+" needs-you", func() bool { return e.paneOpt(t, pane, "@attention") == "needs-you" })
	}
	_, rows := e.list(t)
	for _, tc := range []struct {
		pane, name string
		want       listRow
	}{
		{perm, "a permission prompt", listRow{Pane: perm, State: "needs-you", AgentState: "needs-you"}},
		{asks, "a Needs you section", listRow{Pane: asks, State: "needs-you", AgentState: "needs-you", Asks: rows[asks].Asks}},
		{question, "a question", listRow{Pane: question, State: "needs-you", AgentState: "done", Asks: rows[question].Asks}},
	} {
		got := rows[tc.pane]
		got.Visible = false
		if got != tc.want {
			t.Errorf("%s: row %+v, want %+v", tc.name, got, tc.want)
		}
	}
	if !strings.Contains(rows[asks].Asks, "Approve the entry") {
		t.Errorf("a Needs you section: asks %q, want the section's point", rows[asks].Asks)
	}
}
