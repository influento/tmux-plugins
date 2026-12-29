package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/handoff"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/internal/files"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/proc"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/events"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// A prompt (tmux-agent send) to an agent that works, waits on the user or
// moves would cut into its turn; one to an idle agent whose input box
// holds the user's draft, or whose user just typed, would join the draft
// and send both; one to an agent whose input box the adapter cannot read
// (a dialog) could answer the dialog. It is held instead: kept in a file
// per pane, oldest first; the pane is flagged needs-you while the user's
// draft or keys, or a screen with no box, are in its way, not while the
// agent is busy. The pane's watcher types the oldest once
// readyFor sees nothing in the way, as for a rename, and the next one
// after that turn's end. It looks at each event it gets anyway (a turn's
// end, the user leaving the pane); a draft cleared sends none, so while a
// prompt is held it also looks heldFirstLook after the hold, then every
// heldLookEvery. A prompt held longer than @agent_prompt_hold is dropped,
// but a schedule's, which waits on until the pane goes to another
// conversation; so are all when the agent's run ends.

const (
	// OptPromptHeld is the number of prompts held on the pane.
	OptPromptHeld = "@agent_prompt_held"
	// optPromptHold is how long a prompt waits (global).
	optPromptHold = "@agent_prompt_hold"
)

const (
	defaultPromptHold = time.Hour
	heldFirstLook     = 5 * time.Second
	heldLookEvery     = 10 * time.Second
	// noBoxGrace is how long a screen with no input box waits for one
	// before the pane is flagged: a start, a redraw or agy's
	// "Initializing agent..." shows none for a moment.
	noBoxGrace = 500 * time.Millisecond
	// typedKeep is how long a typed prompt stays in the file: its
	// waiting `send --wait`, or the next look of its schedule, reads when
	// it was typed.
	typedKeep = time.Minute
)

// heldPrompt is one prompt held on a pane.
type heldPrompt struct {
	ID   string `json:"id"`
	At   int64  `json:"at"` // unix ms
	From string `json:"from"`
	Text string `json:"text"`
	// Wait is the channel of a `prompt --wait` that waits on it.
	Wait  string `json:"wait,omitempty"`
	Typed int64  `json:"typed,omitempty"` // unix ms; 0 while it waits
	// Schedule tells a schedule's prompt, whose id is the schedule's.
	Schedule bool `json:"schedule,omitempty"`
}

// PromptClaim is what ClaimForPrompt did with a prompt.
type PromptClaim int

const (
	promptNone    PromptClaim = iota // an error: nothing was claimed
	PromptClaimed                    // the pane is the prompt's: type it now
	PromptHeld                       // held until the agent idles at an empty box
)

// What keeps a held prompt from the input box, the end of its flag's
// reason: the user's draft or keys, or a screen with no box to read.
const (
	heldReasonPrefix = "prompt from "
	heldByDraft      = " waits behind your draft"
	heldByNoBox      = " waits for the input box"
)

// heldReason: a prompt from "" is the user's.
func heldReason(from, by string) string {
	return heldReasonPrefix + cmp.Or(from, handoff.FromUser) + by
}

func isHeldReason(reason string) bool {
	return strings.HasPrefix(reason, heldReasonPrefix) &&
		(strings.HasSuffix(reason, heldByDraft) || strings.HasSuffix(reason, heldByNoBox))
}

const (
	heldFilePrefix = "prompts-"
	heldFileSuffix = ".json"
)

// heldPath is the file of the prompts held on pane, of this tmux server.
func (e *Env) heldPath(ctx context.Context, pane string) (string, error) {
	server := strconv.Itoa(e.server())
	if e.server() == 0 {
		out, err := e.Tmux.Output(ctx, "display-message", "-p", "#{pid}")
		if err != nil {
			return "", err
		}
		server = strings.TrimSpace(out)
	}
	return filepath.Join(store.RuntimeDir(e.getenv), heldFilePrefix+server+"-"+strings.TrimPrefix(pane, "%")+heldFileSuffix), nil
}

// parseHeldFile extracts the tmux server pid and pane id ("%N") from a
// prompts-<server>-<pane>.json filename.
func parseHeldFile(name string) (server int, pane string, ok bool) {
	if !strings.HasPrefix(name, heldFilePrefix) || !strings.HasSuffix(name, heldFileSuffix) {
		return 0, "", false
	}
	body := strings.TrimSuffix(strings.TrimPrefix(name, heldFilePrefix), heldFileSuffix)
	srvStr, paneNum, found := strings.Cut(body, "-")
	if !found || paneNum == "" {
		return 0, "", false
	}
	srv, err := strconv.Atoi(srvStr)
	if err != nil || srv <= 0 {
		return 0, "", false
	}
	if _, err := strconv.Atoi(paneNum); err != nil {
		return 0, "", false
	}
	return srv, "%" + paneNum, true
}

// errHeldDamaged tells a hold file that is no list of prompts: unlike a
// failed read, no later try gets it.
var errHeldDamaged = errors.New("damaged")

// readHeldPrompts reads the hold file at path; a missing one holds none.
func readHeldPrompts(path string) ([]heldPrompt, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("held prompts: %w", err)
	}
	var ps []heldPrompt
	if err := json.Unmarshal(b, &ps); err != nil {
		return nil, fmt.Errorf("held prompts: %s: %w: %w", path, errHeldDamaged, err)
	}
	return ps, nil
}

// heldDamagedSuffix ends the name a damaged hold file is kept under.
const heldDamagedSuffix = ".damaged"

// loadHeldPrompts is readHeldPrompts for a caller that writes the file
// next: a damaged one is moved aside and logged, so the pane can hold
// prompts again. The caller holds the lock.
func (e *Env) loadHeldPrompts(path string) ([]heldPrompt, error) {
	ps, err := readHeldPrompts(path)
	if !errors.Is(err, errHeldDamaged) {
		return ps, err
	}
	aside := path + heldDamagedSuffix
	if rerr := os.Rename(path, aside); rerr != nil {
		return nil, errors.Join(err, rerr)
	}
	e.logf("%v; kept as %s", err, aside)
	return nil, nil
}

// writeHeld writes ps to path, or removes it for none, and the count of
// those that wait on pane.
func (e *Env) writeHeld(ctx context.Context, pane, path string, ps []heldPrompt) error {
	var err error
	if len(ps) == 0 {
		err = files.Remove(path)
	} else if err = files.PrivateDir(filepath.Dir(path)); err == nil {
		var b []byte
		if b, err = json.Marshal(ps); err == nil {
			err = store.ReplaceFile(path, b)
		}
	}
	if err != nil {
		return err
	}
	n := ""
	if w := len(waitingOf(ps)); w > 0 {
		n = strconv.Itoa(w)
	}
	return e.optsOf(ctx, pane, map[string]string{OptPromptHeld: n})
}

// waitingOf are the prompts of ps not typed yet, oldest first.
func waitingOf(ps []heldPrompt) []heldPrompt {
	var w []heldPrompt
	for _, p := range ps {
		if p.Typed == 0 {
			w = append(w, p)
		}
	}
	return w
}

// holdsPrompt says what a prompt to pane, whose agent idles, must wait
// for (heldByDraft, heldByNoBox), "" for nothing: the input box holds a
// draft, a client that shows the pane had a key just now, or the adapter
// reads no box on the screen. An adapter with no DraftReader holds
// nothing. The caller holds the lock.
func (e *Env) holdsPrompt(ctx context.Context, pane string, a Agent) (string, error) {
	if _, ok := a.(spec.DraftReader); !ok {
		return "", nil
	}
	if by, err := e.boxHolds(ctx, pane, a); err != nil || by != "" {
		return by, err
	}
	if typing, err := e.typing(ctx, pane); err != nil || !typing {
		return "", err
	}
	return heldByDraft, nil
}

// boxHolds says what on pane's screen keeps a prompt from the input box of
// a, as its DraftReader reads it: a draft (heldByDraft) or no box
// (heldByNoBox); "" for an empty box or an adapter with no DraftReader.
func (e *Env) boxHolds(ctx context.Context, pane string, a Agent) (string, error) {
	dr, ok := a.(spec.DraftReader)
	if !ok {
		return "", nil
	}
	screen, err := e.screen(ctx, pane)
	if err != nil {
		return "", err
	}
	switch draft, readable := dr.Draft(screen); {
	case !readable:
		return heldByNoBox, nil
	case draft:
		return heldByDraft, nil
	}
	return "", nil
}

// holdPrompt holds pr on pane, flags the pane when by (what
// holdsPrompt says) is the user's draft or keys, and has its watcher look
// (which flags a screen with no box after noBoxGrace); it returns the
// prompt's id. A schedule's prompt that the pane holds already stays the
// one it is. The caller holds the lock.
func (e *Env) holdPrompt(ctx context.Context, pane string, a Agent, pr Prompt, by string) (string, error) {
	path, err := e.heldPath(ctx, pane)
	if err != nil {
		return "", err
	}
	ps, err := e.loadHeldPrompts(path)
	if err != nil {
		return "", err
	}
	now := e.now()
	ps = keepTyped(ps, now)
	if pr.Schedule != "" {
		if slices.ContainsFunc(ps, func(p heldPrompt) bool { return p.ID == pr.Schedule && p.Typed == 0 }) {
			return pr.Schedule, nil
		}
		// One typed before that got no receipt: this one takes its place.
		ps = slices.DeleteFunc(ps, func(p heldPrompt) bool { return p.ID == pr.Schedule })
	}
	ps = append(ps, heldPrompt{ID: cmp.Or(pr.Schedule, NewPromptChannel()), At: now.UnixMilli(), From: pr.From, Text: pr.Text, Wait: pr.Wait, Schedule: pr.Schedule != ""})
	if err := e.writeHeld(ctx, pane, path, ps); err != nil {
		return "", err
	}
	if by == heldByDraft {
		if err := e.flagHeld(ctx, pane, a, waitingOf(ps)[0].From, by); err != nil {
			return "", err
		}
	}
	if !e.wake(pane, wakeLook) {
		if err := e.WatchAll(ctx); err != nil {
			e.logf("prompt %s: watcher: %v", pane, err)
		}
	}
	return ps[len(ps)-1].ID, nil
}

// keepTyped drops the typed prompts of ps older than typedKeep.
func keepTyped(ps []heldPrompt, now time.Time) []heldPrompt {
	var out []heldPrompt
	for _, p := range ps {
		if p.Typed == 0 || now.Sub(time.UnixMilli(p.Typed)) < typedKeep {
			out = append(out, p)
		}
	}
	return out
}

// flagHeld flags pane needs-you for a prompt from from that waits for
// by. A needs-you notice it replaces (a turn's asks, an orphan's) comes
// back after the held prompt's turn (asks only after one cut short), or
// when the hold ends without one.
func (e *Env) flagHeld(ctx context.Context, pane string, a Agent, from, by string) error {
	st, reason, err := e.Core.FlagOf(ctx, pane)
	if err != nil {
		return err
	}
	want := heldReason(from, by)
	if st == attention.NeedsYou && reason == want {
		return nil
	}
	if st == attention.NeedsYou && !isHeldReason(reason) {
		out, err := e.Tmux.Output(ctx, "display-message", "-p", "-t", pane, "#{@attention_owner}\x1f#{"+attention.OptAfterTurn+"}")
		if err != nil {
			return err
		}
		if owner, kept, _ := strings.Cut(out, "\x1f"); kept == "" {
			if err := e.optsOf(ctx, pane, map[string]string{attention.OptAfterTurn: reason, attention.OptAfterTurnOwner: owner}); err != nil {
				return err
			}
		}
	}
	_, _, err = e.Core.Set(ctx, pane, attention.Flag{State: attention.NeedsYou, Reason: want, Owner: CommandName(a)})
	return err
}

// unflagHeld takes pane's needs-you flag of a held prompt away.
func (e *Env) unflagHeld(ctx context.Context, pane string) error {
	st, reason, err := e.Core.FlagOf(ctx, pane)
	if err != nil || st != attention.NeedsYou || !isHeldReason(reason) {
		return err
	}
	return e.Core.Clear(ctx, pane)
}

// claimPrompt takes the pane for a prompt of text from the agent in
// window from, as the agent's prompt hook would: a done flag is seen, the
// pane is working, and a needs-you notice comes back at the turn's end
// (asks only at one cut short), but a held prompt's own. With wait, the pane keeps that channel for the
// turn's end to signal. The caller holds the lock.
func (e *Env) claimPrompt(ctx context.Context, pane string, a Agent, session string, flag attention.State, reason, text, from, wait string) error {
	if err := e.Core.Seen(ctx, pane); err != nil {
		return err
	}
	opts := map[string]string{optPromptSent: spec.PromptKey(text), optPromptFrom: from}
	if wait != "" {
		opts[attention.OptWait] = wait
	}
	if flag == attention.NeedsYou && !isHeldReason(reason) {
		// The agent idles, and the user still has to look: the flag
		// comes back when the prompt's turn ends (markTurnEnd).
		opts[attention.OptAfterTurn], opts[attention.OptAfterTurnOwner] = reason, CommandName(a)
	}
	if err := e.optsOf(ctx, pane, opts); err != nil {
		return err
	}
	pe := *e
	pe.Pane = pane
	return pe.markWorking(ctx, a, session)
}

// heldQueue carries the pruned queue state for one heldStep look.
type heldQueue struct {
	path    string
	ps      []heldPrompt
	first   heldPrompt
	last    bool // first is the only waiting prompt
	now     time.Time
	expires time.Duration
}

// heldStep goes on with the prompts held on the pane: it drops those held
// too long, and types the oldest once the agent idles at an empty box with
// no key just now; else it says when to look again (w.heldNext), and flags
// the pane when the user's draft or keys are in the way, or no box shows
// for noBoxGrace. typed tells that it typed one; one that did not go in
// stays held. The caller holds the lock.
func (e *Env) heldStep(ctx context.Context, w *watchState, l live) (typed bool, err error) {
	w.heldNext = 0
	if l.promptsHeld == 0 && !w.heldTyped {
		return false, nil
	}
	path, err := e.heldPath(ctx, e.Pane)
	if err != nil {
		return false, err
	}
	all, err := e.loadHeldPrompts(path)
	if err != nil {
		w.heldNext = heldLookEvery
		return false, err
	}
	now := e.now()
	hold := handoff.Duration(e.globalOpt(ctx, optPromptHold), defaultPromptHold)
	ps, between := e.pruneHeldPrompts(ctx, l, all, now, hold)
	waiting := waitingOf(ps)
	if len(waiting) == 0 {
		w.heldNext = typedPruneIn(ps, now)
		w.heldTyped = w.heldNext > 0
		return false, errors.Join(e.writeHeld(ctx, e.Pane, path, ps), e.unflagHeld(ctx, e.Pane))
	}
	if err := e.writeHeld(ctx, e.Pane, path, ps); err != nil {
		return false, err
	}
	first := waiting[0]
	expires := time.UnixMilli(first.At).Add(hold).Sub(now)
	if first.Schedule {
		expires = hold // never: a look then does no harm
	}
	if between || ((l.inTurn() || l.held) && !l.takesPrompt()) || e.busy(l) {
		w.heldNext = expires // the turn's end, or the session's start, looks again
		w.noBoxSince = time.Time{}
		return false, nil
	}
	why, err := e.readyFor(ctx, w.a, w.process, l)
	if err != nil {
		return false, err
	}
	q := heldQueue{
		path:    path,
		ps:      ps,
		first:   first,
		last:    len(waiting) == 1,
		now:     now,
		expires: expires,
	}
	if why != "" {
		return false, e.heldBlocked(ctx, w, q, why)
	}
	w.noBoxSince = time.Time{}
	return e.typeHeldPrompt(ctx, w, l, q)
}

// pruneHeldPrompts drops expired typed prompts, waiting prompts held past
// hold, and schedule prompts whose conversation moved off the pane. between
// reports that a schedule prompt waits for the pane's next conversation.
func (e *Env) pruneHeldPrompts(ctx context.Context, l live, all []heldPrompt, now time.Time, hold time.Duration) (ps []heldPrompt, between bool) {
	for _, p := range keepTyped(all, now) {
		if p.Typed == 0 && !p.Schedule && now.Sub(time.UnixMilli(p.At)) >= hold {
			e.logf("prompt %s: dropped a prompt from %s, held %s", e.Pane, p.From, hold)
			e.emitFor(l, events.Event{Kind: events.SendDropped, From: p.From, To: l.windowName, Reason: "held " + hold.String()})
			continue
		}
		if p.Typed == 0 && p.Schedule {
			here, away := e.scheduleHere(ctx, l, p.ID)
			if away {
				continue
			}
			between = between || !here
		}
		ps = append(ps, p)
	}
	return ps, between
}

// heldBlocked schedules the next look when readyFor reports why the pane
// cannot take q.first yet, and flags the pane once the user (or a missing
// box past noBoxGrace) is in the way.
func (e *Env) heldBlocked(ctx context.Context, w *watchState, q heldQueue, why string) error {
	next := heldLookEvery
	switch {
	case why == whyKeys:
		next = pauseRetry
	case q.now.Before(time.UnixMilli(q.first.At).Add(heldFirstLook)):
		next = time.UnixMilli(q.first.At).Add(heldFirstLook).Sub(q.now)
	}
	w.heldNext = min(next, q.expires)
	e.debugf("prompt %s: held, %s; looks again in %v", e.Pane, why, w.heldNext.Round(time.Millisecond))
	by, err := e.userInWay(ctx, w.a, why)
	if err != nil {
		return err
	}
	if by != heldByNoBox {
		w.noBoxSince = time.Time{}
	}
	switch by {
	case "":
		return nil // the agent is not idle yet
	case heldByNoBox:
		if w.noBoxSince.IsZero() {
			w.noBoxSince = q.now
		}
		if wait := noBoxGrace - q.now.Sub(w.noBoxSince); wait > 0 {
			w.heldNext = min(w.heldNext, wait)
			return nil
		}
	}
	return e.flagHeld(ctx, e.Pane, w.a, q.first.From, by)
}

// markPromptTyped returns a copy of ps updated for typing first: prompts
// with a waiter or schedule keep a typed timestamp until typedKeep; others
// are removed.
func markPromptTyped(ps []heldPrompt, first heldPrompt, now time.Time) []heldPrompt {
	updated := slices.Clone(ps)
	if first.Wait != "" || first.Schedule {
		for i := range updated {
			if updated[i].ID == first.ID {
				updated[i].Typed = now.UnixMilli()
			}
		}
		return updated
	}
	return slices.DeleteFunc(updated, func(p heldPrompt) bool { return p.ID == first.ID })
}

// typeHeldPrompt persists the queue update, claims the pane, types q.first,
// and signals any waiter. If persisting, claiming, or typing fails before
// the text reaches the pane, it rolls back the side effects that ran and
// schedules another look.
func (e *Env) typeHeldPrompt(ctx context.Context, w *watchState, l live, q heldQueue) (bool, error) {
	_, reason, err := e.Core.FlagOf(ctx, e.Pane)
	if err != nil {
		return false, err
	}
	updated := markPromptTyped(q.ps, q.first, q.now)
	rollback := func(cause error, claimed bool) (bool, error) {
		w.heldTyped = true // look again, also when the count can't be set
		w.heldNext = min(heldLookEvery, q.expires)
		return false, errors.Join(cause, e.giveBackHeld(ctx, w.a, l.session, q.path, q.ps, q.first, claimed))
	}
	if err := e.writeHeld(ctx, e.Pane, q.path, updated); err != nil {
		return rollback(err, false)
	}
	if err := e.claimPrompt(ctx, e.Pane, w.a, l.session, l.flag, reason, q.first.Text, q.first.From, q.first.Wait); err != nil {
		return rollback(err, true)
	}
	if err := e.SendText(ctx, w.a, e.Pane, q.first.Text); err != nil && !errors.Is(err, errPasted) {
		return rollback(err, true)
	}
	if q.first.Wait != "" || q.first.Schedule {
		w.heldTyped = true
		if q.last {
			w.heldNext = typedPruneIn(updated, q.now)
		}
	} else if q.last {
		w.heldNext = typedPruneIn(updated, q.now)
		w.heldTyped = w.heldNext > 0
	}
	if q.first.Wait != "" {
		// Also past the end of ctx, which can be why SendText gave errPasted.
		if _, err := e.Tmux.Run(context.WithoutCancel(ctx), "wait-for", "-S", q.first.Wait); err != nil {
			return true, err
		}
	}
	e.emitFor(l, events.Event{Kind: events.SendTyped, From: q.first.From, To: l.windowName})
	e.logf("prompt %s: typed the prompt from %s held since %s", e.Pane, q.first.From, time.UnixMilli(q.first.At).Format(time.TimeOnly))
	return true, nil
}

// giveBackHeld holds first again after typeHeldPrompt could not type it: ps,
// the prompts as they were, go back to path, and when claimed is true the
// wait option and claim are undone too. It works on past the end of ctx,
// which can be why the typing failed.
func (e *Env) giveBackHeld(ctx context.Context, a Agent, session, path string, ps []heldPrompt, first heldPrompt, claimed bool) error {
	ctx = context.WithoutCancel(ctx)
	errs := []error{e.writeHeld(ctx, e.Pane, path, ps)}
	if claimed {
		if first.Wait != "" {
			errs = append(errs, e.optsOf(ctx, e.Pane, map[string]string{attention.OptWait: ""}))
		}
		errs = append(errs, e.unclaimPrompt(ctx, e.Pane, a, session))
	}
	return errors.Join(errs...)
}

// userInWay says what of the user's keeps a held prompt from being typed,
// why (readyFor's), as holdsPrompt does: keys just now, a mode or a draft
// in the input box (heldByDraft), or a screen with no box (heldByNoBox);
// "" when the agent is not idle yet.
func (e *Env) userInWay(ctx context.Context, a Agent, why string) (string, error) {
	switch why {
	case whyKeys, whyMode:
		return heldByDraft, nil
	case whyClosing:
		return "", nil // not the user's
	}
	return e.boxHolds(ctx, e.Pane, a)
}

// globalOpt is a global option's value, "" when unset.
func (e *Env) globalOpt(ctx context.Context, name string) string {
	out, err := e.Tmux.Output(ctx, "show-options", "-gqv", name)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// typedPruneIn is how long until the oldest typed prompt in ps expires,
// or 0 when ps has none.
func typedPruneIn(ps []heldPrompt, now time.Time) time.Duration {
	var soonest time.Duration
	for _, p := range ps {
		if p.Typed == 0 {
			continue
		}
		d := max(time.UnixMilli(p.Typed).Add(typedKeep).Sub(now), time.Millisecond)
		if soonest == 0 || d < soonest {
			soonest = d
		}
	}
	return soonest
}

// HeldPrompt tells what became of prompt id held on pane: when it was
// typed, or whether it still waits; neither when it was dropped. Reading
// a typed prompt consumes its record so the hold file does not linger.
func (e *Env) HeldPrompt(ctx context.Context, pane, id string) (typed time.Time, waits bool, err error) {
	path, err := e.heldPath(ctx, pane)
	if err != nil {
		return time.Time{}, false, err
	}
	ps, err := readHeldPrompts(path)
	if err != nil {
		return time.Time{}, false, err
	}
	for _, p := range ps {
		if p.ID == id {
			if p.Typed != 0 {
				e.consumeTyped(ctx, path, id)
				return time.UnixMilli(p.Typed), false, nil
			}
			return time.Time{}, true, nil
		}
	}
	return time.Time{}, false, nil
}

// consumeTyped removes a typed prompt record after its waiter read it,
// deleting the hold file if nothing remains.
func (e *Env) consumeTyped(ctx context.Context, path, id string) {
	defer e.lock(ctx)()
	ps, err := e.loadHeldPrompts(path)
	if err != nil {
		e.logf("%v", err)
		return
	}
	ps = keepTyped(ps, e.now())
	ps = slices.DeleteFunc(ps, func(p heldPrompt) bool { return p.ID == id && p.Typed != 0 })
	if len(ps) == 0 {
		_ = files.Remove(path)
		return
	}
	if b, err := json.Marshal(ps); err == nil {
		_ = store.ReplaceFile(path, b)
	}
}

// UnwaitHeld takes the waiting `prompt --wait` off prompt id held on pane:
// it stays held, and its turn signals nothing.
func (e *Env) UnwaitHeld(ctx context.Context, pane, id string) error {
	defer e.lock(ctx)()
	path, err := e.heldPath(ctx, pane)
	if err != nil {
		return err
	}
	ps, err := e.loadHeldPrompts(path)
	if err != nil {
		return err
	}
	for i := range ps {
		if ps[i].ID == id && ps[i].Typed == 0 {
			ps[i].Wait = ""
			return e.writeHeld(ctx, pane, path, ps)
		}
	}
	return nil
}

// dropHeldFile removes pane's hold file and records any waiting prompts in
// it as dropped. The caller holds the lock.
func (e *Env) dropHeldFile(pane, path, why string) error {
	ps, err := readHeldPrompts(path)
	if err != nil {
		e.logf("prompt %s: dropped a hold file: %s: %v", pane, why, err)
	}
	if n := len(waitingOf(ps)); n > 0 {
		e.logf("prompt %s: dropped %d held: %s", pane, n, why)
	}
	for _, p := range waitingOf(ps) {
		e.emit(events.Event{Kind: events.SendDropped, Pane: pane, From: p.From, Reason: why})
	}
	return files.Remove(path)
}

// dropHeldPrompts drops the prompts held on pane when its agent's run
// ends: no agent is left to take them. The caller holds the lock.
func (e *Env) dropHeldPrompts(ctx context.Context, pane, why string) error {
	path, err := e.heldPath(ctx, pane)
	if err != nil {
		return err
	}
	if err := e.dropHeldFile(pane, path, why); err != nil {
		return err
	}
	return errors.Join(e.optsOf(ctx, pane, map[string]string{OptPromptHeld: ""}), e.unflagHeld(ctx, pane))
}

// pruneHeldFiles removes hold files of panes that closed on this server, of
// tmux servers that no longer run, and expired typed prompts on live panes.
// The caller does not hold the lock.
func (e *Env) pruneHeldFiles(ctx context.Context, server int, livePanes map[string]bool) error {
	dir := store.RuntimeDir(e.getenv)
	des, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	type stale struct {
		path       string
		pane       string
		deadServer bool
		pruneTyped bool
	}
	now := e.now()
	var todo []stale
	for _, de := range des {
		if de.IsDir() {
			continue
		}
		srv, pane, ok := parseHeldFile(de.Name())
		if !ok {
			continue
		}
		path := filepath.Join(dir, de.Name())
		switch {
		case server > 0 && srv == server && !livePanes[pane]:
			todo = append(todo, stale{path: path, pane: pane})
		case server > 0 && srv == server:
			// A failed read is for the file's users to tell: it must not
			// stop the sweep.
			if ps, err := readHeldPrompts(path); errors.Is(err, errHeldDamaged) || len(keepTyped(ps, now)) < len(ps) {
				todo = append(todo, stale{path: path, pane: pane, pruneTyped: true})
			}
		case srv != server:
			if _, err := proc.ReadProc(srv); errors.Is(err, os.ErrNotExist) {
				todo = append(todo, stale{path: path, pane: pane, deadServer: true})
			}
		}
	}
	if len(todo) == 0 {
		return nil
	}
	defer e.lock(ctx)()
	var errs []error
	for _, s := range todo {
		switch {
		case s.deadServer:
			errs = append(errs, files.Remove(s.path))
		case s.pruneTyped:
			ps, err := e.loadHeldPrompts(s.path)
			if err != nil {
				e.logf("%v", err)
				continue
			}
			kept := keepTyped(ps, e.now())
			if len(kept) == len(ps) {
				continue
			}
			if len(kept) == 0 {
				errs = append(errs, files.Remove(s.path))
			} else if b, err := json.Marshal(kept); err != nil {
				errs = append(errs, err)
			} else {
				errs = append(errs, store.ReplaceFile(s.path, b))
			}
		default:
			errs = append(errs, e.dropHeldFile(s.pane, s.path, "the pane closed"))
		}
	}
	return errors.Join(errs...)
}
