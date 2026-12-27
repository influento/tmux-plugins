package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/internal/hookjob"
	"github.com/influento/tmux-plugins/internal/lockfile"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// The clock of the schedules is a systemd user timer that looks each
// minute while a schedule waits. Its units are in systemd's runtime
// folder: they go at logout, and tmux-init writes them again. The service
// has the tmux server run the look, as a hook's job, so the look has the
// server's environment and outlives the service; with no server it does
// nothing, and the server's start brings the timer's next look.

const (
	clockUnit    = "tmux-agent-schedule"
	clockTimer   = clockUnit + ".timer"
	clockService = clockUnit + ".service"
)

// systemctlNotLoaded is the exit code of systemctl stop for a unit that
// systemd does not know.
const systemctlNotLoaded = 5

// clockTimeout bounds the work on the units.
const clockTimeout = 10 * time.Second

// syncClock starts the clock when a schedule waits, and stops it when
// none does. Two at once go one after the other, each with the schedules
// as they are then.
func (a *app) syncClock(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, clockTimeout)
	defer cancel()
	unlock, err := lockfile.Lock(ctx, filepath.Join(store.RuntimeDir(a.getenv), "clock.lock"))
	if err != nil {
		return err
	}
	defer unlock()
	scs, err := a.env.Store.Schedules()
	for _, sc := range scs {
		if sc.Failed == "" {
			if err != nil {
				a.logf("schedules: %v", err) // the others still need the clock
			}
			return a.startClock(ctx)
		}
	}
	if err != nil {
		return err // one that cannot be read may still wait
	}
	err = systemctl(ctx, "stop", clockTimer)
	if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.ExitCode() == systemctlNotLoaded {
		return nil // its units went at the last logout: nothing runs
	}
	return err
}

func (a *app) startClock(ctx context.Context) error {
	rt := a.getenv("XDG_RUNTIME_DIR")
	if !filepath.IsAbs(rt) {
		return errors.New("no XDG_RUNTIME_DIR: the schedules' clock is a systemd user timer")
	}
	socket, err := a.tmux.Output(ctx, "display-message", "-p", "#{socket_path}")
	if err != nil {
		return err
	}
	tmux, err := exec.LookPath("tmux")
	if err != nil {
		return err
	}
	dir := filepath.Join(rt, "systemd", "user")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	reloadMark := filepath.Join(store.RuntimeDir(a.getenv), "clock.reload")
	_, err = os.Stat(reloadMark)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	needReload := err == nil
	for name, text := range map[string]string{
		clockTimer:   "[Unit]\nDescription=Looks for due tmux-agent schedules\n\n[Timer]\nOnCalendar=minutely\nAccuracySec=1s\n",
		clockService: clockServiceText(tmux, strings.TrimSpace(socket)),
	} {
		path := filepath.Join(dir, name)
		if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, []byte(text)) {
			continue
		}
		if !needReload {
			if err := os.MkdirAll(filepath.Dir(reloadMark), 0o700); err != nil {
				return err
			}
			if err := writeFileAtomic(reloadMark, nil); err != nil {
				return err
			}
			needReload = true
		}
		if err := writeFileAtomic(path, []byte(text)); err != nil {
			return err
		}
	}
	if needReload {
		if err := systemctl(ctx, "daemon-reload"); err != nil {
			return err
		}
		_ = os.Remove(reloadMark)
	}
	return systemctl(ctx, "start", clockTimer)
}

// clockServiceText is the service: the - has systemd take the exit code
// of a tmux with no server for a success.
func clockServiceText(tmux, socket string) string {
	look := fmt.Sprintf("tmux-agent %s schedule look%s", hookjob.Arg, hookjob.Guard)
	return "[Unit]\nDescription=Gives due tmux-agent schedules to their agents\n\n[Service]\nType=oneshot\nExecStart=-" +
		unitQuote(tmux) + " -S " + unitQuote(socket) + " run-shell -b " + unitQuote(look) + "\n"
}

// unitQuote is s as one word of a unit's command line.
func unitQuote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%", "$", "$$").Replace(s) + `"`
}

func systemctl(ctx context.Context, args ...string) error {
	out, err := exec.CommandContext(ctx, "systemctl", append([]string{"--user"}, args...)...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("systemctl --user %s: %w: %s", strings.Join(args, " "), err, bytes.TrimSpace(out))
	}
	return nil
}
