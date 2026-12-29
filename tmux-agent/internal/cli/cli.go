// Package cli is tmux-agent's command line: it wires the tmux client, the
// core, the agent layer and the adapters together, and runs a subcommand.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/influento/tmux-plugins/internal/hookjob"
	"github.com/influento/tmux-plugins/internal/shell"
	"github.com/influento/tmux-plugins/internal/tmux"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/agy"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/claude"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/proc"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/events"
	"github.com/influento/tmux-plugins/tmux-agent/internal/sidebar"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// thenShellFlag is run's flag for the shell the launcher becomes after
// the run: start's window.
const thenShellFlag = "--then-shell"

// app is one run of the command.
type app struct {
	stdin   io.Reader // the panel's terminal; nil: none
	stdout  io.Writer
	stderr  io.Writer
	getenv  func(string) string
	reg     *agent.Registry
	tmux    *tmux.Client
	core    *attention.Core
	env     *agent.Env
	side    *sidebar.Sidebar
	self    string // the tmux-agent executable
	logPath string // the log
	debug   bool   // TMUX_AGENT_DEBUG: hook events and share changes go to the log
	events  events.Log
	by      string // the subcommand: the part that writes an event
	// hook is set for a run of an agent's hook: a window its turn's end
	// closes waits for the hook to exit, or the agent dies before the
	// hook's work is done.
	hook bool
}

// Registry is every agent tmux-agent knows: one line per adapter.
func Registry() *agent.Registry {
	return agent.NewRegistry(claude.Claude{}, agy.Agy{})
}

// marks are the panel's marks of the agents that have one, by name and by
// command.
func marks(reg *agent.Registry) map[string]attention.AgentMark {
	m := map[string]attention.AgentMark{}
	for _, ag := range reg.Agents() {
		mk, ok := ag.(agent.Marker)
		if !ok {
			continue
		}
		glyph, colour := mk.Mark()
		m[ag.Name()] = attention.AgentMark{Glyph: glyph, Colour: colour}
		m[agent.CommandName(ag)] = attention.AgentMark{Glyph: glyph, Colour: colour}
	}
	return m
}

// Main runs tmux-agent with args (without the program name) and returns
// the exit code. self is the whole command line, for the launcher.
func Main(version string, self []string, stdin io.Reader, stdout, stderr io.Writer) int {
	args := self[1:]
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	if args[0] == hookjob.Arg {
		return runHookJob(version, self[0], args[1:], stdin, func() func(string) string {
			return serverEnv(context.Background(), &tmux.Client{}, os.Getenv)
		})
	}
	return runMain(version, self, stdin, stdout, stderr, nil)
}

func runMain(version string, self []string, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string) int {
	args := self[1:]
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "hook", "statusline":
		return runFromAgent(cmd, rest, stdin, stdout, stderr, getenv)
	}
	if getenv == nil {
		getenv = serverEnv(context.Background(), &tmux.Client{}, os.Getenv)
	}
	a := newApp(stdout, stderr, getenv)
	a.by, a.stdin = cmd, stdin
	switch cmd {
	case "run":
		if len(rest) >= 2 && rest[0] == thenShellFlag {
			a.env.ThenShell, rest = rest[1], rest[2:]
		}
		if len(rest) == 0 {
			fmt.Fprint(stderr, usage)
			return exitUsage
		}
		return a.env.Launch(a.reg.Get(rest[0]), rest[1:], self, stderr)
	case "start":
		return a.runCode(cmd, func() error { return a.start(rest) })
	case "send":
		return a.runCode(cmd, func() error { return a.sendCommand(rest, stdin) })
	case "read":
		return a.runCode(cmd, func() error { return a.readCommand(rest) })
	case "adopt":
		return a.runCode(cmd, func() error { return a.adopt(rest) })
	case "task":
		return a.taskCommand(rest)
	case "jobs":
		return a.runCode(cmd, func() error { return a.jobsCommand(rest) })
	case "job":
		return a.runCode(cmd, func() error { return a.jobCommand(rest) })
	case "schedule":
		return a.runCode(cmd, func() error { return a.scheduleCommand(rest, stdin, time.Now()) })
	case "procs":
		return a.runCode(cmd, func() error { return a.procsCommand(rest) })
	case "box":
		return a.runCode(cmd, func() error { return a.boxCommand(rest) })
	case "revive":
		if len(rest) != 2 {
			fmt.Fprint(stderr, usage)
			return exitUsage
		}
		return a.env.Revive(a.reg.Get(rest[0]), rest[1], self, stderr)
	case "subagents":
		return a.subagents(rest)
	case "limits":
		return a.runCode(cmd, func() error { return a.limits(rest) })
	case "dashboard":
		return a.dashboard(rest, stdin)
	case "tokens":
		return a.tokenReport(rest, time.Now())
	case "resume":
		return a.runCode(cmd, func() error { return a.resumeCommand(rest, stdin) })
	case "log":
		return a.logCommand(rest, time.Now())
	case "handoff":
		return a.handoffCommand(rest)
	case "compact":
		return a.runCode(cmd, func() error { return a.compact(rest) })
	case "clear":
		return a.runCode(cmd, func() error { return a.clearCommand(rest) })
	case "watch":
		return a.watch(rest)
	case "--version", "version":
		fmt.Fprintln(stdout, version)
		return 0
	case "-h", "--help", "help":
		fmt.Fprint(stdout, usage)
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	return a.runCode(cmd, func() error { return a.command(ctx, cmd, rest) })
}

// commandTimeout bounds a command's work, the time it waits on the user
// left out.
const commandTimeout = 30 * time.Second

func newApp(stdout, stderr io.Writer, getenv func(string) string) *app {
	a := &app{stdout: stdout, stderr: stderr, getenv: getenv, reg: Registry()}
	a.self, _ = os.Executable() // unknown: the name on PATH
	if a.self == "" {
		a.self = "tmux-agent"
	}
	a.logPath = logPathFor(getenv)
	a.events = events.Log{Dir: store.StateDir(getenv), Limit: events.Limit}
	a.debug = getenv("TMUX_AGENT_DEBUG") != ""
	a.tmux = &tmux.Client{Timeout: 2 * time.Second}
	a.core = &attention.Core{Tmux: a.tmux, Agents: a.reg.CommandNames(), Marks: marks(a.reg), Notify: a.spawnNotify, OwnerRuns: proc.OwnerRuns, Close: a.spawnClosing}
	a.env = &agent.Env{
		Tmux: a.tmux, Core: a.core, Registry: a.reg,
		Store:           &store.Store{Dir: store.StateDir(getenv), Log: a.logf},
		Pane:            getenv("TMUX_PANE"),
		Run:             agent.RunFromEnv(getenv),
		LockPath:        filepath.Join(store.RuntimeDir(getenv), "lock"),
		Fill:            a.spawnFill,
		Limits:          a.spawnLimits,
		Watcher:         a.spawnWatch,
		NotifyLeftover:  a.spawnNotifyLeftover,
		NotifySchedules: a.tellClosed,
		Getenv:          getenv,
		Log:             a.logf,
		Debug:           a.debugf,
		NotesDir:        filepath.Join(store.RuntimeDir(getenv), "agents"),
		Tools:           agentTools(usage),
		MoreTools:       jobgateTools,
		Emit:            a.emit,
	}
	a.core.ChangedGuard = "#{" + sidebar.OptOpen + "}"
	a.core.EventFormat = agent.EventFormat
	a.core.OnFlag = a.flagChanged
	a.core.OnLabel = a.labelChanged
	a.core.MoveStep = a.env.MoveStep
	a.core.ModelParts = a.reg.ModelParts
	a.core.Boxes = a.panelBoxes
	a.core.Jobs = a.panelJobs
	a.core.Schedules = a.panelSchedules
	a.core.Changed = func(ctx context.Context) {
		if err := a.reloadPanels(ctx); err != nil {
			a.logf("reload panels: %v", err)
		}
	}
	a.side = &sidebar.Sidebar{
		Tmux:     a.tmux,
		LockPath: filepath.Join(store.RuntimeDir(getenv), "sidebar.lock"),
		Command: func(client, origin string) string {
			return shell.Join([]string{a.self, "pick", client, origin})
		},
		Labels: attention.LabelLines,
		Trace:  a.tracef,
	}
	return a
}

func (a *app) command(ctx context.Context, cmd string, args []string) error {
	switch cmd {
	case "flag":
		return a.flag(ctx, args)
	case "report":
		return a.report(ctx, args)
	case "seen":
		return a.seen(ctx, args)
	case "status":
		return errors.Join(a.env.Sweep(ctx), a.core.Status(ctx))
	case "sweep":
		return a.sweep(ctx, args)
	case "borders":
		if len(args) != 1 {
			return errUsage
		}
		return a.core.Borders(ctx, args[0])
	case "renamed":
		return a.renamed(ctx, args)
	case "list":
		return a.list(ctx, args)
	case "rows":
		return a.rows(ctx)
	case "pick":
		if len(args) > 2 {
			return errUsage
		}
		return a.pick(ctx, first(args), first(args[min(1, len(args)):]))
	case "pick-rows":
		return a.pickRows(ctx, args)
	case "pick-key":
		return a.pickKey(ctx, args)
	case "popup":
		return a.popup(ctx, first(args))
	case "sidebar":
		return a.sidebar(ctx, args)
	case "kill-session":
		return a.killSession(ctx, args)
	case "close":
		return a.closeWindows(ctx, args)
	case "kill":
		return a.kill(ctx, args)
	case "jump":
		return a.jump(ctx, args)
	case "closing":
		return a.closingCommand(ctx, args)
	case "notify":
		if len(args) != 2 {
			return errUsage
		}
		return a.notify(ctx, args[0], attention.State(args[1]))
	case "shell-init":
		return a.shellInit(args)
	case "tmux-init":
		return a.tmuxInit(ctx)
	}
	return errUsage
}
