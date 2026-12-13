package contract

import (
	"slices"
	"testing"
	"time"
)

// shownWait is how long a test watches that nothing is typed into a pane
// that a client shows.
const shownWait = 3 * time.Second

// A move waits while an attached client shows the pane, focused or not: the
// pane is in the window the client shows, and no other pane of it is
// zoomed. Once no client shows it, it moves.
func TestHandoffShown(t *testing.T) {
	t.Parallel()
	t.Run("zoomed", func(t *testing.T) {
		t.Parallel()
		h, _ := shownStart(t, nil)
		split := h.MustTmux(t, "split-window", "-t", h.pane, "-P", "-F", "#{pane_id}")
		h.MustTmux(t, "resize-pane", "-Z", "-t", split)
		h.say(t, "turn")
		h.waitMoved(t)
	})
	t.Run("cold", func(t *testing.T) {
		t.Parallel()
		h, _ := shownStart(t, nil, "STUB_CALL_AT=2000-01-01T00:00:00.000Z")
		h.say(t, "turn")
		const why = "a client showed the pane until the cache went cold"
		h.waitLog(t, "handoff "+h.pane+": skipped: "+why)
		h.wantHandoffs(t, handoffLine{What: "skipped", Old: sessionA, Trigger: "idle", Before: contextBefore, Why: why})
		if got := h.lines(); slices.Contains(got, "/handoff auto") {
			t.Errorf("typed %q, want no handoff prompt", got)
		}
	})
}

func TestHandoffShownFull(t *testing.T) {
	t.Parallel()
	h, other := shownStart(t, map[string]string{"@agent_handoff_lead": "1m", "@agent_handoff_full": "10"})
	h.say(t, "turn")
	shownWaits(t, h, other)
}

func TestHandoffShownSplit(t *testing.T) {
	t.Parallel()
	h, other := shownStart(t, nil)
	h.MustTmux(t, "split-window", "-t", h.pane)
	h.say(t, "turn")
	shownWaits(t, h, other)
}

func TestHandoffShownUnfocused(t *testing.T) {
	t.Parallel()
	h, other := shownStart(t, nil)
	h.say(t, "turn")
	shownWaits(t, h, other)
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
