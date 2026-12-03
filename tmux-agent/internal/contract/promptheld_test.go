package contract

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
)

// heldPane is a named stub that draws Claude Code's input box, in a
// window of its own, and the env it runs in.
type heldPane struct {
	*env
	pane, tag string
}

// startBoxed starts a named stub (an input box, a status file) in window
// name, as a user does, and waits for its box.
func startBoxed(t *testing.T, e *env, name string) *heldPane {
	t.Helper()
	pane := e.MustTmux(t, "new-window", "-d", "-t", "proj-a:", "-n", name, "-P", "-F", "#{pane_id}")
	e.WaitForContent(t, pane, "$")
	e.MustTmux(t, "send-keys", "-t", pane, "-l", "TMUX_AGENT_DEBUG=1 STUB_MODE=named STUB_TAG="+name+" STUB_SESSION="+sessionA+" tmux-agent run claude")
	e.MustTmux(t, "send-keys", "-t", pane, "Enter")
	e.waitExists(t, name+".drawn")
	tmuxtest.WaitFor(t, 10*time.Second, name+"'s session", func() bool { return e.paneOpt(t, pane, "@agent_session") == sessionA })
	return &heldPane{env: e, pane: pane, tag: name}
}

// typeLine types a line into the stub, as the user would with send-keys,
// and waits for its box.
func (h *heldPane) typeLine(t *testing.T, line string) {
	t.Helper()
	drawn := filepath.Join(h.dir, h.tag+".drawn")
	if err := os.Remove(drawn); err != nil {
		t.Fatal(err)
	}
	h.MustTmux(t, "send-keys", "-t", h.pane, "-l", line)
	h.MustTmux(t, "send-keys", "-t", h.pane, "Enter")
	h.waitExists(t, h.tag+".drawn")
}

// lines is what the stub got, one line a prompt or a command.
func (h *heldPane) lines() []string {
	b, _ := os.ReadFile(filepath.Join(h.dir, h.tag+".lines"))
	return strings.Fields(strings.ReplaceAll(string(b), " ", "_"))
}

// got reports whether the stub got the line text.
func (h *heldPane) got(text string) bool {
	for _, l := range h.lines() {
		if l == strings.ReplaceAll(text, " ", "_") {
			return true
		}
	}
	return false
}

// seenByWatcher writes the agent's transcript, which its watcher reads,
// and waits until that look kept the prompt held: the watcher looked at
// the draft that stands, and no look runs on.
func (h *heldPane) seenByWatcher(t *testing.T) {
	t.Helper()
	held := func() int {
		b, _ := os.ReadFile(filepath.Join(h.StateHome, "tmux-agent", "log"))
		return strings.Count(string(b), "prompt "+h.pane+": held, ")
	}
	before := held()
	f, err := os.OpenFile(filepath.Join(h.dir, h.tag+".transcript"), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = fmt.Fprintf(f, `{"type":"assistant","isSidechain":false,"message":{"id":"msg_w","usage":{"input_tokens":10000,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"output_tokens":1}}}`+"\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		t.Fatal(err)
	}
	tmuxtest.WaitFor(t, 5*time.Second, h.tag+"'s watcher to look at the held prompt", func() bool { return held() > before })
}

// flag is the pane's flag and its reason.
func (h *heldPane) flag(t *testing.T) string {
	t.Helper()
	return h.paneOpt(t, h.pane, "@attention") + " " + h.paneOpt(t, h.pane, "@attention_reason")
}

// callerWindow is the name of the window prompt runs from. A fixed name:
// the window starts as sh, and tmux renames it bash a moment later.
const callerWindow = "proj-a-caller"

// A prompt to an agent whose input box holds the user's draft, or whose
// user just typed, is held: it types nothing, and the pane is needs-you
// until the watcher types it, once the agent idles at an empty box with
// no key for a moment.
func TestPromptHeld(t *testing.T) {
	t.Parallel()
	t.Run("draft", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		h := startBoxed(t, e, "agent-a")
		h.typeLine(t, "draft hello")
		e.MustTmux(t, "rename-window", "-t", e.pane, callerWindow)
		start := time.Now()
		out, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "agent-a", "peer says hi")
		if code != 0 || !strings.Contains(out+stderr, "held") {
			t.Fatalf("exit %d, %q %q; want 0 and held", code, out, stderr)
		}
		if took := time.Since(start); took > 3*time.Second {
			t.Errorf("prompt took %v, want it at once", took)
		}
		if h.got("peer says hi") || h.got("hellopeer says hi") {
			t.Errorf("the agent got %q", h.lines())
		}
		if screen := e.MustTmux(t, "capture-pane", "-p", "-t", h.pane); !strings.Contains(screen, "❯ hello") {
			t.Errorf("the box lost the draft:\n%s", screen)
		}
		if got, want := h.flag(t), "needs-you prompt from "+callerWindow+" waits behind your draft"; got != want {
			t.Errorf("flag = %q, want %q", got, want)
		}
	})
	t.Run("cleared", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		h := startBoxed(t, e, "agent-a")
		h.typeLine(t, "draft hello")
		if _, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "agent-a", "peer says hi"); code != 0 {
			t.Fatalf("exit %d, %q", code, stderr)
		}
		h.seenByWatcher(t)
		h.typeLine(t, "clear") // no event, no file: only the held prompt's own look sees it
		if h.got("peer says hi") {
			t.Fatal("fixture: delivered before the draft was cleared")
		}
		tmuxtest.WaitFor(t, 12*time.Second, "the held prompt", func() bool { return h.got("peer says hi") })
		tmuxtest.WaitFor(t, 2*time.Second, "the working flag", func() bool {
			return strings.HasPrefix(h.flag(t), "working") || strings.HasPrefix(h.flag(t), "done")
		})
		if f := h.flag(t); strings.Contains(f, "waits behind") {
			t.Errorf("flag = %q after the delivery", f)
		}
		tmuxtest.WaitFor(t, 5*time.Second, "the held prompt's turn to end", func() bool { return strings.HasPrefix(h.flag(t), "done") })
		if f := h.flag(t); strings.Contains(f, "waits behind") || !strings.HasPrefix(f, "done") {
			t.Errorf("flag = %q after the held prompt's turn, want done", f)
		}
	})
	t.Run("left", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		e.MustTmux(t, "set-option", "-g", "focus-events", "on")
		if _, stderr, code := e.tmuxAgent(t, "tmux-init"); code != 0 {
			t.Fatalf("tmux-init: exit %d, %s", code, stderr)
		}
		h := startBoxed(t, e, "agent-a")
		e.MustTmux(t, "select-window", "-t", h.pane)
		c := e.Attach(t, "proj-a", 120, 40)
		c.Focus(t)
		h.typeLine(t, "draft hello")
		held := time.Now()
		if _, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "agent-a", "peer says hi"); code != 0 {
			t.Fatalf("exit %d, %q", code, stderr)
		}
		h.seenByWatcher(t)
		h.typeLine(t, "clear")
		left := time.Now()
		e.MustTmux(t, "select-window", "-t", e.pane)
		tmuxtest.WaitFor(t, 3*time.Second, "the held prompt after the user left", func() bool { return h.got("peer says hi") })
		if took := time.Since(left); took > 3*time.Second {
			t.Errorf("delivered %v after the user left, want 3s or less", took)
		}
		if took := time.Since(held); took >= 5*time.Second {
			t.Errorf("delivered %v after the hold: by the held prompt's own look, not the user's leaving", took)
		}
	})
	t.Run("sent", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		h := startBoxed(t, e, "agent-a")
		h.typeLine(t, "draft hello")
		if _, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "agent-a", "peer says hi"); code != 0 {
			t.Fatalf("exit %d, %q", code, stderr)
		}
		h.typeLine(t, " world") // the draft, sent
		tmuxtest.WaitFor(t, 10*time.Second, "the held prompt", func() bool { return h.got("peer says hi") })
		if got := h.lines(); len(got) != 3 || got[1] != "hello_world" || got[2] != "peer_says_hi" {
			t.Errorf("the agent got %q, want the draft's turn, then the held prompt", got)
		}
	})
	t.Run("wait", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		h := startBoxed(t, e, "agent-a")
		h.typeLine(t, "draft hello")
		done := e.promptBackground(t, "--wait", "--timeout", "14s", "agent-a", "peer says hi")
		tmuxtest.WaitFor(t, 5*time.Second, "the hold", func() bool { return strings.Contains(h.flag(t), "waits behind") })
		h.seenByWatcher(t)
		h.typeLine(t, "clear")
		r := <-done
		if r.code != 0 || r.out != "done: peer says hi" {
			t.Errorf("exit %d, %q, %q; want 0 and the answer", r.code, r.out, r.stderr)
		}
	})
	t.Run("keys", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		h := startBoxed(t, e, "agent-a")
		e.MustTmux(t, "select-window", "-t", h.pane)
		c := e.Attach(t, "proj-a", 120, 40)
		keyAt := time.Now()
		c.Type(t, "x\x7f") // a key, and its erase: the box stays empty
		out, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "agent-a", "peer says hi")
		if code != 0 || !strings.Contains(out+stderr, "held") {
			t.Fatalf("exit %d, %q %q; want 0 and held", code, out, stderr)
		}
		tmuxtest.WaitFor(t, 10*time.Second, "the held prompt", func() bool { return h.got("peer says hi") })
		if gap := time.Since(keyAt); gap < time.Second {
			t.Errorf("typed %v after the user's key, want a pause", gap)
		}
	})
	t.Run("expired", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		e.MustTmux(t, "set-option", "-g", "@agent_prompt_hold", "2s")
		h := startBoxed(t, e, "agent-a")
		h.typeLine(t, "draft hello")
		if _, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "agent-a", "peer says hi"); code != 0 {
			t.Fatalf("exit %d, %q", code, stderr)
		}
		tmuxtest.WaitFor(t, 6*time.Second, "the needs-you flag to go", func() bool { return !strings.Contains(h.flag(t), "waits behind") })
		h.typeLine(t, "clear")
		logged := func() bool {
			b, _ := os.ReadFile(filepath.Join(e.StateHome, "tmux-agent", "log"))
			return strings.Contains(string(b), "dropped") && strings.Contains(string(b), "held")
		}
		tmuxtest.WaitFor(t, 2*time.Second, "the drop in the log", logged)
		if got := e.paneOpt(t, h.pane, "@agent_prompt_held"); got != "" {
			t.Errorf("@agent_prompt_held = %q after the drop", got)
		}
		if h.got("peer says hi") {
			t.Errorf("the agent got the dropped prompt: %q", h.lines())
		}
	})
	t.Run("placeholder", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		h := startBoxed(t, e, "agent-a")
		h.typeLine(t, "placeholder")
		out, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "agent-a", "peer says hi")
		if code != 0 || strings.Contains(out+stderr, "held") {
			t.Fatalf("exit %d, %q %q; want 0, not held", code, out, stderr)
		}
		if !h.got("peer says hi") {
			t.Errorf("the agent got %q, want the prompt at once", h.lines())
		}
	})
	t.Run("unreadable", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		pane := e.startChat(t, "agent-a", sessionA) // draws no input box
		e.MustTmux(t, "send-keys", "-t", pane, "-l", "pre ")
		out, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "agent-a", "hello")
		if strings.Contains(out+stderr, "held") || code != 6 {
			t.Errorf("exit %d, %q %q; want it typed as today (6: the text joined)", code, out, stderr)
		}
		if b, err := os.ReadFile(filepath.Join(e.dir, "agent-a.prompt1")); err != nil || string(b) != "pre hello" {
			t.Errorf("the agent got %q, %v; want the prompt typed", b, err)
		}
	})
}

// A held prompt waits for the pane's agent, not for its session: a
// /clear or /resume ends the session, and the agent runs on to take it.
func TestPromptHeldOutlivesSession(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	h := startBoxed(t, e, "agent-a")
	h.typeLine(t, "draft hello")
	if _, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "agent-a", "peer says hi"); code != 0 {
		t.Fatalf("send: exit %d, %q", code, stderr)
	}
	for _, reason := range []string{"clear", "resume"} {
		b, err := json.Marshal(hookEvent("SessionEnd", sessionA, "reason", reason))
		if err != nil {
			t.Fatal(err)
		}
		if _, stderr, code := e.tmuxAgentIn(t, h.pane, string(b), "hook", "claude"); code != 0 {
			t.Fatalf("hook: exit %d, %q", code, stderr)
		}
		if n := e.paneOpt(t, h.pane, "@agent_prompt_held"); n != "1" {
			t.Errorf("after SessionEnd %s: %q held, want 1", reason, n)
		}
	}
}
