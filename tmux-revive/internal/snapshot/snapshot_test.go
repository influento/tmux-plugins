package snapshot

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func pane(id, cwd string) Pane { return Pane{ID: id, Cwd: cwd} }

func snapOf(sessions ...Session) *Snapshot {
	return &Snapshot{Version: Version, Time: time.Unix(1000, 0), Sessions: sessions}
}

func sess(name string, windows ...Window) Session { return Session{Name: name, Windows: windows} }

func win(id string, panes ...Pane) Window { return Window{ID: id, Panes: panes} }

func TestCompare(t *testing.T) {
	base := snapOf(sess("proj-a", win("w1", pane("p1", "/a"), pane("p2", "/b"))))
	later := snapOf(sess("proj-a", win("w1", pane("p1", "/a"), pane("p2", "/b"))))
	later.Time = time.Unix(2000, 0)
	moved := snapOf(sess("proj-a", win("w1", pane("p1", "/a"), pane("p2", "/c"))))
	closed := snapOf(sess("proj-a", win("w1", pane("p1", "/a"))))
	renamed := snapOf(sess("proj-b", win("w1", pane("p1", "/a"), pane("p2", "/b"))))
	withCmd := snapOf(sess("proj-a", win("w1", pane("p1", "/a"), Pane{ID: "p2", Cwd: "/b", Command: "run x"})))
	withProg := snapOf(sess("proj-a", win("w1", pane("p1", "/a"), Pane{ID: "p2", Cwd: "/b", Program: []string{"prog-a", "x"}})))
	otherProg := snapOf(sess("proj-a", win("w1", pane("p1", "/a"), Pane{ID: "p2", Cwd: "/b", Program: []string{"prog-b"}})))
	attached := snapOf(sess("proj-a", win("w1", pane("p1", "/a"), pane("p2", "/b"))))
	attached.Clients = []Client{{TTY: "/dev/pts/1", Session: "proj-a"}}

	for _, c := range []struct {
		name             string
		a, b             *Snapshot
		equal, sameShape bool
		lost, lostCmds   []string
	}{
		{"same state, other time", base, later, true, true, nil, nil},
		{"a folder changed", base, moved, false, true, nil, nil},
		{"a pane closed", base, closed, false, false, []string{"p2"}, nil},
		{"a session renamed", base, renamed, false, false, nil, nil},
		{"a command came", base, withCmd, false, true, nil, nil},
		{"a command went", withCmd, base, false, true, nil, []string{"p2"}},
		{"a pane with a command closed", withCmd, closed, false, false, []string{"p2"}, nil},
		{"a program came", base, withProg, false, true, nil, nil},
		{"a program went", withProg, base, false, true, nil, []string{"p2"}},
		{"another program", withProg, otherProg, false, true, nil, nil},
		{"a command in a program's place", withProg, withCmd, false, true, nil, nil},
		{"a program in a command's place", withCmd, withProg, false, true, nil, []string{"p2"}},
		{"a pane with a program closed", withProg, closed, false, false, []string{"p2"}, nil},
		{"a client attached", base, attached, false, true, nil, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := Equal(c.a, c.b); got != c.equal {
				t.Errorf("Equal = %v, want %v", got, c.equal)
			}
			if got := SameShape(c.a, c.b); got != c.sameShape {
				t.Errorf("SameShape = %v, want %v", got, c.sameShape)
			}
			if got := Lost(c.a, c.b); !slices.Equal(got, c.lost) {
				t.Errorf("Lost = %v, want %v", got, c.lost)
			}
			if got := LostCommands(c.a, c.b); !slices.Equal(got, c.lostCmds) {
				t.Errorf("LostCommands = %v, want %v", got, c.lostCmds)
			}
		})
	}
}

func TestWithoutAndLastUsed(t *testing.T) {
	s := snapOf(
		Session{Name: "proj-a", LastAttached: 10},
		Session{Name: "ov-proj-a", LastAttached: 30},
		Session{Name: "proj-b", LastAttached: 20},
	)
	keep := func(name string) bool { return !strings.HasPrefix(name, "ov-") }
	if got := s.LastUsed(keep); got != "proj-b" {
		t.Errorf("LastUsed = %q, want proj-b", got)
	}
	without, had := s.Without("proj-b")
	if !had || len(without.Sessions) != 2 || len(s.Sessions) != 3 {
		t.Errorf("Without: had=%v, %d sessions left, original has %d", had, len(without.Sessions), len(s.Sessions))
	}
	if got := without.LastUsed(keep); got != "proj-a" {
		t.Errorf("LastUsed without proj-b = %q, want proj-a", got)
	}
	if _, had := s.Without("proj-x"); had {
		t.Error("Without(proj-x) reported a session")
	}
	if got := snapOf(Session{Name: "proj-a"}).LastUsed(keep); got != "" {
		t.Errorf("LastUsed with nothing ever attached = %q, want none", got)
	}
}

func TestStoreKeepsTheNewest(t *testing.T) {
	st := &Store{Dir: t.TempDir()}
	base := time.Date(2026, 11, 3, 14, 0, 0, 0, time.UTC)
	for i := range 5 {
		s := snapOf(sess("proj-a", win("w1", pane("p1", "/a"))))
		s.Time = base.Add(time.Duration(i) * time.Minute)
		s.Sessions[0].LastAttached = int64(i)
		if _, err := st.Write(s, "", 3); err != nil {
			t.Fatal(err)
		}
	}
	es, err := st.Entries()
	if err != nil {
		t.Fatal(err)
	}
	if len(es) != 3 || !es[0].Time.Equal(base.Add(2*time.Minute)) {
		t.Fatalf("entries = %v, want the 3 newest", es)
	}
	latest, e, ok, err := st.Latest()
	if err != nil || !ok || latest.Sessions[0].LastAttached != 4 || !e.Time.Equal(base.Add(4*time.Minute)) {
		t.Errorf("Latest = %+v %v %v %v", latest, e, ok, err)
	}
	at, _, ok, _ := st.At(base.Add(3*time.Minute + 30*time.Second))
	if !ok || at.Sessions[0].LastAttached != 3 {
		t.Errorf("At(14:03:30) = %+v, want the 14:03 snapshot", at)
	}
	if _, _, ok, _ := st.At(base); ok {
		t.Error("At(before every kept snapshot) found one")
	}
}

func TestStoreWriteAfterBackwardClockStep(t *testing.T) {
	t.Parallel()
	st := &Store{Dir: t.TempDir()}
	base := time.Date(2026, 11, 3, 14, 0, 0, 0, time.UTC)
	const keep = 3
	for i := range keep {
		s := snapOf(sess("proj-a", win("w1", pane("p1", "/a"))))
		s.Time = base.Add(time.Duration(i) * time.Minute)
		s.Sessions[0].LastAttached = int64(i)
		if _, err := st.Write(s, "", keep); err != nil {
			t.Fatal(err)
		}
	}
	newestBefore := base.Add((keep - 1) * time.Minute)

	// Clock steps back before every existing snapshot: the new save must
	// still sort last, survive prune, and be returned by Latest.
	back1 := snapOf(sess("proj-a", win("w1", pane("p1", "/a"))))
	back1.Time = base.Add(-time.Hour)
	back1.Sessions[0].LastAttached = 10
	e1, err := st.Write(back1, "", keep)
	if err != nil {
		t.Fatal(err)
	}
	if !e1.Time.After(newestBefore) {
		t.Fatalf("first backward entry time = %v, want after %v", e1.Time, newestBefore)
	}
	latest, gotE, ok, err := st.Latest()
	if err != nil || !ok || latest.Sessions[0].LastAttached != 10 || gotE.Path != e1.Path {
		t.Fatalf("Latest after first backward write = %+v %v %v %v, want LastAttached=10 at %s", latest, gotE, ok, err, e1.Path)
	}
	es, err := st.Entries()
	if err != nil {
		t.Fatal(err)
	}
	if len(es) != keep || es[len(es)-1].Path != e1.Path {
		t.Fatalf("entries = %v, want %d ending with %s", es, keep, e1.Path)
	}

	// A second save while still behind the previous wall time sorts after the first.
	back2 := snapOf(sess("proj-a", win("w1", pane("p1", "/a"))))
	back2.Time = base.Add(-59 * time.Minute)
	back2.Sessions[0].LastAttached = 11
	e2, err := st.Write(back2, "", keep)
	if err != nil {
		t.Fatal(err)
	}
	if !e2.Time.After(e1.Time) {
		t.Fatalf("second backward entry time = %v, want after %v", e2.Time, e1.Time)
	}
	latest, gotE, ok, err = st.Latest()
	if err != nil || !ok || latest.Sessions[0].LastAttached != 11 || gotE.Path != e2.Path {
		t.Fatalf("Latest after second backward write = %+v %v %v %v, want LastAttached=11 at %s", latest, gotE, ok, err, e2.Path)
	}

	// Replacing the newest snapshot while still behind removes the old file and wins Latest.
	back3 := snapOf(sess("proj-a", win("w1", pane("p1", "/a"))))
	back3.Time = base.Add(-58 * time.Minute)
	back3.Sessions[0].LastAttached = 12
	e3, err := st.Write(back3, e2.Path, keep)
	if err != nil {
		t.Fatal(err)
	}
	if !e3.Time.After(e2.Time) {
		t.Fatalf("replaced backward entry time = %v, want after %v", e3.Time, e2.Time)
	}
	if _, err := os.Stat(e2.Path); !os.IsNotExist(err) {
		t.Errorf("replaced snapshot %s still exists: %v", e2.Path, err)
	}
	latest, gotE, ok, err = st.Latest()
	if err != nil || !ok || latest.Sessions[0].LastAttached != 12 || gotE.Path != e3.Path {
		t.Fatalf("Latest after replace = %+v %v %v %v, want LastAttached=12 at %s", latest, gotE, ok, err, e3.Path)
	}
}

func TestStoreReplace(t *testing.T) {
	st := &Store{Dir: t.TempDir()}
	s := snapOf(sess("proj-a"))
	first, err := st.Write(s, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	s2 := snapOf(sess("proj-a"))
	s2.Time = s.Time.Add(time.Second)
	second, err := st.Write(s2, first.Path, 0)
	if err != nil {
		t.Fatal(err)
	}
	es, _ := st.Entries()
	if len(es) != 1 || es[0].Path != second.Path {
		t.Errorf("entries = %v, want only %s", es, second.Path)
	}
	// Two snapshots in the same nanosecond still get two files.
	if _, err := st.Write(s2, "", 0); err != nil {
		t.Fatal(err)
	}
	if es, _ := st.Entries(); len(es) != 2 {
		t.Errorf("entries = %v, want 2", es)
	}
}

// A file cut short by a crash, or in a format this version cannot read,
// is passed over for the newest one that reads.
func TestLatestSkipsUnreadable(t *testing.T) {
	st := &Store{Dir: t.TempDir()}
	good := snapOf(sess("proj-a"))
	if _, err := st.Write(good, "", 0); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(st.Dir, "snapshots")
	for name, body := range map[string]string{
		"20990101T000000.000000000Z.json": `{"version": 1, "sess`,
		"20990102T000000.000000000Z.json": `{"version": 99, "sessions": []}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	latest, _, ok, err := st.Latest()
	if err != nil || !ok || latest.Sessions[0].Name != "proj-a" {
		t.Errorf("Latest = %+v, %v, %v; want the readable one", latest, ok, err)
	}
}

// A snapshot that is passed over leaves a line in the log that names it and
// says why: an older state came back, or none, and the log is where to look.
func TestSkippedSnapshotIsLogged(t *testing.T) {
	t.Parallel()
	st := &Store{Dir: t.TempDir()}
	if _, err := st.Write(snapOf(sess("proj-a")), "", 0); err != nil {
		t.Fatal(err)
	}
	const cut, otherFormat = "20990101T000000.000000000Z.json", "20990102T000000.000000000Z.json"
	dir := filepath.Join(st.Dir, "snapshots")
	for name, body := range map[string]string{
		cut:         `{"version": 1, "sess`,
		otherFormat: `{"version": 99, "sessions": []}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, ok, err := st.Latest(); err != nil || !ok {
		t.Fatalf("Latest: %v, %v; want the readable one", ok, err)
	}
	b, err := os.ReadFile(filepath.Join(st.Dir, "log"))
	if err != nil {
		t.Fatalf("no log of the skipped snapshots: %v", err)
	}
	lines := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("log has %d lines, want one for each skipped snapshot:\n%s", len(lines), b)
	}
	// Newest first, as they are tried.
	for i, want := range [][]string{
		{otherFormat, "skipped", "format 99"},
		{cut, "skipped", "unexpected end of JSON input"},
	} {
		for _, w := range want {
			if !strings.Contains(lines[i], w) {
				t.Errorf("log line %d = %q, want %q in it", i+1, lines[i], w)
			}
		}
	}
}

// Scrollback can hold secrets: the folders are 0700, the files 0600.
func TestStoreModes(t *testing.T) {
	st := &Store{Dir: filepath.Join(t.TempDir(), "tmux-revive")}
	e, err := st.Write(snapOf(sess("proj-a", win("w1", pane("p1", "/a")))), "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.WriteScrollback("p1", []byte("text\n")); err != nil {
		t.Fatal(err)
	}
	sb, _ := st.ScrollbackPath("p1")
	st.Logf(time.Now(), "line")
	for path, want := range map[string]os.FileMode{
		st.Dir: 0o700, filepath.Dir(e.Path): 0o700, filepath.Dir(sb): 0o700,
		e.Path: 0o600, sb: 0o600, filepath.Join(st.Dir, "log"): 0o600,
	} {
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := fi.Mode().Perm(); got != want {
			t.Errorf("%s: mode %o, want %o", path, got, want)
		}
	}
}

func TestScrollbackFiles(t *testing.T) {
	st := &Store{Dir: t.TempDir()}
	if _, err := st.ScrollbackPath("../x"); err == nil {
		t.Error("a pane id with a path in it was accepted")
	}
	if changed, err := st.WriteScrollback("p1", []byte("a\n")); err != nil || !changed {
		t.Errorf("first write: changed=%v err=%v", changed, err)
	}
	if changed, err := st.WriteScrollback("p1", []byte("a\n")); err != nil || changed {
		t.Errorf("same text again: changed=%v err=%v, want unchanged", changed, err)
	}
	for _, id := range []string{"p2", "p3", "p4"} {
		if _, err := st.WriteScrollback(id, []byte("b\n")); err != nil {
			t.Fatal(err)
		}
	}
	// p1 is in a snapshot, p2 is live; p3 and p4 are neither.
	if _, err := st.Write(snapOf(sess("proj-a", win("w1", pane("p1", "/a")))), "", 0); err != nil {
		t.Fatal(err)
	}
	if err := st.PruneScrollback(map[string]bool{"p2": true}); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]bool{"p1": true, "p2": true, "p3": false, "p4": false} {
		path, _ := st.ScrollbackPath(id)
		if _, err := os.Stat(path); (err == nil) != want {
			t.Errorf("%s kept = %v, want %v", id, err == nil, want)
		}
	}
}

// A capture writes each pane's file, then syncs their folder once: every
// file is whole under its own name before the sync, with no temporary
// file left beside it.
func TestSyncScrollbackAfterWrites(t *testing.T) {
	t.Parallel()
	st := &Store{Dir: t.TempDir()}
	want := map[string]string{"p1": "a\n", "p2": "b\n", "p3": "c\n"}
	for id, text := range want {
		if changed, err := st.WriteScrollback(id, []byte(text)); err != nil || !changed {
			t.Fatalf("write %s: changed=%v err=%v", id, changed, err)
		}
	}
	if err := st.SyncScrollback(); err != nil {
		t.Fatalf("SyncScrollback: %v", err)
	}
	des, err := os.ReadDir(st.scrollDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(des) != len(want) {
		t.Errorf("the folder holds %d files, want %d: %v", len(des), len(want), des)
	}
	for id, text := range want {
		path, _ := st.ScrollbackPath(id)
		if b, err := os.ReadFile(path); err != nil || string(b) != text {
			t.Errorf("%s = %q, %v; want %q", id, b, err, text)
		}
	}
}

func TestLogMovesAsideWhenLarge(t *testing.T) {
	st := &Store{Dir: t.TempDir()}
	path := filepath.Join(st.Dir, "log")
	if err := os.WriteFile(path, []byte(strings.Repeat("x", logLimit+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	st.Logf(time.Date(2026, 11, 3, 14, 0, 0, 0, time.UTC), "restore %s", "x")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(b); got != "2026-11-03T14:00:00Z restore x\n" {
		t.Errorf("log = %q", got)
	}
	if _, err := os.Stat(path + ".old"); err != nil {
		t.Errorf("log.old: %v", err)
	}
}

// Temporary files a crash left behind go; one being written now stays.
func TestPruneRemovesStaleTemps(t *testing.T) {
	st := &Store{Dir: t.TempDir()}
	if _, err := st.Write(snapOf(sess("proj-a", win("w1", pane("p1", "/a")))), "", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := st.WriteScrollback("p1", []byte("a\n")); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * time.Hour)
	var stale, fresh []string
	for _, dir := range []string{st.snapDir(), st.scrollDir()} {
		s, f := filepath.Join(dir, ".tmp-1"), filepath.Join(dir, ".tmp-2")
		for _, p := range []string{s, f} {
			if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Chtimes(s, old, old); err != nil {
			t.Fatal(err)
		}
		stale, fresh = append(stale, s), append(fresh, f)
	}
	if _, err := st.Write(snapOf(sess("proj-b", win("w2", pane("p2", "/b")))), "", 0); err != nil {
		t.Fatal(err)
	}
	if err := st.PruneScrollback(nil); err != nil {
		t.Fatal(err)
	}
	for _, p := range stale {
		if _, err := os.Lstat(p); err == nil {
			t.Errorf("%s is still there", p)
		}
	}
	for _, p := range fresh {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("%s was removed: %v", p, err)
		}
	}
}

// A snapshot that is on disk is saved: what Write cannot clean up after
// it goes to the log, not to the caller as a failed write.
func TestWriteSucceedsWhenCleanupFails(t *testing.T) {
	t.Parallel()
	// os.Remove refuses a folder that is not empty, whoever runs the test.
	blocker := func(t *testing.T, st *Store, name string) string {
		t.Helper()
		path := filepath.Join(st.snapDir(), name)
		if err := os.MkdirAll(filepath.Join(path, "sub"), 0o700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	tests := []struct {
		name  string
		block func(t *testing.T, st *Store) (replace, blocked string)
	}{
		{"stale temp", func(t *testing.T, st *Store) (string, string) {
			t.Helper()
			path := blocker(t, st, ".tmp-1")
			old := time.Now().Add(-2 * time.Hour)
			if err := os.Chtimes(path, old, old); err != nil {
				t.Fatal(err)
			}
			return "", path
		}},
		{"replaced snapshot", func(t *testing.T, st *Store) (string, string) {
			t.Helper()
			path := blocker(t, st, "replaced.json")
			return path, path
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			st := &Store{Dir: t.TempDir()}
			replace, blocked := tt.block(t, st)
			e, err := st.Write(snapOf(sess("proj-a", win("w1", pane("p1", "/a")))), replace, 0)
			if err != nil {
				t.Fatalf("Write = %v, want nil: the snapshot is on disk", err)
			}
			if _, err := st.Load(e.Path); err != nil {
				t.Fatalf("the written snapshot does not load: %v", err)
			}
			log, err := os.ReadFile(filepath.Join(st.Dir, "log"))
			if err != nil {
				t.Fatalf("no log of the cleanup that failed: %v", err)
			}
			if !strings.Contains(string(log), filepath.Base(blocked)) {
				t.Errorf("log = %q, want the file that stayed, %s", log, filepath.Base(blocked))
			}
		})
	}
}

func TestStoreKeepAllSkipsPruning(t *testing.T) {
	t.Parallel()
	st := &Store{Dir: t.TempDir()}
	base := time.Date(2026, 11, 3, 14, 0, 0, 0, time.UTC)
	want := DefaultKeep + 5
	for i := range want {
		s := snapOf(sess("proj-a", win("w1", pane("p1", "/a"))))
		s.Time = base.Add(time.Duration(i) * time.Minute)
		if _, err := st.Write(s, "", KeepAll); err != nil {
			t.Fatal(err)
		}
	}
	es, err := st.Entries()
	if err != nil {
		t.Fatal(err)
	}
	if len(es) != want {
		t.Errorf("entries = %d, want %d (KeepAll must not prune)", len(es), want)
	}
}

func TestStoreSnapshotPath(t *testing.T) {
	t.Parallel()
	st := &Store{Dir: t.TempDir()}
	for _, c := range []struct {
		in   string
		want string
	}{
		{"20261103T140000.000000000Z.json", filepath.Join(st.snapDir(), "20261103T140000.000000000Z.json")},
		{"./snap.json", "./snap.json"},
		{"sub/snap.json", "sub/snap.json"},
		{"/tmp/snap.json", "/tmp/snap.json"},
	} {
		if got := st.SnapshotPath(c.in); got != c.want {
			t.Errorf("SnapshotPath(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestStoreProtectSurvivesReplaceAndPrune(t *testing.T) {
	t.Parallel()
	st := &Store{Dir: t.TempDir()}
	base := time.Date(2026, 11, 3, 14, 0, 0, 0, time.UTC)

	orig := snapOf(sess("proj-a", win("w1", pane("p-orig", "/orig"))))
	orig.Time = base
	src, err := st.Write(orig, "", 2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.WriteScrollback("p-orig", []byte("saved scrollback")); err != nil {
		t.Fatal(err)
	}
	if err := st.Protect(src.Path); err != nil {
		t.Fatal(err)
	}
	if got := protectedPaths(st); !slices.Equal(got, []string{src.Path}) {
		t.Fatalf("Protected = %v, want [%s]", got, src.Path)
	}

	// Paths outside the store's snapshots folder are ignored.
	if err := st.Protect(filepath.Join(t.TempDir(), "other.json")); err != nil {
		t.Fatal(err)
	}
	if got := protectedPaths(st); !slices.Equal(got, []string{src.Path}) {
		t.Fatalf("Protected after outside path = %v, want [%s]", got, src.Path)
	}

	// Attempting to replace the protected snapshot keeps it intact.
	next := snapOf(sess("proj-a", win("w1", pane("p-next", "/next"))))
	next.Time = base.Add(time.Minute)
	e2, err := st.Write(next, src.Path, 2)
	if err != nil {
		t.Fatal(err)
	}
	if e2.Path == src.Path {
		t.Fatalf("Write overwrote protected path %s", src.Path)
	}
	if got, err := st.Load(src.Path); err != nil || got.Sessions[0].Windows[0].Panes[0].Cwd != "/orig" {
		t.Fatalf("protected snapshot changed or missing: %+v, %v", got, err)
	}

	// Further writes beyond keep prune older unprotected snapshots while
	// keeping the protected snapshot and keep unprotected ones.
	for i := 2; i <= 5; i++ {
		s := snapOf(sess("proj-b", win("w2", pane("p-live", "/live"))))
		s.Time = base.Add(time.Duration(i) * time.Minute)
		if _, err := st.Write(s, "", 2); err != nil {
			t.Fatal(err)
		}
	}
	es, err := st.Entries()
	if err != nil {
		t.Fatal(err)
	}
	if len(es) != 3 {
		t.Fatalf("entries = %d, want 3 (protected + 2 newest)", len(es))
	}
	if es[0].Path != src.Path {
		t.Errorf("oldest kept = %s, want protected %s", es[0].Path, src.Path)
	}

	// Scrollback referenced by the protected snapshot is not pruned.
	if err := st.PruneScrollback(map[string]bool{"p-live": true}); err != nil {
		t.Fatal(err)
	}
	sbPath, err := st.ScrollbackPath("p-orig")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(sbPath); err != nil {
		t.Errorf("protected snapshot scrollback pruned: %v", err)
	}

	// Unprotecting a different path leaves src protected.
	if err := st.Unprotect(es[len(es)-1].Path); err != nil {
		t.Fatal(err)
	}
	if got := protectedPaths(st); !slices.Equal(got, []string{src.Path}) {
		t.Errorf("Protected after Unprotect(other) = %v, want [%s]", got, src.Path)
	}

	// Unprotecting src clears protection and allows the next write to prune it.
	if err := st.Unprotect(src.Path); err != nil {
		t.Fatal(err)
	}
	if got := protectedPaths(st); len(got) != 0 {
		t.Errorf("Protected after Unprotect(src) = %v, want empty", got)
	}
	last := snapOf(sess("proj-b", win("w2", pane("p-live", "/live"))))
	last.Time = base.Add(6 * time.Minute)
	if _, err := st.Write(last, "", 2); err != nil {
		t.Fatal(err)
	}
	es, err = st.Entries()
	if err != nil {
		t.Fatal(err)
	}
	if len(es) != 2 {
		t.Fatalf("entries after unprotect = %d, want 2", len(es))
	}
	for _, e := range es {
		if e.Path == src.Path {
			t.Errorf("unprotected snapshot %s was not pruned", src.Path)
		}
	}
}

func TestStoreProtectMultipleAndCap(t *testing.T) {
	t.Parallel()
	st := &Store{Dir: t.TempDir()}
	base := time.Date(2026, 11, 3, 14, 0, 0, 0, time.UTC)

	writeSnap := func(minute int, cwd string) Entry {
		t.Helper()
		s := snapOf(sess("proj-a", win("w1", pane("p1", cwd))))
		s.Time = base.Add(time.Duration(minute) * time.Minute)
		e, err := st.Write(s, "", 2)
		if err != nil {
			t.Fatal(err)
		}
		return e
	}

	// Two failed restores in a row keep both snapshots protected past
	// Write replacement and prune.
	snapA := writeSnap(0, "/a")
	if err := st.Protect(snapA.Path); err != nil {
		t.Fatal(err)
	}
	snapB := writeSnap(1, "/b")
	if err := st.Protect(snapB.Path); err != nil {
		t.Fatal(err)
	}
	if got := protectedPaths(st); !slices.Equal(got, []string{snapA.Path, snapB.Path}) {
		t.Fatalf("Protected = %v, want [%s %s]", got, snapA.Path, snapB.Path)
	}

	// Attempting to replace either protected snapshot keeps both intact.
	rep1 := snapOf(sess("proj-a", win("w1", pane("p1", "/rep1"))))
	rep1.Time = base.Add(2 * time.Minute)
	if _, err := st.Write(rep1, snapA.Path, 2); err != nil {
		t.Fatal(err)
	}
	rep2 := snapOf(sess("proj-a", win("w1", pane("p1", "/rep2"))))
	rep2.Time = base.Add(3 * time.Minute)
	if _, err := st.Write(rep2, snapB.Path, 2); err != nil {
		t.Fatal(err)
	}

	// Additional writes beyond keep prune unprotected snapshots while
	// keeping both protected snapshots and keep unprotected ones.
	writeSnap(4, "/d4")
	writeSnap(5, "/d5")
	es, err := st.Entries()
	if err != nil {
		t.Fatal(err)
	}
	if len(es) != 4 || es[0].Path != snapA.Path || es[1].Path != snapB.Path {
		t.Fatalf("entries = %v, want [%s %s] plus 2 newest", es, snapA.Path, snapB.Path)
	}

	// Cap at maxProtected (3): protecting snapC and snapD drops oldest (snapA).
	snapC := writeSnap(6, "/c")
	if err := st.Protect(snapC.Path); err != nil {
		t.Fatal(err)
	}
	// Re-protecting snapB moves it to newest without duplicating it.
	if err := st.Protect(snapB.Path); err != nil {
		t.Fatal(err)
	}
	if got := protectedPaths(st); !slices.Equal(got, []string{snapA.Path, snapC.Path, snapB.Path}) {
		t.Fatalf("Protected after re-protect = %v, want [A C B]", got)
	}
	snapD := writeSnap(7, "/d")
	if err := st.Protect(snapD.Path); err != nil {
		t.Fatal(err)
	}
	if got := protectedPaths(st); !slices.Equal(got, []string{snapC.Path, snapB.Path, snapD.Path}) {
		t.Fatalf("Protected after cap overflow = %v, want [C B D]", got)
	}

	// Deleting a protected file externally frees its slot on the next Protect.
	if err := os.Remove(snapC.Path); err != nil {
		t.Fatal(err)
	}
	snapE := writeSnap(8, "/e")
	if err := st.Protect(snapE.Path); err != nil {
		t.Fatal(err)
	}
	if got := protectedPaths(st); !slices.Equal(got, []string{snapB.Path, snapD.Path, snapE.Path}) {
		t.Fatalf("Protected after stale file pruned = %v, want [B D E]", got)
	}

	// Unprotecting one leaves the others pinned.
	if err := st.Unprotect(snapD.Path); err != nil {
		t.Fatal(err)
	}
	if got := protectedPaths(st); !slices.Equal(got, []string{snapB.Path, snapE.Path}) {
		t.Fatalf("Protected after Unprotect(D) = %v, want [B E]", got)
	}
}

func TestStoreProtectRelativePath(t *testing.T) {
	st := &Store{Dir: t.TempDir()}
	base := time.Date(2026, 11, 3, 14, 0, 0, 0, time.UTC)

	orig := snapOf(sess("proj-a", win("w1", pane("p1", "/orig"))))
	orig.Time = base
	src, err := st.Write(orig, "", 2)
	if err != nil {
		t.Fatal(err)
	}

	t.Chdir(st.Dir)
	rel := "./snapshots/" + filepath.Base(src.Path)
	if err := st.Protect(rel); err != nil {
		t.Fatal(err)
	}
	if got := protectedPaths(st); !slices.Equal(got, []string{src.Path}) {
		t.Fatalf("Protected after Protect(%q) = %v, want [%s]", rel, got, src.Path)
	}

	// Write with a relative replace path does not replace the protected snapshot.
	next := snapOf(sess("proj-a", win("w1", pane("p1", "/next"))))
	next.Time = base.Add(time.Minute)
	if _, err := st.Write(next, rel, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Load(src.Path); err != nil {
		t.Fatalf("protected snapshot replaced via relative path: %v", err)
	}

	// Unprotect with a relative path clears the protection.
	if err := st.Unprotect(rel); err != nil {
		t.Fatal(err)
	}
	if got := protectedPaths(st); len(got) != 0 {
		t.Fatalf("Protected after Unprotect(%q) = %v, want empty", rel, got)
	}
}

// protectedPaths is the paths of the protected snapshots, oldest first.
func protectedPaths(s *Store) []string {
	var paths []string
	for _, name := range s.protectedNames() {
		paths = append(paths, filepath.Join(s.snapDir(), name))
	}
	return paths
}
