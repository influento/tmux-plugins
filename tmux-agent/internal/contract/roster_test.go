package contract

import (
	"encoding/json"
	"strings"
	"testing"
)

const sessionD = "dddddddd-1111-4222-8333-444444444444"

// rosterPane is the test's pane as an agent whose hooks the test sends.
type rosterPane struct {
	*env
	session string
}

// hook sends one hook event of the pane's agent, and returns the context
// its output gives the agent and the event that output names; none for
// no output.
func (r *rosterPane) hook(t *testing.T, event string, fields ...any) (context, named string) {
	t.Helper()
	b, err := json.Marshal(hookEvent(event, r.session, fields...))
	if err != nil {
		t.Fatal(err)
	}
	out, stderr, code := r.tmuxAgentIn(t, r.pane, string(b), "hook", "claude")
	if code != 0 {
		t.Fatalf("hook %s: exit %d, %s", event, code, stderr)
	}
	if out == "" {
		return "", ""
	}
	var reply struct {
		Specific struct {
			Event   string `json:"hookEventName"`
			Context string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(out), &reply); err != nil {
		t.Fatalf("hook %s printed %q: %v", event, out, err)
	}
	return reply.Specific.Context, reply.Specific.Event
}

func (r *rosterPane) prompt(t *testing.T, text string) string {
	t.Helper()
	got, event := r.hook(t, "UserPromptSubmit", "prompt", text)
	if got != "" && event != "UserPromptSubmit" {
		t.Errorf("the prompt's reply names %q", event)
	}
	return got
}

// lists reports whether context lists the agent name.
func lists(context, name string) bool { return strings.Contains(context, "\n- `"+name+"`") }

// An agent gets the list of the other live agents with its first prompt,
// and again with its next prompt or after its next tool call whenever the
// list changed: an agent opened, closed or renamed. A new session and a
// compaction get it again.
func TestRoster(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.MustTmux(t, "rename-window", "-t", e.pane, "proj-a-me")
	e.startChat(t, "relay", sessionB)
	r := &rosterPane{env: e, session: sessionA}
	r.hook(t, "SessionStart", "source", "startup")

	t.Run("the first prompt", func(t *testing.T) {
		got := r.prompt(t, "hi")
		if !lists(got, "relay") || strings.Contains(got, "proj-a-me") {
			t.Errorf("context = %q; want relay, not the agent itself", got)
		}
	})
	t.Run("no change", func(t *testing.T) {
		if got := r.prompt(t, "again"); got != "" {
			t.Errorf("context = %q, want none", got)
		}
	})
	t.Run("an agent opens: the next tool call", func(t *testing.T) {
		e.startChat(t, "kid-b", sessionC)
		got, event := r.hook(t, "PostToolUse", "tool_name", "Bash", "tool_input", map[string]any{"command": "ls"})
		if event != "PostToolUse" || !lists(got, "kid-b") || !lists(got, "relay") {
			t.Errorf("%s: context = %q; want kid-b and relay after the tool call", event, got)
		}
	})
	t.Run("an agent renamed", func(t *testing.T) {
		e.MustTmux(t, "rename-window", "-t", "kid-b", "kid-c")
		if got := r.prompt(t, "next"); !lists(got, "kid-c") || lists(got, "kid-b") {
			t.Errorf("context = %q; want kid-c, no kid-b", got)
		}
	})
	t.Run("an agent closes", func(t *testing.T) {
		e.MustTmux(t, "kill-window", "-t", "kid-c")
		if got := r.prompt(t, "next"); lists(got, "kid-c") || !lists(got, "relay") {
			t.Errorf("context = %q; want relay, no kid-c", got)
		}
	})
	t.Run("a compaction", func(t *testing.T) {
		r.hook(t, "SessionStart", "source", "compact")
		if got := r.prompt(t, "next"); !lists(got, "relay") {
			t.Errorf("context = %q; want the whole list", got)
		}
	})
	t.Run("a new session", func(t *testing.T) {
		r.hook(t, "SessionEnd", "reason", "clear")
		r.session = sessionD
		r.hook(t, "SessionStart", "source", "clear")
		if got := r.prompt(t, "next"); !lists(got, "relay") {
			t.Errorf("context = %q; want the whole list", got)
		}
	})
	t.Run("names", func(t *testing.T) {
		if got := r.prompt(t, "delegate it to agent kid-x"); !strings.Contains(got, "`tmux-agent send --start kid-x TEXT`") {
			t.Errorf("a new agent: context = %q; want the start line", got)
		}
		if got := r.prompt(t, "ask rleay what it found"); !strings.Contains(got, "`rleay`; `relay` is near it") {
			t.Errorf("a near name: context = %q; want the near line", got)
		}
		if got := r.prompt(t, "the delay part"); got != "" {
			t.Errorf("no name: context = %q, want none", got)
		}
	})
}
