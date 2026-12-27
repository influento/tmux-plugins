package claude

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
)

func payload(t *testing.T, m map[string]any) []byte {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestReadHook(t *testing.T) {
	const sid = "11111111-2222-4333-8444-555555555555"
	agentInput := map[string]any{"description": "probe", "prompt": "look\nhere", "subagent_type": "Explore"}
	var agentCall fields
	if err := json.Unmarshal(payload(t, map[string]any{"tool_name": "Agent", "tool_input": agentInput}), &agentCall); err != nil {
		t.Fatal(err)
	}
	agentKey := toolKey(agentCall)
	cases := []struct {
		name string
		in   map[string]any
		ok   bool
		want agent.Event
	}{
		{"start", map[string]any{"hook_event_name": "SessionStart", "session_id": sid, "transcript_path": "/t", "cwd": "/src/proj-a", "source": "startup"},
			true, agent.Event{Kind: agent.SessionStart, SessionID: sid, Transcript: "/t", Cwd: "/src/proj-a"}},
		{"resume", map[string]any{"hook_event_name": "SessionStart", "session_id": sid, "source": "resume"},
			true, agent.Event{Kind: agent.SessionStart, SessionID: sid, Resume: true}},
		{"compact", map[string]any{"hook_event_name": "SessionStart", "session_id": sid, "transcript_path": "/t", "source": "compact"},
			true, agent.Event{Kind: agent.Compacted, SessionID: sid, Transcript: "/t"}},
		{"end other", map[string]any{"hook_event_name": "SessionEnd", "reason": "other"},
			true, agent.Event{Kind: agent.SessionEnd, End: agent.EndUnknown}},
		{"end exit", map[string]any{"hook_event_name": "SessionEnd", "reason": "prompt_input_exit"},
			true, agent.Event{Kind: agent.SessionEnd, End: agent.EndExited}},
		{"end clear", map[string]any{"hook_event_name": "SessionEnd", "reason": "clear"},
			true, agent.Event{Kind: agent.SessionEnd, End: agent.EndExited, Clear: true}},
		{"prompt", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "go"}, true, agent.Event{Kind: agent.Working, Submitted: true, Prompt: "go"}},
		{"notification dropped", map[string]any{"hook_event_name": "Notification", "notification_type": "idle_prompt"}, false, agent.Event{}},
		{"notification long", map[string]any{"hook_event_name": "Notification", "notification_type": "agent_needs_input", "message": strings.Repeat("y", 80)},
			true, agent.Event{Kind: agent.NeedsInput, Reason: strings.Repeat("y", 64)}},
		{"notification empty", map[string]any{"hook_event_name": "Notification", "notification_type": "elicitation_dialog"},
			true, agent.Event{Kind: agent.NeedsInput, Reason: "needs input"}},
		{"stop", map[string]any{"hook_event_name": "Stop", "transcript_path": "/t"}, true, agent.Event{Kind: agent.TurnEnd, Transcript: "/t"}},
		{"stop in a worktree", map[string]any{"hook_event_name": "Stop", "cwd": "/src/proj-a/.claude/worktrees/wt-a"},
			true, agent.Event{Kind: agent.TurnEnd, Cwd: "/src/proj-a/.claude/worktrees/wt-a"}},
		{"stop with subagents", map[string]any{"hook_event_name": "Stop", "background_tasks": []any{
			map[string]any{"id": "a1", "type": "subagent", "status": "running"},
			map[string]any{"id": "b2", "type": "shell", "status": "running"},
			map[string]any{"id": "a3", "type": "subagent", "status": "completed"},
			map[string]any{"id": "a4", "type": "subagent", "status": "running"},
		}}, true, agent.Event{Kind: agent.TurnEnd, Subagents: []string{"a1", "a4"}, Awaits: 1, ActiveJobs: []agent.ActiveJob{
			{ID: "b2", Kind: agent.JobKindShell, Source: agent.JobSourceNative, Awaits: true},
		}}},
		{"stop with odd tasks", map[string]any{"hook_event_name": "Stop", "background_tasks": "none"},
			true, agent.Event{Kind: agent.TurnEnd}},
		{"subagent tool", map[string]any{"hook_event_name": "PostToolUse", "agent_id": "a1", "tool_name": "Bash"},
			true, agent.Event{Kind: agent.Working, ToolEnd: true, By: "a1", Tool: toolKey(fields{"tool_name": json.RawMessage(`"Bash"`)})}},
		{"stop with its turn", map[string]any{"hook_event_name": "Stop", "prompt_id": "p1", "last_assistant_message": "a\nb", "session_crons": []any{
			map[string]any{"id": "c1", "schedule": "0 9 * * *", "recurring": true, "prompt": "go\non"},
			map[string]any{"id": "c2", "schedule": "5 9 1 1 *", "recurring": false, "prompt": "yyy… [+500 chars]"},
		}}, true, agent.Event{Kind: agent.TurnEnd, PromptID: "p1", Answer: "a\nb", JobsKnown: true, Jobs: []agent.Job{
			{ID: "c1", Schedule: "0 9 * * *", Recurring: true, Prompt: "go\non"},
			{ID: "c2", Schedule: "5 9 1 1 *", Prompt: "yyy… [+500 chars]", Cut: true},
		}, ActiveJobs: []agent.ActiveJob{
			{ID: "c1", Kind: agent.JobKindCron, Source: agent.JobSourceNative, Summary: "go", Schedule: "0 9 * * *"},
			{ID: "c2", Kind: agent.JobKindTimer, Source: agent.JobSourceNative, Summary: "yyy… [+500 chars]", Schedule: "5 9 1 1 *"},
		}}},
		{"unknown", map[string]any{"hook_event_name": "TeammateIdle"}, false, agent.Event{}},
		{"subagent start", map[string]any{"hook_event_name": "SubagentStart", "agent_id": "a1", "agent_type": "general-purpose"},
			true, agent.Event{Kind: agent.SubagentStart, By: "a1", Subagent: &agent.Subagent{ID: "a1", Type: "general-purpose"}}},
		{"subagent end", map[string]any{"hook_event_name": "SubagentStop", "agent_id": "a1", "agent_type": "Explore", "agent_transcript_path": "/t/subagents/agent-a1.jsonl"},
			true, agent.Event{Kind: agent.SubagentEnd, By: "a1", Subagent: &agent.Subagent{ID: "a1", Type: "Explore", Transcript: "/t/subagents/agent-a1.jsonl"}}},
		// Claude Code's hidden helpers (prompt suggestions) end with no
		// type and never start.
		{"hidden helper end", map[string]any{"hook_event_name": "SubagentStop", "agent_id": "a2", "agent_type": ""}, false, agent.Event{}},
		{"subagent end without id", map[string]any{"hook_event_name": "SubagentStop", "agent_type": "Explore"}, false, agent.Event{}},
		{"agent call", map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Agent", "tool_input": agentInput,
			"tool_response": map[string]any{"status": "async_launched", "agentId": "a3", "description": "probe", "resolvedModel": "model-a", "prompt": "look\nhere"}},
			true, agent.Event{Kind: agent.Working, ToolEnd: true, Tool: agentKey,
				Subagent: &agent.Subagent{ID: "a3", Type: "Explore", Description: "probe", Prompt: "look\nhere", Model: "model-a"}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ev, ok, err := Claude{}.ReadHook(t.Context(), payload(t, c.in), nil)
			// Every event, a dropped one too, names its hook for the log.
			if hook := c.in["hook_event_name"].(string); !strings.HasPrefix(ev.Name, hook) {
				t.Errorf("name %q, want it to start with %q", ev.Name, hook)
			}
			ev.Name = ""
			if err != nil || ok != c.ok || !reflect.DeepEqual(ev, c.want) {
				t.Errorf("ReadHook = %+v, %v, %v; want %+v, %v", ev, ok, err, c.want, c.ok)
			}
		})
	}
}

// What no person wrote is delivered.
func TestReadHookDelivered(t *testing.T) {
	for prompt, want := range map[string]bool{
		"<cross-session-message from=\"uds:/a\">hi</cross-session-message>": true,
		"<task-notification>done</task-notification>":                       true,
		"<agent-message from=\"a1\">done</agent-message>":                   true,
		"[Cross-session idle notice] proj-b is idle":                        true,
		"[Cross-session delivery notice] delivered":                         true,
		"tell me about <task-notification>":                                 false,
		"/handoff auto":                                                     false,
	} {
		ev, _, err := Claude{}.ReadHook(t.Context(), payload(t, map[string]any{"hook_event_name": "UserPromptSubmit", "prompt_id": "p1", "prompt": prompt}), nil)
		if err != nil || ev.Delivered != want || ev.PromptID != "p1" {
			t.Errorf("%q: delivered %v, id %q, %v; want %v", prompt, ev.Delivered, ev.PromptID, err, want)
		}
	}
}

// A tool that changes what a handoff hands on, called by the main agent.
func TestReadHookAlters(t *testing.T) {
	for tool, want := range map[string]string{
		"Edit": "Edit", "Write": "Write", "NotebookEdit": "NotebookEdit", "SendMessage": "SendMessage", "Agent": "Agent", "TaskStop": "TaskStop",
		"Read": "", "Bash": "", "CronCreate": "", "CronDelete": "",
	} {
		in := map[string]any{"hook_event_name": "PreToolUse", "tool_name": tool}
		ev, _, _ := Claude{}.ReadHook(t.Context(), payload(t, in), nil)
		if ev.Alters != want {
			t.Errorf("%s: alters %q, want %q", tool, ev.Alters, want)
		}
		in["agent_id"] = "a1"
		if ev, _, _ := (Claude{}).ReadHook(t.Context(), payload(t, in), nil); ev.Alters != "" {
			t.Errorf("a subagent's %s alters %q", tool, ev.Alters)
		}
	}
}

// Only SendMessage names a peer, without the ref after its name.
func TestReadHookPeerTo(t *testing.T) {
	for tool, want := range map[string]string{"SendMessage": "peer-b", "Edit": ""} {
		in := map[string]any{"hook_event_name": "PreToolUse", "tool_name": tool, "tool_input": map[string]any{"to": "peer-b [r1]"}}
		if ev, _, _ := (Claude{}).ReadHook(t.Context(), payload(t, in), nil); ev.PeerTo != want {
			t.Errorf("%s: peer %q, want %q", tool, ev.PeerTo, want)
		}
	}
}

func TestReadHookTools(t *testing.T) {
	ask := payload(t, map[string]any{"hook_event_name": "PreToolUse", "tool_name": "AskUserQuestion",
		"tool_input": map[string]any{"questions": []any{map[string]any{"question": "Which store?"}}}})
	ev, _, _ := Claude{}.ReadHook(t.Context(), ask, nil)
	if ev.Kind != agent.NeedsInput || ev.Reason != "question: Which store?" || ev.Tool == "" {
		t.Errorf("question = %+v", ev)
	}
	bare, _, _ := Claude{}.ReadHook(t.Context(), payload(t, map[string]any{"hook_event_name": "PreToolUse", "tool_name": "AskUserQuestion"}), nil)
	if bare.Reason != "question: Claude asks" {
		t.Errorf("question without input = %q", bare.Reason)
	}

	// A permission request and the end of the same call share a key; the
	// order of the input's keys does not matter.
	perm, _, _ := Claude{}.ReadHook(t.Context(), []byte(`{"hook_event_name":"PermissionRequest","tool_name":"Bash","tool_input":{"command":"make\ntest","timeout":1.50}}`), nil)
	post, _, _ := Claude{}.ReadHook(t.Context(), []byte(`{"hook_event_name":"PostToolUse","tool_name":"Bash","tool_input":{"timeout":1.50,"command":"make\ntest"},"tool_use_id":"x"}`), nil)
	other, _, _ := Claude{}.ReadHook(t.Context(), []byte(`{"hook_event_name":"PostToolUse","tool_name":"Bash","tool_input":{"command":"ls"}}`), nil)
	if perm.Reason != "Bash(make test)" || perm.Kind != agent.NeedsInput {
		t.Errorf("permission = %+v", perm)
	}
	if !post.ToolEnd || post.Kind != agent.Working || post.Tool != perm.Tool {
		t.Errorf("post %+v does not match permission key %q", post, perm.Tool)
	}
	if other.Tool == perm.Tool {
		t.Error("another call has the same key")
	}
}

func TestLabel(t *testing.T) {
	long := strings.Repeat("x", 60)
	in := func(k, v string) fields { return fields{k: json.RawMessage(`"` + v + `"`)} }
	cases := []struct {
		tool  string
		input fields
		want  string
	}{
		{"Bash", in("command", "make test"), "Bash(make test)"},
		{"Bash", in("command", long), "Bash(" + long[:48] + ")"},
		{"Bash", in("command", strings.Repeat("é", 50)), "Bash(" + strings.Repeat("é", 48) + ")"},
		{"Edit", in("file_path", "/src/proj-a/main.go"), "Edit(main.go)"},
		{"Write", in("file_path", "notes.md"), "Write(notes.md)"},
		{"Grep", in("pattern", long), "Grep(" + long[:32] + ")"},
		{"WebFetch", in("url", "https://example.com"), "WebFetch"},
		{"Bash", fields{"command": json.RawMessage(`42`)}, "Bash(42)"},
		{"Bash", fields{"command": json.RawMessage(`{"a":1}`)}, "Bash()"},
	}
	for _, c := range cases {
		if got := label(c.tool, c.input); got != c.want {
			t.Errorf("label(%s, %v) = %q, want %q", c.tool, c.input, got, c.want)
		}
	}
}

func TestArgs(t *testing.T) {
	c := Claude{}
	for _, args := range [][]string{{"-p", "hi"}, {"--print"}, {"--model", "x", "-p"}, {"--print=true"}} {
		if !c.OneShot(args) {
			t.Errorf("OneShot(%q) = false", args)
		}
	}
	for _, args := range [][]string{nil, {"--resume", "x"}, {"--", "-p"}} {
		if c.OneShot(args) {
			t.Errorf("OneShot(%q) = true", args)
		}
	}
	resumes := map[string][]string{
		"abc": {"--resume", "abc"},
		"def": {"--model", "m", "--resume=def"},
		"ghi": {"-r", "ghi"},
		"":    {"--resume", "--model"},
	}
	for want, args := range resumes {
		if got := c.ResumedSession(args); got != want {
			t.Errorf("ResumedSession(%q) = %q, want %q", args, got, want)
		}
	}
	if got := c.ResumedSession(c.ResumeArgs("abc")); got != "abc" {
		t.Errorf("ResumeArgs does not round-trip: %q", got)
	}
}

func writeTranscript(t *testing.T, lines ...string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "t.jsonl")
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestTitle(t *testing.T) {
	user := func(text string) string {
		b, _ := json.Marshal(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": text}})
		return string(b)
	}
	ai := func(title string) string {
		b, _ := json.Marshal(map[string]any{"type": "ai-title", "aiTitle": title, "sessionId": "s"})
		return string(b)
	}
	cases := []struct {
		name  string
		lines []string
		want  string
		sure  bool
	}{
		{"opener", []string{user("can you fix the waybar clock please")}, "fix the waybar", false},
		{"cut at 15", []string{user("Hello, please refactor the parser module")}, "refactor the pa", false},
		{"trailing punctuation", []string{user("fix: the thing! now")}, "fix: the thing", false},
		{"several openers", []string{user("ok so let's add tests for jump")}, "add tests for", false},
		{"hashes dropped", []string{user("## fix  the   build")}, "fix the build", false},
		{"unicode cut", []string{user("überprüfe die Übersetzungsdatei")}, "überprüfe die Ü", false},
		{"skips non-prompts", []string{
			user("/clear"),
			user("<command-name>/model</command-name>"),
			`{"type":"user","message":{"content":[{"type":"tool_result","content":"done"}]}}`,
			`not json`,
			`{"type":"assistant","message":{"content":"hi"}}`,
			`{"type":"user","message":{"content":[{"type":"text","text":"update the"},{"type":"text","text":"readme now"}]}}`,
		}, "update the read", false},
		{"no prompt", []string{user("/clear")}, "", false},
		{"skips what Claude Code adds", []string{
			`{"type":"user","isMeta":true,"message":{"content":[{"type":"text","text":"Base directory for this skill: /x"}]}}`,
			user("fix the build"),
		}, "fix the build", false},
		{"ai-title wins", []string{user("Write a 300-word story about a lighthouse"), ai("Lighthouse short story")}, "Lighthouse short story", true},
		{"ai-title cut at a word", []string{user("go"), ai("Poteto-vs-workshop card review S9")}, "Poteto-vs-workshop card", true},
		{"ai-title one long word", []string{ai("Supercalifragilisticexpialidocious")}, "Supercalifragilisticexpi", true},
		{"first ai-title", []string{ai("first title"), ai("second title")}, "first title", true},
		{"empty ai-title", []string{user("fix the build"), ai("  ")}, "fix the build", false},
		{"text naming ai-title", []string{user(`what is "ai-title" for`)}, `what is "ai-tit`, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got, sure := (Claude{}).Title(writeTranscript(t, c.lines...)); got != c.want || sure != c.sure {
				t.Errorf("Title = %q, %v; want %q, %v", got, sure, c.want, c.sure)
			}
		})
	}
	if got, _ := (Claude{}).Title(filepath.Join(t.TempDir(), "missing")); got != "" {
		t.Errorf("Title of a missing transcript = %q", got)
	}
}

func TestUserText(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		content string
		want    string
		ok      bool
	}{
		{"string", `"hello world"`, "hello world", true},
		{"text parts", `[{"type":"text","text":"update the"},{"type":"text","text":"readme"}]`, "update the readme", true},
		{"ignores other blocks", `[{"type":"image","source":{"data":"abc"}},{"type":"text","text":"look"}]`, "look", true},
		{"missing text field", `[{"type":"text"},{"type":"text","text":"hi"}]`, " hi", true},
		{"tool result alone", `[{"type":"tool_result","content":"done"}]`, "", false},
		{"tool result after text", `[{"type":"text","text":"hi"},{"type":"tool_result","content":"done"}]`, "", false},
		{"non-array object", `{"type":"text","text":"hi"}`, "", false},
		{"invalid json", `not json`, "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := userText(json.RawMessage(c.content))
			if got != c.want || ok != c.ok {
				t.Errorf("userText(%s) = %q, %v; want %q, %v", c.content, got, ok, c.want, c.ok)
			}
		})
	}
}

func TestInterrupted(t *testing.T) {
	at := time.Date(2026, 11, 6, 20, 12, 5, 0, time.UTC)
	line := func(m map[string]any) string {
		b, _ := json.Marshal(m)
		return string(b)
	}
	msg := func(typ string, content any, extra map[string]any) string {
		m := map[string]any{"type": typ, "timestamp": at.Format(time.RFC3339Nano), "message": map[string]any{"content": content}}
		for k, v := range extra {
			m[k] = v
		}
		return line(m)
	}
	text := func(s string) []any { return []any{map[string]any{"type": "text", "text": s}} }
	toolUse := msg("assistant", []any{map[string]any{"type": "tool_use", "id": "t1", "name": "Bash"}}, nil)
	rejected := msg("user", []any{map[string]any{"type": "tool_result", "tool_use_id": "t1", "content": "The user doesn't want to proceed"}}, nil)
	turnEnd := line(map[string]any{"type": "system", "subtype": "turn_duration"})
	cases := []struct {
		name  string
		lines []string
		want  bool
	}{
		{"declined permission", []string{toolUse, rejected, msg("user", text("[Request interrupted by user for tool use]"), nil), turnEnd}, true},
		{"esc", []string{msg("assistant", text("Once upon"), nil), msg("user", text("[Request interrupted by user]"), nil)}, true},
		{"string content", []string{msg("user", "[Request interrupted by user]", nil)}, true},
		{"turn ended normally", []string{msg("user", "write a story", nil), msg("assistant", text("Done."), nil), turnEnd}, false},
		{"new prompt after the interrupt", []string{msg("user", text("[Request interrupted by user]"), nil), msg("user", "go on", nil)}, false},
		{"subagent's interrupt", []string{msg("assistant", text("working"), nil), msg("user", text("[Request interrupted by user]"), map[string]any{"isSidechain": true})}, false},
		{"meta line after it", []string{msg("user", text("[Request interrupted by user]"), nil), msg("user", "caveat", map[string]any{"isMeta": true})}, true},
		{"no timestamp", []string{line(map[string]any{"type": "user", "message": map[string]any{"content": "[Request interrupted by user]"}})}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := (Claude{}).Interrupted(writeTranscript(t, c.lines...))
			if ok != c.want || (ok && !got.Equal(at)) {
				t.Errorf("Interrupted = %v, %v; want %v at %v", got, ok, c.want, at)
			}
		})
	}
	// Only the end of a long transcript is read.
	long := []string{msg("user", strings.Repeat("x", interruptTail), nil), msg("user", text("[Request interrupted by user]"), nil)}
	if _, ok := (Claude{}).Interrupted(writeTranscript(t, long...)); !ok {
		t.Error("an interrupt after a line longer than the tail was missed")
	}
	if _, ok := (Claude{}).Interrupted(filepath.Join(t.TempDir(), "missing")); ok {
		t.Error("a missing transcript reads as interrupted")
	}
}

func TestReadTailLinesShortRead(t *testing.T) {
	t.Parallel()
	const data = "first\nsecond"
	// Stale size larger than actual reader length simulates truncation between Stat and ReadAt.
	lines := readTailLines(bytes.NewReader([]byte(data)), int64(len(data)+32), interruptTail)
	if len(lines) != 2 || string(lines[0]) != "first" || string(lines[1]) != "second" {
		t.Fatalf("off=0 short read = %q, want [\"first\" \"second\"]", lines)
	}

	// Partial read with off > 0 drops the cut first line and leaves no trailing zero bytes.
	const bigger = "head\nkeep1\nkeep2"
	lines = readTailLines(bytes.NewReader([]byte(bigger)), int64(len(bigger)+10), 24)
	if len(lines) != 2 || string(lines[0]) != "keep1" || string(lines[1]) != "keep2" {
		t.Fatalf("off>0 short read = %q, want [\"keep1\" \"keep2\"]", lines)
	}

	// File truncated before off yields no zero bytes.
	lines = readTailLines(bytes.NewReader([]byte("x")), 100, 10)
	for _, l := range lines {
		if bytes.Contains(l, []byte{0}) {
			t.Fatalf("truncated past off returned zero bytes: %q", lines)
		}
	}
}

// The log names a hook with what tells its kind apart.
func TestEventName(t *testing.T) {
	for _, c := range []struct {
		in   map[string]any
		want string
	}{
		{map[string]any{"hook_event_name": "SessionStart", "source": "clear"}, "SessionStart:clear"},
		{map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Bash"}, "PreToolUse:Bash"},
		{map[string]any{"hook_event_name": "Notification", "notification_type": "idle_prompt"}, "Notification:idle_prompt"},
		{map[string]any{"hook_event_name": "Stop"}, "Stop"},
		{map[string]any{}, "?"},
	} {
		ev, _, _ := Claude{}.ReadHook(t.Context(), payload(t, c.in), nil)
		if ev.Name != c.want {
			t.Errorf("%v: name %q, want %q", c.in, ev.Name, c.want)
		}
	}
}

// The role is the agent type --agent names, in either form.
func TestRole(t *testing.T) {
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"-p", "review the branch", "--agent", "wb-reviewer", "--output-format", "json"}, "wb-reviewer"},
		{[]string{"--agent=wb-worker"}, "wb-worker"},
		{[]string{"--resume", "x"}, ""},
		{[]string{"--agent"}, ""},
		{[]string{"--", "--agent", "x"}, ""},
		{[]string{"--agent", "two words"}, ""},
	} {
		if got := (Claude{}).Role(c.args); got != c.want {
			t.Errorf("Role(%q) = %q, want %q", c.args, got, c.want)
		}
	}
}

// Claude Code hands a long paste to its hooks in a pasted_content block:
// the prompt the hook reads is the text that was pasted. Text typed before
// the paste stays, and makes it other text.
func TestPastedPrompt(t *testing.T) {
	sent := "line 1\twith a tab\nline 2\nReply with the number of lines."
	block := "\n\n<pasted_content id=\"cc1f\">\n" + sent + "\n</pasted_content id=\"cc1f\">\n"
	for _, c := range []struct {
		name, prompt string
		same         bool
	}{
		{"one pasted block", block, true},
		{"a draft before the block", "a draft " + block, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			ev, ok, err := (Claude{}).ReadHook(t.Context(), payload(t, map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": c.prompt}), nil)
			if err != nil || !ok {
				t.Fatalf("ReadHook: %v, %v", ok, err)
			}
			if same := agent.PromptKey(ev.Prompt) == agent.PromptKey(sent); same != c.same {
				t.Errorf("the prompt %q reads as the sent text: %v, want %v", ev.Prompt, same, c.same)
			}
		})
	}
}

// Stop normalizes running shells, running monitors, and scheduled crons
// into ActiveJobs, while only shells set Awaits.
func TestStopActiveJobs(t *testing.T) {
	t.Parallel()
	raw := payload(t, map[string]any{
		"hook_event_name": "Stop",
		"background_tasks": []any{
			map[string]any{"id": "s1", "type": "shell", "status": "running", "description": "make test\nsecond line"},
			map[string]any{"id": "s2", "type": "shell", "status": "running", "command": "echo first\necho second"},
			map[string]any{"id": "m1", "type": "monitor", "status": "running", "description": "watch logs"},
			map[string]any{"id": "m2", "type": "monitor", "status": "completed", "description": "done"},
		},
		"session_crons": []any{
			map[string]any{"id": "c1", "schedule": "*/5 * * * *", "recurring": true, "prompt": "check build"},
			map[string]any{"id": "t1", "schedule": "0 12 1 1 *", "recurring": false, "prompt": "remind me"},
		},
	})
	ev, ok, err := Claude{}.ReadHook(t.Context(), raw, nil)
	if err != nil || !ok {
		t.Fatalf("ReadHook = %v, %v", ok, err)
	}
	if ev.Awaits != 2 {
		t.Errorf("Awaits = %d, want 2", ev.Awaits)
	}
	want := []agent.ActiveJob{
		{ID: "s1", Kind: agent.JobKindShell, Source: agent.JobSourceNative, Summary: "make test", Awaits: true},
		{ID: "s2", Kind: agent.JobKindShell, Source: agent.JobSourceNative, Summary: "echo first", Awaits: true},
		{ID: "m1", Kind: agent.JobKindMonitor, Source: agent.JobSourceNative, Summary: "watch logs"},
		{ID: "c1", Kind: agent.JobKindCron, Source: agent.JobSourceNative, Summary: "check build", Schedule: "*/5 * * * *"},
		{ID: "t1", Kind: agent.JobKindTimer, Source: agent.JobSourceNative, Summary: "remind me", Schedule: "0 12 1 1 *"},
	}
	if !reflect.DeepEqual(ev.ActiveJobs, want) {
		t.Errorf("ActiveJobs = %+v, want %+v", ev.ActiveJobs, want)
	}
}

// A Stop whose background_tasks lists running shells awaits them, by
// count: Claude Code wakes the agent when each ends. A shell that ended, a subagent alone
// and a task of another type (a Monitor's) do not.
func TestStopAwaitsShells(t *testing.T) {
	for _, c := range []struct {
		name  string
		tasks []any
		want  int
	}{
		{"a running shell", []any{map[string]any{"id": "b1", "type": "shell", "status": "running", "command": "make gate"}}, 1},
		{"two running shells", []any{
			map[string]any{"id": "b1", "type": "shell", "status": "running", "command": "make gate"},
			map[string]any{"id": "b2", "type": "shell", "status": "running", "command": "npm run dev"},
		}, 2},
		{"a shell that ended", []any{map[string]any{"id": "b1", "type": "shell", "status": "completed"}}, 0},
		{"a subagent alone", []any{map[string]any{"id": "a1", "type": "subagent", "status": "running"}}, 0},
		// As Claude Code 2.1.341 lists a Monitor.
		{"a monitor", []any{map[string]any{"id": "m1", "type": "monitor", "status": "running", "description": "watch the gate", "command": "sleep 40"}}, 0},
		{"none", []any{}, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			payload, err := json.Marshal(map[string]any{"hook_event_name": "Stop", "background_tasks": c.tasks})
			if err != nil {
				t.Fatal(err)
			}
			ev, ok, err := Claude{}.ReadHook(t.Context(), payload, nil)
			if err != nil || !ok {
				t.Fatalf("ReadHook = %v, %v", ok, err)
			}
			if ev.Kind != agent.TurnEnd || ev.Awaits != c.want {
				t.Errorf("Kind %v, Awaits %v; want a turn end, Awaits %v", ev.Kind, ev.Awaits, c.want)
			}
		})
	}
}

func TestStopBackgroundTasks(t *testing.T) {
	t.Parallel()
	raw := payload(t, map[string]any{
		"hook_event_name": "Stop",
		"background_tasks": []any{
			map[string]any{"id": "a1", "type": "subagent", "status": "running"},
			map[string]any{"id": "a2", "type": "subagent", "status": "completed"},
			map[string]any{"id": "s1", "type": "shell", "status": "running", "command": "make test"},
			map[string]any{"id": "m1", "type": "monitor", "status": "running", "name": "log-watch"},
			map[string]any{"id": "x1", "type": "other", "status": "running", "description": "ignored"},
			map[string]any{"id": "a3", "type": "subagent", "status": "running"},
			map[string]any{"id": "s2", "type": "shell", "status": "completed", "description": "done"},
		},
		"session_crons": []any{
			map[string]any{"id": "c1", "schedule": "0 * * * *", "recurring": true, "prompt": "hourly"},
		},
	})
	ev, ok, err := Claude{}.ReadHook(t.Context(), raw, nil)
	if err != nil || !ok {
		t.Fatalf("ReadHook = %v, %v", ok, err)
	}
	if !reflect.DeepEqual(ev.Subagents, []string{"a1", "a3"}) {
		t.Errorf("Subagents = %v, want [a1 a3]", ev.Subagents)
	}
	if ev.Awaits != 1 {
		t.Errorf("Awaits = %d, want 1", ev.Awaits)
	}
	wantJobs := []agent.ActiveJob{
		{ID: "s1", Kind: agent.JobKindShell, Source: agent.JobSourceNative, Summary: "make test", Awaits: true},
		{ID: "m1", Kind: agent.JobKindMonitor, Source: agent.JobSourceNative, Summary: "log-watch"},
		{ID: "c1", Kind: agent.JobKindCron, Source: agent.JobSourceNative, Summary: "hourly", Schedule: "0 * * * *"},
	}
	if !reflect.DeepEqual(ev.ActiveJobs, wantJobs) {
		t.Errorf("ActiveJobs = %+v, want %+v", ev.ActiveJobs, wantJobs)
	}
}
