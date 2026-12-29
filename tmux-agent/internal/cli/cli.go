// Package cli is tmux-agent's command line: it wires the tmux client, the
// core, the agent layer and the adapters together, and runs a subcommand.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/influento/tmux-plugins/internal/applog"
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
	"github.com/influento/tmux-plugins/tmux-agent/internal/ui"
)

const usage = `usage:
  tmux-agent run [--then-shell SHELL] AGENT [ARGS...]
                                       start an agent through the launcher; then become
                                       SHELL, as a login shell
  tmux-agent start [--name NAME] [--cwd DIR | --repo NAME] [--session NAME] [--focus]
                   [--no-owner] [--timeout 30s] [--json] [--] AGENT [ARGS...]
                                       open a window (in the caller's session, in the
                                       background unless --focus) that runs the agent
                                       through the launcher, then a login shell; return
                                       once the agent's session started. Prints the
                                       pane, or with --json the pane, window, session
                                       and the agent's session. Run from an agent's
                                       pane, that pane owns the new agent (not with
                                       --no-owner): when its agent ends, the new one is
                                       flagged orphaned. --repo opens it in the git
                                       repository NAME in a group folder of the tmux
                                       option @agent_repo_root (ROOT/GROUP/NAME).
                                       Exit 3: a window NAME is open already; exit 4:
                                       --repo found no repository, or two
                   [--task ID --source S [--title T]]
                                       bind the window to a task, opened if new (a
                                       window NAME open already joins it too)
  tmux-agent send [--wait] [--timeout D] [--json] [--raw] [--start [--repo R]] TARGET [TEXT]
                                       type TEXT (else stdin) into the agent in TARGET (a
                                       pane, a window name, or SESSION:WINDOW), press
                                       Enter and wait for the agent to take it as its
                                       prompt; --wait prints its answer, the text of the
                                       turn's last message, once the turn ends. Text the
                                       input box takes as a command (/, !) needs --raw.
                                       An agent that works or waits on the user, or a
                                       draft in its input box, holds the text: it goes
                                       in once the agent idles at an empty box; without
                                       --wait send returns at once. --start starts the
                                       caller's own agent under the name TARGET when no
                                       agent has it, with no owner, in the caller's
                                       project folder or in repository R (as start's).
                                       Exit 3: the agent waits on the user (--wait); 4: no
                                       agent runs in TARGET; 5: the turn ended without an
                                       answer; 6: the agent took no prompt, or other
                                       text, or the held text was dropped; 130: interrupted
  tmux-agent clear [--timeout 10s] [--json] [TARGET]
                                       clear the conversation of the agent in TARGET (as
                                       send names it; the caller's by default) using its
                                       own built-in clear command, and wait until a fresh
                                       session is ready. Exit 3: the agent works, waits on
                                       the user, has a draft or is changing session; 4: no
                                       agent runs in TARGET; 6: the session did not clear
                                       in time; 130: interrupted
  tmux-agent adopt TARGET              make the caller's pane, where an agent runs, the
                                       owner of the agent in TARGET (as send names
                                       it), and clear its orphaned flag. Exit 4: no
                                       agent runs in TARGET
  tmux-agent read [--last N] [--json] TARGET
                                       the agent's last N answers (1), oldest first
  tmux-agent task end ID --source S [--close] [--json]
                                       forget a task; with --close, close its windows,
                                       the caller's own last (as close). Exit 4: no
                                       such task
  tmux-agent task list [--json]        the open tasks, their windows and roles
  tmux-agent jobs [--json] [TARGET]    active jobs across all agents (or one TARGET):
                                       native shells, monitors, timers, crons, and
                                       tmux-agent jobs
  tmux-agent job run [--target TARGET] [--name NAME] [--json] -- CMD [ARGS...]
                                       run CMD in the background owned by tmux-agent;
                                       survives a move and sends its exit and output to
                                       TARGET (the caller's pane by default)
  tmux-agent job watch [--target TARGET] [--name NAME] [--json] -- CMD [ARGS...]
                                       run a watcher whose stdout lines go to TARGET
  tmux-agent job give [--json] ID TARGET
                                       give a running tmux-agent job to another running
                                       agent (as send names it). Exit 4: no such job or
                                       no agent runs in TARGET
  tmux-agent job cancel [--json] ID    stop a running tmux-agent job. Exit 4: no such job
  tmux-agent schedule add --at TIME [--every E] [--to TARGET] [--json] [TEXT]
                                       give TEXT (else stdin) to the agent in TARGET (the
                                       caller's own by default) at TIME: HH:MM, tomorrow
                                       HH:MM, YYYY-MM-DD HH:MM, +30m, +24h or +3d. A
                                       closed agent's session is resumed for it. Use it
                                       for what must outlive your session; for a short
                                       wait within it, your own timer. --every repeats
                                       it from TIME on until rm: 30m, 2h, 1d, 2w or
                                       weekdays
                   --start AGENT [--name NAME] [--cwd DIR | --repo NAME]
                                       instead of --to: a new agent gets TEXT, in a
                                       window of its own, in your folder by default. It
                                       knows only TEXT
  tmux-agent schedule list [--json]    the open schedules
  tmux-agent schedule rm|run ID        remove a schedule, or give its prompt now
  tmux-agent procs [--all] [--json] [TARGET]
                                       non-agent processes running in agent boxes (live and
                                       detached); in a live box only those that left the
                                       agent's tree 60 s ago or more, with --all also the
                                       agent's own (tool calls, shells) and newer ones
  tmux-agent box kill [--json] BOX     stop every process in BOX (agent-<pid>.scope)
  tmux-agent box give [--json] SRC TARGET
                                       move non-agent processes from SRC (box or agent) into
                                       TARGET's box and tell TARGET what it now owns
  tmux-agent close [--json] NAME...    close every window with one of the names, in
                                       any session, the caller's own last; prints each.
                                       Run by its pane's agent, the caller's own window
                                       closes at the end of the agent's turn ("closing":
                                       "turn-end"); a turn that ends asking the user
                                       keeps it until the user saw it
  tmux-agent revive AGENT SESSION      resume a session through the launcher, as a
                                       restore types it; nothing when it is gone
  tmux-agent hook AGENT                handle one hook event (JSON on stdin)
  tmux-agent statusline AGENT          as the agent's status line command: take the
                                       context window and the usage limits from its input
                                       (JSON on stdin); prints nothing
  tmux-agent flag STATE [--reason TEXT] [--pane ID] [--owner CMD] [--quiet] [--failed]
                                       flag a pane: needs-you, done, working or clear;
                                       --failed marks a done flag as a failure;
                                       prints the previous state when it changed
  tmux-agent report --source NAME [--text TEXT] [--token KEY=VALUE]... [--ttl DURATION]
                    [--pane ID] [--clear]
                                       set what a source says about a pane: the panel
                                       shows TEXT (else the tokens' values) on the
                                       pane's second line; --ttl drops it after that
                                       long; --clear removes the source's label
  tmux-agent seen [PANE]               done → idle; run when a pane gets focus
  tmux-agent list [--json]             every pane, flagged first
  tmux-agent jump [--pane ID]          go to the next pane that needs you, else the next done
  tmux-agent pick [CLIENT [ORIGIN]]    pick a session, window or pane with fzf; the
                                       client shows each row as the cursor reaches it;
                                       the panel runs it, ORIGIN the pane it opened from
  tmux-agent popup [CLIENT]            open the panel, a pane at the left edge that
                                       follows the client, or close it
  tmux-agent sidebar ACTION [ARGS]     the panel's moves: go CLIENT TARGET, step CLIENT
                                       +|-|N (prefix n, p, 1-9), layout CLIENT NAME|next|
                                       previous (preset layouts), close CLIENT; for the
                                       hooks: follow, keep, reload
  tmux-agent pick-rows [--fzf [--open=KEY]] [QUERY]
                                       the rows pick lists in the tree: the windows whose
                                       session or window name holds every word of QUERY;
                                       --fzf takes the query, view and width from fzf,
                                       and --open=KEY shows that row's whole name and labels
  tmux-agent pick-key KEY [ARG]        what tab, resize or place CLIENT (the cursor to its
                                       window) does in the panel, as fzf actions
  tmux-agent kill TARGET               kill a picker row's session, window or pane,
                                       unless it ends the last session
  tmux-agent rows                      one line per session, its windows' flags inline
  tmux-agent kill-session NAME         kill a session, unless it is the last one
  tmux-agent status                    render the counts into @attention_status
  tmux-agent sweep [--window ID]       drop dead flags, sessions and titles; set the
                                       window's borders
  tmux-agent borders WINDOW            label lines on for a split window, off for one
                                       pane or a window with the panel
  tmux-agent renamed WINDOW [PANE]     give the window's agents its new name (the
                                       window-renamed and pane-focus-out hooks); with
                                       PANE, the pane the user left: its armed handoff
                                       looks again
  tmux-agent handoff undo [PANE]       take the pane (as send names it; the caller's
                                       by default) back to the session its last
                                       handoff left
  tmux-agent compact [--timeout 5m] [PANE]
                                       compact the context of the agent in the pane (as
                                       send names it; the caller's by default) its own
                                       way, and wait for the end; an agent with no way of
                                       its own moves to a new session. Exit 3: the agent
                                       works, waits on the user, has a draft or is
                                       changing session; 4: no agent runs in PANE; 6:
                                       the compaction did not end in time; 130:
                                       interrupted
  tmux-agent log [--window W] [--session ID] [--since 7d|Nh|YYYY-MM-DD|TIME|all] [--tail N] [--json] [--follow]
                                       what tmux-agent saw and did around the agents,
                                       oldest first: flags, sessions' starts and ends
                                       (with the transcript), sends, starts, closes,
                                       owners, tasks, moves, compactions, warm pings,
                                       renames and labels. No prompt or answer text.
                                       --session takes the start of an id. A line with
                                       no window takes its pane's last, and one with no
                                       session the pane's session; --json prints the
                                       lines as written, each with v, at and event.
                                       --since TIME takes RFC 3339, to the nanosecond.
                                       --tail N: the last N lines (0: none). --follow
                                       then prints each line as it is written, until
                                       SIGINT or SIGTERM (exit 0)
  tmux-agent shell-init SHELL [NAME...]  shell functions that start agents through run
  tmux-agent tmux-init                 set tmux-agent's hooks, at index [10], and the
                                       wheel over the status line, if not yours
  tmux-agent subagents scan            fill the records of ended subagents from each
                                       agent's own files: those from before tmux-agent
                                       kept records, and any whose end no hook told
  tmux-agent tokens [--since 7d|Nh|YYYY-MM-DD|all] [--by day|session|path|model|type|agent]
                  [--sort total|fresh|cache|output] [--path FOLDER] [--model NAME]
                  [--effort LEVEL|?] [--top N] [--flat] [--json]
                                       the tokens agents spent: fresh in (input and cache
                                       writes), cache reads, the hit rate (cache reads of
                                       all input) and output, and the model and effort
                                       with the most tokens (+ when there are others);
                                       --json has each row's models and efforts. By
                                       model, a row is one model at one effort. By
                                       session or path, a session lists under it the
                                       runs it started (claude -p), by title or folder,
                                       and its total with them; --flat gives each its
                                       own row. Days in order, other rows the most
                                       first. --path keeps what counts for FOLDER or
                                       below, --model the models whose name holds NAME,
                                       --effort what ran at LEVEL (? for unknown). It
                                       first reads what the transcripts gained
  tmux-agent tokens spenders [--since ...] [--path FOLDER] [--top N] [--json]
                                       the sessions that cost most, with their subagents
                                       and runs, and why: dollars at list price (not what
                                       a subscription pays; ? for a model without one),
                                       calls, the main agent's context, the hit rate,
                                       the shares of reads, writes, output, subagents and
                                       runs, and the idle returns
  tmux-agent tokens idle [--since ...] [--by day|session] [--top N] [--json]
                                       the calls that came back to a session after over
                                       an hour and wrote its context to the cache again
  tmux-agent tokens moves [--since ...] [--top N] [--json]
                                       each move and skip of auto-handoff: the minutes
                                       from the old session's last call to the pane's
                                       next prompt, and what the move cost against no
                                       move (the handoff turn and the new session's
                                       first write, against the old context read, or
                                       written again after its hour)
  tmux-agent tokens mark [TEXT [--at TIME]] [--json]
                                       note that from now, or from TIME (YYYY-MM-DD
                                       [HH:MM] or RFC 3339), you do TEXT; without TEXT,
                                       list the marks
  tmux-agent tokens scan               only that read; tmux-init runs it
  tmux-agent dashboard [--period 24h|7d|30d] [--agent all|NAME] [--json]
                                       where the agents' spend goes at list price, and
                                       when each plan runs out: runway, spend by day and
                                       repository, models, cache, context size, subagents
                                       and keep-warm, the sessions that cost most; each
                                       block ends with what its numbers call for. Keys:
                                       1 7 3 the period, a the agent, j k scroll, q quit;
                                       or click a period or an agent in the header. It
                                       shows the tallies at once, and reads what the
                                       transcripts gained then and each minute
  tmux-agent resume [--popup CLIENT] [--pane PANE] [--json]
                                       every agent's sessions of the last 7 days that do
                                       not run now, to search and resume: enter in a new
                                       window, ctrl-o in the pane when it is at a shell
                                       prompt. Starts on the repository of PANE (the
                                       caller's); tab shows all. With --popup, in a popup
                                       on CLIENT
  tmux-agent watch AGENT PANE PID     keep the pane's flags, title, labels and context
                                       share live while process PID runs; the hooks
                                       and tmux-init start it for agents without one
  tmux-agent subagents fill AGENT SESSION TRANSCRIPT ID...
                                       the same for a few subagents of one session,
                                       waiting for their files; the hooks run it
  tmux-agent limits AGENT [PID]        log how much of AGENT's limits is used, for an
                                       agent that tells it only when asked (agy); at
                                       most once in 5 min, once process PID exited.
                                       The hooks run it
  tmux-agent --version
`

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

// runHookJob runs a tmux hook command under hookjob.Run, recovering any panic
// during environment or log-path setup so the job still prints nothing, logs
// to the process's state folder, and exits 0.
func runHookJob(version, prog string, command []string, stdin io.Reader, resolveEnv func() func(string) string) (code int) {
	defer func() {
		if r := recover(); r != nil {
			writeLogf(logPathFor(os.Getenv), "tmux hook %s: panic: %v", strings.Join(command, " "), r)
			code = 0
		}
	}()
	getenv := resolveEnv()
	lp := logPathFor(getenv)
	return hookjob.Run(command, lp, func(out io.Writer) int {
		return runMain(version, append([]string{prog}, command...), stdin, out, out, getenv)
	}, func(line string) { writeLogf(lp, "%s", line) })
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

var errUsage = errors.New("usage")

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

// emit writes ev to the event log, with its time and the part that saw
// it, where it names none.
func (a *app) emit(ev events.Event) {
	if ev.At.IsZero() {
		ev.At = time.Now()
	}
	if ev.By == "" {
		ev.By = a.by
	}
	a.events.Append(ev)
}

// flagChanged writes the line of a change of a pane's flag.
func (a *app) flagChanged(fc attention.FlagChange) {
	ev := events.Event{Kind: events.FlagChanged, Pane: fc.Pane, From: fc.From, To: fc.To, Reason: fc.Reason}
	agent.EventInfo(fc.Info, &ev)
	if fc.Swept {
		ev.By = "sweep"
	}
	a.emit(ev)
}

// labelChanged writes the line of a change of a pane's label.
func (a *app) labelChanged(lc attention.LabelChange) {
	ev := events.Event{
		Kind: events.LabelChanged, Pane: lc.Pane, Source: lc.To.Source,
		From: lc.From.Shown(), To: lc.To.Shown(), Tokens: lc.To.Tokens,
	}
	agent.EventInfo(lc.Info, &ev)
	a.emit(ev)
}

// logLimit is the size at which the log moves to log.old: a day or more
// of hook events with TMUX_AGENT_DEBUG set.
const logLimit = 4 << 20

// logPathFor is the path of tmux-agent's log file under getenv's state folder.
func logPathFor(getenv func(string) string) string {
	return filepath.Join(store.StateDir(getenv), "log")
}

// writeLogf appends one timestamped line to path.
func writeLogf(path, format string, args ...any) {
	line := fmt.Sprintf("%s %d %s", time.Now().Format("2006-01-02T15:04:05.000Z07:00"), os.Getpid(), fmt.Sprintf(format, args...))
	applog.Append(path, logLimit, line)
}

// logf writes a line to the log: errors no caller can show, since the
// terminal or the hook's output belongs to the agent.
func (a *app) logf(format string, args ...any) {
	writeLogf(a.logPath, format, args...)
}

// printErr prints an error on the caller's terminal, as a line of
// tmux-agent's.
func (a *app) printErr(err error) {
	fmt.Fprintf(a.stderr, "tmux-agent %v\n", err)
}

// logErr writes an error to the log.
func (a *app) logErr(err error) {
	a.logf("%v", err)
}

// debugf writes a line to the log when TMUX_AGENT_DEBUG is set: each hook
// event and each change of the context share.
func (a *app) debugf(format string, args ...any) {
	if a.debug {
		a.logf(format, args...)
	}
}

// tracef writes a line to the log, always: each move of a client or a
// panel and why, each switch the panel's follow hook sees, and each place
// that moves the panel's cursor or rewrites .want. A run from fzf names
// fzf's last action ($FZF_ACTION): in a key's transform, the action before
// the key. Where to look when the client went somewhere on its own.
func (a *app) tracef(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	if ev := a.getenv("FZF_ACTION"); ev != "" {
		line += " [fzf after " + ev + "]"
	}
	a.logf("%s", line)
}

// spawn starts tmux-agent with args in its own session, with no terminal
// or pipes, so it outlives a hook and holds nothing open that the agent
// waits on. A goroutine waits for it: a hook exits first and leaves it to
// init, but the launcher lives on, and a child it never waited for would
// stay a zombie until its agent ends. The end of ctx does not stop it.
func (a *app) spawn(ctx context.Context, args ...string) {
	cmd := exec.CommandContext(context.WithoutCancel(ctx), a.self, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		a.logf("%s: %v", strings.Join(args, " "), err)
		return
	}
	go func() { _ = cmd.Wait() }() // its exit tells nothing: it logs its own errors
}

// spawnNotify starts the notifier for a flag and returns: it waits a moment
// and re-reads the flag, so a prompt that resolves at once stays quiet.
func (a *app) spawnNotify(pane string, s attention.State) {
	a.spawn(context.Background(), "notify", pane, string(s))
}

// spawnClosing starts `closing` for a pane whose turn ended: the caller
// can run in the window it closes. A hook's closing waits for the hook.
func (a *app) spawnClosing(pane string) {
	if a.hook {
		a.spawn(context.Background(), "closing", pane, strconv.Itoa(os.Getpid()))
		return
	}
	a.spawn(context.Background(), "closing", pane)
}

// spawnFill starts `subagents fill` for subagents that ended: it waits for
// their files, which the hook must not.
func (a *app) spawnFill(ag agent.Agent, sf agent.SessionFiles, ids []string) {
	a.spawn(context.Background(), append([]string{"subagents", "fill", ag.Name(), sf.Session, sf.Transcript}, ids...)...)
}

// spawnLimits starts `limits`: the ask of an agent's limits is slow. It
// waits for the hook to exit: until then it runs below the agent, and the
// agent it asks (agy usage) would count as a run of the turn's, holding
// the turn working.
func (a *app) spawnLimits(ag agent.Agent) {
	a.spawn(context.Background(), "limits", ag.Name(), strconv.Itoa(os.Getpid()))
}

// limits logs how much of an agent's limits is used (scan.Config.KeepLimits),
// once process pid, if any, exited.
func (a *app) limits(args []string) error {
	var pid int
	if len(args) == 2 {
		var err error
		if pid, err = strconv.Atoi(args[1]); err != nil {
			pid = -1
		}
		args = args[:1]
	}
	ag, ok := a.reg.Lookup(strings.Join(args, " "))
	if len(args) != 1 || !ok || pid < 0 {
		return errUsage
	}
	if pid > 0 {
		wait, cancel := context.WithTimeout(context.Background(), limitsHookWait)
		agent.WaitExit(wait, pid)
		cancel()
	}
	if err := a.env.Scan().KeepLimits(context.Background(), ag); err != nil {
		a.logf("limits %s: %v", ag.Name(), err)
		return err
	}
	return nil
}

// limitsHookWait is how long limits waits for the hook that started it.
const limitsHookWait = 30 * time.Second

// spawnScan starts `subagents scan`.
func (a *app) spawnScan(ctx context.Context) { a.spawn(ctx, "subagents", "scan") }

// spawnTokenScan starts `tokens scan`.
func (a *app) spawnTokenScan(ctx context.Context) { a.spawn(ctx, "tokens", "scan") }

// spawnWatch starts `watch` for an agent that runs without a watcher: it
// lives as long as the agent.
func (a *app) spawnWatch(ag agent.Agent, pane string, pid int) {
	a.spawn(context.Background(), "watch", ag.Name(), pane, strconv.Itoa(pid))
}

// watch follows the agent in a pane until the agent exits (Env.Watch).
func (a *app) watch(args []string) int {
	if len(args) != 3 {
		fmt.Fprint(a.stderr, usage)
		return exitUsage
	}
	ag, ok := a.reg.Lookup(args[0])
	pid, err := strconv.Atoi(args[2])
	if !ok || err != nil || pid <= 0 || !strings.HasPrefix(args[1], "%") {
		fmt.Fprint(a.stderr, usage)
		return exitUsage
	}
	a.env.Pane = args[1]
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer stop()
	if err := a.env.Watch(ctx, ag, pid); err != nil && !errors.Is(err, agent.ErrWatched) {
		fmt.Fprintf(a.stderr, "tmux-agent watch: %v\n", err)
		a.logf("watch %s: %v", args[1], err)
		return 1
	}
	return 0
}

// fillWait is how long a fill waits for the files of a subagent that
// ended to say so.
const fillWait = 30 * time.Second

// scanTimeout bounds a pass over every agent's files: the first one reads
// every subagent's history, gigabytes on a machine used for a while.
const scanTimeout = 30 * time.Minute

// subagents fills subagent records from the agents' files. It runs at a
// low priority: it reads much and nothing waits on it.
func (a *app) subagents(args []string) int {
	_ = syscall.Setpriority(syscall.PRIO_PROCESS, 0, 10) // best effort
	switch {
	case len(args) == 1 && args[0] == "scan":
		ctx, cancel := context.WithTimeout(context.Background(), scanTimeout)
		defer cancel()
		code := 0
		for _, ag := range a.reg.Agents() {
			n, err := a.env.Scan().ScanAllSubagents(ctx, ag)
			if err != nil {
				fmt.Fprintf(a.stderr, "tmux-agent subagents scan %s: %v\n", ag.Name(), err)
				code = 1
			}
			a.logf("subagents scan %s: %d filled", ag.Name(), n)
		}
		return code
	case len(args) >= 5 && args[0] == "fill":
		ag, ok := a.reg.Lookup(args[1])
		if !ok {
			fmt.Fprintf(a.stderr, "tmux-agent subagents fill: no agent %q\n", args[1])
			return 1
		}
		ctx, cancel := context.WithTimeout(context.Background(), fillWait+time.Minute)
		defer cancel()
		sf := agent.SessionFiles{Session: args[2], Transcript: args[3]}
		if _, err := a.env.Scan().ScanSubagents(ctx, ag, sf, args[4:], fillWait); err != nil {
			fmt.Fprintf(a.stderr, "tmux-agent subagents fill: %v\n", err)
			a.logf("subagents fill: %v", err)
			return 1
		}
		return 0
	}
	fmt.Fprint(a.stderr, usage)
	return exitUsage
}

// expandHome reads a leading ~ as the home folder.
func expandHome(p, home string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		return home + p[1:]
	}
	return p
}

// writeFileAtomic replaces path with data: a reader sees the old file or
// the new one, never a part.
func writeFileAtomic(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}

// fromAgentTimeout bounds an agent hook or statusline invocation,
// including reading the tmux server's environment.
const fromAgentTimeout = 4 * time.Second

// runFromAgent handles what an agent sends a command it runs itself: one hook
// event, or its status line's input. It writes nothing to stdout, which
// Claude Code adds to the model's context (a hook) or shows (a status
// line), but what a hook means to tell the agent (Env.Reply); never fails,
// since exit 2 from PreToolUse blocks the tool call; and gives up in time,
// since the agent waits. Setup (serverEnv and newApp) runs inside the
// recover and the deadline so a panic there cannot exit 2 and the server
// environment read shares the budget.
func runFromAgent(cmd string, args []string, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string) (code int) {
	reply := stdout
	if stdout == os.Stdout {
		if fd, _, errno := syscall.Syscall(syscall.SYS_FCNTL, 1, syscall.F_DUPFD_CLOEXEC, 0); errno == 0 {
			f := os.NewFile(fd, "stdout")
			defer func() { _ = f.Close() }() // the reply is written: nothing to do about an error
			reply = f
		}
		if devnull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0); err == nil {
			_ = syscall.Dup3(int(devnull.Fd()), 1, 0) // nothing can reach the agent through fd 1
			_ = devnull.Close()                       // fd 1 is its copy
		}
	}
	lp := logPathFor(os.Getenv)
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintf(stderr, "tmux-agent %s: panic: %v\n", cmd, r)
			writeLogf(lp, "%s panic: %v", cmd, r)
			code = 0
		}
	}()
	if len(args) != 1 {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), fromAgentTimeout)
	defer cancel()
	if getenv == nil {
		getenv = serverEnv(ctx, &tmux.Client{}, os.Getenv)
	}
	lp = logPathFor(getenv)
	a := newApp(io.Discard, stderr, getenv)
	a.by, a.stdin = cmd, stdin
	a.hook = cmd == "hook"
	payload, err := io.ReadAll(io.LimitReader(stdin, 64<<20))
	if err != nil {
		return 0
	}
	ag, ok := a.reg.Lookup(args[0])
	if !ok {
		return 0
	}
	apply := a.env.Status
	if cmd == "hook" {
		apply = a.env.Hook
		a.env.Reply = func(b []byte) { _, _ = reply.Write(b) } // the watcher checks that it arrived
	}
	if err := apply(ctx, ag, payload); err != nil {
		fmt.Fprintf(stderr, "tmux-agent %s %s: %v\n", cmd, args[0], err)
		a.logf("%s %s: %v", cmd, args[0], err)
	}
	return 0
}

// sweepAgents ends the sessions of agents gone without a word, clears the
// flags of turns the user cut short, raises the alarm for moves nobody
// follows, and counts the agents each agent started: no hook reports any of
// these. One that fails stops none of the others.
func (a *app) sweepAgents(ctx context.Context) error {
	return errors.Join(
		a.env.SweepAgents(ctx),
		a.env.SweepOwners(ctx),
		a.env.SweepTurns(ctx),
		a.env.SweepMoves(ctx),
		a.env.SweepNested(ctx),
	)
}

// pane is the pane a command is about: the one given, else the caller's.
func (a *app) pane(given string) (string, error) {
	if given != "" {
		return given, nil
	}
	if p := a.getenv("TMUX_PANE"); p != "" {
		return p, nil
	}
	return "", errors.New("no pane: pass one, or run inside tmux")
}

// targetArg is pane for a command's optional TARGET argument. An empty one
// (a script's unset variable) is an error, as the caller's own session must
// not be cleared or compacted by mistake.
func (a *app) targetArg(args []string) (string, error) {
	if len(args) > 0 && args[0] == "" {
		return "", errors.New("the target is empty")
	}
	return a.pane(first(args))
}

func (a *app) command(ctx context.Context, cmd string, args []string) error {
	switch cmd {
	case "flag":
		return a.flag(ctx, args)
	case "report":
		return a.report(ctx, args)
	case "seen":
		if len(args) > 1 {
			return errUsage
		}
		p, err := a.pane(first(args))
		if err != nil {
			return err
		}
		return errors.Join(a.sweepAgents(ctx), a.core.Seen(ctx, p))
	case "status":
		return errors.Join(a.sweepAgents(ctx), a.core.Status(ctx))
	case "sweep":
		return a.sweep(ctx, args)
	case "borders":
		if len(args) != 1 {
			return errUsage
		}
		return a.core.Borders(ctx, args[0])
	case "renamed":
		if len(args) != 1 && len(args) != 2 {
			return errUsage
		}
		if len(args) == 2 {
			a.env.LeftPane(args[1])
			if err := a.env.LeftAsking(ctx, args[1]); err != nil {
				return err
			}
		}
		err := errors.Join(a.env.Renamed(ctx, args[0]), a.env.RenamedOwners(ctx))
		if len(args) == 2 {
			// The user left a pane: no name changed. A name this gives the
			// window runs the window-renamed hook.
			return err
		}
		return errors.Join(err, a.reloadPanels(ctx))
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
		if len(args) != 1 {
			return errUsage
		}
		if err := a.evacuate(ctx, "="+args[0]+":"); err != nil {
			return err
		}
		return a.core.KillSession(ctx, args[0])
	case "close":
		return a.closeWindows(ctx, args)
	case "kill":
		if len(args) != 1 {
			return errUsage
		}
		if box, ok := strings.CutPrefix(args[0], "box:"); ok {
			return a.killBox(ctx, box, false)
		}
		if id, ok := strings.CutPrefix(args[0], attention.ScheduleKey); ok {
			return a.scheduleRemove(ctx, []string{id})
		}
		if err := a.evacuate(ctx, args[0]); err != nil {
			return err
		}
		return a.core.Kill(ctx, args[0])
	case "jump":
		return a.jump(ctx, args)
	case "closing":
		if len(args) != 1 && len(args) != 2 {
			return errUsage
		}
		if len(args) == 2 {
			pid, err := strconv.Atoi(args[1])
			if err != nil {
				return errUsage
			}
			wait, cancel := context.WithTimeout(ctx, closingWait)
			agent.WaitExit(wait, pid)
			cancel()
		}
		return a.closing(ctx, args[0])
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

func first(args []string) string {
	if len(args) == 0 {
		return ""
	}
	return args[0]
}

func (a *app) flag(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	state := args[0]
	fs := flag.NewFlagSet("flag", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	reason := fs.String("reason", "", "")
	paneArg := fs.String("pane", "", "")
	owner := fs.String("owner", "", "")
	quiet := fs.Bool("quiet", false, "")
	failed := fs.Bool("failed", false, "")
	if err := fs.Parse(args[1:]); err != nil || fs.NArg() > 0 {
		return errUsage
	}
	p, err := a.pane(*paneArg)
	if err != nil {
		return err
	}
	if state == "clear" {
		return a.core.Clear(ctx, p)
	}
	st, ok := attention.ParseState(state)
	if !ok {
		return errUsage
	}
	prev, changed, err := a.core.Set(ctx, p, attention.Flag{State: st, Reason: *reason, Owner: *owner, Quiet: *quiet, Failed: *failed})
	if err != nil {
		return err
	}
	if changed {
		fmt.Fprintln(a.stdout, prev.String())
	}
	return nil
}

// tokens collects --token KEY=VALUE flags.
type tokens map[string]string

func (t tokens) String() string { return "" }

func (t tokens) Set(v string) error {
	k, val, ok := strings.Cut(v, "=")
	if !ok {
		return errors.New("want KEY=VALUE")
	}
	t[k] = val
	return nil
}

// report sets or clears a source's label on a pane.
func (a *app) report(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("report", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	source := fs.String("source", "", "")
	text := fs.String("text", "", "")
	paneArg := fs.String("pane", "", "")
	ttl := fs.Duration("ttl", 0, "")
	unset := fs.Bool("clear", false, "")
	toks := tokens{}
	fs.Var(toks, "token", "")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 || *source == "" || *ttl < 0 {
		return errUsage
	}
	says := *text != "" || len(toks) > 0
	if says == *unset {
		return errUsage // a label, or --clear: one of the two
	}
	p, err := a.pane(*paneArg)
	if err != nil {
		return err
	}
	l := attention.Label{Source: *source}
	if says {
		l.Text, l.Tokens = *text, toks
		if len(toks) == 0 {
			l.Tokens = nil
		}
		if *ttl > 0 {
			l.Until = time.Now().Add(*ttl).Unix()
		}
	}
	return a.env.Report(ctx, p, l)
}

// sweep is what tmux runs when a pane closes: the window's borders, the
// flags of commands that are gone, and the sessions and titles of agents
// that are gone, in one call.
func (a *app) sweep(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("sweep", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	window := fs.String("window", "", "")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 {
		return errUsage
	}
	if *window != "" {
		if err := a.core.Borders(ctx, *window); err != nil {
			return err
		}
	} else {
		dropped, err := a.core.Sweep(ctx)
		if err != nil {
			return err
		}
		if dropped {
			if err := a.core.Status(ctx); err != nil {
				return err
			}
		}
	}
	return errors.Join(a.sweepAgents(ctx), a.env.SweepTitles(ctx))
}

// panesJSON is what `list --json` prints.
type panesJSON struct {
	Version int             `json:"version"`
	Panes   []attention.Row `json:"panes"`
}

func (a *app) list(ctx context.Context, args []string) error {
	asJSON := len(args) == 1 && args[0] == "--json"
	if len(args) > 0 && !asJSON {
		return errUsage
	}
	return errors.Join(a.sweepAgents(ctx), a.printList(ctx, asJSON))
}

func (a *app) printList(ctx context.Context, asJSON bool) error {
	rows, err := a.core.List(ctx)
	if err != nil {
		return err
	}
	if asJSON {
		if rows == nil {
			rows = []attention.Row{}
		}
		enc := json.NewEncoder(a.stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(panesJSON{Version: contractVersion, Panes: rows})
	}
	for _, r := range rows {
		fmt.Fprintf(a.stdout, "%d\t%s\t%s\t%s\t%s\t%s\t%s\n", r.Rank, r.Pane, r.Glyph, r.Window, r.Target, r.Detail, r.Age)
	}
	return nil
}

func (a *app) rows(ctx context.Context) error {
	rows, err := a.core.SessionRows(ctx)
	if err != nil {
		return err
	}
	for _, r := range rows {
		fmt.Fprintf(a.stdout, "%s\t%s\n", r.Session, r.Display)
	}
	return nil
}

// terminalTitle is the title tmux gives its terminal, "" when it sets none.
const terminalTitle = "#{?set-titles,#{T:set-titles-string},}"

func (a *app) jump(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("jump", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	paneArg := fs.String("pane", "", "")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 {
		return errUsage
	}
	if *paneArg == "" {
		swept := a.sweepAgents(ctx)
		a.tracef("jump: to the next pane that needs you")
		return errors.Join(swept, a.core.Jump(ctx))
	}
	a.tracef("jump: to %s", *paneArg)
	if err := a.core.GoTo(ctx, *paneArg); err != nil {
		return err
	}
	// The terminal itself, when a notification click brought us here.
	title, err := a.tmux.Output(ctx, "display-message", "-p", terminalTitle)
	if err != nil {
		return err
	}
	return ui.RaiseTerminal(ctx, a.getenv, title)
}

// notify is the notifier spawnNotify starts.
func (a *app) notify(ctx context.Context, pane string, s attention.State) error {
	ctx = context.WithoutCancel(ctx) // each step has a time of its own
	time.Sleep(time.Second)
	look, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	title, body, ok, err := a.core.Notification(look, pane, s)
	if err != nil || !ok {
		return err
	}
	// A notification with an action waits until it closes.
	wait, cancelWait := context.WithTimeout(ctx, time.Hour)
	defer cancelWait()
	clicked, err := ui.Notify(wait, title, body)
	if err != nil || !clicked {
		return err
	}
	jump, cancelJump := context.WithTimeout(ctx, 10*time.Second)
	defer cancelJump()
	return a.jump(jump, []string{"--pane", pane})
}
