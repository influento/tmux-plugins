package contract

import (
	"slices"
	"testing"
	"time"
)

// shownWait is how long a test watches that nothing is typed into a pane
// that a client shows.
const shownWait = 3 * time.Second

// fullSoon has a turn end with a full context an hour before its cache
// goes cold: the move begins at once, long before its time.
func fullSoon() map[string]string {
	return map[string]string{"@agent_handoff_lead": "1m", "@agent_handoff_full": "10"}
}

// A full context moves at once, but not under the user's eyes: it waits
// while an attached client shows the pane, focused or not. The pane is
// shown when it is in the window the client shows, and no other pane of it
// is zoomed. Once no client shows it, it moves.
func TestHandoffShownFull(t *testing.T) {
	t.Parallel()
	h, other := shownStart(t, fullSoon())
	h.say(t, "turn")
	shownWaits(t, h, other)
}

func TestHandoffShownSplit(t *testing.T) {
	t.Parallel()
	h, other := shownStart(t, fullSoon())
	h.MustTmux(t, "split-window", "-t", h.pane)
	h.say(t, "turn")
	shownWaits(t, h, other)
}

func TestHandoffShownZoomed(t *testing.T) {
	t.Parallel()
	h, _ := shownStart(t, fullSoon())
	split := h.MustTmux(t, "split-window", "-t", h.pane, "-P", "-F", "#{pane_id}")
	h.MustTmux(t, "resize-pane", "-Z", "-t", split)
	h.say(t, "turn")
	h.waitMoved(t)
}

// When the cache is about to go cold, no client keeps a move, a compaction
// or a ping off.
func TestShownAtItsTime(t *testing.T) {
	t.Parallel()
	t.Run("idle move", func(t *testing.T) {
		t.Parallel()
		h, _ := shownStart(t, nil)
		h.say(t, "turn")
		h.waitMoved(t)
	})
	t.Run("full move", func(t *testing.T) {
		t.Parallel()
		h, _ := shownStart(t, map[string]string{"@agent_handoff_full": "10"})
		h.say(t, "turn")
		h.waitMoved(t)
	})
	t.Run("ping", func(t *testing.T) {
		t.Parallel()
		h, _ := shownStart(t, map[string]string{"@agent_handoff": "on", "@agent_handoff_lead": "3m"})
		h.pingDue(t)
		h.waitLine(t, warmPing)
	})
}

// A ping that a mode of the pane keeps off goes in once the mode ends,
// while the cache is still warm.
func TestWarmAfterMode(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, map[string]string{"@agent_handoff": "on", "@agent_handoff_lead": "3m"})
	h.write(t, "turn.hold", "")
	h.write(t, "call_at", time.Now().Add(-58*time.Minute).UTC().Format("2006-01-02T15:04:05.000Z"))
	h.typeLine(t, "hello")
	h.waitOpt(t, "@attention", "working")
	h.MustTmux(t, "copy-mode", "-t", h.pane)
	h.remove(t, "turn.hold")
	h.waitLog(t, "handoff "+h.pane+": waits: the pane is in a mode")
	if slices.Contains(h.lines(), warmPing) {
		t.Fatal("pinged a pane in copy mode")
	}
	h.MustTmux(t, "send-keys", "-X", "-t", h.pane, "cancel")
	h.look(t)
	h.waitLine(t, warmPing)
}

// shownWaits checks that the move waits on the client, then sends the
// client to another window and waits for the move.
func shownWaits(t *testing.T, h *handoffEnv, other string) {
	t.Helper()
	h.waitLog(t, "handoff "+h.pane+": waits: a client shows the pane")
	deadline := time.Now().Add(shownWait)
	for time.Now().Before(deadline) {
		if got := h.lines(); slices.Contains(got, "/handoff auto") {
			t.Fatalf("typed %q while a client shows the pane", got)
		}
		time.Sleep(50 * time.Millisecond)
	}
	h.MustTmux(t, "select-window", "-t", other)
	h.look(t)
	h.waitMoved(t)
}

// shownStart makes a second window, puts the pane's window first, and
// attaches a client without the focus.
func shownStart(t *testing.T, opts map[string]string, stubEnv ...string) (h *handoffEnv, other string) {
	t.Helper()
	h = newHandoff(t, opts, stubEnv...)
	h.answer(t, goodBlock)
	other = h.MustTmux(t, "new-window", "-d", "-t", "proj-a:", "-P", "-F", "#{window_id}")
	h.MustTmux(t, "select-window", "-t", h.pane)
	h.Attach(t, "proj-a", 120, 40)
	return h, other
}
