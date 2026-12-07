package agent

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/git"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// An agent started without the launcher, that sends no hook
// before its first prompt: the sweep makes the pane its agent's, in the
// repository of the folder it runs in, and lets go of both when it exits.
// A pane in the same folder that runs no agent stays as it was.
func TestSweepLabelsDirectAgent(t *testing.T) {
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	ctx := context.Background()
	dir := filepath.Join(s.Dir, "proj-a")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Fatal(err)
	}
	agentBin := filepath.Join(s.Dir, "fakeagent")
	write(t, agentBin, "#!/bin/sh\n"+sleep+" 600\n")
	if err := os.Chmod(agentBin, 0o700); err != nil {
		t.Fatal(err)
	}
	// The agent is the pane's process, so tmux names the pane after it, as
	// it does an agent a shell runs in the foreground; the pane stays when
	// it exits.
	pane := s.MustTmux(t, "new-window", "-d", "-P", "-F", "#{pane_id}", "-c", dir, "exec bash -c 'exec -a fakeagent sh "+agentBin+"'")
	s.MustTmux(t, "set-option", "-w", "-t", pane, "remain-on-exit", "on")
	plain := s.MustTmux(t, "new-window", "-d", "-P", "-F", "#{pane_id}", "-c", dir, sleep+" 600")
	show := func(p, format string) string { return s.Display(t, p, format) }
	panePid, err := strconv.Atoi(show(pane, "#{pane_pid}"))
	if err != nil {
		t.Fatal(err)
	}
	var agentPid int
	tmuxtest.WaitFor(t, 5*time.Second, "the agent", func() bool {
		agentPid = firstAgentBelow(panePid, []string{"fakeagent"}, processTree())
		return agentPid > 0 && show(pane, "#{pane_current_command}") == "fakeagent"
	})

	e := &Env{
		Tmux: s.Client, Core: &attention.Core{Tmux: s.Client}, Registry: NewRegistry(fileAgent{}),
		Store:    &store.Store{Dir: s.StateHome},
		LockPath: filepath.Join(s.RuntimeDir, "lock"),
		Git: func(_ context.Context, d string) (git.Head, error) {
			if d != dir {
				return git.Head{}, git.ErrNotARepo
			}
			return git.Head{Branch: "main", Repo: "proj-a"}, nil
		},
	}
	if err := e.SweepAgents(ctx); err != nil {
		t.Fatal(err)
	}
	if got := show(pane, "#{"+optAgent+"}"); got != "fakeagent" {
		t.Errorf("agent %q, want fakeagent", got)
	}
	if got := show(pane, "#{@labels}"); !strings.Contains(got, `"repo":"proj-a"`) {
		t.Errorf("labels %q, want the git label of proj-a", got)
	}
	if got := show(plain, "#{"+optAgent+"}|#{@labels}"); got != "|" {
		t.Errorf("the shell's agent|labels %q, want none", got)
	}

	if err := syscall.Kill(agentPid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	tmuxtest.WaitFor(t, 5*time.Second, "the agent's end", func() bool { return show(pane, "#{pane_dead}") == "1" })
	if err := e.SweepAgents(ctx); err != nil {
		t.Fatal(err)
	}
	if got := show(pane, "#{"+optAgent+"}"); got != "" {
		t.Errorf("agent %q after it exited, want none", got)
	}
	if got := show(pane, "#{@labels}"); strings.Contains(got, "proj-a") {
		t.Errorf("labels %q after the agent exited, want no git label", got)
	}
}
