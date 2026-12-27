package attention

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/influento/tmux-plugins/tmux-agent/internal/sidebar"
)

// KillSession kills the named session from the picker. The last session
// outside the skipped ones is refused: the client, and with it the terminal,
// would go too. Clients on the session move to another one first, as tmux
// detaches them otherwise (detach-on-destroy).
func (c *Core) KillSession(ctx context.Context, name string) error {
	skip, err := c.Skipper(ctx)
	if err != nil {
		return err
	}
	out, err := c.Tmux.Output(ctx, "list-sessions", "-F", "#{session_name}")
	if err != nil {
		return err
	}
	other := ""
	for _, s := range lines(out) {
		if s != name && !skip(s) && other == "" {
			other = s
		}
	}
	if other == "" {
		_, err := c.Tmux.Run(ctx, "display-message", "tmux-agent: "+name+" is the last session")
		return err
	}
	out, err = c.Tmux.Output(ctx, "list-clients", "-F", "#{client_name}"+sep+"#{client_session}")
	if err != nil {
		return err
	}
	for _, l := range lines(out) {
		f := split(l, 2)
		if f[1] != name {
			continue
		}
		if _, err := c.Tmux.Run(ctx, "switch-client", "-c", f[0], "-t", "="+other+":"); err != nil {
			return err
		}
	}
	_, err = c.Tmux.Run(ctx, "kill-session", "-t", "="+name)
	return err
}

// killTarget is a parsed target for Kill: a session ("=name:" or "$id:"),
// a window ("@id", "$sid:@id", "=name:@id" or "=name:index") or a pane
// ("%id", "$sid:@id.%id", "=name:@id.%id" or "=name:index.pane").
type killTarget struct {
	session    string
	isSession  bool
	isPane     bool
	wantWindow string
	wantPane   string
}

func parseKillTarget(target string) (killTarget, bool) {
	if target == "" {
		return killTarget{}, false
	}
	if strings.HasPrefix(target, "%") {
		return killTarget{isPane: true, wantPane: target}, len(target) > 1
	}
	if strings.HasPrefix(target, "@") {
		return killTarget{wantWindow: target}, len(target) > 1
	}
	session, rest, ok := strings.Cut(strings.TrimPrefix(target, "="), ":")
	if !ok || session == "" {
		return killTarget{}, false
	}
	if rest == "" {
		return killTarget{session: session, isSession: true}, true
	}
	win, pane, hasDot := strings.Cut(rest, ".")
	kt := killTarget{isPane: hasDot || strings.HasPrefix(rest, "%")}
	if strings.HasPrefix(win, "@") {
		kt.wantWindow = win
	}
	if hasDot && strings.HasPrefix(pane, "%") {
		kt.wantPane = pane
	} else if !hasDot && strings.HasPrefix(rest, "%") {
		kt.wantPane = rest
	}
	return kt, true
}

// Kill kills what a picker row names: a session ("=name:"), a window
// ("@id", "$sid:@id", "=name:@id" or "=name:index") or a pane ("%id",
// "$sid:@id.%id" or "=name:index.pane"). Killing a window's last pane
// kills the window, and a session's last window the session, so those
// follow KillSession's rule.
func (c *Core) Kill(ctx context.Context, target string) error {
	kt, ok := parseKillTarget(target)
	if !ok {
		return fmt.Errorf("not a picker target: %q", target)
	}
	if kt.isSession {
		session := kt.session
		if strings.HasPrefix(session, "$") {
			out, err := c.Tmux.Output(ctx, "display-message", "-p", "-t", target, "#{session_name}")
			if err != nil {
				return err
			}
			session = strings.TrimSpace(out)
			if session == "" {
				return nil
			}
		}
		return c.KillSession(ctx, session)
	}
	out, err := c.Tmux.Output(ctx, "display-message", "-p", "-t", target,
		"#{session_name}"+sep+"#{window_id}"+sep+"#{pane_id}"+sep+"#{session_windows}"+sep+"#{window_panes}")
	if err != nil {
		return err
	}
	f := split(out, 5)
	session, wid, pid := f[0], f[1], f[2]
	if (kt.wantWindow != "" && wid != kt.wantWindow) || (kt.wantPane != "" && pid != kt.wantPane) {
		return nil
	}
	lastWindow, lastPane := f[3] == "1", f[4] == "1"
	switch {
	case lastWindow && (lastPane || !kt.isPane):
		return c.KillSession(ctx, session)
	case kt.isPane && !lastPane:
		_, err = c.Tmux.Run(ctx, "kill-pane", "-t", target)
	default:
		_, err = c.Tmux.Run(ctx, "kill-window", "-t", target)
	}
	return err
}

// Jump goes to the next pane that needs the user, else the next unread done
// one. A second press walks on past the current pane.
func (c *Core) Jump(ctx context.Context) error {
	here, _ := c.Tmux.Output(ctx, "display-message", "-p", "#{pane_id}") // none outside a client
	rows, _, err := c.listRows(ctx)
	if err != nil {
		return err
	}
	var ids []string
	for _, r := range rows {
		if r.Rank <= Done.Rank() {
			ids = append(ids, r.Pane)
		}
	}
	if len(ids) == 0 {
		_, err := c.Tmux.Run(ctx, "display-message", "nothing needs you")
		return err
	}
	next := ids[0]
	if i := slices.Index(ids, here); i >= 0 {
		next = ids[(i+1)%len(ids)]
	}
	return c.GoTo(ctx, next)
}

// GoTo shows the pane in the current client and marks it seen.
func (c *Core) GoTo(ctx context.Context, pane string) error {
	if _, err := c.Tmux.Run(ctx, "switch-client", "-t", pane); err != nil {
		if _, err := c.Tmux.Run(ctx, "select-window", "-t", pane); err != nil {
			return err
		}
	}
	if _, err := c.Tmux.Run(ctx, "select-pane", "-t", pane); err != nil {
		return err
	}
	return c.Seen(ctx, pane)
}

// OptBorders, set to "off" in tmux.conf, keeps the label lines off: a
// window without the panel then has the global pane-border-status.
const OptBorders = "@attention_borders"

// LabelLines is the tmux command that sets the label lines of the window
// with id window as its panes are when tmux runs it, so that it can go in
// the command list that moves the panel: none while the panel is in the
// window (it lists the window's panes, and is the window's full height),
// else top for a split window and off for a single pane.
func LabelLines(window string) []string {
	panel := "#{P:#{?#{" + sidebar.OptClient + "},p,}}"
	mains := "#{P:#{?#{" + sidebar.OptClient + "},,x}}"
	return []string{
		"if-shell", "-F", "-t", window,
		"#{&&:#{==:#{" + OptBorders + "},off},#{==:" + panel + ",}}",
		"set-option -wu -t " + window + " pane-border-status",
		"set-option -wF -t " + window + ` pane-border-status "#{?` + panel + `,off,#{?#{m:xx*,` + mains + `},top,off}}"`,
	}
}

// Borders sets the window's label lines (LabelLines), then renders the
// counts, since a pane that left took its flag. A window that is gone has
// no lines to set.
func (c *Core) Borders(ctx context.Context, window string) error {
	if window != "" {
		// The id: the window goes into LabelLines' commands unquoted.
		id, err := c.Tmux.Output(ctx, "display-message", "-p", "-t", window, "#{window_id}")
		switch {
		case err != nil && !IsGone(err):
			return err
		case err == nil:
			if _, err := c.Tmux.Run(ctx, LabelLines(strings.TrimSpace(id))...); err != nil {
				return err
			}
		}
	}
	return c.Status(ctx)
}

// onScreen is #{window_active}#{pane_active} of the pane its session
// shows.
const onScreen = "11"

// Visible reports whether the pane is on screen in a focused client: the
// active pane of its window, the active window of its session, and a client
// of that session has focus.
func (c *Core) Visible(ctx context.Context, pane string) (bool, error) {
	out, err := c.Tmux.Output(ctx, "display-message", "-p", "-t", pane, "#{window_active}#{pane_active}"+sep+"#{session_id}")
	if err != nil {
		return false, err
	}
	f := split(out, 2)
	if f[0] != onScreen {
		return false, nil
	}
	focused, err := c.focusedSessions(ctx)
	return focused[f[1]], err
}

// focusedSessions are the ids of the sessions a focused client shows.
// tmux 3.8 shows focus in #{client_flags}; it has no client_focused
// format.
func (c *Core) focusedSessions(ctx context.Context) (map[string]bool, error) {
	out, err := c.Tmux.Output(ctx, "list-clients", "-F", "#{session_id}"+sep+"#{client_flags}")
	if err != nil {
		return nil, err
	}
	focused := map[string]bool{}
	for _, l := range lines(out) {
		f := split(l, 2)
		if slices.Contains(strings.Split(f[1], ","), "focused") {
			focused[f[0]] = true
		}
	}
	return focused, nil
}

// Notification is what to tell the desktop about a flag, after the moment
// a notification waits: ok is false when the flag changed since, or the pane
// is on screen.
func (c *Core) Notification(ctx context.Context, pane string, s State) (title, body string, ok bool, err error) {
	cur, reason, err := c.FlagOf(ctx, pane)
	if err != nil || cur != s {
		return "", "", false, err
	}
	visible, err := c.Visible(ctx, pane)
	if err != nil || visible {
		return "", "", false, err
	}
	out, err := c.Tmux.Output(ctx, "display-message", "-p", "-t", pane, "#{window_name}"+sep+"#{@attention_failed}")
	if err != nil {
		return "", "", false, err
	}
	f := split(out, 2)
	name, failed := f[0], f[1] == "1"
	switch {
	case s == NeedsYou:
		return name + " needs you", or(reason, "waiting for a decision"), true, nil
	case s == Done && failed:
		return name + " failed", or(strings.TrimPrefix(reason, FailedPrefix), "no reason given"), true, nil
	case s == Done:
		return name + " is done", or(reason, "turn ended"), true, nil
	}
	return "", "", false, nil
}

func or(v, def string) string {
	if v == "" {
		return def
	}
	return v
}
