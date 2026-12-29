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
