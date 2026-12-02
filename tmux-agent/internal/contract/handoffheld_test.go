package contract

import (
	"net"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
)

func (h *handoffEnv) waitOpt(t *testing.T, name, want string) {
	t.Helper()
	tmuxtest.WaitFor(t, 10*time.Second, name+" "+want, func() bool { return h.opt(t, name) == want })
}

// settle waits until the Stop hook of the turn is over and the pane's
// watcher looked at all that came before, as when another hook of the Stop
// runs for long: the watcher's next look is the one that sees the agent
// idle. A look that counts the runs sets the list again; it starts only
// after the wake that asks for it, which comes after the hook's.
func (h *handoffEnv) settle(t *testing.T) {
	t.Helper()
	h.waitExists(t, "agent.stopped")
	socks, err := filepath.Glob(filepath.Join(h.RuntimeDir, "tmux-agent", "watch-*.sock"))
	if err != nil || len(socks) != 1 {
		t.Fatalf("the watcher's socket: %q, %v", socks, err)
	}
	const mark = "settle"
	h.MustTmux(t, "set-option", "-p", "-t", h.pane, "@agent_nested", mark)
	c, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: socks[0], Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }() // sent
	if _, err := c.Write([]byte("scan")); err != nil {
		t.Fatal(err)
	}
	tmuxtest.WaitFor(t, 10*time.Second, "a look that counts the runs", func() bool { return h.opt(t, "@agent_nested") != mark })
}

// A turn whose end the watcher sees, not a hook, is taken on, with nothing
// else to wake the watcher: a Stop that ran beside another hook of the
// agent's, and a turn that ended while a run it started ran on.
func TestHandoffHeldTurn(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, file, held, release string }{
		{name: "arms", file: "beside", held: "hook"},
		{name: "runs", file: "runs", held: "1", release: "inner.release"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newHandoff(t, map[string]string{"@agent_handoff_lead": "1m"})
			h.write(t, tc.file, "")
			h.typeLine(t, "turn")
			h.waitOpt(t, "@agent_held", tc.held)
			h.settle(t)
			if tc.release != "" {
				h.write(t, tc.release, "")
			} else {
				h.remove(t, tc.file)
			}
			tmuxtest.WaitFor(t, 10*time.Second, "@agent_handoff_at", func() bool { return h.opt(t, "@agent_handoff_at") != "" })
			h.wantOpt(t, "@agent_held", "")
		})
	}
	t.Run("moves", func(t *testing.T) {
		t.Parallel()
		h := newHandoff(t, map[string]string{"@agent_handoff_lead": "1m"})
		h.answer(t, goodBlock)
		h.say(t, "turn")
		h.wantOpt(t, "@agent_handoff_armed", "1")
		h.remove(t, "agent.stopped")
		h.write(t, "beside", "")
		h.MustTmux(t, "set-option", "-g", "@agent_handoff_lead", fireSoon)
		h.look(t)
		h.waitOpt(t, "@agent_held", "hook")
		h.settle(t)
		h.remove(t, "beside")
		session := h.waitMoved(t)
		h.wantHandoffs(t, movedLine("moved", session, "idle"))
	})
}

// A turn that asks the user, whose end other hooks of the Stop or a run it
// started hold, flags needs-you when the hold ends.
func TestHeldTurnAsks(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, file, held, release string }{
		{name: "hooks", file: "beside", held: "hook"},
		{name: "runs", file: "runs", held: "1", release: "inner.release"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newHandoff(t, map[string]string{"@agent_handoff_lead": "1m"})
			h.write(t, "agent.said", "## 🔴 Needs you\n\n- **Approve** the entry\n")
			h.write(t, tc.file, "")
			h.typeLine(t, "turn")
			h.waitOpt(t, "@agent_held", tc.held)
			h.settle(t)
			h.wantFlag(t, "working", "")
			if tc.release != "" {
				h.write(t, tc.release, "")
			} else {
				h.remove(t, tc.file)
			}
			h.waitOpt(t, "@attention", "needs-you")
			h.wantFlag(t, "needs-you", "1 ask: Approve the entry")
			h.wantOpt(t, "@agent_held", "")
		})
	}
}

// A handoff turn that meets the usage limit stops and says so; a move
// does not fire near the 5-hour limit.
func TestHandoffLimit(t *testing.T) {
	t.Parallel()
	t.Run("stop", func(t *testing.T) {
		t.Parallel()
		h := newHandoff(t, nil)
		h.turn(t, "limit")
		h.say(t, "turn")
		h.waitLabel(t, "↻ stopped: the usage limit was reached")
		h.waitLog(t, "handoff "+h.pane+": stopped: the usage limit was reached")
	})
	t.Run("skip", func(t *testing.T) {
		t.Parallel()
		h := newHandoff(t, map[string]string{"@agent_handoff_lead": "1m"})
		h.answer(t, goodBlock)
		h.say(t, "turn")
		h.wantOpt(t, "@agent_handoff_armed", "1")
		h.tell(t, h.pane, sessionA, limits(95, time.Now().Add(time.Hour).Unix(), 10))
		h.MustTmux(t, "set-option", "-g", "@agent_handoff_lead", fireSoon)
		h.look(t)
		h.waitLog(t, "handoff "+h.pane+": skipped: the 5-hour limit is at 95%")
		if got := h.lines(); slices.Contains(got, "/handoff auto") {
			t.Errorf("typed %q, want no handoff prompt", got)
		}
		h.wantOpt(t, "@agent_handoff_armed", "")
	})
}
