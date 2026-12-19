package contract

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
)

// newStarts is an env of newSchedules whose due schedules may open a
// window at once.
func newStarts(t *testing.T) *env {
	t.Helper()
	e := newSchedules(t)
	e.MustTmux(t, "set-option", "-g", "@agent_schedule_grace", "1ms")
	return e
}

// windowsOf counts the windows with the name.
func (e *env) windowsOf(t *testing.T, name string) int {
	t.Helper()
	n := 0
	for l := range strings.Lines(e.MustTmux(t, "list-windows", "-a", "-F", "#{window_name}")) {
		if strings.TrimSpace(l) == name {
			n++
		}
	}
	return n
}

// wantStarted waits until the new agent proj-b got the text, and looks
// once more: the text went in once, into the one window.
func (e *env) wantStarted(t *testing.T, text string) *heldPane {
	t.Helper()
	h := &heldPane{env: e, tag: "proj-b"}
	tmuxtest.WaitFor(t, 10*time.Second, "the prompt", func() bool { return h.got(text) })
	tmuxtest.WaitFor(t, 5*time.Second, "an empty list", func() bool { return e.schedule(t, "list") == "" })
	e.schedule(t, "look")
	if n, w := h.times(text), e.windowsOf(t, "proj-b"); n != 1 || w != 1 {
		t.Errorf("the prompt went in %d times, %d windows; want one of each", n, w)
	}
	return h
}

// A schedule with --start opens one window with a new agent for its prompt.
func TestScheduleStart(t *testing.T) {
	t.Parallel()
	e := newStarts(t)
	dir := e.repo(t, "proj-c")
	waits := scheduleID.FindString(e.schedule(t, "add", "--at", "+3d", "--start", "claude", "--name", "proj-b", "--cwd", dir, "Check it"))
	if rows := e.panelText(t); !strings.Contains(rows, "new in proj-c") {
		t.Errorf("the panel does not tell the new agent:\n%s", rows)
	}
	e.schedule(t, "rm", waits)
	e.schedule(t, "add", "--at", "+0m", "--start", "claude", "--name", "proj-b", "--cwd", dir, "Check it")
	if list := e.schedule(t, "list"); !strings.Contains(list, "proj-b (new claude in ~/proj-c)") {
		t.Errorf("the list does not tell the new agent:\n%s", list)
	}
	e.schedule(t, "look")
	h := e.wantStarted(t, "Check it")
	if got := e.Display(t, "proj-a:proj-b", "#{pane_current_path}"); got != dir {
		t.Errorf("the agent runs in %s, want %s", got, dir)
	}
	if args := e.args(t, "proj-b"); slices.Contains(args, "--resume") {
		t.Errorf("a new agent ran with %q", args)
	}
	if got := strings.Join(h.lines(), "\n"); !strings.Contains(got, "set_by_the_user_on_") {
		t.Errorf("the prompt has no mark: %s", got)
	}
}

// agy sends its first hook only at its first prompt, so the look that
// starts it knows no session.
func TestScheduleStartAgy(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.MustTmux(t, "set-option", "-g", "@agent_schedule_grace", "1ms")
	if err := os.WriteFile(filepath.Join(e.Bin, "agy"), fmt.Appendf(nil, agyStandIn, e.dir, "proj-b", sessionA, "0"), 0o755); err != nil {
		t.Fatal(err)
	}
	e.schedule(t, "add", "--at", "+0m", "--start", "agy", "--name", "proj-b", "--cwd", e.Home, "Check it")
	e.schedule(t, "look")
	e.wantStarted(t, "Check it")
}

// An agent's --start takes the agent's folder, not the one its shell is in.
func TestScheduleStartByAgent(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, map[string]string{"@agent_handoff": "off"})
	h.say(t, "tool cd / && tmux-agent schedule add --at +3d --start claude later")
	scs, err := h.store().Schedules()
	if err != nil || len(scs) != 1 {
		t.Fatalf("schedules %+v, %v; want one: %s", scs, err, h.file(t, "agent.tool.err"))
	}
	if want := filepath.Join(h.Home, "proj-a"); scs[0].Dir != want || scs[0].Session != "" {
		t.Errorf("the new agent's folder is %q, its session %q; want %q and none", scs[0].Dir, scs[0].Session, want)
	}
}

// A look that dies once the window is open leaves its agent to the next
// look, which opens no second one.
func TestScheduleStartKilled(t *testing.T) {
	t.Parallel()
	e := newStarts(t)
	e.schedule(t, "add", "--at", "+0m", "--start", "claude", "--name", "proj-b", "--cwd", e.Home, "Check it")
	tmuxPath, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	// The look waits for the agent's session with wait-for, which the agent's
	// hook signals with wait-for -S.
	e.Stub(t, "tmux", fmt.Sprintf("#!/bin/sh\ncase \" $* \" in *\" wait-for -S \"*) ;; *\" wait-for \"*) kill -9 \"$PPID\"; exit 1 ;; esac\nexec %s \"$@\"\n", tmuxPath))
	if _, _, code := e.tmuxAgent(t, "schedule", "look"); code == 0 {
		t.Fatal("the look was not killed")
	}
	if err := os.Remove(filepath.Join(e.Bin, "tmux")); err != nil {
		t.Fatal(err)
	}
	e.waitExists(t, "proj-b.drawn")
	e.schedule(t, "look")
	e.wantStarted(t, "Check it")
}

func TestScheduleStartRefused(t *testing.T) {
	t.Parallel()
	e := newStarts(t)
	e.MustTmux(t, "set-option", "-g", "@agent_repo_root", e.Home)
	for _, c := range []struct {
		code int
		args []string
	}{
		{2, []string{"--start", "nobody"}},
		{2, []string{"--start", "claude", "--to", "proj-b"}},
		{2, []string{"--name", "proj-b"}},
		{4, []string{"--start", "claude", "--cwd", filepath.Join(e.Home, "none")}},
		{4, []string{"--start", "claude", "--repo", "none"}},
	} {
		args := slices.Concat([]string{"schedule", "add", "--at", "+0m"}, c.args, []string{"Check it"})
		if _, stderr, code := e.tmuxAgent(t, args...); code != c.code {
			t.Errorf("add %q: exit %d, %s; want %d", c.args, code, stderr, c.code)
		}
	}
	if list := e.schedule(t, "list"); list != "" {
		t.Errorf("a refused add kept:\n%s", list)
	}
}

// With its folder gone at the due time, the schedule fails aloud.
func TestScheduleStartFolderGone(t *testing.T) {
	t.Parallel()
	e := newStarts(t)
	dir := e.repo(t, "proj-c")
	e.schedule(t, "add", "--at", "+0m", "--start", "claude", "--name", "proj-b", "--cwd", dir, "Check it")
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	e.schedule(t, "look")
	if list := e.schedule(t, "list"); !strings.Contains(list, "failed: ") || e.windowsOf(t, "proj-b") != 0 {
		t.Errorf("with its folder gone:\n%s", list)
	}
	failed := func(n notification) bool { return strings.Contains(fmt.Sprint(n), "schedule for proj-b did not run") }
	tmuxtest.WaitFor(t, 5*time.Second, "the notification", func() bool { return slices.ContainsFunc(e.notifications(), failed) })
}
