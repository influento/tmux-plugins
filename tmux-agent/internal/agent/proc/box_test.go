package proc

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/proc/proctest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
	"github.com/influento/tmux-plugins/tmux-agent/internal/events"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

type boxTestAgent struct{ name string }

func (a boxTestAgent) Name() string    { return a.name }
func (a boxTestAgent) Command() string { return a.name }

// newBoxEnv sets the fields of b that are always set, where the test sets none.
func newBoxEnv(b BoxEnv) *BoxEnv {
	if b.Now == nil {
		b.Now = time.Now
	}
	if b.Getenv == nil {
		b.Getenv = os.Getenv
	}
	if b.Logf == nil {
		b.Logf = func(string, ...any) {}
	}
	return &b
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

	reg := spec.NewRegistry(boxTestAgent{name: "claude"})
	env := newBoxEnv(BoxEnv{Registry: reg, BoxSlice: slice})

	procs, err := env.Processes("agent-100.scope")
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

	env := newBoxEnv(BoxEnv{
		Registry: spec.NewRegistry(boxTestAgent{name: "claude"}),
		BoxSlice: slice,
	})
	got := boxPIDs(t, env, "agent-100.scope")
	if !slices.Equal(got, []int{200, 201}) {
		t.Errorf("Processes = %v, want [200 201] (deep agent descendants excluded, cycle terminates)", got)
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
	// Stale metadata for a gone box should be pruned by List.
	if err := st.SaveBox(store.BoxMeta{Box: "agent-999.scope", Window: "gone"}); err != nil {
		t.Fatal(err)
	}

	tmux := proctest.Tmux{
		ListPanesOut: strings.Join([]string{"%1", "agent-100.scope", "claude", "sess-live", "proj-a", "@1", "main", "/work/proj-a"}, "\x1f") + "\n",
	}
	env := newBoxEnv(BoxEnv{
		Tmux:     tmux,
		Store:    st,
		Registry: spec.NewRegistry(boxTestAgent{name: "claude"}),
		BoxSlice: slice,
		Now:      func() time.Time { return time.Unix(1700000500, 0) },
	})

	boxes, err := env.List(context.Background(), false)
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
	env := newBoxEnv(BoxEnv{Store: st})
	names, err := env.prune(func() ([]string, error) {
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
	env := newBoxEnv(BoxEnv{BoxSlice: slice})
	err := env.Kill(context.Background(), "agent-100.scope")
	// Kill fails on the same file: the text tells that it was never called.
	if err == nil || !strings.Contains(err.Error(), "live agent launcher") {
		t.Errorf("Kill = %v, want a refusal as the launcher is unknown", err)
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

	env := newBoxEnv(BoxEnv{
		Registry: spec.NewRegistry(boxTestAgent{name: "claude"}),
		BoxSlice: slice,
	})
	moved, err := env.Give("agent-100.scope", "agent-200.scope")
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
	env := newBoxEnv(BoxEnv{
		Tmux:  proctest.Tmux{DisplayOut: "proj-a\x1f@1\x1fmain\x1f" + proctest.Server + "\x1frev-1", Server: proctest.Server},
		Store: st,
		Now:   func() time.Time { return time.Unix(1700000000, 0) },
	})
	env.Record(context.Background(), "agent-55.scope", "claude", "sess-1", "%1", "/work/proj-a")
	m, ok, err := st.LoadBox("agent-55.scope")
	if err != nil || !ok {
		t.Fatalf("LoadBox = (%+v, %v, %v)", m, ok, err)
	}
	if m.Window != "proj-a" || m.WindowID != "@1" || m.SessionID != "sess-1" || m.Cwd != "/work/proj-a" || m.Server != proctest.Server || m.ReviveID != "rev-1" {
		t.Errorf("BoxMeta = %+v", m)
	}
	env.RenameWindow(context.Background(), "@1", "proj-a-renamed")
	m, _, _ = st.LoadBox("agent-55.scope")
	if m.Window != "proj-a-renamed" {
		t.Errorf("BoxMeta.Window after rename = %q, want proj-a-renamed", m.Window)
	}
}

// Window ids recur after a restart and on another server: a rename changes
// only the boxes of its own server.
func TestWindowRenameLeavesBoxesOfOtherServers(t *testing.T) {
	st := &store.Store{Dir: t.TempDir()}
	env := newBoxEnv(BoxEnv{Tmux: proctest.Tmux{Server: proctest.Server}, Store: st})
	tests := []struct{ box, server, want string }{
		{"agent-1.scope", proctest.Server, "proj-b"},
		{"agent-2.scope", "/tmp/tmux-1000/default:99", "proj-a"}, // before a restart
		{"agent-3.scope", "/tmp/tmux-1000/other:1234", "proj-a"},
		{"agent-4.scope", "", "proj-a"},
	}
	for _, tt := range tests {
		if err := st.SaveBox(store.BoxMeta{Box: tt.box, WindowID: "@1", Window: "proj-a", Server: tt.server}); err != nil {
			t.Fatal(err)
		}
	}
	env.RenameWindow(context.Background(), "@1", "proj-b")
	for _, tt := range tests {
		m, _, err := st.LoadBox(tt.box)
		if err != nil || m.Window != tt.want {
			t.Errorf("window of %s (server %q) = %q, %v; want %q", tt.box, tt.server, m.Window, err, tt.want)
		}
	}
}

func TestBoxRecordErrorsAreLogged(t *testing.T) {
	t.Parallel()
	const box = "agent-55.scope"
	tests := []struct {
		name, record string
		act          func(*BoxEnv)
		want         string // in the one line logged
	}{
		{"damaged record", "{", func(e *BoxEnv) {
			e.Record(context.Background(), box, "agent-a", "sess-1", "", "/work/proj-a")
		}, box},
		// SaveBox refuses the box name in this record, whoever runs the test.
		{"rename not saved", `{"box":"a/b","window_id":"@1","window":"proj-a","server":"` + proctest.Server + `"}`, func(e *BoxEnv) {
			e.RenameWindow(context.Background(), "@1", "proj-b")
		}, "a/b"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var logged []string
			st := &store.Store{Dir: t.TempDir()}
			if err := os.Mkdir(filepath.Join(st.Dir, "boxes"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(st.Dir, "boxes", box+".json"), []byte(tt.record), 0o600); err != nil {
				t.Fatal(err)
			}
			tt.act(newBoxEnv(BoxEnv{
				Tmux:  proctest.Tmux{Server: proctest.Server},
				Store: st,
				Logf:  func(format string, args ...any) { logged = append(logged, fmt.Sprintf(format, args...)) },
			}))
			if len(logged) != 1 || !strings.Contains(logged[0], tt.want) {
				t.Errorf("logged %q, want one line that names %s", logged, tt.want)
			}
		})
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
	env := newBoxEnv(BoxEnv{
		Tmux:     proctest.Tmux{},
		Registry: spec.NewRegistry(boxTestAgent{name: "claude"}),
		BoxSlice: slice,
	})
	boxes, err := env.List(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(boxes) != 0 {
		t.Errorf("List returned %+v, want none (live launcher on another server)", boxes)
	}
	if err := env.Kill(context.Background(), "agent-100.scope"); err == nil {
		t.Error("Kill succeeded on a box with a live launcher, want error")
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

func boxPIDs(t *testing.T, env *BoxEnv, box string) []int {
	t.Helper()
	procs, err := env.Processes(box)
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
	reg := spec.NewRegistry(boxTestAgent{name: "claude"})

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
		proctest.SetStarts(t, Root, btime, map[int]int64{100: startTicks, 101: startTicks, 102: startTicks, 103: startTicks, 104: startTicks, 105: startTicks, 106: startTicks, 107: startTicks})
		slice := t.TempDir()
		writeBox(t, slice, "agent-100.scope", 100, 101, 102, 103, 104, 105, 106, 107)
		env := newBoxEnv(BoxEnv{Registry: reg, BoxSlice: slice, Now: at(59)})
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
		proctest.SetStarts(t, Root, btime, map[int]int64{105: startTicks, 106: startTicks})
		slice := t.TempDir()
		writeBox(t, slice, "agent-100.scope", 105, 106)
		env := newBoxEnv(BoxEnv{Registry: reg, BoxSlice: slice, Now: at(1)})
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
		proctest.SetStarts(t, Root, btime, map[int]int64{100: startTicks, 104: startTicks})
		slice := t.TempDir()
		writeBox(t, slice, "agent-100.scope", 100, 104)
		env := newBoxEnv(BoxEnv{Registry: reg, BoxSlice: slice, Now: at(1)})
		if got := boxPIDs(t, env, "agent-100.scope"); !slices.Equal(got, []int{104}) {
			t.Errorf("at 1 s: %v, want [104]", got)
		}
	})

	t.Run("command", testFormatProcCommand)
}

func testFormatProcCommand(t *testing.T) {
	cases := []struct {
		name string
		p    Proc
		want string
	}{
		{"path", Proc{Comm: "node", Argv: []string{"/usr/bin/node", "dev.js"}}, "node dev.js"},
		{"proctitle with spaces and slashes", Proc{Comm: "postgres", Argv: []string{"postgres: writer /var/lib/pg"}}, "postgres: writer /var/lib/pg"},
		{"proctitle ending in a path", Proc{Comm: "sshd", Argv: []string{"sshd: user@pts/0"}}, "sshd: user@pts/0"},
		{"empty argv[0]", Proc{Comm: "worker", Argv: []string{"", "--flag"}}, "worker --flag"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := formatProcCommand(c.p); got != c.want {
				t.Errorf("formatProcCommand = %q, want %q", got, c.want)
			}
		})
	}
}

// A box left with processes is told of under the window it ended in, else the
// one its record names, else its own name; one with none is not told of.
func TestBoxLeftover(t *testing.T) {
	fakeProcs(t, map[int][]string{
		104: {"1", "S", "node", "/usr/bin/node", "dev.js"},
		204: {"1", "S", "adb", "adb", "fork-server"},
	})
	slice := t.TempDir()
	writeBox(t, slice, "agent-100.scope", 104)
	writeBox(t, slice, "agent-200.scope", 204)
	writeBox(t, slice, "agent-300.scope")
	st := &store.Store{Dir: t.TempDir()}
	if err := st.SaveBox(store.BoxMeta{Box: "agent-100.scope", Window: "proj-b"}); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct{ name, window, box, want string }{
		{"the window it ended in", "proj-a", "agent-100.scope", "proj-a: node"},
		{"the record's window", "", "agent-100.scope", "proj-b: node"},
		{"no window known", "", "agent-200.scope", "agent-200.scope: adb"},
		{"no processes", "proj-a", "agent-300.scope", ""},
		{"no box", "proj-a", "", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var event, notified string
			env := newBoxEnv(BoxEnv{
				Store: st, BoxSlice: slice,
				Emit: func(ev events.Event) { event = ev.Window + ": " + ev.Reason },
				NotifyLeftover: func(window, _ string, procs []BoxProcess) {
					notified = window + ": " + strings.Join(MainCommands(procs, 0), ", ")
				},
			})
			env.Leftover(tt.window, tt.box)
			if event != tt.want || notified != tt.want {
				t.Errorf("event %q, notified %q; want both %q", event, notified, tt.want)
			}
		})
	}
}
