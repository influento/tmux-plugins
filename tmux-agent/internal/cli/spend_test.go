package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

const (
	spendA   = "aaaaaaaa-1111-4222-8333-444444444444"
	spendB   = "bbbbbbbb-1111-4222-8333-444444444444"
	spendRun = "cccccccc-1111-4222-8333-444444444444"

	opus   = "claude-opus-5-5"   // a million tokens: 4 in, 5 and 8 written, 0.20 read, 20 out
	sonnet = "claude-sonnet-5-5" // 2 in, 2.50 and 4 written, 0.10 read, 10 out
)

// spendCall is a model call's line; w5 and w1 are its cache writes for five
// minutes and for an hour.
type spendCall struct {
	at            string
	id, model     string
	in, w5, w1, r int
	out           int
}

func (c spendCall) line() string {
	return fmt.Sprintf(`{"type":"assistant","timestamp":"2026-01-05T%sZ","effort":"high","message":{"id":%q,"model":%q,"usage":{"input_tokens":%d,"cache_creation_input_tokens":%d,"cache_creation":{"ephemeral_5m_input_tokens":%d,"ephemeral_1h_input_tokens":%d},"cache_read_input_tokens":%d,"output_tokens":%d}}}`,
		c.at, c.id, c.model, c.in, c.w5+c.w1, c.w5, c.w1, c.r, c.out)
}

// spendApp is an app with no session yet.
func spendApp(t *testing.T) (*app, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	env := map[string]string{"HOME": t.TempDir(), "XDG_STATE_HOME": t.TempDir(), "XDG_RUNTIME_DIR": t.TempDir()}
	var stdout, stderr bytes.Buffer
	return newApp("test", &stdout, &stderr, func(k string) string { return env[k] }), &stdout, &stderr
}

// spendSession writes the transcript of a session in cwd.
func spendSession(t *testing.T, a *app, session, cwd, title string, calls ...spendCall) {
	t.Helper()
	lines := []string{fmt.Sprintf(`{"type":"user","cwd":%q,"entrypoint":"cli","message":{"content":%q}}`, cwd, title)}
	for _, c := range calls {
		lines = append(lines, c.line())
	}
	writeHistory(t, filepath.Join(a.getenv("HOME"), ".claude", "projects", "-work-proj-a", session+".jsonl"), lines)
}

func spendSubagent(t *testing.T, a *app, session, id string, calls ...spendCall) {
	t.Helper()
	dir := filepath.Join(a.getenv("HOME"), ".claude", "projects", "-work-proj-a", session, "subagents")
	lines := []string{`{"type":"user","timestamp":"2026-01-05T10:00:30Z","message":{"content":"look"}}`}
	for _, c := range calls {
		lines = append(lines, c.line())
	}
	p := filepath.Join(dir, "agent-"+id)
	writeHistory(t, p+".jsonl", lines)
	writeHistory(t, p+".meta.json", []string{`{"agentType":"Explore","finished":true}`})
}

func writeHistory(t *testing.T, path string, lines []string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// report runs `tokens args... --json` into v.
func report(t *testing.T, a *app, stdout, stderr *bytes.Buffer, v any, args ...string) {
	t.Helper()
	stdout.Reset()
	if code := a.tokenReport(append(args, "--since", "all", "--json"), tokensNow); code != 0 {
		t.Fatalf("tokens %v: exit %d: %s", args, code, stderr)
	}
	if err := json.Unmarshal(stdout.Bytes(), v); err != nil {
		t.Fatalf("tokens %v: %v in %s", args, err, stdout)
	}
}

type spenderRow struct {
	Session    string  `json:"session"`
	Input      int64   `json:"input"`
	CacheWrite int64   `json:"cache_write"`
	CacheRead  int64   `json:"cache_read"`
	Output     int64   `json:"output"`
	USD        float64 `json:"usd"`
	Unpriced   int64   `json:"unpriced_tokens"`
	Share      float64 `json:"share"`
	Hit        float64 `json:"cache_hit"`
	Calls      int     `json:"calls"`
	Mean       int64   `json:"context_mean"`
	P90        int64   `json:"context_p90"`
	Parts      struct {
		Reads     float64 `json:"reads"`
		Writes    float64 `json:"writes"`
		Output    float64 `json:"output"`
		Subagents float64 `json:"subagents"`
		Runs      float64 `json:"runs"`
	} `json:"of_cost"`
	Idle struct {
		Returns int     `json:"returns"`
		Tokens  int64   `json:"tokens"`
		USD     float64 `json:"usd"`
	} `json:"idle"`
}

// The first session's cost, 1.931 dollars: 0.82 and 0.96 of its own calls,
// 0.11 of its subagent and 0.041 of the claude -p run in its scratchpad.
func TestTokensSpenders(t *testing.T) {
	t.Parallel()
	a, stdout, stderr := spendApp(t)
	spendSession(t, a, spendB, "/work/proj-b", "read all",
		spendCall{at: "10:00:00", id: "b1", model: opus, r: 1_000_000},
		spendCall{at: "10:01:00", id: "b2", model: "model-x", in: 100, out: 400})
	spendSession(t, a, spendA, "/work/proj-a", "fix the build",
		spendCall{at: "10:00:00", id: "a1", model: opus, w1: 100_000, out: 1000},
		spendCall{at: "12:00:00", id: "a2", model: opus, w1: 120_000})
	spendSubagent(t, a, spendA, "s1", spendCall{at: "10:00:31", id: "s1", model: opus, w5: 20_000, out: 500})
	spendSession(t, a, spendRun, "/tmp/claude-1000/-work-proj-a/"+spendA+"/scratchpad", "check it",
		spendCall{at: "10:10:00", id: "r1", model: sonnet, w1: 10_000, out: 100})

	var got struct {
		Rows     []spenderRow `json:"rows"`
		USD      float64      `json:"usd"`
		Unpriced int64        `json:"unpriced_tokens"`
	}
	report(t, a, stdout, stderr, &got, "spenders")
	if len(got.Rows) != 2 {
		t.Fatalf("%d rows, want 2: %s", len(got.Rows), stdout)
	}
	near := func(name string, got, want float64) {
		t.Helper()
		if math.Abs(got-want) > 1e-6 {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
	}
	first, second := got.Rows[0], got.Rows[1]
	if first.Session != spendA || second.Session != spendB {
		t.Errorf("order: %s, %s", first.Session, second.Session)
	}
	if first.Input != 0 || first.CacheWrite != 250_000 || first.CacheRead != 0 || first.Output != 1600 ||
		first.Calls != 2 || first.Mean != 110_000 || first.P90 != 120_000 || first.Unpriced != 0 {
		t.Errorf("first: %+v", first)
	}
	near("usd", first.USD, 1.931)
	near("share", first.Share, 1.931/2.131)
	near("reads", first.Parts.Reads, 0)
	near("writes", first.Parts.Writes, 1.9/1.931)
	near("output", first.Parts.Output, 0.031/1.931)
	near("subagents", first.Parts.Subagents, 0.11/1.931)
	near("runs", first.Parts.Runs, 0.041/1.931)
	if first.Idle.Returns != 1 || first.Idle.Tokens != 100_000 {
		t.Errorf("idle: %+v", first.Idle)
	}
	near("idle usd", first.Idle.USD, 0.8)
	if second.CacheRead != 1_000_000 || second.Unpriced != 500 || second.Calls != 2 || second.Idle.Returns != 0 {
		t.Errorf("second: %+v", second)
	}
	near("second usd", second.USD, 0.2)
	near("second reads", second.Parts.Reads, 1)
	near("first hit", first.Hit, 0)
	near("second hit", second.Hit, 0.9999) // 1M read of 1M and 100 in
	near("total usd", got.USD, 2.131)
	if got.Unpriced != 500 {
		t.Errorf("unpriced = %d, want 500", got.Unpriced)
	}
}

// Claude Code gives some sessions a scratchpad with no session id in its
// path: a run in it counts for the session whose transcript names it. The
// session was read by a tmux-agent that kept no scratchpads, and got its
// second one from a resume between two reports.
func TestTokensRunInShortScratchpad(t *testing.T) {
	t.Parallel()
	a, stdout, stderr := spendApp(t)
	transcript := filepath.Join(a.getenv("HOME"), ".claude", "projects", "-work-proj-a", spendA+".jsonl")
	environment := func(n int) string {
		return fmt.Sprintf(`{"type":"attachment","cwd":"/work/proj-a","attachment":{"type":"environment","snapshot":"{\"scratchpadDirectory\":\"/tmp/claude-1000/s/%d/scratchpad\"}"}}`, n)
	}
	first := spendCall{at: "10:00:00", id: "a1", model: opus, out: 1000}
	lines := []string{`{"type":"user","cwd":"/work/proj-a","entrypoint":"cli","message":{"content":"go"}}`, environment(1), first.line()}
	writeHistory(t, transcript, lines)
	fi, err := os.Stat(transcript)
	if err != nil {
		t.Fatal(err)
	}
	old := store.Usage{Agent: "claude", Session: spendA, Transcript: transcript, Cwd: "/work/proj-a", Offset: fi.Size(), Version: store.UsageCalls}
	old.Add(time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC), opus, "high", store.Tokens{Output: 1000})
	if err := a.env.Store.SaveUsage(old); err != nil {
		t.Fatal(err)
	}
	// What each session's row counts, its runs' output with its own.
	check := func(want map[string]int64) {
		t.Helper()
		var got struct {
			Rows []spenderRow `json:"rows"`
		}
		report(t, a, stdout, stderr, &got, "spenders")
		output := map[string]int64{}
		for _, r := range got.Rows {
			output[r.Session] = r.Output
		}
		if !maps.Equal(output, want) {
			t.Errorf("output by session = %v, want %v", output, want)
		}
	}

	spendSession(t, a, spendRun, "/tmp/claude-1000/s/1/scratchpad/runs/x", "check it",
		spendCall{at: "10:10:00", id: "r1", model: sonnet, out: 100})
	spendSession(t, a, spendB, "/tmp/claude-1000/s/2/scratchpad", "check again",
		spendCall{at: "10:20:00", id: "b1", model: sonnet, out: 10})
	check(map[string]int64{spendA: 1100, spendB: 10}) // no session named the second one yet

	writeHistory(t, transcript, append(lines, environment(2)))
	check(map[string]int64{spendA: 1110})
}

// A day's one idle return, of five calls after a gap: one after 59 minutes,
// one that came back to a warm cache and one after a compaction are none,
// nor is a subagent's.
func TestTokensIdle(t *testing.T) {
	t.Parallel()
	a, stdout, stderr := spendApp(t)
	spendSession(t, a, spendA, "/work/proj-a", "fix the build",
		spendCall{at: "01:00:00", id: "a1", model: opus, w1: 100_000},
		spendCall{at: "01:59:00", id: "a2", model: opus, w1: 100_000},           // 59 minutes
		spendCall{at: "03:00:00", id: "a3", model: opus, w1: 110_000},           // 61 minutes
		spendCall{at: "05:00:00", id: "a4", model: opus, w1: 1_000, r: 110_000}, // warm
		spendCall{at: "08:00:00", id: "a5", model: opus, w1: 20_000})            // compacted
	spendSubagent(t, a, spendA, "s1",
		spendCall{at: "10:00:31", id: "s1", model: opus, w5: 100_000},
		spendCall{at: "12:00:31", id: "s2", model: opus, w5: 100_000})

	type agg struct {
		Key     string  `json:"key"`
		Returns int     `json:"returns"`
		Tokens  int64   `json:"tokens"`
		USD     float64 `json:"usd"`
		Share   float64 `json:"share"`
		P50     float64 `json:"usd_p50"`
		Worst   float64 `json:"usd_max"`
	}
	var got struct {
		Rows    []agg `json:"rows"`
		Total   agg   `json:"total"`
		Returns []struct {
			Session string    `json:"session"`
			At      time.Time `json:"at"`
			Gap     int64     `json:"gap_seconds"`
			Context int64     `json:"context"`
			Tokens  int64     `json:"tokens"`
			USD     float64   `json:"usd"`
		} `json:"returns"`
	}
	// the cost of the day: 331k written for an hour, 110k read, 200k written
	// for five minutes
	const cost = 331_000*8e-6 + 110_000*0.2e-6 + 200_000*5e-6
	for _, by := range []string{"day", "session"} {
		report(t, a, stdout, stderr, &got, "idle", "--by", by)
		if len(got.Returns) != 1 || len(got.Rows) != 1 {
			t.Fatalf("by %s: %d returns in %d rows, want 1 in 1: %s", by, len(got.Returns), len(got.Rows), stdout)
		}
		r := got.Returns[0]
		if r.Session != spendA || r.Gap != 3660 || r.Context != 100_000 || r.Tokens != 100_000 ||
			!r.At.Equal(time.Date(2026, 1, 5, 3, 0, 0, 0, time.UTC)) || math.Abs(r.USD-0.8) > 1e-9 {
			t.Errorf("by %s: return = %+v", by, r)
		}
		for _, row := range []agg{got.Rows[0], got.Total} {
			if row.Returns != 1 || row.Tokens != 100_000 || math.Abs(row.USD-0.8) > 1e-9 || math.Abs(row.Share-0.8/cost) > 1e-9 ||
				math.Abs(row.P50-0.8) > 1e-9 || math.Abs(row.Worst-0.8) > 1e-9 {
				t.Errorf("by %s: %+v, want share %v", by, row, 0.8/cost)
			}
		}
	}
}
