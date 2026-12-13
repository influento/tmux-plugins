package events

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// An append past the limit moves the log to events.jsonl.old, and a new
// one starts.
func TestAppendMovesOld(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	l := Log{Dir: dir, Limit: 100}
	at := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
	l.Append(Event{At: at, Kind: FlagChanged, Pane: "%1", Window: "proj-a", To: "working"})
	l.Append(Event{At: at, Kind: FlagChanged, Pane: "%1", Window: "proj-a", To: "done"})
	l.Append(Event{At: at, Kind: FlagChanged, Pane: "%1", Window: "proj-a", To: "idle"})
	cur := read(t, filepath.Join(dir, File))
	old := read(t, filepath.Join(dir, File+".old"))
	if strings.Count(cur, "\n") != 1 || !strings.Contains(cur, `"to":"idle"`) {
		t.Errorf("%s = %q, want the last line alone", File, cur)
	}
	if !strings.Contains(old, `"to":"working"`) || !strings.Contains(old, `"to":"done"`) {
		t.Errorf("%s.old = %q, want the first two lines", File, old)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
