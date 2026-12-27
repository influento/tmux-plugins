package contract

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
)

// handoffEnv is a pane whose stub agent (mode named) runs session A.
type handoffEnv struct {
	*env
	pad string // session A's scratchpad
}

// fireSoon is a lead that fires a move at the turn's end: the cache of
// the turn's model call lasts an hour.
const fireSoon = "1h"

func newHandoff(t *testing.T, opts map[string]string, stubEnv ...string) *handoffEnv {
	t.Helper()
	e := newEnv(t)
	// The move itself: Claude Code would keep its session warm, or compact.
	e.MustTmux(t, "set-option", "-g", "@agent_handoff", "move")
	e.MustTmux(t, "set-option", "-g", "@agent_handoff_lead", fireSoon)
	for k, v := range opts {
		e.MustTmux(t, "set-option", "-g", k, v)
	}
	h := &handoffEnv{env: e, pad: filepath.Join(e.dir, "tmp", "claude-1000", "-work-proj-a", sessionA, "scratchpad")}
	if err := os.MkdirAll(h.pad, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if t.Failed() {
			m, _ := os.ReadFile(h.kept(sessionA, "move.json"))
			kept, _ := filepath.Glob(h.kept("*", "*"))
			t.Logf("typed %q\nflag %s\nmove: %s\nkept: %q\nlog:\n%s", h.lines(), h.opt(t, "@attention"), m, kept, h.log())
		}
	})

	h.launchAgent(t, stubEnv...)
	return h
}

// launchAgent starts the stub in session A, in the folder proj-a.
func (h *handoffEnv) launchAgent(t *testing.T, stubEnv ...string) {
	t.Helper()
	line := strings.Join(append(stubEnv, "TMUX_AGENT_DEBUG=1", "STUB_MODE=named", "STUB_SESSION="+sessionA, "STUB_SESSION2="+sessionB, "tmux-agent run claude --agent proj-role"), " ")
	h.typeLine(t, `mkdir -p "$HOME/proj-a" && cd "$HOME/proj-a" && `+line)
	h.file(t, "agent.pid")
	h.waitExists(t, "agent.drawn")
}

// say types a line into the stub and waits for it to draw its box again.
func (h *handoffEnv) say(t *testing.T, line string) {
	t.Helper()
	h.sayTo(t, h.pane, "agent", line)
}

func (h *handoffEnv) write(t *testing.T, name, data string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(h.dir, name), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (h *handoffEnv) remove(t *testing.T, name string) {
	t.Helper()
	if err := os.Remove(filepath.Join(h.dir, name)); err != nil {
		t.Fatal(err)
	}
}

// answer sets what the handoff turn says.
func (h *handoffEnv) answer(t *testing.T, text string) {
	t.Helper()
	h.write(t, "agent.answer", text)
}

// turn sets the steps of the handoff turn.
func (h *handoffEnv) turn(t *testing.T, steps ...string) {
	t.Helper()
	h.write(t, "agent.turn", strings.Join(steps, "\n")+"\n")
}

// lines are the lines sent in the agent's input box so far.
func (h *handoffEnv) lines() []string {
	b, _ := os.ReadFile(filepath.Join(h.dir, "agent.lines"))
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
}

func (h *handoffEnv) waitLine(t *testing.T, want string) {
	t.Helper()
	tmuxtest.WaitFor(t, 10*time.Second, "the line "+want, func() bool { return slices.Contains(h.lines(), want) })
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

// waitMoved waits until the pane is in the session that a /resume typed
// last names, and returns it.
func (h *handoffEnv) waitMoved(t *testing.T) string {
	t.Helper()
	session := ""
	tmuxtest.WaitFor(t, 15*time.Second, "the agent's box in a new session", func() bool {
		b, err := os.ReadFile(filepath.Join(h.dir, "sw.done"))
		session = string(b)
		return err == nil && session != "" && h.opt(t, "@agent_session") == session
	})
	h.wantOpt(t, "@revive_cmd", "tmux-agent revive claude "+session)
	tmuxtest.WaitFor(t, 10*time.Second, "the move to be over", func() bool { return h.opt(t, "@agent_move") == "" })
	return session
}

// transcript is the path of a session's transcript, "" for none.
func (h *handoffEnv) transcript(session string) string {
	found, _ := filepath.Glob(filepath.Join(h.Home, ".claude", "projects", "*", session+".jsonl"))
	if len(found) != 1 {
		return ""
	}
	return found[0]
}

// wantSessions checks how many sessions have a transcript.
func (h *handoffEnv) wantSessions(t *testing.T, want int) {
	t.Helper()
	found, err := filepath.Glob(filepath.Join(h.Home, ".claude", "projects", "*", "*.jsonl"))
	if err != nil || len(found) != want {
		t.Errorf("sessions on disk: %q, %v; want %d", found, err, want)
	}
}

// waitDropped waits until the run that prepares a session wrote it whole,
// and its session is gone: the move stopped meanwhile. left sessions have
// a transcript then.
func (h *handoffEnv) waitDropped(t *testing.T, left int) {
	t.Helper()
	h.waitExists(t, "prep.over")
	tmuxtest.WaitFor(t, 10*time.Second, "the session prepared to be dropped", func() bool {
		found, err := filepath.Glob(filepath.Join(h.Home, ".claude", "projects", "*", "*.jsonl"))
		return err == nil && len(found) == left
	})
}

type row struct {
	Type       string
	Entrypoint string
	Attachment struct {
		Type    string
		Content []string
		Prompt  string
		Tasks   []map[string]any
		Ended   []string
	}
	Message struct{ Content json.RawMessage }
}

// rows are a session's transcript.
func (h *handoffEnv) rows(t *testing.T, session string) []row {
	t.Helper()
	b, err := os.ReadFile(h.transcript(session))
	if err != nil {
		t.Fatal(err)
	}
	var out []row
	for line := range strings.SplitSeq(strings.TrimSpace(string(b)), "\n") {
		var r row
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("%v: %s", err, line)
		}
		out = append(out, r)
	}
	return out
}

// contexts are the texts that hooks gave session.
func (h *handoffEnv) contexts(t *testing.T, session string) []string {
	t.Helper()
	var out []string
	for _, r := range h.rows(t, session) {
		out = append(out, r.Attachment.Content...)
	}
	return out
}

// prompts are the prompts session took.
func (h *handoffEnv) prompts(t *testing.T, session string) []string {
	t.Helper()
	var out []string
	for _, r := range h.rows(t, session) {
		var s string
		if r.Type == "user" && json.Unmarshal(r.Message.Content, &s) == nil {
			out = append(out, s)
		}
		if r.Attachment.Type == "queued_command" {
			out = append(out, r.Attachment.Prompt)
		}
	}
	return out
}

func (h *handoffEnv) kept(session, name string) string {
	return filepath.Join(h.Home, ".local", "state", "handoff", session, name)
}

// heldPrompts are the prompts in a file of session's handoff folder.
func (h *handoffEnv) heldPrompts(session, name string) []string {
	b, _ := os.ReadFile(h.kept(session, name))
	var out []string
	for line := range strings.SplitSeq(string(b), "\n") {
		var p struct{ Prompt string }
		if json.Unmarshal([]byte(line), &p) == nil {
			out = append(out, p.Prompt)
		}
	}
	return out
}

func (h *handoffEnv) waitHeld(t *testing.T, want ...string) {
	t.Helper()
	tmuxtest.WaitFor(t, 10*time.Second, fmt.Sprintf("%q held", want), func() bool { return slices.Equal(h.heldPrompts(sessionA, "held.jsonl"), want) })
}

func (h *handoffEnv) waitDelivered(t *testing.T, session string, want ...string) {
	t.Helper()
	tmuxtest.WaitFor(t, 10*time.Second, fmt.Sprintf("%q delivered", want), func() bool { return slices.Equal(h.heldPrompts(session, "delivered.jsonl"), want) })
	if got := h.heldPrompts(session, "held.jsonl"); len(got) > 0 {
		t.Errorf("still held: %q", got)
	}
}

// note is the context that session got with a prompt; its messages in
// order, each after who it is from.
func (h *handoffEnv) wantNote(t *testing.T, session string, want ...string) {
	t.Helper()
	cs := h.contexts(t, session)
	if len(cs) == 0 {
		t.Fatalf("session %s got no context", session)
	}
	note := cs[len(cs)-1]
	if !strings.HasPrefix(note, "## Messages you've missed\n\n") {
		t.Fatalf("context = %q, want the messages missed", note)
	}
	at := 0
	for i := 0; i+1 < len(want); i += 2 {
		head := fmt.Sprintf("### %d: from %s, ", i/2+1, want[i])
		for _, part := range []string{head, "\n\n" + want[i+1]} {
			n := strings.Index(note[at:], part)
			if n < 0 {
				t.Fatalf("the note has no %q after byte %d:\n%s", part, at, note)
			}
			at += n + len(part)
		}
	}
	if got := strings.Count(note, "\n### "); got != len(want)/2 {
		t.Errorf("the note holds %d messages, want %d:\n%s", got, len(want)/2, note)
	}
}

// hook sends a hook event of the pane's agent from outside it.
func (h *handoffEnv) hook(t *testing.T, event string, fields ...any) string {
	t.Helper()
	b, err := json.Marshal(hookEvent(event, h.opt(t, "@agent_session"), fields...))
	if err != nil {
		t.Fatal(err)
	}
	out, stderr, code := h.tmuxAgentIn(t, h.pane, string(b), "hook", "claude")
	if code != 0 {
		t.Fatalf("hook %s: exit %d, %s", event, code, stderr)
	}
	return out
}

// look has the pane's watcher look.
func (h *handoffEnv) look(t *testing.T) {
	t.Helper()
	h.tmuxAgent(t, "renamed", h.Display(t, h.pane, "#{window_id}"), h.pane)
}

// rename renames the pane's window, its hook run.
func (h *handoffEnv) rename(t *testing.T, name string) {
	t.Helper()
	h.MustTmux(t, "rename-window", "-t", h.pane, name)
	h.tmuxAgent(t, "renamed", h.Display(t, h.pane, "#{window_id}"))
}

// moveRecord is the pane's move.
func (h *handoffEnv) moveRecord(t *testing.T) map[string]any {
	t.Helper()
	b, err := os.ReadFile(h.kept(sessionA, "move.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func (h *handoffEnv) waitStep(t *testing.T, want string) {
	t.Helper()
	tmuxtest.WaitFor(t, 10*time.Second, "the move's step "+want, func() bool {
		b, err := os.ReadFile(h.kept(sessionA, "move.json"))
		return err == nil && strings.Contains(string(b), `"step":"`+want+`"`)
	})
}

// setRecord changes fields of the pane's move.
func (h *handoffEnv) setRecord(t *testing.T, kv ...any) {
	t.Helper()
	m := map[string]any{}
	if _, err := os.Stat(h.kept(sessionA, "move.json")); err == nil {
		m = h.moveRecord(t)
	}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i].(string)] = kv[i+1]
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	path := h.kept(sessionA, "move.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".test", b, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".test", path); err != nil {
		t.Fatal(err)
	}
}

const (
	goodBlock   = "~~~handoff\nGoal: proj-a.\n~~~"
	intro       = "Handoff from the previous session of this pane:\n\n"
	wakeMoved   = "Go on from the handoff. Handle each of the messages you've missed now: answer each that asks for something."
	wakeStopped = "The move to a new session stopped. Handle each of the messages you've missed now: answer each that asks for something."
	notice      = "<task-notification>done</task-notification>"
	idle        = "[Cross-session idle notice] proj-b is idle"
	peer        = "<cross-session-message from=\"uds:/b\">hi</cross-session-message>"
	byItself    = "another agent or a background job"
)

// wantHandoff checks the context a session was made with: the handoff's
// body, and what comes after it.
func (h *handoffEnv) wantHandoff(t *testing.T, session, body string) {
	t.Helper()
	cs := h.contexts(t, session)
	if len(cs) == 0 || !strings.HasPrefix(cs[0], intro+body+"\n\nAbout this session: ") {
		t.Errorf("contexts of the new session = %q, want the handoff %q first", cs, body)
	}
}

// An idle session whose cache is warm moves to a new one: the handoff
// prompt is typed at its time, the block is saved with the scratchpad
// files it names, a new session that holds it is prepared, and one /resume
// goes there. With no message held nothing else is typed. Undo goes back.
func TestHandoffCycle(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, nil, "CLAUDECODE=1", "CLAUDE_CODE_ENTRYPOINT=cli")
	h.rename(t, "proj-a-win")
	h.waitLine(t, "/rename proj-a-win")
	put := func(name, data string) string {
		p := filepath.Join(h.pad, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	plan, other := put("plan.md", "the plan\n"), put("sub/plan.md", "another\n")
	big := put("big.bin", strings.Repeat("x", 1<<20+1))
	link := filepath.Join(h.pad, "link.md")
	if err := os.Symlink(plan, link); err != nil {
		t.Fatal(err)
	}
	kept := func(name string) string { return h.kept(sessionA, name) }
	body := func(plan, other string) string {
		return "Goal: proj-a.\n\nRead: " + link + " " + big + "\n\nDrafts: " + plan + " " + other + " → ~/x/plan.md"
	}
	h.answer(t, "Here it is.\n~~~handoff\n"+body(plan, other)+"\n~~~")

	h.say(t, "turn")
	session := h.waitMoved(t)
	if got, want := h.lines(), []string{"/rename proj-a-win", "turn", "/handoff auto", "/resume " + session}; !slices.Equal(got, want) {
		t.Errorf("typed %q, want %q", got, want)
	}
	// The longer path is copied first, under its own name.
	h.wantHandoff(t, session, body(kept("2-plan.md"), kept("plan.md"))+"\n\n## Not kept\n\n"+
		"These paths are named above, but no copy of them was made. Each is, if at all, only where it says here:\n"+
		"\n- "+link+": too many levels of symbolic links\n- "+big+": 1048577 bytes, over 1048576")
	for name, want := range map[string]string{"plan.md": "another\n", "2-plan.md": "the plan\n"} {
		if b, err := os.ReadFile(kept(name)); err != nil || string(b) != want {
			t.Errorf("kept %s = %q, %v; want %q", name, b, err, want)
		}
		wantMode(t, kept(name), 0o600)
	}
	wantMode(t, kept("."), 0o700|os.ModeDir)
	wantMode(t, kept("handoff.md"), 0o600)
	wantMode(t, kept("move.json"), 0o600)
	for _, name := range []string{"link.md", "big.bin"} {
		if _, err := os.Lstat(kept(name)); err == nil {
			t.Errorf("%s was copied", name)
		}
	}
	saved, err := os.ReadFile(kept("handoff.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"session: " + sessionA, "transcript: " + h.transcript(sessionA), "pane: " + h.pane, "prompt: p2", "Goal: proj-a."} {
		if !strings.Contains("\n"+string(saved), "\n"+line+"\n") {
			t.Errorf("handoff.md has no line %q:\n%s", line, saved)
		}
	}
	env, err := os.ReadFile(filepath.Join(h.dir, "prep.env"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"TMUX", "TMUX_PANE", "TMUX_AGENT_RUN", "CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT"} {
		if strings.Contains("\n"+string(env), "\n"+name+"=") {
			t.Errorf("the run that prepares has %s", name)
		}
	}
	args, err := os.ReadFile(filepath.Join(h.dir, "prep.args"))
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Split(string(args), "\x00")
	for _, want := range []string{"--setting-sources=", "--strict-mcp-config"} {
		if !slices.Contains(got, want) {
			t.Errorf("the run that prepares has no %s: %q", want, got)
		}
	}
	if slices.Contains(got, "--name") {
		t.Errorf("the run that prepares has %q, want no --name: it would register under the pane's name", got)
	}
	if rows, err := os.ReadFile(h.transcript(session)); err != nil || !strings.Contains(string(rows), `"agentName":"proj-a-win"`) {
		t.Errorf("the new session's rows have no agentName proj-a-win (%v)", err)
	}
	if cwd := h.file(t, "prep.cwd"); cwd != filepath.Join(h.Home, "proj-a") {
		t.Errorf("the run that prepares runs in %s", cwd)
	}
	h.waitLabel(t, "↻ moved")
	h.wantOpt(t, "@agent_role", "proj-role")

	t.Run("a prompt in the new session ends the move", func(t *testing.T) {
		h.MustTmux(t, "set-option", "-g", "@agent_handoff_lead", "1m")
		h.say(t, "turn")
		if got := h.label(t); got != "" {
			t.Errorf("label = %q, want none", got)
		}
	})
	t.Run("undo waits for no mode, then goes back", func(t *testing.T) {
		h.MustTmux(t, "copy-mode", "-t", h.pane)
		if _, stderr, code := h.tmuxAgent(t, "handoff", "undo", h.pane); code == 0 || !strings.Contains(stderr, "in a mode") {
			t.Fatalf("handoff undo in copy mode: exit %d, %s", code, stderr)
		}
		h.MustTmux(t, "send-keys", "-t", h.pane, "-X", "cancel")
		if _, stderr, code := h.tmuxAgent(t, "handoff", "undo", h.pane); code != 0 {
			t.Fatalf("handoff undo: exit %d, %s", code, stderr)
		}
		tmuxtest.WaitFor(t, 10*time.Second, "session A", func() bool { return h.opt(t, "@agent_session") == sessionA })
		// The session's own name was an older one.
		tmuxtest.WaitFor(t, 10*time.Second, "the name typed again", func() bool {
			lines := h.lines()
			return lines[len(lines)-1] == "/rename proj-a-win"
		})
		if _, stderr, code := h.tmuxAgent(t, "handoff", "undo", h.pane); code == 0 || !strings.Contains(stderr, "no handoff to undo") {
			t.Errorf("a second undo: exit %d, %s; want an error", code, stderr)
		}
	})
}

// Drafts named with braces are kept, each under its own name.
func TestHandoffBraces(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, nil)
	names := []string{"a.sh", "b.sh", "x1.sh", "x2.sh"}
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(h.pad, name), []byte(name+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	h.answer(t, "~~~handoff\nDrafts: "+h.pad+"/{a.sh,b.sh} and "+h.pad+"/x{1,2}.sh.\n~~~")
	h.say(t, "turn")
	session := h.waitMoved(t)
	cs := h.contexts(t, session)
	if len(cs) == 0 {
		t.Fatal("the new session has no context")
	}
	for _, name := range names {
		if b, err := os.ReadFile(h.kept(sessionA, name)); err != nil || string(b) != name+"\n" {
			t.Errorf("kept %s = %q, %v", name, b, err)
		}
		if !strings.Contains(cs[0], h.kept(sessionA, name)) {
			t.Errorf("the handoff does not name the kept %s:\n%s", name, cs[0])
		}
	}
}

// A draft that is not kept is named by the path where it is, and the new
// session is told so; what the run that prepares it writes takes no
// draft's place.
func TestHandoffNotKept(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, nil)
	otherPad := filepath.Join(filepath.Dir(filepath.Dir(h.pad)), sessionB, "scratchpad")
	for _, dir := range []string{otherPad} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for path, size := range map[string]int{
		filepath.Join(h.pad, "out.json"):       10,
		filepath.Join(h.pad, "out.jsonl"):      1<<20 + 1,
		filepath.Join(h.pad, "context.json"):   10,
		filepath.Join(h.pad, "prepare"):        10,
		filepath.Join(otherPad, "baseline.py"): 10,
	} {
		if err := os.WriteFile(path, []byte(strings.Repeat("x", size)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	h.answer(t, "~~~handoff\nDrafts: "+h.pad+"/{out.json,out.jsonl}, "+h.pad+"/gone.py; "+h.pad+"/r{1..3}.sh "+
		h.pad+"/context.json "+h.pad+"/prepare "+otherPad+"/baseline.py → "+h.kept(sessionA, "baseline.py")+"\n~~~")
	h.say(t, "turn")
	cs := h.contexts(t, h.waitMoved(t))
	if len(cs) == 0 {
		t.Fatal("the new session has no context")
	}
	text, list, ok := strings.Cut(cs[0], "\n\n## Not kept\n\n")
	if !ok {
		t.Fatalf("the handoff does not say what was not kept:\n%s", cs[0])
	}
	for _, path := range []string{h.pad + "/out.jsonl", h.pad + "/gone.py", h.pad + "/r{1..3}.sh", otherPad + "/baseline.py"} {
		if !strings.Contains(text, path) {
			t.Errorf("the text lost the path %s:\n%s", path, text)
		}
		if !strings.Contains(list, "\n- "+path+": ") {
			t.Errorf("%s is not listed as not kept:\n%s", path, list)
		}
	}
	if strings.Contains(text, h.kept(sessionA, "out.jsonl")) {
		t.Errorf("the text names a kept out.jsonl:\n%s", text)
	}
	for _, name := range []string{"out.json", "context.json"} {
		if b, err := os.ReadFile(h.kept(sessionA, name)); err != nil || string(b) != strings.Repeat("x", 10) {
			t.Errorf("kept %s = %q, %v", name, b, err)
		}
		if !strings.Contains(text, h.kept(sessionA, name)) || strings.Contains(list, "/"+name+": ") {
			t.Errorf("%s is not named as kept:\n%s", name, cs[0])
		}
	}
}

// A draft that is a folder is kept whole, or not at all: "Not kept" then
// names the folder and the path inside it that could not be copied.
func TestHandoffFolderDraft(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, nil)
	put := func(name string, data []byte) {
		t.Helper()
		p := filepath.Join(h.pad, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{"project/slides/a.html": "<p>a</p>\n", "project/deck.css": "p {}\n"}
	for name, data := range files {
		put(filepath.Join("deck", name), []byte(data))
	}
	if err := os.MkdirAll(filepath.Join(h.pad, "deck", "project", "empty"), 0o700); err != nil {
		t.Fatal(err)
	}
	put("links/a.md", []byte("a\n"))
	if err := os.Symlink(filepath.Join(h.pad, "links", "a.md"), filepath.Join(h.pad, "links", "b.md")); err != nil {
		t.Fatal(err)
	}
	put("huge/notes.md", []byte("n\n"))
	put("huge/big.bin", []byte(strings.Repeat("x", 1<<20+1)))
	for i := range 9 {
		put(fmt.Sprintf("total/chunk%d", i), []byte(strings.Repeat("x", 1<<20)))
	}
	h.answer(t, "~~~handoff\nDrafts: "+h.pad+"/deck → "+h.kept(sessionA, "deck")+"; "+
		h.pad+"/links "+h.pad+"/huge "+h.pad+"/total\n~~~")
	h.say(t, "turn")
	cs := h.contexts(t, h.waitMoved(t))
	if len(cs) == 0 {
		t.Fatal("the new session has no context")
	}
	text, list, _ := strings.Cut(cs[0], "\n\n## Not kept\n\n")

	t.Run("a folder is kept whole", func(t *testing.T) {
		deck := h.kept(sessionA, "deck")
		if !strings.Contains(text, "Drafts: "+deck+" → "+deck+";") || strings.Contains(text, h.pad+"/deck") {
			t.Errorf("the handoff does not name the kept deck:\n%s", cs[0])
		}
		if strings.Contains(list, "/deck") {
			t.Errorf("deck is listed as not kept:\n%s", list)
		}
		for name, want := range files {
			p := filepath.Join(deck, name)
			if b, err := os.ReadFile(p); err != nil || string(b) != want {
				t.Errorf("kept deck/%s = %q, %v; want %q", name, b, err, want)
			}
			wantMode(t, p, 0o600)
		}
		for _, dir := range []string{"", "project", "project/slides", "project/empty"} {
			wantMode(t, filepath.Join(deck, dir), 0o700|os.ModeDir)
		}
	})
	t.Run("a folder that cannot be copied whole is not kept", func(t *testing.T) {
		for name, why := range map[string][]string{
			"links": {"b.md", "too many levels of symbolic links"},
			"huge":  {"big.bin", "1048577 bytes, over 1048576"},
			"total": {"chunk", "over the total"},
		} {
			src := h.pad + "/" + name
			_, line, ok := strings.Cut(list, "\n- "+src+": ")
			line, _, _ = strings.Cut(line, "\n")
			if !ok || !strings.Contains(line, why[0]) || !strings.Contains(line, why[1]) {
				t.Errorf("%s is not listed as not kept with %q:\n%s", name, why, list)
			}
			if !strings.Contains(text, src) || strings.Contains(text, h.kept(sessionA, name)) {
				t.Errorf("the text does not name %s where it is:\n%s", name, text)
			}
			if _, err := os.Lstat(h.kept(sessionA, name)); err == nil {
				t.Errorf("%s left a copy", name)
			}
		}
	})
}

// A draft whose name is another draft's with .tmp after it is kept too:
// no copy is written through a name a draft can have.
func TestHandoffTempName(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, nil)
	names := []string{"a.md", "a.md.tmp"}
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(h.pad, name), []byte(name+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	h.answer(t, "~~~handoff\nDrafts: "+h.pad+"/a.md "+h.pad+"/a.md.tmp\n~~~")
	h.say(t, "turn")
	h.waitMoved(t)
	for _, name := range names {
		if b, err := os.ReadFile(h.kept(sessionA, name)); err != nil || string(b) != name+"\n" {
			t.Errorf("kept %s = %q, %v; want %q", name, b, err, name+"\n")
		}
	}
}

// A session whose scratchpad has no session id in its path (Claude Code
// 2.1.335 gives some sessions <base>/s/<number>/scratchpad) keeps its
// drafts.
func TestHandoffShortScratchpad(t *testing.T) {
	t.Parallel()
	const short = "tmp/claude-1000/s/123456789012/scratchpad"
	h := newHandoff(t, nil, "STUB_PAD=$STUB_DIR/"+short)
	pad := filepath.Join(h.dir, short)
	if err := os.MkdirAll(pad, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pad, "fit.sh"), []byte("the fit\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.answer(t, "~~~handoff\nDrafts: "+pad+"/fit.sh → ~/x/fit.sh\n~~~")
	h.say(t, "turn")
	cs := h.contexts(t, h.waitMoved(t))
	if len(cs) == 0 {
		t.Fatal("the new session has no context")
	}
	if !strings.Contains(cs[0], "Drafts: "+h.kept(sessionA, "fit.sh")+" → ") || strings.Contains(cs[0], "## Not kept") {
		t.Errorf("the draft is not named as kept:\n%s", cs[0])
	}
	if b, err := os.ReadFile(h.kept(sessionA, "fit.sh")); err != nil || string(b) != "the fit\n" {
		t.Errorf("kept fit.sh = %q, %v; want the draft", b, err)
	}
}

// What a handoff copies from the scratchpad ends at 8 MiB.
func TestHandoffCopyLimit(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, nil)
	var paths []string
	for i := range 9 {
		p := filepath.Join(h.pad, fmt.Sprintf("chunk%d", i))
		if err := os.WriteFile(p, []byte(strings.Repeat("x", 1<<20)), 0o600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
	}
	h.answer(t, "~~~handoff\n"+strings.Join(paths, "\n")+"\n~~~")
	h.say(t, "turn")
	h.waitMoved(t)
	copied, err := filepath.Glob(h.kept(sessionA, "chunk*"))
	if err != nil || len(copied) != 8 {
		t.Errorf("copied %q, %v; want 8 files", copied, err)
	}
}

// Undo that the agent does not take can be tried again.
func TestHandoffUndoAgain(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, nil)
	h.answer(t, goodBlock)
	h.say(t, "turn")
	session := h.waitMoved(t)
	h.write(t, "sw.ignore", "")
	undo := func() {
		t.Helper()
		if _, stderr, code := h.tmuxAgent(t, "handoff", "undo", h.pane); code != 0 {
			t.Fatalf("handoff undo: exit %d, %s", code, stderr)
		}
	}
	undo()
	h.waitLine(t, "/resume "+sessionA)
	h.wantOpt(t, "@agent_session", session)
	h.remove(t, "sw.ignore")
	undo()
	tmuxtest.WaitFor(t, 10*time.Second, "session A", func() bool { return h.opt(t, "@agent_session") == sessionA })
}

// Undo is for the session the move made, not for one the user went to
// after it.
func TestHandoffUndoElsewhere(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, nil)
	h.answer(t, goodBlock)
	h.say(t, "turn")
	h.waitMoved(t)
	h.say(t, "/clear")
	h.wantOpt(t, "@agent_session", sessionB)
	if _, stderr, code := h.tmuxAgent(t, "handoff", "undo", h.pane); code == 0 || !strings.Contains(stderr, "no handoff to undo") {
		t.Errorf("undo from another session: exit %d, %s; want an error", code, stderr)
	}
}

// An undo takes along what did not reach the new session.
func TestHandoffUndoHeld(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, nil)
	h.answer(t, goodBlock)
	h.turn(t, "comes "+notice, "stop")
	h.write(t, "tell.drop", "")
	h.say(t, "turn")
	session := h.waitMoved(t)
	tmuxtest.WaitFor(t, 10*time.Second, "the note given", func() bool {
		b, err := os.ReadFile(h.kept(session, "delivering.json"))
		var given struct{ At int64 }
		if err != nil || json.Unmarshal(b, &given) != nil {
			return false
		}
		// The end of the turn that got it, not the flag the move kept.
		at, err := strconv.ParseInt(h.opt(t, "@attention_at_ms"), 10, 64)
		return err == nil && at > given.At && h.opt(t, "@attention") == "done"
	})
	h.remove(t, "tell.drop")
	tmuxtest.WaitFor(t, 10*time.Second, "undo", func() bool { // once the turn is over
		_, _, code := h.tmuxAgent(t, "handoff", "undo", h.pane)
		return code == 0
	})
	h.waitDelivered(t, sessionA, notice)
}

// A handoff too long for a hook's context is given as a file to read.
func TestHandoffLong(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, nil)
	long := strings.Repeat("Goal: proj-a, at length.\n", 500)
	h.answer(t, "~~~handoff\n"+long+"~~~")
	h.say(t, "turn")
	session := h.waitMoved(t)
	file := h.kept(sessionA, "handoff.md")
	h.wantHandoff(t, session, "It is too long to show here. Read all of "+file+" before anything else.")
	if b, err := os.ReadFile(file); err != nil || !strings.Contains(string(b), long) {
		t.Errorf("handoff.md does not hold the block: %v", err)
	}
}

// From the moment the handoff prompt is typed to the new session's start,
// every prompt is held, whoever wrote it and however it came: the old
// session sees none, with no turn and no flag. The new one gets all of
// them in order, with one prompt typed in.
func TestHandoffHolds(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, h *handoffEnv)
		do    func(t *testing.T, h *handoffEnv) // while the session is prepared
		want  []string                          // who from, and what
	}{
		{
			name:  "in the handoff turn",
			setup: func(t *testing.T, h *handoffEnv) { t.Helper(); h.turn(t, "comes "+notice, "comes "+idle, "stop") },
			want:  []string{byItself, notice, byItself, idle},
		},
		{
			name: "after it",
			do: func(t *testing.T, h *handoffEnv) {
				t.Helper()
				h.say(t, "comes "+peer)
				h.say(t, "comes check the build")
				h.say(t, "wait, one more thing")
			},
			want: []string{byItself, peer, "a scheduled job", "check the build", "the user", "wait, one more thing"},
		},
		{
			name:  "while the switch is typed",
			setup: func(t *testing.T, h *handoffEnv) { t.Helper(); h.write(t, "sw.late", notice) },
			want:  []string{byItself, notice},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newHandoff(t, nil)
			h.answer(t, goodBlock)
			h.write(t, "jobs."+sessionA, `[{"id":"job1","schedule":"0 0 1 1 *","recurring":true,"prompt":"check the build"}]`)
			h.write(t, "prep.hold", "")
			if tc.setup != nil {
				tc.setup(t, h)
			}
			h.say(t, "turn")
			h.file(t, "prep.runs")
			if tc.do != nil {
				tc.do(t, h)
				h.wantFlag(t, "done", "turn ended")
			}
			h.remove(t, "prep.hold")
			session := h.waitMoved(t)
			var texts []string
			for i := 1; i < len(tc.want); i += 2 {
				texts = append(texts, tc.want[i])
			}
			h.waitDelivered(t, session, texts...)
			h.wantNote(t, session, tc.want...)
			if got, want := h.prompts(t, sessionA), []string{"turn", "/handoff auto"}; !slices.Equal(got, want) {
				t.Errorf("the old session took %q, want %q", got, want)
			}
			if got, want := h.prompts(t, session), []string{wakeMoved}; !slices.Equal(got, want) {
				t.Errorf("the new session took %q, want %q", got, want)
			}
			h.wantOpt(t, "@agent_session", session)
		})
	}
}

// A held prompt that the agent left in its input box is cleared from it; a
// draft is the user's, and the switch waits for it.
func TestHandoffInputBox(t *testing.T) {
	t.Parallel()
	prepared := func(t *testing.T) *handoffEnv {
		t.Helper()
		h := newHandoff(t, nil)
		h.answer(t, goodBlock)
		h.write(t, "prep.hold", "")
		h.say(t, "turn")
		h.file(t, "prep.runs")
		return h
	}
	t.Run("a held prompt", func(t *testing.T) {
		t.Parallel()
		h := prepared(t)
		h.say(t, "one more thing")
		h.remove(t, "prep.hold")
		h.waitMoved(t)
		if got := h.file(t, "agent.cleared"); got != "clear" {
			t.Errorf("the box was cleared: %q, want once", got)
		}
	})
	t.Run("not while the agent's hooks run", func(t *testing.T) {
		t.Parallel()
		h := newHandoff(t, nil)
		h.answer(t, goodBlock)
		h.write(t, "prep.hold", "")
		h.write(t, "hooks", "")
		h.turn(t, "types one more thing", "stop hooks")
		h.typeLine(t, "turn")
		h.file(t, "prep.runs")
		h.waitHeld(t, "one more thing")
		h.remove(t, "prep.hold")
		tmuxtest.WaitFor(t, 10*time.Second, "the new session", func() bool {
			id, _ := h.moveRecord(t)["new"].(string)
			return id != "" && h.transcript(id) != ""
		})
		time.Sleep(300 * time.Millisecond) // the switch would come now
		h.waitStep(t, "preparing")
		if _, err := os.Stat(filepath.Join(h.dir, "agent.cleared")); err == nil {
			t.Errorf("a key in the box while the agent's hooks run")
		}
		h.remove(t, "hooks")
		h.waitMoved(t)
	})
	t.Run("a draft", func(t *testing.T) {
		t.Parallel()
		h := prepared(t)
		h.say(t, "comes "+notice)
		h.say(t, "draft not sent yet")
		h.remove(t, "prep.hold")
		h.waitLog(t, "the switch waits")
		h.waitLog(t, "stopped: not done in", func() { h.setRecord(t, "deadline", 1000); h.look(t) })
		if _, err := os.Stat(filepath.Join(h.dir, "agent.cleared")); err == nil {
			t.Errorf("the user's draft was cleared")
		}
		h.wantSessions(t, 1)
		h.waitHeld(t, notice) // the draft is in the way of the wake too
	})
	t.Run("a prompt while a mode is on", func(t *testing.T) {
		t.Parallel()
		h := prepared(t)
		h.MustTmux(t, "copy-mode", "-t", h.pane)
		h.remove(t, "prep.hold")
		h.waitLog(t, "stopped: not done in", func() { h.setRecord(t, "deadline", 1000); h.look(t) })
		h.MustTmux(t, "send-keys", "-t", h.pane, "-X", "cancel")
		if got := h.lines(); !slices.Equal(got, []string{"turn", "/handoff auto"}) {
			t.Errorf("typed %q in copy mode", got)
		}
	})
}

// A start hook that fails at the switch leaves the pane to the watcher,
// which the process's file tells.
func TestHandoffNoHookNoHook(t *testing.T) {
	t.Parallel()
	handoffNoHook(t, "sw.nohook")
}

func TestHandoffNoHookNoStart(t *testing.T) {
	t.Parallel()
	handoffNoHook(t, "sw.nostart")
}

func handoffNoHook(t *testing.T, mode string) {
	t.Helper()
	h := newHandoff(t, nil)
	h.answer(t, goodBlock)
	h.write(t, mode, "")
	h.turn(t, "comes "+notice, "stop")
	h.say(t, "turn")
	session := h.waitMoved(t)
	h.waitDelivered(t, session, notice)
	h.wantOpt(t, "@agent_role", "proj-role")
	h.wantHandoff(t, session, "Goal: proj-a.")
}

// So does a watcher of an agent the launcher did not start, and the pane's
// role stays.
func TestHandoffNoLauncher(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.MustTmux(t, "set-option", "-g", "@agent_handoff", "move")
	e.MustTmux(t, "set-option", "-g", "@agent_handoff_lead", fireSoon)
	h := &handoffEnv{env: e}
	h.answer(t, goodBlock)
	h.write(t, "sw.nostart", "")
	h.typeLine(t, `mkdir -p "$HOME/proj-a" && cd "$HOME/proj-a" && STUB_MODE=named STUB_SESSION=`+sessionA+` claude --agent proj-role`)
	h.waitExists(t, "agent.drawn")
	h.say(t, "turn")
	h.waitMoved(t)
	h.wantOpt(t, "@agent_role", "proj-role")
}

// A switch the agent did not take raises the alarm once its time is over;
// what was held goes to the old session. A switch that comes later is a
// move all the same.
func TestHandoffLostSwitch(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, nil)
	h.answer(t, goodBlock)
	h.write(t, "sw.ignore", "")
	h.say(t, "turn")
	h.waitStep(t, "switching")
	h.waitLine(t, "/resume "+h.moveRecord(t)["new"].(string))
	h.setRecord(t, "deadline", 1000)
	h.look(t)
	h.waitLabel(t, "↻ stopped: the switch did not happen")
	h.wantFlag(t, "needs-you", "handoff: the switch did not happen")
	h.wantOpt(t, "@agent_session", sessionA)
	lines := h.lines()
	h.remove(t, "sw.ignore")
	h.say(t, lines[len(lines)-1])
	h.waitMoved(t)
	h.waitLabel(t, "↻ moved")
}

// The switch waits behind what the agent does, and what comes meanwhile is
// held.
func TestHandoffSlowSwitch(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, nil)
	h.answer(t, goodBlock)
	h.write(t, "sw.hold", "")
	h.say(t, "turn")
	h.waitStep(t, "switching")
	out := h.hook(t, "UserPromptSubmit", "prompt", notice, "prompt_id", "p9")
	if !strings.Contains(out, `"decision":"block"`) {
		t.Errorf("a prompt behind the switch: %q, want it held", out)
	}
	h.remove(t, "sw.hold")
	h.waitDelivered(t, h.waitMoved(t), notice)
}

// Held prompts that did not reach the agent wait again, and the pane needs
// its user; the next prompt brings them.
func TestHandoffNotDelivered(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, nil)
	h.answer(t, goodBlock)
	h.turn(t, "comes "+notice, "stop")
	h.write(t, "tell.drop", "")
	h.say(t, "turn")
	session := h.waitMoved(t)
	h.waitLine(t, wakeMoved)
	path := h.kept(session, "delivering.json")
	var d map[string]any
	tmuxtest.WaitFor(t, 10*time.Second, "the note given", func() bool {
		b, err := os.ReadFile(path)
		return err == nil && json.Unmarshal(b, &d) == nil
	})
	d["at"] = 1000
	b, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	h.look(t)
	tmuxtest.WaitFor(t, 10*time.Second, "held again", func() bool { return slices.Equal(h.heldPrompts(session, "held.jsonl"), []string{notice}) })
	h.remove(t, "tell.drop")
	h.say(t, "hello")
	h.waitDelivered(t, session, notice)
	h.wantNote(t, session, byItself, notice)
}

// A note too long for a hook is a file to read.
func TestHandoffLongNote(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, nil)
	h.answer(t, goodBlock)
	long := "<task-notification>" + strings.Repeat("x", 12_000) + "</task-notification>"
	h.turn(t, "comes "+long, "stop")
	h.say(t, "turn")
	session := h.waitMoved(t)
	h.waitDelivered(t, session, long)
	cs := h.contexts(t, session)
	file := h.kept(session, "missed.md")
	if note := cs[len(cs)-1]; !strings.HasSuffix(note, "Read all of "+file+" before anything else.") {
		t.Errorf("note = %q, want a pointer to %s", note, file)
	}
	if b, err := os.ReadFile(file); err != nil || !strings.Contains(string(b), long) {
		t.Errorf("missed.md does not hold the message: %v", err)
	}
}

// While a pane moves, it takes no rename, and a prompt from another agent
// is held until the move is over.
func TestHandoffRefuses(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, nil)
	h.answer(t, goodBlock)
	h.write(t, "prep.hold", "")
	h.say(t, "turn")
	h.file(t, "prep.runs")
	other := h.MustTmux(t, "split-window", "-d", "-P", "-F", "#{pane_id}", "-t", h.pane)
	_, stderr, code := h.tmuxAgentIn(t, other, "", "send", h.pane, "hello")
	if code != 0 || !strings.Contains(stderr, "held") {
		t.Errorf("send: exit %d, %q; want 0, held", code, stderr)
	}
	h.rename(t, "proj-b")
	tmuxtest.WaitFor(t, 10*time.Second, "the pane's new name", func() bool { return h.opt(t, "@agent_name") == "proj-b" })
	h.say(t, "comes "+notice) // the watcher looks at what it writes
	h.waitHeld(t, notice)
	h.remove(t, "prep.hold")
	session := h.waitMoved(t)
	h.waitLine(t, "/rename proj-b")
	h.waitLine(t, "hello")
	if lines := h.lines(); slices.Index(lines, "/rename proj-b") < slices.Index(lines, "/resume "+session) ||
		slices.Index(lines, "hello") < slices.Index(lines, "/resume "+session) {
		t.Errorf("typed %q, want the rename and the held prompt after the switch", lines)
	}
}

// The agents a pane's agent owns follow it to the new session: their
// records name it, so that a restart finds their owner.
func TestHandoffOwner(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, nil)
	h.answer(t, goodBlock)
	owned := h.MustTmux(t, "split-window", "-d", "-P", "-F", "#{pane_id}", "-t", h.pane)
	// A pane whose launcher still runs is one the sweep leaves alone.
	run := h.opt(t, "@agent_run")
	if run == "" {
		t.Fatal("owner pane has no @agent_run")
	}
	for _, o := range [][2]string{{"@agent", "claude"}, {"@agent_session", sessionB}, {"@agent_run", run}, {"@agent_owner", h.pane}} {
		h.MustTmux(t, "set-option", "-p", "-t", owned, o[0], o[1])
	}
	if _, stderr, code := h.tmuxAgent(t, "status"); code != 0 {
		t.Fatalf("status: exit %d, %q", code, stderr)
	}
	h.say(t, "turn")
	session := h.waitMoved(t)
	b, err := os.ReadFile(filepath.Join(h.StateHome, "tmux-agent", "sessions", "claude", sessionB+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var rec struct{ Owner string }
	if err := json.Unmarshal(b, &rec); err != nil || rec.Owner != session {
		t.Errorf("owner in the owned agent's record = %q, %v; want %s", rec.Owner, err, session)
	}
}

// A move that nobody follows any more holds nothing back, and a sweep ends
// it: with the alarm when its switch was typed.
func TestHandoffNobodyFollows(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, step, label, flag string
		gone                    bool
	}{
		{name: "the switch typed", step: "switching", label: "↻ stopped: the switch was not seen", flag: "needs-you"},
		{name: "before that", step: "typed", label: "↻ stopped: not done in time"},
		{name: "its agent gone", step: "typed", gone: true, label: "↻ stopped: the agent ended"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newHandoff(t, map[string]string{"@agent_handoff_lead": "1m"})
			h.keys(t, "C-d")
			tmuxtest.WaitFor(t, 10*time.Second, "the run's end", func() bool { return h.opt(t, "@agent_run") == "" })
			pid, err := strconv.Atoi(h.Display(t, h.pane, "#{pane_pid}"))
			if err != nil {
				t.Fatal(err)
			}
			stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
			if err != nil {
				t.Fatal(err)
			}
			f := strings.Fields(string(stat[bytes.LastIndexByte(stat, ')')+1:]))
			start := f[19]
			if tc.gone {
				start = "1"
			}
			h.setRecord(t, "version", 1, "step", tc.step, "deadline", 1000, "pane", h.pane, "pid", pid, "start", start, "old", sessionA)
			h.MustTmux(t, "set-option", "-p", "-t", h.pane, "@agent_move", h.kept(sessionA, "move.json"))
			h.tmuxAgent(t, "sweep")
			if got := h.label(t); got != tc.label {
				t.Errorf("label = %q, want %q", got, tc.label)
			}
			if got := h.opt(t, "@attention"); got != tc.flag {
				t.Errorf("flag = %q, want %q", got, tc.flag)
			}
		})
	}
	t.Run("a prompt goes through", func(t *testing.T) {
		t.Parallel()
		h := newHandoff(t, map[string]string{"@agent_handoff_lead": "1m"})
		h.setRecord(t, "version", 1, "step", "typed", "deadline", time.Now().Add(time.Hour).UnixMilli(), "pane", h.pane, "pid", 1, "start", "0", "old", sessionA)
		h.MustTmux(t, "set-option", "-p", "-t", h.pane, "@agent_move", h.kept(sessionA, "move.json"))
		if out := h.hook(t, "UserPromptSubmit", "prompt", "hello", "prompt_id", "p9"); out != "" {
			t.Errorf("the hook said %q, want nothing", out)
		}
	})
}

// An agent that ends in the middle of a move leaves none behind. What was
// held comes to its session when that is resumed.
func TestHandoffAgentEnds(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, nil)
	h.answer(t, goodBlock)
	h.write(t, "prep.hold", "")
	h.say(t, "turn")
	h.file(t, "prep.runs")
	h.say(t, "comes "+notice)
	h.keys(t, "C-d")
	tmuxtest.WaitFor(t, 10*time.Second, "the run's end", func() bool { return h.opt(t, "@agent_run") == "" })
	h.wantOpt(t, "@agent_move", "")
	if got, want := h.label(t), "↻ stopped: the agent ended; its session gets 1 held when resumed"; got != want {
		t.Errorf("label = %q, want %q", got, want)
	}
	h.wantSessions(t, 1)
	for _, f := range []string{"prep.hold", "agent.pid", "agent.fifo", "agent.drawn"} {
		h.remove(t, f)
	}
	h.launchAgent(t)
	h.waitDelivered(t, sessionA, notice)
	h.wantNote(t, sessionA, byItself, notice)
	if got := h.label(t); got != "" {
		t.Errorf("label = %q after a new run, want none", got)
	}
}

// After a move, the agent's end leaves nothing of it.
func TestHandoffEndAfterMove(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, nil)
	h.answer(t, goodBlock)
	h.say(t, "turn")
	h.waitMoved(t)
	h.keys(t, "C-d")
	tmuxtest.WaitFor(t, 10*time.Second, "the run's end", func() bool { return h.opt(t, "@agent_run") == "" })
	for _, o := range []string{"@agent_move", "@agent_moved", "@agent_handoff_armed"} {
		h.wantOpt(t, o, "")
	}
	if got := h.label(t); got != "" {
		t.Errorf("label = %q, want none", got)
	}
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

// waitLog waits for the log to say want; first, if any, runs before.
func (h *handoffEnv) waitLog(t *testing.T, want string, first ...func()) {
	t.Helper()
	for _, f := range first {
		f()
	}
	tmuxtest.WaitFor(t, 10*time.Second, "the log to say "+want, func() bool { return strings.Contains(h.log(), want) })
}

// A move that cannot start leaves the session as it is: nothing is typed,
// the log says why, and no label shows. Off (by default, or for the pane)
// nothing arms at all.
func TestHandoffSkips(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		stubEnv []string
		turn    string
		setup   func(t *testing.T, h *handoffEnv)
		why     string // "" for a pane that never arms
	}{
		{name: "off for the server", setup: func(t *testing.T, h *handoffEnv) {
			t.Helper()
			h.MustTmux(t, "set-option", "-g", "@agent_handoff", "off")
		}},
		{name: "off for the pane", setup: func(t *testing.T, h *handoffEnv) {
			t.Helper()
			h.MustTmux(t, "set-option", "-p", "-t", h.pane, "@agent_handoff", "off")
		}},
		{name: "a 5 minute cache", stubEnv: []string{"STUB_TTL=5m"}, why: "the cache lasts 5 minutes"},
		{name: "a cold cache", stubEnv: []string{"STUB_CALL_AT=2000-01-01T00:00:00.000Z"}, why: "the cache is cold already"},
		{name: "a draft", turn: "turn-draft", why: "the agent is not idle at an empty input box"},
		{name: "a small context", stubEnv: []string{"STUB_TOKENS=1000"}, why: "context 1010 under 120000 tokens"},
		{name: "a background shell", stubEnv: []string{"STUB_IDLE=shell"}, why: "a background shell runs"},
		{name: "in a mode", why: "the pane is in a mode", setup: func(t *testing.T, h *handoffEnv) {
			t.Helper()
			h.MustTmux(t, "set-option", "-g", "@agent_handoff_lead", "1m")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newHandoff(t, nil, tc.stubEnv...)
			h.answer(t, goodBlock)
			if tc.setup != nil {
				tc.setup(t, h)
			}
			turn := cmp.Or(tc.turn, "turn")
			h.say(t, turn)
			if tc.name == "in a mode" {
				h.MustTmux(t, "copy-mode", "-t", h.pane)
			}
			if tc.why == "" {
				h.wantOpt(t, "@agent_handoff_armed", "")
			} else {
				h.MustTmux(t, "set-option", "-g", "@agent_handoff_lead", fireSoon)
				h.look(t)
				h.waitLog(t, "handoff "+h.pane+": skipped: "+tc.why)
			}
			if got := h.lines(); len(got) == 0 || slices.Contains(got, "/handoff auto") {
				t.Errorf("typed %q, want no handoff prompt", got)
			}
			if got := h.label(t); got != "" {
				t.Errorf("label = %q, want none", got)
			}
			h.wantOpt(t, "@agent_handoff_armed", "")
			h.wantOpt(t, "@agent_move", "")
		})
	}
	// What another event of the agent tells, right at the time.
	for _, tc := range []struct{ name, event, why string }{
		{name: "it works", event: "working", why: "the agent is working"},
		{name: "it waits", event: "needs-you", why: "the agent is needs-you"},
		{name: "subagents", event: "subagents", why: "subagents run"},
		{name: "nested runs", event: "nested", why: "nested runs run"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newHandoff(t, map[string]string{"@agent_handoff_lead": "1m"})
			h.say(t, "turn")
			h.wantOpt(t, "@agent_handoff_armed", "1")
			switch tc.event {
			case "subagents":
				h.MustTmux(t, "set-option", "-p", "-t", h.pane, "@agent_subagents", "agent1")
			case "nested":
				h.MustTmux(t, "set-option", "-p", "-t", h.pane, "@agent_held", "nested")
			default:
				// The agent's own state too: a needs-you of a notice (an
				// orphan's) leaves the agent idle.
				h.MustTmux(t, "set-option", "-p", "-t", h.pane, "@attention", tc.event, ";",
					"set-option", "-p", "-t", h.pane, "@agent_state", tc.event, ";",
					"set-option", "-p", "-t", h.pane, "@attention_at", strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10), ";",
					"set-option", "-p", "-t", h.pane, "@attention_at_ms", strconv.FormatInt(time.Now().Add(time.Hour).UnixMilli(), 10))
			}
			h.MustTmux(t, "set-option", "-g", "@agent_handoff_lead", fireSoon)
			h.look(t)
			h.waitLog(t, "handoff "+h.pane+": skipped: "+tc.why)
		})
	}
}

type transcriptRow struct {
	at            time.Time
	kind, message string
}

// appendRows writes rows at the end of session A's transcript in one write:
// a watcher's look between two writes sees only the first rows.
func (h *handoffEnv) appendRows(t *testing.T, rows ...transcriptRow) {
	t.Helper()
	var b []byte
	for _, r := range rows {
		b = fmt.Appendf(b, `{"type":%q,"sessionId":%q,"timestamp":%q,"message":%s}`+"\n", r.kind, sessionA, r.at.UTC().Format("2006-01-02T15:04:05.000Z"), r.message)
	}
	f, err := os.OpenFile(h.transcript(sessionA), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.Write(b)
	if err := errors.Join(err, f.Close()); err != nil {
		t.Fatal(err)
	}
}

// looked waits until a look of the pane's watcher is over: the name it
// types is of one look, the next name of a later one.
func (h *handoffEnv) looked(t *testing.T, name string) {
	t.Helper()
	for _, n := range []string{name, name + "-2"} {
		h.rename(t, n)
		h.waitLine(t, "/rename "+n)
	}
}

// Claude Code ends a turn before it writes the turn's last model call: until
// then the last call in the transcript is an earlier one, which does not
// tell when the cache goes cold.
func TestHandoffLateCall(t *testing.T) {
	t.Parallel()
	const (
		call = `{"model":"claude-opus-5-5","id":"m%d","usage":{"input_tokens":200000,"cache_creation":{"ephemeral_1h_input_tokens":10}},"content":[]}`
		lead = 10 * time.Minute
	)
	result := `{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]}`
	for _, tc := range []struct {
		name, line string
		age        time.Duration // of the call before
		tool       bool          // it is the turn's own, and a tool ran since
	}{
		{name: "cold", line: "turn-late", age: 2 * time.Hour},
		{name: "warm", line: "turn-late", age: 55 * time.Minute},
		{name: "tool", line: "turn-late", age: 2 * time.Hour, tool: true},
		{name: "bash", line: "! echo hello", age: 2 * time.Hour},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newHandoff(t, map[string]string{"@agent_handoff_lead": lead.String()})
			before := time.Now().Add(-tc.age)
			if !tc.tool {
				h.appendRows(t, transcriptRow{before, "assistant", fmt.Sprintf(call, 1)})
			}
			h.say(t, tc.line)
			if tc.tool {
				h.appendRows(t,
					transcriptRow{before, "assistant", fmt.Sprintf(call, 1)},
					transcriptRow{before.Add(time.Minute), "user", result})
			}
			h.looked(t, "proj-a-win")
			h.wantOpt(t, "@agent_handoff_armed", "1")
			at := time.Now()
			h.appendRows(t, transcriptRow{at, "assistant", fmt.Sprintf(call, 2)})
			want := strconv.FormatInt(at.Add(time.Hour-lead).Unix(), 10)
			tmuxtest.WaitFor(t, 5*time.Second, "@agent_handoff_at "+want, func() bool { return h.opt(t, "@agent_handoff_at") == want })
			if strings.Contains(h.log(), "skipped") {
				t.Errorf("the log says skipped:\n%s", h.log())
			}
			if slices.Contains(h.lines(), "/handoff auto") {
				t.Errorf("typed %q, want no handoff prompt", h.lines())
			}
		})
	}
}

// Messages that wait for a session, left by a move before, are handed on
// first; the turn that gets them arms no move.
func TestHandoffHeldFirst(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, map[string]string{"@agent_handoff_lead": "1m"})
	h.answer(t, goodBlock)
	h.say(t, "turn")
	if err := os.MkdirAll(h.kept(sessionA, ""), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(h.kept(sessionA, "held.jsonl"), []byte(`{"at":1,"from":"the user","prompt":"x"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.MustTmux(t, "set-option", "-g", "@agent_handoff_lead", fireSoon)
	h.look(t)
	h.waitDelivered(t, sessionA, "x")
	h.look(t)
	if got, want := h.lines(), []string{"turn", wakeStopped}; !slices.Equal(got, want) {
		t.Errorf("typed %q, want %q", got, want)
	}
	h.wantOpt(t, "@agent_handoff_armed", "")
}

// A prompt the agent takes disarms the pane.
func TestHandoffDisarm(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, map[string]string{"@agent_handoff_lead": "1m"})
	h.say(t, "turn")
	tmuxtest.WaitFor(t, 10*time.Second, "@agent_handoff_at", func() bool { return h.opt(t, "@agent_handoff_at") != "" })
	h.hook(t, "UserPromptSubmit", "prompt", "go on", "prompt_id", "p8", "agent_id", "sub1")
	h.wantOpt(t, "@agent_handoff_armed", "1") // a subagent's
	h.hook(t, "UserPromptSubmit", "prompt", "go on", "prompt_id", "p9")
	h.wantOpt(t, "@agent_handoff_armed", "")
	h.wantOpt(t, "@agent_handoff_at", "")
}

// A session's scheduled jobs go with it, under their ids, whole, and the
// new session is told of them; undo takes them back as they are by then.
func TestHandoffJobs(t *testing.T) {
	t.Parallel()
	far := time.Now().AddDate(0, 2, 0)
	once := fmt.Sprintf("%d %d %d %d *", far.Minute(), far.Hour(), far.Day(), far.Month())
	long := strings.Repeat("y", 1500)
	jobs := func(list ...string) string { return "[" + strings.Join(list, ",") + "]" }
	every := `{"id":"job1","schedule":"0 9 * * *","recurring":true,"prompt":"check the build"}`
	one := `{"id":"job2","schedule":"` + once + `","recurring":false,"prompt":"` + long[:1000] + ` … [+500 chars]"}`
	made := `{"type":"assistant","uuid":"c1","sessionId":"` + sessionA + `","message":{"content":[{"type":"tool_use","id":"t1","name":"CronCreate","input":{"cron":"` + once + `","prompt":"` + long + `"}}]}}` + "\n" +
		`{"type":"user","uuid":"c2","sessionId":"` + sessionA + `","timestamp":"2026-01-01T10:00:00Z","toolUseResult":{"id":"job2","recurring":false,"nextFireAt":1795968134069.797},"message":{"content":[{"type":"tool_result","tool_use_id":"t1"}]}}` + "\n"
	setup := func(t *testing.T, transcript, list string) *handoffEnv {
		t.Helper()
		h := newHandoff(t, nil)
		h.answer(t, goodBlock)
		f, err := os.OpenFile(h.transcript(sessionA), os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString(transcript); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		h.write(t, "jobs."+sessionA, list)
		return h
	}
	carried := func(t *testing.T, h *handoffEnv, session string) (row, bool) {
		t.Helper()
		var last row
		for _, r := range h.rows(t, session) {
			if r.Attachment.Type == "session_cron_carry" {
				last = r
			}
		}
		return last, last.Type != ""
	}
	t.Run("there and back", func(t *testing.T) {
		t.Parallel()
		h := setup(t, made, jobs(every, one))
		h.say(t, "turn")
		session := h.waitMoved(t)
		c, ok := carried(t, h, session)
		if !ok || len(c.Attachment.Tasks) != 2 {
			t.Fatalf("carried %+v", c.Attachment)
		}
		if got := c.Attachment.Tasks[0]; got["id"] != "job1" || got["cron"] != "0 9 * * *" || got["recurring"] != true || got["maxAgeMs"] != float64(30*24*time.Hour/time.Millisecond) {
			t.Errorf("job1 = %v", got)
		}
		if got := c.Attachment.Tasks[1]; got["prompt"] != long || got["createdAt"] != float64(time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC).UnixMilli()) {
			t.Errorf("job2 = %v", got)
		}
		h.hook(t, "Stop", "prompt_id", "p9") // one that does not tell the jobs
		if got := h.opt(t, "@attention"); got == "needs-you" {
			t.Errorf("the pane needs its user: %s", h.opt(t, "@attention_reason"))
		}
		if ctx := h.contexts(t, session)[0]; !strings.Contains(ctx, "- job1, `0 9 * * *`, again and again: check the build") || !strings.Contains(ctx, "- job2, `"+once+"`, once: ") {
			t.Errorf("the new session is not told of its jobs:\n%s", ctx)
		}
		// In the new session job2 is deleted and job3 is made.
		h.MustTmux(t, "set-option", "-g", "@agent_handoff_lead", "1m")
		h.say(t, "turn")
		if got := h.opt(t, "@attention"); got == "needs-you" {
			t.Errorf("the pane needs its user: %s", h.opt(t, "@attention_reason"))
		}
		h.write(t, "jobs."+session, jobs(every, `{"id":"job3","schedule":"5 9 * * *","recurring":true,"prompt":"new"}`))
		h.say(t, "turn")
		if _, stderr, code := h.tmuxAgent(t, "handoff", "undo", h.pane); code != 0 {
			t.Fatalf("handoff undo: exit %d, %s", code, stderr)
		}
		tmuxtest.WaitFor(t, 10*time.Second, "session A", func() bool { return h.opt(t, "@agent_session") == sessionA })
		c, _ = carried(t, h, sessionA)
		ids := []any{}
		for _, task := range c.Attachment.Tasks {
			ids = append(ids, task["id"])
		}
		if !slices.Equal(ids, []any{"job1", "job3"}) || !slices.Equal(c.Attachment.Ended, []string{"job2"}) {
			t.Errorf("carried back %v, ended %v; want job1 and job3, job2 ended", ids, c.Attachment.Ended)
		}
	})
	t.Run("that did not come", func(t *testing.T) {
		t.Parallel()
		h := setup(t, "", jobs(every))
		h.write(t, "sw.nojobs", "")
		h.say(t, "turn")
		h.waitMoved(t)
		h.MustTmux(t, "set-option", "-g", "@agent_handoff_lead", "1m")
		h.say(t, "turn")
		h.waitLabel(t, "↻ stopped: scheduled jobs did not move: job1")
		h.wantFlag(t, "needs-you", "handoff: scheduled jobs did not move: job1")
	})
	t.Run("that cannot move", func(t *testing.T) {
		t.Parallel()
		h := setup(t, "", jobs(one))
		h.say(t, "turn")
		h.waitLog(t, "stopped: a scheduled job cannot move: the prompt of job2 is not whole")
		// Cut to what a label holds.
		h.waitLabel(t, "↻ stopped: a scheduled job cannot move: the prompt of job2 is n…")
		h.wantSessions(t, 1)
	})
	t.Run("about to come", func(t *testing.T) {
		t.Parallel()
		soon := time.Now().Add(time.Minute)
		h := setup(t, "", jobs(fmt.Sprintf(`{"id":"job4","schedule":"%d %d %d %d *","recurring":false,"prompt":"soon"}`, soon.Minute(), soon.Hour(), soon.Day(), soon.Month())))
		h.say(t, "turn")
		h.waitLine(t, "/handoff auto")
		h.waitStep(t, "typed")
		tmuxtest.WaitFor(t, 10*time.Second, "the answer", func() bool { return h.moveRecord(t)["answered"] != nil })
		h.waitLog(t, "stopped: not done in", func() { h.look(t); h.setRecord(t, "deadline", 1000); h.look(t) })
		if _, err := os.Stat(filepath.Join(h.dir, "prep.runs")); err == nil {
			t.Errorf("a session was prepared with a job on its way")
		}
	})
}

// A move that cannot go on leaves the pane in its session: no switch, a
// label that says why, the log, and no session prepared left behind. What
// was held goes to that session with one prompt, whose turn arms nothing.
func TestHandoffStops(t *testing.T) {
	t.Parallel()
	const unprepared = "the new session could not be prepared"
	const without = "the new session does not hold the handoff"
	const past = "a message got past the hold"
	for _, tc := range []handoffStop{
		{name: "no block", text: "No block here.", why: "the answer has no handoff block"},
		{name: "two blocks", text: goodBlock + "\n" + goodBlock, why: "the answer has 2 handoff blocks"},
		{name: "an empty block", text: "~~~handoff\n\n~~~", why: "the handoff block is empty"},
		{name: "Edit", turn: []string{"tool Bash", "tool Edit", "stop"}, why: "the handoff turn called Edit"},
		{name: "Write", turn: []string{"tool Write", "stop"}, why: "the handoff turn called Write"},
		{name: "SendMessage", turn: []string{"tool SendMessage", "stop"}, why: "the handoff turn called SendMessage"},
		{name: "Agent", turn: []string{"tool Agent", "stop"}, why: "the handoff turn called Agent"},
		{name: "TaskStop", turn: []string{"tool TaskStop", "stop"}, why: "the handoff turn called TaskStop"},
		{name: "a permission ask", turn: []string{"ask"}, why: "the agent asked: Bash(ls)"},
		{name: "a background shell", turn: []string{"shell"}, why: "a background shell runs"},
		{name: "another turn's end", turn: []string{"stop px"}, why: past},
		{name: "no answer in time", opts: map[string]string{"@agent_handoff_timeout": "2s"}, turn: []string{"wait gate", "stop"}, files: []string{"gate"}, why: "not done in 2s"},
		{name: "the run fails", files: []string{"prep.fail"}, why: unprepared},
		{name: "no session made", files: []string{"prep.none"}, why: without},
		{name: "the handoff is cut", files: []string{"prep.cut"}, why: without},
		{name: "another project", stubEnv: []string{"STUB_PROJECT=/elsewhere"}, why: "the session's project folder is not known"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			handoffStops(t, tc)
		})
	}
	t.Run("turned off", func(t *testing.T) {
		t.Parallel()
		h := newHandoff(t, nil)
		h.answer(t, goodBlock)
		h.write(t, "prep.hold", "")
		h.say(t, "turn")
		h.file(t, "prep.runs")
		if out := h.hook(t, "UserPromptSubmit", "prompt", "a subagent's", "agent_id", "sub1"); out != "" {
			t.Errorf("a subagent's prompt: %q, want it let through", out)
		}
		h.MustTmux(t, "set-option", "-p", "-t", h.pane, "@agent_handoff", "off")
		h.look(t)
		h.waitLabel(t, "↻ stopped: auto-handoff was turned off")
		h.remove(t, "prep.hold")
		h.waitDropped(t, 1)
	})
	t.Run("the user goes elsewhere", func(t *testing.T) {
		t.Parallel()
		h := newHandoff(t, nil)
		h.answer(t, goodBlock)
		h.write(t, "prep.hold", "")
		// The handoff turn's box comes after the line said next: a say that
		// took that box for its own returned before /clear ran.
		h.write(t, "draw.late", "")
		h.say(t, "turn")
		h.file(t, "prep.runs")
		h.say(t, "comes "+notice)
		h.say(t, "/clear")
		h.remove(t, "prep.hold")
		h.wantOpt(t, "@agent_session", sessionB)
		h.waitDelivered(t, sessionB, notice)
		h.waitDropped(t, 2)
		h.waitLog(t, "stopped: the session changed")
	})
}

func TestHandoffStopsInterrupt(t *testing.T) {
	t.Parallel()
	handoffStops(t, handoffStop{name: "an interrupt", turn: []string{"esc"}, why: "the handoff turn was cut short"})
}

// handoffStop is a way a move stops: the handoff turn's steps, or the
// options, the stub's environment, files and answer that stop it, and the
// reason it shows.
type handoffStop struct {
	name    string
	opts    map[string]string
	stubEnv []string
	files   []string
	text    string
	turn    []string
	why     string
}

func handoffStops(t *testing.T, tc handoffStop) {
	t.Helper()
	h := newHandoff(t, tc.opts, tc.stubEnv...)
	for _, f := range tc.files {
		h.write(t, f, "")
	}
	h.answer(t, cmp.Or(tc.text, goodBlock))
	h.turn(t, append([]string{"comes " + notice}, stepsOr(tc.turn)...)...)
	h.say(t, "turn")
	h.waitLabel(t, "↻ stopped: "+tc.why)
	h.waitLog(t, "handoff "+h.pane+": stopped: "+tc.why)
	if tc.name == "no answer in time" {
		h.remove(t, "gate")
	}
	if tc.name != "a permission ask" { // the box is a dialog's
		h.waitDelivered(t, sessionA, notice)
		h.wantNote(t, sessionA, byItself, notice)
		if got, want := h.lines(), []string{"turn", "/handoff auto", wakeStopped}; !slices.Equal(got, want) {
			t.Errorf("typed %q, want %q", got, want)
		}
	}
	h.wantOpt(t, "@agent_session", sessionA)
	h.wantOpt(t, "@agent_move", "")
	h.wantOpt(t, "@agent_handoff_armed", "")
	h.wantSessions(t, 1)
}

func stepsOr(steps []string) []string {
	if len(steps) == 0 {
		return []string{"stop"}
	}
	return steps
}

// A move that the end of another turn stops leaves the pane at rest, not
// armed for the next move, also with nothing held to deliver.
func TestHandoffStopRests(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, nil)
	h.answer(t, goodBlock)
	h.turn(t, "stop px")
	h.say(t, "turn")
	h.remove(t, "agent.stopped")
	h.waitLabel(t, "↻ stopped: a message got past the hold")
	h.waitExists(t, "agent.stopped") // the hook of that end ran
	h.wantOpt(t, "@agent_handoff_rest", "1")
	h.wantOpt(t, "@agent_handoff_armed", "")
}

// A message that joined the handoff turn, its hook not run, is in no note:
// the move stops.
func TestHandoffJoined(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, nil)
	h.answer(t, goodBlock)
	h.write(t, "gate", "")
	h.turn(t, "wait gate", "stop")
	h.say(t, "turn")
	h.waitLine(t, "/handoff auto")
	tmuxtest.WaitFor(t, 10*time.Second, "the prompt's hook", func() bool { return h.moveRecord(t)["prompt_id"] != nil })
	f, err := os.OpenFile(h.transcript(sessionA), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintf(f, `{"type":"attachment","timestamp":"%s","attachment":{"type":"queued_command","prompt":"hi"}}`+"\n", time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	h.remove(t, "gate")
	h.waitLabel(t, "↻ stopped: a message got past the hold")
}

// A turn that a Stop hook takes on counts with its last answer, also when
// a session was prepared from the first; a tool that changes something
// stops the move.
func TestHandoffTakenOn(t *testing.T) {
	t.Parallel()
	t.Run("the last answer counts", func(t *testing.T) {
		t.Parallel()
		h := newHandoff(t, nil)
		h.answer(t, goodBlock)
		h.write(t, "agent.answer2", "~~~handoff\nGoal: proj-b.\n~~~")
		h.write(t, "prep.hold", "")
		h.write(t, "gate", "")
		h.turn(t, "stop", "wait gate", "stop")
		h.typeLine(t, "turn")
		h.file(t, "prep.runs")
		h.remove(t, "gate")
		tmuxtest.WaitFor(t, 10*time.Second, "the second answer", func() bool {
			a, _ := h.moveRecord(t)["answer"].(string)
			return strings.Contains(a, "proj-b")
		})
		time.Sleep(300 * time.Millisecond) // a second run beside the first would come now
		if got := h.file(t, "prep.runs"); got != "run" {
			t.Errorf("runs while the first is not over: %q", got)
		}
		h.remove(t, "prep.hold")
		h.wantHandoff(t, h.waitMoved(t), "Goal: proj-b.")
		h.wantSessions(t, 2)
	})
	t.Run("an edit", func(t *testing.T) {
		t.Parallel()
		h := newHandoff(t, nil)
		h.answer(t, goodBlock)
		h.write(t, "agent.answer2", goodBlock)
		h.write(t, "prep.hold", "")
		h.write(t, "gate", "")
		h.turn(t, "stop", "wait gate", "tool Edit", "stop")
		h.typeLine(t, "turn")
		h.file(t, "prep.runs")
		h.remove(t, "agent.drawn")
		h.remove(t, "gate")
		h.waitLabel(t, "↻ stopped: the handoff turn called Edit")
		h.remove(t, "prep.hold")
		h.waitLog(t, "stopped: the handoff turn called Edit")
		h.waitExists(t, "agent.drawn")
		h.wantOpt(t, "@agent_session", sessionA)
		h.wantOpt(t, "@agent_handoff_armed", "") // the turn's end does not arm
	})
}

// What starts while the session is prepared holds the switch.
func TestHandoffSwitchWaits(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, nil)
	h.answer(t, goodBlock)
	h.write(t, "prep.hold", "")
	h.say(t, "turn")
	h.file(t, "prep.runs")
	h.MustTmux(t, "set-option", "-p", "-t", h.pane, "@agent_subagents", "agent1")
	h.remove(t, "prep.hold")
	tmuxtest.WaitFor(t, 10*time.Second, "the new session", func() bool {
		id, _ := h.moveRecord(t)["new"].(string)
		return id != "" && h.transcript(id) != ""
	})
	time.Sleep(300 * time.Millisecond) // the switch would come now
	if got := h.lines(); len(got) != 2 {
		t.Errorf("typed %q while a subagent runs", got)
	}
	h.MustTmux(t, "set-option", "-pu", "-t", h.pane, "@agent_subagents")
	h.look(t)
	h.waitMoved(t)
}

// A held prompt of the user's that they send again from the input box goes
// to the session once.
func TestHandoffSentAgain(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, nil)
	h.answer(t, "no block")
	h.write(t, "gate", "")
	h.turn(t, "wait gate", "stop")
	h.typeLine(t, "turn")
	tmuxtest.WaitFor(t, 10*time.Second, "the prompt's hook", func() bool {
		b, err := os.ReadFile(h.kept(sessionA, "move.json"))
		return err == nil && strings.Contains(string(b), `"prompt_id"`)
	})
	h.hook(t, "UserPromptSubmit", "prompt", "my question", "prompt_id", "p2")
	h.hook(t, "UserPromptSubmit", "prompt", notice, "prompt_id", "p2")
	h.waitHeld(t, "my question", notice)
	h.MustTmux(t, "copy-mode", "-t", h.pane) // the wake waits
	h.remove(t, "gate")
	h.waitLabel(t, "↻ stopped: the answer has no handoff block")
	out := h.hook(t, "UserPromptSubmit", "prompt", "my question", "prompt_id", "p3")
	if strings.Contains(out, "my question") || !strings.Contains(out, "task-notification") {
		t.Errorf("the hook gave %q, want the notice alone", out)
	}
}

// The user's held prompt that the agent left in its input box goes from
// there after a stop too: the session is given it.
func TestHandoffStopClears(t *testing.T) {
	t.Parallel()
	cleared := func(t *testing.T, h *handoffEnv) {
		t.Helper()
		h.waitDelivered(t, sessionA, "my question")
		if got := h.file(t, "agent.cleared"); got != "clear" {
			t.Errorf("the box was cleared: %q, want once", got)
		}
	}
	t.Run("before the wake", func(t *testing.T) {
		t.Parallel()
		h := newHandoff(t, nil)
		h.answer(t, "no block")
		h.turn(t, "types my question", "stop")
		h.typeLine(t, "turn")
		h.waitLabel(t, "↻ stopped: the answer has no handoff block")
		cleared(t, h)
	})
	t.Run("given with another prompt", func(t *testing.T) {
		t.Parallel()
		h := newHandoff(t, nil)
		h.answer(t, "no block")
		h.write(t, "gate", "")
		h.turn(t, "types my question", "wait gate", "comes "+notice, "stop")
		h.MustTmux(t, "set-option", "-g", "@agent_handoff_timeout", "2s")
		h.typeLine(t, "turn")
		h.waitLabel(t, "↻ stopped: not done in 2s")
		h.remove(t, "gate")
		cleared(t, h)
	})
}

// After a stop, a real turn's end arms a fresh move.
func TestHandoffAfterStop(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, nil)
	h.answer(t, goodBlock)
	h.write(t, "prep.fail", "")
	h.say(t, "turn")
	h.waitLabel(t, "↻ stopped: the new session could not be prepared")
	h.remove(t, "prep.fail")
	h.say(t, "turn")
	h.wantHandoff(t, h.waitMoved(t), "Goal: proj-a.")
}

// In a worktree the agent went to, whose project its transcript moved to,
// the session is prepared there.
func TestHandoffWorktree(t *testing.T) {
	t.Parallel()
	wt := filepath.Join(t.TempDir(), "wt1")
	if err := os.Mkdir(wt, 0o700); err != nil {
		t.Fatal(err)
	}
	h := newHandoff(t, nil)
	h.answer(t, goodBlock)
	h.say(t, "worktree "+wt)
	h.waitMoved(t)
	if cwd := h.file(t, "prep.cwd"); cwd != wt {
		t.Errorf("prepared in %s, want %s", cwd, wt)
	}
}

// A session whose agent went to another folder is prepared in its own.
func TestHandoffWentElsewhere(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, nil, "STUB_CWD="+t.TempDir(), `STUB_PROJECT="$HOME/proj-a"`)
	h.answer(t, goodBlock)
	h.say(t, "turn")
	h.waitMoved(t)
	if cwd, want := h.file(t, "prep.cwd"), filepath.Join(h.Home, "proj-a"); cwd != want {
		t.Errorf("prepared in %s, want %s", cwd, want)
	}
}

// A context at or above @agent_handoff_full hands off at the turn's end
// when no focused client shows the pane, not at the idle deadline.
func TestHandoffFull(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, map[string]string{"@agent_handoff_lead": "1m", "@agent_handoff_full": "10", "focus-events": "on"})
	h.tmuxAgent(t, "tmux-init")
	h.answer(t, goodBlock)
	other := h.MustTmux(t, "new-window", "-d", "-t", "proj-a:", "-P", "-F", "#{window_id}")
	h.MustTmux(t, "select-window", "-t", h.pane)
	c := h.Attach(t, "proj-a", 120, 40)
	c.Type(t, "\x1b[I") // the terminal has the focus
	tmuxtest.WaitFor(t, 10*time.Second, "a focused client", func() bool {
		return strings.Contains(h.MustTmux(t, "list-clients", "-F", "#{client_flags}"), "focused")
	})
	h.say(t, "turn")
	tmuxtest.WaitFor(t, 10*time.Second, "@agent_handoff_at", func() bool { return h.opt(t, "@agent_handoff_at") != "" })
	if got := h.lines(); slices.Contains(got, "/handoff auto") {
		t.Fatalf("typed %q while the user looks on", got)
	}
	h.MustTmux(t, "select-window", "-t", other)
	h.waitMoved(t)
}

// An armed pane shows the time left to its handoff.
func TestHandoffArmed(t *testing.T) {
	t.Parallel()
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
}

// A turn that ends with what it asks the user flags needs-you, and the pane
// moves as at a done: the new session has the flag with its time, and the
// handoff turn sends no notification of its own. Looking at the pane answers
// nothing, and a move that stops leaves the flag too.
func TestHandoffAsks(t *testing.T) {
	t.Parallel()
	t.Run("the user looks", func(t *testing.T) {
		t.Parallel()
		h := asksStart(t)
		if _, stderr, code := h.tmuxAgent(t, "seen", h.pane); code != 0 {
			t.Fatalf("seen: exit %d, %s", code, stderr)
		}
		h.remove(t, "prep.hold")
		h.waitMoved(t)
		h.wantFlag(t, "needs-you", handoffAsks)
	})
	t.Run("the move stops", func(t *testing.T) {
		t.Parallel()
		h := asksStart(t)
		h.MustTmux(t, "set-option", "-p", "-t", h.pane, "@agent_handoff", "off")
		h.look(t)
		h.waitLabel(t, "↻ stopped: auto-handoff was turned off")
		h.wantFlag(t, "needs-you", handoffAsks)
		h.wantOpt(t, "@attention_unread", "")
	})
}

func TestHandoffAsksNobodyAnswers(t *testing.T) {
	t.Parallel()
	h := asksStart(t)
	at := h.opt(t, "@attention_unread")
	h.remove(t, "prep.hold")
	session := h.waitMoved(t)
	h.wantFlag(t, "needs-you", handoffAsks)
	if got := h.opt(t, "@attention_at_ms"); !strings.HasPrefix(at, got+" ") {
		t.Errorf("the flag's time = %s, want the turn's, from %q", got, at)
	}
	if got := h.record(t, session).State; got != "needs-you" {
		t.Errorf("the record's state = %q, want needs-you", got)
	}
	h.wantOpt(t, "@attention_unread", "")
	h.wantNotification(t, notification{"proj-a-claude needs you", handoffAsks})
}

// handoffAsks is the reason of a turn that ends with two asks.
const handoffAsks = "2 asks: Approve the entry"

// asksStart ends a turn with asks, then fires a move that waits on
// prep.hold.
func asksStart(t *testing.T) *handoffEnv {
	t.Helper()
	h := newHandoff(t, map[string]string{"@agent_handoff_lead": "1m"})
	h.answer(t, goodBlock)
	h.write(t, "prep.hold", "")
	h.write(t, "agent.said", "The entry is written.\n\n## 🔴 Needs you\n\n1. **Approve** the entry\n2. **Merge?**\n")
	h.say(t, "turn")
	h.remove(t, "agent.said")
	h.wantFlag(t, "needs-you", handoffAsks)
	tmuxtest.WaitFor(t, 5*time.Second, "the turn's notification", func() bool { return len(h.notifications()) > 0 })
	h.MustTmux(t, "set-option", "-g", "@agent_handoff_lead", fireSoon)
	h.look(t)
	h.file(t, "prep.runs")
	h.wantFlag(t, "done", "turn ended")
	return h
}

// A turn's done flag that nobody saw goes with the move: the new session
// has it with its time, and the handoff turn sends no notification of its
// own. Looked at during the move, the pane has none after it.
func TestHandoffUnread(t *testing.T) {
	t.Parallel()
	t.Run("the user looks", func(t *testing.T) {
		t.Parallel()
		h := unreadStart(t, "turn ended")
		unreadFire(t, h)
		if _, stderr, code := h.tmuxAgent(t, "seen", h.pane); code != 0 {
			t.Fatalf("seen: exit %d, %s", code, stderr)
		}
		h.remove(t, "prep.hold")
		h.waitMoved(t)
		h.wantFlag(t, "", "")
	})
	t.Run("the move stops", func(t *testing.T) {
		t.Parallel()
		h := unreadStart(t, "turn ended")
		unreadFire(t, h)
		h.MustTmux(t, "set-option", "-p", "-t", h.pane, "@agent_handoff", "off")
		h.look(t)
		h.waitLabel(t, "↻ stopped: auto-handoff was turned off")
		h.wantFlag(t, "done", "turn ended")
		h.wantOpt(t, "@attention_unread", "")
	})
}

func TestHandoffUnreadNobodyLooks(t *testing.T) {
	t.Parallel()
	h := unreadStart(t, "my #{reason}, with a comma")
	at := h.opt(t, "@attention_at_ms")
	unreadFire(t, h)
	if got := listMove(t, h); got != "checking" {
		t.Errorf("list's move = %q, want checking", got)
	}
	out, _, _ := h.tmuxAgent(t, "pick-rows")
	if !strings.Contains(out, "└ ↻ ") || !strings.Contains(out, "checking") {
		t.Errorf("pick-rows shows no move:\n%s", out)
	}
	h.remove(t, "prep.hold")
	session := h.waitMoved(t)
	h.wantFlag(t, "done", "my #{reason}, with a comma")
	if got := h.opt(t, "@attention_at_ms"); got != at {
		t.Errorf("the flag's time = %s, want the turn's, %s", got, at)
	}
	if got := h.record(t, session).State; got != "done" {
		t.Errorf("the record's state = %q, want done", got)
	}
	if got := listMove(t, h); got != "" {
		t.Errorf("list's move after it = %q, want none", got)
	}
	h.wantOpt(t, "@attention_unread", "")
	h.wantNotification(t, notification{"proj-a-claude is done", "turn ended"})
}

// unreadStart ends a turn that a move then waits on (prep.hold), its
// notification sent and its reason set to kept.
func unreadStart(t *testing.T, kept string) *handoffEnv {
	t.Helper()
	h := newHandoff(t, map[string]string{"@agent_handoff_lead": "1m"})
	h.answer(t, goodBlock)
	h.write(t, "prep.hold", "")
	h.say(t, "turn")
	h.wantFlag(t, "done", "turn ended")
	tmuxtest.WaitFor(t, 5*time.Second, "the turn's notification", func() bool { return len(h.notifications()) > 0 })
	h.MustTmux(t, "set-option", "-p", "-t", h.pane, "@attention_reason", kept)
	h.MustTmux(t, "set-option", "-g", "@agent_handoff_lead", fireSoon)
	return h
}

// unreadFire fires the move and waits until it prepares.
func unreadFire(t *testing.T, h *handoffEnv) {
	t.Helper()
	h.look(t)
	h.file(t, "prep.runs")
	h.wantFlag(t, "done", "turn ended")
}

// listMove is list --json's move of the pane.
func listMove(t *testing.T, h *handoffEnv) (move string) {
	t.Helper()
	out, stderr, code := h.tmuxAgent(t, "list", "--json")
	var list struct{ Panes []struct{ Pane, Move string } }
	if err := json.Unmarshal([]byte(out), &list); code != 0 || err != nil {
		t.Fatalf("list --json: exit %d, %v, %s", code, err, stderr)
	}
	for _, r := range list.Panes {
		if r.Pane == h.pane {
			return r.Move
		}
	}
	t.Fatalf("list has no pane %s: %s", h.pane, out)
	return ""
}
