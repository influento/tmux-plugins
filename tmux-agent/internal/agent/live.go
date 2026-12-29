package agent

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/handoff"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/proc"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
)

// The pane options that make up a pane's live record. They go with the
// server; the store keeps a copy per session for after a restart.
const (
	optAgent      = proc.OptAgent       // the agent running in the pane
	optSession    = proc.OptSession     // its session id
	optTranscript = "@agent_transcript" // its transcript
	optCwd        = proc.OptCwd         // its folder
	optState      = attention.OptAgentState
	optReason     = handoff.OptReason    // the state's reason
	optWait       = "@agent_wait"        // the tool a needs-you waits on
	optWaitBy     = "@agent_wait_by"     // the subagent it waits on; unset for the agent
	optNamed      = "@agent_named"       // the window name this pane's agent gave
	optRun        = "@agent_run"         // the launcher's pid
	optOneShot    = "@agent_oneshot"     // "1" for a one-turn run
	optResume     = "@agent_resume"      // the session the run resumes
	optStarted    = "@agent_started"     // when the run started, unix seconds
	optHeld       = "@agent_held"        // the turn ended, but heldRuns, heldHooks or heldTasks still run
	optPromptGot  = "@agent_prompt_got"  // the last prompt the agent took: unix ms, then its PromptKey
	optPromptSent = "@agent_prompt_sent" // the PromptKey of the prompt that tmux-agent send types, until a receipt
	optPromptFrom = "@agent_prompt_from" // the window name of the agent that sent it
	OptName       = "@agent_name"        // the name the agent runs under, or will once it is typed
	OptNameGiven  = handoff.OptNameGiven // the name the agent got: at its start, or typed in last
	optHolds      = "@agent_holds"       // "1": the window's name is this agent's
	optAsks       = attention.OptAsks
	// OptTitle is the window option that holds the title an agent gave
	// the window.
	OptTitle = "@agent_title"
	// OptRevive is the pane option tmux-revive types into the pane's shell
	// on restore.
	OptRevive = "@revive_cmd"
)

// live is a pane's live record and the facts about its window.
type live struct {
	agent, session, transcript, cwd, state, wait, waitBy, named string
	subagents, nested                                           []string
	held                                                        bool   // the turn ended, held by heldBy
	heldBy                                                      string // heldRuns, heldHooks or heldTasks
	panePid                                                     int
	run, oneShot, resume, context                               string
	window, usage                                               string // optWindow, optUsage
	model                                                       string // attention.OptModel
	contextTokens                                               string // attention.OptContextTokens
	starting                                                    string // the channel of a start that waits
	task, role                                                  string // the pane's task binding, its agent's role
	flag                                                        attention.State
	autoRename, inMode                                          bool
	windowName, title                                           string
	name, nameGiven                                             string
	move, moved                                                 string       // handoff.OptMove, OptMoved
	armed                                                       bool         // OptArmed
	handoff                                                     handoff.Opts // read with the rest: a look acts on one moment
	promptSent                                                  string       // optPromptSent
	promptFrom                                                  string       // optPromptFrom
	pane                                                        string
	turnEnded                                                   time.Time // handoff.OptTurnEnded, zero for none
	asks                                                        string    // optAsks
	promptsHeld                                                 int       // OptPromptHeld
	windowID                                                    string
	keep, warm                                                  string // handoff.OptKeep, attention.OptWarm
	closing                                                     bool   // attention.OptClosing
	// The flag's reason and look, as attention.Core keeps them.
	flagReason string
	flagFailed bool
	rest       bool   // optRest
	labels     string // attention.OptLabels
	jobs       string // optJobs
	box        string // attention.OptBox
	cleared    string // optCleared
	promptWait string // attention.OptWait
}

// isLive reports whether the pane holds a live interactive agent.
func (l live) isLive() bool {
	return AgentPane{Session: l.session, Cleared: l.cleared, Run: l.run, OneShot: l.oneShot == "1"}.live()
}

// inTurn reports whether the pane's agent works on a turn or waits in one
// on the user.
func (l live) inTurn() bool { return l.flag == attention.Working || l.waits() }

// tasksHeld reports whether the pane's turn is held only by background
// tasks or subagents: the agent idles at its input box meanwhile.
func (l live) tasksHeld() bool { return l.heldBy == heldTasks }

// takesPrompt reports whether the pane, whose turn background tasks hold,
// takes a prompt now: not while a prompt typed in waits for the agent to
// take it (its turn has begun), nor while a send --wait waits on the
// turn, whose channel a prompt's claim would take, and whose answer comes
// when the tasks wake the agent.
func (l live) takesPrompt() bool {
	return l.tasksHeld() && l.promptSent == "" && l.promptWait == ""
}

// waits reports whether the pane's agent waits in a turn on the user. A
// needs-you flag that tmux-agent set itself (an alarm, an orphan's) leaves
// the agent's own state as it was; one of the turn's asks leaves its agent
// idle.
func (l live) waits() bool {
	return l.flag == attention.NeedsYou && l.state == string(attention.NeedsYou) && l.asks == ""
}

type liveField struct {
	format string
	set    func(*live, string)
}

var liveSpec = []liveField{
	{"#{" + optAgent + "}", func(l *live, v string) { l.agent = v }},
	{"#{" + optSession + "}", func(l *live, v string) { l.session = v }},
	{"#{" + optTranscript + "}", func(l *live, v string) { l.transcript = v }},
	{"#{" + optCwd + "}", func(l *live, v string) { l.cwd = v }},
	{"#{" + optState + "}", func(l *live, v string) { l.state = v }},
	{"#{" + optWait + "}", func(l *live, v string) { l.wait = v }},
	{"#{" + optNamed + "}", func(l *live, v string) { l.named = v }},
	{"#{" + optRun + "}", func(l *live, v string) { l.run = v }},
	{"#{" + optOneShot + "}", func(l *live, v string) { l.oneShot = v }},
	{"#{" + optResume + "}", func(l *live, v string) { l.resume = v }},
	{"#{@attention}", func(l *live, v string) { l.flag = attention.State(v) }},
	{"#{automatic-rename}", func(l *live, v string) { l.autoRename = v == "1" }},
	{"#{window_name}", func(l *live, v string) { l.windowName = v }},
	{"#{" + OptTitle + "}", func(l *live, v string) { l.title = v }},
	{"#{" + optWaitBy + "}", func(l *live, v string) { l.waitBy = v }},
	{"#{" + attention.OptSubagents + "}", func(l *live, v string) { l.subagents = strings.Fields(v) }},
	{"#{" + attention.OptNested + "}", func(l *live, v string) { l.nested = strings.Fields(v) }},
	{"#{" + optHeld + "}", func(l *live, v string) { l.held, l.heldBy = v != "", v }},
	{"#{pane_pid}", func(l *live, v string) { l.panePid = atoi(v) }},
	{"#{" + attention.OptContext + "}", func(l *live, v string) { l.context = v }},
	{"#{" + OptStarting + "}", func(l *live, v string) { l.starting = v }},
	{"#{" + attention.OptTask + "}", func(l *live, v string) { l.task = v }},
	{"#{" + attention.OptRole + "}", func(l *live, v string) { l.role = v }},
	{"#{" + OptName + "}", func(l *live, v string) { l.name = v }},
	{"#{" + OptNameGiven + "}", func(l *live, v string) { l.nameGiven = v }},
	{"#{pane_in_mode}", func(l *live, v string) { l.inMode = v == "1" }},
	{"#{" + optWindow + "}", func(l *live, v string) { l.window = v }},
	{"#{" + attention.OptModel + "}", func(l *live, v string) { l.model = v }},
	{"#{" + handoff.OptMove + "}", func(l *live, v string) { l.move = v }},
	{"#{" + handoff.OptMoved + "}", func(l *live, v string) { l.moved = v }},
	{"#{" + handoff.OptArmed + "}", func(l *live, v string) { l.armed = v != "" }},
	{"#{" + handoff.OptTurnEnded + "}", func(l *live, v string) {
		if ms, err := strconv.ParseInt(v, 10, 64); err == nil {
			l.turnEnded = time.UnixMilli(ms)
		}
	}},
	{"#{" + optUsage + "}", func(l *live, v string) { l.usage = v }},
	{"#{" + optPromptSent + "}", func(l *live, v string) { l.promptSent = v }},
	{"#{" + attention.OptContextTokens + "}", func(l *live, v string) { l.contextTokens = v }},
	{"#{" + optAsks + "}", func(l *live, v string) { l.asks = v }},
	{"#{" + OptPromptHeld + "}", func(l *live, v string) { l.promptsHeld = atoi(v) }},
	{"#{pane_id}", func(l *live, v string) { l.pane = v }},
	{"#{window_id}", func(l *live, v string) { l.windowID = v }},
	{"#{" + handoff.OptKeep + "}", func(l *live, v string) { l.keep = v }},
	{"#{" + attention.OptWarm + "}", func(l *live, v string) { l.warm = v }},
	{"#{" + attention.OptClosing + "}", func(l *live, v string) { l.closing = v != "" }},
	{"#{@attention_reason}", func(l *live, v string) { l.flagReason = v }},
	{"#{@attention_failed}", func(l *live, v string) { l.flagFailed = v == "1" }},
	{"#{" + handoff.OptRest + "}", func(l *live, v string) { l.rest = v != "" }},
	{"#{" + attention.OptLabels + "}", func(l *live, v string) { l.labels = v }},
	{"#{" + optPromptFrom + "}", func(l *live, v string) { l.promptFrom = v }},
	{"#{" + optJobs + "}", func(l *live, v string) { l.jobs = v }},
	{"#{" + attention.OptBox + "}", func(l *live, v string) { l.box = v }},
	{"#{" + optCleared + "}", func(l *live, v string) { l.cleared = v }},
	{"#{" + attention.OptWait + "}", func(l *live, v string) { l.promptWait = v }},
}

var liveFormat = func() string {
	parts := make([]string, 0, len(liveSpec)+1)
	for _, col := range liveSpec {
		parts = append(parts, col.format)
	}
	parts = append(parts, handoff.OptsFormat)
	return strings.Join(parts, "\x1f")
}()

// errPaneGone is a read of a pane that is gone: tmux 3.8 answers
// display-message for a missing pane with empty fields and exit 0.
var errPaneGone = errors.New("the pane is gone")

func (e *Env) readLive(ctx context.Context) (live, error) { return e.liveOf(ctx, e.Pane) }

func (e *Env) liveOf(ctx context.Context, pane string) (live, error) {
	out, err := e.Tmux.Output(ctx, "display-message", "-p", "-t", pane, liveFormat)
	if err != nil {
		return live{}, err
	}
	return parseLive(pane, out)
}

// parseLive reads pane's liveFormat line.
func parseLive(pane, out string) (live, error) {
	n := len(liveSpec) + handoff.OptsFields
	f := strings.SplitN(out, "\x1f", n)
	for len(f) < n {
		f = append(f, "")
	}
	var l live
	for i, col := range liveSpec {
		col.set(&l, f[i])
	}
	if l.pane == "" {
		return live{}, fmt.Errorf("%s: %w", pane, errPaneGone)
	}
	l.handoff = handoff.ParseHandoffOpts(f[len(liveSpec):])
	return l, nil
}

// paneOpts writes options of the hook's pane in one call: a value of ""
// unsets.
func (e *Env) paneOpts(ctx context.Context, opts map[string]string) error {
	return e.optsOf(ctx, e.Pane, opts)
}

// optsOf writes options of pane in one call: a value of "" unsets.
func (e *Env) optsOf(ctx context.Context, pane string, opts map[string]string) error {
	if len(opts) == 0 {
		return nil
	}
	var args []string
	for _, name := range slices.Sorted(maps.Keys(opts)) {
		if len(args) > 0 {
			args = append(args, ";")
		}
		if v := opts[name]; v == "" {
			args = append(args, "set-option", "-pu", "-t", pane, name)
		} else {
			args = append(args, "set-option", "-p", "-t", pane, name, v)
		}
	}
	_, err := e.Tmux.Run(ctx, args...)
	return err
}

// isGone reports whether a tmux error says only that the pane is gone.
func isGone(err error) bool {
	return errors.Is(err, errPaneGone) || attention.IsGone(err)
}

// Pane option groups, composed when a turn, session or run resets.
var (
	// turnStateOpts are the pane options of the current turn's state.
	turnStateOpts = []string{optState, optReason, optWait, optWaitBy, optAsks}

	// turnWorkOpts are the pane options of work running beside the turn.
	turnWorkOpts = []string{attention.OptSubagents, attention.OptNested, attention.OptNestedRoles, optHeld, optJobs}

	// turnOpts are all pane options scoped to a turn (state and live work).
	turnOpts = slices.Concat(turnStateOpts, turnWorkOpts)

	// liveOpts are the transient runtime options cleared even when a
	// session is kept after a kill (live work and gauge).
	liveOpts = slices.Concat(turnWorkOpts, []string{attention.OptContext, attention.OptContextTokens, attention.OptModel})

	// sessionOpts are the pane options that name the pane's session; they
	// go when the session ends for good.
	sessionOpts = slices.Concat(
		[]string{optAgent, optSession, optTranscript, optCwd, OptRevive, optWindow, attention.OptRole, handoff.OptTurnEnded, optCleared},
		turnStateOpts,
		liveOpts,
	)

	// runOpts are the pane options scoped to a launcher run.
	runOpts = []string{
		optRun, attention.OptBox, optOneShot, optResume, optStarted,
		optNamed, attention.OptOwner, attention.OptOwnerName,
		OptName, OptNameGiven, optHolds,
	}

	// afterTurnOpts are the pane options for a flag queued for turn end.
	afterTurnOpts = []string{attention.OptAfterTurn, attention.OptAfterTurnOwner}
)

// clearOpts returns a paneOpts map that unsets every option in groups.
func clearOpts(groups ...[]string) map[string]string {
	n := 0
	for _, g := range groups {
		n += len(g)
	}
	opts := make(map[string]string, n)
	for _, g := range groups {
		for _, o := range g {
			opts[o] = ""
		}
	}
	return opts
}
