package agent

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"

	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// usageAgent stands in for an adapter whose transcripts hold one call per
// line: "<RFC 3339 time> <model> <output tokens> [<effort>]".
type usageAgent struct {
	dir   string
	reads int
	// oneShot and interactive are what a read tells.
	oneShot, interactive bool
	during               func() // runs in each read, as another pass could
}

func (*usageAgent) Name() string    { return "fakeagent" }
func (*usageAgent) Command() string { return "fakeagent" }

func (u *usageAgent) Transcripts(func(string) string) ([]SessionFiles, error) {
	return []SessionFiles{{Session: sessionA, Transcript: filepath.Join(u.dir, sessionA+".jsonl")}}, nil
}

func (u *usageAgent) ReadUsage(transcript string, from int64, recent []string) (spec.UsageRead, error) {
	u.reads++
	if u.during != nil {
		u.during()
	}
	f, err := os.Open(transcript)
	if err != nil {
		return spec.UsageRead{}, err
	}
	defer func() { _ = f.Close() }()
	if _, err := f.Seek(from, 0); err != nil {
		return spec.UsageRead{}, err
	}
	read := spec.UsageRead{To: from, Cwd: "/proj-a", OneShot: u.oneShot, Interactive: u.interactive}
	r := bufio.NewReader(f)
	for {
		line, err := r.ReadString('\n')
		if err == io.EOF {
			return read, nil // a line still being written waits
		}
		if err != nil {
			return read, err
		}
		read.To += int64(len(line))
		fields := strings.Fields(line)
		at, _ := time.Parse(time.RFC3339, fields[0])
		n, _ := strconv.ParseInt(fields[2], 10, 64)
		c := spec.Call{At: at, Model: fields[1], Tokens: spec.Tokens{Output: n}}
		if len(fields) > 3 {
			c.Effort = fields[3]
		}
		read.Calls = append(read.Calls, c)
	}
}

func (*usageAgent) Title(string) (string, bool) { return "fix the build", false }

func usageEnv(t *testing.T) (*Env, *usageAgent, string) {
	t.Helper()
	a := &usageAgent{dir: t.TempDir()}
	e := &Env{Store: &store.Store{Dir: t.TempDir()}, LockPath: filepath.Join(t.TempDir(), "lock")}
	return e, a, filepath.Join(a.dir, sessionA+".jsonl")
}

func writeLines(t *testing.T, path string, appendTo bool, lines ...string) {
	t.Helper()
	flags := os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	if appendTo {
		flags = os.O_CREATE | os.O_WRONLY | os.O_APPEND
	}
	f, err := os.OpenFile(path, flags, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := f.Close(); err != nil {
			t.Error(err)
		}
	}()
	if _, err := f.WriteString(strings.Join(lines, "\n") + "\n"); err != nil {
		t.Fatal(err)
	}
}

func scan(t *testing.T, e *Env, a *usageAgent) int {
	t.Helper()
	n, err := e.ScanUsage(context.Background(), a, func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func output(t *testing.T, e *Env) map[string]int64 {
	t.Helper()
	u, ok, err := e.Store.LoadUsage("fakeagent", sessionA)
	if err != nil || !ok {
		t.Fatalf("tally: %v, %v", ok, err)
	}
	out := map[string]int64{}
	for h, models := range u.Hours {
		for m, efforts := range models {
			for _, tok := range efforts {
				out[h+" "+m] += tok.Output
			}
		}
	}
	return out
}

func TestScanUsage(t *testing.T) {
	e, a, path := usageEnv(t)
	writeLines(t, path, false, "2026-01-05T10:01:00Z model-a 5", "2026-01-05T10:59:00Z model-a 7", "2026-01-05T11:00:00Z model-b 1")
	if n := scan(t, e, a); n != 1 {
		t.Fatalf("first pass changed %d tallies", n)
	}
	got := output(t, e)
	if got["2026-01-05T10 model-a"] != 12 || got["2026-01-05T11 model-b"] != 1 || len(got) != 2 {
		t.Errorf("tally = %v", got)
	}
	u, _, _ := e.Store.LoadUsage("fakeagent", sessionA)
	if u.Cwd != "/proj-a" || u.Title != "fix the build" || u.Transcript != path {
		t.Errorf("tally = %+v", u)
	}

	t.Run("nothing new reads nothing", func(t *testing.T) {
		reads := a.reads
		if n := scan(t, e, a); n != 0 || a.reads != reads {
			t.Errorf("changed %d, read %d times", n, a.reads-reads)
		}
	})
	t.Run("what is new adds", func(t *testing.T) {
		writeLines(t, path, true, "2026-01-05T10:30:00Z model-a 100")
		scan(t, e, a)
		if got := output(t, e); got["2026-01-05T10 model-a"] != 112 {
			t.Errorf("tally = %v", got)
		}
	})
	t.Run("a line still being written changes nothing", func(t *testing.T) {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, err = f.WriteString("2026-01-05T10:40:00Z mod")
		if err := errors.Join(err, f.Close()); err != nil {
			t.Fatal(err)
		}
		if n := scan(t, e, a); n != 0 {
			t.Errorf("changed %d tallies", n)
		}
		if got := output(t, e); got["2026-01-05T10 model-a"] != 112 {
			t.Errorf("tally = %v", got)
		}
	})
	t.Run("a shorter transcript is read anew", func(t *testing.T) {
		writeLines(t, path, false, "2026-01-06T09:00:00Z model-c 3")
		scan(t, e, a)
		if got := output(t, e); got["2026-01-06T09 model-c"] != 3 || len(got) != 1 {
			t.Errorf("tally = %v", got)
		}
	})
	t.Run("a deleted transcript leaves the tally", func(t *testing.T) {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		scan(t, e, a)
		if got := output(t, e); got["2026-01-06T09 model-c"] != 3 {
			t.Errorf("tally = %v", got)
		}
	})
}

// Two passes at once count each call once: the one that writes second
// finds the tally moved, and drops its read.
func TestScanUsageRace(t *testing.T) {
	e, a, path := usageEnv(t)
	writeLines(t, path, false, "2026-01-05T10:01:00Z model-a 5")
	a.during = func() {
		a.during = nil
		scan(t, e, a) // the other pass, done before this read
	}
	scan(t, e, a)
	if got := output(t, e); got["2026-01-05T10 model-a"] != 5 {
		t.Errorf("tally = %v, want one count of 5", got)
	}
}

func TestScanUsageDamagedTally(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
	}{
		{name: "syntax error", raw: "{"},
		{name: "wrong type", raw: "[]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, a, path := usageEnv(t)
			writeLines(t, path, false, "2026-01-05T10:01:00Z model-a 5")
			p := filepath.Join(e.Store.Dir, "sessions", "fakeagent", sessionA, "usage.json")
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(tc.raw), 0o600); err != nil {
				t.Fatal(err)
			}
			scan(t, e, a)
			if got := output(t, e); got["2026-01-05T10 model-a"] != 5 {
				t.Errorf("tally = %v", got)
			}
		})
	}
}

// A tally keeps each call's effort beside its model.
func TestScanUsageEffort(t *testing.T) {
	e, a, path := usageEnv(t)
	writeLines(t, path, false, "2026-01-05T10:01:00Z model-a 5 high", "2026-01-05T10:02:00Z model-a 7 low",
		"2026-01-05T10:03:00Z model-a 1 high", "2026-01-05T10:04:00Z model-a 2")
	scan(t, e, a)
	u, _, _ := e.Store.LoadUsage("fakeagent", sessionA)
	got := u.Hours["2026-01-05T10"]["model-a"]
	if got["high"].Output != 6 || got["low"].Output != 7 || got[""].Output != 2 || len(got) != 3 || u.Version != UsageVersion {
		t.Errorf("tally = %+v, version %d", got, u.Version)
	}
}

// A tally an older version read is read again from its start, once; one
// whose transcript is gone stays as it was.
func TestScanUsageOlderVersion(t *testing.T) {
	e, a, path := usageEnv(t)
	writeLines(t, path, false, "2026-01-05T10:01:00Z model-a 5 high")
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	old := store.Usage{Agent: "fakeagent", Session: sessionA, Offset: fi.Size(), Transcript: path}
	old.Add(time.Date(2026, 1, 5, 10, 1, 0, 0, time.UTC), "model-a", "", store.Tokens{Output: 5})
	if err := e.Store.SaveUsage(old); err != nil {
		t.Fatal(err)
	}
	if n := scan(t, e, a); n != 1 {
		t.Fatalf("changed %d tallies, want the old one read again", n)
	}
	u, _, _ := e.Store.LoadUsage("fakeagent", sessionA)
	if got := u.Hours["2026-01-05T10"]["model-a"]; got["high"].Output != 5 || len(got) != 1 || u.Version != UsageVersion {
		t.Errorf("tally = %+v", u)
	}
	reads := a.reads
	if n := scan(t, e, a); n != 0 || a.reads != reads {
		t.Errorf("second pass changed %d, read %d times", n, a.reads-reads)
	}

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := e.Store.SaveUsage(old); err != nil {
		t.Fatal(err)
	}
	scan(t, e, a)
	if u, _, _ := e.Store.LoadUsage("fakeagent", sessionA); u.Hours["2026-01-05T10"]["model-a"][""].Output != 5 || u.Version != 0 {
		t.Errorf("tally without its transcript = %+v", u)
	}
}

// A session that claude -p made and an interactive process went on with is
// no one-shot run any more.
func TestScanUsageInteractive(t *testing.T) {
	e, a, path := usageEnv(t)
	a.oneShot = true
	oneShot := func() bool {
		t.Helper()
		if _, err := e.ScanUsage(context.Background(), a, os.Getenv); err != nil {
			t.Fatal(err)
		}
		u, ok, err := e.Store.LoadUsage(a.Name(), sessionA)
		if err != nil || !ok {
			t.Fatalf("tally: %v, %v", ok, err)
		}
		return u.OneShot
	}
	writeLines(t, path, false, "2026-01-01T10:00:00Z m 1")
	if !oneShot() {
		t.Fatal("fixture: no one-shot run")
	}
	a.interactive = true
	writeLines(t, path, true, "2026-01-01T10:01:00Z m 1")
	if oneShot() {
		t.Error("still a one-shot run")
	}
}
