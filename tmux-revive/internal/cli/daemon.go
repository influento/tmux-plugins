package cli

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/influento/tmux-plugins/internal/lockfile"
)

// errReplaced ends a helper (scrollback-loop, shutdown-guard) whose
// program was replaced on disk, by an upgrade or a rebuild: once the
// helper let its lock go, Main runs the new program in its place, with the
// same arguments. tmux-init starts new helpers, but they find the old
// ones' locks taken and end.
var errReplaced = errors.New("replaced on disk")

// replacedCheck reports whether the program this process was started as
// is no longer the file it runs.
func replacedCheck() func() bool {
	path, err := exec.LookPath(os.Args[0])
	if err != nil {
		return func() bool { return false }
	}
	return func() bool {
		running, err := os.Stat("/proc/self/exe")
		if err != nil {
			return false
		}
		now, err := os.Stat(path)
		return err == nil && !os.SameFile(running, now)
	}
}

// runReplacement runs the program this process was started as in its
// place. A new file still being written (go build writes in place) does
// not run: then the process runs its own program again, which takes its
// lock back and looks again. It returns only when both fail.
func runReplacement() error {
	path, err := exec.LookPath(os.Args[0])
	if err == nil {
		err = syscall.Exec(path, os.Args, os.Environ())
	}
	return errors.Join(err, syscall.Exec("/proc/self/exe", os.Args, os.Environ()))
}

// scrollbackLoop captures scrollback and saves every
// @revive_scrollback_interval seconds, for as long as the server lives. One
// loop runs per server: tmux-init starts one on every run, and the others
// find the lock taken and end.
func (a *app) scrollbackLoop() error {
	unlock, alive, ok, err := a.perServer("scrollback")
	if err != nil || !ok {
		return err
	}
	defer unlock()
	replaced := replacedCheck()
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		interval := a.r.ScrollbackInterval(ctx)
		cancel()
		if interval == 0 {
			return nil
		}
		for range interval {
			if !alive() {
				return nil
			}
			if replaced() {
				return errReplaced
			}
			time.Sleep(time.Second)
		}
		a.tick()
	}
}

// perServer takes the lock of one long-running process per server, named
// name, and returns a check that the server still runs. ok is false when
// another process holds the lock.
func (a *app) perServer(name string) (unlock func(), alive func() bool, ok bool, err error) {
	socket, _, _ := strings.Cut(a.getenv("TMUX"), ",")
	h := fnv.New64a()
	h.Write([]byte(socket))
	unlock, ok, err = lockfile.TryLock(filepath.Join(a.r.LockDir, fmt.Sprintf("%s-%x.lock", name, h.Sum64())))
	if err != nil || !ok {
		return nil, nil, ok, err
	}
	alive = func() bool {
		if socket != "" {
			_, err := os.Stat(socket)
			return err == nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_, err := a.tmux.Run(ctx, "list-sessions")
		return err == nil
	}
	return unlock, alive, true, nil
}

// tick is one round of the scrollback timer: a save, which also sees
// programs started since the last tmux event and gives new panes their
// ids, then a capture, which keeps only panes with an id.
func (a *app) tick() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	a.saveAndCapture(ctx, "timed")
}

// saveAndCapture saves, then captures every pane's scrollback; why names
// the occasion in the log.
func (a *app) saveAndCapture(ctx context.Context, why string) {
	if _, err := a.r.Save(ctx, 0); err != nil {
		a.store.Logf(time.Now(), "%s save: %v", why, err)
	}
	if err := a.r.Capture(ctx); err != nil {
		a.store.Logf(time.Now(), "%s scrollback capture: %v", why, err)
	}
}
