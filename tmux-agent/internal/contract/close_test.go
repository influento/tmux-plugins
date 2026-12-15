package contract

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
)

// closeGone is how soon after a turn's end its window must be gone.
const closeGone = 2 * time.Second

// toolTurn types "tool COMMAND" into the stub tagged tag in pane, a turn
// whose tool call runs COMMAND below the agent, while turn.hold keeps the
// turn working, and returns the command's output and exit code.
func (e *env) toolTurn(t *testing.T, pane, tag, command string) (out string, code string) {
	t.Helper()
	e.write(t, "turn.hold")
	e.MustTmux(t, "send-keys", "-t", pane, "-l", "tool "+command)
	e.MustTmux(t, "send-keys", "-t", pane, "Enter")
	rc := e.file(t, tag+".tool.rc")
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(e.dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	return read(tag+".tool.out") + read(tag+".tool.err"), rc
}

// closeLater runs command as a tool call of the agent in pane, and wants
// it to say that window name closes at the turn's end, and the window to
// stay meanwhile.
func (e *env) closeLater(t *testing.T, pane, tag, name, command string) {
	t.Helper()
	out, code := e.toolTurn(t, pane, tag, command)
	if code != "0" || !strings.Contains(out, `"closing":"turn-end"`) {
		t.Fatalf("%s: exit %s, %q; want 0 and closing at the turn's end", command, code, out)
	}
	if !e.hasWindow(t, name) {
		t.Fatal("the window closed while its turn works")
	}
	if got := e.paneOpt(t, pane, "@attention"); got != "working" {
		t.Errorf("flag = %q, want working", got)
	}
}

func (e *env) write(t *testing.T, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(e.dir, name), nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func (e *env) remove(t *testing.T, name string) {
	t.Helper()
	if err := os.Remove(filepath.Join(e.dir, name)); err != nil {
		t.Fatal(err)
	}
}

// hasWindow reports whether a window with the name is open.
func (e *env) hasWindow(t *testing.T, name string) bool {
	t.Helper()
	return slices.Contains(e.windowNames(t), name)
}

// waitGone waits until no window has the name, at most d.
func (e *env) waitGone(t *testing.T, name string, d time.Duration) {
	t.Helper()
	tmuxtest.WaitFor(t, d, "window "+name+" to close", func() bool { return !e.hasWindow(t, name) })
}

// stays wants window name open, with the pane's flag and hold, after a
// moment for what would close it.
func (e *env) stays(t *testing.T, pane, name, flag, held string) {
	t.Helper()
	time.Sleep(300 * time.Millisecond) // a close that comes, comes in this time
	if !e.hasWindow(t, name) {
		t.Fatal("the window closed before the turn's end")
	}
	if got := e.paneOpt(t, pane, "@attention") + " " + e.paneOpt(t, pane, "@agent_held"); got != flag+" "+held {
		t.Errorf("flag and hold = %q, want %q", got, flag+" "+held)
	}
}

// An agent that closes its own window keeps its turn: close and task end
// --close say the window closes at the turn's end, the window stays while
// the turn works, and goes once the turn really ended, however it ends.
func TestCloseOwnWindowAtTurnEnd(t *testing.T) {
	t.Parallel()
	t.Run("close", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		h := startBoxed(t, e, "agent-a")
		e.closeLater(t, h.pane, h.tag, "agent-a", "tmux-agent close --json agent-a")
		e.remove(t, "turn.hold")
		e.waitExists(t, "agent-a.stopped")
		e.waitGone(t, "agent-a", closeGone)
	})
	t.Run("agy", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		a := startAgy(t, e, "agy-a")
		e.closeLater(t, a.pane, a.tag, "agy-a", "tmux-agent close --json agy-a")
		e.remove(t, "turn.hold")
		e.waitGone(t, "agy-a", 5*time.Second) // agy's Stop and the close
	})
	t.Run("task end", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		e.stubEnv(t, "STUB_MODE", "named", "STUB_TAG", "item-1", "STUB_SESSION", sessionA)
		pane, stderr, code := e.start(t, "--name", "item-1", "--task", "item-1", "--source", "tool-a", "--", "claude")
		if code != 0 {
			t.Fatalf("start: exit %d, %s", code, stderr)
		}
		e.waitExists(t, "item-1.drawn")
		e.closeLater(t, pane, "item-1", "item-1", "tmux-agent task end item-1 --source tool-a --close --json")
		e.remove(t, "turn.hold")
		e.waitExists(t, "item-1.stopped")
		e.waitGone(t, "item-1", closeGone)
	})
	t.Run("held by other stop hooks", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		h := startBoxed(t, e, "agent-a")
		e.write(t, "beside")
		e.closeLater(t, h.pane, h.tag, "agent-a", "tmux-agent close --json agent-a")
		e.remove(t, "turn.hold")
		e.waitExists(t, "agent-a.stopped")
		e.stays(t, h.pane, "agent-a", "working", "hook")
		e.remove(t, "beside")
		e.waitGone(t, "agent-a", closeGone)
	})
	t.Run("held by nested runs", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		h := startBoxed(t, e, "agent-a")
		e.write(t, "runs")
		e.closeLater(t, h.pane, h.tag, "agent-a", "tmux-agent close --json agent-a")
		e.remove(t, "turn.hold")
		e.waitExists(t, "agent-a.stopped")
		e.stays(t, h.pane, "agent-a", "working", "1")
		e.write(t, "inner.release")
		e.waitGone(t, "agent-a", closeGone)
	})
	t.Run("held by background tasks", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		h := startBoxed(t, e, "agent-a")
		e.write(t, "tasks")
		e.closeLater(t, h.pane, h.tag, "agent-a", "tmux-agent close --json agent-a")
		e.remove(t, "turn.hold")
		e.waitExists(t, "agent-a.stopped")
		e.stays(t, h.pane, "agent-a", "done", "tasks")
		// The shell's end wakes the agent; that turn awaits none.
		e.remove(t, "tasks")
		e.remove(t, "agent-a.stopped")
		e.MustTmux(t, "send-keys", "-t", h.pane, "-l", "the shell ended")
		e.MustTmux(t, "send-keys", "-t", h.pane, "Enter")
		e.waitExists(t, "agent-a.stopped")
		e.waitGone(t, "agent-a", closeGone)
	})
	t.Run("cut short", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		h := startBoxed(t, e, "agent-a")
		e.closeLater(t, h.pane, h.tag, "agent-a", "tmux-agent close --json agent-a")
		// Esc: Claude Code's interrupt line, and no hook.
		f, err := os.OpenFile(filepath.Join(e.dir, "agent-a.transcript"), os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		_, err = fmt.Fprintf(f, `{"type":"user","timestamp":"%s","isSidechain":false,"message":{"role":"user","content":[{"type":"text","text":"[Request interrupted by user]"}]}}`+"\n",
			time.Now().UTC().Format("2006-01-02T15:04:05.000Z"))
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			t.Fatal(err)
		}
		e.waitGone(t, "agent-a", closeGone)
	})
}

// A close that no agent's turn runs closes at once: from a plain shell in
// the agent's window, and another window from an agent's turn.
func TestCloseAtOnce(t *testing.T) {
	t.Parallel()
	t.Run("plain shell in the window", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		h := startBoxed(t, e, "agent-a")
		shell := e.MustTmux(t, "split-window", "-d", "-t", h.pane, "-P", "-F", "#{pane_id}")
		e.WaitForContent(t, shell, "$")
		e.MustTmux(t, "send-keys", "-t", shell, "-l", "tmux-agent close agent-a")
		e.MustTmux(t, "send-keys", "-t", shell, "Enter")
		e.waitGone(t, "agent-a", closeGone)
	})
	t.Run("another window", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		h := startBoxed(t, e, "agent-a")
		e.MustTmux(t, "new-window", "-d", "-t", "proj-a:", "-n", "rev-b")
		out, code := e.toolTurn(t, h.pane, h.tag, "tmux-agent close --json rev-b")
		if code != "0" || strings.Contains(out, "closing") || !strings.Contains(out, `"rev-b"`) {
			t.Errorf("close: exit %s, %q; want 0 and rev-b closed", code, out)
		}
		if e.hasWindow(t, "rev-b") {
			t.Error("rev-b is still open")
		}
		e.remove(t, "turn.hold")
	})
}

// focusedEnv is an env whose server sends focus events to tmux-agent's
// hooks, with a client on its session.
func focusedEnv(t *testing.T) (*env, *heldPane, *tmuxtest.AttachedClient) {
	t.Helper()
	e := newEnv(t)
	e.MustTmux(t, "set-option", "-g", "focus-events", "on")
	if _, stderr, code := e.tmuxAgent(t, "tmux-init"); code != 0 {
		t.Fatalf("tmux-init: exit %d, %s", code, stderr)
	}
	h := startBoxed(t, e, "agent-a")
	c := e.Attach(t, "proj-a", 120, 40)
	c.Focus(t)
	return e, h, c
}

// A marked turn that ends asking the user keeps its window open, flagged,
// until the user looked at the pane and left it; while a background job
// holds the turn, leaving keeps it too. A needs-you in the turn
// (a permission prompt) is no end: leaving it keeps the window, which
// closes at the turn's end.
func TestCloseAfterAsks(t *testing.T) {
	t.Parallel()
	t.Run("last turn asks", func(t *testing.T) {
		t.Parallel()
		e, h, _ := focusedEnv(t)
		if err := os.WriteFile(filepath.Join(e.dir, "agent-a.said"), []byte("Merged.\n\n## 🔴 Needs you\n\n1. **Approve** the entry"), 0o600); err != nil {
			t.Fatal(err)
		}
		e.closeLater(t, h.pane, h.tag, "agent-a", "tmux-agent close --json agent-a")
		e.remove(t, "turn.hold")
		e.waitExists(t, "agent-a.stopped")
		e.stays(t, h.pane, "agent-a", "needs-you", "")
		e.MustTmux(t, "select-window", "-t", h.pane)
		e.stays(t, h.pane, "agent-a", "needs-you", "")
		e.MustTmux(t, "select-window", "-t", e.pane)
		e.waitGone(t, "agent-a", closeGone)
	})
	t.Run("asks while a job runs", func(t *testing.T) {
		t.Parallel()
		e, h, _ := focusedEnv(t)
		if err := os.WriteFile(filepath.Join(e.dir, "agent-a.said"), []byte("Started the capture.\n\n## 🔴 Needs you\n\n1. **Approve** the entry"), 0o600); err != nil {
			t.Fatal(err)
		}
		e.write(t, "tasks")
		e.closeLater(t, h.pane, h.tag, "agent-a", "tmux-agent close --json agent-a")
		e.remove(t, "turn.hold")
		e.waitExists(t, "agent-a.stopped")
		e.stays(t, h.pane, "agent-a", "needs-you", "tasks")
		e.MustTmux(t, "select-window", "-t", h.pane)
		e.MustTmux(t, "select-window", "-t", e.pane)
		// The job's turn is not over: leaving the pane keeps the window.
		e.stays(t, h.pane, "agent-a", "needs-you", "tasks")
	})
	t.Run("permission prompt", func(t *testing.T) {
		t.Parallel()
		e, h, _ := focusedEnv(t)
		e.closeLater(t, h.pane, h.tag, "agent-a", "tmux-agent close --json agent-a")
		b, err := json.Marshal(hookEvent("PermissionRequest", sessionA, "tool_name", "Bash", "tool_input", map[string]string{"command": "ls"}))
		if err != nil {
			t.Fatal(err)
		}
		if _, stderr, code := e.tmuxAgentIn(t, h.pane, string(b), "hook", "claude"); code != 0 {
			t.Fatalf("hook: exit %d, %s", code, stderr)
		}
		e.MustTmux(t, "select-window", "-t", h.pane)
		e.MustTmux(t, "select-window", "-t", e.pane)
		e.stays(t, h.pane, "agent-a", "needs-you", "")
		e.remove(t, "turn.hold")
		e.waitExists(t, "agent-a.stopped")
		e.waitGone(t, "agent-a", closeGone)
	})
}

// mark marks pane's window to close at its turn's end, as close does,
// with the ask ago.
func (e *env) mark(t *testing.T, pane string, ago time.Duration) {
	t.Helper()
	e.MustTmux(t, "set-option", "-p", "-t", pane, "@attention_closing", strconv.FormatInt(time.Now().Add(-ago).UnixMilli(), 10))
}

// killStub kills the stub tagged tag, as a crash would.
func (e *env) killStub(t *testing.T, tag string) {
	t.Helper()
	if err := syscall.Kill(e.number(t, tag+".pid"), syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
}

// A marked window closes also when its turn never ends: at the end of its
// agent's run, at the sweep of an agent gone without a word, and in a
// sweep CloseDeadline after the mark, unless it waits on the user.
func TestCloseSafetyNets(t *testing.T) {
	t.Parallel()
	t.Run("launcher's end", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		h := startBoxed(t, e, "agent-a")
		e.mark(t, h.pane, 0)
		e.MustTmux(t, "send-keys", "-t", h.pane, "C-d") // the agent exits 0, idle
		e.waitGone(t, "agent-a", closeGone)
	})
	t.Run("agent gone without a word", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		pane := e.MustTmux(t, "new-window", "-d", "-t", "proj-a:", "-n", "agent-b", "-P", "-F", "#{pane_id}")
		e.WaitForContent(t, pane, "$")
		e.MustTmux(t, "send-keys", "-t", pane, "-l", "STUB_MODE=named STUB_TAG=agent-b STUB_SESSION="+sessionA+" claude")
		e.MustTmux(t, "send-keys", "-t", pane, "Enter")
		e.waitExists(t, "agent-b.drawn")
		tmuxtest.WaitFor(t, 10*time.Second, "agent-b's session", func() bool { return e.paneOpt(t, pane, "@agent_session") == sessionA })
		e.mark(t, pane, 0)
		e.killStub(t, "agent-b")
		if _, stderr, code := e.tmuxAgent(t, "sweep"); code != 0 {
			t.Fatalf("sweep: exit %d, %s", code, stderr)
		}
		e.waitGone(t, "agent-b", closeGone)
	})
	t.Run("deadline", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		flagged := func(name, state string, ago time.Duration) string {
			h := startBoxed(t, e, name)
			if state != "" {
				if _, stderr, code := e.tmuxAgent(t, "flag", state, "--pane", h.pane); code != 0 {
					t.Fatalf("flag: exit %d, %s", code, stderr)
				}
			}
			e.mark(t, h.pane, ago)
			return h.pane
		}
		flagged("old-working", "working", 11*time.Minute)
		flagged("old-idle", "", 11*time.Minute)
		flagged("old-asks", "needs-you", 11*time.Minute)
		flagged("young", "working", 9*time.Minute)
		if _, stderr, code := e.tmuxAgent(t, "sweep"); code != 0 {
			t.Fatalf("sweep: exit %d, %s", code, stderr)
		}
		e.waitGone(t, "old-working", closeGone)
		e.waitGone(t, "old-idle", closeGone)
		for _, name := range []string{"old-asks", "young"} {
			if !e.hasWindow(t, name) {
				t.Errorf("%s closed", name)
			}
		}
	})
}

// waitLog waits until the tmux-agent log has a line that holds one of
// the texts, and returns it.
func (e *env) waitLog(t *testing.T, texts ...string) string {
	t.Helper()
	var hit string
	tmuxtest.WaitFor(t, 10*time.Second, fmt.Sprintf("the log to say one of %q", texts), func() bool {
		b, _ := os.ReadFile(filepath.Join(e.StateHome, "tmux-agent", "log"))
		for line := range strings.SplitSeq(string(b), "\n") {
			for _, text := range texts {
				if strings.Contains(line, text) {
					hit = line
					return true
				}
			}
		}
		return false
	})
	return hit
}

// An agent whose window closes at its turn's end takes no more work:
// send refuses it, the other agents' lists leave it out, and its watcher
// types neither a held prompt nor a rename into it.
func TestClosingTakesNoWork(t *testing.T) {
	t.Parallel()
	t.Run("send", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		h := startBoxed(t, e, "agent-a")
		e.closeLater(t, h.pane, h.tag, "agent-a", "tmux-agent close --json agent-a")
		_, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "agent-a", "one more thing")
		if code != 4 || !strings.Contains(stderr, "closes at the end of its agent's turn") {
			t.Errorf("send: exit %d, %q; want 4 and why", code, stderr)
		}
		e.remove(t, "turn.hold")
		e.waitGone(t, "agent-a", closeGone)
		if h.got("one more thing") {
			t.Error("the agent got the text")
		}
	})
	t.Run("roster", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		h := startBoxed(t, e, "agent-a")
		r := &rosterPane{env: e, session: sessionD}
		r.hook(t, "SessionStart", "source", "startup")
		if got := r.prompt(t, "hi"); !lists(got, "agent-a") {
			t.Fatalf("context = %q; want agent-a", got)
		}
		e.mark(t, h.pane, 0)
		if got := r.prompt(t, "again"); got == "" || lists(got, "agent-a") {
			t.Errorf("context = %q; want a list without agent-a", got)
		}
	})
	t.Run("held prompt", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		h := startBoxed(t, e, "agent-a")
		h.typeLine(t, "draft hello")
		if _, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "agent-a", "peer says hi"); code != 0 {
			t.Fatalf("send: exit %d, %q", code, stderr)
		}
		h.seenByWatcher(t)
		e.mark(t, h.pane, 0)
		h.typeLine(t, "clear")
		h.seenByWatcher(t)
		if h.got("peer says hi") {
			t.Error("the watcher typed the held prompt")
		}
	})
	t.Run("rename", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		if _, stderr, code := e.tmuxAgent(t, "tmux-init"); code != 0 {
			t.Fatalf("tmux-init: exit %d, %s", code, stderr)
		}
		h := startBoxed(t, e, "agent-a")
		e.mark(t, h.pane, 0)
		e.MustTmux(t, "rename-window", "-t", h.pane, "agent-z")
		line := e.waitLog(t, "rename "+h.pane+" to agent-z: ", "rename "+h.pane+": typed")
		if _, err := os.Stat(filepath.Join(e.dir, "agent-a.renames")); err == nil || strings.Contains(line, "typed") {
			t.Errorf("the watcher typed the rename: %s", line)
		}
	})
}

// The deadline counts from the turn that runs, not from the ask: a turn
// the user starts later than CloseDeadline after the ask (an answer to
// the asks, or the next turn of a close made while the agent idled) runs
// to its end.
func TestCloseDeadlineFromTurn(t *testing.T) {
	t.Parallel()
	t.Run("answer to the asks", func(t *testing.T) {
		t.Parallel()
		e, h, _ := focusedEnv(t)
		said := filepath.Join(e.dir, "agent-a.said")
		if err := os.WriteFile(said, []byte("Merged.\n\n## 🔴 Needs you\n\n1. **Approve** the entry"), 0o600); err != nil {
			t.Fatal(err)
		}
		e.closeLater(t, h.pane, h.tag, "agent-a", "tmux-agent close --json agent-a")
		e.remove(t, "turn.hold")
		e.waitExists(t, "agent-a.stopped")
		e.stays(t, h.pane, "agent-a", "needs-you", "")
		e.mark(t, h.pane, 11*time.Minute) // the user answers 11 min after the ask
		if err := os.Remove(said); err != nil {
			t.Fatal(err)
		}
		e.remove(t, "agent-a.stopped")
		e.write(t, "turn.hold")
		e.MustTmux(t, "select-window", "-t", h.pane)
		e.MustTmux(t, "send-keys", "-t", h.pane, "-l", "also fix the typo")
		e.MustTmux(t, "send-keys", "-t", h.pane, "Enter")
		tmuxtest.WaitFor(t, 5*time.Second, "the answer's turn", func() bool { return h.got("also fix the typo") })
		e.stays(t, h.pane, "agent-a", "working", "")
		e.remove(t, "turn.hold")
		e.waitExists(t, "agent-a.stopped")
		e.waitGone(t, "agent-a", closeGone)
	})
	t.Run("next turn after an idle close", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		h := startBoxed(t, e, "agent-a")
		e.mark(t, h.pane, 11*time.Minute)
		e.write(t, "turn.hold")
		e.MustTmux(t, "send-keys", "-t", h.pane, "-l", "one more thing")
		e.MustTmux(t, "send-keys", "-t", h.pane, "Enter")
		tmuxtest.WaitFor(t, 5*time.Second, "the turn", func() bool { return h.got("one more thing") })
		e.stays(t, h.pane, "agent-a", "working", "")
		e.remove(t, "turn.hold")
		e.waitExists(t, "agent-a.stopped")
		e.waitGone(t, "agent-a", closeGone)
	})
}

// The turn that a background task's end wakes (from a held turn) restarts
// the deadline as any turn's start does.
func TestCloseDeadlineFromWake(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	h := startBoxed(t, e, "agent-a")
	e.write(t, "tasks")
	e.closeLater(t, h.pane, h.tag, "agent-a", "tmux-agent close --json agent-a")
	e.remove(t, "turn.hold")
	e.waitExists(t, "agent-a.stopped")
	e.stays(t, h.pane, "agent-a", "done", "tasks")
	e.mark(t, h.pane, 11*time.Minute) // the shell ends 11 min after the ask
	e.remove(t, "tasks")
	e.remove(t, "agent-a.stopped")
	e.write(t, "turn.hold")
	e.MustTmux(t, "send-keys", "-t", h.pane, "-l", "the shell ended")
	e.MustTmux(t, "send-keys", "-t", h.pane, "Enter")
	tmuxtest.WaitFor(t, 5*time.Second, "the woken turn", func() bool { return h.got("the shell ended") })
	e.stays(t, h.pane, "agent-a", "working", "")
	e.remove(t, "turn.hold")
	e.waitExists(t, "agent-a.stopped")
	e.waitGone(t, "agent-a", closeGone)
}

// A close that waits for its hook to exit leaves the window open when a
// new turn started meanwhile: that turn's end closes it.
func TestClosingSkipsNewTurn(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	h := startBoxed(t, e, "agent-a")
	if _, stderr, code := e.tmuxAgent(t, "flag", "done", "--pane", h.pane); code != 0 {
		t.Fatalf("flag: exit %d, %s", code, stderr)
	}
	e.mark(t, h.pane, 0)
	hook := exec.CommandContext(t.Context(), "sleep", "30") // stands in for the hook that ended the turn
	if err := hook.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = hook.Process.Kill(); _ = hook.Wait() })
	closing := e.Command(t, e.pane, "tmux-agent", "closing", h.pane, strconv.Itoa(hook.Process.Pid))
	if err := closing.Start(); err != nil {
		t.Fatal(err)
	}
	// The user's next prompt starts a turn before the hook exits.
	if _, stderr, code := e.tmuxAgent(t, "flag", "working", "--pane", h.pane); code != 0 {
		t.Fatalf("flag: exit %d, %s", code, stderr)
	}
	if err := hook.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = hook.Wait()
	if err := closing.Wait(); err != nil {
		t.Fatalf("closing: %v", err)
	}
	if !e.hasWindow(t, "agent-a") {
		t.Error("the window closed while a new turn works")
	}
}

// A close whose look at the caller's own pane fails (a tmux call past its
// time on a loaded machine) closes nothing: it took the caller's pane for
// gone, and killed the agent in its turn. A tmux stub fails that look.
func TestCloseOwnWindowLookFails(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	tmuxPath, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	fails := filepath.Join(e.dir, "look.fails")
	e.Stub(t, "tmux", fmt.Sprintf("#!/usr/bin/env bash\n"+
		"if [[ -e %[1]q && \" $* \" == *' #{window_id} #{pane_pid} '* ]]; then echo 'server busy' >&2; exit 1; fi\n"+
		"exec %[2]q \"$@\"\n", fails, tmuxPath))
	a := startAgy(t, e, "agy-a")
	e.write(t, "look.fails")
	out, code := e.toolTurn(t, a.pane, a.tag, "tmux-agent close --json agy-a")
	if code == "0" {
		t.Errorf("close: exit 0, %q; want an error", out)
	}
	if !e.hasWindow(t, "agy-a") {
		t.Fatal("the window closed in its agent's turn")
	}
}
