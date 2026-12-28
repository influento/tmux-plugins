package revive

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/internal/lockfile"
	"github.com/influento/tmux-plugins/tmux-revive/internal/snapshot"
)

// optAgent is set by tmux-agent on a pane where an agent runs.
const optAgent = "@agent"

// stoppedFor is how long after a stop the windows that were open stay
// closed: their clients die with the server and retry within a moment.
const stoppedFor = 60 * time.Second

// ErrAgentPane refuses a stop run from an agent's pane: the user stops
// tmux, an agent does not.
var ErrAgentPane = errors.New("refused: run from an agent's pane")

// ErrNotSaved refuses a stop when the server's live state was not saved
// (a server never restored, or a save skipped during shutdown).
var ErrNotSaved = errors.New("refused: state not saved")

// ErrStopped is an attach --reattach in a window that was open when the
// user stopped tmux: the window closes, and nothing is restored.
var ErrStopped = errors.New("tmux was stopped on purpose")

// Stop saves, captures the scrollback, marks the server as stopped on
// purpose, then kills it. pane is the caller's $TMUX_PANE, "" outside
// tmux. With no server running it writes no mark and returns errNoServer.
func (r *Reviver) Stop(ctx context.Context, pane string) error {
	if pane != "" {
		v, ok, err := r.Tmux.Option(ctx, "-p", pane, optAgent)
		if err != nil {
			return fmt.Errorf("reading %s of %s: %w", optAgent, pane, err)
		}
		if ok && v != "" {
			return ErrAgentPane
		}
	}
	sessions, err := r.sessions(ctx)
	if err != nil {
		return err
	}
	if len(sessions) == 0 {
		return errNoServer
	}
	res, err := r.SaveNow(ctx)
	if err != nil {
		return err
	}
	switch res {
	case Written, Replaced, Unchanged, NoServer:
	default:
		return fmt.Errorf("%w (%s)", ErrNotSaved, res)
	}
	if err := r.Capture(ctx); err != nil {
		return err
	}
	if err := r.markStopped(); err != nil {
		return err
	}
	_, err = r.Tmux.Run(ctx, "kill-server")
	if err := noServer(err); err != nil && !errors.Is(err, errNoServer) {
		return errors.Join(err, r.unmarkStopped())
	}
	return nil
}

// SaveNow saves under the save lock, for a caller that goes on only once
// the state is saved (a capture, which skips a pane with no id; the
// server's end): a save a hook queued may still wait for it, and a
// coalesced save would return before writing.
func (r *Reviver) SaveNow(ctx context.Context) (SaveResult, error) {
	unlock, err := lockfile.Lock(ctx, r.lockPath("save"))
	if err != nil {
		return 0, err
	}
	defer unlock()
	return r.saveLocked(ctx)
}

func (r *Reviver) stoppedPath() string {
	return filepath.Join(r.LockDir, "stopped")
}

// markStopped writes the stop's time, in unix seconds. It replaces the
// mark whole: Attach reads it under no lock, and takes a mark it cannot
// read for no stop.
func (r *Reviver) markStopped() error {
	if err := os.MkdirAll(r.LockDir, 0o700); err != nil {
		return err
	}
	return snapshot.WriteAtomic(r.LockDir, r.stoppedPath(), []byte(strconv.FormatInt(r.now().Unix(), 10)+"\n"))
}

func (r *Reviver) unmarkStopped() error {
	if err := os.Remove(r.stoppedPath()); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// stoppedRecently reports whether a stop's mark is younger than
// stoppedFor.
func (r *Reviver) stoppedRecently() bool {
	b, err := os.ReadFile(r.stoppedPath())
	if err != nil {
		return false
	}
	at, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		return false
	}
	return r.now().Sub(time.Unix(at, 0)) < stoppedFor
}
