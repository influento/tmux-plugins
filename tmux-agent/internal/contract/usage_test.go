package contract

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// jsonLines are the lines of a file of the state folder; none when it is
// not there.
func jsonLines[T any](t *testing.T, e *env, name string) []T {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(e.StateHome, "tmux-agent", name))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out []T
	for line := range strings.Lines(string(b)) {
		var v T
		if err := json.Unmarshal([]byte(line), &v); err != nil {
			t.Fatalf("%s: %v: %q", name, err, line)
		}
		out = append(out, v)
	}
	return out
}

type usageLimit struct {
	Used   float64   `json:"used_percent"`
	Resets time.Time `json:"resets_at"`
}

type usageLine struct {
	At       time.Time
	Agent    string
	Session  string
	FiveHour *usageLimit `json:"five_hour"`
	SevenDay *usageLimit `json:"seven_day"`
}

func (l usageLine) String() string {
	limit := func(u *usageLimit) string {
		if u == nil {
			return "none"
		}
		return fmt.Sprintf("%g@%d", u.Used, u.Resets.Unix())
	}
	return fmt.Sprintf("%s %s %s %s", l.Agent, l.Session, limit(l.FiveHour), limit(l.SevenDay))
}

const (
	resets5h = 1796090400
	resets7d = 1796284800
)

// limits is a status line's rate_limits.
func limits(five int, fiveResets int64, seven int) string {
	return fmt.Sprintf(`{"five_hour":{"used_percentage":%d,"resets_at":%d},"seven_day":{"used_percentage":%d,"resets_at":%d}}`, five, fiveResets, seven, resets7d)
}

// tell runs the status line command in pane, for session.
func (e *env) tell(t *testing.T, pane, session, rateLimits string) {
	t.Helper()
	e.tellInput(t, pane, fmt.Sprintf(`{"session_id":%q,"context_window":{"context_window_size":200000},"rate_limits":%s}`, session, rateLimits))
}

func (e *env) tellInput(t *testing.T, pane, input string) {
	t.Helper()
	if out, stderr, code := e.tmuxAgentIn(t, pane, input, "statusline", "claude"); out != "" || stderr != "" || code != 0 {
		t.Errorf("statusline: exit %d, %q, %q; want nothing printed", code, out, stderr)
	}
}

func (e *env) wantUsage(t *testing.T, want ...string) {
	t.Helper()
	var got []string
	for _, l := range jsonLines[usageLine](t, e, "usage.jsonl") {
		got = append(got, l.String())
		if d := time.Since(l.At); d < 0 || d > time.Minute {
			t.Errorf("line %v is of %v", l, l.At)
		}
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("usage.jsonl:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// The log of usage readings has a line for each reading of the account's
// limits that is news: one its pane did not tell before and that is not
// the last line's. An idle session repeats its last reading at every run.
func TestUsageLog(t *testing.T) {
	t.Parallel()
	line := func(session string, five int, fiveResets int64, seven int) string {
		return fmt.Sprintf("claude %s %d@%d %d@%d", session, five, fiveResets, seven, resets7d)
	}
	start := func(t *testing.T) (e *env, other string) {
		t.Helper()
		t.Parallel()
		e = newEnv(t)
		return e, e.MustTmux(t, "new-window", "-d", "-t", "proj-a:", "-P", "-F", "#{pane_id}")
	}
	t.Run("change", func(t *testing.T) {
		e, _ := start(t)
		e.tellInput(t, e.pane, fmt.Sprintf(`{"session_id":%q,"context_window":{"context_window_size":200000}}`, sessionA))
		e.tell(t, e.pane, sessionA, "null")
		e.wantUsage(t)
		e.tell(t, e.pane, sessionA, limits(27, resets5h, 49))
		// With no context window to tell.
		e.tellInput(t, e.pane, fmt.Sprintf(`{"session_id":%q,"rate_limits":%s}`, sessionA, limits(28, resets5h, 49)))
		e.wantUsage(t, line(sessionA, 27, resets5h, 49), line(sessionA, 28, resets5h, 49))
		wantMode(t, filepath.Join(e.StateHome, "tmux-agent", "usage.jsonl"), 0o600)
	})
	t.Run("stale", func(t *testing.T) {
		e, other := start(t)
		e.tell(t, e.pane, sessionA, limits(27, resets5h, 56))
		e.tell(t, other, sessionB, limits(27, resets5h, 57))
		e.tell(t, e.pane, sessionA, limits(27, resets5h, 56))
		e.wantUsage(t, line(sessionA, 27, resets5h, 56), line(sessionB, 27, resets5h, 57))
	})
	t.Run("same", func(t *testing.T) {
		e, other := start(t)
		e.tell(t, e.pane, sessionA, limits(27, resets5h, 49))
		e.tell(t, other, sessionB, limits(27, resets5h, 49))
		e.wantUsage(t, line(sessionA, 27, resets5h, 49))
	})
	t.Run("reset", func(t *testing.T) {
		e, _ := start(t)
		const later = resets5h + 5*3600
		e.tell(t, e.pane, sessionA, limits(82, resets5h, 49))
		e.tell(t, e.pane, sessionA, limits(1, later, 49))
		e.wantUsage(t, line(sessionA, 82, resets5h, 49), line(sessionA, 1, later, 49))
	}) // Once a limit's reset time is past, an idle session tells only the
	// other one, as it knew it.
	t.Run("a limit dropped", func(t *testing.T) {
		e, other := start(t)
		const later = resets5h + 5*3600
		dropped := fmt.Sprintf(`{"seven_day":{"used_percentage":%d,"resets_at":%d}}`, 56, resets7d)
		e.tell(t, e.pane, sessionA, limits(27, resets5h, 56))
		e.tell(t, other, sessionB, limits(30, resets5h, 57))
		e.tell(t, other, sessionB, limits(1, later, 58))
		e.tell(t, e.pane, sessionA, dropped)
		e.tell(t, e.pane, sessionA, limits(27, resets5h, 56))
		// A pane's first reading that tells nothing the last line does not.
		e.tell(t, e.MustTmux(t, "new-window", "-d", "-t", "proj-a:", "-P", "-F", "#{pane_id}"), sessionB, strings.ReplaceAll(dropped, "56", "58"))
		e.wantUsage(t, line(sessionA, 27, resets5h, 56), line(sessionB, 30, resets5h, 57), line(sessionB, 1, later, 58))
	})
}
