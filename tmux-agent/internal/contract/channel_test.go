package contract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// hookReply is what a hook prints for Claude Code, the parts these tests
// read.
type hookReply struct {
	Specific struct {
		Event          string `json:"hookEventName"`
		Context        string `json:"additionalContext"`
		Decision       string `json:"permissionDecision"`
		DecisionReason string `json:"permissionDecisionReason"`
	} `json:"hookSpecificOutput"`
}

// readReply reads a hook's output that the stub kept in its folder; the
// zero reply for none.
func (e *env) readReply(t *testing.T, name string) hookReply {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(e.dir, name))
	if err != nil {
		t.Fatal(err)
	}
	var r hookReply
	if strings.TrimSpace(string(b)) == "" {
		return r
	}
	if err := json.Unmarshal(b, &r); err != nil {
		t.Fatalf("%s: %q: %v", name, b, err)
	}
	return r
}

// writeProcessFile writes the file Claude Code keeps for the stub tag's
// process: its session and its name.
func (e *env) writeProcessFile(t *testing.T, tag, session, name string) {
	t.Helper()
	dir := filepath.Join(e.Home, ".claude", "sessions")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	pid := strconv.Itoa(e.number(t, tag+".pid"))
	body := `{"pid":` + pid + `,"sessionId":"` + session + `","name":"` + name +
		`","messagingSocketPath":"/run/cc-socks/` + pid + `.sock","status":"idle"}`
	if err := os.WriteFile(filepath.Join(dir, pid+".json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

const fromLine = "this prompt came from agent "

// The prompt an agent sends reaches the agent with a line that names the
// sender's window, also from a process its tool call left behind; a
// prompt the user sends, or types, gets none, whatever its text, and the
// user's gets the lines on the names it uses.
func TestSendTellsSender(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	sender := startBoxedAs(t, e, "proj-a", sessionC)
	paneB := e.startChat(t, "proj-b", sessionB)

	t.Run("an agent sends", func(t *testing.T) {
		if code, stderr := sender.send(t, "--wait", "--timeout", "8s", "proj-b", "hello"); code != 0 {
			t.Fatalf("send: exit %d, %s", code, stderr)
		}
		if got := e.readReply(t, "proj-b.reply1").Specific.Context; !strings.Contains(got, fromLine+"proj-a") {
			t.Errorf("context = %q; want %q", got, fromLine+"proj-a")
		}
	})
	t.Run("the user sends", func(t *testing.T) {
		_, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "--wait", "--timeout", "20s", "proj-b", "delegate the changelog to agent docs")
		if code != 0 {
			t.Fatalf("send: exit %d, %s", code, stderr)
		}
		got := e.readReply(t, "proj-b.reply2").Specific.Context
		if strings.Contains(got, fromLine) {
			t.Errorf("context = %q; want no %q", got, fromLine)
		}
		if want := "`tmux-agent send --start docs TEXT` starts it"; !strings.Contains(got, want) {
			t.Errorf("context = %q; want %q", got, want)
		}
	})
	t.Run("an agent sends a schedule's line", func(t *testing.T) {
		text := "[scheduled prompt s-0123abcd: set by the user on 2026-01-02 09:00 for 2026-01-02 10:00.] go on"
		if code, stderr := sender.send(t, "--wait", "--timeout", "8s", "proj-b", text); code != 0 {
			t.Fatalf("send: exit %d, %s", code, stderr)
		}
		if got := e.readReply(t, "proj-b.reply3").Specific.Context; !strings.Contains(got, fromLine+"proj-a") {
			t.Errorf("context = %q; want %q", got, fromLine+"proj-a")
		}
	})
	t.Run("the user types the line", func(t *testing.T) {
		e.MustTmux(t, "set-buffer", "-b", "typed", fromLine+"proj-a")
		e.MustTmux(t, "paste-buffer", "-p", "-d", "-b", "typed", "-t", paneB)
		e.MustTmux(t, "send-keys", "-t", paneB, "Enter")
		e.waitExists(t, "proj-b.submitted4")
		if got := e.readReply(t, "proj-b.reply4").Specific.Context; strings.Contains(got, fromLine) {
			t.Errorf("context = %q; want no %q", got, fromLine)
		}
	})
}

// A SendMessage to an agent in a tmux pane is refused, with send named; a
// SendMessage to any other address goes through.
func TestSendMessageRefused(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.startChat(t, "proj-b", sessionB)
	e.writeProcessFile(t, "proj-b", sessionB, "proj-b-1f")
	pid := strconv.Itoa(e.number(t, "proj-b.pid"))
	r := &rosterPane{env: e, session: sessionA}
	r.hook(t, "SessionStart", "source", "startup")
	// sendMessage sends the hook of a SendMessage to to, by the agent or,
	// with by, by its subagent.
	sendMessage := func(t *testing.T, to string, by ...any) hookReply {
		t.Helper()
		b, err := json.Marshal(hookEvent("PreToolUse", sessionA, append([]any{
			"tool_name", "SendMessage",
			"tool_input",
			map[string]any{"to": to, "message": "hi"},
		}, by...)...))
		if err != nil {
			t.Fatal(err)
		}
		out, stderr, code := e.tmuxAgentIn(t, e.pane, string(b), "hook", "claude")
		if code != 0 {
			t.Fatalf("hook: exit %d, %s", code, stderr)
		}
		var reply hookReply
		if out != "" {
			if err := json.Unmarshal([]byte(out), &reply); err != nil {
				t.Fatalf("hook printed %q: %v", out, err)
			}
		}
		return reply
	}

	for _, to := range []string{"proj-b-1f", "proj-b-1f [ab12]", "uds:/run/cc-socks/" + pid + ".sock"} {
		t.Run(to, func(t *testing.T) {
			got := sendMessage(t, to).Specific
			if got.Event != "PreToolUse" || got.Decision != "deny" || !strings.Contains(got.DecisionReason, "use tmux-agent send proj-b") {
				t.Errorf("reply = %+v; want deny with use tmux-agent send proj-b", got)
			}
		})
	}
	t.Run("a subagent's", func(t *testing.T) {
		got := sendMessage(t, "proj-b-1f", "agent_id", "sub-1").Specific
		if got.Decision != "deny" || !strings.Contains(got.DecisionReason, "use tmux-agent send proj-b") {
			t.Errorf("reply = %+v; want deny with use tmux-agent send proj-b", got)
		}
	})
	t.Run("a name no pane has", func(t *testing.T) {
		if got := sendMessage(t, "judge"); got != (hookReply{}) {
			t.Errorf("reply = %+v; want none", got)
		}
	})
}

// usageLines are the first line of each command's usage in --help, by
// command.
func usageLines(t *testing.T, e *env) map[string]string {
	t.Helper()
	out, stderr, code := e.tmuxAgent(t, "--help")
	if code != 0 {
		t.Fatalf("--help: exit %d, %s", code, stderr)
	}
	lines := map[string]string{}
	for line := range strings.SplitSeq(out, "\n") {
		if !strings.HasPrefix(line, "  tmux-agent ") {
			continue
		}
		cmd := strings.Fields(line)[1]
		if _, ok := lines[cmd]; !ok {
			lines[cmd] = strings.TrimSpace(line)
		}
	}
	return lines
}

// A session's start, and a compaction, tell the agent the usage of the
// commands an agent runs, as --help gives it, and of no other.
func TestSessionStartTools(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.startChat(t, "proj-b", sessionB)
	lines := usageLines(t, e)
	e.waitExists(t, "proj-b.started")
	start := e.readReply(t, "proj-b.start").Specific
	if start.Event != "SessionStart" {
		t.Errorf("the start's reply names %q", start.Event)
	}
	for _, c := range []string{"send", "read", "list", "start", "close", "adopt", "task"} {
		if l := lines[c]; l == "" || !strings.Contains(start.Context, l) {
			t.Errorf("%s: usage line %q not in the context:\n%s", c, l, start.Context)
		}
	}
	for _, c := range []string{"pick", "sidebar", "tokens", "hook", "tmux-init"} {
		if strings.Contains(start.Context, "tmux-agent "+c) {
			t.Errorf("the context has %s:\n%s", c, start.Context)
		}
	}

	t.Run("a compaction", func(t *testing.T) {
		r := &rosterPane{env: e, session: sessionA}
		r.hook(t, "SessionStart", "source", "startup")
		got, event := r.hook(t, "SessionStart", "source", "compact")
		if event != "SessionStart" || got != start.Context {
			t.Errorf("%s: context = %q; want the start's", event, got)
		}
	})
}

// list --json gives no agent an address in its own channel: agents reach
// each other by send.
func TestListNoNative(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	paneB := e.startChat(t, "proj-b", sessionB)
	e.writeProcessFile(t, "proj-b", sessionB, "proj-b")

	out, stderr, code := e.tmuxAgent(t, "list", "--json")
	if code != 0 {
		t.Fatalf("list --json: exit %d, %s", code, stderr)
	}
	var list struct{ Panes []map[string]json.RawMessage }
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		t.Fatalf("list --json: %v\n%s", err, out)
	}
	for _, r := range list.Panes {
		var pane string
		if err := json.Unmarshal(r["pane"], &pane); err != nil || pane != paneB {
			continue
		}
		if _, ok := r["native"]; ok {
			t.Errorf("proj-b's row has native: %s", r["native"])
		}
		return
	}
	t.Errorf("no row of %s in\n%s", paneB, out)
}

// jobgateUsage stands in for jobgate --help.
const jobgateUsage = "#!/bin/sh\nprintf 'usage:\\n  jobgate run [--exclusive] -- CMD\\n'\n"

// With jobgate on PATH, a session's start tells the agent its usage after
// tmux-agent's.
func TestSessionStartJobgate(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.Stub(t, "jobgate", jobgateUsage)
	e.startChat(t, "proj-b", sessionB)
	e.waitExists(t, "proj-b.started")
	ctx := e.readReply(t, "proj-b.start").Specific.Context
	if !strings.Contains(ctx, "  jobgate run [--exclusive] -- CMD") || !strings.Contains(ctx, "jobgate run --exclusive") {
		t.Errorf("the context has no jobgate usage:\n%s", ctx)
	}
}

// Without jobgate, a session's start tells nothing of it.
func TestSessionStartNoJobgate(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.startChat(t, "proj-b", sessionB)
	e.waitExists(t, "proj-b.started")
	if ctx := e.readReply(t, "proj-b.start").Specific.Context; strings.Contains(ctx, "jobgate") {
		t.Errorf("the context tells of jobgate:\n%s", ctx)
	}
}
