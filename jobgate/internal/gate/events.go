package gate

import "time"

// Event is one line of the events log: one thing that happened to a job,
// or to jobgate. The lines of one job share its JobID, so its life reads in
// order. A field an event has no use for stays out of its line.
type Event struct {
	TS    time.Time `json:"ts"`
	Event EventKind `json:"event"`
	JobID string    `json:"job_id,omitempty"`

	// ask
	Key      string `json:"key,omitempty"`
	Kind     Kind   `json:"kind,omitempty"`
	Class    Class  `json:"class,omitempty"`
	ExpectMS int64  `json:"expect_ms,omitempty"`
	Window   string `json:"window,omitempty"`
	Pane     string `json:"pane,omitempty"`
	// Box is the agent's box the job runs in; Boxed false for none.
	Box   string `json:"box,omitempty"`
	Boxed *bool  `json:"boxed,omitempty"`

	// wait, and start when it waited its longest
	Reason Reason `json:"reason_code,omitempty"`
	Why    string `json:"why,omitempty"`

	// start
	WaitedMS int64     `json:"waited_ms,omitempty"`
	Load     *LoadSeen `json:"load,omitempty"`
	Running  *int      `json:"running,omitempty"`
	Forced   bool      `json:"forced,omitempty"`

	// end
	RunMS    int64 `json:"run_ms,omitempty"`
	Exit     *int  `json:"exit,omitempty"`
	CPUMS    int64 `json:"cpu_ms,omitempty"`
	Released bool  `json:"released,omitempty"`

	// cap_on: the boxes a sample capped; cap_off: also why the caps went,
	// how long they held, how long the capped boxes waited under them, and
	// whether a job waited for the sample.
	Boxes       []string  `json:"boxes,omitempty"`
	OffReason   OffReason `json:"off_reason,omitempty"`
	LengthMS    int64     `json:"length_ms,omitempty"`
	ThrottledMS int64     `json:"throttled_ms,omitempty"`
	Held        bool      `json:"held,omitempty"`

	// error
	Where string `json:"where,omitempty"`
	Err   string `json:"error,omitempty"`
}

// EventKind names what happened.
type EventKind string

const (
	EventAsk   EventKind = "ask"
	EventWait  EventKind = "wait"
	EventStart EventKind = "start"
	EventEnd   EventKind = "end"
	EventError EventKind = "error"
	// EventCapOn and EventCapOff: a sample capped the other boxes, and
	// the caps went.
	EventCapOn  EventKind = "cap_on"
	EventCapOff EventKind = "cap_off"
)

// OffReason is why a sample's caps went.
type OffReason string

const (
	// OffEnd: the sample's command ended.
	OffEnd OffReason = "end"
	// OffReleased: the sample ran past its --max.
	OffReleased OffReason = "released"
	// OffRecovered: the sample's holder died, and another jobgate lifted
	// its caps.
	OffRecovered OffReason = "recovered"
)

// LoadSeen is the machine's load a decision read.
type LoadSeen struct {
	CPUStall   float64 `json:"cpu_stall_pct"`
	MemAvailMB uint64  `json:"mem_avail_mb"`
}

// Seen is a load as an event keeps it; nil for a machine not read.
func Seen(l *Load) *LoadSeen {
	if l == nil {
		return nil
	}
	return &LoadSeen{CPUStall: l.CPUStall, MemAvailMB: l.MemAvailable >> 20}
}

// ReadEvents reads an events log; a missing log has none, and a line it
// cannot read is skipped.
func ReadEvents(path string) ([]Event, error) {
	return readLines[Event](path)
}
