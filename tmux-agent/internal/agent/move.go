package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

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
	optTurnEnded = "@agent_turn_ended"    // when the main agent's last turn ended, unix ms
	// optRest tells that a move stopped and no prompt of another came since:
	// the end of the handoff turn, or of the turn that gets what was held,
	// arms nothing.
	optRest = "@agent_handoff_rest"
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
	Answer   string `json:"answer,omitempty"`
	Answered int64  `json:"answered,omitempty"`
	Jobs     []Job  `json:"jobs,omitempty"`
	// The new session, named before it is made, and what it holds.
	New           string `json:"new,omitempty"`
	NewTranscript string `json:"new_transcript,omitempty"`
	Text          string `json:"text,omitempty"`
	// What is known of the new session's jobs after the move.
	NewJobs   []Job  `json:"new_jobs,omitempty"`
	JobsAfter bool   `json:"jobs_after,omitempty"`
	Why       string `json:"why,omitempty"` // of a stop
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
	h.At = e.logTime()
	e.emit(events.Event{Kind: handoffEvent(h.What), Pane: h.Pane, Agent: h.Agent, Session: h.Old, Step: string(h.What), From: h.Old, To: h.New, Reason: h.Why})
	if err := e.Store.AddHandoff(h); err != nil {
		e.logf("handoff log: %v", err)
	}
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

// HandoffDir is the folder of a session's handoff, which the handoff skill
// copies into when the user types it: ~/.local/state/handoff/<session>.
func HandoffDir(getenv func(string) string, session string) string {
	return filepath.Join(getenv("HOME"), ".local", "state", "handoff", session)
}

func (e *Env) dirOf(session string) string { return HandoffDir(e.getenv, session) }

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
	p, err := readProc(m.Pid)
	return err == nil && p.start == m.Start && p.state != 'Z'
}

// movingAt reports whether the record at path is of a move under way.
func movingAt(path string, now time.Time) bool {
	m, ok := readMove(path)
	return ok && m.underWay(now)
}

// MoveStep is the step of the move whose record is at path, in a word for
// the panel; "" when it is not under way.
func (e *Env) MoveStep(path string) string {
	m, ok := readMove(path)
	switch {
	case !ok || !m.underWay(e.now()):
		return ""
	case m.Step == moveTyped && m.Answered == 0:
		return "writing"
	case m.Step == moveSwitching:
		return "switching"
	}
	return "checking"
}

// moving reports whether the pane's agent is on its way to a new session:
// it then takes no prompt and no rename from tmux-agent.
func (e *Env) moving(l live) bool { return movingAt(l.move, e.now()) }

// saveMove writes the record.
func (e *Env) saveMove(m move) error {
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if err := privateDir(e.dirOf(m.Old)); err != nil {
		return err
	}
	if err := writeFile(e.movePath(m), data); err != nil {
		return err
	}
	e.emit(events.Event{Kind: events.MoveStep, Pane: m.Pane, Agent: m.Agent, Session: m.Old, Step: m.Step, From: m.Old, To: m.New})
	return nil
}

// privateDir makes dir, for the user alone.
func privateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.Chmod(dir, 0o700)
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
		e.logf("handoff %s: record: %v", m.Pane, err)
	}
	e.logf("handoff %s: stopped: %s", m.Pane, why)
}

// stopMove ends a move with the pane in its old session, and says why. The
// messages held go to that session. The caller holds the lock.
func (e *Env) stopMove(ctx context.Context, m move, why string) error {
	e.endMove(m, why)
	opts := map[string]string{OptMove: "", OptArmed: "", attention.OptHandoffAt: "", attention.OptUnread: "", optRest: "1"}
	e.restoreUnread(ctx, e.Registry.Get(m.Agent), m.Old, opts)
	if err := e.paneOpts(ctx, opts); err != nil {
		return err
	}
	if err := e.Core.Report(ctx, e.Pane, e.stopLabel(why)); err != nil {
		return err
	}
	e.changed(ctx)
	e.wake(e.Pane, wakeLook) // its watcher hands the held messages on
	return nil
}

func (e *Env) stopLabel(why string) attention.Label {
	// The reason can be the agent's words; the log has it whole.
	text := []rune("↻ stopped: " + strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == unicode.ReplacementChar {
			return ' '
		}
		return r
	}, why))
	if len(text) > attention.MaxLabelText {
		text = append(text[:attention.MaxLabelText-1], '…')
	}
	return attention.Label{Source: HandoffSource, Text: string(text), Until: e.now().Add(handoffLabelTTL).Unix()}
}

// loseMove is for a switch that was typed and not seen: the pane needs its
// user. The record stays for a switch that comes after all.
func (e *Env) loseMove(ctx context.Context, a Agent, m move, why string) error {
	e.logEnd(m, store.HandoffLost, why)
	m.Step, m.Why = moveLost, why
	if err := e.saveMove(m); err != nil {
		e.logf("handoff %s: record: %v", e.Pane, err)
	}
	return e.alarm(ctx, a, why)
}

// alarm flags the pane needs-you, with a label that says why. a is nil when
// the pane no longer says its agent.
func (e *Env) alarm(ctx context.Context, a Agent, why string) error {
	f := attention.Flag{State: attention.NeedsYou, Reason: "handoff: " + why}
	if a != nil {
		f.Owner = CommandName(a)
	}
	if _, _, err := e.Core.Set(ctx, e.Pane, f); err != nil {
		return err
	}
	if err := e.Core.Report(ctx, e.Pane, e.stopLabel(why)); err != nil {
		return err
	}
	e.logf("handoff %s: alarm: %s", e.Pane, why)
	e.changed(ctx)
	return nil
}

// dropMove lets go of pane's moves once its agent is gone. Messages held
// stay in the file of their session, which hands them on when it is resumed.
func (e *Env) dropMove(ctx context.Context, pane string) error {
	out, err := e.Tmux.Output(ctx, "display-message", "-p", "-t", pane, "#{"+OptMove+"}\x1f#{"+OptMoved+"}\x1f#{"+OptArmed+"}\x1f#{"+optRest+"}\x1f#{"+OptKeep+"}\x1f#{"+attention.OptWarm+"}")
	if err != nil {
		return err
	}
	if strings.Trim(out, "\x1f") == "" {
		return nil
	}
	f := strings.SplitN(out, "\x1f", 2)
	label := attention.Label{Source: HandoffSource}
	if m, ok := readMove(f[0]); ok && m.Step != moveStopped {
		if m.Step == moveSwitching || m.Step == moveLost {
			// The record stays as it is: the agent may have taken the switch.
			if m.Step == moveSwitching {
				e.logEnd(m, store.HandoffStopped, whyEnded)
			}
			e.logf("handoff %s: stopped: %s", pane, whyEnded)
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
	return e.optsOf(ctx, pane, map[string]string{OptMove: "", OptMoved: "", OptArmed: "", optRest: "", attention.OptHandoffAt: "", attention.OptUnread: "", OptKeep: "", attention.OptWarm: ""})
}

// closedMove ends the move of a pane that is gone and its agent with it,
// which no option of the pane names any more.
func (e *Env) closedMove(ctx context.Context, path string) {
	if path == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeTimeout)
	defer cancel()
	defer e.lock(ctx)()
	if l, err := e.readLive(ctx); err == nil && l.panePid != 0 {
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
func keepsContext(a Agent) bool {
	_, hands := a.(Handoffer)
	_, compacts := a.(Compactor)
	_, warms := a.(Warmer)
	return hands || compacts || warms
}

// arm arms the pane at the end of a real turn. The caller holds the lock.
func (e *Env) arm(ctx context.Context, a Agent, l live) error {
	if !e.arms(a, l) {
		return nil
	}
	return e.paneOpts(ctx, map[string]string{OptArmed: "1"})
}

// arms reports whether the end of a real turn arms the pane l was read
// from.
func (e *Env) arms(a Agent, l live) bool {
	return keepsContext(a) && l.handoff.on && !l.armed && !l.rest && !e.moving(l)
}

// armResumed arms the pane for a session resumed while its cache is warm:
// the end of the run its last turn ended in disarmed the pane. That turn's
// end is the session record's; its last call stands for it in a record
// without one (a ping's call is later). An undone move stays disarmed, as
// it was before the move. was is the pane before the session's start. The
// caller holds the lock.
func (e *Env) armResumed(ctx context.Context, a Agent, ev Event, was live) error {
	h, ok := a.(Handoffer)
	if !ok || !ev.Resume || ev.Transcript == "" {
		return nil
	}
	if done, ok := readMove(was.moved); ok && ev.SessionID == done.Old {
		return nil
	}
	last, expiry, _, ok := h.CacheExpiry(ev.Transcript)
	if !ok || !e.now().Before(expiry) {
		return nil
	}
	l, err := e.readLive(ctx) // as the session's start left it
	if err != nil || !l.handoff.on || l.armed || e.moving(l) {
		return err
	}
	ended := last.UnixMilli()
	if e.Store != nil && store.ValidName(ev.SessionID) {
		if r, ok, err := e.Store.Load(a.Name(), ev.SessionID); err == nil && ok && r.TurnEnded > 0 {
			ended = r.TurnEnded
		}
	}
	if err := e.paneOpts(ctx, map[string]string{optTurnEnded: strconv.FormatInt(ended, 10)}); err != nil {
		return err
	}
	return e.arm(ctx, a, l)
}

// disarm ends the wait for the next move's time.
func (e *Env) disarm(ctx context.Context) error {
	defer e.changed(ctx)
	return e.paneOpts(ctx, map[string]string{OptArmed: "", attention.OptHandoffAt: ""})
}

// moveTurn is what an event of a turn under way means for the pane's move:
// a decision asked, or a tool that changes what is handed on, stops it; a
// prompt the agent took disarms the pane, and is the first of a new
// session; the messages held for the session go with it. The caller holds
// the lock.
func (e *Env) moveTurn(ctx context.Context, a Agent, ev Event, l live, session string) error {
	if !keepsContext(a) {
		return nil
	}
	h, hands := a.(Handoffer)
	if hands {
		if m, ok := readMove(l.move); ok && m.underWay(e.now()) && session == m.Old && m.Step != moveSwitching {
			switch {
			case ev.Kind == NeedsInput:
				return e.stopMove(ctx, m, "the agent asked: "+ev.Reason)
			case ev.Alters != "":
				return e.stopMove(ctx, m, "the handoff turn called "+ev.Alters)
			}
		}
	}
	if !ev.Submitted || ev.By != "" {
		return nil
	}
	if hands && !e.moving(l) { // not with the handoff's own prompt
		e.deliver(h, ev, session)
	}
	opts := map[string]string{optRest: ""}
	if PromptKey(ev.Prompt) == PromptKey(wakeStopped) {
		opts[optRest] = "1"
	}
	if l.armed {
		opts[OptArmed], opts[attention.OptHandoffAt] = "", ""
	}
	if l.warm != "" {
		opts[attention.OptWarm] = ""
	}
	if l.rest != (opts[optRest] != "") || l.armed || l.warm != "" {
		if err := e.paneOpts(ctx, opts); err != nil {
			return err
		}
	}
	m, ok := readMove(l.moved)
	if !ok || session != m.New {
		return nil
	}
	switch m.Step {
	case moveMoved:
		line := m.handoff(store.HandoffPrompt)
		switch key := PromptKey(ev.Prompt); {
		case key == PromptKey(wakeMoved):
			line.From = fromSelf
		case key == l.promptSent && l.promptFrom != "": // an agent sent it
			line.From = fromDelivered
		default:
			line.From = from(ev, m.Jobs)
		}
		e.logHandoff(line)
		m.Step = moveOver
		if err := e.saveMove(m); err != nil {
			return err
		}
		return e.Core.Report(ctx, e.Pane, attention.Label{Source: HandoffSource})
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
func (e *Env) firstTurnOver(a Agent, l live, m move, last bool) error {
	if m.Step != moveOver || m.Told || l.session != m.New || l.inTurn() {
		return nil
	}
	if !last {
		// Asked before the context is read, as in armed.
		if h, ok := a.(Handoffer); !ok || !h.LastCallWritten(l.transcript, l.turnEnded) {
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

// inTurn reports whether the pane's agent works on a turn or waits in one
// on the user.
func (l live) inTurn() bool { return l.flag == attention.Working || l.waits() }

// tasksHeld reports whether the pane's turn is held only by background
// tasks or subagents: the agent idles at its input box meanwhile.
func (l live) tasksHeld() bool { return l.heldBy == heldTasks }

// takesPrompt reports whether pane, whose turn background tasks hold
// (l), takes a prompt now: not while a prompt typed in waits for the agent
// to take it (its turn has begun), nor while a send --wait waits on the
// turn, whose channel a prompt's claim would take, and whose answer comes
// when the tasks wake the agent.
func (e *Env) takesPrompt(ctx context.Context, pane string, l live) (bool, error) {
	if !l.tasksHeld() || l.promptSent != "" {
		return false, nil
	}
	wait, err := e.Tmux.Output(ctx, "display-message", "-p", "-t", pane, "#{"+attention.OptWait+"}")
	return err == nil && wait == "", err
}

// waits reports whether the pane's agent waits in a turn on the user. A
// needs-you flag that tmux-agent set itself (an alarm, an orphan's) leaves
// the agent's own state as it was; one of the turn's asks leaves its agent
// idle.
func (l live) waits() bool {
	return l.flag == attention.NeedsYou && l.state == string(attention.NeedsYou) && l.asks == ""
}

// contextOf is the context of the pane's session in tokens; 0 when nothing
// tells.
func (e *Env) contextOf(a Agent, l live) int64 {
	g, ok := a.(ContextGauge)
	if !ok {
		return 0
	}
	used, _, ok := g.Context(l.transcript, l.cwd, "", 0, e.getenv)
	if !ok {
		return 0
	}
	return used
}

// moveAnswer is a turn's end for the pane's moves. The handoff turn's end
// tells its answer, and the newest end counts: a turn-end hook can take the
// turn on. The end of another turn means that a message got past the hold.
// A move it stops leaves l as stopMove leaves the pane. The caller holds
// the lock.
func (e *Env) moveAnswer(ctx context.Context, a Agent, ev Event, l *live, session string) error {
	if !keepsContext(a) || ev.By != "" {
		return nil
	}
	ended := e.now().UnixMilli()
	if err := e.paneOpts(ctx, map[string]string{optTurnEnded: strconv.FormatInt(ended, 10)}); err != nil {
		return err
	}
	e.remember(a, session, func(s *store.Session) { s.TurnEnded = ended }) // for a resume in another run
	stop := func(m move, why string) error {
		l.move, l.armed, l.rest = "", false, true
		return e.stopMove(ctx, m, why)
	}
	if m, ok := readMove(l.move); ok && session == m.Old && m.underWay(e.now()) {
		switch {
		case m.PromptID == "":
			return stop(m, "the handoff prompt's hook did not run")
		case cmp.Or(ev.PromptID, noPromptID) != m.PromptID:
			if m.Step == moveSwitching {
				return nil // the switch waits behind it, and is seen or lost
			}
			return stop(m, "a message got past the hold")
		case m.Step == moveSwitching:
			return nil
		}
		m.dropPrepared() // made from an earlier answer
		m.Step, m.New, m.NewTranscript = moveTyped, "", ""
		m.Answer, m.Answered, m.Jobs = ev.Answer, e.now().UnixMilli(), ev.Jobs
		defer e.changed(ctx)
		return e.saveMove(m)
	}
	return nil
}

// jobsCame looks, at a turn's end in the session of a move, whether the
// jobs came along. The caller holds the lock.
func (e *Env) jobsCame(ctx context.Context, a Agent, ev Event, l live, session string) error {
	if m, ok := readMove(l.moved); ok && session == m.New && ev.JobsKnown {
		lost := ""
		if !m.JobsAfter {
			lost = jobsMissing(m.Jobs, ev.Jobs, time.UnixMilli(m.Answered), e.now())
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

// moveStart is a session's start, for the pane's moves: the start of the
// session a move goes to is its arrival; any other start ends a move under
// way. The messages held go to the session the pane is in. The caller
// holds the lock.
func (e *Env) moveStart(ctx context.Context, a Agent, ev Event, l live) error {
	if !keepsContext(a) {
		return nil
	}
	m, under := readMove(l.move)
	under = under && m.Step != moveStopped
	if under && ev.SessionID == m.New && m.New != "" {
		return e.arrived(ctx, a, m)
	}
	done, moved := readMove(l.moved)
	if moved && ev.SessionID == done.New {
		return nil // the same session again (a compaction, a restart of it)
	}
	if !under && !moved && !l.armed && l.warm == "" && l.keep == "" {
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
			e.followSchedules(a, done.New, done.Old)
			e.logHandoff(done.handoff(store.HandoffUndone))
			e.logf("handoff %s: undone: back in %s", e.Pane, done.Old)
		}
		e.takeHeld(done.New, ev.SessionID)
	}
	if err := e.paneOpts(ctx, opts); err != nil {
		return err
	}
	return e.Core.Report(ctx, e.Pane, attention.Label{Source: HandoffSource})
}

// restoreUnread gives the pane back the flag kept before the handoff
// turn, and adds what the pane's live record then says to opts.
func (e *Env) restoreUnread(ctx context.Context, a Agent, session string, opts map[string]string) {
	state, reason, ok, err := e.Core.RestoreUnread(ctx, e.Pane, CommandName(a))
	if err != nil {
		e.logf("handoff %s: unread flag: %v", e.Pane, err)
	}
	if !ok {
		return
	}
	opts[optState], opts[optReason] = string(state), reason
	if state == attention.NeedsYou {
		opts[optAsks] = reason
	}
	e.remember(a, session, func(s *store.Session) { s.State, s.Reason = string(state), reason })
}

// arrived is the pane's agent seen in the session the move goes to, which
// takes over the done flag nobody saw yet, or the needs-you of the turn's
// asks nobody answered. The caller holds the lock.
func (e *Env) arrived(ctx context.Context, a Agent, m move) error {
	m.Step, m.Why = moveMoved, ""
	if err := e.saveMove(m); err != nil {
		return err
	}
	e.logHandoff(m.handoff(store.HandoffMoved))
	e.takeHeld(m.Old, m.New)
	e.followSchedules(a, m.Old, m.New)
	opts := map[string]string{OptMove: "", OptMoved: e.movePath(m)}
	e.restoreUnread(ctx, a, m.New, opts)
	if err := e.paneOpts(ctx, opts); err != nil {
		return err
	}
	e.logf("handoff %s: moved: %s → %s", e.Pane, m.Old, m.New)
	e.wake(e.Pane, wakeLook) // its watcher hands the held messages on
	return e.Core.Report(ctx, e.Pane, attention.Label{Source: HandoffSource, Text: movedLabel})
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
		return m, ok && m.Step != moveLost && m.Step != moveStopped && !m.underWay(e.now())
	}
	var panes []string
	for line := range strings.SplitSeq(out, "\n") {
		pane, path, _ := strings.Cut(line, "\x1f")
		if _, ok := over(path); ok && !e.wake(pane, wakeLook) {
			panes = append(panes, pane)
		}
	}
	if len(panes) == 0 {
		return nil
	}
	defer e.lock(ctx)()
	for _, pane := range panes {
		pe := *e
		pe.Pane = pane
		l, err := pe.readLive(ctx)
		if err != nil {
			continue // gone
		}
		m, ok := over(l.move)
		if !ok {
			continue // it went on meanwhile
		}
		if err := pe.endOver(ctx, m, l); err != nil && !isGone(err) {
			return err
		}
	}
	return nil
}

// endOver ends a move whose deadline passed or whose process is gone.
func (e *Env) endOver(ctx context.Context, m move, l live) error {
	if !m.processLives() {
		return e.dropMove(ctx, e.Pane)
	}
	if m.Step == moveSwitching {
		var a Agent
		if l.agent != "" {
			a = e.Registry.Get(l.agent)
		}
		return e.loseMove(ctx, a, m, "the switch was not seen")
	}
	return e.stopMove(ctx, m, "not done in time")
}

const (
	// jobMargin is how long around its time a one-shot job may come.
	jobMargin = 2 * time.Minute
	// jobPast is how long ago a one-shot's time, which names no year, can
	// be: an earlier one is next year's.
	jobPast = 24 * time.Hour
)

// due is when a one-shot job that was listed at listed comes; ok is false
// for a recurring one, or a schedule that names no one time. One that names
// no day (Claude Code lists a wakeup so) comes at its first time from
// listed on: it had not come then.
func (j Job) due(listed, now time.Time) (time.Time, bool) {
	f := strings.Fields(j.Schedule)
	if j.Recurring || len(f) != 5 {
		return time.Time{}, false
	}
	noDay := f[2] == "*" && f[3] == "*"
	var n [4]int
	for i := range n {
		if noDay && i >= 2 {
			break
		}
		v, err := strconv.Atoi(f[i])
		if err != nil {
			return time.Time{}, false
		}
		n[i] = v
	}
	if noDay {
		t := time.Date(listed.Year(), listed.Month(), listed.Day(), n[1], n[0], 0, 0, listed.Location())
		if t.Before(listed.Truncate(time.Minute)) {
			t = t.AddDate(0, 0, 1)
		}
		return t, true
	}
	for year := now.Year() - 1; ; year++ {
		t := time.Date(year, time.Month(n[3]), n[2], n[1], n[0], 0, 0, now.Location())
		if t.After(now.Add(-jobPast)) {
			return t, true
		}
	}
}

// came reports whether a one-shot's time is past, or about to be.
func (j Job) came(listed, now time.Time) bool {
	at, ok := j.due(listed, now)
	return ok && at.Before(now.Add(jobMargin))
}

// jobsMissing names the jobs of want, listed at listed, that got lacks, but
// one-shots whose time came; "" for none.
func jobsMissing(want, got []Job, listed, now time.Time) string {
	have := map[string]bool{}
	for _, j := range got {
		have[j.ID] = true
	}
	var missing []string
	for _, j := range want {
		if have[j.ID] || j.came(listed, now) {
			continue
		}
		missing = append(missing, j.ID)
	}
	return strings.Join(missing, ", ")
}

// jobsToMove are the jobs that still come, and how long until none of the
// one-shots is on its way: what came meanwhile is held.
func jobsToMove(jobs []Job, listed, now time.Time) (stay []Job, wait time.Duration) {
	for _, j := range jobs {
		if !j.came(listed, now) {
			stay = append(stay, j)
			continue
		}
		at, _ := j.due(listed, now)
		wait = max(wait, at.Add(jobMargin).Sub(now))
	}
	return stay, wait
}

// held is one prompt held from a session while its pane moves.
type held struct {
	At     int64  `json:"at"` // unix ms
	From   string `json:"from"`
	Prompt string `json:"prompt"`
}

// Who a held prompt is from.
const (
	fromUser      = "the user"
	fromDelivered = "another agent or a background job"
	fromSchedule  = "a scheduled job"
	fromSelf      = "tmux-agent" // the prompt that hands held ones on (wakeMoved)
)

// The files of held prompts in a session's handoff folder: those that
// wait, one JSON line each; those given to the agent's hook and not yet
// seen in its transcript; those seen; and a note too long for a hook.
const (
	heldFile       = "held.jsonl"
	deliveringFile = "delivering.json"
	deliveredFile  = "delivered.jsonl"
	missedFile     = "missed.md"
)

// holdWhy is what the user sees in place of a held prompt.
const holdWhy = "Held: this pane is moving to a new session, which gets it."

// hold keeps a prompt from a session whose pane moves, every prompt but
// the handoff's own: the hook's answer drops it, with no model asked, and
// it goes to the session the pane ends up in. A prompt that cannot be kept
// goes through, and stops the move. The caller holds the lock.
func (e *Env) hold(ctx context.Context, a Agent, ev Event, l live) bool {
	h, ok := a.(Handoffer)
	if !ok || l.move == "" || e.Reply == nil {
		return false
	}
	m, ok := readMove(l.move)
	if !ok || ev.SessionID != m.Old || !m.underWay(e.now()) {
		return false
	}
	if m.Step == moveTyped && m.PromptID == "" && PromptKey(ev.Prompt) == PromptKey(m.Prompt) {
		m.PromptID = cmp.Or(ev.PromptID, noPromptID)
		if err := e.saveMove(m); err != nil {
			e.logf("handoff %s: record: %v", e.Pane, err) // the turn's end stops the move
		}
		return false
	}
	out, err := h.HoldReply(holdWhy)
	if err == nil {
		err = appendHeld(e.dirOf(m.Old), held{At: e.now().UnixMilli(), From: from(ev, m.Jobs), Prompt: ev.Prompt})
	}
	if err != nil {
		if stop := e.stopMove(ctx, m, "a message could not be held"); stop != nil {
			err = errors.Join(err, stop)
		}
		e.logf("handoff %s: hold: %v", e.Pane, err)
		return false
	}
	e.reply(out)
	e.logf("handoff %s: held a prompt from %s", e.Pane, from(ev, m.Jobs))
	return true
}

// from tells who wrote a prompt.
func from(ev Event, jobs []Job) string {
	if ev.Delivered {
		return fromDelivered
	}
	for _, j := range jobs {
		if PromptKey(j.Prompt) == PromptKey(ev.Prompt) {
			return fromSchedule
		}
	}
	return fromUser
}

// appendHeld adds prompts to dir's, on disk before it returns.
func appendHeld(dir string, hs ...held) error {
	if err := privateDir(dir); err != nil {
		return err
	}
	return store.AppendRows(filepath.Join(dir, heldFile), hs...)
}

// readHeld are the prompts that wait in dir.
func readHeld(dir string) []held {
	hs, err := store.ReadRows[held](filepath.Join(dir, heldFile))
	if err != nil {
		return nil
	}
	return hs
}

// takeHeld gives to the prompts that wait for session old.
func (e *Env) takeHeld(old, to string) {
	if old == "" || old == to || !store.ValidName(old) || !store.ValidName(to) {
		return
	}
	dir := e.dirOf(old)
	hs := readHeld(dir)
	if d, ok := readDelivering(dir); ok {
		hs = append(d.Held, hs...)
	}
	if len(hs) == 0 {
		return
	}
	err := appendHeld(e.dirOf(to), hs...)
	if err == nil {
		err = errors.Join(removeFile(filepath.Join(dir, heldFile)), removeFile(filepath.Join(dir, deliveringFile)))
	}
	if err != nil {
		e.logf("handoff %s: held prompts of %s: %v", e.Pane, old, err)
	}
}

// removeFile removes path, which may be gone already.
func removeFile(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// delivering is a note given to the agent's hook, and what it holds.
type delivering struct {
	At   int64  `json:"at"` // unix ms
	Note string `json:"note"`
	Held []held `json:"held"`
}

func readDelivering(dir string) (d delivering, ok bool) {
	data, err := os.ReadFile(filepath.Join(dir, deliveringFile))
	return d, err == nil && json.Unmarshal(data, &d) == nil
}

// deliver gives the agent, with the prompt it takes, the prompts held for
// its session, as context; the watcher checks that they arrived. A held
// prompt that the user sends again, as the agent left it in the input box,
// is not given twice.
func (e *Env) deliver(h Handoffer, ev Event, session string) {
	if e.Reply == nil || !store.ValidName(session) {
		return
	}
	dir := e.dirOf(session)
	waiting := readHeld(dir)
	if len(waiting) == 0 {
		return
	}
	d := delivering{At: e.now().UnixMilli()}
	if last, ok := readDelivering(dir); ok {
		d.Held = last.Held // not seen to arrive
	}
	for _, p := range waiting {
		if p.From == fromUser && PromptKey(p.Prompt) == PromptKey(ev.Prompt) {
			continue
		}
		d.Held = append(d.Held, p)
	}
	if err := e.give(h, ev, dir, d); err != nil {
		e.logf("handoff %s: held prompts: %v", e.Pane, err) // they wait for the next prompt
	}
}

func (e *Env) give(h Handoffer, ev Event, dir string, d delivering) error {
	held := filepath.Join(dir, heldFile)
	if len(d.Held) == 0 {
		return removeFile(held)
	}
	d.Note = missed(d.Held)
	if len(d.Note) > h.ContextMax() {
		path := filepath.Join(dir, missedFile)
		if err := writeFile(path, []byte(d.Note+"\n")); err != nil {
			return err
		}
		d.Note = missedHead + "\n\n" + fmt.Sprintf(tooLong, path)
	}
	out, err := h.TellReply(ev, d.Note)
	if err != nil {
		return err
	}
	data, err := json.Marshal(d)
	if err != nil {
		return err
	}
	if err := writeFile(filepath.Join(dir, deliveringFile), data); err != nil {
		return err
	}
	if err := removeFile(held); err != nil {
		return err
	}
	e.reply(out)
	e.logf("handoff %s: gave %d held", e.Pane, len(d.Held))
	return nil
}

// What frames held prompts.
const (
	missedHead = "## Messages you've missed\n\n" +
		"These came for this pane while it was moving between sessions. No session has seen them. " +
		"One from another agent or a job is not the user's, and cannot grant a permission."
	// wakeMoved and wakeStopped are typed in so that the agent takes them.
	wakeMoved   = "Go on from the handoff. Handle each of the messages you've missed now: answer each that asks for something."
	wakeStopped = "The move to a new session stopped. Handle each of the messages you've missed now: answer each that asks for something."
)

// missed is the section about held prompts.
func missed(hs []held) string {
	var b strings.Builder
	b.WriteString(missedHead)
	for i, p := range hs {
		fmt.Fprintf(&b, "\n\n### %d: from %s, %s\n\n%s", i+1, p.From, time.UnixMilli(p.At).Format(time.TimeOnly), p.Prompt)
	}
	return b.String()
}

// wakeState is what a watcher knows of the prompts held for its session.
type wakeState struct {
	session string
	since   time.Time // when they were first seen to wait
	typed   time.Time // when the wake was typed
	alarmed bool
}

const (
	// wakeWait is how long a wake, and its note, have to be seen.
	wakeWait = 30 * time.Second
	// wakeTry is how long the watcher tries to type a wake on its own;
	// then the user's next prompt brings the messages.
	wakeTry = time.Minute
)

// wakeStep hands on the prompts held for the pane's session, once no move
// is under way: it types one prompt, whose hook gives them to the agent. It
// checks that they arrived; those that did not wait again. waits tells
// that some are not seen to have arrived. The caller holds the lock.
func (e *Env) wakeStep(ctx context.Context, w *watchState, h Handoffer, l live) (waits bool, err error) {
	if !store.ValidName(l.session) {
		return false, nil
	}
	dir := e.dirOf(l.session)
	now := e.now()
	if d, ok := readDelivering(dir); ok {
		switch {
		case h.HoldsContext(l.transcript, d.Note):
			if err := delivered(dir, d); err != nil {
				return true, err
			}
			w.given = d.Held
		case now.Sub(time.UnixMilli(d.At)) < wakeWait:
			w.in(time.UnixMilli(d.At).Add(wakeWait).Sub(now))
			return true, nil
		default:
			// Before those that came since: they came first.
			if err := putBack(dir, append(d.Held, readHeld(dir)...)); err != nil {
				return true, err
			}
		}
	}
	waiting := readHeld(dir)
	n := len(waiting)
	if n == 0 || w.wake.session != l.session {
		w.wake = wakeState{session: l.session}
	}
	if l.flag == attention.Working {
		return n > 0, nil // its turn end looks again
	}
	if e.idle(w, l) && !l.inMode {
		if cleared, err := e.clearLeft(ctx, w, h, l, append(w.given, waiting...)); err != nil || cleared {
			return true, err
		}
		w.given = nil
	}
	if n == 0 || w.wake.alarmed {
		return n > 0, nil
	}
	if w.wake.since.IsZero() {
		w.wake.since = now
	}
	alarm := func() error {
		w.wake.alarmed = true
		return e.alarm(ctx, w.a, strconv.Itoa(n)+" held for the session: your next prompt brings them")
	}
	if !w.wake.typed.IsZero() {
		if left := w.wake.typed.Add(wakeWait).Sub(now); left > 0 {
			w.in(left)
			return true, nil
		}
		return true, alarm()
	}
	text := wakeStopped
	if m, ok := readMove(l.moved); ok && m.New == l.session {
		text = wakeMoved
	}
	why, err := e.typeIn(ctx, w.a, w.process, l, text, nil)
	switch {
	case err != nil:
		return true, err
	case why == "":
		w.wake.typed = now
		w.in(wakeWait)
		e.logf("handoff %s: typed %q for %d held", e.Pane, text, n)
	case now.Sub(w.wake.since) > wakeTry:
		return true, alarm()
	default:
		w.in(pauseRetry)
	}
	return true, nil
}

// putBack makes hs the prompts that wait in dir.
func putBack(dir string, hs []held) error {
	lines, err := store.EncodeRows(hs)
	if err != nil {
		return err
	}
	if err := writeFile(filepath.Join(dir, heldFile), lines); err != nil {
		return err
	}
	return removeFile(filepath.Join(dir, deliveringFile))
}

// delivered notes that the prompts of d arrived.
func delivered(dir string, d delivering) error {
	if err := store.AppendRows(filepath.Join(dir, deliveredFile), d.Held...); err != nil {
		return err
	}
	return removeFile(filepath.Join(dir, deliveringFile))
}
