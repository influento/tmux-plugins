package claude

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
)

// jsonLines writes v as one JSON line each.
func jsonLines(t *testing.T, vs ...any) string {
	t.Helper()
	var b strings.Builder
	for _, v := range vs {
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(data)
		b.WriteByte('\n')
	}
	return b.String()
}

func userLine(at, content string) map[string]any {
	return map[string]any{
		"type": "user", "timestamp": at, "isSidechain": true,
		"message": map[string]any{"role": "user", "content": content},
	}
}

func assistantLine(at, id string, usage map[string]any, blocks ...map[string]any) map[string]any {
	return map[string]any{
		"type": "assistant", "timestamp": at, "isSidechain": true, "effort": "medium", "perTurnEffort": "medium",
		"message": map[string]any{"id": id, "model": "model-a", "role": "assistant", "content": blocks, "usage": usage},
	}
}

func usage(in, write, read, out int) map[string]any {
	return map[string]any{"input_tokens": in, "cache_creation_input_tokens": write, "cache_read_input_tokens": read, "output_tokens": out}
}

// A history: the prompt first, one model call written as two lines (its
// usage counts once), a request blob without a time, a handback.
func sampleHistory(t *testing.T) string {
	t.Helper()
	return jsonLines(t,
		userLine("2026-11-12T03:15:37.545Z", "Check the build in proj-a."),
		map[string]any{"type": "api-request-blob", "message": map[string]any{"content": "big"}},
		assistantLine("2026-11-12T03:15:38.000Z", "m1", usage(2, 100, 1000, 10),
			map[string]any{"type": "text", "text": "Looking."}),
		assistantLine("2026-11-12T03:15:38.100Z", "m1", usage(2, 100, 1000, 10),
			map[string]any{"type": "tool_use", "name": "Bash", "input": map[string]any{"command": "make"}}),
		userLine("2026-11-12T03:15:40.000Z", "tool result"),
		assistantLine("2026-11-12T03:15:44.643Z", "m2", usage(1, 50, 2000, 20),
			map[string]any{"type": "tool_use", "name": "SubagentHandback", "input": map[string]any{"message": "The build passes."}}),
	)
}

func TestReadHistory(t *testing.T) {
	h, err := readHistory(strings.NewReader(sampleHistory(t)), map[string]bool{})
	if err != nil {
		t.Fatal(err)
	}
	if h.prompt != "Check the build in proj-a." || h.result != "The build passes." || h.model != "model-a" || h.effort != "medium" {
		t.Errorf("prompt %q, result %q, model %q, effort %q", h.prompt, h.result, h.model, h.effort)
	}
	if want := (agent.Tokens{Input: 3, CacheWrite: 150, CacheRead: 3000, Output: 30}); h.tokens != want {
		t.Errorf("tokens = %+v, want %+v (each message once)", h.tokens, want)
	}
	if got := h.last.Sub(h.first); got != 7098*time.Millisecond {
		t.Errorf("time = %v, want 7.098s", got)
	}
}

// The first part of a history is added to an empty one: nothing is lost.
func TestHistoryAddToEmpty(t *testing.T) {
	part := history{
		prompt: "Look.", result: "Found it.", model: "model-a", effort: "medium",
		first:  time.Date(2026, 11, 12, 3, 15, 37, 0, time.UTC),
		last:   time.Date(2026, 11, 12, 3, 15, 44, 0, time.UTC),
		tokens: agent.Tokens{Input: 1, CacheWrite: 2, CacheRead: 3, Output: 4, CacheWrite1h: 5}.AsLong(),
	}
	var h history
	h.add(part)
	if h != part {
		t.Errorf("history = %+v, want %+v", h, part)
	}
}

// Before SubagentHandback, a subagent's result was its last text.
func TestReadHistoryResultIsLastText(t *testing.T) {
	h, err := readHistory(strings.NewReader(jsonLines(t,
		userLine("2026-11-12T03:15:37Z", "Look."),
		assistantLine("2026-11-12T03:15:38Z", "m1", usage(1, 1, 1, 1), map[string]any{"type": "text", "text": "First."}),
		assistantLine("2026-11-12T03:15:39Z", "m2", usage(1, 1, 1, 1), map[string]any{"type": "text", "text": "Found it."},
			map[string]any{"type": "text", "text": "  "}),
	)), map[string]bool{})
	if err != nil || h.result != "Found it." {
		t.Errorf("result = %q (%v), want the last text", h.result, err)
	}
}

// subagentFiles writes a session's subagent folder: a meta file and,
// unless history is "", a history.
func subagentFiles(t *testing.T, transcript, id string, m map[string]any, history string) string {
	t.Helper()
	dir := subagentsDir(transcript)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "agent-"+id+".meta.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "agent-"+id+".jsonl")
	if history != "" {
		if err := os.WriteFile(p, []byte(history), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

func TestReadSubagentOutcomes(t *testing.T) {
	transcript := filepath.Join(t.TempDir(), "projects", "-src-proj-a", "11111111-2222-4333-8444-555555555555.jsonl")
	hist := sampleHistory(t)
	base := map[string]any{"agentType": "Explore", "description": "probe", "spawnDepth": 2}
	with := func(k string) map[string]any {
		m := map[string]any{"agentType": "Explore", "description": "probe", "spawnDepth": 2}
		if k != "" {
			m[k] = true
		}
		return m
	}
	subagentFiles(t, transcript, "a1", with("finished"), hist)
	subagentFiles(t, transcript, "a2", with("stoppedByUser"), hist)
	subagentFiles(t, transcript, "a3", base, hist)
	stale := subagentFiles(t, transcript, "a4", base, hist)
	old := time.Now().Add(-2 * staleAfter)
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}
	subagentFiles(t, transcript, "a5", with("finished"), "") // its history deleted

	ids, err := Claude{}.SubagentIDs(transcript)
	if err != nil || !slices.Equal(ids, []string{"a1", "a2", "a3", "a4", "a5"}) {
		t.Fatalf("ids = %v (%v)", ids, err)
	}
	for _, c := range []struct {
		id      string
		outcome agent.Outcome
		read    bool // the history was read
	}{
		{"a1", agent.OutcomeDone, true},
		{"a2", agent.OutcomeStopped, true},
		{"a3", "", false}, // it runs
		{"a4", agent.OutcomeUnknown, true},
		{"a5", agent.OutcomeDone, false},
	} {
		t.Run(c.id, func(t *testing.T) {
			sub, err := Claude{}.ReadSubagent(transcript, c.id)
			if err != nil {
				t.Fatal(err)
			}
			if sub.Outcome != c.outcome || sub.Type != "Explore" || sub.Description != "probe" || sub.Depth != 2 {
				t.Errorf("subagent = %+v, want outcome %q", sub, c.outcome)
			}
			if read := sub.Result != "" && sub.Tokens != nil; read != c.read {
				t.Errorf("history read = %v, want %v", read, c.read)
			}
		})
	}
}

// A subagent that ran across a /clear: its history up to the /clear in
// the old session, under a meta that never says it ended; the rest in the
// new session. Read from the old session it is one subagent; read from
// the new one it is elsewhere. A third session with only a copy of its
// meta reads no history.
func TestReadSubagentAcrossClear(t *testing.T) {
	project := filepath.Join(t.TempDir(), "projects", "-src-proj-a")
	const oldID, newID, copyID = "11111111-2222-4333-8444-555555555555", "22222222-2222-4333-8444-555555555555", "33333333-2222-4333-8444-555555555555"
	oldT, newT, copyT := filepath.Join(project, oldID+".jsonl"), filepath.Join(project, newID+".jsonl"), filepath.Join(project, copyID+".jsonl")
	m := map[string]any{"agentType": "Explore", "description": "probe", "spawnDepth": 1}
	first := subagentFiles(t, oldT, "a1", m, jsonLines(t,
		userLine("2026-11-12T03:15:37Z", "Check the build in proj-a."),
		assistantLine("2026-11-12T03:15:38Z", "m1", usage(1, 10, 100, 5), map[string]any{"type": "text", "text": "Waiting on make."}),
	))
	before := time.Now().Add(-time.Minute)
	if err := os.Chtimes(first, before, before); err != nil {
		t.Fatal(err)
	}
	done := map[string]any{"agentType": "Explore", "description": "probe", "spawnDepth": 1, "finished": true}
	subagentFiles(t, newT, "a1", done, jsonLines(t,
		userLine("2026-11-12T03:20:00Z", "make ended"),
		assistantLine("2026-11-12T03:20:01Z", "m2", usage(2, 20, 200, 7),
			map[string]any{"type": "tool_use", "name": "SubagentHandback", "input": map[string]any{"message": "The build passes."}}),
	))
	subagentFiles(t, copyT, "a1", done, "")

	sub, err := Claude{}.ReadSubagent(oldT, "a1")
	if err != nil {
		t.Fatal(err)
	}
	wantTokens := agent.Tokens{Input: 3, CacheWrite: 30, CacheRead: 300, Output: 12}
	if sub.Outcome != agent.OutcomeDone || sub.Prompt != "Check the build in proj-a." || sub.Result != "The build passes." ||
		sub.Tokens == nil || *sub.Tokens != wantTokens || sub.Elsewhere != "" ||
		!sub.Started.Equal(time.Date(2026, 11, 12, 3, 15, 37, 0, time.UTC)) || !sub.Ended.Equal(time.Date(2026, 11, 12, 3, 20, 1, 0, time.UTC)) {
		t.Errorf("from the old session: %+v tokens %+v", sub, sub.Tokens)
	}
	if sub, err := (Claude{}).ReadSubagent(newT, "a1"); err != nil || sub.Elsewhere != oldID || sub.Outcome != "" || sub.Tokens != nil {
		t.Errorf("from the new session: %+v (%v), want elsewhere %s", sub, err, oldID)
	}
	if sub, err := (Claude{}).ReadSubagent(copyT, "a1"); err != nil || sub.Outcome != agent.OutcomeDone || sub.Tokens != nil || sub.Elsewhere != "" {
		t.Errorf("from the meta's copy: %+v (%v), want done with no history", sub, err)
	}
}

func TestSubagentSessions(t *testing.T) {
	home := t.TempDir()
	const sid = "11111111-2222-4333-8444-555555555555"
	transcript := filepath.Join(home, ".claude", "projects", "-src-proj-a", sid+".jsonl")
	subagentFiles(t, transcript, "a1", map[string]any{"finished": true}, "")
	env := map[string]string{"HOME": home}
	got, err := Claude{}.SubagentSessions(func(k string) string { return env[k] })
	if err != nil || len(got) != 1 || got[0] != (agent.SessionFiles{Session: sid, Transcript: transcript}) {
		t.Errorf("sessions = %+v (%v)", got, err)
	}
	env["CLAUDE_CONFIG_DIR"] = filepath.Join(home, "elsewhere")
	if got, err := (Claude{}).SubagentSessions(func(k string) string { return env[k] }); err != nil || len(got) != 0 {
		t.Errorf("with CLAUDE_CONFIG_DIR elsewhere: %+v (%v)", got, err)
	}
}

func TestWatchedFiles(t *testing.T) {
	t.Parallel()
	if got := (Claude{}).WatchedFiles(""); got != nil {
		t.Errorf("WatchedFiles(\"\") = %q, want nil", got)
	}
	transcript := filepath.Join(t.TempDir(), "projects", "-src-proj-a", "11111111-2222-4333-8444-555555555555.jsonl")
	dir := subagentsDir(transcript)
	workflows := filepath.Join(dir, "workflows")

	if got, want := (Claude{}).WatchedFiles(transcript), []string{dir, workflows}; !slices.Equal(got, want) {
		t.Errorf("without workflows dir: WatchedFiles = %q, want %q", got, want)
	}

	wfA, wfB := filepath.Join(workflows, "wf-a"), filepath.Join(workflows, "wf-b")
	for _, d := range []string{wfA, wfB} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(workflows, "note.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, want := (Claude{}).WatchedFiles(transcript), []string{dir, workflows, wfA, wfB}; !slices.Equal(got, want) {
		t.Errorf("with workflow dirs: WatchedFiles = %q, want %q", got, want)
	}
}
