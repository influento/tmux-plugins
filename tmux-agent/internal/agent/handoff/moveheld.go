package handoff

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/internal/files"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// The prompts a session gets while its pane moves are held (hold), and go
// to the session the pane ends up in: as context of the first prompt it
// takes (deliver), which the watcher types when there are any (wakeStep).

// held is one prompt held from a session while its pane moves.
type held struct {
	At     int64  `json:"at"` // unix ms
	From   string `json:"from"`
	Prompt string `json:"prompt"`
}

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

// Hold keeps a prompt from a session whose pane moves, every prompt but
// the handoff's own: the hook's answer drops it, with no model asked, and
// it goes to the session the pane ends up in. A prompt that cannot be kept
// goes through, and stops the move. The caller holds the lock.
func (e *Env) Hold(ctx context.Context, a spec.Agent, ev spec.Event, l Live) bool {
	h, ok := a.(spec.Handoffer)
	if !ok || l.Move == "" || e.Reply == nil {
		return false
	}
	m, ok := readMove(l.Move)
	if !ok || ev.SessionID != m.Old || !m.underWay(e.Now()) {
		return false
	}
	if m.Step == moveTyped && m.PromptID == "" && spec.PromptKey(ev.Prompt) == spec.PromptKey(m.Prompt) {
		m.PromptID = cmp.Or(ev.PromptID, noPromptID)
		if err := e.saveMove(m); err != nil {
			e.Logf("handoff %s: record: %v", e.Pane, err) // the turn's end stops the move
		}
		return false
	}
	out, err := h.HoldReply(holdWhy)
	if err == nil {
		err = appendHeld(e.dirOf(m.Old), held{At: e.Now().UnixMilli(), From: classifyHeldFrom(ev, m.Jobs), Prompt: ev.Prompt})
	}
	if err != nil {
		if stop := e.stopMove(ctx, m, "a message could not be held"); stop != nil {
			err = errors.Join(err, stop)
		}
		e.Logf("handoff %s: hold: %v", e.Pane, err)
		return false
	}
	e.Reply(out)
	e.Logf("handoff %s: held a prompt from %s", e.Pane, classifyHeldFrom(ev, m.Jobs))
	return true
}

// appendHeld adds prompts to dir's, on disk before it returns.
func appendHeld(dir string, hs ...held) error {
	if err := files.PrivateDir(dir); err != nil {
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
		err = errors.Join(files.Remove(filepath.Join(dir, heldFile)), files.Remove(filepath.Join(dir, deliveringFile)))
	}
	if err != nil {
		e.Logf("handoff %s: held prompts of %s: %v", e.Pane, old, err)
	}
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
func (e *Env) deliver(h spec.PromptHolder, ev spec.Event, session string) {
	if e.Reply == nil || !store.ValidName(session) {
		return
	}
	dir := e.dirOf(session)
	waiting := readHeld(dir)
	if len(waiting) == 0 {
		return
	}
	var given []held
	if last, ok := readDelivering(dir); ok {
		given = last.Held // not seen to arrive
	}
	d := delivering{At: e.Now().UnixMilli(), Held: filterDeliveredHeld(given, waiting, ev.Prompt)}
	if err := e.give(h, ev, dir, d); err != nil {
		e.Logf("handoff %s: held prompts: %v", e.Pane, err) // they wait for the next prompt
	}
}

func (e *Env) give(h spec.PromptHolder, ev spec.Event, dir string, d delivering) error {
	held := filepath.Join(dir, heldFile)
	if len(d.Held) == 0 {
		return files.Remove(held)
	}
	d.Note = missed(d.Held)
	if len(d.Note) > h.ContextMax() {
		path := filepath.Join(dir, missedFile)
		if err := files.Write(path, []byte(d.Note+"\n")); err != nil {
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
	if err := files.Write(filepath.Join(dir, deliveringFile), data); err != nil {
		return err
	}
	if err := files.Remove(held); err != nil {
		return err
	}
	e.Reply(out)
	e.Logf("handoff %s: gave %d held", e.Pane, len(d.Held))
	return nil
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
func (e *Env) wakeStep(ctx context.Context, w *Look, h spec.Handoffer, l Live) (waits bool, err error) {
	if !store.ValidName(l.Session) {
		return false, nil
	}
	dir := e.dirOf(l.Session)
	now := e.Now()
	if d, ok := readDelivering(dir); ok {
		switch {
		case h.HoldsContext(l.Transcript, d.Note):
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
	if n == 0 || w.wake.session != l.Session {
		w.wake = wakeState{session: l.Session}
	}
	if l.Flag == attention.Working {
		return n > 0, nil // its turn end looks again
	}
	if e.idle(ctx, w, l) && !l.InMode {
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
		return e.alarm(ctx, w.Agent, strconv.Itoa(n)+" held for the session: your next prompt brings them")
	}
	if !w.wake.typed.IsZero() {
		if left := w.wake.typed.Add(wakeWait).Sub(now); left > 0 {
			w.in(left)
			return true, nil
		}
		return true, alarm()
	}
	text := wakeStopped
	if m, ok := readMove(l.Moved); ok && m.New == l.Session {
		text = wakeMoved
	}
	why, err := e.typeIn(ctx, w, l, text, nil)
	switch {
	case err != nil:
		return true, err
	case why == "":
		w.wake.typed = now
		w.in(wakeWait)
		e.Logf("handoff %s: typed %q for %d held", e.Pane, text, n)
	case now.Sub(w.wake.since) > wakeTry:
		return true, alarm()
	default:
		w.in(PauseRetry)
	}
	return true, nil
}

// putBack makes hs the prompts that wait in dir.
func putBack(dir string, hs []held) error {
	lines, err := store.EncodeRows(hs)
	if err != nil {
		return err
	}
	if err := files.Write(filepath.Join(dir, heldFile), lines); err != nil {
		return err
	}
	return files.Remove(filepath.Join(dir, deliveringFile))
}

// delivered notes that the prompts of d arrived.
func delivered(dir string, d delivering) error {
	if err := store.AppendRows(filepath.Join(dir, deliveredFile), d.Held...); err != nil {
		return err
	}
	return files.Remove(filepath.Join(dir, deliveringFile))
}
