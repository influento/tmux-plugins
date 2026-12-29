package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/influento/tmux-plugins/internal/applog"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/events"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// emit writes ev to the event log, with its time and the part that saw
// it, where it names none.
func (a *app) emit(ev events.Event) {
	if ev.At.IsZero() {
		ev.At = time.Now()
	}
	if ev.By == "" {
		ev.By = a.by
	}
	a.events.Append(ev)
}

// flagChanged writes the line of a change of a pane's flag.
func (a *app) flagChanged(fc attention.FlagChange) {
	ev := events.Event{Kind: events.FlagChanged, Pane: fc.Pane, From: fc.From, To: fc.To, Reason: fc.Reason}
	agent.EventInfo(fc.Info, &ev)
	if fc.Swept {
		ev.By = "sweep"
	}
	a.emit(ev)
}

// labelChanged writes the line of a change of a pane's label.
func (a *app) labelChanged(lc attention.LabelChange) {
	ev := events.Event{
		Kind: events.LabelChanged, Pane: lc.Pane, Source: lc.To.Source,
		From: lc.From.Shown(), To: lc.To.Shown(), Tokens: lc.To.Tokens,
	}
	agent.EventInfo(lc.Info, &ev)
	a.emit(ev)
}

// logLimit is the size at which the log moves to log.old: a day or more
// of hook events with TMUX_AGENT_DEBUG set.
const logLimit = 4 << 20

// logPathFor is the path of tmux-agent's log file under getenv's state folder.
func logPathFor(getenv func(string) string) string {
	return filepath.Join(store.StateDir(getenv), "log")
}

// writeLogf appends one timestamped line to path.
func writeLogf(path, format string, args ...any) {
	line := fmt.Sprintf("%s %d %s", time.Now().Format("2006-01-02T15:04:05.000Z07:00"), os.Getpid(), fmt.Sprintf(format, args...))
	applog.Append(path, logLimit, line)
}

// logf writes a line to the log: errors no caller can show, since the
// terminal or the hook's output belongs to the agent.
func (a *app) logf(format string, args ...any) {
	writeLogf(a.logPath, format, args...)
}

// printErr prints an error on the caller's terminal, as a line of
// tmux-agent's.
func (a *app) printErr(err error) {
	fmt.Fprintf(a.stderr, "tmux-agent %v\n", err)
}

// logErr writes an error to the log.
func (a *app) logErr(err error) {
	a.logf("%v", err)
}

// debugf writes a line to the log when TMUX_AGENT_DEBUG is set: each hook
// event and each change of the context share.
func (a *app) debugf(format string, args ...any) {
	if a.debug {
		a.logf(format, args...)
	}
}

// tracef writes a line to the log, always: each move of a client or a
// panel and why, each switch the panel's follow hook sees, and each place
// that moves the panel's cursor or rewrites .want. A run from fzf names
// fzf's last action ($FZF_ACTION): in a key's transform, the action before
// the key. Where to look when the client went somewhere on its own.
func (a *app) tracef(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	if ev := a.getenv("FZF_ACTION"); ev != "" {
		line += " [fzf after " + ev + "]"
	}
	a.logf("%s", line)
}
