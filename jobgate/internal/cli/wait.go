package cli

import (
	"context"
	"errors"
	"os"
	"slices"
	"syscall"
	"time"

	"github.com/influento/tmux-plugins/internal/lockfile"
	"github.com/influento/tmux-plugins/jobgate/internal/gate"
)

const (
	// pollEvery is how often a waiting job looks again.
	pollEvery = 200 * time.Millisecond
	// lockWait is how long a decision waits for the lock before the job
	// runs anyway: a stuck lock must not hold every job.
	lockWait = 2 * time.Second
)

// waited is how a wait ended: a signal, an error (an exclusive job's), or
// the job running, with the decision that let it and what it saw.
type waited struct {
	sig syscall.Signal
	err error
	// verdict is the last reason it waited for; Forced when it ran anyway.
	verdict gate.Verdict
	load    *gate.Load
	running int
}

// wait waits until the job may start, its longest wait is over, or a
// signal comes. The job is running in its file when wait returns without a
// signal or an error. Each change of the reason it waits for is an event.
func (a *App) wait(job *gate.Job, lease *gate.Lease, boxes gate.Boxes, sigs <-chan os.Signal) waited {
	shown := false
	defer func() {
		if shown {
			a.report(job.ID, job.Pane, "--clear")
		}
	}()
	tick := time.NewTicker(pollEvery)
	defer tick.Stop()
	labelTTL := max(job.WaitMax, 0) + time.Minute
	var labelled time.Time
	var last gate.Verdict
	var lastMachineErr, lastUnread string
	for {
		v, seen, err := a.decide(job, lease, boxes)
		if err != nil {
			return waited{err: err}
		}
		if seen.machineErr != nil && seen.machineErr.Error() != lastMachineErr {
			lastMachineErr = seen.machineErr.Error()
			a.fail(job.ID, "read the machine", seen.machineErr)
		}
		if seen.unread != nil && seen.unread.Error() != lastUnread {
			lastUnread = seen.unread.Error()
			a.fail(job.ID, "read the jobs", seen.unread)
		}
		if v.Start {
			if v.Forced {
				a.logf("%s %s", job.Name, v.Why)
			} else {
				v.Reason, v.Why = last.Reason, last.Why
			}
			return waited{verdict: v, load: seen.load, running: seen.running}
		}
		reasonChanged := v.Reason != job.Reason
		holderChanged := v.Why != job.Why && (v.Reason == gate.ReasonExclusive || v.Reason == gate.ReasonRunning)
		if reasonChanged || holderChanged {
			job.Why, job.Reason = v.Why, v.Reason
			if err := lease.Update(*job); err != nil {
				a.fail(job.ID, "update the job", err)
			}
		}
		// WaitMax does not end every wait, so the label is renewed before
		// its time is over.
		if reasonChanged || holderChanged || time.Since(labelled) >= labelTTL/2 {
			labelled = time.Now()
			shown = a.report(job.ID, job.Pane, "--text", fit("waiting for resources: "+job.Why, labelMax),
				"--ttl", labelTTL.String()) || shown
		}
		if reasonChanged {
			a.emit(gate.Event{Event: gate.EventWait, JobID: job.ID, Reason: v.Reason, Why: v.Why})
		}
		last = v
		select {
		case s := <-sigs:
			sig, ok := s.(syscall.Signal)
			if !ok {
				sig = syscall.SIGTERM
			}
			return waited{sig: sig, verdict: last}
		case <-tick.C:
		}
	}
}

// seen is what a decision read: the machine, and how many jobs ran;
// machineErr is why it could not read the machine, unread why it could not
// read some of the jobs.
type seen struct {
	load       *gate.Load
	running    int
	machineErr error
	unread     error
}

// decide says whether the job may start now, and if so marks it running
// before the lock goes, so the next decision counts it. What it cannot
// read holds no heavy job back. An exclusive job gets the error, also for
// one job it cannot read: that one may run, and spoil the measurement. It
// also gets the error when it cannot be marked running: the others would
// start beside it, and lift its caps as a dead holder's.
func (a *App) decide(job *gate.Job, lease *gate.Lease, boxes gate.Boxes) (gate.Verdict, seen, error) {
	d := a.dir()
	ctx, cancel := context.WithTimeout(context.Background(), lockWait)
	defer cancel()
	unlock, err := lockfile.Lock(ctx, d.LockPath())
	if err == nil {
		defer unlock()
	}
	var jobs []gate.Job
	var unread []gate.Unread
	if err == nil {
		jobs, unread, err = d.Jobs()
	}
	if err == nil && job.Kind == gate.Exclusive {
		err = unreadErr(unread)
	}
	if err != nil {
		if job.Kind == gate.Exclusive {
			return gate.Verdict{}, seen{}, err
		}
		a.fail(job.ID, "decide", err)
		if err := a.started(job, lease); err != nil {
			a.fail(job.ID, "update the job", err)
		}
		return gate.Verdict{Start: true}, seen{}, nil
	}
	s := seen{unread: unreadErr(unread)}
	l, err := (gate.Machine{Proc: a.Proc}).Read()
	var viewLoad *gate.Load
	if err != nil {
		s.machineErr = err
		if l != (gate.Load{}) {
			// Enforce whichever half was read, but leave load out of the
			// start event so the unread half is not logged as 0.
			viewLoad = &l
		}
	} else {
		s.load = &l
		viewLoad = &l
	}
	for _, j := range jobs {
		if j.ID != job.ID && j.State != gate.Waiting {
			s.running++
		}
	}
	if err := a.recoverCaps(jobs, unread, boxes); err != nil {
		a.fail("", "read the caps", err)
	}
	view := gate.View{Jobs: jobs, Load: viewLoad, Boxed: boxes.Slice != ""}
	if last, ok, err := d.LastSample(); err != nil {
		a.fail(job.ID, "read the last sample", err)
	} else if ok {
		view.Last = &last
	}
	now := time.Now()
	v := gate.Decide(*job, view, a.Limits, now)
	if !v.Start && v.By != "" {
		if err := d.MarkHeld(v.By); err != nil {
			a.fail(job.ID, "mark the sample held", err)
		}
	}
	if v.Start {
		if err := a.started(job, lease); err != nil {
			if job.Kind == gate.Exclusive {
				return gate.Verdict{}, seen{}, err
			}
			a.fail(job.ID, "update the job", err)
		}
		if job.Kind == gate.Exclusive && view.Boxed {
			a.capOthers(*job, boxes, now)
		}
	}
	return v, s, nil
}

// started marks the job running in its file.
func (a *App) started(job *gate.Job, lease *gate.Lease) error {
	job.State, job.Started, job.Why = gate.Running, time.Now(), ""
	return lease.Update(*job)
}

func isUnread(id string, unread []gate.Unread) bool {
	return slices.ContainsFunc(unread, func(u gate.Unread) bool { return u.ID == id })
}

// unreadErr is the errors of unread as one; nil for none.
func unreadErr(unread []gate.Unread) error {
	var errs []error
	for _, u := range unread {
		errs = append(errs, u.Err)
	}
	return errors.Join(errs...)
}
