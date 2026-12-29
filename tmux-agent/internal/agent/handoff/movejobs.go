package handoff

import (
	"strconv"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
)

// The scheduled jobs of a session that moves go with it (move.Jobs), but a
// one-shot whose time came or is about to: the move waits until it is past,
// and its prompt is held. The first turn end in the new session tells
// whether the jobs came along (jobsCame).

const (
	// jobMargin is how long around its time a one-shot job may come.
	jobMargin = 2 * time.Minute
	// jobPast is how long ago a one-shot's time, which names no year, can
	// be: an earlier one is next year's.
	jobPast = 24 * time.Hour
)

// jobDue is when a one-shot job that was listed at listed comes; ok is false
// for a recurring one, or a schedule that names no one time. One that names
// no day (Claude Code lists a wakeup so) comes at its first time from
// listed on: it had not come then.
func jobDue(j spec.Job, listed, now time.Time) (time.Time, bool) {
	f := strings.Fields(j.Schedule)
	if j.Recurring || len(f) != 5 {
		return time.Time{}, false
	}
	noDay := f[2] == "*" && f[3] == "*"
	var n [4]int
	for i := range n {
		if noDay && i >= 2 {
			break
		}
		v, err := strconv.Atoi(f[i])
		if err != nil {
			return time.Time{}, false
		}
		n[i] = v
	}
	if n[0] < 0 || n[0] > 59 || n[1] < 0 || n[1] > 23 {
		return time.Time{}, false
	}
	if noDay {
		t := time.Date(listed.Year(), listed.Month(), listed.Day(), n[1], n[0], 0, 0, listed.Location())
		if t.Before(listed.Truncate(time.Minute)) {
			t = t.AddDate(0, 0, 1)
		}
		return t, true
	}
	if n[2] < 1 || n[2] > 31 || n[3] < 1 || n[3] > 12 {
		return time.Time{}, false
	}
	for year := now.Year() - 1; year <= now.Year()+1; year++ {
		t := time.Date(year, time.Month(n[3]), n[2], n[1], n[0], 0, 0, now.Location())
		if t.After(now.Add(-jobPast)) {
			return t, true
		}
	}
	return time.Time{}, false
}

// jobCame reports whether a one-shot's time is past, or about to be.
func jobCame(j spec.Job, listed, now time.Time) bool {
	at, ok := jobDue(j, listed, now)
	return ok && at.Before(now.Add(jobMargin))
}

// jobsMissing names the jobs of want, listed at listed, that got lacks, but
// one-shots whose time came; "" for none.
func jobsMissing(want, got []spec.Job, listed, now time.Time) string {
	have := map[string]bool{}
	for _, j := range got {
		have[j.ID] = true
	}
	var missing []string
	for _, j := range want {
		if have[j.ID] || jobCame(j, listed, now) {
			continue
		}
		missing = append(missing, j.ID)
	}
	return strings.Join(missing, ", ")
}

// jobsToMove are the jobs that still come, and how long until none of the
// one-shots is on its way: what came meanwhile is held.
func jobsToMove(jobs []spec.Job, listed, now time.Time) (stay []spec.Job, wait time.Duration) {
	for _, j := range jobs {
		if !jobCame(j, listed, now) {
			stay = append(stay, j)
			continue
		}
		at, _ := jobDue(j, listed, now)
		wait = max(wait, at.Add(jobMargin).Sub(now))
	}
	return stay, wait
}
