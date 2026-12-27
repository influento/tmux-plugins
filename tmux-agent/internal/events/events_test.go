package events

import (
	"os"
	"path/filepath"
	"runtime"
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

// A Log with no Limit set keeps its lines in one file.
func TestAppendWithNoLimit(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	l := Log{Dir: dir}
	for _, to := range []string{"working", "done", "idle"} {
		l.Append(Event{Kind: FlagChanged, Pane: "%1", To: to})
	}
	if n := strings.Count(read(t, filepath.Join(dir, File)), "\n"); n != 3 {
		t.Errorf("%s has %d lines, want 3", File, n)
	}
	if _, err := os.Stat(filepath.Join(dir, File+".old")); !os.IsNotExist(err) {
		t.Errorf("%s.old: %v, want none", File, err)
	}
}

// Each line written says its version, whatever the caller set.
func TestAppendSetsVersion(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	Log{Dir: dir}.Append(Event{V: 7, Kind: FlagChanged, Pane: "%1"})
	if got := read(t, filepath.Join(dir, File)); !strings.HasPrefix(got, `{"v":1,`) {
		t.Errorf("%s = %q, want a line with v 1", File, got)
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

// appendRaw writes text to the file name in dir, as a writer does.
func appendRaw(t *testing.T, dir, name, text string) {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
}

func line(to string) string {
	return `{"v":1,"at":"2026-01-05T10:00:00Z","event":"flag","pane":"%1","to":"` + to + `"}` + "\n"
}

// tos is the to of each line, in order.
func tos(lines []Line) string {
	var s []string
	for _, l := range lines {
		s = append(s, l.To)
	}
	return strings.Join(s, " ")
}

func next(t *testing.T, fl *Follower) string {
	t.Helper()
	lines, err := fl.Next()
	if err != nil {
		t.Fatal(err)
	}
	return tos(lines)
}

// A follower started before the log exists gives its lines once it is
// made; a line written in two parts comes once it ends.
func TestFollowFromNoFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	fl, lines, err := Log{Dir: dir}.Follow()
	if err != nil || len(lines) != 0 {
		t.Fatalf("Follow = %v, %v; want no lines", lines, err)
	}
	defer fl.Close()
	if got := next(t, fl); got != "" {
		t.Fatalf("Next with no file = %q", got)
	}
	appendRaw(t, dir, File, line("working"))
	if got := next(t, fl); got != "working" {
		t.Fatalf("Next = %q, want working", got)
	}
	half := line("done")
	appendRaw(t, dir, File, half[:10])
	if got := next(t, fl); got != "" {
		t.Fatalf("Next on half a line = %q, want none", got)
	}
	appendRaw(t, dir, File, half[10:])
	if got := next(t, fl); got != "done" {
		t.Fatalf("Next = %q, want done", got)
	}
}

// Across moves of the log to .old, each line comes once, in order: also
// one a writer adds to the old file after the move.
func TestFollowAcrossMoves(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	appendRaw(t, dir, File+".old", line("a"))
	appendRaw(t, dir, File, line("b"))
	fl, lines, err := Log{Dir: dir}.Follow()
	if err != nil || tos(lines) != "a b" {
		t.Fatalf("Follow = %q, %v; want a b", tos(lines), err)
	}
	defer fl.Close()
	appendRaw(t, dir, File, line("c"))
	if err := os.Rename(filepath.Join(dir, File), filepath.Join(dir, File+".old")); err != nil {
		t.Fatal(err)
	}
	appendRaw(t, dir, File+".old", line("d")) // a writer that opened it before the move
	appendRaw(t, dir, File, line("e"))
	if got := next(t, fl); got != "c d e" {
		t.Fatalf("Next after a move = %q, want c d e", got)
	}
	if err := os.Rename(filepath.Join(dir, File), filepath.Join(dir, File+".old")); err != nil {
		t.Fatal(err)
	}
	if got := next(t, fl); got != "" {
		t.Fatalf("Next with no new file = %q", got)
	}
	appendRaw(t, dir, File, line("f"))
	if got := next(t, fl); got != "f" {
		t.Fatalf("Next after a second move = %q, want f", got)
	}
}

// A follower keeps the start of a line not yet written whole, not the
// memory of the log it read. Not parallel: it measures the process's heap.
func TestFollowFreesWhatItRead(t *testing.T) {
	const logSize = 4 << 20
	dir := t.TempDir()
	half := line("done")
	for _, name := range []string{File + ".old", File} {
		// Text that is no JSON gives no line, so the caller holds none of it.
		appendRaw(t, dir, name, strings.Repeat("x", logSize)+"\n"+half[:10])
	}
	before := heapInUse()
	fl, lines, err := Log{Dir: dir}.Follow()
	if err != nil || len(lines) != 0 {
		t.Fatalf("Follow = %d lines, %v; want none", len(lines), err)
	}
	defer fl.Close()
	if kept := heapInUse() - before; kept > logSize/4 {
		t.Errorf("the follower keeps %d bytes after reading two logs of %d", kept, logSize)
	}
	appendRaw(t, dir, File, half[10:])
	if got := next(t, fl); got != "done" {
		t.Errorf("Next = %q, want done", got)
	}
}

// heapInUse is the size of the objects the process still reaches.
func heapInUse() int64 {
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return int64(m.HeapAlloc)
}
