package contract

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
)

// eventLine is a line of events.jsonl, the fields these tests read.
type eventLine struct {
	Event, Pane, Window, Agent, Session, By, From, To, Transcript string
}

func (e *env) events(t *testing.T) []eventLine {
	t.Helper()
	return jsonLines[eventLine](t, e, "events.jsonl")
}

// indexAfter is the index of the first line from i on that matches, or -1.
func indexAfter(lines []eventLine, i int, match func(eventLine) bool) int {
	for ; i < len(lines); i++ {
		if match(lines[i]) {
			return i
		}
	}
	return -1
}

// A session's start, a prompt sent from another agent and the turn's end
// give, in that order, a session start line with the transcript, a flag
// line working and one done, each naming the pane, window, agent and
// session; the send gives a line with from and to, and its receipt one.
// The prompt's text is nowhere in the log.
func TestEventsTurn(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	sender := startBoxedAs(t, e, callerWindow, sessionC)
	pane := e.startChat(t, "agent-a", sessionA)
	const text = "the words xyzzy-plugh"
	if code, stderr := sender.send(t, "--wait", "--timeout", "8s", "agent-a", text); code != 0 {
		t.Fatalf("send: exit %d, %s", code, stderr)
	}
	// The flag that ends the wait is set before its line is written.
	var lines []eventLine
	tmuxtest.WaitFor(t, 10*time.Second, "the turn's done line", func() bool {
		lines = e.events(t)
		return indexAfter(lines, 0, func(l eventLine) bool { return l.Event == "flag" && l.Pane == pane && l.To == "done" }) >= 0
	})
	ours := func(l eventLine) bool {
		return l.Pane == pane && l.Window == "agent-a" && l.Agent == "claude" && l.Session == sessionA
	}
	start := indexAfter(lines, 0, func(l eventLine) bool {
		return l.Event == "session.start" && ours(l) && l.Transcript == filepath.Join(e.dir, "agent-a.transcript")
	})
	working := indexAfter(lines, max(start, 0), func(l eventLine) bool { return l.Event == "flag" && ours(l) && l.To == "working" })
	done := indexAfter(lines, max(working, 0), func(l eventLine) bool { return l.Event == "flag" && ours(l) && l.To == "done" })
	if start < 0 || working < 0 || done < 0 {
		t.Errorf("session start %d, working %d, done %d; want all, in that order:\n%+v", start, working, done, lines)
	}
	if indexAfter(lines, 0, func(l eventLine) bool {
		return l.Event == "send.typed" && l.Pane == pane && l.From == callerWindow && l.To == "agent-a" && l.By == "send"
	}) < 0 {
		t.Errorf("no send.typed line from %s to agent-a:\n%+v", callerWindow, lines)
	}
	if indexAfter(lines, 0, func(l eventLine) bool { return l.Event == "send.received" && ours(l) && l.From == callerWindow }) < 0 {
		t.Errorf("no send.received line from %s:\n%+v", callerWindow, lines)
	}
	b, err := os.ReadFile(filepath.Join(e.StateHome, "tmux-agent", "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "xyzzy") {
		t.Errorf("the prompt's text is in events.jsonl:\n%s", b)
	}
}

// A send held behind the user's draft gives a held line, then a typed
// line once the watcher types it in.
func TestEventsHeld(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	sender := startBoxedAs(t, e, callerWindow, sessionC)
	h := startBoxed(t, e, "agent-a")
	h.typeLine(t, "draft hello")
	if code, stderr := sender.send(t, "agent-a", "peer says hi"); code != 0 {
		t.Fatalf("send: exit %d, %q", code, stderr)
	}
	h.typeLine(t, " world") // the draft, sent
	tmuxtest.WaitFor(t, 10*time.Second, "the held prompt", func() bool { return h.got("peer says hi") })
	sent := func(what string) func(eventLine) bool {
		return func(l eventLine) bool {
			return l.Event == what && l.Pane == h.pane && l.From == callerWindow && l.To == "agent-a"
		}
	}
	// The watcher writes the typed line once the agent took the prompt.
	var lines []eventLine
	tmuxtest.WaitFor(t, 10*time.Second, "the typed line", func() bool {
		lines = e.events(t)
		return indexAfter(lines, 0, sent("send.typed")) >= 0
	})
	held := indexAfter(lines, 0, sent("send.held"))
	typed := indexAfter(lines, max(held, 0), sent("send.typed"))
	if held < 0 || typed < 0 {
		t.Errorf("held %d, typed %d; want a held line, then a typed line:\n%+v", held, typed, lines)
	}
}

// logged reports whether `tmux-agent log --window name` prints a line of
// the event.
func (e *env) logged(t *testing.T, name, event string) bool {
	t.Helper()
	out, stderr, code := e.tmuxAgent(t, "log", "--window", name, "--json")
	if code != 0 {
		t.Fatalf("log: exit %d, %s", code, stderr)
	}
	return strings.Contains(out, `"event":"`+event+`"`)
}

// The start of an agent with no --name, and the end of its session when
// its window is closed, are in `log --window` for the name the window got.
func TestEventsStartClose(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.stubEnv(t, "STUB_MODE", "chat", "STUB_TAG", "agent-x", "STUB_SESSION", sessionA)
	pane, stderr, code := e.start(t, "--cwd", e.Home, "--timeout", "10s", "--", "claude")
	if code != 0 {
		t.Fatalf("start: exit %d, %s", code, stderr)
	}
	name := e.Display(t, pane, "#{window_name}")
	if !e.logged(t, name, "agent.start") {
		t.Errorf("log --window %s has no agent.start line", name)
	}
	if _, stderr, code := e.tmuxAgent(t, "close", name); code != 0 {
		t.Fatalf("close: exit %d, %s", code, stderr)
	}
	tmuxtest.WaitFor(t, 10*time.Second, "a session.end line in log --window "+name, func() bool { return e.logged(t, name, "session.end") })
}

// A send of the user's (no agent runs it) gives lines with no sender, by
// send-user, so that no count of the agents' work takes it.
func TestEventsUserSend(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.MustTmux(t, "rename-window", "-t", e.pane, callerWindow)
	pane := e.startChat(t, "agent-a", sessionA)
	if _, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "--wait", "--timeout", "20s", "agent-a", "hello"); code != 0 {
		t.Fatalf("send: exit %d, %s", code, stderr)
	}
	var lines []eventLine
	tmuxtest.WaitFor(t, 10*time.Second, "the send's received line", func() bool {
		lines = e.events(t)
		return indexAfter(lines, 0, func(l eventLine) bool { return l.Event == "send.received" && l.Pane == pane }) >= 0
	})
	typed := indexAfter(lines, 0, func(l eventLine) bool { return l.Event == "send.typed" && l.Pane == pane })
	received := indexAfter(lines, 0, func(l eventLine) bool { return l.Event == "send.received" && l.Pane == pane })
	if typed < 0 || lines[typed].From != "" || lines[typed].By != "send-user" || lines[typed].To != "agent-a" {
		t.Errorf("want a send.typed line by send-user with no from, to agent-a:\n%+v", lines)
	}
	if lines[received].From != "" {
		t.Errorf("send.received from %q; want none:\n%+v", lines[received].From, lines)
	}
}
