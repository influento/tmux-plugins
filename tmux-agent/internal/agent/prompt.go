package agent

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// AgentPane is a pane whose agent has a session, and its flag.
type AgentPane struct {
	Pane, Window, WindowName, TmuxSession string
	Agent, Session, Transcript            string
	Flag                                  attention.State
	Reason                                string
	// State and StateReason are the agent's own: a needs-you flag of a
	// notice (an orphan's, a turn's asks back after a prompt's turn) leaves
	// them as the turn's end set them.
	State, StateReason string
	// Wait is the channel of a prompt that waits on the pane, or "".
	Wait string
	Pid  int // the pane's first process
	// PromptGot is the receipt of the last prompt the agent took: when,
	// and its PromptKey (TookPrompt compares it).
	PromptGot    time.Time
	promptGotKey string
	// Moving tells that tmux-agent changes the session of the pane's agent:
	// a move to a new one (a handoff), a ping that keeps it warm, a
	// compaction.
	Moving bool
	// Run is the launcher's pid when a launcher runs the agent, and OneShot
	// tells a one-turn run.
	Run     string
	OneShot bool
	// Cleared is the session that an empty new chat replaced (optCleared),
	// while the chat has none yet.
	Cleared string
	// Schedule is the schedule that started the agent (optSchedule).
	Schedule string
}

// IsFor reports whether the pane's agent is the one sc goes to: it runs
// the session, or the empty chat that took its place, or it was started
// for sc.
func (p AgentPane) IsFor(sc store.Schedule) bool {
	switch {
	case p.Agent != sc.Agent:
		return false
	case sc.Session == "":
		return p.Schedule == sc.ID
	}
	return p.Session == sc.Session || p.Session == "" && p.Cleared == sc.Session
}

// TookPrompt reports whether the receipt of the last prompt the agent took
// fits text. The receipt of an agent that did not tell the text fits any.
func (p AgentPane) TookPrompt(text string) bool {
	return p.promptGotKey == noPromptKey || p.promptGotKey == PromptKey(text)
}

// live reports whether the pane holds a live interactive agent: either a
// session is registered, or was until a new chat, or an interactive
// launcher runs an agent whose SessionStart has not fired yet.
func (p AgentPane) live() bool {
	return p.Session != "" || p.Cleared != "" || (p.Run != "" && !p.OneShot)
}

var agentPaneFormat = strings.Join([]string{
	"#{pane_id}", "#{window_id}", "#{window_name}", "#{session_name}",
	"#{" + optAgent + "}", "#{" + optSession + "}", "#{" + optTranscript + "}",
	"#{@attention}", "#{@attention_reason}", "#{" + attention.OptWait + "}", "#{pane_pid}",
	"#{" + optPromptGot + "}", "#{" + OptMove + "}", "#{" + optState + "}", "#{" + optReason + "}",
	"#{" + OptKeep + "}", "#{" + optRun + "}", "#{" + optOneShot + "}",
	"#{" + optCleared + "}", "#{" + optSchedule + "}",
}, "\x1f")

const agentPaneFields = 20

func parseAgentPane(line string, now time.Time) AgentPane {
	f := strings.SplitN(line, "\x1f", agentPaneFields)
	for len(f) < agentPaneFields {
		f = append(f, "")
	}
	pid, _ := strconv.Atoi(f[10]) // 0 for a dead pane: no process
	p := AgentPane{
		Pane: f[0], Window: f[1], WindowName: f[2], TmuxSession: f[3],
		Agent: f[4], Session: f[5], Transcript: f[6],
		Flag: attention.State(f[7]), Reason: f[8], Wait: f[9], Pid: pid, Moving: movingAt(f[12], now) || keepingAt(f[15], now),
		State: f[13], StateReason: f[14],
		Run: f[16], OneShot: f[17] == "1", Cleared: f[18], Schedule: f[19],
	}
	if ms, key, ok := strings.Cut(f[11], " "); ok {
		if n, err := strconv.ParseInt(ms, 10, 64); err == nil {
			p.PromptGot, p.promptGotKey = time.UnixMilli(n), key
		}
	}
	return p
}

// AgentPanes lists every pane of the server with a live interactive agent.
func (e *Env) AgentPanes(ctx context.Context) ([]AgentPane, error) {
	out, err := e.Tmux.Output(ctx, "list-panes", "-a", "-F", agentPaneFormat)
	if err != nil {
		return nil, err
	}
	now := e.now()
	var ps []AgentPane
	for l := range strings.SplitSeq(out, "\n") {
		if p := parseAgentPane(l, now); p.live() {
			ps = append(ps, p)
		}
	}
	return ps, nil
}

// PaneNow reads one pane again; ok is false when the pane is gone.
func (e *Env) PaneNow(ctx context.Context, pane string) (p AgentPane, ok bool, err error) {
	out, err := e.Tmux.Output(ctx, "display-message", "-p", "-t", pane, agentPaneFormat)
	if err != nil {
		if isGone(err) {
			return AgentPane{}, false, nil
		}
		return AgentPane{}, false, err
	}
	return parseAgentPane(out, e.now()), true, nil
}

// NewPromptChannel names a channel for one prompt that waits.
func NewPromptChannel() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b) // never fails on Linux
	return "tmux-agent-prompt-" + hex.EncodeToString(b)
}

// PromptSource is the label source of a prompt that the agent did not
// take; the agent's next prompt removes the label.
const PromptSource = "prompt"

// ErrNoAgentRuns is a prompt's pane whose agent process is gone or
// stopped: the pane's shell would read the prompt as a command.
var ErrNoAgentRuns = errors.New("no agent runs in the pane")

// ErrClosing is a prompt's pane whose window closes at the end of its
// agent's turn (attention.OptClosing): the agent is done.
var ErrClosing = errors.New("the window closes at the end of its agent's turn")

// Prompt is a text for an agent's input box.
type Prompt struct {
	Text string
	From string // names the sender
	Wait string // the channel of a `send --wait`, or ""
	// Schedule is the id of the schedule it comes from, or "": held, it
	// keeps that id, and waits without end.
	Schedule string
}

// ClaimForPrompt takes the pane for one prompt, pr, under the lock, so
// that two prompts never both find it free. It reads the pane again. A
// prompt to an agent that works (not one whose turn only background tasks
// hold, while no send --wait waits on it), waits on the user or moves to a new session is held until the
// agent idles; one to an agent whose input box
// holds a draft is held, and flags the pane for the user (PromptHeld, and
// its id).
// Else it answers a done flag (seen) and flags the pane working, as the
// agent's prompt hook does, before the text is typed.
func (e *Env) ClaimForPrompt(ctx context.Context, pane string, pr Prompt) (c PromptClaim, id string, err error) {
	defer e.lock(ctx)()
	l, err := e.liveOf(ctx, pane)
	if err != nil {
		if isGone(err) {
			return promptNone, "", ErrNoAgentRuns
		}
		return promptNone, "", err
	}
	tree := processTree()
	if !l.isLive() || l.panePid == 0 || tree == nil || !runsAgentBelow(l.panePid, e.Registry.ProcessNames(), tree) {
		return promptNone, "", ErrNoAgentRuns
	}
	if l.closing {
		return promptNone, "", ErrClosing
	}
	a := e.Registry.Get(l.agent)
	if ((l.flag == attention.Working || l.tasksHeld()) && !l.takesPrompt()) || l.waits() || e.busy(l) || l.promptsHeld > 0 {
		id, err = e.holdPrompt(ctx, pane, a, pr, "")
		return PromptHeld, id, err
	}
	if by, err := e.holdsPrompt(ctx, pane, a); err != nil || by != "" {
		if err == nil {
			id, err = e.holdPrompt(ctx, pane, a, pr, by)
		}
		return PromptHeld, id, err
	}
	return PromptClaimed, "", e.claimPrompt(ctx, pane, a, l.session, l.flag, l.flagReason, pr.Text, pr.From, "")
}

// noPromptKey is the PromptKey of a prompt with no text: in a receipt, the
// agent did not tell the text.
const noPromptKey = "-"

// PromptKey names a prompt's text for its receipt: a hash of the text
// without its white space, which an input box may change (noPromptKey for none).
func PromptKey(text string) string {
	text = strings.Join(strings.FieldsFunc(text, unicode.IsSpace), "")
	if text == "" {
		return noPromptKey
	}
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:8])
}

// unclaimPrompt takes back what claimPrompt set on the pane, but its wait
// channel. The caller holds the lock.
func (e *Env) unclaimPrompt(ctx context.Context, pane string, a Agent, session string) error {
	if err := e.optsOf(ctx, pane, map[string]string{optPromptSent: "", optPromptFrom: ""}); err != nil {
		return err
	}
	// The flag's time is in whole milliseconds, and an end must be after it:
	// the claim can be from this very millisecond.
	ended := e.now().Add(time.Millisecond)
	return e.endTurnAt(ctx, pane, a, session, func() (time.Time, bool) { return ended, true }, attention.Working)
}

// ReleasePrompt gives back the claim of a prompt that got no receipt since
// claimed: the working flag the claim set goes, as an Esc before the first
// token would end it, and the pane gets label. A receipt that came
// meanwhile keeps both; released is then false. The label goes on under
// the lock: a receipt after it must find the label to remove it.
func (e *Env) ReleasePrompt(ctx context.Context, pane string, claimed time.Time, label attention.Label) (released bool, err error) {
	defer e.lock(ctx)()
	p, ok, err := e.PaneNow(ctx, pane)
	if err != nil || !ok || !p.PromptGot.Before(claimed) {
		return false, err
	}
	if err := e.unclaimPrompt(ctx, pane, e.Registry.Get(p.Agent), p.Session); err != nil {
		return true, err
	}
	if err := e.Core.Report(ctx, pane, label); err != nil {
		e.logf("prompt %s: label: %v", pane, err)
	}
	return true, nil
}
