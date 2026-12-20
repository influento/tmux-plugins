package contract

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
)

type handoffLine struct {
	At                           time.Time
	Agent, What, Pane            string
	Old, New, Trigger, Why, From string
	Before                       int64 `json:"context_before"`
	After                        int64 `json:"context_after"`
}

func (l handoffLine) String() string {
	return fmt.Sprintf("%s old=%s new=%s trigger=%s before=%d after=%d from=%s why=%s", l.What, l.Old, l.New, l.Trigger, l.Before, l.After, l.From, l.Why)
}

// wantHandoffs waits until the handoff log has n lines, and checks them.
func (h *handoffEnv) wantHandoffs(t *testing.T, want ...handoffLine) {
	t.Helper()
	var got []handoffLine
	tmuxtest.WaitFor(t, 10*time.Second, fmt.Sprintf("%d lines of handoffs.jsonl", len(want)), func() bool {
		got = jsonLines[handoffLine](t, h.env, "handoffs.jsonl")
		return len(got) >= len(want)
	})
	var gotText, wantText []string
	for _, l := range got {
		gotText = append(gotText, l.String())
		if d := time.Since(l.At); d < 0 || d > time.Minute || l.Pane != h.pane || l.Agent != "claude" {
			t.Errorf("line of %s, pane %q, agent %q: %v", l.At, l.Pane, l.Agent, l)
		}
	}
	for _, l := range want {
		wantText = append(wantText, l.String())
	}
	if !slices.Equal(gotText, wantText) {
		t.Errorf("handoffs.jsonl:\n%s\nwant:\n%s", strings.Join(gotText, "\n"), strings.Join(wantText, "\n"))
	}
	wantMode(t, h.StateHome+"/tmux-agent/handoffs.jsonl", 0o600)
}

// The stub's model call wrote 10 tokens to the cache beside $STUB_TOKENS.
const (
	contextBefore = 200_010
	contextAfter  = 30_010
)

func movedLine(what, session, trigger string) handoffLine {
	return handoffLine{What: what, Old: sessionA, New: session, Trigger: trigger, Before: contextBefore}
}

// The handoff log has a line for each move and each skip: what came of it,
// and for a move made, who sent the new session's first prompt and the
// context once its turn ended.
func TestHandoffLog(t *testing.T) {
	t.Parallel()
	// first has the lines of the new session's first prompt after those of
	// its move.
	first := func(session, from string) []handoffLine {
		prompt, turn := movedLine("prompt", session, "idle"), movedLine("turn", session, "idle")
		prompt.From, turn.After = from, contextAfter
		return []handoffLine{movedLine("moved", session, "idle"), prompt, turn}
	}
	for _, tc := range []struct {
		name, from, turn, say, prompt string
		byAgent                       bool
	}{
		{name: "the user", from: "the user", say: "turn"},
		{name: "another agent", from: byItself, say: "comes " + notice},
		{name: "an agent's send", from: byItself, prompt: "turn", byAgent: true},
		{name: "the user's send", from: "the user", prompt: "turn"},
		{name: "held messages", from: "tmux-agent", turn: "comes " + notice},
	} {
		t.Run("moved "+tc.name, func(t *testing.T) {
			t.Parallel()
			h := newHandoff(t, nil)
			h.answer(t, goodBlock)
			if tc.turn != "" {
				h.turn(t, tc.turn, "stop", "tokens 30000")
			}
			h.say(t, "turn")
			session := h.waitMoved(t)
			if tc.turn == "" {
				h.wantHandoffs(t, movedLine("moved", session, "idle"))
				h.write(t, "tokens", "30000")
				h.MustTmux(t, "set-option", "-g", "@agent_handoff", "off")
			}
			if tc.say != "" {
				h.say(t, tc.say)
			}
			if tc.prompt != "" && tc.byAgent {
				if code, stderr := startBoxedAs(t, h.env, "proj-s", sessionC).send(t, h.pane, tc.prompt); code != 0 {
					t.Fatalf("send: exit %d, %s", code, stderr)
				}
			} else if tc.prompt != "" {
				other := h.MustTmux(t, "split-window", "-d", "-P", "-F", "#{pane_id}", "-t", h.pane)
				if _, stderr, code := h.tmuxAgentIn(t, other, "", "send", h.pane, tc.prompt); code != 0 {
					t.Fatalf("prompt: exit %d, %s", code, stderr)
				}
			}
			want := first(session, tc.from)
			if tc.turn != "" {
				// The held messages' turn ends with the handoff on: it
				// arms the next move, which a small context skips.
				want = append(want, handoffLine{
					What: "skipped", Old: session, Trigger: "idle", Before: contextAfter,
					Why: fmt.Sprintf("context %d under 120000 tokens", contextAfter),
				})
			}
			h.wantHandoffs(t, want...)
			// Only the first prompt and its turn.
			h.MustTmux(t, "set-option", "-g", "@agent_handoff", "off")
			h.say(t, "turn")
			h.looked(t, "proj-a-win")
			h.wantHandoffs(t, want...)
		})
	}
	// The turn's end can leave the pane needing its user.
	t.Run("a turn that ends as needs-you", func(t *testing.T) {
		t.Parallel()
		h := newHandoff(t, nil)
		h.answer(t, goodBlock)
		h.write(t, "jobs."+sessionA, `[{"id":"job1","schedule":"0 9 * * *","recurring":true,"prompt":"check the build"}]`)
		h.write(t, "sw.nojobs", "")
		h.say(t, "turn")
		session := h.waitMoved(t)
		h.MustTmux(t, "set-option", "-g", "@agent_handoff", "off")
		h.write(t, "tokens", "30000")
		h.say(t, "turn")
		h.wantFlag(t, "needs-you", "handoff: scheduled jobs did not move: job1")
		h.wantHandoffs(t, first(session, "the user")...)
	})
	t.Run("full", func(t *testing.T) {
		t.Parallel()
		h := newHandoff(t, map[string]string{"@agent_handoff_lead": "1m", "@agent_handoff_full": "10"})
		h.answer(t, goodBlock)
		h.say(t, "turn")
		h.wantHandoffs(t, movedLine("moved", h.waitMoved(t), "full"))
	})
	t.Run("stopped a stop", func(t *testing.T) {
		t.Parallel()
		h := newHandoff(t, nil)
		h.turn(t, "ask")
		h.say(t, "turn")
		l := movedLine("stopped", "", "idle")
		l.Why = "the agent asked: Bash(ls)"
		h.wantHandoffs(t, l)
	})
	for _, tc := range []struct {
		name, why string
		end       func(t *testing.T, h *handoffEnv)
	}{
		{"the agent ends", "the agent ended", func(t *testing.T, h *handoffEnv) { t.Helper(); h.keys(t, "C-d") }},
		{"its pane closes", "the pane closed", func(t *testing.T, h *handoffEnv) {
			t.Helper()
			h.MustTmux(t, "new-window", "-d", "-t", "proj-a:")
			h.MustTmux(t, "kill-pane", "-t", h.pane)
		}},
	} {
		t.Run("stopped "+tc.name, func(t *testing.T) {
			t.Parallel()
			h := newHandoff(t, nil)
			h.answer(t, goodBlock)
			h.write(t, "prep.hold", "")
			h.say(t, "turn")
			h.file(t, "prep.runs")
			session := h.moveRecord(t)["new"].(string)
			tc.end(t, h)
			l := movedLine("stopped", session, "idle")
			l.Why = tc.why
			h.wantHandoffs(t, l)
		})
	}
	t.Run("skipped", func(t *testing.T) {
		t.Parallel()
		h := newHandoff(t, nil, "STUB_TOKENS=1000")
		h.say(t, "turn")
		h.wantHandoffs(t, handoffLine{What: "skipped", Old: sessionA, Trigger: "idle", Before: 1010, Why: "context 1010 under 120000 tokens"})
	})
	t.Run("lost", func(t *testing.T) {
		t.Parallel()
		h := newHandoff(t, nil)
		h.answer(t, goodBlock)
		h.write(t, "sw.ignore", "")
		h.say(t, "turn")
		h.waitStep(t, "switching")
		session := h.moveRecord(t)["new"].(string)
		h.waitLine(t, "/resume "+session)
		h.setRecord(t, "deadline", 1000)
		h.look(t)
		lost := movedLine("lost", session, "idle")
		lost.Why = "the switch did not happen"
		h.wantHandoffs(t, lost)
		// A switch that comes after all is a move made.
		h.remove(t, "sw.ignore")
		h.say(t, "/resume "+session)
		h.waitMoved(t)
		h.wantHandoffs(t, lost, movedLine("moved", session, "idle"))
	})
	t.Run("undone", func(t *testing.T) {
		t.Parallel()
		h := newHandoff(t, nil)
		h.answer(t, goodBlock)
		h.say(t, "turn")
		session := h.waitMoved(t)
		if _, stderr, code := h.tmuxAgent(t, "handoff", "undo", h.pane); code != 0 {
			t.Fatalf("handoff undo: exit %d, %s", code, stderr)
		}
		h.wantHandoffs(t, movedLine("moved", session, "idle"), movedLine("undone", session, "idle"))
	})
}
