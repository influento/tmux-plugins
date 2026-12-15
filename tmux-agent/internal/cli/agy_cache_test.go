package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

const (
	agyOther = "dddddddd-1111-4222-8333-444444444444"
	neon     = "gemini-4-neon-medium" // a million tokens: 3 in, 0.15 read, 15 out
	carbon   = "gemini-4-carbon-medium"
)

// agyCall is a PLANNER_RESPONSE line of agy's transcript.
type agyCall struct {
	at        time.Time
	model     string
	in, cache int
}

// agyTranscript writes an agy session's transcript and returns its path.
func agyTranscript(t *testing.T, a *app, session string, calls ...agyCall) string {
	t.Helper()
	p := filepath.Join(a.getenv("HOME"), ".gemini", "antigravity-cli", "brain", session, ".system_generated", "logs", "transcript.jsonl")
	lines := []string{fmt.Sprintf(`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":%q,"content":"<USER_REQUEST>\nfix the gate\n</USER_REQUEST>"}`,
		calls[0].at.UTC().Format(time.RFC3339Nano))}
	for i, c := range calls {
		lines = append(lines, fmt.Sprintf(`{"step_index":%d,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":%q,"model":%q,"input_tokens":%d,"cache_read_tokens":%d,"output_tokens":500}`,
			i+1, c.at.UTC().Format(time.RFC3339Nano), c.model, c.in, c.cache))
	}
	writeHistory(t, p, lines)
	return p
}

// dashJSON runs `dashboard --json` into v, its tmux pointed at no server.
func dashJSON(t *testing.T, a *app, stdout, stderr *bytes.Buffer, v any) {
	t.Helper()
	a.tmux.Socket = filepath.Join(t.TempDir(), "none")
	stdout.Reset()
	if code := a.dashboard([]string{"--json"}, nil); code != 0 {
		t.Fatalf("dashboard: exit %d: %s", code, stderr)
	}
	if err := json.Unmarshal(stdout.Bytes(), v); err != nil {
		t.Fatalf("dashboard: %v in %s", err, stdout)
	}
}

type gapSpan struct {
	Name    string `json:"name"`
	Returns int    `json:"returns"`
	Kept    int    `json:"kept"`
}

type dashCache struct {
	Workflow struct {
		Idle struct {
			Returns int `json:"returns"`
		} `json:"idle"`
	} `json:"workflow"`
	CacheLife []struct {
		Agent string    `json:"agent"`
		Gaps  []gapSpan `json:"gaps"`
	} `json:"cache_life"`
}

// agyGaps are the agent's spans of gaps in the dashboard; nil without.
func (d dashCache) agyGaps() []gapSpan {
	for _, c := range d.CacheLife {
		if c.Agent == "agy" {
			return c.Gaps
		}
	}
	return nil
}

// agy writes no cache: a return to a cold cache reads the context again as
// plain input, at the model's input price. One that reads it from the cache
// is none.
func TestTokensAgyIdle(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name      string
		in, cache int
		returns   int
	}{
		{"from_scratch", 120_000, 0, 1},
		{"from_cache", 5_000, 115_000, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			a, stdout, stderr := spendApp(t)
			agyTranscript(t, a, agySession,
				agyCall{at: start, model: neon, in: 120_000},
				agyCall{at: start.Add(2 * time.Hour), model: neon, in: c.in, cache: c.cache})
			var got struct {
				Returns []struct {
					Agent  string  `json:"agent"`
					Tokens int64   `json:"tokens"`
					USD    float64 `json:"usd"`
				} `json:"returns"`
			}
			report(t, a, stdout, stderr, &got, "idle", "--by", "session")
			if len(got.Returns) != c.returns {
				t.Fatalf("%d returns, want %d: %s", len(got.Returns), c.returns, stdout)
			}
			if c.returns == 0 {
				return
			}
			r := got.Returns[0]
			if r.Agent != "agy" || r.Tokens != 120_000 || math.Abs(r.USD-120_000*3e-6) > 1e-9 {
				t.Errorf("return = %+v, want agy's 120000 tokens at $%v", r, 120_000*3e-6)
			}
		})
	}
}

// Each agy return after 5 min or more counts in its span of gaps, kept when
// it read half the context before from the cache; one after a change of
// model, after a compaction or before the period does not.
func TestDashboardAgyCacheLife(t *testing.T) {
	t.Parallel()
	a, stdout, stderr := spendApp(t)
	now := time.Now()
	agyTranscript(t, a, agyOther, // before the period
		agyCall{at: now.Add(-9 * 24 * time.Hour), model: neon, in: 100_000},
		agyCall{at: now.Add(-9*24*time.Hour + 15*time.Minute), model: neon, in: 100_000})
	at := now.Add(-3 * 24 * time.Hour)
	var calls []agyCall
	call := func(after time.Duration, model string, in, cache int) {
		at = at.Add(after)
		calls = append(calls, agyCall{at: at, model: model, in: in, cache: cache})
	}
	call(0, neon, 100_000, 0)
	call(7*time.Minute, neon, 6_000, 95_000)   // 5–10m, kept
	call(2*time.Minute, neon, 1_000, 101_000)  // under 5 min
	call(20*time.Minute, neon, 103_000, 0)     // 10–30m, cold
	call(45*time.Minute, neon, 4_000, 100_000) // 30–60m, kept
	call(90*time.Minute, neon, 105_000, 0)     // 1–2h, cold
	call(3*time.Hour, carbon, 106_000, 0)      // another model
	call(3*time.Hour, carbon, 1_000, 106_000)  // >2h, kept
	call(10*time.Minute, carbon, 30_000, 0)    // compacted
	agyTranscript(t, a, agySession, calls...)

	var d dashCache
	dashJSON(t, a, stdout, stderr, &d)
	want := []gapSpan{{"5–10m", 1, 1}, {"10–30m", 1, 0}, {"30–60m", 1, 1}, {"1–2h", 1, 0}, {">2h", 1, 1}}
	if got := d.agyGaps(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("agy's gaps = %v, want %v", got, want)
	}
}

// An agy tally read before agy's returns counted is read again, and gains
// its idle return and its gaps.
func TestAgyTallyReadAgain(t *testing.T) {
	t.Parallel()
	a, stdout, stderr := spendApp(t)
	at := time.Now().Add(-24 * time.Hour)
	transcript := agyTranscript(t, a, agySession,
		agyCall{at: at, model: neon, in: 100_000},
		agyCall{at: at.Add(20 * time.Minute), model: neon, in: 2_000, cache: 100_000},
		agyCall{at: at.Add(20*time.Minute + 150*time.Minute), model: neon, in: 103_000})
	fi, err := os.Stat(transcript)
	if err != nil {
		t.Fatal(err)
	}
	old := store.Usage{
		Agent: "agy", Session: agySession, Transcript: transcript, Offset: fi.Size(),
		Recent: []string{"1", "2", "3"}, Version: agent.UsageVersion + 1,
	} // agy's version before this item
	if err := a.env.Store.SaveUsage(old); err != nil {
		t.Fatal(err)
	}
	var d dashCache
	dashJSON(t, a, stdout, stderr, &d)
	if d.Workflow.Idle.Returns != 1 {
		t.Errorf("%d idle returns, want 1", d.Workflow.Idle.Returns)
	}
	want := []gapSpan{{"5–10m", 0, 0}, {"10–30m", 1, 1}, {"30–60m", 0, 0}, {"1–2h", 0, 0}, {">2h", 1, 0}}
	if got := d.agyGaps(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("agy's gaps = %v, want %v", got, want)
	}
}
