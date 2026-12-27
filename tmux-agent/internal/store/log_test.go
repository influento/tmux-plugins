package store

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// A row that a crash cut costs only itself: the next one is on a line of
// its own, and the last whole row is the last.
func TestRowsAfterACut(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "rows.jsonl")
	if rows, err := ReadRows[int](path); err != nil || rows != nil {
		t.Fatalf("no file: %v, %v", rows, err)
	}
	if err := AppendRows(path, 1, 2); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"cut`); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if last, ok, err := lastRowOf(path, func(int) bool { return true }); err != nil || !ok || last != 2 {
		t.Errorf("last row = %d, %v, %v; want 2", last, ok, err)
	}
	if err := AppendRows(path, 3); err != nil {
		t.Fatal(err)
	}
	if rows, err := ReadRows[int](path); err != nil || !slices.Equal(rows, []int{1, 2, 3}) {
		t.Errorf("rows = %v, %v; want 1 2 3", rows, err)
	}
	fi, err := os.Stat(path)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, %v; want 0600", fi, err)
	}
}

// Each agent and group's readings are written only when their own values
// change, however the agents' readings interleave in the log.
func TestReadingsOfAgentsInterleave(t *testing.T) {
	t.Parallel()
	s := &Store{Dir: t.TempDir()}
	at := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	week := at.Add(48 * time.Hour)
	read := func(agent, group string, used float64) Reading {
		return Reading{At: at, Agent: agent, Group: group, SevenDay: &Limit{Used: used, Resets: &week}}
	}
	steps := []Reading{
		read("claude", "", 40),
		read("agy", "gemini", 90),
		read("agy", "3p", 5),
		read("claude", "", 40),    // the same as claude's last, not the log's last
		read("agy", "gemini", 90), // the same as its group's last
		read("agy", "3p", 5),      // the same
		read("agy", "gemini", 91), // news
		read("claude", "", 41),    // news
		read("agy", "3p", 5),      // the same, two other lines later
	}
	for _, r := range steps {
		if err := s.AddReading(r); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := s.Readings()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range rows {
		got = append(got, fmt.Sprintf("%s/%s %g", r.Agent, r.Group, r.SevenDay.Used))
	}
	want := []string{"claude/ 40", "agy/gemini 90", "agy/3p 5", "agy/gemini 91", "claude/ 41"}
	if !slices.Equal(got, want) {
		t.Errorf("readings = %q; want %q", got, want)
	}
}

// A group's last reading far back in a long log still counts.
func TestReadingFarBack(t *testing.T) {
	t.Parallel()
	s := &Store{Dir: t.TempDir()}
	week := time.Date(2026, 12, 17, 8, 0, 0, 0, time.UTC)
	if err := s.AddReading(Reading{Agent: "agy", Group: "gemini", SevenDay: &Limit{Used: 90, Resets: &week}}); err != nil {
		t.Fatal(err)
	}
	others := make([]Reading, 300) // over 16 KiB: past the first tail lastRowOf reads
	for i := range others {
		others[i] = Reading{Agent: "other", Session: strings.Repeat("s", 40), SevenDay: &Limit{Used: float64(i), Resets: &week}}
	}
	if err := AppendRows(filepath.Join(s.Dir, usageLog), others...); err != nil {
		t.Fatal(err)
	}
	if err := s.AddReading(Reading{Agent: "agy", Group: "gemini", SevenDay: &Limit{Used: 90, Resets: &week}}); err != nil {
		t.Fatal(err)
	}
	rows, err := s.Readings()
	if err != nil {
		t.Fatal(err)
	}
	if n := len(rows); n != 301 {
		t.Errorf("%d readings; want 301", n)
	}
}

// Appending no rows makes neither the folder nor the file.
func TestAppendNoRows(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "sub")
	if err := AppendRows[int](filepath.Join(dir, "rows.jsonl")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("stat of the folder = %v; want not there", err)
	}
}

// A reading does not wait for the disk; other rows do. The kernel refuses
// to sync /dev/null, so an append to it fails only when it syncs.
func TestOnlyReadingsSkipTheSync(t *testing.T) {
	t.Parallel()
	s := &Store{Dir: t.TempDir()}
	for _, name := range []string{usageLog, handoffLog} {
		if err := os.Symlink(os.DevNull, filepath.Join(s.Dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.AddReading(Reading{Agent: "claude", FiveHour: &Limit{Used: 1}}); err != nil {
		t.Errorf("AddReading synced: %v", err)
	}
	if err := s.AddHandoff(Handoff{What: HandoffMoved}); err == nil {
		t.Error("AddHandoff did not sync")
	}
}
