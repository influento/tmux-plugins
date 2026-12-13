package gate

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"math"
	"os"
	"slices"
	"time"
)

// Run is a line of the log of runs: one job, from its ask to its end.
type Run struct {
	Key    string    `json:"key"`
	Kind   Kind      `json:"kind"`
	Asked  time.Time `json:"asked"`
	WaitMS int64     `json:"wait_ms"`
	RunMS  int64     `json:"run_ms"`
	Exit   int       `json:"exit"`
	// Why is the last reason it waited for.
	Why string `json:"why,omitempty"`
	// Forced: it waited its longest and ran anyway.
	Forced bool `json:"forced,omitempty"`
	// Released: an exclusive run that held back past its time.
	Released bool `json:"released,omitempty"`
}

// ReadRuns reads the log of runs; a missing log has none. A line it cannot
// read is skipped: an older or broken line costs only itself.
func ReadRuns(path string) ([]Run, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var runs []Run
	s := bufio.NewScanner(bytes.NewReader(b))
	for s.Scan() {
		var r Run
		if json.Unmarshal(s.Bytes(), &r) == nil {
			runs = append(runs, r)
		}
	}
	return runs, s.Err()
}

// UnknownExpect is the run time of a key with no runs yet: a new command
// neither jumps ahead of a short gate nor starves behind long ones.
const UnknownExpect = 60 * time.Second

// expectOver is how many of a key's last runs its expected time takes.
const expectOver = 20

// Expect is the median run time of key's last runs.
func Expect(runs []Run, key string) time.Duration {
	var ms []int64
	for _, r := range slices.Backward(runs) {
		if r.Key == key {
			ms = append(ms, r.RunMS)
			if len(ms) == expectOver {
				break
			}
		}
	}
	if len(ms) == 0 {
		return UnknownExpect
	}
	return time.Duration(percentile(ms, 0.5)) * time.Millisecond
}

// Spread is a median, a p90 and the worst of a list of times.
type Spread struct {
	P50, P90, Max int64 // ms
}

// KeyStats are one key's runs.
type KeyStats struct {
	Key  string `json:"key"`
	Runs int    `json:"runs"`
	Wait Spread `json:"wait_ms"`
	Run  Spread `json:"run_ms"`
}

// Stats sums the runs up by key, in the order keys first ran.
func Stats(runs []Run) []KeyStats {
	var keys []string
	waits := map[string][]int64{}
	ran := map[string][]int64{}
	for _, r := range runs {
		if _, ok := waits[r.Key]; !ok {
			keys = append(keys, r.Key)
		}
		waits[r.Key] = append(waits[r.Key], r.WaitMS)
		ran[r.Key] = append(ran[r.Key], r.RunMS)
	}
	out := make([]KeyStats, 0, len(keys))
	for _, k := range keys {
		out = append(out, KeyStats{Key: k, Runs: len(waits[k]), Wait: spread(waits[k]), Run: spread(ran[k])})
	}
	return out
}

func spread(v []int64) Spread {
	return Spread{P50: percentile(v, 0.5), P90: percentile(v, 0.9), Max: slices.Max(v)}
}

// percentile is the nearest-rank percentile of a non-empty list.
func percentile(v []int64, p float64) int64 {
	s := slices.Sorted(slices.Values(v))
	i := max(int(math.Ceil(p*float64(len(s))))-1, 0)
	return s[i]
}
