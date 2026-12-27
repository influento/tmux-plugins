package gate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSpreadJSON(t *testing.T) {
	t.Parallel()
	b, err := json.Marshal(Spread{P50: 100, P90: 200, Max: 300})
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"p50":100,"p90":200,"max":300}`
	if string(b) != want {
		t.Errorf("Marshal(Spread) = %s, want %s", b, want)
	}
}

func TestStats(t *testing.T) {
	t.Parallel()
	var runs []Run
	// Key a: waits 1..10 s, runs 10..100 s.
	for i := int64(1); i <= 10; i++ {
		runs = append(runs, Run{Key: "a", WaitMS: i * 1000, RunMS: i * 10000})
	}
	runs = append(runs, Run{Key: "b", WaitMS: 0, RunMS: 500})
	got := Stats(runs)
	want := []KeyStats{
		{Key: "a", Runs: 10, Wait: Spread{P50: 5000, P90: 9000, Max: 10000}, Run: Spread{P50: 50000, P90: 90000, Max: 100000}},
		{Key: "b", Runs: 1, Wait: Spread{}, Run: Spread{P50: 500, P90: 500, Max: 500}},
	}
	if len(got) != len(want) {
		t.Fatalf("Stats = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("Stats[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestExpect(t *testing.T) {
	t.Parallel()
	runs := []Run{{Key: "gate", RunMS: 30000}, {Key: "gate", RunMS: 90000}, {Key: "gate", RunMS: 60000}, {Key: "tests", RunMS: 1}}
	if _, got := Classify(runs, "gate"); got != 60*time.Second {
		t.Errorf("Classify(gate) = %v, want 1m0s", got)
	}
	if _, got := Classify(runs, "new"); got != UnknownExpect {
		t.Errorf("Classify(new) = %v, want %v", got, UnknownExpect)
	}
}

func TestExpectIgnoresFailedRuns(t *testing.T) {
	t.Parallel()
	runs := []Run{
		{Key: "suite", RunMS: 120000, Exit: 0},
		{Key: "suite", RunMS: 150000, Exit: 0},
		{Key: "suite", RunMS: 1000, Exit: 1},
		{Key: "suite", RunMS: 500, Exit: 2},
		{Key: "suite", RunMS: 100, Exit: 127},
		{Key: "suite", RunMS: 2000, Exit: 130},
		{Key: "failing", RunMS: 500, Exit: 1},
		{Key: "failing", RunMS: 100, Exit: 127},
		{Key: "failing", RunMS: 2000, Exit: 130},
	}
	if class, got := Classify(runs, "suite"); class != Long || got != 120*time.Second {
		t.Errorf("Classify(suite) = %s, %v; want long, 2m0s", class, got)
	}
	if class, got := Classify(runs, "failing"); class != Unknown || got != UnknownExpect {
		t.Errorf("Classify(failing) = %s, %v; want unknown, %v", class, got, UnknownExpect)
	}
}

func TestReadRunsSkipsBrokenLines(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "runs.jsonl")
	if err := os.WriteFile(path, []byte("{\"key\":\"a\",\"run_ms\":5}\nnot json\n{\"key\":\"b\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runs, err := ReadRuns(path)
	if err != nil || len(runs) != 2 || runs[0].Key != "a" || runs[1].Key != "b" {
		t.Errorf("ReadRuns = %+v, %v; want runs a and b", runs, err)
	}
	if runs, err := ReadRuns(filepath.Join(t.TempDir(), "none")); err != nil || runs != nil {
		t.Errorf("ReadRuns(missing) = %v, %v; want none", runs, err)
	}
}

func TestMachineRead(t *testing.T) {
	t.Parallel()
	proc := t.TempDir()
	if err := os.MkdirAll(filepath.Join(proc, "pressure"), 0o700); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"pressure/cpu": "some avg10=6.21 avg60=9.27 avg300=3.63 total=1\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=0\n",
		"meminfo":      "MemTotal:       61000000 kB\nMemFree:  9000000 kB\nMemAvailable:   35000000 kB\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(proc, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	l, err := Machine{Proc: proc}.Read()
	if err != nil {
		t.Fatal(err)
	}
	if want := (Load{CPUStall: 6.21, MemTotal: 61000000 << 10, MemAvailable: 35000000 << 10}); l != want {
		t.Errorf("Read = %+v, want %+v", l, want)
	}
	if _, err := (Machine{Proc: t.TempDir()}).Read(); err == nil {
		t.Error("Read of an empty proc folder gave no error")
	}
}
