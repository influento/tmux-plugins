package cli

import (
	"bytes"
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

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

func TestBoxCLI(t *testing.T) {
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	// Open a window running a symlinked "claude" binary so agentTarget sees an
	// agent process immediately without racing a shell startup.
	binDir := t.TempDir()
	claudeBin := filepath.Join(binDir, "claude")
	if err := os.Symlink("/usr/bin/sleep", claudeBin); err != nil {
		t.Fatal(err)
	}
	pane := strings.TrimSpace(s.MustTmux(t, "new-window", "-P", "-F", "#{pane_id}", "-t", "proj-a", "-n", "agent-target", claudeBin, "60"))
	s.InPane(t, pane)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if s.Display(t, pane, "#{pane_current_command}") == "claude" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	// Start a real child process for the detached box.
	bg := exec.CommandContext(t.Context(), "sleep", "60")
	if err := bg.Start(); err != nil {
		t.Fatal(err)
	}
	bgDone := make(chan struct{})
	go func() {
		_ = bg.Wait()
		close(bgDone)
	}()
	t.Cleanup(func() { _ = bg.Process.Kill() })

	slice := t.TempDir()
	srcBox := "agent-11111.scope"
	dstBox := "agent-22222.scope"
	for _, b := range []string{srcBox, dstBox} {
		if err := os.MkdirAll(filepath.Join(slice, b), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(slice, srcBox, "cgroup.procs"), []byte(strconv.Itoa(bg.Process.Pid)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(slice, dstBox, "cgroup.procs"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	// Mark pane as running a live claude agent in dstBox, currently working
	// so deliverPrompt holds the transfer notice cleanly.
	s.MustTmux(t, "set-option", "-p", "-t", pane, "@agent", "claude")
	s.MustTmux(t, "set-option", "-p", "-t", pane, "@agent_session", "sess-target")
	s.MustTmux(t, "set-option", "-p", "-t", pane, attention.OptBox, dstBox)
	s.MustTmux(t, "set-option", "-p", "-t", pane, "@attention", "working")

	var out, errb bytes.Buffer
	a := newApp("tmux-agent", &out, &errb, os.Getenv)
	a.env.BoxSlice = slice
	if err := a.env.Store.SaveBox(store.BoxMeta{
		Box: srcBox, Agent: "claude", Window: "old-win", WindowID: "@99", Cwd: "/work/old", Started: time.Now().Unix() - 120,
	}); err != nil {
		t.Fatal(err)
	}

	// 1. procs --json lists both live and detached boxes.
	if err := a.procsCommand([]string{"--json"}); err != nil {
		t.Fatalf("procs --json: %v", err)
	}
	var listed procsListJSON
	if err := json.Unmarshal(out.Bytes(), &listed); err != nil {
		t.Fatalf("unmarshal procs: %v (%s)", err, out.String())
	}
	if len(listed.Boxes) != 2 {
		t.Fatalf("got %d boxes (%+v), want 2", len(listed.Boxes), listed.Boxes)
	}
	var foundDetached bool
	for _, b := range listed.Boxes {
		if b.Box == srcBox && b.Detached && b.Window == "old-win" && len(b.Processes) == 1 && b.Processes[0].PID == bg.Process.Pid {
			foundDetached = true
		}
	}
	if !foundDetached {
		t.Errorf("detached box %s not found as expected in %+v", srcBox, listed.Boxes)
	}

	// 2. box give moves the process to dstBox and holds a prompt for agent-target.
	out.Reset()
	errb.Reset()
	if err := a.boxGiveCommand([]string{"--json", srcBox, "agent-target"}); err != nil {
		t.Fatalf("box give: %v", err)
	}
	if errb.Len() != 0 {
		t.Errorf("unexpected stderr on successful give: %q", errb.String())
	}
	var given boxGivenJSON
	if err := json.Unmarshal(out.Bytes(), &given); err != nil {
		t.Fatalf("unmarshal give: %v", err)
	}
	if given.SourceBox != srcBox || given.TargetBox != dstBox || len(given.Processes) != 1 {
		t.Errorf("given = %+v", given)
	}
	dstProcs, err := os.ReadFile(filepath.Join(slice, dstBox, "cgroup.procs"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(dstProcs)) != strconv.Itoa(bg.Process.Pid) {
		t.Errorf("dstBox cgroup.procs = %q, want %d", string(dstProcs), bg.Process.Pid)
	}
	if held := s.Display(t, pane, "#{@agent_prompt_held}"); held != "1" {
		t.Errorf("@agent_prompt_held = %q, want 1 (notice held for working agent)", held)
	}

	// 3. box kill stops the process in dstBox.
	out.Reset()
	if err := a.boxKillCommand([]string{"--json", dstBox}); err != nil {
		t.Fatalf("box kill: %v", err)
	}
	select {
	case <-bgDone:
	case <-time.After(2 * time.Second):
		t.Fatal("bg process did not exit after box kill")
	}
}

func TestBoxGiveNoticeFailure(t *testing.T) {
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	binDir := t.TempDir()
	claudeBin := filepath.Join(binDir, "claude")
	if err := os.Symlink("/usr/bin/sleep", claudeBin); err != nil {
		t.Fatal(err)
	}
	pane := strings.TrimSpace(s.MustTmux(t, "new-window", "-P", "-F", "#{pane_id}", "-t", "proj-a", "-n", "agent-target", claudeBin, "60"))
	s.InPane(t, pane)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if s.Display(t, pane, "#{pane_current_command}") == "claude" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	bg := exec.CommandContext(t.Context(), "sleep", "60")
	if err := bg.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = bg.Process.Kill()
		_ = bg.Wait()
	})

	slice := t.TempDir()
	srcBox := "agent-11111.scope"
	dstBox := "agent-22222.scope"
	for _, b := range []string{srcBox, dstBox} {
		if err := os.MkdirAll(filepath.Join(slice, b), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(slice, srcBox, "cgroup.procs"), []byte(strconv.Itoa(bg.Process.Pid)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(slice, dstBox, "cgroup.procs"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	// Mark target pane as closing so ClaimForPrompt fails immediately after GiveBox moves the process.
	s.MustTmux(t, "set-option", "-p", "-t", pane, "@agent", "claude")
	s.MustTmux(t, "set-option", "-p", "-t", pane, "@agent_session", "sess-target")
	s.MustTmux(t, "set-option", "-p", "-t", pane, attention.OptBox, dstBox)
	s.MustTmux(t, "set-option", "-p", "-t", pane, attention.OptClosing, "1")

	var out, errb bytes.Buffer
	a := newApp("tmux-agent", &out, &errb, os.Getenv)
	a.env.BoxSlice = slice
	a.logPath = filepath.Join(t.TempDir(), "agent.log")
	if err := a.env.Store.SaveBox(store.BoxMeta{
		Box: srcBox, Agent: "claude", Window: "old-win", WindowID: "@99", Cwd: "/work/old", Started: time.Now().Unix() - 120,
	}); err != nil {
		t.Fatal(err)
	}

	if err := a.boxGiveCommand([]string{srcBox, "agent-target"}); err != nil {
		t.Fatalf("box give: %v", err)
	}
	dstProcs, err := os.ReadFile(filepath.Join(slice, dstBox, "cgroup.procs"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(dstProcs)) != strconv.Itoa(bg.Process.Pid) {
		t.Errorf("dstBox cgroup.procs = %q, want %d", string(dstProcs), bg.Process.Pid)
	}
	if !strings.Contains(errb.String(), "warning:") || !strings.Contains(errb.String(), "agent-target") {
		t.Errorf("stderr = %q, want warning naming agent-target", errb.String())
	}
	logBytes, err := os.ReadFile(a.logPath)
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	logText := string(logBytes)
	if !strings.Contains(logText, "deliver box:old-win:") {
		t.Errorf("log = %q, want neutral prefix %q", logText, "deliver box:old-win:")
	}
	if strings.Contains(logText, "job box:") {
		t.Errorf("log = %q, must not use job prefix for box transfer", logText)
	}
}

func TestPanelDetached(t *testing.T) {
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	pane := s.Display(t, "proj-a:0.0", "#{pane_id}")
	winID := s.Display(t, "proj-a:0.0", "#{window_id}")
	server := s.Display(t, "proj-a:0.0", "#{socket_path}:#{pid}")
	s.InPane(t, pane)
	s.MustTmux(t, "rename-window", "-t", pane, "orig-win")

	bg := exec.CommandContext(t.Context(), "sleep", "60")
	if err := bg.Start(); err != nil {
		t.Fatal(err)
	}
	bgDone := make(chan struct{})
	go func() {
		_ = bg.Wait()
		close(bgDone)
	}()
	t.Cleanup(func() { _ = bg.Process.Kill() })

	slice := t.TempDir()
	detBox := "agent-44444.scope"
	staleBox := "agent-55555.scope"
	for _, b := range []string{detBox, staleBox} {
		if err := os.MkdirAll(filepath.Join(slice, b), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(slice, b, "cgroup.procs"), []byte(strconv.Itoa(bg.Process.Pid)+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	var out, errb bytes.Buffer
	a := newApp("tmux-agent", &out, &errb, os.Getenv)
	a.env.BoxSlice = slice
	if err := a.env.Store.SaveBox(store.BoxMeta{
		Box: detBox, Agent: "claude", Window: "orig-win", WindowID: winID, Server: server, Cwd: "/work/proj-a", Started: time.Now().Unix() - 60,
	}); err != nil {
		t.Fatal(err)
	}
	// Box from a previous server lifetime whose WindowID happens to collide with winID.
	if err := a.env.Store.SaveBox(store.BoxMeta{
		Box: staleBox, Agent: "claude", Window: "old-win", WindowID: winID, Server: "/tmp/old-server:99999", Cwd: "/work/old", Started: time.Now().Unix() - 120,
	}); err != nil {
		t.Fatal(err)
	}

	rows, _, err := a.core.PickRowsNext(t.Context(), attention.Panel{View: attention.TreeView, Width: 39})
	if err != nil {
		t.Fatalf("PickRowsNext: %v", err)
	}
	var detRow, staleRow *attention.PickRow
	for i := range rows {
		switch rows[i].Key {
		case "box:" + detBox:
			detRow = &rows[i]
		case "box:" + staleBox:
			staleRow = &rows[i]
		}
	}
	if detRow == nil || staleRow == nil {
		t.Fatalf("detached rows not found (det=%v stale=%v)", detRow != nil, staleRow != nil)
	}
	// Source window exists in this server lifetime -> Enter jumps to =proj-a:0.
	if detRow.Target != "=proj-a:0" {
		t.Errorf("detRow.Target = %q, want =proj-a:0", detRow.Target)
	}
	// Colliding WindowID from an older server lifetime -> must NOT jump to =proj-a:0.
	if staleRow.Target != "box:"+staleBox {
		t.Errorf("staleRow.Target = %q, want box:%s", staleRow.Target, staleBox)
	}
	if detRow.Kill != "box:"+detBox || detRow.Give != "box:"+detBox {
		t.Errorf("detRow Kill=%q Give=%q, want box:%s", detRow.Kill, detRow.Give, detBox)
	}

	// ctrl-x runs `tmux-agent kill <Kill>`, which kills the detached box.
	if err := a.command(t.Context(), "kill", []string{detRow.Kill}); err != nil {
		t.Fatalf("kill %s: %v", detRow.Kill, err)
	}
	select {
	case <-bgDone:
	case <-time.After(2 * time.Second):
		t.Fatal("bg process did not exit after kill box:")
	}
}

// liveBox is a real launcher, agent and tool call in a box of a fake
// agents.slice, with a pane that runs it on a private tmux server.
type liveBox struct {
	a                                    *app
	out                                  *bytes.Buffer
	box                                  string
	launcher, agent, child, tool, daemon int
}

// startLiveBox starts the agent with a child of its own and a tool call
// that starts a daemon the way `(cmd &)` does: the subshell exits, so the
// daemon leaves the agent's tree while the call runs.
func startLiveBox(t *testing.T) liveBox {
	t.Helper()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	pane := s.Display(t, "proj-a:0.0", "#{pane_id}")
	s.InPane(t, pane)

	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	dir := t.TempDir()
	for _, name := range []string{"tmux-agent", "claude"} {
		if err := os.Symlink(bash, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	agentScript := `sleep 300 & echo $! > "$D/child"
bash -c '(sleep 301 & echo $! > "$D/escaped"); exec sleep 302' & echo $! > "$D/tool"
wait`
	launcher := exec.CommandContext(t.Context(), filepath.Join(dir, "tmux-agent"), "-c", `"$D/claude" -c "$1" & echo $! > "$D/agent"; wait`, "launcher", agentScript)
	launcher.Env = append(os.Environ(), "D="+dir)
	launcher.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := launcher.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = syscall.Kill(-launcher.Process.Pid, syscall.SIGKILL)
		_ = launcher.Wait()
	})
	pidOf := func(name string) int {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for {
			b, err := os.ReadFile(filepath.Join(dir, name))
			if n, convErr := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && convErr == nil {
				return n
			}
			if time.Now().After(deadline) {
				t.Fatalf("no pid for %s", name)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	lb := liveBox{launcher: launcher.Process.Pid, agent: pidOf("agent"), child: pidOf("child"), tool: pidOf("tool"), daemon: pidOf("escaped")}

	slice := t.TempDir()
	lb.box = "agent-" + strconv.Itoa(lb.launcher) + ".scope"
	if err := os.MkdirAll(filepath.Join(slice, lb.box), 0o755); err != nil {
		t.Fatal(err)
	}
	var procs strings.Builder
	for _, p := range []int{lb.launcher, lb.agent, lb.child, lb.tool, lb.daemon} {
		procs.WriteString(strconv.Itoa(p) + "\n")
	}
	if err := os.WriteFile(filepath.Join(slice, lb.box, "cgroup.procs"), []byte(procs.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	s.MustTmux(t, "set-option", "-p", "-t", pane, "@agent", "claude")
	s.MustTmux(t, "set-option", "-p", "-t", pane, attention.OptBox, lb.box)

	lb.out = &bytes.Buffer{}
	lb.a = newApp("tmux-agent", lb.out, &bytes.Buffer{}, os.Getenv)
	lb.a.env.BoxSlice = slice
	return lb
}

// procs runs `procs` with args, the clock at now (none: the real one), and
// returns the live box's processes by pid with their start, and the raw JSON.
func (lb liveBox) procs(t *testing.T, now time.Time, args ...string) (map[int]int64, map[string]any) {
	t.Helper()
	lb.a.env.Now = nil
	if !now.IsZero() {
		lb.a.env.Now = func() time.Time { return now }
	}
	lb.out.Reset()
	if err := lb.a.procsCommand(args); err != nil {
		t.Fatalf("procs %v: %v", args, err)
	}
	var raw map[string]any
	if err := json.Unmarshal(lb.out.Bytes(), &raw); err != nil {
		t.Fatalf("unmarshal procs: %v (%s)", err, lb.out.String())
	}
	var got procsListJSON
	if err := json.Unmarshal(lb.out.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal procs: %v (%s)", err, lb.out.String())
	}
	if len(got.Boxes) != 1 || got.Boxes[0].Box != lb.box || got.Boxes[0].Detached {
		t.Fatalf("boxes = %+v, want the live box %s", got.Boxes, lb.box)
	}
	res := map[int]int64{}
	for _, p := range got.Boxes[0].Processes {
		res[p.PID] = p.Started
	}
	return res, raw
}

// TestBoxEscapedInvariant reads `procs --json` of a live box at chosen
// times: the agent's own tree never shows, a process that escaped it shows
// from 60 s old, also after its tool call ends.
func TestBoxEscapedInvariant(t *testing.T) {
	lb := startLiveBox(t)

	// An hour on, once the daemon left the tool call's subshell, only it
	// shows: the agent, its child and its tool call never do.
	late := time.Now().Add(time.Hour)
	var got map[int]int64
	for deadline := time.Now().Add(3 * time.Second); ; {
		got, _ = lb.procs(t, late, "--json")
		if _, ok := got[lb.daemon]; ok || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(got) != 1 || got[lb.daemon] == 0 {
		t.Fatalf("at 1 h: %v, want only the escaped pid %d with its start (agent %d, child %d, tool %d)", got, lb.daemon, lb.agent, lb.child, lb.tool)
	}
	started := time.Unix(got[lb.daemon], 0)

	if got, _ := lb.procs(t, started.Add(59*time.Second), "--json"); len(got) != 0 {
		t.Errorf("at 59 s: %v, want none", got)
	}
	if got, _ := lb.procs(t, started.Add(60*time.Second), "--json"); len(got) != 1 || got[lb.daemon] == 0 {
		t.Errorf("at 60 s: %v, want only %d", got, lb.daemon)
	}

	// The tool call ends; the daemon stays.
	if err := syscall.Kill(lb.tool, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(3 * time.Second); ; {
		b, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(lb.tool), "stat"))
		if err != nil || strings.Contains(string(b), ") Z ") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("tool call did not end")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got, _ := lb.procs(t, started.Add(60*time.Second), "--json"); len(got) != 1 || got[lb.daemon] == 0 {
		t.Errorf("after the tool call: %v, want only %d", got, lb.daemon)
	}
}

// TestProcsAll: `procs --all` lists what the agent still holds and what
// escaped it moments ago, never the launcher or the agent itself, in the
// JSON plain `procs` gives.
func TestProcsAll(t *testing.T) {
	lb := startLiveBox(t)
	plain, plainRaw := lb.procs(t, time.Time{}, "--json")
	all, allRaw := lb.procs(t, time.Time{}, "--all", "--json")
	if len(plain) != 0 {
		t.Errorf("procs --json: %v, want none", plain)
	}
	want := []int{lb.child, lb.tool, lb.daemon}
	for _, pid := range want {
		if _, ok := all[pid]; !ok {
			t.Errorf("procs --all --json: %v, want pid %d (child %d, tool %d, daemon %d)", all, pid, lb.child, lb.tool, lb.daemon)
		}
	}
	for _, pid := range []int{lb.launcher, lb.agent} {
		if _, ok := all[pid]; ok {
			t.Errorf("procs --all --json lists %d (launcher %d, agent %d)", pid, lb.launcher, lb.agent)
		}
	}
	if allRaw["version"] != plainRaw["version"] {
		t.Errorf("version: --all %v, plain %v", allRaw["version"], plainRaw["version"])
	}

	// The fields: beside plain `procs` once it lists the daemon too (an
	// hour on), as fields with no value are left out.
	var lateRaw map[string]any
	for deadline := time.Now().Add(3 * time.Second); ; {
		var late map[int]int64
		late, lateRaw = lb.procs(t, time.Now().Add(time.Hour), "--json")
		if _, ok := late[lb.daemon]; ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("procs --json an hour on: %v, want pid %d", late, lb.daemon)
		}
		time.Sleep(20 * time.Millisecond)
	}
	keys := func(raw map[string]any) (box, proc string) {
		t.Helper()
		boxes, ok := raw["boxes"].([]any)
		if !ok || len(boxes) != 1 {
			t.Fatalf("boxes = %v", raw["boxes"])
		}
		b, _ := boxes[0].(map[string]any)
		procs, _ := b["processes"].([]any)
		var bk, pk []string
		for k := range b {
			bk = append(bk, k)
		}
		for _, p := range procs {
			if m, ok := p.(map[string]any); ok && m["pid"] == float64(lb.daemon) {
				for k := range m {
					pk = append(pk, k)
				}
			}
		}
		slices.Sort(bk)
		slices.Sort(pk)
		return strings.Join(bk, ","), strings.Join(pk, ",")
	}
	allBox, allProc := keys(allRaw)
	lateBox, lateProc := keys(lateRaw)
	if allBox != lateBox || allProc != lateProc {
		t.Errorf("fields: --all box %s proc %s, plain box %s proc %s", allBox, allProc, lateBox, lateProc)
	}
}
