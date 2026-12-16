package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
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
	// so deliverJobText holds the transfer notice cleanly.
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
	if err := a.boxGiveCommand([]string{"--json", srcBox, "agent-target"}); err != nil {
		t.Fatalf("box give: %v", err)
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
