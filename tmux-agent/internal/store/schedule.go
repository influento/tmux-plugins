package store

import (
	"cmp"
	"path/filepath"
	"slices"
)

// Schedule is a prompt that goes to an agent at a set time. Its
// record goes when the agent took the prompt, or when it is removed.
type Schedule struct {
	ID  string `json:"id"`
	Due int64  `json:"due"` // unix seconds
	// Every is how it repeats, "" for a schedule that runs once, and First
	// the time its times count from, unix seconds.
	Every   string `json:"every,omitempty"`
	First   int64  `json:"first,omitempty"`
	Text    string `json:"text"`
	Created int64  `json:"created"` // unix seconds
	// By is the window of the agent that set it; "" for the user.
	By string `json:"by,omitempty"`
	// Agent and Session are the conversation it goes to; the session is
	// followed to the one that replaces it. With no session, a new agent
	// starts for it in the folder Dir.
	Agent   string `json:"agent"`
	Session string `json:"session,omitempty"`
	Dir     string `json:"dir,omitempty"`
	// Before is the last session with a prompt before Session, which an
	// empty chat can still be: that one cannot be resumed.
	Before string `json:"before,omitempty"`
	// Window and TmuxSession are where the agent ran when it was set; for a
	// new agent, the name its window gets ("" for the launcher's choice) and
	// where that opens.
	Window      string `json:"window"`
	TmuxSession string `json:"tmux_session"`
	// Pane is the pane the prompt was given to last, and Given when, unix
	// ms: no receipt came yet.
	Pane  string `json:"pane,omitempty"`
	Given int64  `json:"given,omitempty"`
	// Tries counts the times it did not arrive. Failed says why no look
	// tries again.
	Tries  int    `json:"tries,omitempty"`
	Failed string `json:"failed,omitempty"`
}

func (s *Store) scheduleFolder() folder[Schedule] {
	return folder[Schedule]{dir: filepath.Join(s.Dir, "schedules"), kind: "schedule"}
}

// LoadSchedule reads a schedule; ok is false when there is none.
func (s *Store) LoadSchedule(id string) (sc Schedule, ok bool, err error) {
	return s.scheduleFolder().load(id)
}

// SaveSchedule writes a schedule whole.
func (s *Store) SaveSchedule(sc Schedule) error {
	return s.scheduleFolder().save(sc.ID, sc)
}

// DeleteSchedule removes a schedule; ok is false when there was none.
func (s *Store) DeleteSchedule(id string) (ok bool, err error) {
	return s.scheduleFolder().remove(id)
}

// Schedules lists the schedules, the one due first first. The error
// names each record it cannot read; the others are there all the same.
func (s *Store) Schedules() ([]Schedule, error) {
	out, err := s.scheduleFolder().list()
	slices.SortFunc(out, func(a, b Schedule) int {
		return cmp.Or(cmp.Compare(a.Due, b.Due), cmp.Compare(a.ID, b.ID))
	})
	return out, err
}
