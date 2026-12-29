package attention

import (
	"cmp"
	"slices"
	"strings"
)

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

// The fields of Kill's line of its target, by their place in it.
const (
	killSessionName = iota
	killWindowID
	killPaneID
	killSessionWindows
	killWindowPanes
	killFields // how many there are
)

// killFormats is the tmux format of each field of Kill's line.
var killFormats = [killFields]string{
	killSessionName:    "#{session_name}",
	killWindowID:       "#{window_id}",
	killPaneID:         "#{pane_id}",
	killSessionWindows: "#{session_windows}",
	killWindowPanes:    "#{window_panes}",
}

// killAct is what Kill does.
type killAct int

const (
	killNothing killAct = iota
	killSession
	killWindow
	killPane
)

// decideKill decides from out, Kill's line of a window or a pane, what
// killing kt kills: nothing when tmux resolved the target to another
// window or pane, as the one kt names is gone. session is the target's.
func decideKill(kt killTarget, out string) (act killAct, session string) {
	f := split(out, killFields)
	session = f[killSessionName]
	if (kt.wantWindow != "" && f[killWindowID] != kt.wantWindow) || (kt.wantPane != "" && f[killPaneID] != kt.wantPane) {
		return killNothing, session
	}
	lastWindow, lastPane := f[killSessionWindows] == "1", f[killWindowPanes] == "1"
	switch {
	case lastWindow && (lastPane || !kt.isPane):
		return killSession, session
	case kt.isPane && !lastPane:
		return killPane, session
	}
	return killWindow, session
}

// nextJumpTarget is the pane Jump goes to from the pane here: the first of
// rows (best first) that needs the user or is done, or the one after here
// when here is one of them; "" for none.
func nextJumpTarget(rows []Row, here string) string {
	var ids []string
	for _, r := range rows {
		if r.Rank <= Done.Rank() {
			ids = append(ids, r.Pane)
		}
	}
	if len(ids) == 0 {
		return ""
	}
	return ids[(slices.Index(ids, here)+1)%len(ids)]
}

// parseFocusedSessions reads the ids of the sessions a focused client
// shows, from a line per client: its session's id and its flags.
func parseFocusedSessions(out string) map[string]bool {
	focused := map[string]bool{}
	for _, l := range lines(out) {
		f := split(l, 2)
		if slices.Contains(strings.Split(f[1], ","), "focused") {
			focused[f[0]] = true
		}
	}
	return focused
}

// formatNotification is what to tell the desktop about the flag s of a pane
// in the window name; ok is false for a flag that notifies of nothing.
func formatNotification(name string, s State, failed bool, reason string) (title, body string, ok bool) {
	switch {
	case s == NeedsYou:
		return name + " needs you", cmp.Or(reason, "waiting for a decision"), true
	case s == Done && failed:
		return name + " failed", cmp.Or(strings.TrimPrefix(reason, FailedPrefix), "no reason given"), true
	case s == Done:
		return name + " is done", cmp.Or(reason, "turn ended"), true
	}
	return "", "", false
}
