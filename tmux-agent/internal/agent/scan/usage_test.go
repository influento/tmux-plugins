package scan

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/scan/scantest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

func usageEnv(t *testing.T) (*Config, *scantest.UsageAgent, string) {
	t.Helper()
	a := &scantest.UsageAgent{Dir: t.TempDir()}
	c := testConfig(t)
	return c, a, filepath.Join(a.Dir, scantest.SessionA+".jsonl")
}

func scan(t *testing.T, c *Config, a *scantest.UsageAgent) int {
	t.Helper()
	n, err := c.ScanUsage(context.Background(), a)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func output(t *testing.T, c *Config) map[string]int64 {
	t.Helper()
	u, ok, err := c.Store.LoadUsage("fakeagent", scantest.SessionA)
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
	c, a, path := usageEnv(t)
	scantest.WriteLines(t, path, false, "2026-01-05T10:01:00Z model-a 5", "2026-01-05T10:59:00Z model-a 7", "2026-01-05T11:00:00Z model-b 1")
	if n := scan(t, c, a); n != 1 {
		t.Fatalf("first pass changed %d tallies", n)
	}
	got := output(t, c)
	if got["2026-01-05T10 model-a"] != 12 || got["2026-01-05T11 model-b"] != 1 || len(got) != 2 {
		t.Errorf("tally = %v", got)
	}
	u, _, _ := c.Store.LoadUsage("fakeagent", scantest.SessionA)
	if u.Cwd != "/proj-a" || u.Title != "fix the build" || u.Transcript != path {
		t.Errorf("tally = %+v", u)
	}

	t.Run("nothing new reads nothing", func(t *testing.T) {
		reads := a.Reads
		if n := scan(t, c, a); n != 0 || a.Reads != reads {
			t.Errorf("changed %d, read %d times", n, a.Reads-reads)
		}
	})
	t.Run("what is new adds", func(t *testing.T) {
		scantest.WriteLines(t, path, true, "2026-01-05T10:30:00Z model-a 100")
		scan(t, c, a)
		if got := output(t, c); got["2026-01-05T10 model-a"] != 112 {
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
		if n := scan(t, c, a); n != 0 {
			t.Errorf("changed %d tallies", n)
		}
		if got := output(t, c); got["2026-01-05T10 model-a"] != 112 {
			t.Errorf("tally = %v", got)
		}
	})
	t.Run("a shorter transcript is read anew", func(t *testing.T) {
		scantest.WriteLines(t, path, false, "2026-01-06T09:00:00Z model-c 3")
		scan(t, c, a)
		if got := output(t, c); got["2026-01-06T09 model-c"] != 3 || len(got) != 1 {
			t.Errorf("tally = %v", got)
		}
	})
	t.Run("a deleted transcript leaves the tally", func(t *testing.T) {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		scan(t, c, a)
		if got := output(t, c); got["2026-01-06T09 model-c"] != 3 {
			t.Errorf("tally = %v", got)
		}
	})
}

// Two passes at once count each call once: the one that writes second
// finds the tally moved, and drops its read.
func TestScanUsageRace(t *testing.T) {
	c, a, path := usageEnv(t)
	scantest.WriteLines(t, path, false, "2026-01-05T10:01:00Z model-a 5")
	a.During = func() {
		a.During = nil
		scan(t, c, a) // the other pass, done before this read
	}
	scan(t, c, a)
	if got := output(t, c); got["2026-01-05T10 model-a"] != 5 {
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
			c, a, path := usageEnv(t)
			scantest.WriteLines(t, path, false, "2026-01-05T10:01:00Z model-a 5")
			p := filepath.Join(c.Store.Dir, "sessions", "fakeagent", scantest.SessionA, "usage.json")
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(tc.raw), 0o600); err != nil {
				t.Fatal(err)
			}
			scan(t, c, a)
			if got := output(t, c); got["2026-01-05T10 model-a"] != 5 {
				t.Errorf("tally = %v", got)
			}
		})
	}
}

// A tally keeps each call's effort beside its model.
func TestScanUsageEffort(t *testing.T) {
	c, a, path := usageEnv(t)
	scantest.WriteLines(t, path, false, "2026-01-05T10:01:00Z model-a 5 high", "2026-01-05T10:02:00Z model-a 7 low",
		"2026-01-05T10:03:00Z model-a 1 high", "2026-01-05T10:04:00Z model-a 2")
	scan(t, c, a)
	u, _, _ := c.Store.LoadUsage("fakeagent", scantest.SessionA)
	got := u.Hours["2026-01-05T10"]["model-a"]
	if got["high"].Output != 6 || got["low"].Output != 7 || got[""].Output != 2 || len(got) != 3 || u.Version != spec.UsageVersion {
		t.Errorf("tally = %+v, version %d", got, u.Version)
	}
}

// A tally an older version read is read again from its start, once; one
// whose transcript is gone stays as it was.
func TestScanUsageOlderVersion(t *testing.T) {
	c, a, path := usageEnv(t)
	scantest.WriteLines(t, path, false, "2026-01-05T10:01:00Z model-a 5 high")
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	old := store.Usage{Agent: "fakeagent", Session: scantest.SessionA, Offset: fi.Size(), Transcript: path}
	old.Add(time.Date(2026, 1, 5, 10, 1, 0, 0, time.UTC), "model-a", "", store.Tokens{Output: 5})
	if err := c.Store.SaveUsage(old); err != nil {
		t.Fatal(err)
	}
	if n := scan(t, c, a); n != 1 {
		t.Fatalf("changed %d tallies, want the old one read again", n)
	}
	u, _, _ := c.Store.LoadUsage("fakeagent", scantest.SessionA)
	if got := u.Hours["2026-01-05T10"]["model-a"]; got["high"].Output != 5 || len(got) != 1 || u.Version != spec.UsageVersion {
		t.Errorf("tally = %+v", u)
	}
	reads := a.Reads
	if n := scan(t, c, a); n != 0 || a.Reads != reads {
		t.Errorf("second pass changed %d, read %d times", n, a.Reads-reads)
	}

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := c.Store.SaveUsage(old); err != nil {
		t.Fatal(err)
	}
	scan(t, c, a)
	if u, _, _ := c.Store.LoadUsage("fakeagent", scantest.SessionA); u.Hours["2026-01-05T10"]["model-a"][""].Output != 5 || u.Version != 0 {
		t.Errorf("tally without its transcript = %+v", u)
	}
}

// A session that claude -p made and an interactive process went on with is
// no one-shot run any more.
func TestScanUsageInteractive(t *testing.T) {
	c, a, path := usageEnv(t)
	a.OneShot = true
	oneShot := func() bool {
		t.Helper()
		if _, err := c.ScanUsage(context.Background(), a); err != nil {
			t.Fatal(err)
		}
		u, ok, err := c.Store.LoadUsage(a.Name(), scantest.SessionA)
		if err != nil || !ok {
			t.Fatalf("tally: %v, %v", ok, err)
		}
		return u.OneShot
	}
	scantest.WriteLines(t, path, false, "2026-01-01T10:00:00Z m 1")
	if !oneShot() {
		t.Fatal("fixture: no one-shot run")
	}
	a.Interactive = true
	scantest.WriteLines(t, path, true, "2026-01-01T10:01:00Z m 1")
	if oneShot() {
		t.Error("still a one-shot run")
	}
}
