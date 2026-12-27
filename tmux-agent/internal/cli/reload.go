package cli

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/ui"
)

// fzf stops a reload under way for the next one, so changes that come
// faster than a read of the rows (8 agents that end at once) would show
// nothing until the last of them. The panel's pick therefore sends the
// reloads, one at a time: a change that comes while one is under way is in
// the next.
const (
	askKind  = ".ask"  // the socket a change is told on
	tickKind = ".tick" // the socket a read tells its end on, and when to read again
)

const (
	// showTime is what fzf takes to show the rows after their read ended: a
	// reload before that throws them away.
	showTime = 15 * time.Millisecond
	// reloadLost is when a reload whose read told no end counts as over:
	// fzf stopped it for a key's.
	reloadLost = 150 * time.Millisecond
	// tellTimeout bounds a telling: a hook waits for it.
	tellTimeout = 100 * time.Millisecond
)

// askReload has the panel whose fzf listens on socket read its rows again.
func (a *app) askReload(ctx context.Context, socket string) error {
	if tell(strings.TrimSuffix(socket, ".sock")+askKind, "") == nil {
		return nil
	}
	return ui.Reload(ctx, socket, a.self) // a panel of a release with no such socket
}

// tellTick tells the panel's pick, when this runs for its fzf, that a read
// of the rows is over, and when they change next on their own (0: never).
func (a *app) tellTick(next int64) {
	if path := a.panelSocket(a.getenv("TMUX_PANE"), tickKind); path != "" {
		_ = tell(path, strconv.FormatInt(next, 10)) // no panel: a picker in a popup, or a look from the shell
	}
}

func tell(path, what string) error {
	c, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: path, Net: "unixgram"})
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	_ = c.SetWriteDeadline(time.Now().Add(tellTimeout)) // a pick that is stopped takes nothing
	_, err = c.Write([]byte(what))
	return err
}

// reloader has the panel's fzf, listening on socket, read its rows again
// when something changed, and when what they show changes on its own: at
// next, unix seconds (0: never), and then when its reads tell.
func (a *app) reloader(ctx context.Context, pane, socket string, next int64) (stop func(), err error) {
	ask, err := listenTold(a.panelSocket(pane, askKind))
	if err != nil {
		return nil, err
	}
	tick, err := listenTold(a.panelSocket(pane, tickKind))
	if err != nil {
		_ = ask.Close()
		_ = os.Remove(ask.LocalAddr().String())
		return nil, err
	}
	asks, ticks := told(ask), told(tick)
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		reloadLoop(ctx, asks, ticks, next, func() {
			rctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			if err := ui.Reload(rctx, socket, a.self); err != nil && ctx.Err() == nil {
				a.logf("reload the panel: %v", err)
			}
		})
	}()
	return func() {
		cancel()
		<-done
		for _, c := range []*net.UnixConn{ask, tick} {
			_ = c.Close()
			_ = os.Remove(c.LocalAddr().String())
		}
	}, nil
}

// reloadLoop reloads at an ask and at each time due, but not while a reload
// is under way.
func reloadLoop(ctx context.Context, asks, ticks <-chan string, next int64, reload func()) {
	due, over := time.NewTimer(0), time.NewTimer(0)
	due.Stop()
	over.Stop()
	setDue := func(at int64) {
		due.Stop()
		if at > 0 {
			// A moment past the second, so the read counts it.
			due.Reset(time.Until(time.Unix(at, 0)) + 50*time.Millisecond)
		}
	}
	setDue(next)
	underWay, changed := false, false
	start := func() {
		reload()
		underWay, changed = true, false
		over.Reset(reloadLost)
	}
	want := func() {
		if changed = true; !underWay {
			start()
		}
	}
	for {
		select {
		case <-ctx.Done():
			due.Stop()
			over.Stop()
			return
		case <-asks:
			want()
		case <-due.C:
			want()
		case at := <-ticks:
			if next, err := strconv.ParseInt(at, 10, 64); err == nil {
				setDue(next)
			}
			if underWay {
				over.Reset(showTime)
			}
		case <-over.C:
			if underWay = false; changed {
				start()
			}
		}
	}
}

func listenTold(path string) (*net.UnixConn, error) {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	return net.ListenUnixgram("unixgram", &net.UnixAddr{Name: path, Net: "unixgram"})
}

// told gives what conn is told until it closes; of what waits, the newest.
func told(conn *net.UnixConn) <-chan string {
	c := make(chan string, 1)
	go func() {
		buf := make([]byte, 32)
		for {
			n, err := conn.Read(buf)
			if err != nil {
				return
			}
			select {
			case <-c:
			default:
			}
			c <- string(buf[:n])
		}
	}()
	return c
}
