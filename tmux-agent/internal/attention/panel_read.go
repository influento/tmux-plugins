package attention

import (
	"context"
	"os"

	"github.com/influento/tmux-plugins/tmux-agent/internal/sidebar"
)

// PickRowsNext returns the panel's rows, skipped sessions left out, and when
// what they show changes with no event to tell (NextPickChange). It
// sweeps first. The colours and the marks come from the core.
func (c *Core) PickRowsNext(ctx context.Context, p Panel) ([]PickRow, int64, error) {
	rows, detached, now, err := c.list(ctx)
	if err != nil {
		return nil, 0, err
	}
	out, err := c.Tmux.Output(ctx, "list-sessions", "-F", "#{session_name}")
	if err != nil {
		return nil, 0, err
	}
	sessions := lines(out)
	p.Home, _ = os.UserHomeDir()
	p.Current = c.clientSession(ctx)
	p.Col, p.Marks, p.Now = c.colours(ctx), c.Marks, now
	if c.Boxes != nil {
		p.Detached = detached
	}
	if c.Schedules != nil {
		p.Schedules = c.Schedules(ctx, now)
	}
	return RenderPickRows(rows, sessions, p), NextPickChange(rows, p), nil
}

// clientSession is the session of the client that $TMUX_PANE's panel
// (sidebar.OptClient) follows, else the pane's own session. A pane's
// session_name is the one used last of the sessions that hold its window,
// so a grouped or linked window gives another client's. Outside tmux it is
// the session tmux picks for a command with no client.
func (c *Core) clientSession(ctx context.Context) string {
	out, err := c.Tmux.Output(ctx, "display-message", "-p", "#{"+sidebar.OptClient+"}"+sep+"#{session_name}")
	if err != nil {
		return ""
	}
	f := split(out, 2)
	if f[0] == "" {
		return f[1]
	}
	clients, err := c.Tmux.Output(ctx, "list-clients", "-F", "#{client_name}"+sep+"#{client_session}")
	if err != nil {
		return f[1]
	}
	for _, l := range lines(clients) {
		if cl := split(l, 2); cl[0] == f[0] {
			return cl[1]
		}
	}
	return f[1]
}
