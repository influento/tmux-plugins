package agent

import (
	"context"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/proc"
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
		agentPid = proc.FirstAgentBelow(panePid, []string{"fakeagent"}, proc.ProcessTree())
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

func TestLauncherRunning(t *testing.T) {
	fakeProcs(t, map[int][]string{
		100: {"1", "S", "tmux-agent", "claude", "run", "claude"},
		101: {"1", "T", "tmux-agent", "claude", "run", "claude"},
		102: {"1", "Z", "tmux-agent", ""},
		103: {"1", "S", "bash", "bash"},
	})
	for _, tc := range []struct {
		name string
		run  string
		want bool
	}{
		{"live launcher", "100", true},
		{"stopped launcher", "101", true},
		{"zombie launcher", "102", false},
		{"reused by another program", "103", false},
		{"missing pid", "99999", false},
		{"empty", "", false},
		{"non-numeric", "abc", false},
		{"zero", "0", false},
		{"negative", "-5", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := launcherRunning(tc.run); got != tc.want {
				t.Errorf("launcherRunning(%q) = %v, want %v", tc.run, got, tc.want)
			}
		})
	}
}

// A pane whose launcher died without running its finish (SIGKILL, OOM) —
// leaving @agent_run pointing at a missing pid, a zombie, or a pid reused by
// another program — is swept along with its run options. A pane whose
// launcher still runs is left alone.
func TestSweepDeadLauncher(t *testing.T) {
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	ctx := context.Background()
	fakeProcs(t, map[int][]string{
		200: {"1", "S", "bash", "bash"},
		201: {"1", "Z", "tmux-agent", ""},
		202: {"1", "S", "tmux-agent", "fakeagent", "run", "fakeagent"},
	})
	newPane := func(run, session string) string {
		p := s.MustTmux(t, "new-window", "-d", "-P", "-F", "#{pane_id}")
		for _, kv := range [][2]string{
			{optAgent, "fakeagent"},
			{optSession, session},
			{optRun, run},
			{optOneShot, "1"},
			{optResume, session},
			{optStarted, "100"},
			{OptName, "proj-a"},
			{OptNameGiven, "proj-a"},
			{optHolds, "1"},
			{OptRevive, "tmux-agent revive fakeagent " + session},
		} {
			s.MustTmux(t, "set-option", "-p", "-t", p, kv[0], kv[1])
		}
		return p
	}
	dead := newPane("99999", "sess-dead")
	reused := newPane("200", "sess-reused")
	zombie := newPane("201", "sess-zombie")
	alive := newPane("202", "sess-alive")

	e := &Env{
		Tmux:     s.Client,
		Core:     &attention.Core{Tmux: s.Client},
		Registry: NewRegistry(fileAgent{}),
		Store:    &store.Store{Dir: s.StateHome},
		LockPath: filepath.Join(s.RuntimeDir, "lock"),
	}
	if err := e.SweepAgents(ctx); err != nil {
		t.Fatal(err)
	}

	clearedOpts := []string{optAgent, optSession, optRun, optOneShot, optResume, optStarted, OptName, OptNameGiven, optHolds, OptRevive}
	for _, tc := range []struct {
		name, pane string
	}{
		{"missing pid", dead},
		{"reused pid", reused},
		{"zombie pid", zombie},
	} {
		for _, opt := range clearedOpts {
			if got := s.Display(t, tc.pane, "#{"+opt+"}"); got != "" {
				t.Errorf("%s: %s = %q after sweep, want empty", tc.name, opt, got)
			}
		}
	}
	if got := s.Display(t, alive, "#{"+optAgent+"}|#{"+optSession+"}|#{"+optRun+"}"); got != "fakeagent|sess-alive|202" {
		t.Errorf("live launcher pane = %q, want fakeagent|sess-alive|202", got)
	}
}

// betweenAgent is a fileAgent that runs between, once, when the title sweep
// has read the windows and asks for the agents' commands.
type betweenAgent struct {
	fileAgent
	between func()
}

func (a *betweenAgent) Command() string {
	if f := a.between; f != nil {
		a.between = nil
		f()
	}
	return a.fileAgent.Command()
}

// A name an agent gave its window after the sweep read the windows stands.
func TestSweepTitlesReadsAgain(t *testing.T) {
	t.Parallel()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	for _, tc := range []struct {
		name  string
		named bool // an agent names the window during the sweep
		want  string
	}{
		{name: "title of a gone agent", want: "|1"},
		{name: "title given meanwhile", named: true, want: "new|0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pane := s.MustTmux(t, "new-window", "-d", "-P", "-F", "#{pane_id}", "-n", "old")
			s.MustTmux(t, "set-option", "-w", "-t", pane, OptTitle, "old")
			a := &betweenAgent{}
			e := &Env{
				Tmux: s.Client, Core: &attention.Core{Tmux: s.Client}, Registry: NewRegistry(a), Pane: pane,
				LockPath: filepath.Join(s.RuntimeDir, "lock"),
			}
			if tc.named {
				a.between = func() {
					s.MustTmux(t, "respawn-pane", "-k", "-t", pane, "exec bash -c 'exec -a fakeagent sleep 600'")
					if err := e.applyTitle(t.Context(), "new"); err != nil {
						t.Error(err)
					}
					tmuxtest.WaitFor(t, 5*time.Second, "the agent", func() bool {
						return s.Display(t, pane, "#{pane_current_command}") == "fakeagent"
					})
				}
			}
			if err := e.SweepTitles(t.Context()); err != nil {
				t.Fatal(err)
			}
			if got := s.Display(t, pane, "#{"+OptTitle+"}|#{automatic-rename}"); got != tc.want {
				t.Errorf("title|automatic-rename = %q, want %q", got, tc.want)
			}
		})
	}
}

type cleanerAgent struct {
	fileAgent
	cleaned    []string
	pruned     map[string]bool
	lastServer int
}

func (c *cleanerAgent) CleanSession(session string, _ func(string) string) {
	c.cleaned = append(c.cleaned, session)
}

func (c *cleanerAgent) PruneSessions(server int, live map[string]bool, _ time.Time, _ func(string) string) error {
	c.lastServer = server
	c.pruned = map[string]bool{}
	maps.Copy(c.pruned, live)
	return nil
}

func TestSweepAndEndCleanSessions(t *testing.T) {
	t.Parallel()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	pane := s.MustTmux(t, "display-message", "-p", "#{pane_id}")
	a := &cleanerAgent{}
	e := &Env{
		Tmux:     s.Client,
		Core:     &attention.Core{Tmux: s.Client},
		Registry: NewRegistry(a),
		Pane:     pane,
		LockPath: filepath.Join(s.RuntimeDir, "lock"),
		Getenv: func(k string) string {
			if k == "XDG_RUNTIME_DIR" {
				return s.RuntimeDir
			}
			return ""
		},
	}

	// Set a live session on pane and run SweepAgents: PruneSessions sees it in
	// live, and since no agent process runs below the pane, sweepLocked ends it
	// and calls CleanSession.
	s.MustTmux(t, "set-option", "-p", "-t", pane, optAgent, a.Name())
	s.MustTmux(t, "set-option", "-p", "-t", pane, optSession, "sess-1")
	if err := e.SweepAgents(t.Context()); err != nil {
		t.Fatalf("SweepAgents: %v", err)
	}
	if !a.pruned["sess-1"] {
		t.Errorf("PruneSessions live = %v, want sess-1", a.pruned)
	}
	if a.lastServer <= 0 {
		t.Errorf("PruneSessions server = %d, want > 0", a.lastServer)
	}
	if len(a.cleaned) != 1 || a.cleaned[0] != "sess-1" {
		t.Errorf("CleanSession calls = %v, want [sess-1]", a.cleaned)
	}

	// After the pane's session was cleared, the next SweepAgents passes an empty
	// live set to PruneSessions.
	if err := e.SweepAgents(t.Context()); err != nil {
		t.Fatalf("second SweepAgents: %v", err)
	}
	if len(a.pruned) != 0 {
		t.Errorf("second PruneSessions live = %v, want empty", a.pruned)
	}
}
