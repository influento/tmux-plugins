package tally

import (
	"testing"
	"time"
)

// A session's context numbers count the calls in the hours from since on,
// the hour since is in too, and no earlier one.
func TestCallsContext(t *testing.T) {
	t.Parallel()
	since := time.Date(2026, 3, 2, 10, 0, 0, 0, time.UTC)
	c := Calls{Contexts: map[time.Time][]int64{
		since.Add(-time.Hour): {900_000},
		since:                 {10, 20, 30, 40, 50, 60, 70, 80, 90},
		since.Add(time.Hour):  {105},
	}}
	// 10 calls that add up to 555: the mean rounds to 56, and 9 of the 10
	// are at or below 90.
	if n, mean, p90 := c.context(since); n != 10 || mean != 56 || p90 != 90 {
		t.Errorf("context(since) = %d calls, mean %d, p90 %d; want 10, 56, 90", n, mean, p90)
	}
	if n, mean, p90 := c.context(since.Add(2 * time.Hour)); n != 0 || mean != 0 || p90 != 0 {
		t.Errorf("context past the last call = %d calls, mean %d, p90 %d; want 0, 0, 0", n, mean, p90)
	}
}
