package cli

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const (
	movesA   = "aaaaaaaa-2222-4222-8333-444444444444" // moves; its next prompt comes 55 min after its last call
	movesA2  = "aaaaaaaa-3333-4222-8333-444444444444"
	movesB   = "bbbbbbbb-2222-4222-8333-444444444444" // moves; its next prompt comes 90 min after
	movesB2  = "bbbbbbbb-3333-4222-8333-444444444444"
	movesC   = "cccccccc-2222-4222-8333-444444444444" // skips
	movesDay = "2026-01-05T"
)

func movesAt(t *testing.T, clock string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, movesDay+clock+"Z")
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// moveRecord writes the record of old's move to next, typed at 10:50:00 and
// answered at 10:50:30.
func moveRecord(t *testing.T, a *app, old, next string) {
	t.Helper()
	writeHistory(t, filepath.Join(a.getenv("HOME"), ".local", "state", "handoff", old, "move.json"), []string{fmt.Sprintf(
		`{"version":1,"step":"over","pane":"%%1","old":%q,"new":%q,"typed":%d,"answered":%d}`,
		old, next, movesAt(t, "10:50:00").UnixMilli(), movesAt(t, "10:50:30").UnixMilli())})
}

// Each move's dollars, at the list price of claude-opus-5-5: the handoff
// turn reads 200k ($0.04) and writes 1k of output ($0.02); the new session
// writes 50k for an hour ($0.40); the old context of 200k is read ($0.04)
// before its hour is over, or written again for an hour ($1.60) after.
func TestTokensMoves(t *testing.T) {
	t.Parallel()
	a, stdout, stderr := spendApp(t)
	last := spendCall{at: "10:00:00", id: "m1", model: opus, r: 200_000, out: 100}
	handoff := spendCall{at: "10:50:20", id: "m2", model: opus, r: 200_000, out: 1000}
	first := func(at string) spendCall { return spendCall{at: at, id: "n1", model: opus, w1: 50_000, out: 100} }
	spendSession(t, a, movesA, "/work/proj-a", "proj-a work", last, handoff)
	named := filepath.Join(a.getenv("HOME"), ".claude", "projects", "-work-proj-a", movesA+".jsonl")
	f, err := os.OpenFile(named, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"win-a", "win-b"} { // a /rename: the last name counts
		if _, err := fmt.Fprintf(f, `{"type":"agent-name","agentName":%q,"sessionId":%q}`+"\n", n, movesA); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	spendSession(t, a, movesA2, "/work/proj-a", "proj-a work", first("10:55:05"))
	spendSession(t, a, movesB, "/work/proj-a", "proj-a more", last, handoff)
	spendSession(t, a, movesB2, "/work/proj-a", "proj-a more", first("11:30:05"))
	spendSession(t, a, movesC, "/work/proj-a", "proj-a other", spendCall{at: "10:00:00", id: "c1", model: opus, r: 100_000, out: 10})
	moveRecord(t, a, movesA, movesA2)
	moveRecord(t, a, movesB, movesB2)
	row := func(at, what, old, next, more string) string {
		return fmt.Sprintf(`{"at":"%s%sZ","what":%q,"agent":"claude","pane":"%%1","old":%q,"new":%q,"trigger":"idle","context_before":200000%s}`,
			movesDay, at, what, old, next, more)
	}
	writeHistory(t, filepath.Join(a.getenv("XDG_STATE_HOME"), "tmux-agent", "handoffs.jsonl"), []string{
		row("10:50:40", "moved", movesA, movesA2, ""),
		row("10:50:41", "moved", movesB, movesB2, ""),
		row("10:55:00", "prompt", movesA, movesA2, `,"from":"another agent or a background job"`),
		row("11:00:00", "skipped", movesC, "", `,"why":"a background shell runs"`),
		row("11:30:00", "prompt", movesB, movesB2, `,"from":"the user"`),
	})
	var got struct {
		Moves []struct {
			Old, What, Why, Name string
			Gap                  *float64 `json:"gap_minutes"`
			Handoff              float64  `json:"handoff_usd"`
			NewWrite             float64  `json:"new_write_usd"`
			NoMove               float64  `json:"no_move_usd"`
			Net                  float64  `json:"net_usd"`
			Priced               bool
		}
	}
	report(t, a, stdout, stderr, &got, "moves")
	if len(got.Moves) != 3 {
		t.Fatalf("moves = %+v, want 3", got.Moves)
	}
	near := func(name string, got, want float64) {
		t.Helper()
		if math.Abs(got-want) > 1e-9 {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
	}
	if got.Moves[0].Name != "win-b" || got.Moves[1].Name != "" {
		t.Errorf("names = %q, %q; want the last one A's transcript gives, and none for B", got.Moves[0].Name, got.Moves[1].Name)
	}
	for i, want := range []struct {
		old                                 string
		gap, handoff, newWrite, noMove, net float64
	}{
		{movesA, 55, 0.06, 0.40, 0.04, -0.42},
		{movesB, 90, 0.06, 0.40, 1.60, 1.14},
	} {
		m := got.Moves[i]
		if m.Old != want.old || m.What != "moved" || !m.Priced || m.Gap == nil {
			t.Fatalf("move %d = %+v, want a priced move of %s with a gap", i, m, want.old)
		}
		near(want.old+" gap", *m.Gap, want.gap)
		near(want.old+" handoff", m.Handoff, want.handoff)
		near(want.old+" new write", m.NewWrite, want.newWrite)
		near(want.old+" no move", m.NoMove, want.noMove)
		near(want.old+" net", m.Net, want.net)
	}
	if s := got.Moves[2]; s.Old != movesC || s.What != "skipped" || s.Why != "a background shell runs" || s.Net != 0 {
		t.Errorf("skip = %+v, want C's with its reason and no cost", s)
	}
}
