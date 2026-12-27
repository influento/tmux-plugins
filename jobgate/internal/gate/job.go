// Package gate decides when a job may run: a heavy job shares the machine
// at low priority, an exclusive one holds new jobs and caps the running ones
// in other agents' boxes. Each job is a JSON file in a folder that every
// jobgate on the machine reads, beside a lock its process holds while it
// lives, so a job whose process died counts for nothing.
package gate

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/internal/lockfile"
)

// Kind is what a job asks of the machine.
type Kind string

const (
	// Heavy shares the machine at low priority.
	Heavy Kind = "heavy"
	// Exclusive runs while no other job starts, and the heavy jobs in
	// other agents' boxes run on under a cap.
	Exclusive Kind = "exclusive"
)

// State is where a job is in its life.
type State string

const (
	Waiting State = "waiting"
	Running State = "running"
	// Released is an exclusive job past its time: its command runs on,
	// and it holds nothing back.
	Released State = "released"
)

// Job is one run of jobgate.
type Job struct {
	ID    string   `json:"id"`
	PID   int      `json:"pid"`
	Kind  Kind     `json:"kind"`
	State State    `json:"state"`
	Key   string   `json:"key"`
	Cmd   []string `json:"cmd"`
	// Name is what a wait behind this job calls it: its tmux window's
	// name, else its command's.
	Name    string        `json:"name"`
	Pane    string        `json:"pane,omitempty"`
	Asked   time.Time     `json:"asked"`
	Started time.Time     `json:"started,omitzero"`
	Expect  time.Duration `json:"expect"`
	// Class says whether the job is short (or new) or long, by Expect.
	Class Class `json:"class,omitempty"`
	// Box is the agent's box the job runs in; "" for none.
	Box string `json:"box,omitempty"`
	// WaitMax is how long it waits before it runs anyway, past the heavy
	// jobs; no other exclusive job's command runs beside an exclusive one.
	WaitMax time.Duration `json:"wait_max,omitempty"`
	Why     string        `json:"why,omitempty"`
	// Reason is what a waiting job waits for.
	Reason Reason `json:"reason,omitempty"`
}

// Dir is the folder of the machine's jobs.
type Dir struct{ Path string }

// lockName is the lock every decision is made under.
const lockName = "gate.lock"

func (d Dir) file(id, ext string) string { return filepath.Join(d.Path, id+ext) }

// Lease is a job's place in Dir, held while its process lives.
type Lease struct {
	dir    Dir
	id     string
	unlock func()
}

// Join adds j to the folder. Its lock is taken before its file is written,
// so no reader takes a new job for a dead one.
func (d Dir) Join(j Job) (*Lease, error) {
	if err := os.MkdirAll(d.Path, 0o700); err != nil {
		return nil, fmt.Errorf("jobs folder: %w", err)
	}
	unlock, ok, err := lockfile.TryLock(d.file(j.ID, ".lock"))
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("job %s: lock held", j.ID)
	}
	l := &Lease{dir: d, id: j.ID, unlock: unlock}
	if err := l.Update(j); err != nil {
		l.Leave()
		return nil, err
	}
	return l, nil
}

// Update writes j over the lease's file, whole: a reader sees the old file
// or the new one.
func (l *Lease) Update(j Job) error {
	return l.dir.writeJSON(l.id+".json", j)
}

// Leave removes the job from the folder.
func (l *Lease) Leave() {
	_ = os.Remove(l.dir.file(l.id, ".json")) // gone already is fine
	_ = os.Remove(l.dir.file(l.id, ".lock"))
	l.unlock()
}

// Unread is a job file that Jobs could not read. Its job may be alive, of
// either kind.
type Unread struct {
	ID  string
	Err error
}

// orphanAge is how old a lock with no job file is before it goes. Join
// opens the lock, then takes it: removed in between, the lock would be
// held where no reader finds it, and its live job would count as dead.
const orphanAge = time.Minute

// Jobs reads every live job. A job whose lock is free has lost its process:
// its files go. One that cannot be read is in unread, and the others are
// still read; err is for the folder as a whole.
func (d Dir) Jobs() (jobs []Job, unread []Unread, err error) {
	entries, err := os.ReadDir(d.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil // no job has run yet
	}
	if err != nil {
		return nil, nil, fmt.Errorf("jobs folder: %w", err)
	}
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok {
			d.removeOrphan(e)
			continue
		}
		name := filepath.Join(d.Path, e.Name())
		unlock, free, err := lockfile.TryLock(d.file(id, ".lock"))
		if err != nil {
			unread = append(unread, Unread{ID: id, Err: fmt.Errorf("job %s: %w", id, err)})
			continue
		}
		if free {
			_ = os.Remove(name) // a dead job's; another reader may be first
			_ = os.Remove(d.file(id, ".lock"))
			unlock()
			continue
		}
		b, err := os.ReadFile(name)
		if errors.Is(err, fs.ErrNotExist) {
			continue // it left meanwhile
		}
		var j Job
		if err == nil {
			err = json.Unmarshal(b, &j)
		}
		if err != nil {
			unread = append(unread, Unread{ID: id, Err: fmt.Errorf("job %s: %w", id, err)})
			continue
		}
		jobs = append(jobs, j)
	}
	return jobs, unread, nil
}

// removeOrphan removes e if it is the lock of a job that died before it
// wrote its file, or while it left.
func (d Dir) removeOrphan(e fs.DirEntry) {
	id, ok := strings.CutSuffix(e.Name(), ".lock")
	if !ok || e.Name() == lockName {
		return
	}
	if fi, err := e.Info(); err != nil || time.Since(fi.ModTime()) < orphanAge {
		return // an error: gone already
	}
	if unlock, free, err := lockfile.TryLock(d.file(id, ".lock")); err == nil && free {
		_ = os.Remove(d.file(id, ".lock")) // another reader may be first
		unlock()
	}
}

// LockPath is the lock that each decision holds, so two jobs never both
// take the last room.
func (d Dir) LockPath() string { return filepath.Join(d.Path, lockName) }
