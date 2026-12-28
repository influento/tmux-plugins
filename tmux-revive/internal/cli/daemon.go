package cli

import (
	"context"
	"fmt"
	"hash/fnv"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/influento/tmux-plugins/internal/lockfile"
)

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
	// tmux sends its run-shell jobs SIGTERM as it exits: the loop ends, and
	// a tick under way gives up its save and capture.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGHUP, syscall.SIGINT)
	defer stop()
	replaced := a.replacedCheck()
	for {
		octx, cancel := context.WithTimeout(ctx, 5*time.Second)
		interval := a.r.ScrollbackInterval(octx)
		cancel()
		if interval == 0 {
			return nil
		}
		for range interval {
			// A signal comes first: a loop that it ends runs no new program.
			if ctx.Err() != nil || !alive() {
				return nil
			}
			if replaced() {
				return errReplaced
			}
			if !sleepCtx(ctx, time.Second) {
				return nil
			}
		}
		a.tick(ctx)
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
func (a *app) tick(ctx context.Context) {
	a.saveAndCapture(ctx, saveTime, "timed")
}

// saveTime is the most a save and capture gets. One that still runs then
// is stuck (a save lock that never goes free), and what waits for it,
// the timer, the logout watch or the shutdown's lock, must go on.
const saveTime = 2 * time.Minute

// saveAndCapture saves, then captures every pane's scrollback, and gives
// up after limit; why names the occasion in the log.
func (a *app) saveAndCapture(ctx context.Context, limit time.Duration, why string) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	// Not Save: coalesced behind a hook's queued save it writes nothing, and
	// the capture would run before that save gives the new panes their ids.
	if _, err := a.r.SaveNow(ctx); err != nil {
		a.store.Logf(time.Now(), "%s save: %v", why, err)
	}
	if err := a.r.Capture(ctx); err != nil {
		a.store.Logf(time.Now(), "%s scrollback capture: %v", why, err)
	}
}
