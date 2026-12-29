package spec

// Job kinds and sources in the unified job view.
const (
	JobKindShell   = "shell"
	JobKindMonitor = "monitor"
	JobKindTimer   = "timer"
	JobKindCron    = "cron"
	JobKindWatch   = "watch"

	JobSourceNative = "native"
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
