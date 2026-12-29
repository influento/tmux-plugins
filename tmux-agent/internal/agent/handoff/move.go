package handoff

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/internal/files"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/proc"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/events"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// A move takes a pane's agent from its session to a new one (handoff.go).
// All that a move knows is in one record, a file beside its handoff, which
// one function reads; OptMove names it. A move is under way only while its
// agent's process lives and its deadline is ahead: a watcher that died, an
// agent that ended or a tmux that was slow leaves no move behind.

// The pane options of moves.
const (
	OptArmed     = "@agent_handoff_armed" // "1": the pane's next move waits for its time
	OptMove      = attention.OptMove      // the record of the move under way, or lost
	OptMoved     = "@agent_moved"         // the record of the last move made, which undo takes back
	OptTurnEnded = "@agent_turn_ended"    // when the main agent's last turn ended, unix ms
	// OptRest tells that a move stopped and no prompt of another came since:
	// the end of the handoff turn, or of the turn that gets what was held,
	// arms nothing.
	OptRest = "@agent_handoff_rest"
)

// moveVersion is the version of the record: one of another version is no
// move.
const moveVersion = 1

// The steps of a move.
const (
	moveTyped     = "typed"     // the handoff prompt is typed, its turn runs
	movePreparing = "preparing" // the new session is made, or waits for the switch
	moveSwitching = "switching" // the switch is typed, the pane not yet seen in the new session
	moveMoved     = "moved"     // in the new session, until its first prompt
	moveOver      = "over"      // in the new session
	moveStopped   = "stopped"   // the pane stays in the old session
	moveLost      = "lost"      // the switch was not seen: it can still come
)

// move is the record.
type move struct {
	Version  int    `json:"version"`
	Step     string `json:"step"`
	Deadline int64  `json:"deadline"` // of the step, unix ms
	Pane     string `json:"pane"`
	// The agent's process, and its start time.
	Pid   int    `json:"pid"`
	Start string `json:"start"`
	// The old session.
	Old           string `json:"old"`
	OldTranscript string `json:"old_transcript"`
	Cwd           string `json:"cwd"`
	// The handoff prompt: its text, when it was typed (unix ms), and the
	// agent's id of it, once its hook ran.
	Prompt   string `json:"prompt"`
	Typed    int64  `json:"typed"`
	PromptID string `json:"prompt_id,omitempty"`
	// The turn's last message, when it came (unix ms), and the session's
	// jobs then.
	Answer   string     `json:"answer,omitempty"`
	Answered int64      `json:"answered,omitempty"`
	Jobs     []spec.Job `json:"jobs,omitempty"`
	// The new session, named before it is made, and what it holds.
	New           string `json:"new,omitempty"`
	NewTranscript string `json:"new_transcript,omitempty"`
	Text          string `json:"text,omitempty"`
	// What is known of the new session's jobs after the move.
	NewJobs   []spec.Job `json:"new_jobs,omitempty"`
	JobsAfter bool       `json:"jobs_after,omitempty"`
	Why       string     `json:"why,omitempty"` // of a stop
	// For the handoff log: the agent, what fired the move, the context in
	// tokens then, and whether the end of the new session's first turn is
	// logged.
	Agent   string `json:"agent,omitempty"`
	Trigger string `json:"trigger,omitempty"`
	Before  int64  `json:"before,omitempty"`
	Told    bool   `json:"told,omitempty"`
}

// handoff is what the handoff log's lines about the move have in common.
func (m move) handoff(what store.HandoffWhat) store.Handoff {
	return store.Handoff{What: what, Agent: m.Agent, Pane: m.Pane, Old: m.Old, New: m.New, Trigger: m.Trigger, Before: m.Before}
}

// logHandoff adds a line to the handoff log.
func (e *Env) logHandoff(h store.Handoff) {
	if e.Store == nil {
		return
	}
	h.At = e.Now().UTC().Truncate(time.Millisecond)
	e.Emit(events.Event{Kind: handoffEvent(h.What), Pane: h.Pane, Agent: h.Agent, Session: h.Old, Step: string(h.What), From: h.Old, To: h.New, Reason: h.Why})
	if err := e.Store.AddHandoff(h); err != nil {
		e.Logf("handoff log: %v", err)
	}
}

// handoffEvent is the event of a handoff log's line: a move's, unless it
// is of what keeps a context.
func handoffEvent(what store.HandoffWhat) string {
	switch what {
	case keptWarm, warmStopped:
		return events.WarmPing
	case keptCompacted, compactFailed:
		return events.Compaction
	}
	return events.MoveStep
}

// logEnd adds the line of a move that ended, and why.
func (e *Env) logEnd(m move, what store.HandoffWhat, why string) {
	h := m.handoff(what)
	h.Why = why
	e.logHandoff(h)
}

// Why a move stopped, when no step of its own stopped it.
const (
	whyEnded   = "the agent ended"
	whyClosed  = "the pane closed"
	whyChanged = "the session changed"
)

// noPromptID stands for the id of a prompt whose hook gave none.
const noPromptID = "-"

// moveFile is the record's file, in the old session's handoff folder.
const moveFile = "move.json"

// handoffDir is the folder of a session's handoff, which the handoff skill
// copies into when the user types it: ~/.local/state/handoff/<session>.
func handoffDir(getenv func(string) string, session string) string {
	return filepath.Join(getenv("HOME"), ".local", "state", "handoff", session)
}

func (e *Env) dirOf(session string) string { return handoffDir(e.Getenv, session) }

func (e *Env) movePath(m move) string { return filepath.Join(e.dirOf(m.Old), moveFile) }

// readMove reads a record; ok is false for none, or one of another
// version.
func readMove(path string) (m move, ok bool) {
	if path == "" {
		return move{}, false
	}
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &m) != nil || m.Version != moveVersion {
		return move{}, false
	}
	return m, true
}

// underWay reports whether the move goes on at now.
func (m move) underWay(now time.Time) bool {
	switch m.Step {
	case moveTyped, movePreparing, moveSwitching:
		return now.Before(time.UnixMilli(m.Deadline)) && m.processLives()
	}
	return false
}

// processLives reports whether the move's agent process runs.
func (m move) processLives() bool {
	return proc.Lives(m.Pid, m.Start)
}

// MovingAt reports whether the record at path is of a move under way.
func MovingAt(path string, now time.Time) bool {
	m, ok := readMove(path)
	return ok && m.underWay(now)
}

// MoveStep is the step of the move whose record is at path, in a word for
// the panel; "" when it is not under way.
func (e *Env) MoveStep(path string) string {
	m, ok := readMove(path)
	return moveStepWord(m.Step, m.Answered != 0, ok && m.underWay(e.Now()))
}

// saveMove writes the record.
func (e *Env) saveMove(m move) error {
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if err := files.PrivateDir(e.dirOf(m.Old)); err != nil {
		return err
	}
	if err := files.Write(e.movePath(m), data); err != nil {
		return err
	}
	e.Emit(events.Event{Kind: events.MoveStep, Pane: m.Pane, Agent: m.Agent, Session: m.Old, Step: m.Step, From: m.Old, To: m.New})
	return nil
}

// dropPrepared deletes the transcript of the session the move made, which
// nothing can go to any more. Once the switch is typed the session may be
// the pane's: its transcript stays, whatever comes.
func (m move) dropPrepared() {
	if (m.Step == moveTyped || m.Step == movePreparing) && m.NewTranscript != "" {
		_ = os.Remove(m.NewTranscript) // else it stays, unused
	}
}

// endMove notes that the move ended with the pane not in the new session.
// The log has a move that was lost already. A move whose record is not
// written is none once its option goes.
func (e *Env) endMove(m move, why string) {
	if m.Step != moveLost {
		e.logEnd(m, store.HandoffStopped, why)
	}
	m.dropPrepared()
	m.Step, m.Why = moveStopped, why
	if err := e.saveMove(m); err != nil {
		e.Logf("handoff %s: record: %v", m.Pane, err)
	}
	e.Logf("handoff %s: stopped: %s", m.Pane, why)
}

// stopMove ends a move with the pane in its old session, and says why. The
// messages held go to that session. The caller holds the lock.
func (e *Env) stopMove(ctx context.Context, m move, why string) error {
	e.endMove(m, why)
	opts := map[string]string{OptMove: "", OptArmed: "", attention.OptHandoffAt: "", attention.OptUnread: "", OptRest: "1"}
	e.restoreUnread(ctx, e.Registry.Get(m.Agent), m.Old, opts)
	if err := e.paneOpts(ctx, opts); err != nil {
		return err
	}
	if err := e.Core.Report(ctx, e.Pane, e.stopLabel(why)); err != nil {
		return err
	}
	e.Host.Changed(ctx)
	e.Host.Wake(e.Pane) // its watcher hands the held messages on
	return nil
}

func (e *Env) stopLabel(why string) attention.Label {
	return attention.Label{Source: Source, Text: formatStopLabel(why, attention.MaxLabelText), Until: e.Now().Add(handoffLabelTTL).Unix()}
}

// loseMove is for a switch that was typed and not seen: the pane needs its
// user. The record stays for a switch that comes after all.
func (e *Env) loseMove(ctx context.Context, a spec.Agent, m move, why string) error {
	e.logEnd(m, store.HandoffLost, why)
	m.Step, m.Why = moveLost, why
	if err := e.saveMove(m); err != nil {
		e.Logf("handoff %s: record: %v", e.Pane, err)
	}
	return e.alarm(ctx, a, why)
}

// alarm flags the pane needs-you, with a label that says why. a is nil when
// the pane no longer says its agent.
func (e *Env) alarm(ctx context.Context, a spec.Agent, why string) error {
	f := attention.Flag{State: attention.NeedsYou, Reason: "handoff: " + why}
	if a != nil {
		f.Owner = spec.CommandName(a)
	}
	if _, _, err := e.Core.Set(ctx, e.Pane, f); err != nil {
		return err
	}
	if err := e.Core.Report(ctx, e.Pane, e.stopLabel(why)); err != nil {
		return err
	}
	e.Logf("handoff %s: alarm: %s", e.Pane, why)
	e.Host.Changed(ctx)
	return nil
}

// DropMove lets go of pane's moves once its agent is gone. Messages held
// stay in the file of their session, which hands them on when it is resumed.
func (e *Env) DropMove(ctx context.Context, pane string) error {
	out, err := e.Tmux.Output(ctx, "display-message", "-p", "-t", pane, "#{"+OptMove+"}\x1f#{"+OptMoved+"}\x1f#{"+OptArmed+"}\x1f#{"+OptRest+"}\x1f#{"+OptKeep+"}\x1f#{"+attention.OptWarm+"}")
	if err != nil {
		return err
	}
	if strings.Trim(out, "\x1f") == "" {
		return nil
	}
	f := strings.SplitN(out, "\x1f", 2)
	label := attention.Label{Source: Source}
	if m, ok := readMove(f[0]); ok && m.Step != moveStopped {
		if m.Step == moveSwitching || m.Step == moveLost {
			// The record stays as it is: the agent may have taken the switch.
			if m.Step == moveSwitching {
				e.logEnd(m, store.HandoffStopped, whyEnded)
			}
			e.Logf("handoff %s: stopped: %s", pane, whyEnded)
		} else {
			e.endMove(m, whyEnded)
		}
		why := whyEnded
		if n := len(readHeld(e.dirOf(m.Old))); n > 0 {
			why = fmt.Sprintf("%s; its session gets %d held when resumed", whyEnded, n)
		}
		label = e.stopLabel(why)
	}
	if err := e.Core.Report(ctx, pane, label); err != nil {
		return err
	}
	return e.Host.SetOpts(ctx, pane, map[string]string{OptMove: "", OptMoved: "", OptArmed: "", OptRest: "", attention.OptHandoffAt: "", attention.OptUnread: "", OptKeep: "", attention.OptWarm: ""})
}

// ClosedMove ends the move of a pane that is gone and its agent with it,
// which no option of the pane names any more.
func (e *Env) ClosedMove(ctx context.Context, path string) {
	if path == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeTimeout)
	defer cancel()
	defer e.Host.Lock(ctx)()
	if l, err := e.Host.Live(ctx, e.Pane); err == nil && l.PanePid != 0 {
		return // the end of its agent ends it
	}
	m, ok := readMove(path)
	if !ok || m.processLives() {
		return
	}
	switch m.Step {
	case moveTyped, movePreparing, moveSwitching:
		e.endMove(m, whyClosed)
	}
}

// closeTimeout bounds what is left to do for a pane that is gone.
const closeTimeout = 2 * time.Second

// keepsContext reports whether a keeps its context between turns: by
// handing off, by compacting itself when full, or by keeping it warm.
func keepsContext(a spec.Agent) bool {
	c := capsOf(a)
	return c.hands || c.compacts || c.warms
}

// arm arms the pane at the end of a real turn. The caller holds the lock.
func (e *Env) arm(ctx context.Context, a spec.Agent, l Live) error {
	if !e.Arms(a, l) {
		return nil
	}
	return e.paneOpts(ctx, map[string]string{OptArmed: "1"})
}

// Arms reports whether the end of a real turn arms the pane l was read
// from.
func (e *Env) Arms(a spec.Agent, l Live) bool {
	return keepsContext(a) && l.Opts.On && !l.Armed && !l.Rest && !MovingAt(l.Move, e.Now())
}

// ArmResumed arms the pane for a session resumed while its cache is warm:
// the end of the run its last turn ended in disarmed the pane. That turn's
// end is the session record's; its last call stands for it in a record
// without one (a ping's call is later). An undone move stays disarmed, as
// it was before the move. was is the pane before the session's start. The
// caller holds the lock.
func (e *Env) ArmResumed(ctx context.Context, a spec.Agent, ev spec.Event, was Live) error {
	h, ok := a.(spec.Handoffer)
	if !ok || !ev.Resume || ev.Transcript == "" {
		return nil
	}
	if done, ok := readMove(was.Moved); ok && ev.SessionID == done.Old {
		return nil
	}
	last, expiry, _, ok := h.CacheExpiry(ev.Transcript)
	if !ok || !e.Now().Before(expiry) {
		return nil
	}
	l, err := e.Host.Live(ctx, e.Pane) // as the session's start left it
	if err != nil || !l.Opts.On || l.Armed || MovingAt(l.Move, e.Now()) {
		return err
	}
	ended := last.UnixMilli()
	if e.Store != nil && store.ValidName(ev.SessionID) {
		if r, ok, err := e.Store.Load(a.Name(), ev.SessionID); err == nil && ok && r.TurnEnded > 0 {
			ended = r.TurnEnded
		}
	}
	if err := e.paneOpts(ctx, map[string]string{OptTurnEnded: strconv.FormatInt(ended, 10)}); err != nil {
		return err
	}
	return e.arm(ctx, a, l)
}

// disarm ends the wait for the next move's time.
func (e *Env) disarm(ctx context.Context) error {
	defer e.Host.Changed(ctx)
	return e.paneOpts(ctx, map[string]string{OptArmed: "", attention.OptHandoffAt: ""})
}

// MoveTurn is what an event of a turn under way means for the pane's move:
// a decision asked, or a tool that changes what is handed on, stops it; a
// prompt the agent took disarms the pane, and is the first of a new
// session; the messages held for the session go with it. The caller holds
// the lock.
func (e *Env) MoveTurn(ctx context.Context, a spec.Agent, ev spec.Event, l Live, session string) error {
	if !keepsContext(a) {
		return nil
	}
	h, hands := a.(spec.Handoffer)
	if hands {
		if m, ok := readMove(l.Move); ok && m.underWay(e.Now()) && session == m.Old && m.Step != moveSwitching {
			switch {
			case ev.Kind == spec.NeedsInput:
				return e.stopMove(ctx, m, "the agent asked: "+ev.Reason)
			case ev.Alters != "":
				return e.stopMove(ctx, m, "the handoff turn called "+ev.Alters)
			}
		}
	}
	if !ev.Submitted || ev.By != "" {
		return nil
	}
	if hands && !MovingAt(l.Move, e.Now()) { // not with the handoff's own prompt
		e.deliver(h, ev, session)
	}
	opts := map[string]string{OptRest: ""}
	if spec.PromptKey(ev.Prompt) == spec.PromptKey(wakeStopped) {
		opts[OptRest] = "1"
	}
	if l.Armed {
		opts[OptArmed], opts[attention.OptHandoffAt] = "", ""
	}
	if l.Warm != "" {
		opts[attention.OptWarm] = ""
	}
	if l.Rest != (opts[OptRest] != "") || l.Armed || l.Warm != "" {
		if err := e.paneOpts(ctx, opts); err != nil {
			return err
		}
	}
	m, ok := readMove(l.Moved)
	if !ok || session != m.New {
		return nil
	}
	switch m.Step {
	case moveMoved:
		line := m.handoff(store.HandoffPrompt)
		switch key := spec.PromptKey(ev.Prompt); {
		case key == spec.PromptKey(wakeMoved):
			line.From = fromSelf
		case key == l.PromptSent && l.PromptFrom != "": // an agent sent it
			line.From = fromDelivered
		default:
			line.From = classifyHeldFrom(ev, m.Jobs)
		}
		e.logHandoff(line)
		m.Step = moveOver
		if err := e.saveMove(m); err != nil {
			return err
		}
		return e.Core.Report(ctx, e.Pane, attention.Label{Source: Source})
	case moveOver:
		// A turn that no look of the watcher saw ended, with no call that
		// told a context.
		return e.firstTurnOver(a, l, m, true)
	}
	return nil
}

// firstTurnOver logs the end of the turn of the new session's first
// prompt, once, with the context it left. Without last it waits for that
// turn's last model call. The caller holds the lock.
func (e *Env) firstTurnOver(a spec.Agent, l Live, m move, last bool) error {
	if m.Step != moveOver || m.Told || l.Session != m.New || l.InTurn {
		return nil
	}
	if !last {
		// Asked before the context is read, as in armed.
		if h, ok := a.(spec.Handoffer); !ok || !h.LastCallWritten(l.Transcript, l.TurnEnded) {
			return nil // its write looks again
		}
	}
	line := m.handoff(store.HandoffTurn)
	line.After = e.contextOf(a, l)
	if !last && line.After == 0 {
		return nil
	}
	m.Told = true
	if err := e.saveMove(m); err != nil {
		return err
	}
	e.logHandoff(line)
	return nil
}

// contextOf is the context of the pane's session in tokens; 0 when nothing
// tells.
func (e *Env) contextOf(a spec.Agent, l Live) int64 {
	g, ok := a.(spec.ContextGauge)
	if !ok {
		return 0
	}
	used, _, ok := g.ContextUsed(l.Transcript)
	if !ok {
		return 0
	}
	return used
}

// MoveAnswer is a turn's end for the pane's moves. The handoff turn's end
// tells its answer, and the newest end counts: a turn-end hook can take the
// turn on. The end of another turn means that a message got past the hold.
// stopped tells that it stopped the move. The caller holds the lock.
func (e *Env) MoveAnswer(ctx context.Context, a spec.Agent, ev spec.Event, l Live, session string) (stopped bool, err error) {
	if !keepsContext(a) || ev.By != "" {
		return false, nil
	}
	ended := e.Now().UnixMilli()
	if err := e.paneOpts(ctx, map[string]string{OptTurnEnded: strconv.FormatInt(ended, 10)}); err != nil {
		return false, err
	}
	e.Host.Remember(a, session, func(s *store.Session) { s.TurnEnded = ended }) // for a resume in another run
	if m, ok := readMove(l.Move); ok && session == m.Old && m.underWay(e.Now()) {
		switch {
		case m.PromptID == "":
			return true, e.stopMove(ctx, m, "the handoff prompt's hook did not run")
		case cmp.Or(ev.PromptID, noPromptID) != m.PromptID:
			if m.Step == moveSwitching {
				return false, nil // the switch waits behind it, and is seen or lost
			}
			return true, e.stopMove(ctx, m, "a message got past the hold")
		case m.Step == moveSwitching:
			return false, nil
		}
		m.dropPrepared() // made from an earlier answer
		m.Step, m.New, m.NewTranscript = moveTyped, "", ""
		m.Answer, m.Answered, m.Jobs = ev.Answer, e.Now().UnixMilli(), ev.Jobs
		defer e.Host.Changed(ctx)
		return false, e.saveMove(m)
	}
	return false, nil
}

// JobsCame looks, at a turn's end in the session of a move, whether the
// jobs came along. The caller holds the lock.
func (e *Env) JobsCame(ctx context.Context, a spec.Agent, ev spec.Event, l Live, session string) error {
	if m, ok := readMove(l.Moved); ok && session == m.New && ev.JobsKnown {
		lost := ""
		if !m.JobsAfter {
			lost = jobsMissing(m.Jobs, ev.Jobs, time.UnixMilli(m.Answered), e.Now())
		}
		m.NewJobs, m.JobsAfter = ev.Jobs, true
		if err := e.saveMove(m); err != nil {
			return err
		}
		if lost != "" {
			return e.alarm(ctx, a, "scheduled jobs did not move: "+lost)
		}
	}
	return nil
}

// MoveStart is a session's start, for the pane's moves: the start of the
// session a move goes to is its arrival; any other start ends a move under
// way. The messages held go to the session the pane is in. The caller
// holds the lock.
func (e *Env) MoveStart(ctx context.Context, a spec.Agent, ev spec.Event, l Live) error {
	if !keepsContext(a) {
		return nil
	}
	m, under := readMove(l.Move)
	under = under && m.Step != moveStopped
	if under && ev.SessionID == m.New && m.New != "" {
		return e.arrived(ctx, a, m)
	}
	done, moved := readMove(l.Moved)
	if moved && ev.SessionID == done.New {
		return nil // the same session again (a compaction, a restart of it)
	}
	if !under && !moved && !l.Armed && l.Warm == "" && l.Keep == "" {
		return nil
	}
	opts := map[string]string{OptMove: "", OptArmed: "", attention.OptHandoffAt: "", attention.OptUnread: "", OptKeep: "", attention.OptWarm: ""}
	if under {
		e.endMove(m, whyChanged)
		e.takeHeld(m.Old, ev.SessionID)
	}
	if moved {
		if ev.SessionID == done.Old {
			opts[OptMoved] = ""
			opts[OptNameGiven] = "" // the agent took the name the session had
			e.Host.FollowSchedules(a, done.New, done.Old)
			e.logHandoff(done.handoff(store.HandoffUndone))
			e.Logf("handoff %s: undone: back in %s", e.Pane, done.Old)
		}
		e.takeHeld(done.New, ev.SessionID)
	}
	if err := e.paneOpts(ctx, opts); err != nil {
		return err
	}
	return e.Core.Report(ctx, e.Pane, attention.Label{Source: Source})
}

// restoreUnread gives the pane back the flag kept before the handoff
// turn, and adds what the pane's live record then says to opts.
func (e *Env) restoreUnread(ctx context.Context, a spec.Agent, session string, opts map[string]string) {
	state, reason, ok, err := e.Core.RestoreUnread(ctx, e.Pane, spec.CommandName(a))
	if err != nil {
		e.Logf("handoff %s: unread flag: %v", e.Pane, err)
	}
	if !ok {
		return
	}
	opts[attention.OptAgentState], opts[OptReason] = string(state), reason
	if state == attention.NeedsYou {
		opts[attention.OptAsks] = reason
	}
	e.Host.Remember(a, session, func(s *store.Session) { s.State, s.Reason = string(state), reason })
}

// arrived is the pane's agent seen in the session the move goes to, which
// takes over the done flag nobody saw yet, or the needs-you of the turn's
// asks nobody answered. The caller holds the lock.
func (e *Env) arrived(ctx context.Context, a spec.Agent, m move) error {
	m.Step, m.Why = moveMoved, ""
	if err := e.saveMove(m); err != nil {
		return err
	}
	e.logHandoff(m.handoff(store.HandoffMoved))
	e.takeHeld(m.Old, m.New)
	e.Host.FollowSchedules(a, m.Old, m.New)
	opts := map[string]string{OptMove: "", OptMoved: e.movePath(m)}
	e.restoreUnread(ctx, a, m.New, opts)
	if err := e.paneOpts(ctx, opts); err != nil {
		return err
	}
	e.Logf("handoff %s: moved: %s → %s", e.Pane, m.Old, m.New)
	e.Host.Wake(e.Pane) // its watcher hands the held messages on
	return e.Core.Report(ctx, e.Pane, attention.Label{Source: Source, Text: movedLabel})
}

// SweepMoves ends each move that is over with nobody who noticed: its
// watcher died, or its agent did.
func (e *Env) SweepMoves(ctx context.Context) error {
	out, err := e.Tmux.Output(ctx, "list-panes", "-a", "-F", "#{pane_id}\x1f#{"+OptMove+"}")
	if err != nil {
		return err
	}
	over := func(path string) (move, bool) {
		m, ok := readMove(path)
		return m, ok && m.Step != moveLost && m.Step != moveStopped && !m.underWay(e.Now())
	}
	var panes []string
	for line := range strings.SplitSeq(out, "\n") {
		pane, path, _ := strings.Cut(line, "\x1f")
		if _, ok := over(path); ok && !e.Host.Wake(pane) {
			panes = append(panes, pane)
		}
	}
	if len(panes) == 0 {
		return nil
	}
	defer e.Host.Lock(ctx)()
	for _, pane := range panes {
		pe := *e
		pe.Pane = pane
		l, err := pe.Host.Live(ctx, pe.Pane)
		if err != nil {
			continue // gone
		}
		m, ok := over(l.Move)
		if !ok {
			continue // it went on meanwhile
		}
		if err := pe.endOver(ctx, m, l); err != nil && !attention.IsGone(err) {
			return err
		}
	}
	return nil
}

// endOver ends a move whose deadline passed or whose process is gone.
func (e *Env) endOver(ctx context.Context, m move, l Live) error {
	if !m.processLives() {
		return e.DropMove(ctx, e.Pane)
	}
	if m.Step == moveSwitching {
		var a spec.Agent
		if l.Agent != "" {
			a = e.Registry.Get(l.Agent)
		}
		return e.loseMove(ctx, a, m, "the switch was not seen")
	}
	return e.stopMove(ctx, m, "not done in time")
}
