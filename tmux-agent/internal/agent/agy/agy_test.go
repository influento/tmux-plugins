package agy_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/agy"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/git"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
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
		ev, ok, err := a.ReadHook(t.Context(), []byte(`{
			"hookEventName": "SessionStart",
			"conversationId": "11111111-2222-4333-8444-555555555555",
			"transcriptPath": "/work/proj-a/transcript.jsonl",
			"cwd": "/work/proj-a"
		}`), nil)
		if err != nil || !ok {
			t.Fatalf("ReadHook = %+v, %v, %v", ev, ok, err)
		}
		if ev.Kind != spec.SessionStart || ev.SessionID != "11111111-2222-4333-8444-555555555555" ||
			ev.Transcript != "/work/proj-a/transcript.jsonl" || ev.Cwd != "/work/proj-a" {
			t.Errorf("unexpected event: %+v", ev)
		}
	})

	t.Run("PreInvocation first submits prompt", func(t *testing.T) {
		t.Parallel()
		ev, ok, err := a.ReadHook(t.Context(), []byte(`{
			"hookEventName": "PreInvocation",
			"conversationId": "sess-1",
			"invocationNum": 0,
			"lastUserInput": "fix the build"
		}`), nil)
		if err != nil || !ok {
			t.Fatalf("ReadHook = %+v, %v, %v", ev, ok, err)
		}
		if ev.Kind != spec.Working || !ev.Submitted || ev.Prompt != "fix the build" {
			t.Errorf("unexpected event: %+v", ev)
		}
	})

	t.Run("PreInvocation later does not resubmit", func(t *testing.T) {
		t.Parallel()
		ev, ok, err := a.ReadHook(t.Context(), []byte(`{
			"hookEventName": "PreInvocation",
			"conversationId": "sess-1",
			"invocationNum": 1,
			"lastUserInput": "fix the build"
		}`), nil)
		if err != nil || !ok {
			t.Fatalf("ReadHook = %+v, %v, %v", ev, ok, err)
		}
		if ev.Kind != spec.Working || ev.Submitted {
			t.Errorf("unexpected event: %+v", ev)
		}
	})

	t.Run("PreToolUse and PostToolUse share Tool key", func(t *testing.T) {
		t.Parallel()
		pre, ok, err := a.ReadHook(t.Context(), []byte(`{
			"hookEventName": "PreToolUse",
			"conversationId": "sess-1",
			"toolCall": {"id": "toolu_01", "name": "run_command", "args": {"CommandLine": "go test ./..."}}
		}`), nil)
		if err != nil || !ok || pre.Kind != spec.Working || pre.Tool == "" {
			t.Fatalf("PreToolUse = %+v, %v, %v", pre, ok, err)
		}
		post, ok, err := a.ReadHook(t.Context(), []byte(`{
			"hookEventName": "PostToolUse",
			"conversationId": "sess-1",
			"toolCall": {"id": "toolu_01", "name": "run_command", "args": {"CommandLine": "go test ./..."}}
		}`), nil)
		if err != nil || !ok || post.Kind != spec.Working || !post.ToolEnd || post.Tool != pre.Tool {
			t.Fatalf("PostToolUse = %+v, %v, %v (pre.Tool=%q)", post, ok, err, pre.Tool)
		}
	})

	t.Run("PreToolUse ask_question is NeedsInput", func(t *testing.T) {
		t.Parallel()
		ev, ok, err := a.ReadHook(t.Context(), []byte(`{
			"hookEventName": "PreToolUse",
			"conversationId": "sess-1",
			"toolCall": {
				"id": "toolu_02",
				"name": "ask_question",
				"args": {"questions": [{"question": "Deploy to prod?"}]}
			}
		}`), nil)
		if err != nil || !ok {
			t.Fatalf("ReadHook = %+v, %v, %v", ev, ok, err)
		}
		if ev.Kind != spec.NeedsInput || ev.Reason != "question: Deploy to prod?" {
			t.Errorf("unexpected event: %+v", ev)
		}
	})

	t.Run("Stop is TurnEnd", func(t *testing.T) {
		t.Parallel()
		ev, ok, err := a.ReadHook(t.Context(), []byte(`{
			"hookEventName": "Stop",
			"conversationId": "sess-1",
			"terminationReason": "NO_TOOL_CALL",
			"fullyIdle": true
		}`), nil)
		if err != nil || !ok || ev.Kind != spec.TurnEnd || ev.Canceled || ev.Name != "Stop:NO_TOOL_CALL" {
			t.Errorf("Stop = %+v, %v, %v", ev, ok, err)
		}
	})

	t.Run("Stop USER_CANCELED sets Canceled", func(t *testing.T) {
		t.Parallel()
		ev, ok, err := a.ReadHook(t.Context(), []byte(`{
			"hookEventName": "Stop",
			"conversationId": "sess-1",
			"terminationReason": "USER_CANCELED",
			"fullyIdle": true
		}`), nil)
		if err != nil || !ok || ev.Kind != spec.TurnEnd || !ev.Canceled || ev.Name != "Stop:USER_CANCELED" {
			t.Errorf("Stop USER_CANCELED = %+v, %v, %v", ev, ok, err)
		}
	})

	t.Run("PostInvocation is dropped", func(t *testing.T) {
		t.Parallel()
		ev, ok, err := a.ReadHook(t.Context(), []byte(`{"hookEventName": "PostInvocation", "conversationId": "sess-1"}`), nil)
		if err != nil || ok || ev.Name != "PostInvocation" {
			t.Errorf("PostInvocation = %+v, %v, %v", ev, ok, err)
		}
	})
}

func TestReplies(t *testing.T) {
	t.Parallel()
	var a agy.Agy

	if !a.Tells(spec.Event{Kind: spec.SessionStart}) {
		t.Errorf("expected Tells on SessionStart")
	}
	if !a.Tells(spec.Event{Kind: spec.Working, Submitted: true}) {
		t.Errorf("expected Tells on Submitted")
	}
	if a.Tells(spec.Event{Kind: spec.Working}) {
		t.Errorf("did not expect Tells on plain Working")
	}

	out, err := a.TellReply(spec.Event{Kind: spec.SessionStart}, "hello roster")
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

	if empty := string(a.EmptyReply(spec.Event{Name: "Stop:NO_TOOL_CALL", Kind: spec.TurnEnd})); empty != "{}" {
		t.Errorf("EmptyReply(Stop) = %q, want {}", empty)
	}
	if empty := string(a.EmptyReply(spec.Event{Name: "PreToolUse:ask_question", Kind: spec.NeedsInput})); empty != `{"decision":"allow"}` {
		t.Errorf("EmptyReply(ask_question) = %q, want allow", empty)
	}
	if empty := a.EmptyReply(spec.Event{Name: "PreToolUse:run_command", Kind: spec.Working}); empty != nil {
		t.Errorf("EmptyReply(PreToolUse:run_command) = %q, want nil", empty)
	}
}

// Outside tmux, and for a payload that does not parse, a hook must not print
// "{}" for a tool call: agy reads that as deny.
func TestEmptyReplyOutsideTmux(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, payload, want string
		wantErr             bool
	}{
		{"tool call", `{"hookEventName":"PreToolUse","toolCall":{"name":"run_command"}}`, "", false},
		{"question", `{"hookEventName":"PreToolUse","toolCall":{"name":"ask_question"}}`, `{"decision":"allow"}`, false},
		{"other event", `{"hookEventName":"PostToolUse","toolCall":{"name":"run_command"}}`, "{}", false},
		{"dropped event", `{"hookEventName":"PostInvocation"}`, "{}", false},
		{"broken payload", `{"hookEventName":"PreToolUse",`, "", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			var got string
			e := &agent.Env{
				Registry: spec.NewRegistry(agy.Agy{}),
				Reply:    func(b []byte) { got += string(b) },
			}
			if err := e.Hook(context.Background(), agy.Agy{}, []byte(c.payload)); (err != nil) != c.wantErr {
				t.Errorf("Hook error = %v, want an error: %v", err, c.wantErr)
			}
			if got != c.want {
				t.Errorf("reply = %q, want %q", got, c.want)
			}
		})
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
		Tmux: s.Client, Registry: spec.NewRegistry(agy.Agy{}), Pane: pane,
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

// A Stop whose fullyIdle is false awaits the background tasks that are not
// daemons: agy wakes the agent when they end. Daemons leave it fully idle.
// A Stop without fullyIdle reads the transcript: a run_command started as
// a task that is no daemon, with no word of its end, still runs. A
// recurring schedule that is no daemon keeps fullyIdle false but never
// ends: alone, it is no wait.
// Stop normalizes agy's running commands, one-shot timers, and recurring
// schedules into ActiveJobs, while only commands and timers set Awaits.
func TestStopActiveJobs(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "transcript.jsonl")
	lines := []string{
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","tool_calls":[{"name":"run_command","args":{"CommandLine":"make gate","IsDaemon":false}},{"name":"schedule","args":{"CronExpression":"*/5 * * * *","IsDaemon":false,"Prompt":"check ci"}}]}`,
		`{"step_index":2,"source":"SYSTEM","type":"RUN_COMMAND","status":"DONE","content":"Tool is running as a background task with task id: conv/task-1"}`,
		`{"step_index":3,"source":"SYSTEM","type":"SCHEDULE","status":"DONE","content":"Tool is running as a background task with task id: conv/task-2"}`,
		`{"step_index":4,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","content":"Waiting."}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(map[string]any{"hookEventName": "Stop", "transcriptPath": path, "fullyIdle": false})
	if err != nil {
		t.Fatal(err)
	}
	ev, ok, err := agy.Agy{}.ReadHook(t.Context(), raw, nil)
	if err != nil || !ok {
		t.Fatalf("ReadHook = %v, %v", ok, err)
	}
	if ev.Awaits != 1 {
		t.Errorf("Awaits = %d, want 1", ev.Awaits)
	}
	want := []spec.ActiveJob{
		{ID: "conv/task-1", Kind: spec.JobKindShell, Source: spec.JobSourceNative, Summary: "make gate", Awaits: true},
		{ID: "conv/task-2", Kind: spec.JobKindCron, Source: spec.JobSourceNative, Summary: "check ci", Schedule: "*/5 * * * *"},
	}
	if !slices.Equal(ev.ActiveJobs, want) {
		t.Errorf("ActiveJobs = %+v, want %+v", ev.ActiveJobs, want)
	}
}

// transcript.jsonl writes each tool argument as a JSON-encoded string:
// callOf unwraps CommandLine, Prompt, and CronExpression with arg.
func TestStopActiveJobsEncodedArgs(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "transcript.jsonl")
	lines := []string{
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","tool_calls":[` +
			`{"name":"run_command","args":{"CommandLine":"\"make gate\\necho done\"","IsDaemon":"false"}},` +
			`{"name":"schedule","args":{"CronExpression":"\"*/5 * * * *\"","IsDaemon":"false","Prompt":"\"check ci\\nsecond line\""}},` +
			`{"name":"schedule","args":{"CronExpression":"\"\"","DurationSeconds":"60","IsDaemon":"false","Prompt":"\"look again\\ndetails\""}}` +
			`]}`,
		`{"step_index":2,"source":"SYSTEM","type":"RUN_COMMAND","status":"DONE","content":"Tool is running as a background task with task id: conv/task-1"}`,
		`{"step_index":3,"source":"SYSTEM","type":"SCHEDULE","status":"DONE","content":"Tool is running as a background task with task id: conv/task-2"}`,
		`{"step_index":4,"source":"SYSTEM","type":"SCHEDULE","status":"DONE","content":"Tool is running as a background task with task id: conv/task-3"}`,
		`{"step_index":5,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","content":"Waiting."}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(map[string]any{"hookEventName": "Stop", "transcriptPath": path, "fullyIdle": false})
	if err != nil {
		t.Fatal(err)
	}
	ev, ok, err := agy.Agy{}.ReadHook(t.Context(), raw, nil)
	if err != nil || !ok {
		t.Fatalf("ReadHook = %v, %v", ok, err)
	}
	if ev.Awaits != 2 {
		t.Errorf("Awaits = %d, want 2", ev.Awaits)
	}
	want := []spec.ActiveJob{
		{ID: "conv/task-1", Kind: spec.JobKindShell, Source: spec.JobSourceNative, Summary: "make gate", Awaits: true},
		{ID: "conv/task-2", Kind: spec.JobKindCron, Source: spec.JobSourceNative, Summary: "check ci", Schedule: "*/5 * * * *"},
		{ID: "conv/task-3", Kind: spec.JobKindTimer, Source: spec.JobSourceNative, Summary: "look again", Schedule: "60s", Awaits: true},
	}
	if !slices.Equal(ev.ActiveJobs, want) {
		t.Errorf("ActiveJobs = %+v, want %+v", ev.ActiveJobs, want)
	}
}

func TestStopAwaitsTasks(t *testing.T) {
	t.Parallel()
	const (
		session  = "11111111-2222-4333-8444-555555555555"
		start    = `{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","tool_calls":[{"name":"run_command","args":{"CommandLine":"make gate","IsDaemon":%s,"WaitMsBeforeAsync":500}}]}`
		running  = `{"step_index":2,"source":"MODEL","type":"GENERIC","status":"RUNNING","content":"Created At: 2026-12-10T17:18:13+02:00\nTool is running as a background task with task id: ` + session + `/task-2\nTask Description: make gate"}`
		answered = `{"step_index":3,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","content":"waiting"}`
		cron     = `{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","tool_calls":[{"name":"schedule","args":{"CronExpression":"*/1 * * * *","IsDaemon":false,"Prompt":"tick"}}]}`
		timer    = `{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","tool_calls":[{"name":"schedule","args":{"DurationSeconds":60,"IsDaemon":false,"Prompt":"look again"}}]}`
		both     = `{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","tool_calls":[{"name":"schedule","args":{"CronExpression":"*/1 * * * *","IsDaemon":false,"Prompt":"tick"}},{"name":"run_command","args":{"CommandLine":"make gate","IsDaemon":false}}]}`
		running3 = `{"step_index":3,"source":"MODEL","type":"GENERIC","status":"RUNNING","content":"Tool is running as a background task with task id: ` + session + `/task-3\nTask Description: make gate"}`
		tick     = `{"step_index":5,"source":"SYSTEM","type":"SYSTEM_MESSAGE","status":"DONE","content":"<SYSTEM_MESSAGE>\n[Message] sender=` + session + `/task-2 priority=MESSAGE_PRIORITY_HIGH content=tick (iteration 1)\n</SYSTEM_MESSAGE>"}`
		inPlace  = `{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","tool_calls":[{"name":"run_command","args":{"CommandLine":"ls","IsDaemon":false}},{"name":"schedule","args":{"CronExpression":"*/5 * * * *","IsDaemon":false,"Prompt":"tick"}}]}`
		lsDone   = `{"step_index":2,"source":"MODEL","type":"GENERIC","status":"DONE","content":"Created At: 2026-12-10T17:18:13+02:00\nCompleted At: 2026-12-10T17:18:13+02:00\nCommand exited with code 0.\n\nCommand output: README.md"}`
		cron3    = `{"step_index":4,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","tool_calls":[{"name":"schedule","args":{"CronExpression":"*/5 * * * *","IsDaemon":false,"Prompt":"tick"}}]}`
		cronRuns = `{"step_index":5,"source":"MODEL","type":"GENERIC","status":"RUNNING","content":"Tool is running as a background task with task id: ` + session + `/task-5\nTask Description: Cron: */5 * * * *, Prompt: tick"}`
		fired    = `{"step_index":6,"source":"SYSTEM","type":"SYSTEM_MESSAGE","status":"DONE","content":"<SYSTEM_MESSAGE>\n[Message] timestamp=2026-12-10T15:55:43Z sender=` + session + `/task-2 priority=MESSAGE_PRIORITY_HIGH content=look again\n</SYSTEM_MESSAGE>"}`
		kill     = `{"step_index":6,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","tool_calls":[{"name":"edit_file","args":{}},{"name":"manage_task","args":{"Action":"kill","TaskId":"` + session + `/task-2"}}]}`
		edited   = `{"step_index":7,"source":"MODEL","type":"GENERIC","status":"DONE","content":"Made 2 replacements"}`
		killed   = `{"step_index":8,"source":"MODEL","type":"GENERIC","status":"DONE","content":"Created At: 2026-12-08T14:25:47+02:00\nCompleted At: 2026-12-08T14:25:48+02:00\nTask \"` + session + `/task-2\" cancelled."}`
		finished = `{"step_index":4,"source":"SYSTEM","type":"SYSTEM_MESSAGE","status":"DONE","content":"<SYSTEM_MESSAGE>\n[Message] sender=` + session + `/task-2 priority=MESSAGE_PRIORITY_HIGH content=Task id \"` + session + `/task-2\" finished with result:\nCommand exited with code 0."}`
	)
	var a agy.Agy
	dir := t.TempDir()
	for _, c := range []struct {
		name      string
		fullyIdle string // the field as the Stop carries it; "" for none
		lines     []string
		want      bool
	}{
		{"not fully idle", `false`, nil, true},
		{"fully idle", `true`, nil, false},
		{"fully idle beside a daemon", `true`, []string{strings.Replace(start, "%s", "true", 1), running, answered}, false},
		{"a task runs", "", []string{strings.Replace(start, "%s", "false", 1), running, answered}, true},
		{"a task runs, args as strings", "", []string{strings.Replace(strings.Replace(start, "%s", `"false"`, 1), `"WaitMsBeforeAsync":500`, `"WaitMsBeforeAsync":"500"`, 1), running, answered}, true},
		{"a task ended", "", []string{strings.Replace(start, "%s", "false", 1), running, answered, finished}, false},
		{"a daemon runs", "", []string{strings.Replace(start, "%s", "true", 1), running, answered}, false},
		{"not fully idle beside a recurring schedule", `false`, []string{cron, running, answered, tick}, false},
		{"not fully idle, a recurring schedule and a task", `false`, []string{both, running, running3, answered}, true},
		{"not fully idle beside a one-shot timer", `false`, []string{timer, running, answered}, true},
		{"a recurring schedule runs", "", []string{cron, running, answered}, false},
		{"a command done in place beside a recurring schedule", `false`, []string{inPlace, lsDone, running3, answered}, false},
		{"a fired timer beside a recurring schedule", `false`, []string{timer, running, answered, cron3, cronRuns, answered, fired}, false},
		{"a cancelled task beside a recurring schedule", `false`, []string{strings.Replace(start, "%s", "false", 1), running, answered, cron3, cronRuns, answered, kill, edited, killed}, false},
		{"no transcript", "", nil, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			transcript := ""
			if c.lines != nil {
				transcript = filepath.Join(dir, strings.ReplaceAll(c.name, " ", "-")+".jsonl")
				if err := os.WriteFile(transcript, []byte(strings.Join(c.lines, "\n")+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			payload := map[string]any{"hookEventName": "Stop", "conversationId": session, "transcriptPath": transcript, "terminationReason": "NO_TOOL_CALL"}
			if c.fullyIdle != "" {
				payload["fullyIdle"] = c.fullyIdle == "true"
			}
			raw, err := json.Marshal(payload)
			if err != nil {
				t.Fatal(err)
			}
			ev, ok, err := a.ReadHook(t.Context(), raw, nil)
			if err != nil || !ok {
				t.Fatalf("ReadHook = %+v, %v, %v", ev, ok, err)
			}
			if ev.Kind != spec.TurnEnd || (ev.Awaits > 0) != c.want {
				t.Errorf("Kind %v, Awaits %v; want a turn end, Awaits %v", ev.Kind, ev.Awaits, c.want)
			}
		})
	}
}

// Long-lived tasks started before the last 1 MiB of a large transcript
// (recurring schedules, daemons, and kill calls whose PLANNER_RESPONSE sits
// before the tail boundary) are still tracked accurately.
func TestStopTasksPastTail(t *testing.T) {
	t.Parallel()
	const session = "11111111-2222-4333-8444-555555555555"
	// >1 MiB of filler lines so earlier steps fall past contextTail.
	padLine := `{"step_index":10,"source":"SYSTEM","type":"GENERIC","status":"DONE","content":"` + strings.Repeat("x", 64<<10) + `"}`
	padding := make([]string, 18) // ~1.125 MiB
	for i := range padding {
		padding[i] = padLine
	}
	padBlock := strings.Join(padding, "\n")

	t.Run("recurring schedule before tail is not misclassified as awaited task", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "transcript_full.jsonl")
		lines := []string{
			`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","tool_calls":[{"name":"schedule","args":{"CronExpression":"*/5 * * * *","IsDaemon":false,"Prompt":"check ci"}}]}`,
			`{"step_index":2,"source":"SYSTEM","type":"SCHEDULE","status":"DONE","content":"Tool is running as a background task with task id: ` + session + `/cron-1"}`,
			padBlock,
			`{"step_index":50,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","content":"Still watching."}`,
		}
		if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(map[string]any{"hookEventName": "Stop", "conversationId": session, "transcriptPath": path, "fullyIdle": false})
		if err != nil {
			t.Fatal(err)
		}
		ev, ok, err := agy.Agy{}.ReadHook(t.Context(), raw, nil)
		if err != nil || !ok {
			t.Fatalf("ReadHook = %+v, %v, %v", ev, ok, err)
		}
		if ev.Awaits != 0 {
			t.Errorf("Awaits = %d, want 0 (jobs=%+v)", ev.Awaits, ev.ActiveJobs)
		}
		want := []spec.ActiveJob{
			{ID: session + "/cron-1", Kind: spec.JobKindCron, Source: spec.JobSourceNative, Summary: "check ci", Schedule: "*/5 * * * *"},
		}
		if !slices.Equal(ev.ActiveJobs, want) {
			t.Errorf("ActiveJobs = %+v, want %+v", ev.ActiveJobs, want)
		}
	})

	t.Run("daemon and cancel straddling tail boundary keep their call kinds", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "transcript_full.jsonl")
		// bigStep (>1 MiB) sits between the PLANNER_RESPONSE and its daemon and
		// cancel results, pushing the calls past the 1 MiB tail boundary.
		bigStep := `{"step_index":4,"source":"SYSTEM","type":"GENERIC","status":"DONE","content":"` + strings.Repeat("y", (1<<20)+1024) + `"}`
		lines := []string{
			// Start an awaited task early in the transcript.
			`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","tool_calls":[{"name":"run_command","args":{"CommandLine":"make test","IsDaemon":false}}]}`,
			`{"step_index":2,"source":"SYSTEM","type":"RUN_COMMAND","status":"DONE","content":"Tool is running as a background task with task id: ` + session + `/cmd-1"}`,
			`{"step_index":3,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","tool_calls":[{"name":"read_file","args":{}},{"name":"run_command","args":{"CommandLine":"dev-server","IsDaemon":true}},{"name":"manage_task","args":{"Action":"kill","TaskId":"` + session + `/cmd-1"}}]}`,
			bigStep,
			`{"step_index":5,"source":"SYSTEM","type":"RUN_COMMAND","status":"DONE","content":"Tool is running as a background task with task id: ` + session + `/daemon-1"}`,
			`{"step_index":6,"source":"SYSTEM","type":"GENERIC","status":"DONE","content":"Task \"` + session + `/cmd-1\" cancelled."}`,
			`{"step_index":7,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","content":"Done."}`,
		}
		if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(map[string]any{"hookEventName": "Stop", "conversationId": session, "transcriptPath": path})
		if err != nil {
			t.Fatal(err)
		}
		ev, ok, err := agy.Agy{}.ReadHook(t.Context(), raw, nil)
		if err != nil || !ok {
			t.Fatalf("ReadHook = %+v, %v, %v", ev, ok, err)
		}
		if ev.Awaits != 0 || len(ev.ActiveJobs) != 0 {
			t.Errorf("Awaits = %d, ActiveJobs = %+v; want 0 and empty", ev.Awaits, ev.ActiveJobs)
		}
	})

	t.Run("expired one-shot timer before tail does not linger beside a live cron", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "transcript_full.jsonl")
		lines := []string{
			`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-10T10:00:00Z","tool_calls":[{"name":"schedule","args":{"DurationSeconds":90,"TimerCondition":"any","Prompt":"check progress"}}]}`,
			`{"step_index":2,"source":"SYSTEM","type":"SCHEDULE","status":"DONE","created_at":"2026-12-10T10:00:01Z","content":"Tool is running as a background task with task id: ` + session + `/timer-1"}`,
			`{"step_index":3,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-10T10:00:05Z","tool_calls":[{"name":"schedule","args":{"CronExpression":"*/5 * * * *","IsDaemon":false,"Prompt":"check ci"}}]}`,
			`{"step_index":4,"source":"SYSTEM","type":"SCHEDULE","status":"DONE","created_at":"2026-12-10T10:00:06Z","content":"Tool is running as a background task with task id: ` + session + `/cron-1"}`,
			padBlock,
			`{"step_index":49,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-10T10:04:50Z","content":"status?"}`,
			`{"step_index":50,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-10T10:05:00Z","content":"Still watching."}`,
		}
		if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(map[string]any{"hookEventName": "Stop", "conversationId": session, "transcriptPath": path, "fullyIdle": false})
		if err != nil {
			t.Fatal(err)
		}
		ev, ok, err := agy.Agy{}.ReadHook(t.Context(), raw, nil)
		if err != nil || !ok {
			t.Fatalf("ReadHook = %+v, %v, %v", ev, ok, err)
		}
		if ev.Awaits != 0 {
			t.Errorf("Awaits = %d, want 0 (jobs=%+v)", ev.Awaits, ev.ActiveJobs)
		}
		want := []spec.ActiveJob{
			{ID: session + "/cron-1", Kind: spec.JobKindCron, Source: spec.JobSourceNative, Summary: "check ci", Schedule: "*/5 * * * *"},
		}
		if !slices.Equal(ev.ActiveJobs, want) {
			t.Errorf("ActiveJobs = %+v, want %+v", ev.ActiveJobs, want)
		}
	})
}

// agy's turn that a task's end wakes starts with the last prompt again
// (PreInvocation, invocationNum 0): no person wrote it. A prompt typed in
// has its USER_INPUT step in the transcript before the hook; the wake's
// transcript still ends at the answer before.
func TestPreInvocationWake(t *testing.T) {
	t.Parallel()
	const (
		session = "11111111-2222-4333-8444-555555555555"
		typed   = `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","content":"make the gate"}`
		call    = `{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","tool_calls":[{"name":"run_command","args":{"CommandLine":"make gate","IsDaemon":false}}]}`
		running = `{"step_index":2,"source":"MODEL","type":"GENERIC","status":"RUNNING","content":"Tool is running as a background task with task id: ` + session + `/task-2"}`
		waiting = `{"step_index":3,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","content":"waiting"}`
	)
	var a agy.Agy
	dir := t.TempDir()
	for _, c := range []struct {
		name  string
		lines []string
		want  bool
	}{
		{"a prompt typed in", []string{typed}, false},
		{"the same prompt typed in again", []string{typed, call, running, waiting, typed}, false},
		{"a task's end wakes the agent", []string{typed, call, running, waiting}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			transcript := filepath.Join(dir, strings.ReplaceAll(c.name, " ", "-")+".jsonl")
			if err := os.WriteFile(transcript, []byte(strings.Join(c.lines, "\n")+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(map[string]any{
				"hookEventName": "PreInvocation", "conversationId": session, "transcriptPath": transcript,
				"invocationNum": 0, "lastUserInput": "make the gate",
			})
			if err != nil {
				t.Fatal(err)
			}
			ev, ok, err := a.ReadHook(t.Context(), raw, nil)
			if err != nil || !ok || !ev.Submitted {
				t.Fatalf("ReadHook = %+v, %v, %v; want a submitted prompt", ev, ok, err)
			}
			if ev.Delivered != c.want {
				t.Errorf("Delivered %v, want %v", ev.Delivered, c.want)
			}
		})
	}
}

// Two tmux servers sharing XDG_RUNTIME_DIR: a sweep on server B must not
// delete a >1-minute-old agy endpoint file belonging to a live session on
// server A, while still pruning a stale endpoint file owned by server B.
func TestSweepOnOtherServerKeepsLiveEndpoint(t *testing.T) {
	t.Parallel()
	srvA := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	srvB := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-b"})

	sharedRuntime := t.TempDir()
	paneA := srvA.Display(t, "proj-a:0.0", "#{pane_id}")
	pidA := srvA.Display(t, paneA, "#{pid}")
	paneB := srvB.Display(t, "proj-b:0.0", "#{pane_id}")
	pidB := srvB.Display(t, paneB, "#{pid}")

	const (
		sessionA = "11111111-2222-4333-8444-555555555555"
		sessionB = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	)

	envA := func(k string) string {
		switch k {
		case "XDG_RUNTIME_DIR":
			return sharedRuntime
		case "TMUX":
			return srvA.Socket + "," + pidA + ",0"
		case "ANTIGRAVITY_LS_ADDRESS":
			return "127.0.0.1:41234"
		case "ANTIGRAVITY_CSRF_TOKEN":
			return "tok-a"
		}
		return ""
	}
	envB := func(k string) string {
		switch k {
		case "XDG_RUNTIME_DIR":
			return sharedRuntime
		case "TMUX":
			return srvB.Socket + "," + pidB + ",0"
		}
		return ""
	}

	eA := &agent.Env{
		Tmux:     srvA.Client,
		Core:     &attention.Core{Tmux: srvA.Client},
		Registry: spec.NewRegistry(agy.Agy{}),
		Pane:     paneA,
		LockPath: filepath.Join(srvA.RuntimeDir, "lock"),
		Nested:   func([]string, int) bool { return false },
		Git:      func(context.Context, string) (git.Head, error) { return git.Head{}, git.ErrNotARepo },
		Getenv:   envA,
	}
	dir := t.TempDir()
	payloadA, err := json.Marshal(map[string]string{
		"hookEventName":  "SessionStart",
		"conversationId": sessionA,
		"transcriptPath": filepath.Join(dir, "transcript.jsonl"),
		"cwd":            dir,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := eA.Hook(t.Context(), agy.Agy{}, payloadA); err != nil {
		t.Fatalf("Hook on server A: %v", err)
	}

	runtimeSubdir := store.RuntimeDir(envB)
	fileA := filepath.Join(runtimeSubdir, "agy-ls-"+sessionA+".json")
	if _, err := os.Stat(fileA); err != nil {
		t.Fatalf("server A endpoint file missing after Hook: %v", err)
	}

	// Age server A's endpoint file past the 1-minute grace window.
	old := time.Now().Add(-2 * time.Minute)
	if err := os.Chtimes(fileA, old, old); err != nil {
		t.Fatal(err)
	}

	// Also plant an old stale endpoint file owned by server B (not live on B).
	fileBStale := filepath.Join(runtimeSubdir, "agy-ls-"+sessionB+".json")
	staleContent := `{"addr":"127.0.0.1:41235","token":"tok-b","server_pid":` + pidB + `}`
	if err := os.WriteFile(fileBStale, []byte(staleContent), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(fileBStale, old, old); err != nil {
		t.Fatal(err)
	}

	eB := &agent.Env{
		Tmux:     srvB.Client,
		Core:     &attention.Core{Tmux: srvB.Client},
		Registry: spec.NewRegistry(agy.Agy{}),
		LockPath: filepath.Join(srvB.RuntimeDir, "lock"),
		Getenv:   envB,
	}
	if err := eB.SweepAgents(t.Context()); err != nil {
		t.Fatalf("SweepAgents on server B: %v", err)
	}

	if _, err := os.Stat(fileA); err != nil {
		t.Errorf("server B sweep deleted live server A endpoint file: %v", err)
	}
	if _, err := os.Stat(fileBStale); !os.IsNotExist(err) {
		t.Errorf("server B sweep did not prune its own stale endpoint file (err=%v)", err)
	}
}
