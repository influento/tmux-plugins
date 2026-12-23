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
	"io/fs"
	"maps"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/influento/tmux-plugins/internal/applog"
	"github.com/influento/tmux-plugins/internal/hookjob"
	"github.com/influento/tmux-plugins/internal/lockfile"
	"github.com/influento/tmux-plugins/internal/shell"
	"github.com/influento/tmux-plugins/internal/tmux"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/agy"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/claude"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/events"
	"github.com/influento/tmux-plugins/tmux-agent/internal/sidebar"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
	"github.com/influento/tmux-plugins/tmux-agent/internal/tally"
	"github.com/influento/tmux-plugins/tmux-agent/internal/theme"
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
                                       the compaction did not end in time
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

// hookIndex is tmux-agent's slot in each tmux hook array; tmux-revive has
// [20]. Setting an index again replaces it.
const hookIndex = 10

// app is one run of the command.
type app struct {
	version string
	stdout  io.Writer
	stderr  io.Writer
	getenv  func(string) string
	reg     *agent.Registry
	tmux    *tmux.Client
	core    *attention.Core
	env     *agent.Env
	side    *sidebar.Sidebar
	self    string // the tmux-agent executable
	logPath string // the log; none when empty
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
		return 2
	}
	if args[0] == hookjob.Arg {
		a := newApp(version, io.Discard, io.Discard, os.Getenv)
		return hookjob.Run(args[1:], a.logPath, func(out io.Writer) int {
			return Main(version, append([]string{self[0]}, args[1:]...), stdin, out, out)
		}, func(line string) { a.logf("%s", line) })
	}
	a := newApp(version, stdout, stderr, serverEnv(context.Background(), &tmux.Client{}, os.Getenv))
	cmd, rest := args[0], args[1:]
	a.by = cmd
	switch cmd {
	case "hook":
		a.hook = true
		return a.fromAgent(cmd, rest, stdin, a.env.Hook)
	case "statusline":
		return a.fromAgent(cmd, rest, stdin, a.env.Status)
	case "run":
		if len(rest) >= 2 && rest[0] == thenShellFlag {
			a.env.ThenShell, rest = rest[1], rest[2:]
		}
		if len(rest) == 0 {
			fmt.Fprint(stderr, usage)
			return 2
		}
		a.env.Log, a.env.Debug = a.logf, a.debugf // the terminal belongs to the agent
		return a.env.Launch(a.reg.Get(rest[0]), rest[1:], self, stderr)
	case "start":
		return a.start(rest)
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
			return 2
		}
		a.env.Log, a.env.Debug = a.logf, a.debugf
		return a.env.Revive(a.reg.Get(rest[0]), rest[1], self, stderr)
	case "subagents":
		return a.subagents(rest)
	case "limits":
		return a.limits(rest)
	case "dashboard":
		return a.dashboard(rest, os.Stdin)
	case "tokens":
		return a.tokenReport(rest, time.Now())
	case "resume":
		return a.runCode(cmd, func() error { return a.resumeCommand(rest, os.Stdin) })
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
	err := a.command(ctx, cmd, rest)
	if errors.Is(err, errUsage) {
		fmt.Fprint(stderr, usage)
		return 2
	}
	if err != nil {
		fmt.Fprintf(stderr, "tmux-agent %s: %v\n", cmd, err)
		return 1
	}
	return 0
}

var errUsage = errors.New("usage")

// commandTimeout bounds a command's work, the time it waits on the user
// left out.
const commandTimeout = 30 * time.Second

func newApp(version string, stdout, stderr io.Writer, getenv func(string) string) *app {
	a := &app{version: version, stdout: stdout, stderr: stderr, getenv: getenv, reg: Registry()}
	a.self, _ = os.Executable() // unknown: the name on PATH
	if a.self == "" {
		a.self = "tmux-agent"
	}
	a.logPath = filepath.Join(store.StateDir(getenv), "log")
	a.events = events.Log{Dir: store.StateDir(getenv), Limit: events.Limit}
	a.debug = getenv("TMUX_AGENT_DEBUG") != ""
	a.tmux = &tmux.Client{Timeout: 2 * time.Second}
	a.core = &attention.Core{Tmux: a.tmux, Agents: a.reg.CommandNames(), Marks: marks(a.reg), Notify: a.spawnNotify, OwnerRuns: agent.OwnerRuns, Close: a.spawnClosing}
	a.env = &agent.Env{
		Tmux: a.tmux, Core: a.core, Registry: a.reg,
		Store:           &store.Store{Dir: store.StateDir(getenv)},
		Pane:            getenv("TMUX_PANE"),
		Run:             agent.RunFromEnv(getenv),
		LockPath:        filepath.Join(store.RuntimeDir(getenv), "lock"),
		Fill:            a.spawnFill,
		Limits:          a.spawnLimits,
		Watcher:         a.spawnWatch,
		NotifyLeftover:  a.spawnNotifyLeftover,
		NotifySchedules: a.tellClosed,
		Getenv:          getenv,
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
	ev := events.Event{Kind: events.LabelChanged, Pane: lc.Pane, Source: lc.To.Source,
		From: lc.From.Shown(), To: lc.To.Shown(), Tokens: lc.To.Tokens}
	agent.EventInfo(lc.Info, &ev)
	a.emit(ev)
}

// logLimit is the size at which the log moves to log.old: a day or more
// of hook events with TMUX_AGENT_DEBUG set.
const logLimit = 4 << 20

// logf writes a line to the log: errors no caller can show, since the
// terminal or the hook's output belongs to the agent.
func (a *app) logf(format string, args ...any) {
	if a.logPath == "" {
		return
	}
	line := fmt.Sprintf("%s %d %s", time.Now().Format("2006-01-02T15:04:05.000Z07:00"), os.Getpid(), fmt.Sprintf(format, args...))
	applog.Append(a.logPath, logLimit, line)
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
// stay a zombie until its agent ends.
func (a *app) spawn(args ...string) {
	cmd := exec.Command(a.self, args...)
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
	a.spawn("notify", pane, string(s))
}

// spawnClosing starts `closing` for a pane whose turn ended: the caller
// can run in the window it closes. A hook's closing waits for the hook.
func (a *app) spawnClosing(pane string) {
	if a.hook {
		a.spawn("closing", pane, strconv.Itoa(os.Getpid()))
		return
	}
	a.spawn("closing", pane)
}

// spawnFill starts `subagents fill` for subagents that ended: it waits for
// their files, which the hook must not.
func (a *app) spawnFill(ag agent.Agent, sf agent.SessionFiles, ids []string) {
	a.spawn(append([]string{"subagents", "fill", ag.Name(), sf.Session, sf.Transcript}, ids...)...)
}

// spawnLimits starts `limits`: the ask of an agent's limits is slow. It
// waits for the hook to exit: until then it runs below the agent, and the
// agent it asks (agy usage) would count as a run of the turn's, holding
// the turn working.
func (a *app) spawnLimits(ag agent.Agent) { a.spawn("limits", ag.Name(), strconv.Itoa(os.Getpid())) }

// limits logs how much of an agent's limits is used (Env.KeepLimits),
// once process pid, if any, exited.
func (a *app) limits(args []string) int {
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
		fmt.Fprint(a.stderr, usage)
		return 2
	}
	a.env.Log, a.env.Debug = a.logf, a.debugf
	if pid > 0 {
		wait, cancel := context.WithTimeout(context.Background(), limitsHookWait)
		agent.WaitExit(wait, pid)
		cancel()
	}
	if err := a.env.KeepLimits(context.Background(), ag); err != nil {
		fmt.Fprintf(a.stderr, "tmux-agent limits: %v\n", err)
		a.logf("limits %s: %v", ag.Name(), err)
		return 1
	}
	return 0
}

// limitsHookWait is how long limits waits for the hook that started it.
const limitsHookWait = 30 * time.Second

// spawnScan starts `subagents scan`.
func (a *app) spawnScan() { a.spawn("subagents", "scan") }

// spawnTokenScan starts `tokens scan`.
func (a *app) spawnTokenScan() { a.spawn("tokens", "scan") }

// spawnWatch starts `watch` for an agent that runs without a watcher: it
// lives as long as the agent.
func (a *app) spawnWatch(ag agent.Agent, pane string, pid int) {
	a.spawn("watch", ag.Name(), pane, strconv.Itoa(pid))
}

// watch follows the agent in a pane until the agent exits (Env.Watch).
func (a *app) watch(args []string) int {
	if len(args) != 3 {
		fmt.Fprint(a.stderr, usage)
		return 2
	}
	ag, ok := a.reg.Lookup(args[0])
	pid, err := strconv.Atoi(args[2])
	if !ok || err != nil || pid <= 0 || !strings.HasPrefix(args[1], "%") {
		fmt.Fprint(a.stderr, usage)
		return 2
	}
	a.env.Log, a.env.Debug = a.logf, a.debugf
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
	a.env.Log, a.env.Debug = a.logf, a.debugf
	switch {
	case len(args) == 1 && args[0] == "scan":
		ctx, cancel := context.WithTimeout(context.Background(), scanTimeout)
		defer cancel()
		code := 0
		for _, ag := range a.reg.Agents() {
			n, err := a.env.ScanAllSubagents(ctx, ag, a.getenv)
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
		if _, err := a.env.ScanSubagents(ctx, ag, sf, args[4:], fillWait); err != nil {
			fmt.Fprintf(a.stderr, "tmux-agent subagents fill: %v\n", err)
			a.logf("subagents fill: %v", err)
			return 1
		}
		return 0
	}
	fmt.Fprint(a.stderr, usage)
	return 2
}

// tokenReport brings the token tallies up to date and, unless it runs as
// `tokens scan`, prints what agents spent since a time, by a grouping.
// `tokens mark` only notes or lists marks.
func (a *app) tokenReport(args []string, now time.Time) int {
	fs := flag.NewFlagSet("tokens", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	sinceArg := fs.String("since", "7d", "")
	by := fs.String("by", "day", "")
	top := fs.Int("top", 20, "")
	sortBy := fs.String("sort", "total", "")
	flat := fs.Bool("flat", false, "")
	path := fs.String("path", "", "")
	model := fs.String("model", "", "")
	effort := fs.String("effort", "", "")
	asJSON := fs.Bool("json", false, "")
	if len(args) > 0 && args[0] == "mark" {
		return a.runCode("tokens mark", func() error { return a.mark(args[1:], now) })
	}
	if len(args) == 1 && args[0] == "scan" {
		_ = syscall.Setpriority(syscall.PRIO_PROCESS, 0, 10) // best effort
		return a.scanTokens(false)
	}
	if len(args) > 0 && args[0] == "moves" {
		return a.moveReport(args[1:], now)
	}
	if len(args) > 0 && (args[0] == "spenders" || args[0] == "idle") {
		return a.spendReport(args[0], args[1:], now)
	}
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 || *top < 0 || !slices.Contains(tally.Bys, *by) || tally.Sorts[*sortBy] == nil {
		fmt.Fprint(a.stderr, usage)
		return 2
	}
	since, err := tally.Since(*sinceArg, now, time.Local)
	if err != nil {
		fmt.Fprintf(a.stderr, "tmux-agent tokens: %v\n", err)
		return 2
	}
	code := a.scanTokens(true) // a failed read leaves the tallies as they were
	d, err := a.tokenData()
	if err == nil {
		var r tally.Report
		o := tally.Options{Since: since, By: *by, Sort: *sortBy, Loc: time.Local, Flat: *flat, Path: *path, Model: *model, Effort: *effort}
		if o.Path != "" {
			if o.Path, err = filepath.Abs(expandHome(o.Path, a.getenv("HOME"))); err != nil {
				fmt.Fprintf(a.stderr, "tmux-agent tokens: %v\n", err)
				return 2
			}
		}
		if r, err = tally.Group(d.Entries, o); err == nil {
			if *asJSON {
				err = r.WriteJSON(a.stdout)
			} else {
				err = r.WriteTable(a.stdout, *top)
			}
		}
	}
	if err != nil {
		fmt.Fprintf(a.stderr, "tmux-agent tokens: %v\n", err)
		return 1
	}
	return code
}

// tokenData reads what the store knows of what the agents spent.
func (a *app) tokenData() (tally.Data, error) {
	var names []string
	for _, ag := range a.reg.Agents() {
		names = append(names, ag.Name())
	}
	return tally.Load(a.env.Store, names, tally.Attribution{Owner: a.runOwner, Home: a.getenv("HOME")})
}

// spendReport prints `tokens spenders` or `tokens idle`: what sessions cost
// at list price, and the returns to a cold cache.
func (a *app) spendReport(name string, args []string, now time.Time) int {
	fs := flag.NewFlagSet("tokens "+name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	since := fs.String("since", "7d", "")
	top := fs.Int("top", 20, "")
	asJSON := fs.Bool("json", false, "")
	o := tally.Options{Loc: time.Local}
	if name == "idle" {
		fs.StringVar(&o.By, "by", "day", "")
	} else {
		fs.StringVar(&o.Path, "path", "", "")
	}
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 || *top < 0 || name == "idle" && !slices.Contains(tally.IdleBys, o.By) {
		fmt.Fprint(a.stderr, usage)
		return 2
	}
	fail := func(code int, err error) int {
		fmt.Fprintf(a.stderr, "tmux-agent tokens %s: %v\n", name, err)
		return code
	}
	var err error
	if o.Since, err = tally.Since(*since, now, time.Local); err != nil {
		return fail(2, err)
	}
	if o.Path != "" {
		if o.Path, err = filepath.Abs(expandHome(o.Path, a.getenv("HOME"))); err != nil {
			return fail(2, err)
		}
	}
	code := a.scanTokens(true) // a failed read leaves the tallies as they were
	d, err := a.tokenData()
	if err != nil {
		return fail(1, err)
	}
	var r interface {
		WriteJSON(w io.Writer) error
		WriteTable(w io.Writer, top int) error
	}
	if name == "idle" {
		r = tally.IdleReturns(d, o, a.price)
	} else {
		r = tally.Spenders(d, o, a.price)
	}
	if *asJSON {
		err = r.WriteJSON(a.stdout)
	} else {
		err = r.WriteTable(a.stdout, *top)
	}
	if err != nil {
		return fail(1, err)
	}
	return code
}

// moveReport prints `tokens moves`: each move and skip of auto-handoff,
// and what it cost against no move.
func (a *app) moveReport(args []string, now time.Time) int {
	fs := flag.NewFlagSet("tokens moves", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	sinceArg := fs.String("since", "7d", "")
	top := fs.Int("top", 20, "")
	asJSON := fs.Bool("json", false, "")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 || *top < 0 {
		fmt.Fprint(a.stderr, usage)
		return 2
	}
	fail := func(code int, err error) int {
		fmt.Fprintf(a.stderr, "tmux-agent tokens moves: %v\n", err)
		return code
	}
	since, err := tally.Since(*sinceArg, now, time.Local)
	if err != nil {
		return fail(2, err)
	}
	a.env.Log, a.env.Debug = a.logf, a.debugf
	d := tally.MoveData{Calls: map[string][]tally.MoveCall{}, Turns: map[string]tally.MoveTurn{}, Names: map[string]string{}}
	for _, ag := range a.reg.Agents() {
		one, err := a.env.MoveData(ag)
		if err != nil {
			return fail(1, err)
		}
		d.Log = append(d.Log, one.Log...)
		maps.Copy(d.Calls, one.Calls)
		maps.Copy(d.Turns, one.Turns)
		maps.Copy(d.Names, one.Names)
	}
	slices.SortStableFunc(d.Log, func(x, y store.Handoff) int { return x.At.Compare(y.At) })
	code := a.scanTokens(true) // the titles; a failed read leaves them as they were
	td, err := a.tokenData()
	if err != nil {
		return fail(1, err)
	}
	titles := map[string]string{}
	for _, c := range td.Calls {
		titles[c.Session.Session] = c.Session.Title
	}
	d.Title = func(session string) string { return titles[session] }
	r := tally.Moves(d, since, a.price)
	if *asJSON {
		err = r.WriteJSON(a.stdout)
	} else {
		err = r.WriteTable(a.stdout, *top)
	}
	if err != nil {
		return fail(1, err)
	}
	return code
}

// price tells the list price of an agent's model, for the agents that tell.
func (a *app) price(name, model string) (tally.Price, bool) {
	if p, ok := a.reg.Get(name).(agent.Pricer); ok {
		return p.Price(model)
	}
	return tally.Price{}, false
}

// expandHome reads a leading ~ as the home folder.
func expandHome(p, home string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		return home + p[1:]
	}
	return p
}

// runOwner names the session whose folder holds a run's, for the agents
// that tell.
func (a *app) runOwner(name, cwd string) string {
	if ro, ok := a.reg.Get(name).(agent.RunOwner); ok {
		return ro.RunOwner(cwd)
	}
	return ""
}

// scanTokens brings every agent's token tallies up to date. One pass runs
// at a time: a first one reads every transcript, and each tmux-init starts
// one. With wait, a pass waits for the one that runs, then reads what is
// left; without, it leaves the work to that one.
func (a *app) scanTokens(wait bool) int {
	a.env.Log, a.env.Debug = a.logf, a.debugf
	ctx, cancel := context.WithTimeout(context.Background(), scanTimeout)
	defer cancel()
	lock := filepath.Join(store.RuntimeDir(a.getenv), "tokens.lock")
	var unlock func()
	var err error
	if wait {
		unlock, err = lockfile.Lock(ctx, lock)
	} else {
		var ok bool
		if unlock, ok, err = lockfile.TryLock(lock); err == nil && !ok {
			a.logf("tokens scan: another pass runs")
			return 0
		}
	}
	if err != nil {
		fmt.Fprintf(a.stderr, "tmux-agent tokens scan: %v\n", err)
		return 1
	}
	defer unlock()
	code := 0
	if err := agent.PruneNotes(a.env.NotesDir); err != nil {
		a.logf("prune notes: %v", err)
	}
	for _, ag := range a.reg.Agents() {
		if wait { // tmux-init starts a subagents scan beside this one
			if _, err := a.env.ScanAllSubagents(ctx, ag, a.getenv); err != nil {
				fmt.Fprintf(a.stderr, "tmux-agent tokens: subagents of %s: %v\n", ag.Name(), err)
				code = 1
			}
		}
		n, err := a.env.ScanUsage(ctx, ag, a.getenv)
		if err != nil {
			fmt.Fprintf(a.stderr, "tmux-agent tokens scan %s: %v\n", ag.Name(), err)
			code = 1
		}
		a.logf("tokens scan %s: %d read", ag.Name(), n)
	}
	return code
}

// fromAgent handles what an agent sends a command it runs itself: one hook
// event, or its status line's input. It writes nothing to stdout, which
// Claude Code adds to the model's context (a hook) or shows (a status
// line), but what a hook means to tell the agent (Env.Reply); never fails, since exit 2 from PreToolUse blocks the tool call; and gives
// up in time, since the agent waits.
func (a *app) fromAgent(cmd string, args []string, stdin io.Reader, apply func(context.Context, agent.Agent, []byte) error) (code int) {
	reply := a.stdout
	if fd, _, errno := syscall.Syscall(syscall.SYS_FCNTL, 1, syscall.F_DUPFD_CLOEXEC, 0); errno == 0 && a.stdout == os.Stdout {
		f := os.NewFile(fd, "stdout")
		defer f.Close()
		reply = f
	}
	if devnull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0); err == nil {
		_ = syscall.Dup3(int(devnull.Fd()), 1, 0) // nothing can reach the agent through fd 1
		devnull.Close()
	}
	a.stdout = io.Discard
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintf(a.stderr, "tmux-agent %s: panic: %v\n", cmd, r)
			a.logf("%s panic: %v", cmd, r)
			code = 0
		}
	}()
	if len(args) != 1 {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	payload, err := io.ReadAll(io.LimitReader(stdin, 64<<20))
	if err != nil {
		return 0
	}
	ag, ok := a.reg.Lookup(args[0])
	if !ok {
		return 0
	}
	a.env.Log, a.env.Debug = a.logf, a.debugf
	if cmd == "hook" {
		a.env.Reply = func(b []byte) { _, _ = reply.Write(b) } // the watcher checks that it arrived
	}
	if err := apply(ctx, ag, payload); err != nil {
		fmt.Fprintf(a.stderr, "tmux-agent %s %s: %v\n", cmd, args[0], err)
		a.logf("%s %s: %v", cmd, args[0], err)
	}
	return 0
}

// sweepAgents ends the sessions of agents gone without a word, clears the
// flags of turns the user cut short, raises the alarm for moves nobody
// follows, and counts the agents each agent started: no hook reports any of
// these.
func (a *app) sweepAgents(ctx context.Context) error {
	if err := a.env.SweepAgents(ctx); err != nil {
		return err
	}
	if err := a.env.SweepOwners(ctx); err != nil {
		return err
	}
	if err := a.env.SweepTurns(ctx); err != nil {
		return err
	}
	if err := a.env.SweepMoves(ctx); err != nil {
		return err
	}
	return a.env.SweepNested(ctx)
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
		if err := a.sweepAgents(ctx); err != nil {
			return err
		}
		return a.core.Seen(ctx, p)
	case "status":
		if err := a.sweepAgents(ctx); err != nil {
			return err
		}
		return a.core.Status(ctx)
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
			return a.boxKillCommand([]string{box})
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
		return a.notify(args[0], attention.State(args[1]))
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
	clear := fs.Bool("clear", false, "")
	toks := tokens{}
	fs.Var(toks, "token", "")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 || *source == "" || *ttl < 0 {
		return errUsage
	}
	says := *text != "" || len(toks) > 0
	if says == *clear {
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
	if err := a.sweepAgents(ctx); err != nil {
		return err
	}
	return a.env.SweepTitles(ctx)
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
	if err := a.sweepAgents(ctx); err != nil {
		return err
	}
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

// panelOf reads the panel's state from the variables fzf sets: the view,
// the query, and the width.
func (a *app) panelOf() attention.Panel {
	st := ui.ParsePanelState(a.getenv("FZF_HEADER_LABEL"))
	p := attention.Panel{View: st.View, Width: ui.PanelWidth - 1}
	p.Words = attention.QueryWords(a.getenv("FZF_QUERY"))
	if cols, err := strconv.Atoi(a.getenv("FZF_COLUMNS")); err == nil && cols > 1 {
		p.Width = cols - 1
	}
	return p
}

// pickRows prints the panel's rows that match the query, for its search,
// its reloads and a look from the shell. With --fzf they are for fzf: the
// query, the view and the width come from the
// variables fzf sets, and each row ends in a NUL, as a row can have two
// lines or more. The row with key KEY of --open=KEY opens, else the row
// open in the rows fzf shows.
func (a *app) pickRows(ctx context.Context, args []string) error {
	p := attention.Panel{View: attention.TreeView, Width: ui.PanelWidth - 1}
	end := "\n"
	var open []string
	query := strings.Join(args, " ")
	if len(args) > 0 && args[0] == "--fzf" {
		// A reload's sender names its command line, and an agent's
		// launcher sends from the release it started with: an argument
		// this release does not know (v0.3.10's --place CLIENT) still
		// prints the rows. fzf shows a reload that prints none as an
		// empty panel until the next one.
		open = a.openNoted()
		p = a.panelOf()
		query = a.getenv("FZF_QUERY")
		end = "\x00"
		for _, arg := range args[1:] {
			if key, ok := strings.CutPrefix(arg, "--open="); ok {
				open = []string{key}
				if query == "" && a.showNoted(p, key) {
					return nil
				}
			}
		}
	} else {
		p.Words = attention.QueryWords(query)
	}
	a.core.Changed = nil // see pickKey
	rows, next, err := a.core.PickRowsNext(ctx, p)
	if err != nil {
		return err
	}
	openKey(rows, open...)
	for _, l := range ui.PickLines(rows, query) {
		fmt.Fprint(a.stdout, l+end)
	}
	if end == "\x00" {
		a.tellTick(next)
		a.notePlace(p, query, rows)
	}
	return nil
}

// openKey opens one row: the first whose own key is the first of keys
// that is one, else the first that one of keys names. A split window's
// row is keyed by the window's id, which also names the row of the
// window's one busy pane.
func openKey(rows []attention.PickRow, keys ...string) {
	at := -1
	for _, k := range keys {
		if at = slices.IndexFunc(rows, func(r attention.PickRow) bool { return k != "" && r.Key == k }); at >= 0 {
			break
		}
	}
	if at < 0 {
		at = slices.IndexFunc(rows, func(r attention.PickRow) bool { return slices.ContainsFunc(keys, r.Named) })
	}
	for i := range rows {
		rows[i].Open = i == at
	}
}

// openNoted are the keys of the row open in the rows notePlace noted
// last, its own and the others that name it: the key it has can change
// while it stays the row (a split window's row with one busy pane left, a
// task's that stands for another pane); none for none. A row a move or
// place asked open (.open) that the open row is not comes first: fzf
// killed the reload that opened it for this one.
func (a *app) openNoted() []string {
	noted := a.noted()
	open := slices.IndexFunc(noted, func(r placeRow) bool { return r.Open })
	keys := func(i int) []string { return append([]string{noted[i].Key}, noted[i].Keys...) }
	if asked := a.askedOpen(); asked != "" && (open < 0 || !slices.Contains(keys(open), asked)) {
		if i := slices.IndexFunc(noted, func(r placeRow) bool { return r.Label == "" && r.Key == asked }); i >= 0 {
			return keys(i)
		}
	}
	if open < 0 {
		return nil
	}
	return keys(open)
}

// askedOpen is the key of the row a move or place asked open last, from
// the panel's .open file; "" for none.
func (a *app) askedOpen() string {
	path := a.panelSocket(a.getenv("TMUX_PANE"), ".open")
	if path == "" {
		return ""
	}
	data, _ := os.ReadFile(path) // none, or a move's write under way: the open row then
	return string(data)
}

// noteOpen notes key as the row place asks open, before its reload.
func (a *app) noteOpen(key string) { a.noteOpenIn(a.getenv("TMUX_PANE"), key) }

func (a *app) noteOpenIn(pane, key string) {
	path := a.panelSocket(pane, ".open")
	if path == "" {
		return
	}
	if err := writeFileAtomic(path, []byte(key)); err != nil {
		a.logf("pick-key place: %v", err)
	}
}

// showNoted prints the rows notePlace noted last with the row of key open, and
// reports whether it did: they must be the panel p's, and one be key's own.
// A move opens another row of those fzf shows, and a read then waits for
// tmux, which is busy with the move's switch. The place at their result reads
// the rows again: a reload for a change can have been killed for this one.
func (a *app) showNoted(p attention.Panel, key string) bool {
	n := a.notedRows()
	at := slices.IndexFunc(n.Rows, func(r placeRow) bool { return r.Label == "" && r.Key == key })
	if at < 0 || n.View != p.View || n.Width != p.Width || n.Query != "" {
		return false
	}
	var out strings.Builder
	for i := range n.Rows {
		r := &n.Rows[i]
		r.Open = i == at
		line := r.Line
		if r.Open {
			line = r.OpenLine
		}
		out.WriteString(line + "\x00")
	}
	n.Again = true
	a.writeNoted(n) // first: place reads them once fzf has the rows
	fmt.Fprint(a.stdout, out.String())
	return true
}

// noted are the rows notePlace noted last; none when it noted none.
func (a *app) noted() []placeRow { return a.notedRows().Rows }

func (a *app) notedRows() placeRows { return a.notedRowsIn(a.getenv("TMUX_PANE")) }

func (a *app) notedRowsIn(pane string) placeRows {
	path := a.panelSocket(pane, ".place")
	if path == "" {
		return placeRows{}
	}
	data, err := os.ReadFile(path)
	var n placeRows
	if err != nil || json.Unmarshal(data, &n) != nil {
		return placeRows{}
	}
	return n
}

// placeRow is what pick-key place needs of a row fzf shows.
type placeRow struct {
	Target, Session, Label, Key string
	Also, Keys                  []string `json:",omitempty"`
	Open                        bool     `json:",omitempty"`
	Line, OpenLine              string   // for fzf, closed and open
}

// placeRows are the rows of the panel's .place file, and what they were
// read for.
type placeRows struct {
	View  attention.View
	Width int
	Query string `json:",omitempty"`
	Again bool   // showNoted printed them: place reads them again
	Rows  []placeRow
}

// notePlace keeps the rows fzf is about to show, for pick-key place: rows
// read again later can differ, and a cursor put on another row takes the
// client there. The client's window place reads itself: one read now can
// be from before a move's switch.
func (a *app) notePlace(p attention.Panel, query string, rows []attention.PickRow) {
	n := placeRows{View: p.View, Width: p.Width, Query: query, Rows: make([]placeRow, len(rows))}
	closed, open := slices.Clone(rows), slices.Clone(rows)
	for i, r := range rows {
		closed[i].Open, open[i].Open = false, true
		n.Rows[i] = placeRow{Target: r.Target, Session: r.Session, Label: r.Label, Key: r.Key, Also: r.Also, Keys: r.Keys, Open: r.Open}
	}
	closedLines, openLines := ui.PickLines(closed, ""), ui.PickLines(open, "")
	for i := range n.Rows {
		n.Rows[i].Line, n.Rows[i].OpenLine = closedLines[i], openLines[i]
	}
	a.writeNoted(n)
}

func (a *app) writeNoted(n placeRows) {
	path := a.panelSocket(a.getenv("TMUX_PANE"), ".place")
	if path == "" {
		return
	}
	data, err := json.Marshal(n)
	if err == nil {
		err = writeFileAtomic(path, data)
	}
	if err != nil {
		_ = os.Remove(path) // none is better than an old one
		a.logf("pick-rows: %v", err)
	}
}

// goWanted is the panel's go in the background, which its keys start
// when none runs (the .going folder is there while one runs): it takes
// the client to the row the keys noted last in .want, and again while
// they note another. It notes in .gone each row it is done with, taken
// or given up on an error: a row in .want that is not in .gone is on its
// way. Before it ends it removes .going, then looks once more: a key
// that found the folder there noted its row before, and started no go.
func (a *app) goWanted(ctx context.Context, client string) error {
	pane := a.getenv("TMUX_PANE")
	want, gone, going := a.panelSocket(pane, ".want"), a.panelSocket(pane, ".gone"), a.panelSocket(pane, ".going")
	if want == "" {
		return nil
	}
	read := func() string {
		data, _ := os.ReadFile(want) // none, or a key's write under way: the next look sees it
		return string(data)
	}
	// A row in .gone is done: place notes the client's own row in both
	// files, and a client moved on since must stay where it went. A go
	// that takes a row first removes .gone: a key back to the row in it,
	// pressed during the go, is a move on its way, not one done.
	saw := "" // what pending read in .want
	pending := func() string {
		g, _ := os.ReadFile(gone) // none: no go took a row yet
		if saw = read(); saw == "" || saw == string(g) {
			return ""
		}
		if attention.NoPlace(saw) {
			// A detached box or a schedule has no live pane to switch to on
			// cursor move; mark it done so place keeps the cursor on it.
			_ = writeFileAtomic(gone, []byte(saw))
			return ""
		}
		_ = os.Remove(gone)
		saw = read()
		if saw == "" || saw == string(g) { // a key meanwhile, back to the row done
			if err := writeFileAtomic(gone, g); err != nil {
				a.logf("sidebar go: %v", err)
			}
			return ""
		}
		return saw
	}
	owned := going // .going while this go holds it
	defer func() {
		if owned != "" {
			_ = os.Remove(owned)
		}
	}()
	for ctx.Err() == nil {
		target, moved, err := a.side.GoWant(ctx, client, pending)
		if target == "" && err == nil {
			// Nothing on its way: .gone has it already, or a key's write
			// is under way, whose row the next read sees.
			target = saw
		} else {
			done := target
			if err != nil {
				done = read()
			}
			if werr := writeFileAtomic(gone, []byte(done)); err == nil {
				err = werr
			}
		}
		a.debugf("sidebar go %s to %q, moved %v, FZF_ACTION %q", client, target, moved, a.getenv("FZF_ACTION"))
		if err == nil && moved {
			err = a.seenOn(ctx, client)
		}
		if err != nil {
			return err
		}
		if read() != target {
			continue
		}
		if err := os.Remove(going); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		owned = ""
		if read() == target {
			return nil
		}
		if os.Mkdir(going, 0o700) != nil {
			return nil // a key started another go, which takes the row
		}
		owned = going
	}
	_ = writeFileAtomic(gone, []byte(read())) // given up: ctx's error tells
	return ctx.Err()
}

// placeRow is the row, from 1, place puts the panel's cursor on: the row
// the keys noted last while a go to it is on its way (.gone is not that
// row) or the client shows its window; else the row of
// the client's window, which the client went to some other way.
// The keys then note that row.
//
// It reads .want, then .gone, then the window: fzf runs no key during
// place, but a go can end. One noted in .gone has switched the client.
func (a *app) placeRow(ctx context.Context, rows []attention.PickRow, client string) (int, error) {
	pane := a.getenv("TMUX_PANE")
	path, gonePath := a.panelSocket(pane, ".want"), a.panelSocket(pane, ".gone")
	want, gone, going := "", "", false
	if data, err := os.ReadFile(path); err == nil && len(data) > 0 {
		want = string(data)
		data, _ := os.ReadFile(gonePath) // none: no go took a row yet
		gone = string(data)
	}
	_, here, err := a.where(ctx, client)
	if err != nil {
		return 0, err
	}
	// A place that moves the cursor goes to the trace, with what it read.
	trace := func(pos int, why string) {
		if strconv.Itoa(pos) != a.getenv("FZF_POS") || rows[pos-1].Key != want {
			a.tracef("place: client on %s, cursor row %s → %d %s: %s (.want %q, .gone %q, a go running %v)",
				here, a.getenv("FZF_POS"), pos, rows[pos-1].Target, why, want, gone, going)
		}
	}
	if want != "" {
		if i := slices.IndexFunc(rows, func(r attention.PickRow) bool { return !r.IsLabel() && r.Named(want) }); i >= 0 {
			_, err := os.Stat(a.panelSocket(pane, ".going"))
			going = err == nil
			// Not .going, which a go removes a moment before it looks
			// at .want once more and takes it again.
			if gone != want {
				trace(i+1, "the row in .want, a go on its way")
				return i + 1, nil
			}
			if attention.NoPlace(want) {
				trace(i+1, "the detached box or schedule row in .want")
				return i + 1, nil
			}
			win, err := a.tmux.Output(ctx, "display-message", "-p", "-t", want, "=#{session_name}:#{window_index}")
			if err == nil && win == here {
				trace(i+1, "the row in .want, where the client is")
				return i + 1, nil
			}
		}
	}
	pos := startRow(rows, here)
	if err := a.side.Placed(ctx, pane, here); err != nil {
		return 0, err
	}
	if pos <= len(rows) {
		why := "the client's window, noted in .want"
		if r := rows[pos-1]; r.Target != here && !strings.HasPrefix(r.Target, here+".") && !slices.Contains(r.Also, here) {
			why = "no row of the client's window: the first row, noted in .want"
		}
		trace(pos, why)
	}
	if path != "" && pos <= len(rows) {
		row := []byte(rows[pos-1].Key)
		if err := errors.Join(writeFileAtomic(path, row), writeFileAtomic(gonePath, row)); err != nil {
			a.logf("pick-key place: %v", err)
		}
	}
	return pos, nil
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

// tellTick tells the panel's pick, when this runs for its fzf, when the
// rows it just read change next on their own (0: never).
func (a *app) tellTick(next int64) {
	path := a.panelSocket(a.getenv("TMUX_PANE"), ".tick")
	if path == "" {
		return
	}
	c, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: path, Net: "unixgram"})
	if err != nil {
		return // no panel: a picker in a popup, or a look from the shell
	}
	defer c.Close()
	_, _ = c.Write([]byte(strconv.FormatInt(next, 10))) // a pick gone meanwhile: nothing to tell
}

// pickKey prints the fzf actions of a key in the panel. tab switches the
// view; place puts the cursor on the row pick-rows
// --place noted, after a reload. The state is the header's label (see
// ui.Pick).
func (a *app) pickKey(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	// fzf waits on pick-rows and pick-key: a flag the sweep drops on the
	// way must not send it a reload it cannot take until they return.
	a.core.Changed = nil
	st := ui.ParsePanelState(a.getenv("FZF_HEADER_LABEL"))
	list := "reload-sync(" + shell.Quote(a.self) + " pick-rows --fzf)"
	width := ui.PanelWidth - 1
	if cols, err := strconv.Atoi(a.getenv("FZF_COLUMNS")); err == nil && cols > 1 {
		width = cols - 1
	}
	switch args[0] {
	case "tab":
		st = st.Next()
		fmt.Fprintln(a.stdout, "change-header-label("+st.String()+")+change-header("+ui.Header(st.View, width)+")+"+list)
	case "resize":
		// Rows and the header have the width fzf had when they were read:
		// a panel alone in its window (a closed window leaves it there for
		// a moment) or zoomed is as wide as the window. A resize that keeps
		// the width reads no rows: a window shown for the first time can
		// give the panel a line more for a moment, and the reload would stop
		// the move's. Rows a reload under way reads at an older width,
		// place reads again.
		header := "change-header(" + ui.Header(st.View, width) + ")"
		if a.notedRows().Width == width && a.getenv("FZF_QUERY") == "" {
			fmt.Fprintln(a.stdout, header)
			return nil
		}
		fmt.Fprintln(a.stdout, header+"+"+list)
	case "enter":
		// A panel of the release before folds went binds Enter here.
		fmt.Fprintln(a.stdout, "accept")
	case "place":
		// The row of CLIENT's window in the rows pick-rows noted last,
		// which fzf shows. Without them the cursor stays. placeRow
		// reads the window. The move to the row is no move of the user's:
		// the client is there, or a go takes it there.
		// A third argument says that a process outside fzf asked.
		if len(args) != 2 && len(args) != 3 {
			return errUsage
		}
		n := a.notedRows()
		noted := n.Rows
		if noted == nil {
			return nil
		}
		rows := make([]attention.PickRow, len(noted))
		for i, r := range noted {
			rows[i] = attention.PickRow{Target: r.Target, Session: r.Session, Label: r.Label, Key: r.Key, Also: r.Also, Keys: r.Keys}
		}
		pos, err := a.placeRow(ctx, rows, args[1])
		if err != nil {
			return err
		}
		actions := fmt.Sprintf("unbind(focus)+pos(%d)+rebind(focus)", pos)
		// The rows opened the row the cursor was on: the row it goes to
		// opens in rows read again.
		// A reload that opens that row can be under way, as the row noted in
		// .open says: a second one would stop it and start again. The place
		// at its result looks at the rows it read.
		underWay := len(args) == 3 && pos <= len(rows) && a.askedOpen() == rows[pos-1].Key
		if pos <= len(rows) && !noted[pos-1].Open && !underWay {
			a.noteOpen(rows[pos-1].Key)
			actions += "+reload-sync(" + shell.Quote(a.self) + " pick-rows --fzf --open=" + shell.Quote(rows[pos-1].Key) + ")"
		} else if (n.Again || n.Width != width) && len(args) == 2 {
			actions += "+" + list // see showNoted, and resize above
		}
		fmt.Fprintln(a.stdout, actions)
	default:
		return errUsage
	}
	return nil
}

// where is the pane the client shows and its window, "=session:index":
// tmux's current client's when client is "".
func (a *app) where(ctx context.Context, client string) (pane, window string, err error) {
	if client != "" {
		return a.side.ClientPane(ctx, client)
	}
	out, err := a.tmux.Output(ctx, "display-message", "-p", "#{pane_id} =#{session_name}:#{window_index}")
	if err != nil {
		return "", "", err
	}
	pane, window, _ = strings.Cut(out, " ")
	return pane, window, nil
}

// clientArgs is -c client for a tmux command, or nothing for tmux's own
// choice.
func clientArgs(client string) []string {
	if client == "" {
		return nil
	}
	return []string{"-c", client}
}

// tickPanel has the panel's fzf, listening on socket, read its rows
// again when what they show changes on its own: at next, unix seconds,
// and then at each time its reads tell on tick. 0 is never.
func (a *app) tickPanel(ctx context.Context, tick *net.UnixConn, socket string, next int64) {
	times := make(chan int64, 1)
	go func() {
		buf := make([]byte, 32)
		for {
			n, err := tick.Read(buf)
			if err != nil {
				return // closed
			}
			if at, err := strconv.ParseInt(string(buf[:n]), 10, 64); err == nil {
				select {
				case <-times: // only the newest counts
				default:
				}
				times <- at
			}
		}
	}()
	timer := time.NewTimer(0)
	timer.Stop()
	set := func(at int64) {
		timer.Stop()
		if at > 0 {
			// A moment past the second, so the read counts it.
			timer.Reset(time.Until(time.Unix(at, 0)) + 50*time.Millisecond)
		}
	}
	set(next)
	for {
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case at := <-times:
			set(at)
		case <-timer.C:
			rctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			if err := ui.Reload(rctx, socket, a.self); err != nil {
				a.logf("tick panel: %v", err)
			}
			cancel()
		}
	}
}

// wantIf is want for a panel, "" for a picker in a popup: its keys wait
// for each go.
func wantIf(panel bool, want string) string {
	if panel {
		return want
	}
	return ""
}

// panelSocket is the path of the panel's socket of kind (".sock" for
// fzf's, ".tick" for its times) in pane, fixed per server and pane: a
// panel that was killed leaves its sockets for the next one to take. ""
// outside tmux.
func (a *app) panelSocket(pane, kind string) string {
	server := strings.Split(a.getenv("TMUX"), ",")
	if len(server) < 2 || server[1] == "" || pane == "" {
		return ""
	}
	return filepath.Join(store.RuntimeDir(a.getenv), "panel-"+server[1]+"-"+strings.TrimPrefix(pane, "%")+kind)
}

// listen names the socket the panel's fzf in pane takes reloads on, and
// records it on the pane.
func (a *app) listen(ctx context.Context, pane string) (string, error) {
	socket := a.panelSocket(pane, ".sock")
	if socket == "" {
		return "", nil
	}
	if err := os.MkdirAll(filepath.Dir(socket), 0o700); err != nil {
		return "", err
	}
	if err := os.Remove(socket); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if _, err := a.tmux.Run(ctx, "set-option", "-p", "-t", pane, sidebar.OptListen, socket); err != nil {
		return "", err
	}
	return socket, nil
}

// listenTick takes the socket the panel's reads tell their times on.
func (a *app) listenTick(pane string) (*net.UnixConn, error) {
	path := a.panelSocket(pane, ".tick")
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	return net.ListenUnixgram("unixgram", &net.UnixAddr{Name: path, Net: "unixgram"})
}

// pick runs the panel's list. In the client's sidebar pane, Enter closes
// the panel on the chosen pane, Esc goes back to origin first. Run on its
// own, it switches the client to the choice, or back on Esc.
func (a *app) pick(ctx context.Context, client, origin string) error {
	if err := a.sweepAgents(ctx); err != nil {
		return err
	}
	state := ui.PanelState{View: attention.TreeView}
	width := ui.RowWidth(os.Stdin)
	rows, next, err := a.core.PickRowsNext(ctx, attention.Panel{View: state.View, Width: width})
	if err != nil {
		return err
	}
	// The keys' files of an older panel in this pane go.
	want, going, open := "", "", ""
	if p := a.panelSocket(a.getenv("TMUX_PANE"), ".want"); p != "" {
		want, going, open = p, a.panelSocket(a.getenv("TMUX_PANE"), ".going"), a.panelSocket(a.getenv("TMUX_PANE"), ".open")
		for _, f := range []string{want, going, open, a.panelSocket(a.getenv("TMUX_PANE"), ".gone")} {
			if err := os.Remove(f); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
	}
	startPane, startWindow, err := a.where(ctx, client)
	if err != nil {
		return err
	}
	if origin != "" { // the panel has the focus now
		startPane = origin
	}
	start := startRow(rows, startWindow)
	if start <= len(rows) {
		openKey(rows, rows[start-1].Key)
	}
	a.notePlace(attention.Panel{View: state.View, Width: width}, "", rows) // not an older panel's in this pane
	self := a.getenv("TMUX_PANE")
	inPanel := false
	if client != "" && self != "" {
		p, err := a.side.PanelOf(ctx, client)
		if err != nil {
			return err
		}
		inPanel = p == self
	}
	listen := ""
	if inPanel {
		if listen, err = a.listen(ctx, self); err != nil {
			return err
		}
	}
	var noted []string // outside a panel: the keys go themselves, and note the row
	if listen == "" && want != "" {
		noted = []string{want, a.panelSocket(self, ".gone")}
	}
	stopTick := func() {}
	if listen != "" {
		tick, err := a.listenTick(self)
		if err != nil {
			return err
		}
		tctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		ticking := make(chan struct{})
		go func() {
			defer close(ticking)
			a.tickPanel(tctx, tick, listen, next)
		}()
		stopTick = func() {
			cancel()
			tick.Close()
			<-ticking
			_ = os.Remove(tick.LocalAddr().String())
		}
	}
	// The picker waits on the user; only the tmux calls are bounded.
	target, err := ui.Pick(context.WithoutCancel(ctx), rows, ui.PickOptions{
		Self: a.self, Client: client, Start: start, State: state, Width: width,
		Cursor: theme.Read(ctx, a.tmux).Surface0, Listen: listen, Want: wantIf(listen != "", want), Going: going, Noted: noted, Open: open, Env: serverVarsFor(a.getenv)})
	stopTick()
	if listen != "" {
		_ = os.Remove(listen) // fzf is gone; the panel may be too, so no tmux call
	}
	if err != nil {
		return err
	}
	// The user can take longer than the command's deadline: the calls after
	// the choice get their own.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), commandTimeout)
	defer cancel()
	if inPanel {
		return a.leavePanel(ctx, client, self, startPane, target)
	}
	if target == "" || attention.NoPlace(target) { // Esc, or a row with no live window
		if startPane == "" {
			return nil
		}
		a.tracef("pick: Esc, client %q back to %s", client, startPane)
		_, err := a.tmux.Run(ctx, append(append([]string{"switch-client"}, clientArgs(client)...), "-t", startPane)...)
		return err
	}
	a.tracef("pick: client %q to %s", client, target)
	if _, err := a.tmux.Run(ctx, append(append([]string{"switch-client"}, clientArgs(client)...), "-t", target)...); err != nil {
		return err
	}
	// switch-client fires no select hook, so mark the pane it lands on.
	pane, err := a.tmux.Display(ctx, target, "#{pane_id}")
	if err != nil || pane == "" {
		return err
	}
	return a.core.Seen(ctx, pane)
}

// leavePanel closes the panel in pane self after the list ended: on
// target, a window or a pane, or for "" (Esc) back on origin. The pane it
// lands on is marked seen first: closing the panel ends this process.
func (a *app) leavePanel(ctx context.Context, client, self, origin, target string) error {
	if target == "" || attention.NoPlace(target) {
		target = origin
	}
	if target == "" {
		return a.side.ClosePane(ctx, self, "")
	}
	if err := a.side.Go(ctx, client, target); err != nil {
		return err
	}
	land := ""
	if _, rest, _ := strings.Cut(target, ":"); strings.Contains(rest, ".") || strings.HasPrefix(target, "%") {
		p, err := a.tmux.Display(ctx, target, "#{pane_id}")
		if err != nil {
			return err
		}
		land = p
	} else {
		p, err := a.side.Landing(ctx, self)
		if err != nil {
			return err
		}
		land = p
	}
	if land != "" {
		if err := a.core.Seen(ctx, land); err != nil {
			return err
		}
	}
	return a.side.ClosePane(ctx, self, land)
}

// startRow is the row, from 1, the panel's cursor starts on for the
// window ("=session:index"): the window's row (which may go to its agent's
// pane, or be its task's item), else the first row past the labels (a
// search that leaves the window out).
func startRow(rows []attention.PickRow, window string) int {
	start := 2
	if i := slices.IndexFunc(rows, func(r attention.PickRow) bool { return !r.IsLabel() }); i >= 0 {
		start = i + 1 // the first row past the labels (a session's name, a rule line)
	}
	for i, r := range rows {
		if r.IsLabel() {
			continue
		}
		if r.Target == window || strings.HasPrefix(r.Target, window+".") || slices.Contains(r.Also, window) {
			return i + 1
		}
	}
	return start
}

// popup opens the client's panel, or closes it.
func (a *app) popup(ctx context.Context, client string) error {
	if client == "" {
		c, err := a.tmux.Output(ctx, "display-message", "-p", "#{client_name}")
		if err != nil {
			return err
		}
		client = c
	}
	return a.side.Toggle(ctx, client)
}

// sidebar runs one of the panel's moves.
func (a *app) sidebar(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	skip, err := a.core.Skipper(ctx)
	if err != nil {
		return err
	}
	a.side.Skip = skip
	action, rest := args[0], args[1:]
	switch {
	case action == "go" && len(rest) == 1:
		return a.goWanted(ctx, rest[0])
	case action == "go" && len(rest) == 2:
		// Which of fzf's events ran it: a go from a reload's or a place's
		// move takes the client back.
		a.debugf("sidebar go %s %s, FZF_ACTION %q", rest[0], rest[1], a.getenv("FZF_ACTION"))
		moved, err := a.side.GoFocus(ctx, rest[0], rest[1])
		if err != nil {
			return err
		}
		if !moved {
			a.debugf("sidebar go %s %s: the panel's last row, skipped", rest[0], rest[1])
			return nil
		}
		return a.seenOn(ctx, rest[0])
	case action == "step" && len(rest) == 2:
		if err := a.side.Step(ctx, rest[0], rest[1], func(pane, window string) { a.openAt(ctx, pane, window) }); err != nil {
			return err
		}
		if err := a.placePanels(ctx, []string{rest[0]}); err != nil {
			return err
		}
		return a.seenOn(ctx, rest[0])
	case action == "wheel" && len(rest) == 1:
		end := func(ctx context.Context) error { return a.tmux.WaitFor(ctx, sidebar.WheelEnd) }
		if err := a.side.Wheel(ctx, rest[0], end, func(pane, window string) func() { return a.openToward(ctx, pane, window) }); err != nil {
			return err
		}
		if err := a.placePanels(ctx, []string{rest[0]}); err != nil {
			return err
		}
		return a.seenOn(ctx, rest[0])
	case action == "layout" && len(rest) == 2:
		return a.side.Preset(ctx, rest[0], rest[1])
	case action == "close" && len(rest) == 1:
		return a.side.Close(ctx, rest[0])
	case action == "follow" && len(rest) == 0:
		moved, err := a.side.Follow(ctx)
		return errors.Join(err, a.placePanels(ctx, moved))
	case action == "keep" && len(rest) == 0:
		return a.side.Keep(ctx)
	case action == "reload" && len(rest) == 0:
		return a.reloadPanels(ctx)
	}
	return errUsage
}

// openAt has the panel in pane open the row of window, its client's now. With
// no such row in the rows it shows, or an error, the place that comes once
// the move is over does it.
func (a *app) openAt(ctx context.Context, pane, window string) {
	key := a.rowOf(pane, window)
	if key == "" {
		return
	}
	a.noteOpenIn(pane, key) // first: a place then leaves this reload alone
	if err := ui.Open(ctx, a.panelSocket(pane, ".sock"), a.self, key); err != nil {
		a.logf("open the row of %s: %v", window, err)
	}
}

// openToward is openAt while the client is still on its way: as after a key
// in the panel, .want keeps the cursor on the row until the function it
// returns notes the client there in .gone.
func (a *app) openToward(ctx context.Context, pane, window string) (arrived func()) {
	key := a.rowOf(pane, window)
	want, gone := a.panelSocket(pane, ".want"), a.panelSocket(pane, ".gone")
	if key == "" || want == "" {
		return func() {}
	}
	if err := writeFileAtomic(want, []byte(key)); err != nil {
		a.logf("open the row of %s: %v", window, err)
		return func() {}
	}
	_ = os.Remove(gone)
	opened := make(chan struct{})
	go func() {
		defer close(opened)
		a.openAt(ctx, pane, window)
	}()
	return func() {
		if err := writeFileAtomic(gone, []byte(key)); err != nil {
			a.logf("the row of %s: %v", window, err)
		}
		<-opened
	}
}

// rowOf is the key of window's row in the rows the panel in pane shows; ""
// for none.
func (a *app) rowOf(pane, window string) string {
	rows := a.notedRowsIn(pane).Rows
	at := slices.IndexFunc(rows, func(r placeRow) bool { return r.Label == "" && r.Key == window })
	if at < 0 {
		at = slices.IndexFunc(rows, func(r placeRow) bool { return r.Label == "" && slices.Contains(r.Keys, window) })
	}
	if at < 0 {
		return ""
	}
	return rows[at].Key
}

// placePanels puts the cursor of the panel of each of clients on its
// client's window.
func (a *app) placePanels(ctx context.Context, clients []string) error {
	if len(clients) == 0 {
		return nil
	}
	return a.side.Panels(ctx, func(ctx context.Context, client, socket string) error {
		if !slices.Contains(clients, client) {
			return nil
		}
		return ui.Place(ctx, socket, a.self, client)
	})
}

// reloadPanels tells every open panel to read its rows again.
func (a *app) reloadPanels(ctx context.Context) error {
	return a.side.Panels(ctx, func(ctx context.Context, client, socket string) error {
		return ui.Reload(ctx, socket, a.self)
	})
}

// seenOn marks the pane the client shows seen, as a select hook would,
// unless it is the client's panel: the cursor moving in the panel only
// shows a window.
func (a *app) seenOn(ctx context.Context, client string) error {
	if client == "" {
		return nil
	}
	pane, _, err := a.side.ClientPane(ctx, client)
	if err != nil || pane == "" {
		return err
	}
	if p, err := a.side.PanelOf(ctx, client); err != nil || p == pane {
		return err
	}
	return a.core.Seen(ctx, pane)
}

// evacuate moves the panels out of what killing target takes with it.
func (a *app) evacuate(ctx context.Context, target string) error {
	skip, err := a.core.Skipper(ctx)
	if err != nil {
		return err
	}
	a.side.Skip = skip
	return a.side.Evacuate(ctx, target)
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
		if err := a.sweepAgents(ctx); err != nil {
			return err
		}
		a.tracef("jump: to the next pane that needs you")
		return a.core.Jump(ctx)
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
func (a *app) notify(pane string, s attention.State) error {
	time.Sleep(time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	title, body, ok, err := a.core.Notification(ctx, pane, s)
	if err != nil || !ok {
		return err
	}
	// A notification with an action waits until it closes.
	wait, cancelWait := context.WithTimeout(context.Background(), time.Hour)
	defer cancelWait()
	clicked, err := ui.Notify(wait, title, body)
	if err != nil || !clicked {
		return err
	}
	ctx, cancel = context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return a.jump(ctx, []string{"--pane", pane})
}

var shellName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*$`)

// shellInit prints a shell function per registered agent, and per extra
// name, that starts it through the launcher inside tmux and plainly
// outside, or when tmux-agent is missing.
func (a *app) shellInit(args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	var names []string
	for _, ag := range a.reg.Agents() {
		names = append(names, ag.Name())
	}
	for _, n := range args[1:] {
		if !shellName.MatchString(n) {
			return fmt.Errorf("not a function name: %q", n)
		}
		names = append(names, n)
	}
	var tmpl string
	switch args[0] {
	case "zsh":
		tmpl = "%[1]s() { if [[ -n $TMUX ]] && (( $+commands[tmux-agent] )); then tmux-agent run %[1]s \"$@\"; else command %[1]s \"$@\"; fi }\n"
	case "bash", "sh":
		tmpl = "%[1]s() { if [ -n \"${TMUX:-}\" ] && command -v tmux-agent >/dev/null 2>&1; then tmux-agent run %[1]s \"$@\"; else command %[1]s \"$@\"; fi; }\n"
	default:
		return fmt.Errorf("unsupported shell %q: zsh, bash or sh", args[0])
	}
	for _, n := range names {
		fmt.Fprintf(a.stdout, tmpl, n)
	}
	return nil
}

// tmuxHooks are the tmux events tmux-agent follows, and what it runs. A
// sidebar hook runs only while a panel is open (@sidebar_open), so the
// many layout changes cost nothing otherwise.
var tmuxHooks = []struct {
	event, command string
	sidebar        bool
}{
	{"pane-focus-in", "seen #{pane_id}", false},
	{"after-select-window", "seen #{pane_id}", false},
	{"after-select-pane", "seen #{pane_id}", false}, // and sidebar.RecordLast
	{"after-split-window", "borders #{window_id}", false},
	{"after-kill-pane", "sweep --window #{window_id}", false},
	{"pane-exited", "sweep --window #{window_id}", false},
	{"session-closed", "status", false},
	{"client-focus-in", "status", false},
	{"session-window-changed", "sidebar follow", true},
	{"client-session-changed", "sidebar follow", true},
	{"client-detached", "sidebar follow", true},
	{"window-layout-changed", "sidebar keep", true},
	{"window-resized", "sidebar keep", true},
	{"after-select-layout", "sidebar keep", true},
	{"window-linked", "sidebar reload", true},
	{"window-unlinked", "sidebar reload", true},
	{"window-renamed", "renamed #{window_id}", false},
	{"pane-focus-out", "renamed #{window_id} #{pane_id}", false},
}

// tmuxInit sets tmux-agent's hooks at its own index, so prefix r leaves no
// duplicates and tmux-revive's index stays untouched, then draws every
// mark and the counts in the theme's colours now.
func (a *app) tmuxInit(ctx context.Context) error {
	var args []string
	for _, h := range tmuxHooks {
		if len(args) > 0 {
			args = append(args, ";")
		}
		cmd := fmt.Sprintf(`run-shell -b "tmux-agent %s %s%s"`, hookjob.Arg, h.command, hookjob.Guard)
		switch {
		case h.command == "sidebar keep":
			cmd = fmt.Sprintf(`if-shell -F "%s" '%s'`, sidebar.KeepNeeded, cmd)
		case h.sidebar:
			cmd = fmt.Sprintf(`if-shell -F "#{%s}" '%s'`, sidebar.OptOpen, cmd)
		case h.event == "window-renamed":
			// tmux renames a window it names after each program that
			// runs in it: that names no agent, and only an open panel
			// shows it.
			cmd = fmt.Sprintf(`if-shell -F "#{?automatic-rename,#{%s},1}" '%s'`, sidebar.OptOpen, cmd)
		case h.event == "pane-focus-out":
			// Only a pane whose agent waits on its new name or holds a
			// prompt (the user may have left a draft that held it), or
			// whose handoff waits for the user to leave: armed, or ready to
			// switch; or whose window closes once the user saw it.
			cmd = fmt.Sprintf(`if-shell -F "#{||:#{||:#{&&:#{%s},#{!=:#{%s},#{%s}}},#{%s}},#{||:#{||:#{%s},#{%s}},#{%s}}}" '%s'`, agent.OptName, agent.OptName, agent.OptNameGiven,
				agent.OptPromptHeld, agent.OptArmed, agent.OptMove, attention.OptClosing, cmd)
		}
		if h.event == "after-select-pane" {
			cmd += " ; " + sidebar.RecordLast
		}
		args = append(args, "set-hook", "-g", fmt.Sprintf("%s[%d]", h.event, hookIndex), cmd)
	}
	if _, err := a.tmux.Run(ctx, args...); err != nil {
		return err
	}
	if err := a.bindWheel(ctx); err != nil {
		return err
	}
	a.spawnScan() // subagents whose end no hook told, such as all from before
	a.spawnTokenScan()
	if scs, err := a.env.Store.Schedules(); err != nil || len(scs) > 0 {
		// The clock went at the last logout, or ran for another server.
		if err := a.syncClock(ctx); err != nil {
			a.logf("the schedules' clock: %v", err)
		}
	}
	if err := a.env.WatchAll(ctx); err != nil {
		return err
	}
	if err := a.env.FillModels(ctx); err != nil {
		return err
	}
	return a.core.Redraw(ctx)
}

// bindWheel has the wheel over the status line skip the windows a fast turn
// only passes. A binding of the user's own stays.
func (a *app) bindWheel(ctx context.Context) error {
	for _, w := range []struct {
		key, plain string
		by         int
	}{{"WheelDownStatus", "next-window", 1}, {"WheelUpStatus", "previous-window", -1}} {
		now, err := a.tmux.Output(ctx, "list-keys", "-T", "root", w.key)
		if err != nil {
			continue // unbound
		}
		if f := strings.Fields(now); f[len(f)-1] != w.plain && !strings.Contains(now, wheelCommand) {
			continue
		}
		job := fmt.Sprintf("tmux-agent %s %s '#{client_name}'", hookjob.Arg, wheelCommand)
		if _, err := a.tmux.Run(ctx, "bind-key", "-n", w.key, sidebar.WheelBinding(w.by, w.plain, job)); err != nil {
			return err
		}
	}
	return nil
}

// wheelCommand also tells a binding of tmux-agent's from the user's.
const wheelCommand = "sidebar wheel"

// TmuxHookEvents lists the events tmux-init sets, for tests.
func TmuxHookEvents() []string {
	var ev []string
	for _, h := range tmuxHooks {
		ev = append(ev, h.event)
	}
	return ev
}
