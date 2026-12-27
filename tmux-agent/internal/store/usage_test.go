package store

import (
	"encoding/json"
	"os"
	"path/filepath"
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

func TestUsageLoadLegacyVersion0(t *testing.T) {
	s := &Store{Dir: t.TempDir()}
	p, err := s.usagePath("fakeagent", "s1")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	legacy := `{"agent":"fakeagent","session_id":"s1","hours":{"2026-01-05T10":{"model-a":{"output":8}}}}`
	if err := os.WriteFile(p, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}

	got, ok, err := s.LoadUsage("fakeagent", "s1")
	if err != nil || !ok || got.Version != 0 || got.Hours["2026-01-05T10"]["model-a"][""].Output != 8 || len(got.Hours["2026-01-05T10"]["model-a"]) != 1 {
		t.Fatalf("loaded legacy tally = %+v, ok=%v, err=%v", got, ok, err)
	}
}

func TestUsageLoadIgnoresLegacyHoursOnVersionedTally(t *testing.T) {
	s := &Store{Dir: t.TempDir()}
	p, err := s.usagePath("fakeagent", "s1")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	both := `{"agent":"fakeagent","session_id":"s1","version":1,"by_hour":{"2026-01-05T10":{"model-a":{"high":{"output":5}}}},"hours":{"2026-01-05T10":{"model-a":{"output":99}}}}`
	if err := os.WriteFile(p, []byte(both), 0o600); err != nil {
		t.Fatal(err)
	}

	got, ok, err := s.LoadUsage("fakeagent", "s1")
	if err != nil || !ok || got.Version != 1 || got.Hours["2026-01-05T10"]["model-a"]["high"].Output != 5 || len(got.Hours["2026-01-05T10"]["model-a"]) != 1 {
		t.Fatalf("loaded versioned tally = %+v, ok=%v, err=%v", got, ok, err)
	}
}
