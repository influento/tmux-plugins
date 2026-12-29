package contract

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/proc"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/cli"
	"github.com/influento/tmux-plugins/tmux-agent/internal/events"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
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
	var list struct {
		Panes []struct {
			Pane string `json:"pane"`
			Box  string `json:"box"`
		}
	}
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		t.Fatalf("list --json: %v\n%s", err, out)
	}
	for _, r := range list.Panes {
		if r.Pane == pane {
			if r.Box != "agent-42.scope" {
				t.Errorf("proj-a's row has box %q, want agent-42.scope", r.Box)
			}
			return
		}
	}
	t.Errorf("no row of %s in\n%s", pane, out)
}

// Ending a session whose box still holds a background process sends a desktop
// notification naming the window and command, logs a box.leftover event, does
// not kill the process, and does not block.
func TestEndWithLeftoverProcesses(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	pane := e.Display(t, "proj-a:0.0", "#{pane_id}")
	e.MustTmux(t, "rename-window", "-t", pane, "proj-leftover")

	bg := exec.CommandContext(t.Context(), "sleep", "60")
	if err := bg.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = bg.Process.Kill()
		_ = bg.Wait()
	})

	slice := t.TempDir()
	box := "agent-88888.scope"
	if err := os.MkdirAll(filepath.Join(slice, box), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(slice, box, "cgroup.procs"), []byte(strconv.Itoa(bg.Process.Pid)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	e.MustTmux(t, "set-option", "-p", "-t", pane, "@agent", "claude")
	e.MustTmux(t, "set-option", "-p", "-t", pane, "@agent_session", "sess-leftover")
	e.MustTmux(t, "set-option", "-p", "-t", pane, attention.OptBox, box)

	// Build an agent.Env targeting the private tmux server with BoxSlice
	// pointed at our temp slice, spawning tmux-agent box _notify in the
	// sandbox environment so notify-send hits the sandbox stub.
	stateDir := t.TempDir()
	evLog := events.Log{Dir: stateDir, Limit: events.Limit}
	client := &tmux.Client{Timeout: 2 * time.Second, Socket: e.Socket}
	reg := cli.Registry()
	core := &attention.Core{Tmux: client, Agents: reg.CommandNames()}
	doneNotify := make(chan struct{})
	env := &agent.Env{
		Tmux:     client,
		Core:     core,
		Registry: reg,
		Store:    &store.Store{Dir: stateDir},
		BoxSlice: slice,
		Emit:     evLog.Append,
		NotifyLeftover: func(window, boxName string, procs []proc.BoxProcess) {
			cmds := strings.Join(proc.MainCommands(procs, 4), ", ")
			go func() {
				defer close(doneNotify)
				_, _, _ = e.tmuxAgent(t, "box", "_notify", window, strconv.Itoa(len(procs)), cmds)
			}()
		},
	}

	start := time.Now()
	if err := env.SweepAgents(t.Context()); err != nil {
		t.Fatalf("SweepAgents: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("SweepAgents blocked for %v, want non-blocking", elapsed)
	}

	// Background process must still be alive (no kill).
	if err := syscall.Kill(bg.Process.Pid, 0); err != nil {
		t.Fatalf("background process %d was killed: %v", bg.Process.Pid, err)
	}

	select {
	case <-doneNotify:
	case <-time.After(3 * time.Second):
		t.Fatal("box _notify did not finish in time")
	}

	var notified bool
	for _, c := range e.Calls("notify-send") {
		joined := strings.Join(c.Args, " ")
		if strings.Contains(joined, "proj-leftover: 1 process left running") && strings.Contains(joined, "sleep") {
			notified = true
			break
		}
	}
	if !notified {
		t.Fatalf("notify-send not called with leftover notice; calls = %v", e.Calls("notify-send"))
	}

	// Event log must contain box.leftover.
	evBytes, err := os.ReadFile(filepath.Join(stateDir, events.File))
	if err != nil {
		t.Fatalf("read events.jsonl: %v", err)
	}
	if !strings.Contains(string(evBytes), `"event":"box.leftover"`) {
		t.Errorf("events.jsonl missing box.leftover:\n%s", string(evBytes))
	}
}
