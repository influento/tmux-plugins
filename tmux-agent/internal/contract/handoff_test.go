package contract

import (
	"cmp"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
)

// handoffEnv is a pane whose stub agent (mode named) runs session A, and
// whose /clear starts session B.
type handoffEnv struct {
	*env
	pad string // session A's scratchpad
}

// fireSoon is a lead that fires a cycle two seconds after the turn's
// model call, whose cache lasts an hour.
const fireSoon = "59m58s"

func newHandoff(t *testing.T, opts map[string]string, stubEnv ...string) *handoffEnv {
	t.Helper()
	e := newEnv(t)
	e.MustTmux(t, "set-option", "-g", "@agent_handoff", "on")
	e.MustTmux(t, "set-option", "-g", "@agent_handoff_lead", fireSoon)
	for k, v := range opts {
		e.MustTmux(t, "set-option", "-g", k, v)
	}
	pad := filepath.Join(e.dir, "tmp", "claude-1000", "-work-proj-a", sessionA, "scratchpad")
	if err := os.MkdirAll(pad, 0o700); err != nil {
		t.Fatal(err)
	}
	line := strings.Join(append(stubEnv, "STUB_MODE=named", "STUB_SESSION="+sessionA, "STUB_SESSION2="+sessionB, "tmux-agent run claude"), " ")
	e.typeLine(t, line)
	e.file(t, "agent.pid")
	tmuxtest.WaitFor(t, 10*time.Second, "the agent's box", func() bool {
		_, err := os.Stat(filepath.Join(e.dir, "agent.drawn"))
		return err == nil
	})
	return &handoffEnv{env: e, pad: pad}
}

// say types a line into the stub and waits for it to draw its box again.
func (h *handoffEnv) say(t *testing.T, line string) {
	t.Helper()
	drawn := filepath.Join(h.dir, "agent.drawn")
	if err := os.Remove(drawn); err != nil {
		t.Fatal(err)
	}
	h.typeLine(t, line)
	tmuxtest.WaitFor(t, 10*time.Second, "the agent's box after "+line, func() bool {
		_, err := os.Stat(drawn)
		return err == nil
	})
}

// answer writes the lines the handoff turn adds after its prompt: tool
// calls by name, then the last message with text.
func (h *handoffEnv) answer(t *testing.T, text string, tools ...string) {
	t.Helper()
	h.answerThen(t, text, "", tools...)
}

// answerThen is answer, and a line of another turn with text then after
// it, when then is not "".
func (h *handoffEnv) answerThen(t *testing.T, text, then string, tools ...string) {
	t.Helper()
	var lines []string
	add := func(v any) {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, string(b))
	}
	type block struct {
		Type string `json:"type"`
		Text string `json:"text,omitempty"`
		Name string `json:"name,omitempty"`
	}
	type msg struct {
		ID         string  `json:"id"`
		StopReason string  `json:"stop_reason"`
		Content    []block `json:"content"`
	}
	type entry struct {
		Type      string `json:"type"`
		UUID      string `json:"uuid"`
		Timestamp string `json:"timestamp"`
		Message   any    `json:"message"`
	}
	ts := time.Now().UTC().Format(time.RFC3339Nano)
	for i, tool := range tools {
		add(entry{"assistant", "tool" + tool, ts, msg{"msg_t" + tool, "tool_use", []block{{Type: "tool_use", Name: tool}}}})
		add(entry{"user", "result" + tool, ts, map[string]any{"content": []map[string]string{{"type": "tool_result", "content": "ok" + string(rune('a'+i))}}}})
	}
	add(entry{"assistant", "answer-uuid", ts, msg{"msg_answer", "end_turn", []block{{Type: "text", Text: text}}}})
	if then != "" {
		add(entry{"user", "then-uuid", ts, map[string]string{"content": then}})
	}
	h.write(t, "agent.handoff", strings.Join(lines, "\n")+"\n")
}

func (h *handoffEnv) write(t *testing.T, name, data string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(h.dir, name), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

// lines are the lines typed into the agent so far.
func (h *handoffEnv) lines() string {
	b, _ := os.ReadFile(filepath.Join(h.dir, "agent.lines"))
	return string(b)
}

func (h *handoffEnv) waitLines(t *testing.T, want string) {
	t.Helper()
	tmuxtest.WaitFor(t, 10*time.Second, "lines "+want, func() bool { return h.lines() == want })
}

// label is the text of the pane's handoff label.
func (h *handoffEnv) label(t *testing.T) string {
	t.Helper()
	var labels []struct{ Source, Text string }
	if v := h.opt(t, "@labels"); v != "" {
		if err := json.Unmarshal([]byte(v), &labels); err != nil {
			t.Fatal(err)
		}
	}
	for _, l := range labels {
		if l.Source == "handoff" {
			return l.Text
		}
	}
	return ""
}

func (h *handoffEnv) waitLabel(t *testing.T, want string) {
	t.Helper()
	tmuxtest.WaitFor(t, 10*time.Second, "label "+want, func() bool { return h.label(t) == want })
}

// An idle session whose cache is warm is handed off: the handoff prompt
// is typed at its time, the block is saved with the scratchpad files it
// names, /clear starts the new session, and its start hook gets the
// handoff once. Undo goes back to the old session in the same process.
func TestHandoffCycle(t *testing.T) {
	h := newHandoff(t, nil)
	plan := filepath.Join(h.pad, "plan.md")
	h.write(t, filepath.Join("tmp", "claude-1000", "-work-proj-a", sessionA, "scratchpad", "plan.md"), "the plan\n")
	if err := os.Symlink(plan, filepath.Join(h.pad, "link.md")); err != nil {
		t.Fatal(err)
	}
	kept := filepath.Join(h.Home, ".local", "state", "handoff", sessionA)
	h.answer(t, "Here it is.\n~~~handoff\nGoal: proj-a.\n\nRead: "+filepath.Join(h.pad, "link.md")+"\n\nDrafts: "+plan+" → ~/.local/state/handoff/"+sessionA+"/plan.md\n~~~")

	h.say(t, "turn")
	h.waitLines(t, "turn\n/handoff auto\n/clear\n")
	keptPlan := filepath.Join(kept, "plan.md")
	want := "Handoff from the previous session of this pane:\n\nGoal: proj-a.\n\nRead: " + filepath.Join(h.pad, "link.md") +
		"\n\nDrafts: " + keptPlan + " → ~/.local/state/handoff/" + sessionA + "/plan.md"
	if got := h.context(t, 1); got != want {
		t.Errorf("the new session's context =\n%q\nwant\n%q", got, want)
	}
	h.waitLabel(t, "↻ handed off")
	h.wantOpt(t, "@agent_session", sessionB)
	if b, err := os.ReadFile(keptPlan); err != nil || string(b) != "the plan\n" {
		t.Errorf("kept plan = %q, %v", b, err)
	}
	wantMode(t, kept, 0o700|os.ModeDir)
	wantMode(t, keptPlan, 0o600)
	wantMode(t, filepath.Join(kept, "handoff.md"), 0o600)
	if _, err := os.Lstat(filepath.Join(kept, "link.md")); err == nil {
		t.Errorf("a link was copied")
	}
	saved, err := os.ReadFile(filepath.Join(kept, "handoff.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"session: " + sessionA, "transcript: " + filepath.Join(h.dir, "agent.transcript"), "pane: " + h.pane, "answer: answer-uuid", "Drafts: " + keptPlan + " → ~/.local/state/handoff/" + sessionA + "/plan.md"} {
		if !strings.Contains(string(saved), "\n"+line+"\n") && !strings.HasPrefix(string(saved), line+"\n") {
			t.Errorf("handoff.md has no line %q:\n%s", line, saved)
		}
	}

	t.Run("a clear the user types gets no handoff", func(t *testing.T) {
		h.say(t, "/clear")
		if got := h.context(t, 2); got != "" {
			t.Errorf("context = %q, want none", got)
		}
	})
	t.Run("undo goes back to the old session", func(t *testing.T) {
		if _, stderr, code := h.tmuxAgent(t, "handoff", "undo", h.pane); code != 0 {
			t.Fatalf("handoff undo: exit %d, %s", code, stderr)
		}
		h.waitLines(t, "turn\n/handoff auto\n/clear\n/clear\n/resume "+sessionA+"\n")
		tmuxtest.WaitFor(t, 10*time.Second, "session A", func() bool { return h.opt(t, "@agent_session") == sessionA })
		if _, _, code := h.tmuxAgent(t, "handoff", "undo", h.pane); code == 0 {
			t.Errorf("a second undo: exit 0, want an error")
		}
	})
}

// context is what handoff context printed at the stub's nth clear: the
// additional context, "" for nothing.
func (h *handoffEnv) context(t *testing.T, n int) string {
	t.Helper()
	path := filepath.Join(h.dir, "agent.context"+strconv.Itoa(n))
	tmuxtest.WaitFor(t, 10*time.Second, path, func() bool {
		_, err := os.Stat(path)
		return err == nil
	})
	b, err := os.ReadFile(path)
	if err != nil || len(b) == 0 {
		return ""
	}
	var out struct {
		Specific struct {
			Event   string `json:"hookEventName"`
			Context string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal(b, &out); err != nil || out.Specific.Event != "SessionStart" {
		t.Fatalf("handoff context printed %q: %v", b, err)
	}
	return out.Specific.Context
}

func wantMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	st, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode() != want {
		t.Errorf("%s: mode %v, want %v", path, st.Mode(), want)
	}
}

// log is tmux-agent's log.
func (h *handoffEnv) log() string {
	b, _ := os.ReadFile(filepath.Join(h.StateHome, "tmux-agent", "log"))
	return string(b)
}

func (h *handoffEnv) waitLog(t *testing.T, want string) {
	t.Helper()
	tmuxtest.WaitFor(t, 10*time.Second, "the log to say "+want, func() bool { return strings.Contains(h.log(), want) })
}

const goodBlock = "~~~handoff\nGoal: proj-a.\n~~~"

// A cycle that cannot start leaves the session as it is: nothing is typed,
// the log says why, and no label shows. Off (by default, or for the pane)
// nothing arms at all.
func TestHandoffSkips(t *testing.T) {
	for _, tc := range []struct {
		name    string
		opts    map[string]string
		stubEnv []string
		turn    string
		setup   func(t *testing.T, h *handoffEnv)
		why     string // "" for a pane that never arms
	}{
		{name: "off by default", setup: func(t *testing.T, h *handoffEnv) {
			t.Helper()
			h.MustTmux(t, "set-option", "-gu", "@agent_handoff")
		}},
		{name: "off for the pane", setup: func(t *testing.T, h *handoffEnv) {
			t.Helper()

			h.MustTmux(t, "set-option", "-p", "-t", h.pane, "@agent_handoff", "off")
		}},
		{name: "a 5 minute cache", stubEnv: []string{"STUB_TTL=5m"}, why: "skipped: the cache lasts 5 minutes"},
		{name: "a cold cache", stubEnv: []string{"STUB_CALL_AT=2000-01-01T00:00:00.000Z"}, why: "skipped: the cache is cold already"},
		{name: "a draft", turn: "turn-draft", why: "skipped: the agent is not idle at an empty input box"},
		{name: "a small context", stubEnv: []string{"STUB_TOKENS=1000"}, why: "skipped: context 1010 under 120000 tokens"},
		{name: "a background shell", stubEnv: []string{"STUB_IDLE=shell"}, why: "skipped: a background shell runs"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHandoff(t, tc.opts, tc.stubEnv...)
			h.answer(t, goodBlock)
			if tc.setup != nil {
				tc.setup(t, h)
			}
			turn := cmp.Or(tc.turn, "turn")
			h.say(t, turn)
			if tc.why == "" {
				if got := h.opt(t, "@agent_handoff_state"); got != "" {
					t.Errorf("@agent_handoff_state = %q after the turn, want none", got)
				}
			} else {
				h.waitLog(t, "handoff "+h.pane+": "+tc.why)
			}
			if got := h.lines(); got != turn+"\n" {
				t.Errorf("typed %q, want only %q", got, turn)
			}
			if got := h.label(t); got != "" {
				t.Errorf("label = %q, want none", got)
			}
			h.wantOpt(t, "@agent_handoff_state", "")
		})
	}
}

// A handoff turn that cannot hand off stops the cycle: no /clear, a label
// that says why, and the log.
func TestHandoffStops(t *testing.T) {
	for _, tc := range []struct {
		name  string
		opts  map[string]string
		setup func(t *testing.T, h *handoffEnv)
		why   string
	}{
		{name: "no block", setup: func(t *testing.T, h *handoffEnv) {
			t.Helper()
			h.answer(t, "No block here.")
		}, why: "the answer has no handoff block"},
		{name: "two blocks", setup: func(t *testing.T, h *handoffEnv) {
			t.Helper()
			h.answer(t, goodBlock+"\n"+goodBlock)
		}, why: "the answer has 2 handoff blocks"},
		{name: "an empty block", setup: func(t *testing.T, h *handoffEnv) {
			t.Helper()
			h.answer(t, "~~~handoff\n\n~~~")
		}, why: "the handoff block is empty"},
		{name: "an edit", setup: func(t *testing.T, h *handoffEnv) {
			t.Helper()
			h.answer(t, goodBlock, "Bash", "Edit")
		}, why: "the handoff turn called Edit"},
		{name: "a permission ask", setup: func(t *testing.T, h *handoffEnv) {
			t.Helper()
			h.write(t, "agent.ask", "")
		}, why: "the handoff turn asked: Bash(ls)"},
		{name: "no answer in time", opts: map[string]string{"@agent_handoff_timeout": "2s"}, why: "no answer in 2s"},
		{name: "a turn after the handoff", setup: func(t *testing.T, h *handoffEnv) {
			t.Helper()

			h.answer(t, goodBlock)
			h.write(t, "agent.late", "")
		}, why: "a turn started after the handoff"},
		{name: "a line of another turn after the answer", setup: func(t *testing.T, h *handoffEnv) {
			t.Helper()

			h.answerThen(t, goodBlock, "<task-notification>done</task-notification>")
		}, why: "a turn started after the handoff"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHandoff(t, tc.opts)
			if tc.setup != nil {
				tc.setup(t, h)
			}
			h.say(t, "turn")
			h.waitLabel(t, "↻ stopped: "+tc.why)
			h.waitLog(t, "handoff "+h.pane+": stopped: "+tc.why)
			if got := h.lines(); got != "turn\n/handoff auto\n" {
				t.Errorf("typed %q, want the turn and the handoff prompt only", got)
			}
			h.wantOpt(t, "@agent_handoff_state", "")
		})
	}
}

// After a stop, a real turn's end arms a fresh cycle: here the turn that
// made the first handoff stale.
func TestHandoffAfterStale(t *testing.T) {
	h := newHandoff(t, nil)
	h.answer(t, goodBlock)
	h.write(t, "agent.late", "")
	h.say(t, "turn")
	h.waitLabel(t, "↻ stopped: a turn started after the handoff")
	h.say(t, "turn")
	h.waitLines(t, "turn\n/handoff auto\nturn\n/handoff auto\n/clear\n")
	if got := h.context(t, 1); got != "Handoff from the previous session of this pane:\n\nGoal: proj-a." {
		t.Errorf("context = %q", got)
	}
}

// A context at or above @agent_handoff_full hands off at the turn's end
// when no focused client shows the pane, not at the idle deadline.
func TestHandoffFull(t *testing.T) {
	h := newHandoff(t, map[string]string{"@agent_handoff_lead": "1m", "@agent_handoff_full": "10"})
	h.answer(t, goodBlock)
	h.say(t, "turn")
	h.waitLines(t, "turn\n/handoff auto\n/clear\n")
}

// An armed pane shows the time left to its handoff, and a turn that
// arrives while the handoff turn's answer is saved is pointed at.
func TestHandoffArmed(t *testing.T) {
	t.Run("the time left", func(t *testing.T) {
		h := newHandoff(t, map[string]string{"@agent_handoff_lead": "1m"})
		h.say(t, "turn")
		tmuxtest.WaitFor(t, 10*time.Second, "@agent_handoff_at", func() bool { return h.opt(t, "@agent_handoff_at") != "" })
		out, stderr, code := h.tmuxAgent(t, "pick-rows")
		if code != 0 {
			t.Fatalf("pick-rows: exit %d, %s", code, stderr)
		}
		if !strings.Contains(out, "↻ 58m") && !strings.Contains(out, "↻ 59m") {
			t.Errorf("pick-rows shows no ↻ 58m or 59m:\n%s", out)
		}
	})
	t.Run("a turn after the answer", func(t *testing.T) {
		h := newHandoff(t, nil)
		h.answer(t, goodBlock)
		h.write(t, "agent.after", "")
		h.say(t, "turn")
		want := "Handoff from the previous session of this pane:\n\nGoal: proj-a.\n\nA turn arrived after this handoff; read the last entries of " + filepath.Join(h.dir, "agent.transcript") + "."
		if got := h.context(t, 1); got != want {
			t.Errorf("context = %q, want %q", got, want)
		}
	})
}
