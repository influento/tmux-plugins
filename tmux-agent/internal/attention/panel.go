package attention

import (
	"context"

	"github.com/influento/tmux-plugins/tmux-agent/internal/sidebar"
)

// View is a layout of the panel's rows.
type View string

const (
	// TreeView lists each session's windows: agent windows first, then
	// the others, dim. The panel opens in it.
	TreeView View = "tree"
	// StateView lists only agents, grouped by their flag.
	StateView View = "state"
)

// Views are the panel's views in the order Tab steps through them.
var Views = []View{TreeView, StateView}

// AgentMark is how the panel shows which agent runs in a window: a glyph in
// the agent's colour.
type AgentMark struct {
	Glyph  string
	Colour string // #rrggbb
}

// defaultGlyph marks an agent that has no mark of its own.
const defaultGlyph = "◆"

// Panel is what the panel's rows depend on besides the panes.
type Panel struct {
	View      View
	Words     []string // the search query's words
	Current   string   // the client's session: its line marked ▾, the others ▸
	Width     int      // the columns of a row
	Col       Colours
	Marks     map[string]AgentMark // by agent name or command
	Detached  []DetachedBox        // boxes whose agent has exited, with processes left
	Schedules []PanelSchedule      // prompts that wait for their time
	Now       int64                // when the schedules were read, unix seconds
	modelW    int                  // the model column's width, 0 for no column
}

// RenderPickRows lays out the panel from List's rows (best first) and the
// sessions in tmux's order.
func RenderPickRows(rows []Row, sessions []string, p Panel) []PickRow {
	p.modelW = modelWidth(rows, p)
	if p.View == StateView {
		return renderState(rows, p)
	}
	return renderTree(rows, sessions, p)
}

// PickRows returns the panel's rows, skipped sessions left out. It sweeps
// first. The colours and the marks come from the core.
func (c *Core) PickRows(ctx context.Context, p Panel) ([]PickRow, error) {
	rows, _, err := c.PickRowsNext(ctx, p)
	return rows, err
}

// PickRowsNext is PickRows, and when what they show changes with no event
// to tell (NextChange); 0 for never.
func (c *Core) PickRowsNext(ctx context.Context, p Panel) ([]PickRow, int64, error) {
	rows, detached, now, err := c.list(ctx)
	if err != nil {
		return nil, 0, err
	}
	next, changes := NextChange(rows, now)
	out, err := c.Tmux.Output(ctx, "list-sessions", "-F", "#{session_name}")
	if err != nil {
		return nil, 0, err
	}
	sessions := lines(out)
	p.Current = c.clientSession(ctx)
	p.Col, p.Marks, p.Now = c.colours(ctx), c.Marks, now
	if c.Boxes != nil {
		p.Detached = detached
	}
	if c.Schedules != nil {
		p.Schedules = c.Schedules(ctx, now)
	}
	take := func(t int64) {
		if t > now && (!changes || t < next) {
			next, changes = t, true
		}
	}
	for _, d := range p.Detached {
		if d.Started > 0 {
			take(now + AgeChange(max(now-d.Started, 0)))
		}
		for _, pr := range d.Procs {
			if pr.Started > 0 {
				take(now + AgeChange(max(now-pr.Started, 0)))
			}
		}
	}
	for _, s := range p.Schedules {
		if s.Due > now {
			take(now + timeLeftChange(s.Due-now))
		}
	}
	return RenderPickRows(rows, sessions, p), next, nil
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
