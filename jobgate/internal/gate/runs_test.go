package gate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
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

func TestSpreadOfUnsortedTimes(t *testing.T) {
	t.Parallel()
	v := []int64{70, 100, 20, 50, 90, 10, 60, 30, 80, 40}
	in := slices.Clone(v)
	if got, want := spread(v), (Spread{P50: 50, P90: 90, Max: 100}); got != want {
		t.Errorf("spread(%v) = %+v, want %+v", in, got, want)
	}
	if !slices.Equal(v, in) {
		t.Errorf("spread changed its input to %v, want %v", v, in)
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
	got := stats(runs)
	want := []KeyStats{
		{Key: "a", Runs: 10, Wait: Spread{P50: 5000, P90: 9000, Max: 10000}, Run: Spread{P50: 50000, P90: 90000, Max: 100000}},
		{Key: "b", Runs: 1, Wait: Spread{}, Run: Spread{P50: 500, P90: 500, Max: 500}},
	}
	if len(got) != len(want) {
		t.Fatalf("stats = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("stats[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestExpect(t *testing.T) {
	t.Parallel()
	runs := []Run{{Key: "gate", RunMS: 30000}, {Key: "gate", RunMS: 90000}, {Key: "gate", RunMS: 60000}, {Key: "tests", RunMS: 1}}
	if _, got := Classify(runs, "gate"); got != 60*time.Second {
		t.Errorf("Classify(gate) = %v, want 1m0s", got)
	}
	if _, got := Classify(runs, "new"); got != unknownExpect {
		t.Errorf("Classify(new) = %v, want %v", got, unknownExpect)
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
	if class, got := Classify(runs, "failing"); class != Unknown || got != unknownExpect {
		t.Errorf("Classify(failing) = %s, %v; want unknown, %v", class, got, unknownExpect)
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

func TestReadRunsStreamingCases(t *testing.T) {
	t.Parallel()

	t.Run("empty file", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "empty.jsonl")
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		runs, err := ReadRuns(path)
		if err != nil || runs != nil {
			t.Errorf("ReadRuns(empty) = %v, %v; want nil, nil", runs, err)
		}
	})

	t.Run("directory returns read error", func(t *testing.T) {
		t.Parallel()
		if _, err := ReadRuns(t.TempDir()); err == nil {
			t.Error("ReadRuns(dir) = nil error, want non-nil")
		}
	})

	t.Run("line larger than the read buffer is read whole", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "wide.jsonl")
		longKey := strings.Repeat("k", 100<<10)
		line, err := json.Marshal(Run{Key: longKey, RunMS: 42})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, append(line, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
		runs, err := ReadRuns(path)
		if err != nil || len(runs) != 1 || runs[0].Key != longKey || runs[0].RunMS != 42 {
			t.Errorf("ReadRuns(wide) = len %d, err %v; want 1 run with 100 KiB key", len(runs), err)
		}
	})

	t.Run("lines over 1 MiB cost no other line", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "toolong.jsonl")
		long := strings.Repeat("k", (1<<20)+1)
		log := "{\"key\":\"a\"}\n" + long + "\n{\"key\":\"" + long + "\"}\n{\"key\":\"b\"}"
		if err := os.WriteFile(path, []byte(log), 0o600); err != nil {
			t.Fatal(err)
		}
		runs, err := ReadRuns(path)
		if err != nil {
			t.Fatalf("ReadRuns(toolong): %v", err)
		}
		if len(runs) != 3 || runs[0].Key != "a" || runs[1].Key != long || runs[2].Key != "b" {
			t.Errorf("ReadRuns(toolong) gave %d runs, want a, the long key and b", len(runs))
		}
	})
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

func TestMachineReadPartialAndMissing(t *testing.T) {
	t.Parallel()
	write := func(t *testing.T, files map[string]string) string {
		t.Helper()
		proc := t.TempDir()
		for name, body := range files {
			path := filepath.Join(proc, name)
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return proc
	}
	const validCPU = "some avg10=60.50 avg60=10.00 avg300=5.00 total=1\n"

	t.Run("missing MemAvailable returns error and drops mem fields", func(t *testing.T) {
		t.Parallel()
		proc := write(t, map[string]string{
			"pressure/cpu": validCPU,
			"meminfo":      "MemTotal: 61000000 kB\nMemFree: 9000000 kB\n",
		})
		l, err := Machine{Proc: proc}.Read()
		if err == nil {
			t.Fatal("Read with missing MemAvailable gave no error")
		}
		if want := (Load{CPUStall: 60.5}); l != want {
			t.Errorf("Read = %+v, want %+v", l, want)
		}
		if v, ok := l.memLow(DefaultLimits); ok {
			t.Errorf("memLow = %+v, want false when MemAvailable was missing", v)
		}
	})

	t.Run("zero MemAvailable is accepted as real low memory", func(t *testing.T) {
		t.Parallel()
		proc := write(t, map[string]string{
			"pressure/cpu": validCPU,
			"meminfo":      "MemTotal: 61000000 kB\nMemAvailable: 0 kB\n",
		})
		l, err := Machine{Proc: proc}.Read()
		if err != nil {
			t.Fatalf("Read with MemAvailable: 0 kB: %v", err)
		}
		if want := (Load{CPUStall: 60.5, MemTotal: 61000000 << 10, MemAvailable: 0}); l != want {
			t.Errorf("Read = %+v, want %+v", l, want)
		}
		if _, ok := l.memLow(DefaultLimits); !ok {
			t.Error("memLow = false, want true when MemAvailable is 0")
		}
	})

	t.Run("missing pressure/cpu still reads meminfo", func(t *testing.T) {
		t.Parallel()
		proc := write(t, map[string]string{
			"meminfo": "MemTotal: 60000000 kB\nMemAvailable: 2000000 kB\n",
		})
		l, err := Machine{Proc: proc}.Read()
		if err == nil {
			t.Fatal("Read without pressure/cpu gave no error")
		}
		if want := (Load{MemTotal: 60000000 << 10, MemAvailable: 2000000 << 10}); l != want {
			t.Errorf("Read = %+v, want %+v", l, want)
		}
		if _, ok := l.memLow(DefaultLimits); !ok {
			t.Error("memLow = false, want true when memory is under the floor without PSI")
		}
	})

	t.Run("missing meminfo still reads pressure/cpu", func(t *testing.T) {
		t.Parallel()
		proc := write(t, map[string]string{
			"pressure/cpu": validCPU,
		})
		l, err := Machine{Proc: proc}.Read()
		if err == nil {
			t.Fatal("Read without meminfo gave no error")
		}
		if want := (Load{CPUStall: 60.5}); l != want {
			t.Errorf("Read = %+v, want %+v", l, want)
		}
		if _, ok := l.cpuFull(DefaultLimits); !ok {
			t.Error("cpuFull = false, want true when CPU stall is over the limit without meminfo")
		}
	})
}
