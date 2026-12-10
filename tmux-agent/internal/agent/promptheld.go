package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// A prompt (tmux-agent send) to an agent that works, waits on the user or
// moves would cut into its turn; one to an idle agent whose input box
// holds the user's draft, or whose user just typed, would join the draft
// and send both. It is held instead: kept in a file per pane, oldest
// first; the pane is flagged needs-you while the user's draft or keys are
// in its way, not while the agent is busy. The pane's watcher types the oldest once
// readyFor sees nothing in the way, as for a rename, and the next one
// after that turn's end. It looks at each event it gets anyway (a turn's
// end, the user leaving the pane); a draft cleared sends none, so while a
// prompt is held it also looks heldFirstLook after the hold, then every
// heldLookEvery. A prompt held longer than @agent_prompt_hold is dropped;
// so are all when the agent's run ends.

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
	// typedKeep is how long a typed prompt stays in the file: its
	// waiting `prompt --wait` reads when it was typed.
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
}

// PromptClaim is what ClaimForPrompt did with a prompt.
type PromptClaim int

const (
	promptNone    PromptClaim = iota // an error: nothing was claimed
	PromptClaimed                    // the pane is the prompt's: type it now
	PromptHeld                       // held until the agent idles at an empty box
)

const (
	heldReasonPrefix = "prompt from "
	heldReasonSuffix = " waits behind your draft"
)

func heldReason(from string) string { return heldReasonPrefix + from + heldReasonSuffix }

func isHeldReason(reason string) bool {
	return strings.HasPrefix(reason, heldReasonPrefix) && strings.HasSuffix(reason, heldReasonSuffix)
}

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
	return filepath.Join(store.RuntimeDir(e.getenv), "prompts-"+server+"-"+strings.TrimPrefix(pane, "%")+".json"), nil
}

func readHeldPrompts(path string) []heldPrompt {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var ps []heldPrompt
	if json.Unmarshal(b, &ps) != nil {
		return nil
	}
	return ps
}

// writeHeld writes ps to path, or removes it for none, and the count of
// those that wait on pane.
func (e *Env) writeHeld(ctx context.Context, pane, path string, ps []heldPrompt) error {
	var err error
	if len(ps) == 0 {
		err = removeFile(path)
	} else if err = privateDir(filepath.Dir(path)); err == nil {
		var b []byte
		if b, err = json.Marshal(ps); err == nil {
			err = writeFile(path, b)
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

// holdsPrompt reports whether a prompt to pane, whose agent idles, must
// wait behind the user: the input box holds a draft, or a client that shows
// the pane had a key just now. A box the adapter cannot read holds nothing.
// The caller holds the lock.
func (e *Env) holdsPrompt(ctx context.Context, pane string, a Agent) (bool, error) {
	dr, ok := a.(DraftReader)
	if !ok {
		return false, nil
	}
	screen, err := e.screen(ctx, pane)
	if err != nil {
		return false, err
	}
	draft, readable := dr.Draft(screen)
	if !readable {
		return false, nil
	}
	if draft {
		return true, nil
	}
	return e.typing(ctx, pane)
}

// holdPrompt holds text, from from, on pane, flags the pane when user (a
// draft holds it), and has its watcher look; it returns the prompt's id.
// wait is the channel of a `send --wait`. The caller holds the lock.
func (e *Env) holdPrompt(ctx context.Context, pane string, a Agent, text, from, wait string, user bool) (string, error) {
	path, err := e.heldPath(ctx, pane)
	if err != nil {
		return "", err
	}
	now := e.now()
	ps := append(keepTyped(readHeldPrompts(path), now), heldPrompt{ID: NewPromptChannel(), At: now.UnixMilli(), From: from, Text: text, Wait: wait})
	if err := e.writeHeld(ctx, pane, path, ps); err != nil {
		return "", err
	}
	if user {
		if err := e.flagHeld(ctx, pane, a, waitingOf(ps)[0].From); err != nil {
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

// flagHeld flags pane needs-you for a prompt from from that waits. A
// needs-you notice it replaces (a turn's asks, an orphan's) comes back
// after the held prompt's turn, or when the hold ends without one.
func (e *Env) flagHeld(ctx context.Context, pane string, a Agent, from string) error {
	st, reason, err := e.Core.FlagOf(ctx, pane)
	if err != nil {
		return err
	}
	want := heldReason(from)
	if st == attention.NeedsYou && reason == want {
		return nil
	}
	if st == attention.NeedsYou && !isHeldReason(reason) {
		kept, err := e.Tmux.Output(ctx, "display-message", "-p", "-t", pane, "#{"+attention.OptAfterTurn+"}")
		if err != nil {
			return err
		}
		if kept == "" {
			owner, err := e.Tmux.Output(ctx, "display-message", "-p", "-t", pane, "#{@attention_owner}")
			if err != nil {
				return err
			}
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
// pane is working, and a needs-you notice comes back at the turn's end,
// but a held prompt's own. With wait, the pane keeps that channel for the
// turn's end to signal. The caller holds the lock.
func (e *Env) claimPrompt(ctx context.Context, pane string, a Agent, session string, flag attention.State, reason, text, from, wait string) error {
	if err := e.Core.Seen(ctx, pane); err != nil {
		return err
	}
	opts := map[string]string{optPromptSent: PromptKey(text), optPromptFrom: from}
	if wait != "" {
		opts[attention.OptWait] = wait
	}
	if flag == attention.NeedsYou && !isHeldReason(reason) {
		// The agent idles, and the user still has to look: the flag
		// comes back when the prompt's turn ends.
		opts[attention.OptAfterTurn], opts[attention.OptAfterTurnOwner] = reason, CommandName(a)
	}
	if err := e.optsOf(ctx, pane, opts); err != nil {
		return err
	}
	pe := *e
	pe.Pane = pane
	return pe.markWorking(ctx, a, session)
}

// heldStep goes on with the prompts held on the pane: it drops those held
// too long, and types the oldest once the agent idles at an empty box with
// no key just now; else it says when to look again (w.heldNext), and flags
// the pane when the user's draft or keys are in the way. typed tells that it typed one. The caller holds the lock.
func (e *Env) heldStep(ctx context.Context, w *watchState, l live) (typed bool, err error) {
	w.heldNext = 0
	if l.promptsHeld == 0 {
		return false, nil
	}
	path, err := e.heldPath(ctx, e.Pane)
	if err != nil {
		return false, err
	}
	now := e.now()
	hold := duration(e.globalOpt(ctx, optPromptHold), defaultPromptHold)
	var ps []heldPrompt
	for _, p := range keepTyped(readHeldPrompts(path), now) {
		if p.Typed == 0 && now.Sub(time.UnixMilli(p.At)) >= hold {
			e.logf("prompt %s: dropped a prompt from %s, held %s", e.Pane, p.From, hold)
			continue
		}
		ps = append(ps, p)
	}
	waiting := waitingOf(ps)
	if len(waiting) == 0 {
		return false, errors.Join(e.writeHeld(ctx, e.Pane, path, ps), e.unflagHeld(ctx, e.Pane))
	}
	if err := e.writeHeld(ctx, e.Pane, path, ps); err != nil {
		return false, err
	}
	first := waiting[0]
	expires := time.UnixMilli(first.At).Add(hold).Sub(now)
	takes, err := e.takesPrompt(ctx, e.Pane, l)
	if err != nil {
		return false, err
	}
	if ((l.inTurn() || l.held) && !takes) || e.busy(l) {
		w.heldNext = expires // the turn's end looks again
		return false, nil
	}
	why, err := e.readyFor(ctx, w.a, w.process, l)
	if err != nil {
		return false, err
	}
	if why != "" {
		next := heldLookEvery
		switch {
		case why == whyKeys:
			next = pauseRetry
		case now.Before(time.UnixMilli(first.At).Add(heldFirstLook)):
			next = time.UnixMilli(first.At).Add(heldFirstLook).Sub(now)
		}
		w.heldNext = min(next, expires)
		e.debugf("prompt %s: held, %s; looks again in %v", e.Pane, why, w.heldNext.Round(time.Millisecond))
		if user, err := e.userInWay(ctx, w.a, why); err != nil || !user {
			return false, err // the agent is not idle yet
		}
		return false, e.flagHeld(ctx, e.Pane, w.a, first.From)
	}
	_, reason, err := e.Core.FlagOf(ctx, e.Pane)
	if err != nil {
		return false, err
	}
	for i := range ps {
		if ps[i].ID == first.ID {
			ps[i].Typed = now.UnixMilli()
		}
	}
	if err := e.writeHeld(ctx, e.Pane, path, ps); err != nil {
		return false, err
	}
	if err := e.claimPrompt(ctx, e.Pane, w.a, l.session, l.flag, reason, first.Text, first.From, first.Wait); err != nil {
		return false, err
	}
	if err := e.SendText(ctx, w.a, e.Pane, first.Text); err != nil {
		return true, err
	}
	if first.Wait != "" {
		if _, err := e.Tmux.Run(ctx, "wait-for", "-S", first.Wait); err != nil {
			return true, err
		}
	}
	e.logf("prompt %s: typed the prompt from %s held since %s", e.Pane, first.From, time.UnixMilli(first.At).Format(time.TimeOnly))
	return true, nil
}

// userInWay reports whether what keeps a held prompt from being typed,
// why (readyFor's), is the user's: keys just now, a mode, or a draft in the
// input box.
func (e *Env) userInWay(ctx context.Context, a Agent, why string) (bool, error) {
	if why == whyKeys || why == whyMode {
		return true, nil
	}
	dr, ok := a.(DraftReader)
	if !ok {
		return false, nil
	}
	screen, err := e.screen(ctx, e.Pane)
	if err != nil {
		return false, err
	}
	draft, readable := dr.Draft(screen)
	return draft && readable, nil
}

// globalOpt is a global option's value, "" when unset.
func (e *Env) globalOpt(ctx context.Context, name string) string {
	out, err := e.Tmux.Output(ctx, "show-options", "-gqv", name)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// HeldPrompt tells what became of prompt id held on pane: when it was
// typed, or whether it still waits; neither when it was dropped.
func (e *Env) HeldPrompt(ctx context.Context, pane, id string) (typed time.Time, waits bool, err error) {
	path, err := e.heldPath(ctx, pane)
	if err != nil {
		return time.Time{}, false, err
	}
	for _, p := range readHeldPrompts(path) {
		if p.ID == id {
			if p.Typed != 0 {
				return time.UnixMilli(p.Typed), false, nil
			}
			return time.Time{}, true, nil
		}
	}
	return time.Time{}, false, nil
}

// UnwaitHeld takes the waiting `prompt --wait` off prompt id held on pane:
// it stays held, and its turn signals nothing.
func (e *Env) UnwaitHeld(ctx context.Context, pane, id string) error {
	defer e.lock(ctx)()
	path, err := e.heldPath(ctx, pane)
	if err != nil {
		return err
	}
	ps := readHeldPrompts(path)
	for i := range ps {
		if ps[i].ID == id && ps[i].Typed == 0 {
			ps[i].Wait = ""
			return e.writeHeld(ctx, pane, path, ps)
		}
	}
	return nil
}

// dropHeldPrompts drops the prompts held on pane when its agent's run
// ends: no agent is left to take them. The caller holds the lock.
func (e *Env) dropHeldPrompts(ctx context.Context, pane, why string) error {
	path, err := e.heldPath(ctx, pane)
	if err != nil {
		return err
	}
	ps := readHeldPrompts(path)
	if n := len(waitingOf(ps)); n > 0 {
		e.logf("prompt %s: dropped %d held: %s", pane, n, why)
	}
	if err := removeFile(path); err != nil {
		return err
	}
	return errors.Join(e.optsOf(ctx, pane, map[string]string{OptPromptHeld: ""}), e.unflagHeld(ctx, pane))
}
