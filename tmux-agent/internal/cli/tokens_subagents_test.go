package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// subagentHistory writes a subagent's history, and the meta file beside it,
// in folder of the session of tokensApp, last written an hour and more ago
// unless its meta says it finished.
func subagentHistory(t *testing.T, a *app, folder, id, meta string, lines ...string) {
	t.Helper()
	dir := filepath.Join(a.getenv("HOME"), ".claude", "projects", "-work-proj-a", tokensSession, folder)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "agent-"+id)
	if err := os.WriteFile(p+".meta.json", []byte(meta), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p+".jsonl", []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(p+".jsonl", old, old); err != nil {
		t.Fatal(err)
	}
}

const (
	subPrompt = `{"type":"user","timestamp":"2026-01-05T11:00:00Z","message":{"content":"look"}}`
	subCall   = `{"type":"assistant","timestamp":"2026-01-05T11:00:01Z","message":{"id":"s1","model":"model-a","usage":{"input_tokens":1,"cache_creation_input_tokens":10,"cache_read_input_tokens":100,"output_tokens":5}}}`
	subMore   = `{"type":"user","timestamp":"2026-01-05T12:00:00Z","message":{"content":"go on"}}`
	subAgain  = `{"type":"assistant","timestamp":"2026-01-05T12:00:01Z","message":{"id":"s2","model":"model-a","usage":{"input_tokens":2,"cache_creation_input_tokens":20,"cache_read_input_tokens":200,"output_tokens":7}}}`
	parentM2  = `{"type":"assistant","timestamp":"2026-01-05T10:01:09Z","isSidechain":true,"message":{"id":"m2","model":"model-a","usage":{"input_tokens":2,"cache_creation_input_tokens":0,"cache_read_input_tokens":21000,"output_tokens":100}}}`

	// mainFresh, mainRead and mainOut are what tokensApp's transcript holds.
	mainFresh, mainRead, mainOut = 1005, 41000, 500
)

// wantTokens runs a report and compares its total.
func wantTokens(t *testing.T, a *app, stdout, stderr interface {
	String() string
	Reset()
}, fresh, read, out int64,
) {
	t.Helper()
	stdout.Reset()
	if code := a.tokenReport([]string{"--since", "all", "--json"}, tokensNow); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	var r struct {
		Total struct {
			Input      int64 `json:"input"`
			CacheWrite int64 `json:"cache_write"`
			CacheRead  int64 `json:"cache_read"`
			Output     int64 `json:"output"`
		} `json:"total"`
	}
	if err := json.Unmarshal([]byte(stdout.String()), &r); err != nil {
		t.Fatal(err)
	}
	if g := r.Total; g.Input+g.CacheWrite != fresh || g.CacheRead != read || g.Output != out {
		t.Errorf("fresh %d, read %d, output %d; want %d, %d, %d", g.Input+g.CacheWrite, g.CacheRead, g.Output, fresh, read, out)
	}
}

// A report counts the subagents whose files no hook and no earlier pass
// read: those of a claude -p run.
func TestTokensReadsSubagents(t *testing.T) {
	t.Parallel()
	a, stdout, stderr := tokensApp(t)
	subagentHistory(t, a, "subagents", "a1", `{"agentType":"Explore","finished":true}`, subPrompt, subCall)
	wantTokens(t, a, stdout, stderr, mainFresh+11, mainRead+100, mainOut+5)
}

// A subagent that its agent sends a message to once it ended goes on in the
// same files: its later calls count too.
func TestTokensSubagentResumed(t *testing.T) {
	t.Parallel()
	a, stdout, stderr := tokensApp(t)
	const done = `{"agentType":"Explore","finished":true}`
	subagentHistory(t, a, "subagents", "a1", done, subPrompt, subCall)
	wantTokens(t, a, stdout, stderr, mainFresh+11, mainRead+100, mainOut+5)
	subagentHistory(t, a, "subagents", "a1", done, subPrompt, subCall, subMore, subAgain)
	wantTokens(t, a, stdout, stderr, mainFresh+33, mainRead+300, mainOut+12)
}

// A fork's history starts with the call of its parent that made it, which
// counts for the parent alone.
func TestTokensFork(t *testing.T) {
	t.Parallel()
	a, stdout, stderr := tokensApp(t)
	subagentHistory(t, a, "subagents", "a1", `{"agentType":"fork","finished":true}`,
		`{"type":"fork-context-ref","agentId":"a1"}`, parentM2, subPrompt, subCall)
	wantTokens(t, a, stdout, stderr, mainFresh+11, mainRead+100, mainOut+5)
}

// A workflow's subagents have their files in a folder of their own, and a
// meta file that never says they finished.
func TestTokensWorkflowSubagent(t *testing.T) {
	t.Parallel()
	a, stdout, stderr := tokensApp(t)
	subagentHistory(t, a, "subagents/workflows/wf_1", "a1", `{"agentType":"workflow-subagent"}`, subPrompt, subCall)
	wantTokens(t, a, stdout, stderr, mainFresh+11, mainRead+100, mainOut+5)
}
