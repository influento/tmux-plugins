package scan

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/influento/tmux-plugins/internal/lockfile"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// limitsEvery is the least time between two asks of an agent's limits, on
// the whole machine: agy's boots a language server (about 2.3 s, 4 cores).
const limitsEvery = 5 * time.Minute

// limitsTimeout bounds one ask; one that fails or hangs writes nothing.
const limitsTimeout = 30 * time.Second

// limitsFile is a file of the asks of agent a's limits: with ".stamp" the one
// whose time is the last ask, with ".lock" the lock of one ask at a time.
func (c *Config) limitsFile(a spec.Agent, ext string) string {
	return filepath.Join(store.RuntimeDir(c.Getenv), "limits-"+a.Name()+ext)
}

// AskedLately reports whether agent a's limits were asked less than
// limitsEvery ago.
func (c *Config) AskedLately(a spec.Agent) bool {
	fi, err := os.Stat(c.limitsFile(a, ".stamp"))
	return err == nil && c.Now().Sub(fi.ModTime()) < limitsEvery
}

// KeepLimits asks agent a how much of its limits is used and logs each
// reading that is news. One ask runs at a time, at most once each
// limitsEvery: the stamp is set before the ask, so an ask that fails is
// not tried again at once.
func (c *Config) KeepLimits(ctx context.Context, a spec.Agent) error {
	lr, ok := a.(spec.LimitReader)
	if !ok || c.Store == nil {
		return nil
	}
	if err := os.MkdirAll(store.RuntimeDir(c.Getenv), 0o700); err != nil {
		return err
	}
	unlock, ok, err := lockfile.TryLock(c.limitsFile(a, ".lock"))
	if err != nil || !ok {
		return err // another ask runs
	}
	defer unlock()
	if c.AskedLately(a) {
		return nil
	}
	if err := touch(c.limitsFile(a, ".stamp"), c.Now()); err != nil {
		return err
	}
	ask, cancel := context.WithTimeout(ctx, limitsTimeout)
	defer cancel()
	readings, err := lr.ReadLimits(ask)
	if err != nil {
		return err
	}
	defer c.Lock(ctx)()
	var errs []error
	for _, r := range readings {
		r.At, r.Agent = c.Now().UTC().Truncate(time.Millisecond), a.Name()
		errs = append(errs, c.Store.AddReading(r))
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
