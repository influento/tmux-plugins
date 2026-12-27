package agent

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

type boxTestAgent struct{ name string }

func (a boxTestAgent) Name() string    { return a.name }
func (a boxTestAgent) Command() string { return a.name }

// testServer is a tmux server as a box's record names it.
const testServer = "/tmp/tmux-1000/default:1234"

type fakeBoxTmux struct {
	listPanesOut string
	displayOut   string
	server       string // what "#{socket_path}:#{pid}" alone gives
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
		if args[len(args)-1] == "#{socket_path}:#{pid}" {
			return f.server, nil
		}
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

func TestBoxProcessesDeepTreeAndCycle(t *testing.T) {
	// Launcher (100) -> agent (101) -> 40-deep descendant chain (102..141),
	// plus a 2-node ppid cycle (200 <-> 201) outside the agent tree.
	procsMap := map[int][]string{
		100: {"1", "S", "tmux-agent", "claude", "run", "claude"},
		101: {"100", "S", "claude", "claude"},
		200: {"201", "S", "node", "/usr/bin/node", "a.js"},
		201: {"200", "S", "node", "/usr/bin/node", "b.js"},
	}
	pids := []int{100, 101}
	for pid := 102; pid <= 141; pid++ {
		procsMap[pid] = []string{strconv.Itoa(pid - 1), "S", "sh", "sh"}
		pids = append(pids, pid)
	}
	pids = append(pids, 200, 201)

	fakeProcs(t, procsMap)
	slice := t.TempDir()
	writeBox(t, slice, "agent-100.scope", pids...)

	env := &Env{
		Registry: NewRegistry(boxTestAgent{name: "claude"}),
		BoxSlice: slice,
	}
	got := boxPIDs(t, env, "agent-100.scope")
	if !slices.Equal(got, []int{200, 201}) {
		t.Errorf("BoxProcesses = %v, want [200 201] (deep agent descendants excluded, cycle terminates)", got)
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

	boxes, err := env.ListBoxes(context.Background(), false)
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

func TestBoxPruneKeepsBoxMadeMeanwhile(t *testing.T) {
	st := &store.Store{Dir: t.TempDir()}
	if err := st.SaveBox(store.BoxMeta{Box: "agent-999.scope", Window: "gone"}); err != nil {
		t.Fatal(err)
	}
	env := &Env{Store: st}
	names, err := env.pruneBoxes(func() ([]string, error) {
		// A launcher makes its box and records it right after the slice was read.
		return []string{"agent-100.scope"}, st.SaveBox(store.BoxMeta{Box: "agent-200.scope", Window: "proj-b"})
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(names, []string{"agent-100.scope"}) {
		t.Errorf("names = %v, want [agent-100.scope]", names)
	}
	if _, ok, err := st.LoadBox("agent-200.scope"); err != nil || !ok {
		t.Errorf("record of the box made meanwhile: ok = %v, err = %v, want it kept", ok, err)
	}
	if _, ok, _ := st.LoadBox("agent-999.scope"); ok {
		t.Error("stale box metadata was not pruned")
	}
}

func TestBoxKillRefusesWhenLauncherUnknown(t *testing.T) {
	slice := t.TempDir()
	d := filepath.Join(slice, "agent-100.scope")
	if err := os.Mkdir(d, 0o755); err != nil {
		t.Fatal(err)
	}
	// A link to itself cannot be read, whoever runs the test.
	if err := os.Symlink("cgroup.procs", filepath.Join(d, "cgroup.procs")); err != nil {
		t.Fatal(err)
	}
	env := &Env{BoxSlice: slice}
	err := env.KillBox(context.Background(), "agent-100.scope")
	// Kill fails on the same file: the text tells that it was never called.
	if err == nil || !strings.Contains(err.Error(), "live agent launcher") {
		t.Errorf("KillBox = %v, want a refusal as the launcher is unknown", err)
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
		Tmux:  fakeBoxTmux{displayOut: "proj-a\x1f@1\x1fmain\x1f" + testServer + "\x1frev-1", server: testServer},
		Store: st,
		Now:   func() time.Time { return time.Unix(1700000000, 0) },
	}
	env.recordBox(context.Background(), "agent-55.scope", "claude", "sess-1", "%1", "/work/proj-a")
	m, ok, err := st.LoadBox("agent-55.scope")
	if err != nil || !ok {
		t.Fatalf("LoadBox = (%+v, %v, %v)", m, ok, err)
	}
	if m.Window != "proj-a" || m.WindowID != "@1" || m.SessionID != "sess-1" || m.Cwd != "/work/proj-a" || m.Server != testServer || m.ReviveID != "rev-1" {
		t.Errorf("BoxMeta = %+v", m)
	}
	env.updateBoxWindow(context.Background(), "@1", "proj-a-renamed")
	m, _, _ = st.LoadBox("agent-55.scope")
	if m.Window != "proj-a-renamed" {
		t.Errorf("BoxMeta.Window after rename = %q, want proj-a-renamed", m.Window)
	}
}

// Window ids recur after a restart and on another server: a rename changes
// only the boxes of its own server.
func TestWindowRenameLeavesBoxesOfOtherServers(t *testing.T) {
	st := &store.Store{Dir: t.TempDir()}
	env := &Env{Tmux: fakeBoxTmux{server: testServer}, Store: st}
	tests := []struct{ box, server, want string }{
		{"agent-1.scope", testServer, "proj-b"},
		{"agent-2.scope", "/tmp/tmux-1000/default:99", "proj-a"}, // before a restart
		{"agent-3.scope", "/tmp/tmux-1000/other:1234", "proj-a"},
		{"agent-4.scope", "", "proj-a"},
	}
	for _, tt := range tests {
		if err := st.SaveBox(store.BoxMeta{Box: tt.box, WindowID: "@1", Window: "proj-a", Server: tt.server}); err != nil {
			t.Fatal(err)
		}
	}
	env.updateBoxWindow(context.Background(), "@1", "proj-b")
	for _, tt := range tests {
		m, _, err := st.LoadBox(tt.box)
		if err != nil || m.Window != tt.want {
			t.Errorf("window of %s (server %q) = %q, %v; want %q", tt.box, tt.server, m.Window, err, tt.want)
		}
	}
}

func TestRenamedRecordsFreeNameInBox(t *testing.T) {
	st := &store.Store{Dir: t.TempDir()}
	if err := st.SaveBox(store.BoxMeta{Box: "agent-55.scope", WindowID: "@1", Window: "proj-a", Server: testServer}); err != nil {
		t.Fatal(err)
	}
	// Window @1, with two agents, was renamed to the name window @2 has.
	env := &Env{
		Tmux: fakeBoxTmux{listPanesOut: strings.Join([]string{
			"@1\x1fproj-b\x1f%1\x1fproj-a\x1f0\x1fproj-a\x1f1",
			"@1\x1fproj-b\x1f%2\x1fproj-a-2\x1f0\x1fproj-a-2\x1f",
			"@2\x1fproj-b\x1f%3\x1fproj-b\x1f0\x1fproj-b\x1f1",
		}, "\n"), server: testServer},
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
	boxes, err := env.ListBoxes(context.Background(), false)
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

// setStarts gives the fake processes of fakeProcs a start time and the fake
// /proc a boot time, so a process's start is btime + ticks/100 seconds.
func setStarts(t *testing.T, btime int64, ticks map[int]int64) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(procRoot, "stat"), []byte("cpu 0 0 0\nbtime "+strconv.FormatInt(btime, 10)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for pid, tk := range ticks {
		f := filepath.Join(procRoot, strconv.Itoa(pid), "stat")
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		line := string(b) + strings.Repeat(" 0", 13) + " " + strconv.FormatInt(tk, 10)
		if err := os.WriteFile(f, []byte(line), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func writeBox(t *testing.T, slice, box string, pids ...int) {
	t.Helper()
	d := filepath.Join(slice, box)
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, p := range pids {
		b.WriteString(strconv.Itoa(p) + "\n")
	}
	if err := os.WriteFile(filepath.Join(d, "cgroup.procs"), []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
}

func boxPIDs(t *testing.T, env *Env, box string) []int {
	t.Helper()
	procs, err := env.BoxProcesses(box)
	if err != nil {
		t.Fatal(err)
	}
	var pids []int
	for _, p := range procs {
		pids = append(pids, p.PID)
	}
	return pids
}

func TestBoxEscapedProcesses(t *testing.T) {
	const btime = 1700000000
	// Every process starts at btime+1000 s.
	const started = btime + 1000
	const startTicks = 1000 * 100
	at := func(age int64) func() time.Time {
		return func() time.Time { return time.Unix(started+age, 0) }
	}
	reg := NewRegistry(boxTestAgent{name: "claude"})

	t.Run("live box", func(t *testing.T) {
		// 100 launcher, 101 agent, 102 a tool call (zsh) -> 103 timeout ->
		// 104 sleep; 105 a daemon orphaned to pid 1, 106 one orphaned to a
		// user manager (900) outside the box, 107 its child.
		fakeProcs(t, map[int][]string{
			100: {"1", "S", "tmux-agent", "claude", "run", "claude"},
			101: {"100", "S", "claude", "claude"},
			102: {"101", "S", "zsh", "/bin/zsh", "-c", "source x"},
			103: {"102", "S", "timeout", "timeout", "60", "sleep", "60"},
			104: {"103", "S", "sleep", "sleep", "60"},
			105: {"1", "S", "node", "node", "dev.js"},
			106: {"900", "S", "adb", "adb", "fork-server"},
			107: {"106", "S", "adb", "adb", "worker"},
		})
		setStarts(t, btime, map[int]int64{100: startTicks, 101: startTicks, 102: startTicks, 103: startTicks, 104: startTicks, 105: startTicks, 106: startTicks, 107: startTicks})
		slice := t.TempDir()
		writeBox(t, slice, "agent-100.scope", 100, 101, 102, 103, 104, 105, 106, 107)
		env := &Env{Registry: reg, BoxSlice: slice, Now: at(59)}
		if got := boxPIDs(t, env, "agent-100.scope"); len(got) != 0 {
			t.Errorf("at 59 s: %v, want none", got)
		}
		env.Now = at(60)
		if got := boxPIDs(t, env, "agent-100.scope"); !slices.Equal(got, []int{105, 106, 107}) {
			t.Errorf("at 60 s: %v, want [105 106 107]", got)
		}
		env.Now = at(3600)
		if got := boxPIDs(t, env, "agent-100.scope"); !slices.Equal(got, []int{105, 106, 107}) {
			t.Errorf("at 1 h: %v, want [105 106 107] (the agent's own tree never)", got)
		}
	})

	t.Run("detached box", func(t *testing.T) {
		// The launcher and the agent are gone.
		fakeProcs(t, map[int][]string{
			105: {"1", "S", "node", "node", "dev.js"},
			106: {"105", "S", "esbuild", "esbuild", "--watch"},
		})
		setStarts(t, btime, map[int]int64{105: startTicks, 106: startTicks})
		slice := t.TempDir()
		writeBox(t, slice, "agent-100.scope", 105, 106)
		env := &Env{Registry: reg, BoxSlice: slice, Now: at(1)}
		if got := boxPIDs(t, env, "agent-100.scope"); !slices.Equal(got, []int{105, 106}) {
			t.Errorf("at 1 s: %v, want [105 106]", got)
		}
	})

	t.Run("launcher exit", func(t *testing.T) {
		// The launcher runs its finish(): the agent exited, its tool call's
		// child is left under pid 1.
		fakeProcs(t, map[int][]string{
			100: {"1", "S", "tmux-agent", "claude", "run", "claude"},
			104: {"1", "S", "sleep", "sleep", "60"},
		})
		setStarts(t, btime, map[int]int64{100: startTicks, 104: startTicks})
		slice := t.TempDir()
		writeBox(t, slice, "agent-100.scope", 100, 104)
		env := &Env{Registry: reg, BoxSlice: slice, Now: at(1)}
		if got := boxPIDs(t, env, "agent-100.scope"); !slices.Equal(got, []int{104}) {
			t.Errorf("at 1 s: %v, want [104]", got)
		}
	})

	t.Run("command", testFormatProcCommand)
}

func testFormatProcCommand(t *testing.T) {
	cases := []struct {
		name string
		p    proc
		want string
	}{
		{"path", proc{comm: "node", argv: []string{"/usr/bin/node", "dev.js"}}, "node dev.js"},
		{"proctitle with spaces and slashes", proc{comm: "postgres", argv: []string{"postgres: writer /var/lib/pg"}}, "postgres: writer /var/lib/pg"},
		{"proctitle ending in a path", proc{comm: "sshd", argv: []string{"sshd: user@pts/0"}}, "sshd: user@pts/0"},
		{"empty argv[0]", proc{comm: "worker", argv: []string{"", "--flag"}}, "worker --flag"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := formatProcCommand(c.p); got != c.want {
				t.Errorf("formatProcCommand = %q, want %q", got, c.want)
			}
		})
	}
}
