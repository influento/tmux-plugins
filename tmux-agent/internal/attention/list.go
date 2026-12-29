package attention

import (
	"context"
	"slices"
	"strings"

	"github.com/influento/tmux-plugins/tmux-agent/internal/sidebar"
)

// DefaultSkipSessions hides tmux-overlay's sessions when the global option
// @skip_sessions is unset. Set it to "" to list every session.
const DefaultSkipSessions = "ov-*"

// Skipper returns a test for sessions the list, the pickers and the jump
// leave out: names matching a pattern in @skip_sessions (globs, space
// separated).
func (c *Core) Skipper(ctx context.Context) (func(session string) bool, error) {
	v, ok, err := c.Tmux.Option(ctx, "-g", "", "@skip_sessions")
	if err != nil {
		return nil, err
	}
	if !ok {
		v = DefaultSkipSessions
	}
	patterns := strings.Fields(v)
	return func(session string) bool {
		return matchAnyPattern(patterns, session)
	}, nil
}

// isAgent reports whether a pane's command is an agent: one the core was
// told about, or the one the pane's launcher runs.
func (c *Core) isAgent(cmd, launched string) bool {
	return cmd != "" && (cmd == launched || slices.Contains(c.Agents, cmd))
}

// List returns every pane outside the skipped sessions: flagged panes by
// rank, oldest first; then idle agents and panes whose flag a sweep dropped;
// then everything else. It sweeps first.
func (c *Core) List(ctx context.Context) ([]Row, error) {
	rows, _, _, err := c.list(ctx)
	return rows, err
}

// listFormats is the tmux format of each field of list's line.
var listFormats = [listFields]string{
	listSession:       "#{session_name}",
	listIndex:         "#{window_index}.#{pane_index}",
	listPane:          "#{pane_id}",
	listWindow:        "#{window_name}",
	listState:         "#{@attention}",
	listReason:        "#{@attention_reason}",
	listAt:            "#{@attention_at}",
	listCommand:       "#{pane_current_command}",
	listGone:          "#{@attention_gone}",
	listAgent:         "#{@agent}",
	listTitle:         "#{pane_title}",
	listFailed:        "#{@attention_failed}",
	listIdleAt:        "#{" + OptIdleAt + "}",
	listLabels:        "#{" + OptLabels + "}",
	listPanel:         "#{" + sidebar.OptClient + "}",
	listSubagents:     "#{" + OptSubagents + "}",
	listNested:        "#{" + OptNested + "}",
	listContext:       "#{" + OptContext + "}",
	listRole:          "#{" + OptRole + "}",
	listNestedRoles:   "#{" + OptNestedRoles + "}",
	listTask:          "#{" + OptTask + "}",
	listTaskTitle:     "#{" + OptTaskTitle + "}",
	listWindowID:      "#{window_id}",
	listSessionID:     "#{session_id}",
	listLinked:        "#{window_linked}",
	listModel:         "#{" + OptModel + "}",
	listOwner:         "#{" + OptOwner + "}",
	listOwnerName:     "#{" + OptOwnerName + "}",
	listHandoffAt:     "#{" + OptHandoffAt + "}",
	listMove:          "#{" + OptMove + "}",
	listContextTokens: "#{" + OptContextTokens + "}",
	listWarm:          "#{" + OptWarm + "}",
	listBox:           "#{" + OptBox + "}",
	listAgentCwd:      "#{@agent_cwd}",
	listPaneCwd:       "#{pane_current_path}",
	listOnScreen:      "#{window_active}#{pane_active}",
	listAgentState:    "#{" + OptAgentState + "}",
	listAsks:          "#{" + OptAsks + "}",
}

// listRows reads and sorts every non-skipped pane without loading boxes or jobs.
func (c *Core) listRows(ctx context.Context) ([]Row, int64, error) {
	dropped, err := c.Sweep(ctx)
	if err != nil {
		return nil, 0, err
	}
	if dropped {
		if err := c.Status(ctx); err != nil {
			return nil, 0, err
		}
	}
	skip, err := c.Skipper(ctx)
	if err != nil {
		return nil, 0, err
	}
	out, err := c.Tmux.Output(ctx, "list-panes", "-a", "-F", strings.Join(listFormats[:], sep))
	if err != nil {
		return nil, 0, err
	}
	focused, err := c.focusedSessions(ctx)
	if err != nil {
		return nil, 0, err
	}
	now := c.now().Unix()
	rows := parseListRows(out, listEnv{
		now: now, skip: skip, focused: focused,
		isAgent: c.isAgent, modelParts: c.ModelParts, moveStep: c.MoveStep,
	})
	SortRows(rows)
	return rows, now, nil
}

// list is List, its detached boxes, and the time its ages count to, unix seconds.
func (c *Core) list(ctx context.Context) ([]Row, []DetachedBox, int64, error) {
	rows, now, err := c.listRows(ctx)
	if err != nil {
		return nil, nil, 0, err
	}
	var detached []DetachedBox
	if c.Boxes != nil {
		var live map[string][]BoxProc
		live, detached = c.Boxes(ctx, now)
		for i := range rows {
			if rows[i].Box != "" {
				rows[i].Procs = live[rows[i].Box]
			}
		}
	}
	if c.Jobs != nil {
		byPane := c.Jobs(ctx, now)
		for i := range rows {
			if js := byPane[rows[i].Pane]; len(js) > 0 {
				rows[i].Jobs = js
			}
		}
	}
	return rows, detached, now, nil
}

// SessionRows returns the session picker's rows, skipped sessions left out.
// It sweeps first.
func (c *Core) SessionRows(ctx context.Context) ([]SessionRow, error) {
	dropped, err := c.Sweep(ctx)
	if err != nil {
		return nil, err
	}
	if dropped {
		if err := c.Status(ctx); err != nil {
			return nil, err
		}
	}
	skip, err := c.Skipper(ctx)
	if err != nil {
		return nil, err
	}
	out, err := c.Tmux.Output(ctx, "list-sessions", "-F", "#{session_name}")
	if err != nil {
		return nil, err
	}
	var sessions []string
	for _, s := range lines(out) {
		if !skip(s) {
			sessions = append(sessions, s)
		}
	}
	out, err = c.Tmux.Output(ctx, "list-windows", "-a", "-F",
		"#{session_name}"+sep+"#{window_name}"+sep+"#{@attention_win}"+sep+"#{@attention_win_failed}")
	if err != nil {
		return nil, err
	}
	var windows []Window
	for _, l := range lines(out) {
		f := split(l, 4)
		windows = append(windows, Window{Session: f[0], Name: f[1], State: State(f[2]), Failed: f[3] == "1"})
	}
	return RenderSessionRows(sessions, windows, c.colours(ctx)), nil
}
