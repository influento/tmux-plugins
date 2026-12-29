package agent

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/influento/tmux-plugins/internal/lockfile"
)

// limitsEvery is the least time between two asks of an agent's limits, on
// the whole machine: agy's boots a language server (about 2.3 s, 4 cores).
const limitsEvery = 5 * time.Minute

// limitsTimeout bounds one ask; one that fails or hangs writes nothing.
const limitsTimeout = 30 * time.Second

// limitsStamp is the file whose time is the last ask of agent a's limits,
// and limitsLock the lock of one ask at a time.
func (e *Env) limitsStamp(a Agent) string {
	return filepath.Join(filepath.Dir(e.LockPath), "limits-"+a.Name()+".stamp")
}

func (e *Env) limitsLock(a Agent) string {
	return filepath.Join(filepath.Dir(e.LockPath), "limits-"+a.Name()+".lock")
}

// askedLately reports whether agent a's limits were asked less than
// limitsEvery ago.
func (e *Env) askedLately(a Agent) bool {
	fi, err := os.Stat(e.limitsStamp(a))
	return err == nil && e.now().Sub(fi.ModTime()) < limitsEvery
}

// limits starts, at the end of a turn of an agent that is a LimitReader,
// the background ask of its limits, unless it was asked lately.
func (e *Env) limits(a Agent) {
	if _, ok := a.(LimitReader); !ok || e.Limits == nil || e.LockPath == "" || e.askedLately(a) {
		return
	}
	e.Limits(a)
}

// KeepLimits asks agent a how much of its limits is used and logs each
// reading that is news. One ask runs at a time, at most once each
// limitsEvery: the stamp is set before the ask, so an ask that fails is
// not tried again at once.
func (e *Env) KeepLimits(ctx context.Context, a Agent) error {
	lr, ok := a.(LimitReader)
	if !ok || e.LockPath == "" || e.Store == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(e.LockPath), 0o700); err != nil {
		return err
	}
	unlock, ok, err := lockfile.TryLock(e.limitsLock(a))
	if err != nil || !ok {
		return err // another ask runs
	}
	defer unlock()
	if e.askedLately(a) {
		return nil
	}
	if err := touch(e.limitsStamp(a), e.now()); err != nil {
		return err
	}
	ask, cancel := context.WithTimeout(ctx, limitsTimeout)
	defer cancel()
	readings, err := lr.ReadLimits(ask)
	if err != nil {
		return err
	}
	defer e.lock(ctx)()
	var errs []error
	for _, r := range readings {
		r.At, r.Agent = e.logTime(), a.Name()
		errs = append(errs, e.Store.AddReading(r))
	}
	return errors.Join(errs...)
}

// touch sets the file's time to t, making it when it is not there.
func touch(path string, t time.Time) error {
	err := os.Chtimes(path, t, t)
	if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Chtimes(path, t, t)
}
