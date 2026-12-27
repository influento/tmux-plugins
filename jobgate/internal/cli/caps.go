package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"syscall"
	"time"

	"github.com/influento/tmux-plugins/internal/agentbox"
	"github.com/influento/tmux-plugins/internal/lockfile"
	"github.com/influento/tmux-plugins/jobgate/internal/gate"
)

const (
	// guardEvery is how often a sample's guard looks whether its holder
	// still lives.
	guardEvery = 500 * time.Millisecond
	// guardGiveUp is how long a guard's looks may fail in a row before it
	// ends: the next decision that can read the folder lifts the caps.
	guardGiveUp = 10 * time.Minute
	// detachTimeout bounds the guard's move out of its holder's box: past
	// it the guard works from inside.
	detachTimeout = 2 * time.Second
)

// capOthers caps every other agent's box for the job's sample, and starts
// the guard that lifts the caps if the job dies. Run it under the
// decision lock.
func (a *App) capOthers(job gate.Job, boxes gate.Boxes, now time.Time) {
	caps, err := a.dir().Cap(boxes, job, job.Box, now)
	if err != nil {
		fmt.Fprintf(a.Stderr, "jobgate: cap the other agents' boxes: %v; the measurement may be off\n", err)
		a.fail(job.ID, "cap the boxes", err)
	}
	if caps.Holder == "" {
		return // no record, so no cap went on: nothing to log or guard
	}
	a.emit(gate.Event{Event: gate.EventCapOn, JobID: job.ID, Boxes: caps.BoxNames()})
	exe, err := os.Executable()
	if err != nil {
		a.fail(job.ID, "start the guard", err)
		return
	}
	g := exec.CommandContext(context.Background(), exe, "guard", job.ID)
	g.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // a kill of the holder's process group must not reach it
	if err := g.Start(); err != nil {
		a.fail(job.ID, "start the guard", err)
		return
	}
	_ = g.Process.Release() // it outlives the holder; nothing waits on it
}

// endSample lifts the caps of the holder's own sample, if they are still
// its own, under the decision lock, and logs the sample's end. Without the
// lock it changes nothing: it would race the decisions that write the same
// files. The caps are then the guard's to lift, or the next decision's, as
// they are when their record cannot be read.
func (a *App) endSample(holder string, why gate.OffReason) {
	d := a.dir()
	ctx, cancel := context.WithTimeout(context.Background(), lockWait)
	defer cancel()
	unlock, err := lockfile.Lock(ctx, d.LockPath())
	if err != nil {
		a.fail(holder, "uncap", err)
		return
	}
	defer unlock()
	caps, ok, err := d.ReadCaps()
	if err != nil {
		a.fail(holder, "uncap", err)
		return
	}
	if ok && caps.Holder == holder {
		a.uncapNow(caps, why)
	}
}

// uncapNow lifts caps and logs it. Run it under the decision lock.
func (a *App) uncapNow(caps gate.Caps, why gate.OffReason) {
	s, err := a.dir().Uncap(caps, time.Now())
	if err != nil {
		if !caps.Ended || err.Error() != a.lastUncapErr {
			a.lastUncapErr = err.Error()
			a.fail(caps.Holder, "uncap", err)
		}
	} else {
		a.lastUncapErr = ""
	}
	if caps.Ended {
		return
	}
	a.emit(gate.Event{
		Event: gate.EventCapOff, JobID: caps.Holder, OffReason: why, Boxes: caps.BoxNames(),
		LengthMS: s.Length.Milliseconds(), ThrottledMS: s.Throttled.Milliseconds(), Held: s.Held,
	})
}

// recoverCaps lifts the caps of a sample whose holder no longer runs it: it
// died, or it was released and died before it lifted them. Caps whose
// record cannot be read name no holder: they go once no sample may run.
// Run it under the decision lock, with what Jobs read. Its error says that
// the record cannot be read and the caps stay.
func (a *App) recoverCaps(jobs []gate.Job, unread []gate.Unread, boxes gate.Boxes) error {
	d := a.dir()
	caps, ok, err := d.ReadCaps()
	if err != nil {
		sampling := slices.ContainsFunc(jobs, func(j gate.Job) bool {
			return j.Kind == gate.Exclusive && j.State == gate.Running
		})
		if sampling || len(unread) > 0 {
			return err
		}
		if uerr := d.UncapLost(boxes); uerr != nil {
			return errors.Join(err, uerr)
		}
		a.fail("", "read the caps", err)
		return nil
	}
	if ok && !mayRun(caps.Holder, jobs, unread) {
		a.uncapNow(caps, gate.OffRecovered)
	}
	return nil
}

// recoverCapsLocked takes the decision lock and recovers caps.
func (a *App) recoverCapsLocked(boxes gate.Boxes) error {
	d := a.dir()
	ctx, cancel := context.WithTimeout(context.Background(), lockWait)
	defer cancel()
	unlock, err := lockfile.Lock(ctx, d.LockPath())
	if err != nil {
		return err
	}
	defer unlock()
	jobs, unread, err := d.Jobs()
	if err != nil {
		return err
	}
	return a.recoverCaps(jobs, unread, boxes)
}

// mayRun says whether job id runs, or may: its file could not be read.
func mayRun(id string, jobs []gate.Job, unread []gate.Unread) bool {
	return slices.ContainsFunc(jobs, func(j gate.Job) bool { return j.ID == id && j.State == gate.Running }) ||
		isUnread(id, unread)
}

// guard lifts the caps of the sample of job id once its holder dies, and
// ends when the caps are gone or another sample's, or its looks failed for
// guardGiveUp. The holder's kill
// leaves it: it runs in a session of its own, and outside the holder's box,
// as a kill of the box stops every process in it.
func (a *App) guard(args []string) int {
	if len(args) != 1 {
		fmt.Fprintln(a.Stderr, "jobgate guard: one job id")
		return 2
	}
	id := args[0]
	self, err := agentbox.CgroupOf(a.Proc, "self")
	if err != nil {
		a.logf("guard: read the box: %v", err)
	}
	boxes := gate.FindBoxes(a.Cgroup, self)
	if agentbox.InCgroup(self) != "" {
		ctx, cancel := context.WithTimeout(context.Background(), detachTimeout)
		pid := os.Getpid()
		if err := agentbox.Detach(ctx, a.Proc, pid, fmt.Sprintf("jobgate-guard-%d.scope", pid)); err != nil {
			a.fail(id, "move the guard out of the box", err)
		}
		cancel()
	}
	d := a.dir()
	tick := time.NewTicker(guardEvery)
	defer tick.Stop()
	var lastErr string
	lastGood := time.Now()
	for range tick.C {
		jobs, unread, err := d.Jobs()
		if err == nil && !mayRun(id, jobs, unread) {
			// Lifts nothing when the caps are gone or a live sample's.
			if err = a.recoverCapsLocked(boxes); err == nil {
				return 0
			}
		}
		if err == nil {
			lastGood = time.Now()
		} else if time.Since(lastGood) >= guardGiveUp {
			a.fail(id, "guard gives up", err)
			return 1
		}
		caps, ok, cerr := d.ReadCaps()
		if cerr == nil && (!ok || caps.Holder != id || caps.Ended) {
			return 0
		}
		if err = errors.Join(err, unreadErr(unread), cerr); err != nil && err.Error() != lastErr {
			lastErr = err.Error()
			a.fail(id, "guard", err)
		}
	}
	return 0
}
