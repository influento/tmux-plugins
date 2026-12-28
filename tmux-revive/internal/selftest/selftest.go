// Package selftest lets a test binary stand in for the tmux-revive binary,
// so integration tests run the code under test, built with the test's own
// flags (the race detector included), without a separate build.
//
// A test package calls Main from TestMain, and Install on each sandbox: the
// sandbox then holds the test binary as tmux-revive, and every run of it
// there, from a tmux hook, a pane or a terminal, is tmux-revive.
package selftest

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/lockfile"
	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-revive/internal/cli"
)

// envVar marks a run of the test binary as tmux-revive.
const envVar = "TMUX_REVIVE_SELFTEST"

// The locks of a save (revive.Reviver.Save), files in its lock folder: it
// holds the first while it waits to run, the second while it runs.
const (
	queueLock = "queue.lock"
	saveLock  = "save.lock"
)

// Main runs tmux-revive when the test binary was started as it, and the
// tests otherwise.
func Main(m *testing.M) {
	tmuxtest.SelfMain(m, envVar, func() int {
		return cli.Main("selftest", os.Args[1:], os.Stdout, os.Stderr)
	})
}

// Install puts the test binary into the sandbox as tmux-revive (see
// tmuxtest.Sandbox.InstallSelf). Call it before the server starts.
//
// tmux hooks run saves in the background, and one may still be writing
// when the test ends. Install's cleanup runs after the server's (cleanups
// run last-registered first), and waits for those saves, so that none
// writes into a sandbox being removed.
func Install(tb testing.TB, sb *tmuxtest.Sandbox) {
	tb.Helper()
	sb.InstallSelf(tb, "tmux-revive", envVar)
	lockDir := filepath.Join(sb.RuntimeDir, "tmux-revive")
	tb.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := WaitIdle(ctx, lockDir); err != nil {
			tb.Errorf("saves still running at the end of the test: %v", err)
		}
	})
}

// WaitIdle waits until no save runs or waits to run, under the locks in
// lockDir. A save that starts later finds what it finds then.
func WaitIdle(ctx context.Context, lockDir string) error {
	for _, name := range []string{queueLock, saveLock} {
		unlock, err := lockfile.Lock(ctx, filepath.Join(lockDir, name))
		if err != nil {
			return err
		}
		unlock()
	}
	return nil
}
