package claude

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/internal/adapter"
)

func handoffTranscript(t *testing.T, lines ...string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func cacheCall(ts string, long, short int) string {
	return `{"type":"assistant","timestamp":"` + ts + `","message":{"model":"claude-opus-5-5","id":"m","usage":{"input_tokens":1,"cache_read_input_tokens":100,"cache_creation":{"ephemeral_1h_input_tokens":` +
		strconv.Itoa(long) + `,"ephemeral_5m_input_tokens":` + strconv.Itoa(short) + `}}}}`
}

func TestCacheExpiry(t *testing.T) {
	at := func(s string) time.Time { v, _ := time.Parse(time.RFC3339, s); return v }
	for _, tc := range []struct {
		name        string
		lines       []string
		last, until string
		short, ok   bool
	}{
		{"an hour", []string{cacheCall("2026-01-01T10:00:00Z", 5, 0)}, "2026-01-01T10:00:00Z", "2026-01-01T11:00:00Z", false, true},
		{"five minutes", []string{cacheCall("2026-01-01T10:00:00Z", 0, 5)}, "2026-01-01T10:00:00Z", "2026-01-01T10:05:00Z", true, true},
		{
			"a read takes an earlier write's time",
			[]string{cacheCall("2026-01-01T09:00:00Z", 5, 0), cacheCall("2026-01-01T10:00:00Z", 0, 0)},
			"2026-01-01T10:00:00Z", "2026-01-01T11:00:00Z", false, true,
		},
		{
			"a subagent's call does not count",
			[]string{
				cacheCall("2026-01-01T10:00:00Z", 5, 0),
				strings.Replace(cacheCall("2026-01-01T10:30:00Z", 0, 5), `"type":"assistant"`, `"type":"assistant","isSidechain":true`, 1),
			},
			"2026-01-01T10:00:00Z", "2026-01-01T11:00:00Z", false, true,
		},
		{"no call", []string{`{"type":"user","message":{"content":"hi"}}`}, "", "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			last, until, short, ok := Claude{}.CacheExpiry(handoffTranscript(t, tc.lines...))
			if ok != tc.ok || short != tc.short || (ok && (!last.Equal(at(tc.last)) || !until.Equal(at(tc.until)))) {
				t.Errorf("CacheExpiry = %v %v %v %v, want %s %s %v %v", last, until, short, ok, tc.last, tc.until, tc.short, tc.ok)
			}
		})
	}
}

func apiRequest(ts string) string {
	return `{"type":"api-request","id":"r","timestamp":"` + ts + `","querySource":"repl_main_thread"}`
}

// The cache's hour counts from the request of the call, which can come
// minutes before its line, written when the answer ends.
func TestCacheExpiryFromRequest(t *testing.T) {
	t.Parallel()
	at := func(s string) time.Time { v, _ := time.Parse(time.RFC3339, s); return v }
	for _, tc := range []struct {
		name  string
		lines []string
		until string
	}{
		{"the request's time", []string{apiRequest("2026-01-01T12:00:00Z"), cacheCall("2026-01-01T12:00:40Z", 5, 0)}, "2026-01-01T13:00:00Z"},
		{
			"an answer of two lines",
			[]string{apiRequest("2026-01-01T12:00:00Z"), cacheCall("2026-01-01T12:00:20Z", 5, 0), cacheCall("2026-01-01T12:00:40Z", 5, 0)},
			"2026-01-01T13:00:00Z",
		},
		{
			"an earlier call's request is not the last call's",
			[]string{
				apiRequest("2026-01-01T11:00:00Z"),
				strings.Replace(cacheCall("2026-01-01T11:00:10Z", 5, 0), `"id":"m"`, `"id":"m0"`, 1),
				cacheCall("2026-01-01T12:00:40Z", 5, 0),
			},
			"2026-01-01T13:00:40Z",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, until, _, ok := Claude{}.CacheExpiry(handoffTranscript(t, tc.lines...))
			if !ok || !until.Equal(at(tc.until)) {
				t.Errorf("expiry = %v %v, want %s", until, ok, tc.until)
			}
		})
	}
}

// The turn's last call is written once a call comes after all that came to
// the agent by the turn's end.
func TestLastCallWritten(t *testing.T) {
	user := func(ts, more, content string) string {
		return `{"type":"user",` + more + `"timestamp":"2026-01-01T` + ts + `Z","message":{"content":` + content + `}}`
	}
	call := cacheCall("2026-01-01T10:00:00Z", 5, 0)
	prompt := user("11:00:00", "", `"hi"`)
	result := user("11:00:00", "", `[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]`)
	for _, tc := range []struct {
		name  string
		lines []string
		want  bool
	}{
		{"a call last", []string{prompt, call}, true},
		{"a prompt", []string{call, prompt}, false},
		{"a job's prompt", []string{call, user("11:00:00", `"isMeta":true,`, `"go on"`)}, false},
		{"a tool's result", []string{call, result}, false},
		{"a shell command", []string{call, user("11:00:00", "", `"<bash-input>ls</bash-input>"`)}, false},
		{"at the turn's end", []string{call, user("12:00:00", "", `"hi"`)}, false},
		{"after the turn's end", []string{call, user("12:00:01", "", `"<command-name>/model</command-name>"`)}, true},
		{"a Stop hook's feedback", []string{call, user("11:00:00", `"isMeta":true,`, `"Stop hook feedback:\nok"`)}, true},
		{"a compact summary", []string{call, `{"type":"system","subtype":"compact_boundary","timestamp":"2026-01-01T12:00:01Z"}`, user("11:00:00", `"isCompactSummary":true,`, `"This session is being continued"`), user("12:00:01", "", `"<command-name>/compact</command-name>"`)}, true},
		{"a prompt before a compact summary", []string{call, prompt, `{"type":"system","subtype":"compact_boundary","timestamp":"2026-01-01T12:00:01Z"}`, user("11:00:00", `"isCompactSummary":true,`, `"This session is being continued"`)}, false},
		{"a subagent's row", []string{call, user("11:00:00", `"isSidechain":true,`, `"hi"`)}, true},
		{"a subagent's call", []string{call, prompt, strings.Replace(call, `"type":"assistant"`, `"type":"assistant","isSidechain":true`, 1)}, false},
		{"no model's answer", []string{call, prompt, strings.Replace(call, "claude-opus-5-5", "<synthetic>", 1)}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ended := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
			if got := (Claude{}).LastCallWritten(handoffTranscript(t, tc.lines...), ended); got != tc.want {
				t.Errorf("LastCallWritten = %v, want %v", got, tc.want)
			}
		})
	}
}

// A message that the running turn took joined it, the main agent's alone,
// since the time asked.
func TestJoined(t *testing.T) {
	since := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	joined := func(ts, more string) string {
		return `{"type":"attachment",` + more + `"timestamp":"` + ts + `","attachment":{"type":"queued_command","prompt":"hi"}}`
	}
	for _, tc := range []struct {
		name, line string
		want       bool
	}{
		{"joined", joined("2026-01-01T10:00:01Z", ""), true},
		{"at that time", joined("2026-01-01T10:00:00Z", ""), true},
		{"before", joined("2026-01-01T09:59:59Z", ""), false},
		{"a subagent's", joined("2026-01-01T10:00:01Z", `"isSidechain":true,`), false},
		{"another attachment", `{"type":"attachment","timestamp":"2026-01-01T10:00:01Z","attachment":{"type":"hook_success","about":"queued_command"}}`, false},
	} {
		if got := (Claude{}).Joined(handoffTranscript(t, tc.line), since); got != tc.want {
			t.Errorf("%s: Joined = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// A prepared session holds the text whole, as what a hook gave it, and no
// model answered in it.
func TestPrepared(t *testing.T) {
	given := `{"type":"attachment","attachment":{"type":"hook_additional_context","content":["the text"]}}`
	blocked := `{"type":"system","subtype":"informational","content":"blocked by hook"}`
	for _, tc := range []struct {
		name  string
		lines []string
		want  bool
	}{
		{"held", []string{given, blocked}, true},
		{"a model asked", []string{given, `{"type":"assistant","message":{"content":[]}}`}, false},
		{"a part", []string{strings.Replace(given, "the text", "the te", 1)}, false},
		{"more than it", []string{strings.Replace(given, "the text", "the text and more", 1)}, false},
		{"another attachment", []string{strings.Replace(given, "hook_additional_context", "hook_success", 1)}, false},
		{"nothing", nil, false},
	} {
		if got := (Claude{}).Prepared(handoffTranscript(t, tc.lines...), "the text"); got != tc.want {
			t.Errorf("%s: Prepared = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// Claude Code cuts a hook's context over 10,000 characters.
func TestContextMax(t *testing.T) {
	if got := (Claude{}).ContextMax(); got > 10_000 {
		t.Errorf("ContextMax = %d, want 10,000 at most", got)
	}
}

// What a hook prints: a block that drops the prompt, and text beside it.
func TestHookReplies(t *testing.T) {
	hold, err := Claude{}.HoldReply("held")
	if want := `{"decision":"block","reason":"held","hookSpecificOutput":{"hookEventName":"UserPromptSubmit","suppressOriginalPrompt":true}}`; err != nil || string(hold) != want {
		t.Errorf("HoldReply = %s, %v; want %s", hold, err, want)
	}
	tell, err := Claude{}.TellReply(agent.Event{Submitted: true}, "a\nb")
	if want := `{"hookSpecificOutput":{"hookEventName":"UserPromptSubmit","additionalContext":"a\nb"}}`; err != nil || string(tell) != want {
		t.Errorf("TellReply = %s, %v; want %s", tell, err, want)
	}
	tell, err = Claude{}.TellReply(agent.Event{ToolEnd: true}, "a")
	if want := `{"hookSpecificOutput":{"hookEventName":"PostToolUse","additionalContext":"a"}}`; err != nil || string(tell) != want {
		t.Errorf("TellReply after a tool = %s, %v; want %s", tell, err, want)
	}
}

// The box holds a text however it wraps, and nothing else.
func TestInputHolds(t *testing.T) {
	long := "a long prompt that wraps in the box"
	wrapped := strings.Replace(screen("a long prompt that", insert), "❯\u00a0a long prompt that", "❯\u00a0a long prompt that\n  wraps in the box", 1)
	for _, tc := range []struct {
		name, screen, text string
		want               bool
	}{
		{"one line", screen("one more thing", insert), "one more thing", true},
		{"wrapped", wrapped, long, true},
		{"more than it", screen("one more thing, and", insert), "one more thing", false},
		{"a part", screen("one more", insert), "one more thing", false},
		{"a placeholder", screen("\x1b[2mone more thing\x1b[0m", insert), "one more thing", false},
		{"empty", screen("", insert), "", false},
		{"no box", "one more thing\n", "one more thing", false},
	} {
		if got := (Claude{}).InputHolds(tc.screen, tc.text); got != tc.want {
			t.Errorf("%s: InputHolds = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// CarryJobs writes the row Claude Code reads a session's jobs from, after
// the transcript's last row: ids kept, what the Stop cut or lacks from the
// transcript that made them.
func TestCarryJobs(t *testing.T) {
	const day = 24 * 60 * 60 * 1000
	long := strings.Repeat("y", 1500)
	cut := long[:1000] + "… [+500 chars]"
	create := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"CronCreate","input":{"cron":"0 9 * * *","prompt":"` + long + `"}}]}}`
	created := `{"type":"user","timestamp":"2026-01-01T10:00:00Z","toolUseResult":{"id":"aaa","recurring":true,"maxAgeMs":604800000,"nextFireAt":1795968134069.797},"message":{"content":[{"type":"tool_result","tool_use_id":"t1"}]}}`
	failed := `{"type":"user","toolUseResult":"Error: no","message":{"content":[{"type":"tool_result","tool_use_id":"t1","is_error":true}]}}`
	wakeup := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t2","name":"ScheduleWakeup","input":{"delaySeconds":60,"prompt":"` + long + `"}}]}}`
	carried := `{"type":"attachment","attachment":{"type":"session_cron_carry","tasks":[{"id":"bbb","cron":"1 1 * * *","prompt":"p","createdAt":7,"recurring":true,"maxAgeMs":9}],"otherArmed":[{"id":"ccc","cron":"2 2 * * *","prompt":"q","createdAt":8,"recurring":true,"maxAgeMs":10}],"ended":[]}}`
	sidechain := func(line string) string {
		return strings.Replace(line, `{"type"`, `{"isSidechain":true,"type"`, 1)
	}
	job := func(id, cron, prompt string, recurring bool) agent.Job {
		return agent.Job{ID: id, Schedule: cron, Prompt: prompt, Recurring: recurring, Cut: strings.HasSuffix(prompt, "chars]")}
	}
	for _, tc := range []struct {
		name  string
		from  []string
		jobs  []agent.Job
		ended []string
		want  string // the tasks; "" for an error
	}{
		{
			"made here",
			[]string{create, created},
			[]agent.Job{job("aaa", "0 9 * * *", cut, true)},
			nil,
			`[{"id":"aaa","cron":"0 9 * * *","prompt":"` + long + `","createdAt":1767261600000,"recurring":true,"maxAgeMs":604800000}]`,
		},
		{
			"taken over",
			[]string{carried},
			[]agent.Job{job("bbb", "1 1 * * *", "p", true), job("ccc", "2 2 * * *", "q", true)},
			nil,
			`[{"id":"bbb","cron":"1 1 * * *","prompt":"p","createdAt":7,"recurring":true,"maxAgeMs":9},{"id":"ccc","cron":"2 2 * * *","prompt":"q","createdAt":8,"recurring":true,"maxAgeMs":10}]`,
		},
		{
			"unknown",
			[]string{`{}`},
			[]agent.Job{job("ddd", "*/5 1-3,7 * * *", "p", true)},
			nil,
			`[{"id":"ddd","cron":"*/5 1-3,7 * * *","prompt":"p","createdAt":0,"recurring":true,"maxAgeMs":` + strconv.Itoa(30*day) + `}]`,
		},
		{
			"a wakeup",
			[]string{wakeup},
			[]agent.Job{job("eee", "5 10 1 1 *", cut, false)},
			nil,
			`[{"id":"eee","cron":"5 10 1 1 *","prompt":"` + long + `","createdAt":0,"recurring":false}]`,
		},
		{"only ended", []string{`{}`}, nil, []string{"zzz"}, `[]`},
		{"cut, made nowhere", []string{`{}`}, []agent.Job{job("aaa", "0 9 * * *", cut, true)}, nil, ""},
		{"cut, made by a subagent", []string{sidechain(create), sidechain(created)}, []agent.Job{job("aaa", "0 9 * * *", cut, true)}, nil, ""},
		{"cut, a call that failed", []string{create, failed}, []agent.Job{job("aaa", "0 9 * * *", cut, true)}, nil, ""},
		{"no schedule", []string{`{}`}, []agent.Job{job("aaa", "@daily", "p", true)}, nil, ""},
		{"no id", []string{`{}`}, []agent.Job{job("", "0 9 * * *", "p", true)}, nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			to := handoffTranscript(t, `{"type":"attachment","uuid":"u1","sessionId":"s1","cwd":"/proj-a","version":"2.1.332","entrypoint":"sdk-cli","userType":"external","gitBranch":"main"}`,
				`{"type":"custom-title","customTitle":"x","sessionId":"s1"}`)
			err := Claude{}.CarryJobs(handoffTranscript(t, tc.from...), to, tc.jobs, tc.ended)
			b, rerr := os.ReadFile(to)
			if rerr != nil {
				t.Fatal(rerr)
			}
			lines := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
			if tc.want == "" {
				if err == nil || len(lines) != 2 {
					t.Errorf("CarryJobs = %v, %d rows; want an error and no row", err, len(lines)-2)
				}
				return
			}
			if err != nil || len(lines) != 3 {
				t.Fatalf("CarryJobs = %v, %d rows", err, len(lines)-2)
			}
			var row struct {
				Type, ParentUUID, UUID, SessionID, Cwd, Version, Entrypoint, GitBranch string
				Timestamp                                                              time.Time
				Attachment                                                             struct {
					Type  string
					Tasks json.RawMessage
					Ended []string
				}
			}
			if err := json.Unmarshal([]byte(lines[2]), &row); err != nil {
				t.Fatal(err)
			}
			if row.Type != "attachment" || row.ParentUUID != "u1" || row.UUID == "" || row.SessionID != "s1" || row.Cwd != "/proj-a" ||
				row.Version != "2.1.332" || row.Entrypoint != "sdk-cli" || row.GitBranch != "main" || row.Timestamp.IsZero() || row.Attachment.Type != "session_cron_carry" {
				t.Errorf("row = %s", lines[2])
			}
			tasks := string(row.Attachment.Tasks)
			if strings.Contains(tc.want, `"createdAt":0,`) { // now
				tasks = regexp.MustCompile(`"createdAt":1[0-9]{12},`).ReplaceAllString(tasks, `"createdAt":0,`)
			}
			if tasks != tc.want || !strings.Contains(lines[2], `"ended":[`) || !slices.Equal(row.Attachment.Ended, tc.ended) {
				t.Errorf("tasks = %s, ended %v; want %s, %v", tasks, row.Attachment.Ended, tc.want, tc.ended)
			}
		})
	}
	t.Run("nothing to carry", func(t *testing.T) {
		if err := (Claude{}).CarryJobs("/gone", "/gone", nil, nil); err != nil {
			t.Error(err)
		}
	})
}

func TestSameProject(t *testing.T) {
	for dir, want := range map[string]bool{"/src/proj.a/.claude/worktrees/wt1": true, "/src/proj.a": false} {
		if got := (Claude{}).SameProject("/c/projects/-src-proj-a--claude-worktrees-wt1/x.jsonl", dir); got != want {
			t.Errorf("SameProject(%s) = %v, want %v", dir, got, want)
		}
	}
}

// environmentRow is the row Claude Code writes at a process's start, its
// snapshot a JSON text in a string (2.1.335).
func environmentRow(t *testing.T, pad string) string {
	t.Helper()
	snapshot, err := json.Marshal(map[string]string{"workingDirectory": "/work/proj-a", "scratchpadDirectory": pad})
	if err != nil {
		t.Fatal(err)
	}
	type attachment struct {
		Type     string `json:"type"`
		Snapshot string `json:"snapshot"`
	}
	row, err := json.Marshal(struct {
		Type       string     `json:"type"`
		Attachment attachment `json:"attachment"`
	}{"attachment", attachment{"environment", string(snapshot)}})
	if err != nil {
		t.Fatal(err)
	}
	return string(row) + "\n"
}

func TestScratchFiles(t *testing.T) {
	const a = "11111111-2222-4333-8444-555555555555"
	const b = "66666666-7777-4888-9999-aaaaaaaaaaaa"
	pad := "/tmp/claude-1000/-work-proj-a/" + a + "/scratchpad"
	short := "/tmp/claude-1000/s/108509345889/scratchpad"
	transcript := filepath.Join(t.TempDir(), a+".jsonl")
	rows := environmentRow(t, pad) + `{"type":"user","message":{"content":"Scratchpad directory: /tmp/claude-1000/s/2/scratchpad"}}` + "\n" + environmentRow(t, short)
	if err := os.WriteFile(transcript, []byte(rows), 0o600); err != nil {
		t.Fatal(err)
	}
	text := "Drafts: " + pad + "/plan.md → ~/.local/state/handoff/" + a + "/plan.md\n" +
		"Read: `" + pad + "/sub/x.txt`, " + pad + "/plan.md.\n" +
		"other: /tmp/claude-1000/-work-proj-a/" + b + "/scratchpad/y.md and " + pad + "/../../etc/z\n"
	got := Claude{}.ScratchFiles(text, transcript)
	want := []string{pad + "/plan.md", pad + "/sub/x.txt"}
	if !slices.Equal(got, want) {
		t.Errorf("ScratchFiles = %q, want %q", got, want)
	}
	for _, tc := range []struct {
		name, text string
		want       []string
	}{
		{"names in braces", "Drafts: " + pad + "/{a.sh,b.sh} → x", []string{pad + "/a.sh", pad + "/b.sh"}},
		{"a part in braces", "Drafts: `" + pad + "/x{1,2}.sh`.", []string{pad + "/x1.sh", pad + "/x2.sh"}},
		{"a space after the comma", pad + "/sub/{a.sh, b.sh}, and", []string{pad + "/sub/a.sh", pad + "/sub/b.sh"}},
		{"two groups", pad + "/{a,b}{1,2}.", []string{pad + "/a1", pad + "/a2", pad + "/b1", pad + "/b2"}},
		{"names with white space", pad + "/{a b,c}", []string{pad + "/{a b,c}"}},
		{"out of the scratchpad", pad + "/{a.sh,../../../etc/z}", []string{pad + "/a.sh"}},
		{"another session's", strings.ReplaceAll(pad, a, b) + "/{a.sh,b.sh}", nil},
		{"a short scratchpad", "Drafts: " + short + "/fit18.sh → x", []string{short + "/fit18.sh"}},
		{"a short scratchpad in braces", short + "/ab/{a.sh,b.sh}.", []string{short + "/ab/a.sh", short + "/ab/b.sh"}},
		{"another process's short scratchpad", "/tmp/claude-1000/s/2/scratchpad/a.sh", nil},
		{"out of a short scratchpad", short + "/../../9/scratchpad/a.sh", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := (Claude{}).ScratchFiles(tc.text, transcript); !slices.Equal(got, tc.want) {
				t.Errorf("ScratchFiles(%q) = %q, want %q", tc.text, got, tc.want)
			}
		})
	}
}

func TestExpandBracesLimit(t *testing.T) {
	t.Parallel()
	group := func(n int) string {
		items := make([]string, n)
		for i := range items {
			items[i] = strconv.Itoa(i)
		}
		return "{" + strings.Join(items, ",") + "}"
	}
	t.Run("at limit", func(t *testing.T) {
		t.Parallel()
		path := "/pad/" + group(10) + "-" + group(10)
		got := expandBraces(path)
		if len(got) != bracesMax {
			t.Fatalf("expandBraces len=%d, want %d", len(got), bracesMax)
		}
		if got[0] != "/pad/0-0" || got[bracesMax-1] != "/pad/9-9" {
			t.Errorf("expandBraces first=%q last=%q, want /pad/0-0 and /pad/9-9", got[0], got[bracesMax-1])
		}
	})
	t.Run("over limit in single group", func(t *testing.T) {
		t.Parallel()
		path := "/pad/" + group(bracesMax+1)
		if got := expandBraces(path); !slices.Equal(got, []string{path}) {
			t.Errorf("expandBraces = len %d, want unexpanded path", len(got))
		}
	})
	t.Run("over limit across multiple groups", func(t *testing.T) {
		t.Parallel()
		path := "/pad/" + group(10) + group(10) + group(2000)
		if got := expandBraces(path); !slices.Equal(got, []string{path}) {
			t.Errorf("expandBraces = len %d, want unexpanded path", len(got))
		}
	})
}

// Over a usage limit Claude Code answers with a line of its own (shape of
// 2.1.332's, the fields that matter).
func TestUsageLimited(t *testing.T) {
	since := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	limit := func(ts, more string) string {
		return `{"type":"assistant",` + more + `"timestamp":"` + ts + `","message":{"model":"<synthetic>","id":"x","stop_reason":"stop_sequence","content":[{"type":"text","text":"You've hit your 5-hour limit"}]},"error":"rate_limit","isApiErrorMessage":true,"apiErrorStatus":429}`
	}
	answer := `{"type":"assistant","timestamp":"2026-01-01T10:00:02Z","message":{"model":"claude-opus-5-5","id":"m","content":[{"type":"text","text":"hi"}]}}`
	for _, tc := range []struct {
		name  string
		lines []string
		want  bool
	}{
		{"the limit", []string{limit("2026-01-01T10:00:01Z", "")}, true},
		{"before the turn", []string{limit("2026-01-01T09:59:59Z", "")}, false},
		{"an answer after it", []string{limit("2026-01-01T10:00:01Z", ""), answer}, false},
		{"a subagent's", []string{answer, limit("2026-01-01T10:00:03Z", `"isSidechain":true,`)}, false},
		{"an answer", []string{answer}, false},
	} {
		if got := (Claude{}).UsageLimited(handoffTranscript(t, tc.lines...), since); got != tc.want {
			t.Errorf("%s: UsageLimited = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// The preparing run's blocked prompt is the line the moved session shows
// the user: a header that says what it is, then the whole handoff.
func TestPrepareShowsHandoff(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	files := t.TempDir()
	handoff := "## Doing\n\nproj-a: the fix of the parser.\n\n## Next\n\nRun the tests."
	p := agent.Preparation{Session: "s-new", Text: "the context", Handoff: handoff, Dir: t.TempDir(), Files: files}
	if err := (Claude{}).Prepare(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(files, "block.json"))
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Decision string `json:"decision"`
		Reason   string `json:"reason"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	head, body, ok := strings.Cut(out.Reason, "\n\n")
	if out.Decision != "block" || !ok || body != handoff {
		t.Fatalf("block = %q, %q; want a header, a blank line and the whole handoff", out.Decision, out.Reason)
	}
	for _, want := range []string{"auto-handoff", "Not your prompt", "nothing of yours was blocked"} {
		if !strings.Contains(head, want) {
			t.Errorf("header %q lacks %q", head, want)
		}
	}
	if hint := (Claude{}).SessionHint(); !strings.Contains(hint, head) || strings.Contains(hint, "Run the tests") {
		t.Errorf("SessionHint = %q; want it to name the line by its header alone", hint)
	}
}

// The preparing run gets the context from its SessionStart hook: the
// settings register it for that event, and its output names the event.
// Not parallel: Prepare finds claude on the process's PATH.
func TestPrepareStartHook(t *testing.T) {
	bin := t.TempDir()
	stub := "#!/bin/sh\nwhile [ \"$1\" != --settings ]; do shift; done\nprintf '%s' \"$2\" > \"$SETTINGS\"\n"
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(stub), 0o700); err != nil {
		t.Fatal(err)
	}
	path := bin + string(os.PathListSeparator) + os.Getenv("PATH")
	t.Setenv("PATH", path)
	file := filepath.Join(t.TempDir(), "settings")
	p := agent.Preparation{
		Session: "s-new", Text: "the context", Dir: t.TempDir(), Files: t.TempDir(),
		Env: []string{"PATH=" + path, "SETTINGS=" + file},
	}
	if err := (Claude{}).Prepare(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var settings struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(data, &settings); err != nil {
		t.Fatal(err)
	}
	groups := settings.Hooks["SessionStart"]
	if len(groups) != 1 || len(groups[0].Hooks) != 1 {
		t.Fatalf("settings = %s; want one SessionStart hook", data)
	}
	got, err := exec.CommandContext(t.Context(), "sh", "-c", groups[0].Hooks[0].Command).Output()
	if want := `{"hookSpecificOutput":{"hookEventName":"SessionStart","additionalContext":"the context"}}`; err != nil || string(got) != want {
		t.Errorf("SessionStart hook prints %s, %v; want %s", got, err, want)
	}
}

// preparedRows is a session as the preparing run of Claude Code 2.1.335
// leaves it: the start hook's rows, the context, the blocked prompt's line,
// and rows of its own with no uuid.
var preparedRows = []string{
	`{"type":"queue-operation","operation":"enqueue","timestamp":"2026-12-03T10:00:00.100Z","sessionId":"s-new","content":"Moved here by a handoff."}`,
	`{"parentUuid":null,"isSidechain":false,"attachment":{"type":"hook_success","hookName":"SessionStart:startup","hookEvent":"SessionStart","content":"","exitCode":0},"type":"attachment","uuid":"u-hook","timestamp":"2026-12-03T10:00:00.200Z","userType":"external","entrypoint":"sdk-cli","cwd":"/src/proj-a","sessionId":"s-new","version":"2.1.335","gitBranch":"main"}`,
	`{"parentUuid":"u-hook","isSidechain":false,"attachment":{"type":"hook_additional_context","content":["the context"],"hookName":"SessionStart","toolUseID":"SessionStart","hookEvent":"SessionStart"},"type":"attachment","uuid":"u-context","timestamp":"2026-12-03T10:00:00.210Z","userType":"external","entrypoint":"sdk-cli","cwd":"/src/proj-a","sessionId":"s-new","version":"2.1.335","gitBranch":"main"}`,
	`{"parentUuid":"u-context","isSidechain":false,"type":"system","subtype":"informational","content":"UserPromptSubmit operation blocked by hook:\n` + prepareHead + `\n\n## Next\n\nRun the tests.","isMeta":false,"timestamp":"2026-12-03T10:00:00.300Z","uuid":"u-line","level":"warning","preventContinuation":true,"userType":"external","entrypoint":"sdk-cli","cwd":"/src/proj-a","sessionId":"s-new","version":"2.1.335","gitBranch":"main"}`,
	`{"type":"last-prompt","leafUuid":"u-line","sessionId":"s-new"}`,
	`{"type":"cost-state","sessionId":"s-new","totalCostUSD":0}`,
}

// switchTo does to a transcript what Claude Code 2.1.335's /resume does, as
// six moved sessions show: a turn left open, its last row not an
// assistant's, gets a synthetic answer after its last row that is not the
// system's.
func switchTo(t *testing.T, transcript string) {
	t.Helper()
	var lastType, lastOther string
	for _, line := range adapter.TailLines(transcript, handoffTail) {
		var e struct {
			UUID string `json:"uuid"`
			Type string `json:"type"`
		}
		if json.Unmarshal(line, &e) != nil || e.UUID == "" {
			continue
		}
		lastType = e.Type
		if e.Type != "system" {
			lastOther = e.UUID
		}
	}
	if lastType == "assistant" {
		return
	}
	row := `{"parentUuid":"` + lastOther + `","isSidechain":false,"type":"assistant","uuid":"u-switch","message":{"model":"<synthetic>","role":"assistant","content":[{"type":"text","text":"No response requested."}]},"entrypoint":"cli","sessionId":"s-new"}`
	f, err := os.OpenFile(transcript, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString(row + "\n")
	if err := errors.Join(err, f.Close()); err != nil {
		t.Fatal(err)
	}
}

// A resume shows the rows on the parentUuid chain that ends at the
// transcript's last row: the moved session's must pass the blocked
// prompt's line, so that a resume shows the handoff, and the context.
func TestPrepareKeepsLineOnChain(t *testing.T) {
	bin := t.TempDir()
	stub := "#!/bin/sh\ncat \"$ROWS\" > \"$TRANSCRIPT\"\n"
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(stub), 0o700); err != nil {
		t.Fatal(err)
	}
	rows := handoffTranscript(t, preparedRows...)
	transcript := filepath.Join(t.TempDir(), "s-new.jsonl")
	p := agent.Preparation{
		Session: "s-new", Text: "the context", Handoff: "## Next\n\nRun the tests.", Dir: t.TempDir(), Files: t.TempDir(), Transcript: transcript,
		Env: []string{"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"), "ROWS=" + rows, "TRANSCRIPT=" + transcript},
	}
	t.Setenv("PATH", p.Env[0][len("PATH="):])
	if err := (Claude{}).Prepare(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	if !(Claude{}).Prepared(transcript, "the context") {
		t.Error("Prepared = false; want the session prepared, no model asked")
	}
	switchTo(t, transcript)
	data, err := os.ReadFile(transcript)
	if err != nil {
		t.Fatal(err)
	}
	parent := map[string]string{}
	last := ""
	for line := range strings.Lines(string(data)) {
		var e struct {
			UUID   string `json:"uuid"`
			Parent string `json:"parentUuid"`
		}
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("row %q: %v", line, err)
		}
		if e.UUID != "" {
			parent[e.UUID], last = e.Parent, e.UUID
		}
	}
	var chain []string
	for id := last; id != "" && len(chain) <= len(parent); id = parent[id] {
		chain = append(chain, id)
	}
	if !slices.Contains(chain, "u-line") || !slices.Contains(chain, "u-context") {
		t.Errorf("chain from the last row = %v; want it to pass u-line and u-context", chain)
	}
}

// The preparing run must not take the pane's name: Claude Code registers
// a print run under its --name as a live agent, and a peer's message to
// that name then finds two. The new session still carries the name, in
// the rows --name writes, so the pane's agent keeps it after the switch.
// Not parallel: Prepare finds claude on the process's PATH.
func TestPrepareNamesSession(t *testing.T) {
	bin := t.TempDir()
	stub := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$ARGS\"\ncat \"$ROWS\" > \"$TRANSCRIPT\"\n"
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(stub), 0o700); err != nil {
		t.Fatal(err)
	}
	args := filepath.Join(t.TempDir(), "args")
	transcript := filepath.Join(t.TempDir(), "s-new.jsonl")
	p := agent.Preparation{
		Session: "s-new", Text: "the context", Handoff: "## Next\n\nRun the tests.", Name: "proj-a-claude",
		Dir: t.TempDir(), Files: t.TempDir(), Transcript: transcript,
		Env: []string{"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"), "ARGS=" + args, "ROWS=" + handoffTranscript(t, preparedRows...), "TRANSCRIPT=" + transcript},
	}
	t.Setenv("PATH", p.Env[0][len("PATH="):])
	if err := (Claude{}).Prepare(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(args)
	if err != nil {
		t.Fatal(err)
	}
	for arg := range strings.Lines(string(got)) {
		if arg = strings.TrimSpace(arg); arg == "--name" || arg == "-n" || strings.HasPrefix(arg, "--name=") {
			t.Errorf("claude got %q; want no name: it would register under it", arg)
		}
	}
	data, err := os.ReadFile(transcript)
	if err != nil {
		t.Fatal(err)
	}
	named := map[string]int{}
	for line := range strings.Lines(string(data)) {
		var e struct {
			Type      string `json:"type"`
			Title     string `json:"customTitle"`
			AgentName string `json:"agentName"`
			Session   string `json:"sessionId"`
		}
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("row %q: %v", line, err)
		}
		if e.Session == "s-new" && (e.Type == "custom-title" && e.Title == p.Name || e.Type == "agent-name" && e.AgentName == p.Name) {
			named[e.Type]++
		}
	}
	if named["custom-title"] != 1 || named["agent-name"] != 1 {
		t.Errorf("rows that name the session = %v; want one custom-title and one agent-name of %q", named, p.Name)
	}
}

// A canceled run takes what it started with it. The child holds a fifo
// open: the fifo's end tells that the child is gone.
// Not parallel: Prepare finds claude on the process's PATH.
func TestPrepareCancelKillsChildren(t *testing.T) {
	bin := t.TempDir()
	stub := "#!/bin/sh\nexec 3>\"$HOLD\"\nsleep 60 &\necho $! >&3\nwait\n"
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(stub), 0o700); err != nil {
		t.Fatal(err)
	}
	hold := filepath.Join(t.TempDir(), "hold")
	if err := syscall.Mkfifo(hold, 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := os.OpenFile(hold, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	w, err := os.OpenFile(hold, os.O_WRONLY, 0) // no end before the child has it open
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close() }()

	path := bin + string(os.PathListSeparator) + os.Getenv("PATH")
	t.Setenv("PATH", path)
	p := agent.Preparation{Session: "s-new", Dir: t.TempDir(), Files: t.TempDir(), Env: []string{"PATH=" + path, "HOLD=" + hold}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- (Claude{}).Prepare(ctx, p) }()

	if err := r.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	out := bufio.NewReader(r)
	line, err := out.ReadString('\n')
	if err != nil {
		t.Fatalf("the run started no child: %v", err)
	}
	child, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := <-done; err == nil {
		t.Error("Prepare = nil; want the canceled run's error")
	}
	if err := r.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := out.ReadByte(); !errors.Is(err, io.EOF) {
		_ = syscall.Kill(child, syscall.SIGKILL)
		t.Errorf("the run's child outlives the canceled run: %v", err)
	}
}
