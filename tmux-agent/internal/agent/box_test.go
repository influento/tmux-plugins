package agent

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

type boxTestAgent struct{ name string }

func (a boxTestAgent) Name() string    { return a.name }
func (a boxTestAgent) Command() string { return a.name }

type fakeBoxTmux struct {
	listPanesOut string
	displayOut   string
}

func (f fakeBoxTmux) Run(ctx context.Context, args ...string) (string, error) { return "", nil }
func (f fakeBoxTmux) Option(ctx context.Context, scope, target, name string) (string, bool, error) {
	return "", false, nil
}
func (f fakeBoxTmux) LoadBuffer(ctx context.Context, name string, data []byte) error { return nil }
func (f fakeBoxTmux) Output(ctx context.Context, args ...string) (string, error) {
	if len(args) > 0 && args[0] == "list-panes" {
		return f.listPanesOut, nil
	}
	if len(args) > 0 && args[0] == "display-message" {
		return f.displayOut, nil
	}
	return "", nil
}

func TestBoxProcessesFiltering(t *testing.T) {
	fakeProcs(t, map[int][]string{
		100: {"1", "S", "tmux-agent", "claude", "run", "claude"},
		101: {"100", "S", "claude", "claude", "--name", "proj-a"},
		102: {"100", "S", "tmux-agent", "/usr/local/bin/tmux-agent", "notify", "%1", "done"},
		103: {"102", "S", "notify-send", "notify-send", "proj-a", "done"},
		104: {"1", "S", "node", "/usr/bin/node", "server.js"},
		105: {"104", "S", "esbuild", "/usr/bin/esbuild", "--watch"},
		106: {"101", "Z", "sh", "sh"},
	})
	slice := t.TempDir()
	boxDir := filepath.Join(slice, "agent-100.scope")
	if err := os.MkdirAll(boxDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(boxDir, "cgroup.procs"), []byte("100\n101\n102\n103\n104\n105\n106\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	reg := NewRegistry(boxTestAgent{name: "claude"})
	env := &Env{Registry: reg, BoxSlice: slice}

	procs, err := env.BoxProcesses("agent-100.scope")
	if err != nil {
		t.Fatal(err)
	}
	if len(procs) != 2 {
		t.Fatalf("got %d procs (%+v), want 2", len(procs), procs)
	}
	if procs[0].PID != 104 || procs[0].Command != "node server.js" {
		t.Errorf("procs[0] = %+v, want pid 104 'node server.js'", procs[0])
	}
	if procs[1].PID != 105 || procs[1].Command != "esbuild --watch" {
		t.Errorf("procs[1] = %+v, want pid 105 'esbuild --watch'", procs[1])
	}

	mains := MainCommands(procs, 3)
	if !slices.Equal(mains, []string{"node"}) {
		t.Errorf("MainCommands = %v, want [node]", mains)
	}
}

func TestBoxListAndMetadata(t *testing.T) {
	fakeProcs(t, map[int][]string{
		100: {"1", "S", "tmux-agent", "claude", "run", "claude"},
		101: {"100", "S", "claude", "claude"},
		104: {"1", "S", "node", "/usr/bin/node", "dev.js"},
		200: {"1", "S", "adb", "adb", "fork-server"},
	})
	slice := t.TempDir()
	for name, pids := range map[string]string{
		"agent-100.scope": "100\n101\n104\n",
		"agent-200.scope": "200\n",
		"agent-300.scope": "", // detached and empty: omitted
	} {
		d := filepath.Join(slice, name)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "cgroup.procs"), []byte(pids), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	st := &store.Store{Dir: t.TempDir()}
	if err := st.SaveBox(store.BoxMeta{
		Box: "agent-200.scope", Agent: "claude", SessionID: "sess-old",
		Window: "proj-b", WindowID: "@9", Session: "main", Cwd: "/work/proj-b", Started: 1700000000,
	}); err != nil {
		t.Fatal(err)
	}
	// Stale metadata for a gone box should be pruned by ListBoxes.
	if err := st.SaveBox(store.BoxMeta{Box: "agent-999.scope", Window: "gone"}); err != nil {
		t.Fatal(err)
	}

	tmux := fakeBoxTmux{
		listPanesOut: strings.Join([]string{"%1", "agent-100.scope", "claude", "sess-live", "proj-a", "@1", "main", "/work/proj-a"}, "\x1f") + "\n",
	}
	env := &Env{
		Tmux:     tmux,
		Store:    st,
		Registry: NewRegistry(boxTestAgent{name: "claude"}),
		BoxSlice: slice,
		Now:      func() time.Time { return time.Unix(1700000500, 0) },
	}

	boxes, err := env.ListBoxes(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(boxes) != 2 {
		t.Fatalf("got %d boxes (%+v), want 2", len(boxes), boxes)
	}
	if boxes[0].Box != "agent-100.scope" || boxes[0].Detached || boxes[0].Window != "proj-a" || len(boxes[0].Processes) != 1 {
		t.Errorf("live box = %+v", boxes[0])
	}
	if boxes[1].Box != "agent-200.scope" || !boxes[1].Detached || boxes[1].Window != "proj-b" || boxes[1].SessionID != "sess-old" || len(boxes[1].Processes) != 1 {
		t.Errorf("detached box = %+v", boxes[1])
	}
	if _, ok, _ := st.LoadBox("agent-999.scope"); ok {
		t.Error("stale box metadata was not pruned")
	}
}

func TestBoxGive(t *testing.T) {
	fakeProcs(t, map[int][]string{
		100: {"1", "S", "tmux-agent", "claude", "run", "claude"},
		101: {"100", "S", "claude", "claude"},
		104: {"1", "S", "node", "/usr/bin/node", "dev.js"},
		200: {"1", "S", "tmux-agent", "claude", "run", "claude"},
		201: {"200", "S", "claude", "claude"},
	})
	slice := t.TempDir()
	for name, pids := range map[string]string{
		"agent-100.scope": "100\n101\n104\n",
		"agent-200.scope": "200\n201\n",
	} {
		d := filepath.Join(slice, name)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "cgroup.procs"), []byte(pids), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	env := &Env{
		Registry: NewRegistry(boxTestAgent{name: "claude"}),
		BoxSlice: slice,
	}
	moved, err := env.GiveBox(context.Background(), "agent-100.scope", "agent-200.scope")
	if err != nil {
		t.Fatal(err)
	}
	if len(moved) != 1 || moved[0].PID != 104 {
		t.Fatalf("moved = %+v, want [pid 104]", moved)
	}
	b, err := os.ReadFile(filepath.Join(slice, "agent-200.scope", "cgroup.procs"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(b)) != "104" {
		t.Errorf("dst cgroup.procs = %q, want %q", string(b), "104")
	}
}

func TestBoxRecordAndWindowRename(t *testing.T) {
	st := &store.Store{Dir: t.TempDir()}
	env := &Env{
		Tmux:  fakeBoxTmux{displayOut: "proj-a\x1f@1\x1fmain\x1f/tmp/tmux-1000/default:1234\x1frev-1"},
		Store: st,
		Now:   func() time.Time { return time.Unix(1700000000, 0) },
	}
	env.recordBox(context.Background(), "agent-55.scope", "claude", "sess-1", "%1", "/work/proj-a")
	m, ok, err := st.LoadBox("agent-55.scope")
	if err != nil || !ok {
		t.Fatalf("LoadBox = (%+v, %v, %v)", m, ok, err)
	}
	if m.Window != "proj-a" || m.WindowID != "@1" || m.SessionID != "sess-1" || m.Cwd != "/work/proj-a" || m.Server != "/tmp/tmux-1000/default:1234" || m.ReviveID != "rev-1" {
		t.Errorf("BoxMeta = %+v", m)
	}
	env.updateBoxWindow("@1", "proj-a-renamed")
	m, _, _ = st.LoadBox("agent-55.scope")
	if m.Window != "proj-a-renamed" {
		t.Errorf("BoxMeta.Window after rename = %q, want proj-a-renamed", m.Window)
	}
}

func TestBoxOtherServerNotDetached(t *testing.T) {
	fakeProcs(t, map[int][]string{
		100: {"1", "S", "tmux-agent", "claude", "run", "claude"},
		101: {"100", "S", "claude", "claude"},
		104: {"101", "S", "node", "/usr/bin/node", "dev.js"},
	})
	slice := t.TempDir()
	d := filepath.Join(slice, "agent-100.scope")
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, "cgroup.procs"), []byte("100\n101\n104\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Current tmux server has no pane for agent-100.scope, but its launcher is
	// still alive (on another tmux server): must not show as detached or be killed.
	env := &Env{
		Tmux:     fakeBoxTmux{},
		Registry: NewRegistry(boxTestAgent{name: "claude"}),
		BoxSlice: slice,
	}
	boxes, err := env.ListBoxes(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(boxes) != 0 {
		t.Errorf("ListBoxes returned %+v, want none (live launcher on another server)", boxes)
	}
	if err := env.KillBox(context.Background(), "agent-100.scope"); err == nil {
		t.Error("KillBox succeeded on a box with a live launcher, want error")
	}
}
