package gate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A box is capped only once the sample is recorded: caps no record names
// would stay on for good.
func TestCapRecordsFirst(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	slice := filepath.Join(dir, "agents.slice")
	box := filepath.Join(slice, "agent-2.scope")
	if err := os.MkdirAll(box, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"cpu.max": "max 100000\n", "cpu.stat": "throttled_usec 0\n"} {
		if err := os.WriteFile(filepath.Join(box, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	jobs := filepath.Join(dir, "jobs")
	if err := os.WriteFile(jobs, nil, 0o600); err != nil { // a file: no record can be written in it
		t.Fatal(err)
	}
	_, err := Dir{Path: jobs}.Cap(Boxes{Slice: slice}, Job{ID: "x", Name: "x"}, "agent-1.scope", time.Now())
	if err == nil {
		t.Error("Cap with no place for its record: no error")
	}
	got, err := os.ReadFile(filepath.Join(box, "cpu.max"))
	if err != nil {
		t.Fatal(err)
	}
	if v := strings.TrimSpace(string(got)); v != "max 100000" {
		t.Errorf("agent-2's cpu.max: %q, want max 100000: capped with no record", v)
	}
}
