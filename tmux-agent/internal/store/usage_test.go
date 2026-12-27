package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUsageSaveOmitsLegacyHours(t *testing.T) {
	s := &Store{Dir: t.TempDir()}
	at := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
	u := Usage{Agent: "fakeagent", Session: "s1", Version: 1}
	u.Add(at, "model-a", "high", Tokens{Output: 5})
	u.Add(at, "model-a", "low", Tokens{Output: 2})
	if err := s.SaveUsage(u); err != nil {
		t.Fatal(err)
	}

	p, err := s.usagePath("fakeagent", "s1")
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	if _, hasLegacy := raw["hours"]; hasLegacy {
		t.Fatalf("saved tally still contains legacy hours field: %s", data)
	}
	if _, hasByHour := raw["by_hour"]; !hasByHour {
		t.Fatalf("saved tally missing by_hour field: %s", data)
	}

	got, ok, err := s.LoadUsage("fakeagent", "s1")
	if err != nil || !ok || got.Version != 1 || got.Hours["2026-01-05T10"]["model-a"]["high"].Output != 5 || got.Hours["2026-01-05T10"]["model-a"]["low"].Output != 2 || len(got.Hours["2026-01-05T10"]["model-a"]) != 2 {
		t.Fatalf("loaded = %+v, ok=%v, err=%v", got, ok, err)
	}
}

func TestUsageSaveIsCompact(t *testing.T) {
	t.Parallel()
	s := &Store{Dir: t.TempDir()}
	u := Usage{Agent: "fakeagent", Session: "s1", Contexts: map[string][]int64{"2026-01-05T10": {1000, 2000, 3000}}}
	if err := s.SaveUsage(u); err != nil {
		t.Fatal(err)
	}
	p, err := s.usagePath("fakeagent", "s1")
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if want := `"contexts":{"2026-01-05T10":[1000,2000,3000]}`; !strings.Contains(string(data), want) {
		t.Errorf("tally = %s, want it to contain %s", data, want)
	}
}

func TestUsageLoadCompatibility(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		raw     string
		version int
		effort  string
		output  int64
	}{
		{
			name:    "legacy version 0 hours",
			raw:     `{"agent":"fakeagent","session_id":"s1","hours":{"2026-01-05T10":{"model-a":{"output":8}}}}`,
			version: 0,
			effort:  "",
			output:  8,
		},
		{
			name:    "versioned tally ignores legacy hours",
			raw:     `{"agent":"fakeagent","session_id":"s1","version":1,"by_hour":{"2026-01-05T10":{"model-a":{"high":{"output":5}}}},"hours":{"2026-01-05T10":{"model-a":{"output":99}}}}`,
			version: 1,
			effort:  "high",
			output:  5,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := &Store{Dir: t.TempDir()}
			p, err := s.usagePath("fakeagent", "s1")
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(tc.raw), 0o600); err != nil {
				t.Fatal(err)
			}

			got, ok, err := s.LoadUsage("fakeagent", "s1")
			if err != nil || !ok || got.Version != tc.version || got.Hours["2026-01-05T10"]["model-a"][tc.effort].Output != tc.output || len(got.Hours["2026-01-05T10"]["model-a"]) != 1 {
				t.Fatalf("loaded tally = %+v, ok=%v, err=%v", got, ok, err)
			}
		})
	}
}

func TestAllUsageSkipsDamagedRecords(t *testing.T) {
	t.Parallel()
	s := &Store{Dir: t.TempDir()}
	if err := s.SaveUsage(Usage{Agent: "agent-a", Session: "good", Offset: 42}); err != nil {
		t.Fatal(err)
	}
	for id, raw := range map[string]string{
		"bad-syntax": "{not json",
		"bad-empty":  "",
		"bad-array":  "[]",
		"bad-string": `"bare"`,
		"bad-field":  `{"offset":"bad"}`,
	} {
		p := filepath.Join(s.Dir, "sessions", "agent-a", id, "usage.json")
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	all, err := s.AllUsage("agent-a")
	if err != nil {
		t.Fatalf("AllUsage: %v", err)
	}
	if len(all) != 1 || all[0].Session != "good" || all[0].Offset != 42 {
		t.Errorf("AllUsage = %+v; want only session good", all)
	}

	// Non-JSON I/O errors are still returned.
	dirErr := filepath.Join(s.Dir, "sessions", "agent-a", "bad-dir", "usage.json")
	if err := os.MkdirAll(dirErr, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AllUsage("agent-a"); err == nil {
		t.Error("AllUsage succeeded when usage.json is a directory")
	}
}
