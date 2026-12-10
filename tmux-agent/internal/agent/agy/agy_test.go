package agy_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/agy"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/git"
)

func TestCLIArgs(t *testing.T) {
	t.Parallel()
	var a agy.Agy

	if a.Name() != "agy" || a.Command() != "agy" {
		t.Fatalf("Name/Command = %q/%q", a.Name(), a.Command())
	}
	if !slices.Equal(a.ProcessNames(), []string{"agy"}) {
		t.Fatalf("ProcessNames = %v", a.ProcessNames())
	}
	if glyph, colour := a.Mark(); glyph == "" || colour == "" {
		t.Fatalf("Mark = %q, %q", glyph, colour)
	}
	if !a.InputCommand("/compact") || a.InputCommand("hello") {
		t.Fatalf("InputCommand unexpected")
	}
	if got := a.ResumeInput("sess-1"); got != "/resume sess-1" {
		t.Fatalf("ResumeInput = %q, want %q", got, "/resume sess-1")
	}

	oneShotCases := []struct {
		args []string
		want bool
	}{
		{nil, false},
		{[]string{"-p", "hi"}, true},
		{[]string{"--print", "hi"}, true},
		{[]string{"--print=hi"}, true},
		{[]string{"--prompt", "hi"}, true},
		{[]string{"--prompt=hi"}, true},
		{[]string{"--", "-p"}, false},
		{[]string{"--model", "flash"}, false},
	}
	for _, tc := range oneShotCases {
		if got := a.OneShot(tc.args); got != tc.want {
			t.Errorf("OneShot(%v) = %v, want %v", tc.args, got, tc.want)
		}
	}

	if got := a.ResumeArgs("abc-123"); !slices.Equal(got, []string{"--resume", "abc-123"}) {
		t.Errorf("ResumeArgs = %v", got)
	}
	resumeCases := []struct {
		args []string
		want string
	}{
		{nil, ""},
		{[]string{"-r", "sess-1"}, "sess-1"},
		{[]string{"--resume", "sess-2"}, "sess-2"},
		{[]string{"--resume=sess-3"}, "sess-3"},
		{[]string{"--conversation", "sess-4"}, "sess-4"},
		{[]string{"--conversation=sess-5"}, "sess-5"},
		{[]string{"--resume", "--model", "pro"}, ""},
		{[]string{"--", "--resume", "sess-6"}, ""},
	}
	for _, tc := range resumeCases {
		if got := a.ResumedSession(tc.args); got != tc.want {
			t.Errorf("ResumedSession(%v) = %q, want %q", tc.args, got, tc.want)
		}
	}

	roleCases := []struct {
		args []string
		want string
	}{
		{nil, ""},
		{[]string{"--agent", "reviewer"}, "reviewer"},
		{[]string{"--agent=wb-review"}, "wb-review"},
		{[]string{"--agent", "bad role!"}, ""},
		{[]string{"--", "--agent", "reviewer"}, ""},
	}
	for _, tc := range roleCases {
		if got := a.Role(tc.args); got != tc.want {
			t.Errorf("Role(%v) = %q, want %q", tc.args, got, tc.want)
		}
	}
}

func TestReadHook(t *testing.T) {
	t.Parallel()
	var a agy.Agy

	t.Run("SessionStart", func(t *testing.T) {
		t.Parallel()
		ev, ok, err := a.ReadHook([]byte(`{
			"hookEventName": "SessionStart",
			"conversationId": "11111111-2222-4333-8444-555555555555",
			"transcriptPath": "/work/proj-a/transcript.jsonl",
			"cwd": "/work/proj-a"
		}`))
		if err != nil || !ok {
			t.Fatalf("ReadHook = %+v, %v, %v", ev, ok, err)
		}
		if ev.Kind != agent.SessionStart || ev.SessionID != "11111111-2222-4333-8444-555555555555" ||
			ev.Transcript != "/work/proj-a/transcript.jsonl" || ev.Cwd != "/work/proj-a" {
			t.Errorf("unexpected event: %+v", ev)
		}
	})

	t.Run("PreInvocation first submits prompt", func(t *testing.T) {
		t.Parallel()
		ev, ok, err := a.ReadHook([]byte(`{
			"hookEventName": "PreInvocation",
			"conversationId": "sess-1",
			"invocationNum": 0,
			"lastUserInput": "fix the build"
		}`))
		if err != nil || !ok {
			t.Fatalf("ReadHook = %+v, %v, %v", ev, ok, err)
		}
		if ev.Kind != agent.Working || !ev.Submitted || ev.Prompt != "fix the build" {
			t.Errorf("unexpected event: %+v", ev)
		}
	})

	t.Run("PreInvocation later does not resubmit", func(t *testing.T) {
		t.Parallel()
		ev, ok, err := a.ReadHook([]byte(`{
			"hookEventName": "PreInvocation",
			"conversationId": "sess-1",
			"invocationNum": 1,
			"lastUserInput": "fix the build"
		}`))
		if err != nil || !ok {
			t.Fatalf("ReadHook = %+v, %v, %v", ev, ok, err)
		}
		if ev.Kind != agent.Working || ev.Submitted {
			t.Errorf("unexpected event: %+v", ev)
		}
	})

	t.Run("PreToolUse and PostToolUse share Tool key", func(t *testing.T) {
		t.Parallel()
		pre, ok, err := a.ReadHook([]byte(`{
			"hookEventName": "PreToolUse",
			"conversationId": "sess-1",
			"toolCall": {"id": "toolu_01", "name": "run_command", "args": {"CommandLine": "go test ./..."}}
		}`))
		if err != nil || !ok || pre.Kind != agent.Working || pre.Tool == "" {
			t.Fatalf("PreToolUse = %+v, %v, %v", pre, ok, err)
		}
		post, ok, err := a.ReadHook([]byte(`{
			"hookEventName": "PostToolUse",
			"conversationId": "sess-1",
			"toolCall": {"id": "toolu_01", "name": "run_command", "args": {"CommandLine": "go test ./..."}}
		}`))
		if err != nil || !ok || post.Kind != agent.Working || !post.ToolEnd || post.Tool != pre.Tool {
			t.Fatalf("PostToolUse = %+v, %v, %v (pre.Tool=%q)", post, ok, err, pre.Tool)
		}
	})

	t.Run("PreToolUse ask_question is NeedsInput", func(t *testing.T) {
		t.Parallel()
		ev, ok, err := a.ReadHook([]byte(`{
			"hookEventName": "PreToolUse",
			"conversationId": "sess-1",
			"toolCall": {
				"id": "toolu_02",
				"name": "ask_question",
				"args": {"questions": [{"question": "Deploy to prod?"}]}
			}
		}`))
		if err != nil || !ok {
			t.Fatalf("ReadHook = %+v, %v, %v", ev, ok, err)
		}
		if ev.Kind != agent.NeedsInput || ev.Reason != "question: Deploy to prod?" {
			t.Errorf("unexpected event: %+v", ev)
		}
	})

	t.Run("Stop is TurnEnd", func(t *testing.T) {
		t.Parallel()
		ev, ok, err := a.ReadHook([]byte(`{
			"hookEventName": "Stop",
			"conversationId": "sess-1",
			"terminationReason": "NO_TOOL_CALL",
			"fullyIdle": true
		}`))
		if err != nil || !ok || ev.Kind != agent.TurnEnd || ev.Canceled || ev.Name != "Stop:NO_TOOL_CALL" {
			t.Errorf("Stop = %+v, %v, %v", ev, ok, err)
		}
	})

	t.Run("Stop USER_CANCELED sets Canceled", func(t *testing.T) {
		t.Parallel()
		ev, ok, err := a.ReadHook([]byte(`{
			"hookEventName": "Stop",
			"conversationId": "sess-1",
			"terminationReason": "USER_CANCELED",
			"fullyIdle": true
		}`))
		if err != nil || !ok || ev.Kind != agent.TurnEnd || !ev.Canceled || ev.Name != "Stop:USER_CANCELED" {
			t.Errorf("Stop USER_CANCELED = %+v, %v, %v", ev, ok, err)
		}
	})

	t.Run("PostInvocation is dropped", func(t *testing.T) {
		t.Parallel()
		ev, ok, err := a.ReadHook([]byte(`{"hookEventName": "PostInvocation", "conversationId": "sess-1"}`))
		if err != nil || ok || ev.Name != "PostInvocation" {
			t.Errorf("PostInvocation = %+v, %v, %v", ev, ok, err)
		}
	})
}

func TestReplies(t *testing.T) {
	t.Parallel()
	var a agy.Agy

	if !a.Tells(agent.Event{Kind: agent.SessionStart}) {
		t.Errorf("expected Tells on SessionStart")
	}
	if !a.Tells(agent.Event{Kind: agent.Working, Submitted: true}) {
		t.Errorf("expected Tells on Submitted")
	}
	if a.Tells(agent.Event{Kind: agent.Working}) {
		t.Errorf("did not expect Tells on plain Working")
	}

	out, err := a.TellReply(agent.Event{Kind: agent.SessionStart}, "hello roster")
	if err != nil {
		t.Fatalf("TellReply: %v", err)
	}
	var got struct {
		InjectSteps []struct {
			SystemMessage struct {
				SystemMessage string `json:"systemMessage"`
			} `json:"systemMessage"`
		} `json:"injectSteps"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("unmarshal TellReply: %v (%s)", err, out)
	}
	if len(got.InjectSteps) != 1 || got.InjectSteps[0].SystemMessage.SystemMessage != "hello roster" {
		t.Fatalf("unexpected TellReply: %s", out)
	}

	if empty := string(a.EmptyReply(agent.Event{Name: "Stop:NO_TOOL_CALL", Kind: agent.TurnEnd})); empty != "{}" {
		t.Errorf("EmptyReply(Stop) = %q, want {}", empty)
	}
	if empty := string(a.EmptyReply(agent.Event{Name: "PreToolUse:ask_question", Kind: agent.NeedsInput})); empty != `{"decision":"allow"}` {
		t.Errorf("EmptyReply(ask_question) = %q, want allow", empty)
	}
	if empty := a.EmptyReply(agent.Event{Name: "PreToolUse:run_command", Kind: agent.Working}); empty != nil {
		t.Errorf("EmptyReply(PreToolUse:run_command) = %q, want nil", empty)
	}
}

// A session's start tells agy its tmux-agent commands and, after them,
// to run them outside its sandbox.
func TestToolNote(t *testing.T) {
	t.Parallel()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	pane := s.Display(t, "proj-a:0.0", "#{pane_id}")
	var replies []string
	e := &agent.Env{
		Tmux: s.Client, Registry: agent.NewRegistry(agy.Agy{}), Pane: pane,
		Core:   &attention.Core{Tmux: s.Client},
		Nested: func([]string, int) bool { return false },
		Git:    func(context.Context, string) (git.Head, error) { return git.Head{}, git.ErrNotARepo },
		Getenv: func(string) string { return "" },
		Reply:  func(b []byte) { replies = append(replies, string(b)) },
		Tools:  "tmux-agent: the commands\n  tmux-agent send TARGET",
	}
	dir := t.TempDir()
	payload, err := json.Marshal(map[string]string{
		"hookEventName":  "SessionStart",
		"conversationId": "11111111-2222-4333-8444-555555555555",
		"transcriptPath": filepath.Join(dir, "transcript.jsonl"),
		"cwd":            dir,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Hook(context.Background(), agy.Agy{}, payload); err != nil {
		t.Fatal(err)
	}
	if len(replies) != 1 {
		t.Fatalf("replies = %q, want one", replies)
	}
	var reply struct {
		InjectSteps []struct {
			SystemMessage struct {
				SystemMessage string `json:"systemMessage"`
			} `json:"systemMessage"`
		} `json:"injectSteps"`
	}
	if err := json.Unmarshal([]byte(replies[0]), &reply); err != nil || len(reply.InjectSteps) != 1 {
		t.Fatalf("reply %q: %v", replies[0], err)
	}
	got := reply.InjectSteps[0].SystemMessage.SystemMessage
	tools, note, ok := strings.Cut(got, "\n  tmux-agent send TARGET\n")
	if !ok || tools != "tmux-agent: the commands" || !strings.Contains(note, "`BypassSandbox: true`") || strings.Contains(note, "\n") {
		t.Errorf("told %q; want the commands, then one line on BypassSandbox", got)
	}
}
