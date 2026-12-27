package agent

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// Job kinds and sources in the unified job view.
const (
	JobKindShell   = "shell"
	JobKindMonitor = "monitor"
	JobKindTimer   = "timer"
	JobKindCron    = "cron"
	JobKindWatch   = "watch"

	JobSourceNative    = "native"
	JobSourceTmuxAgent = "tmux-agent"

	optJobs = "@agent_jobs" // JSON list of native ActiveJobs on a pane
)

// ActiveJob is one running or scheduled job of a pane, reported either by
// the agent itself (native) or by tmux-agent's job runner.
type ActiveJob struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Source   string `json:"source"`
	Summary  string `json:"summary,omitempty"`
	Schedule string `json:"schedule,omitempty"`
	Awaits   bool   `json:"awaits,omitempty"`
	Started  int64  `json:"started,omitempty"`
}

// JobView is one entry in `tmux-agent jobs [--json]`, tying an ActiveJob
// to its pane and window.
type JobView struct {
	ActiveJob
	Pane    string `json:"pane"`
	Window  string `json:"window,omitempty"`
	Session string `json:"session,omitempty"`
	Agent   string `json:"agent,omitempty"`
}

func parseJobs(raw string) []ActiveJob {
	if raw == "" {
		return nil
	}
	var jobs []ActiveJob
	if json.Unmarshal([]byte(raw), &jobs) != nil {
		return nil
	}
	return jobs
}

func formatJobs(jobs []ActiveJob) string {
	if len(jobs) == 0 {
		return ""
	}
	b, err := json.Marshal(jobs)
	if err != nil {
		return ""
	}
	return string(b)
}

func managedToActive(m store.ManagedJob) ActiveJob {
	summary := m.Name
	if summary == "" && len(m.Command) > 0 {
		summary = strings.Join(m.Command, " ")
	}
	if len([]rune(summary)) > 64 {
		summary = string([]rune(summary)[:63]) + "…"
	}
	return ActiveJob{
		ID:      m.ID,
		Kind:    m.Kind,
		Source:  JobSourceTmuxAgent,
		Summary: summary,
		Started: m.Started,
	}
}

// stampJobs preserves Started timestamps from prev for matching job IDs
// and sets Started to now for newly seen jobs.
func stampJobs(cur, prev []ActiveJob, now int64) []ActiveJob {
	if len(cur) == 0 {
		return nil
	}
	prevStart := make(map[string]int64, len(prev))
	for _, p := range prev {
		if p.ID != "" && p.Started > 0 {
			prevStart[p.ID] = p.Started
		}
	}
	out := make([]ActiveJob, len(cur))
	for i, j := range cur {
		if j.Started == 0 {
			if s := prevStart[j.ID]; s > 0 {
				j.Started = s
			} else {
				j.Started = now
			}
		}
		out[i] = j
	}
	return out
}

// ProcStart returns process pid's start time in clock ticks after boot
// (/proc/<pid>/stat field 22), or "" when the process cannot be read.
func ProcStart(pid int) string {
	if pid <= 0 {
		return ""
	}
	p, err := readProc(pid)
	if err != nil {
		return ""
	}
	return p.start
}

// JobProcessAlive reports whether a managed job's runner process is still alive.
// When startTicks is non-empty, it also checks that the PID has not been reused.
func JobProcessAlive(pid int, startTicks string) bool {
	if pid <= 0 {
		return false
	}
	p, err := readProc(pid)
	if err != nil || p.state == 'Z' || p.state == 'X' {
		return false
	}
	return startTicks == "" || p.start == startTicks
}

// liveManagedJobs returns the live managed jobs in the store, pruning any
// whose runner process has exited. The error names each record it cannot
// read; the others are there all the same.
func (e *Env) liveManagedJobs() ([]store.ManagedJob, error) {
	if e.Store == nil {
		return nil, nil
	}
	all, err := e.Store.Jobs()
	var live []store.ManagedJob
	for _, j := range all {
		if j.PID > 0 && !JobProcessAlive(j.PID, j.StartTicks) {
			_, _ = e.Store.DeleteJob(j.ID)
			continue
		}
		live = append(live, j)
	}
	return live, err
}

// managedJobCount returns the number of live managed jobs targeting pane.
func (e *Env) managedJobCount(pane string) int {
	jobs, err := e.liveManagedJobs()
	if err != nil {
		e.logf("jobs of %s: %v", pane, err) // the others still count
	}
	n := 0
	for _, j := range jobs {
		if j.Pane == pane {
			n++
		}
	}
	return n
}

// SyncPaneJobsLabel recomputes and reports the pane's `⧗ N jobs` label from
// its native jobs option and live managed jobs.
func (e *Env) SyncPaneJobsLabel(ctx context.Context, pane string) error {
	defer e.lock(ctx)()
	raw, err := e.Tmux.Output(ctx, "display-message", "-p", "-t", pane, "#{"+optJobs+"}")
	if err != nil {
		if isGone(err) {
			return nil
		}
		return err
	}
	n := len(parseJobs(raw)) + e.managedJobCount(pane)
	return e.Core.Report(ctx, pane, jobsLabel(n))
}

// ListJobs returns all active jobs (native and tmux-agent managed) across
// all panes, or filtered to filterPane when non-empty. The error names each
// managed job it cannot read; the others are there all the same.
func (e *Env) ListJobs(ctx context.Context, filterPane string) ([]JobView, error) {
	format := strings.Join([]string{
		"#{pane_id}",
		"#{session_name}",
		"#{window_name}",
		"#{" + optAgent + "}",
		"#{" + optJobs + "}",
	}, "\x1f")
	out, err := e.Tmux.Output(ctx, "list-panes", "-a", "-F", format)
	if err != nil {
		return nil, err
	}
	type paneInfo struct {
		session, window, agent string
	}
	panes := map[string]paneInfo{}
	var views []JobView
	for line := range strings.SplitSeq(out, "\n") {
		if line == "" {
			continue
		}
		f := strings.Split(line, "\x1f")
		if len(f) < 5 {
			continue
		}
		paneID, sess, win, ag, rawJobs := f[0], f[1], f[2], f[3], f[4]
		if _, seen := panes[paneID]; seen {
			continue // a window in two sessions is listed in each
		}
		panes[paneID] = paneInfo{session: sess, window: win, agent: ag}
		if filterPane != "" && paneID != filterPane {
			continue
		}
		for _, j := range parseJobs(rawJobs) {
			views = append(views, JobView{
				ActiveJob: j,
				Pane:      paneID,
				Window:    win,
				Session:   sess,
				Agent:     ag,
			})
		}
	}
	managed, err := e.liveManagedJobs()
	for _, m := range managed {
		if filterPane != "" && m.Pane != filterPane {
			continue
		}
		info, ok := panes[m.Pane]
		if !ok {
			// Target pane no longer exists; clean up if process is gone.
			if m.PID > 0 && !JobProcessAlive(m.PID, m.StartTicks) {
				_, _ = e.Store.DeleteJob(m.ID)
				continue
			}
		}
		views = append(views, JobView{
			ActiveJob: managedToActive(m),
			Pane:      m.Pane,
			Window:    info.window,
			Session:   info.session,
			Agent:     info.agent,
		})
	}
	slices.SortFunc(views, func(a, b JobView) int {
		if c := strings.Compare(a.Pane, b.Pane); c != 0 {
			return c
		}
		if c := strings.Compare(a.Source, b.Source); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return views, err
}
