package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/proc"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/proc/proctest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// fakeProcs points proc.Root at a process table of its own for one test
// (proctest.Table).
func fakeProcs(t *testing.T, procs map[int][]string) {
	t.Helper()
	old := proc.Root
	proc.Root = proctest.Table(t, procs)
	t.Cleanup(func() { proc.Root = old })
}

// A keep's or move's process lives while it runs under the start time the
// record holds, and a zombie has ended.
func TestRecordProcessLives(t *testing.T) {
	fakeProcs(t, map[int][]string{
		7: {"1", "S", "node", "node"},
		8: {"1", "Z", "node", "node"},
	})
	proctest.SetStarts(t, proc.Root, 1700000000, map[int]int64{7: 250, 8: 260})
	k := keep{Pid: 7, Start: "250"}
	m := move{Pid: 7, Start: "250"}
	if !k.processLives() || !m.processLives() {
		t.Errorf("a live process: keep %v, move %v, want both true", k.processLives(), m.processLives())
	}
	k.Pid, m.Pid = 8, 8
	k.Start, m.Start = "260", "260"
	if k.processLives() || m.processLives() {
		t.Errorf("a zombie: keep %v, move %v, want both false", k.processLives(), m.processLives())
	}
}

func TestRenamedRecordsFreeNameInBox(t *testing.T) {
	st := &store.Store{Dir: t.TempDir()}
	if err := st.SaveBox(store.BoxMeta{Box: "agent-55.scope", WindowID: "@1", Window: "proj-a", Server: proctest.Server}); err != nil {
		t.Fatal(err)
	}
	// Window @1, with two agents, was renamed to the name window @2 has.
	env := &Env{
		Tmux: proctest.Tmux{ListPanesOut: strings.Join([]string{
			"@1\x1fproj-b\x1f%1\x1fproj-a\x1f0\x1fproj-a\x1f1",
			"@1\x1fproj-b\x1f%2\x1fproj-a-2\x1f0\x1fproj-a-2\x1f",
			"@2\x1fproj-b\x1f%3\x1fproj-b\x1f0\x1fproj-b\x1f1",
		}, "\n"), Server: proctest.Server},
		Store: st,
	}
	if err := env.Renamed(context.Background(), "@1"); err != nil {
		t.Fatal(err)
	}
	m, ok, err := st.LoadBox("agent-55.scope")
	if err != nil || !ok {
		t.Fatalf("LoadBox = (%+v, %v, %v)", m, ok, err)
	}
	if m.Window != "proj-b-2" {
		t.Errorf("BoxMeta.Window = %q, want proj-b-2", m.Window)
	}
}
