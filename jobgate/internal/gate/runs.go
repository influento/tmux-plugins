package gate

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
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
	// Class is what its key's past runs made it at its ask; ExpectMS the
	// run time they gave it.
	Class    Class `json:"class,omitempty"`
	ExpectMS int64 `json:"expect_ms,omitempty"`
}

// Class is how long a job is expected to run, from its key's past runs.
type Class string

const (
	// Short runs ShortMax or less.
	Short Class = "short"
	// Long runs longer than ShortMax.
	Long Class = "long"
	// Unknown has no passing runs.
	Unknown Class = "unknown"
)

// ShortMax is the longest expected run of a short job.
const ShortMax = time.Minute

// Classify gives a key's class and expected run time.
func Classify(runs []Run, key string) (Class, time.Duration) {
	d, ok := expect(runs, key)
	switch {
	case !ok:
		return Unknown, d
	case d <= ShortMax:
		return Short, d
	}
	return Long, d
}

// ReadRuns reads the log of runs; a missing log has none. A line it cannot
// read is skipped: an older or broken line costs only itself.
func ReadRuns(path string) ([]Run, error) {
	return readLines[Run](path)
}

// readLines reads a log of JSON lines, skipping the lines it cannot read.
func readLines[T any](path string) ([]T, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	var out []T
	// Not a bufio.Scanner: it stops for good at a line over its limit.
	r := bufio.NewReader(f)
	for {
		line, err := r.ReadBytes('\n')
		var v T
		if json.Unmarshal(line, &v) == nil {
			out = append(out, v)
		}
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return out, err
		}
	}
}

// unknownExpect is the run time of a key with no passing runs: a new command
// neither jumps ahead of a short gate nor starves behind long ones.
const unknownExpect = 60 * time.Second

// expectOver is how many of a key's last runs its expected time takes.
const expectOver = 20

// expect is the median run time of key's last passing runs; ok is false,
// and the time unknownExpect, for a key with none.
func expect(runs []Run, key string) (d time.Duration, ok bool) {
	var ms []int64
	for _, r := range slices.Backward(runs) {
		if r.Key == key && r.Exit == 0 {
			ms = append(ms, r.RunMS)
			if len(ms) == expectOver {
				break
			}
		}
	}
	if len(ms) == 0 {
		return unknownExpect, false
	}
	slices.Sort(ms)
	return time.Duration(percentile(ms, 0.5)) * time.Millisecond, true
}

// Spread is a median, a p90 and the worst of a list of times, in ms.
type Spread struct {
	P50 int64 `json:"p50"`
	P90 int64 `json:"p90"`
	Max int64 `json:"max"`
}

// KeyStats are one key's runs.
type KeyStats struct {
	Key  string `json:"key"`
	Runs int    `json:"runs"`
	Wait Spread `json:"wait_ms"`
	Run  Spread `json:"run_ms"`
}

// stats sums the runs up by key, in the order keys first ran.
func stats(runs []Run) []KeyStats {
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

// ShortWaitTarget is the longest a short job should wait: one measurement
// sample.
const ShortWaitTarget = 2 * time.Minute

// ClassStats are the waits of one class of jobs.
type ClassStats struct {
	Runs int    `json:"runs"`
	Wait Spread `json:"wait_ms"`
}

// Summary judges the runs against the rules: short jobs' waits (new ones
// count as short) beside the target, long jobs' waits, and each key's runs.
type Summary struct {
	Short    ClassStats `json:"short"`
	Long     ClassStats `json:"long"`
	TargetMS int64      `json:"short_target_ms"`
	// ShortRanLong and NewRanLong count the short and the new jobs that
	// ran over ShortMax: a short job's place ahead of the long ones was
	// wrong for them.
	ShortRanLong int            `json:"short_ran_long"`
	NewRanLong   int            `json:"new_ran_long"`
	Errors       map[string]int `json:"errors"`
	Keys         []KeyStats     `json:"keys"`
	Samples      SampleStats    `json:"samples"`
}

// SampleStats sums the samples up: their lengths, the boxes they capped
// and how long those waited under the caps, how many held a job, the
// gaps exclusive runs waited, and the caps lifted for a holder that died.
type SampleStats struct {
	Count       int    `json:"count"`
	Length      Spread `json:"length_ms"`
	Boxes       int    `json:"boxes_capped"`
	ThrottledMS int64  `json:"throttled_ms"`
	Held        int    `json:"held"`
	Gaps        int    `json:"gaps"`
	Recovered   int    `json:"recovered"`
}

// Summarize sums the runs and the error events up. Only heavy jobs count
// in a class: an exclusive one waits by design. A run from before classes
// counts in its key only.
func Summarize(runs []Run, events []Event) Summary {
	var short, long []int64
	var shortLong, newLong int
	for _, r := range runs {
		if r.Kind != Heavy {
			continue
		}
		switch r.Class {
		case Short, Unknown:
			short = append(short, r.WaitMS)
		case Long:
			long = append(long, r.WaitMS)
		}
		if r.RunMS > ShortMax.Milliseconds() {
			switch r.Class {
			case Short:
				shortLong++
			case Unknown:
				newLong++
			}
		}
	}
	errs := map[string]int{}
	var samples SampleStats
	var lengths []int64
	for _, e := range events {
		switch {
		case e.Event == EventError:
			errs[e.Where]++
		case e.Event == EventCapOff:
			lengths = append(lengths, e.LengthMS)
			samples.Boxes += len(e.Boxes)
			samples.ThrottledMS += e.ThrottledMS
			if e.Held {
				samples.Held++
			}
			if e.OffReason == OffRecovered {
				samples.Recovered++
			}
		case e.Event == EventWait && e.Reason == ReasonGap:
			samples.Gaps++
		}
	}
	samples.Count, samples.Length = len(lengths), spread(lengths)
	return Summary{
		Short:        ClassStats{Runs: len(short), Wait: spread(short)},
		Long:         ClassStats{Runs: len(long), Wait: spread(long)},
		TargetMS:     ShortWaitTarget.Milliseconds(),
		ShortRanLong: shortLong, NewRanLong: newLong,
		Errors: errs,
		Keys:   stats(runs), Samples: samples,
	}
}

func spread(v []int64) Spread {
	if len(v) == 0 {
		return Spread{}
	}
	s := slices.Sorted(slices.Values(v))
	return Spread{P50: percentile(s, 0.5), P90: percentile(s, 0.9), Max: s[len(s)-1]}
}

// percentile is the nearest-rank percentile of a non-empty, sorted list.
func percentile(sorted []int64, p float64) int64 {
	i := max(int(math.Ceil(p*float64(len(sorted))))-1, 0)
	return sorted[i]
}
