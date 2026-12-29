package agent

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/proc"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"

	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// optWindow is the pane option that holds the context window the pane's
// agent gave its status line command, as "SESSION TOKENS": it counts for
// that session only.
const optWindow = "@agent_window"

func (e *Env) getenv(key string) string {
	if e.Getenv != nil {
		return e.Getenv(key)
	}
	return os.Getenv(key)
}

// gauge keeps the pane's context share current at the events that move
// it while no watcher runs: a session start, a compaction and the main
// agent's turn end. The caller holds the lock.
// session is the pane's session after the event.
func (e *Env) gauge(ctx context.Context, a Agent, ev spec.Event, l live, session string) error {
	if ev.By != "" || (ev.Kind != spec.SessionStart && ev.Kind != spec.TurnEnd && ev.Kind != spec.Compacted) {
		return nil
	}
	l.session = session
	return e.setShare(ctx, a, or(ev.Transcript, l.transcript), or(ev.Cwd, l.cwd), "", l)
}

// optUsage is the pane option that holds, for each of the account's limits,
// the last reading the pane's agent told (Status.usage). An idle agent repeats its
// last reading at every run of its status line, also after another pane
// told a newer one, so a reading is news only when its pane did not tell it
// before. Once a limit's reset time is past, an idle Claude Code tells the
// other limit alone (2.1.333), so a limit not told keeps its last reading.
// It is the pane's, not a session's: after a /clear the agent can
// repeat it for the new session.
const optUsage = "@agent_usage"

// Status takes the input agent a gave its status line command: the context
// window of a session, which that session's share counts against, and a
// reading of the account's limits, which goes to the usage log.
func (e *Env) Status(ctx context.Context, a Agent, input []byte) error {
	sr, ok := a.(spec.StatusReader)
	if !ok || e.Pane == "" {
		return nil
	}
	s, ok := sr.ReadStatus(input)
	if !ok {
		return nil
	}
	news := func() (live, bool, error) {
		l, err := e.readLive(ctx)
		if isGone(err) {
			return l, false, nil // a pane that is gone holds nothing
		}
		return l, err == nil && l.news(a, s), err
	}
	// Most runs tell what the pane holds: those take no lock.
	if _, ok, err := news(); !ok {
		return err
	}
	if e.nested(e.Registry.ProcessNames()) {
		return nil // an agent inside the pane's agent tells nothing of the pane
	}
	defer e.lock(ctx)()
	l, ok, err := news()
	if !ok {
		return err
	}
	return errors.Join(e.keepUsage(ctx, a, s, l), e.keepWindow(ctx, a, s, l))
}

// news says whether a status of agent a tells what the pane does not hold
// yet. One of a pane that runs another agent, or is gone (tmux answers for
// it with empty fields), is none.
func (l live) news(a Agent, s spec.Status) bool {
	if l.agent != "" && l.agent != a.Name() || l.panePid == 0 {
		return false
	}
	return l.newWindow(s) || l.newUsage(s)
}

func (l live) newWindow(s spec.Status) bool { return s.Window > 0 && l.window != statusWindow(s) }

func (l live) newUsage(s spec.Status) bool {
	return (s.FiveHour != nil || s.SevenDay != nil) && l.usage != statusUsage(s, l.usage)
}

// statusWindow is the status's window as optWindow holds it.
func statusWindow(s spec.Status) string { return s.Session + " " + strconv.FormatInt(s.Window, 10) }

// statusUsage is the status's reading of the limits as optUsage, which holds held
// now, holds it.
func statusUsage(s spec.Status, held string) string {
	five, seven, _ := strings.Cut(held, " ")
	text := func(l *store.Limit, held string) string {
		if l == nil {
			return or(held, "-")
		}
		used := strconv.FormatFloat(l.Used, 'f', -1, 64)
		if l.Resets == nil {
			return used
		}
		return used + "@" + strconv.FormatInt(l.Resets.Unix(), 10)
	}
	return text(s.FiveHour, five) + " " + text(s.SevenDay, seven)
}

// fiveHour is the use of the 5-hour limit, in percent, in the pane's last
// reading; ok is false for none, and for one whose window is over by now.
func (l live) fiveHour(now time.Time) (used float64, ok bool) {
	five, _, _ := strings.Cut(l.usage, " ")
	text, resets, timed := strings.Cut(five, "@")
	used, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return 0, false // "-": not told
	}
	if timed {
		at, err := strconv.ParseInt(resets, 10, 64)
		if err != nil || !now.Before(time.Unix(at, 0)) {
			return 0, false
		}
	}
	return used, true
}

// keepUsage logs a reading that is news. The log comes first: a reading it
// did not take is news again. The caller holds the lock.
func (e *Env) keepUsage(ctx context.Context, a Agent, s spec.Status, l live) error {
	if !l.newUsage(s) || e.Store == nil {
		return nil
	}
	r := store.Reading{At: e.logTime(), Agent: a.Name(), Session: s.Session, FiveHour: s.FiveHour, SevenDay: s.SevenDay}
	if err := e.Store.AddReading(r); err != nil {
		return err
	}
	return e.paneOpts(ctx, map[string]string{optUsage: statusUsage(s, l.usage)})
}

// logTime is the time of a line of a log that the store keeps.
func (e *Env) logTime() time.Time { return e.now().UTC().Truncate(time.Millisecond) }

// keepWindow keeps a window that is news. The agent runs the command
// without waiting for its session-start hook, so a window of a session the
// pane does not hold yet is kept for its start. The caller holds the lock.
func (e *Env) keepWindow(ctx context.Context, a Agent, s spec.Status, l live) error {
	if !l.newWindow(s) {
		return nil
	}
	told := statusWindow(s)
	if err := e.paneOpts(ctx, map[string]string{optWindow: told}); err != nil {
		return err
	}
	e.debugf("window %s: %s -> %s", e.Pane, or(l.window, "none"), told)
	l.window = told
	if l.session != s.Session {
		return nil // its session's start sets the share
	}
	return e.setShare(ctx, a, l.transcript, l.cwd, s.Project, l)
}

// toldWindow is the window the pane's agent told for the pane's session, 0
// when it told none.
func (l live) toldWindow() int64 {
	session, tokens, _ := strings.Cut(l.window, " ")
	if session != l.session {
		return 0
	}
	window, _ := strconv.ParseInt(tokens, 10, 64)
	return window
}

// shareOf is used of limit in percent, at least 1.
func shareOf(used, limit int64) int { return int(max((used*100+limit/2)/limit, 1)) }

// setShare sets the pane's context share (attention.OptContext), the tokens
// behind it (attention.OptContextTokens) and its model (attention.OptModel)
// from its agent's transcript; l holds what the pane shows and the window
// its agent told. A transcript with no model call yet clears them. Only a
// change writes, and tells the panels. The caller holds the lock.
func (e *Env) setShare(ctx context.Context, a Agent, transcript, cwd, start string, l live) error {
	opts := map[string]string{}
	if g, ok := a.(spec.ContextGauge); ok {
		share, tokens := "", ""
		if used, limit, ok := spec.Context(g, transcript, cwd, start, l.toldWindow(), e.getenv); ok && limit > 0 {
			share = strconv.Itoa(shareOf(used, limit))
			tokens = strconv.FormatInt(used, 10)
		}
		if share != l.context {
			opts[attention.OptContext] = share
		}
		if tokens != l.contextTokens {
			opts[attention.OptContextTokens] = tokens
		}
	}
	if m, ok := a.(spec.ModelTeller); ok {
		if model := m.Model(transcript); model != l.model {
			opts[attention.OptModel] = model
		}
	}
	if len(opts) == 0 {
		return nil
	}
	if err := e.paneOpts(ctx, opts); err != nil {
		return err
	}
	if share, ok := opts[attention.OptContext]; ok {
		e.debugf("share %s: %s -> %s, %s", e.Pane, or(l.context, "none"), or(share, "none"), transcript)
	}
	e.changed(ctx)
	return nil
}

// FillModels sets the model (attention.OptModel) and the tokens in context
// (attention.OptContextTokens) of each agent pane that has none from its
// transcript, so an agent started before a release that keeps them shows
// its last turn's without waiting for the next. Only while an agent
// process runs below the pane: a run killed and kept for a resume has them
// cleared. A pane gone or changed meanwhile is left as it is.
func (e *Env) FillModels(ctx context.Context) error {
	format := strings.Join([]string{
		"#{pane_id}", "#{" + optAgent + "}", "#{" + optOneShot + "}",
		"#{" + attention.OptModel + "}", "#{" + optTranscript + "}", "#{pane_pid}",
		"#{" + attention.OptContextTokens + "}",
	}, "\x1f")
	out, err := e.Tmux.Output(ctx, "list-panes", "-a", "-F", format)
	if err != nil {
		return err
	}
	filled := false
	var tree proc.Tree
	names := e.Registry.ProcessNames()
	for line := range strings.SplitSeq(out, "\n") {
		f := strings.SplitN(line, "\x1f", 7)
		if len(f) < 7 || f[1] == "" || f[2] == "1" || f[3] != "" && f[6] != "" || f[4] == "" {
			continue
		}
		panePid, err := strconv.Atoi(f[5])
		if err != nil {
			continue
		}
		if tree == nil {
			if tree = proc.ProcessTree(); tree == nil {
				return nil // no process table to find the agents in
			}
		}
		if proc.FirstAgentBelow(panePid, names, tree) == 0 {
			continue
		}
		a, ok := e.Registry.Lookup(f[1])
		if !ok {
			continue
		}
		if e.fillPane(ctx, a, f[0], f[4]) {
			filled = true
		}
	}
	if filled {
		e.changed(ctx)
	}
	return nil
}

// fillPane writes the model and the tokens in context of pane that it has
// none of, under the lock, while it reads the same transcript.
func (e *Env) fillPane(ctx context.Context, a Agent, pane, transcript string) bool {
	defer e.lock(ctx)()
	l, err := e.liveOf(ctx, pane)
	if err != nil || l.transcript != transcript {
		return false
	}
	opts := map[string]string{}
	if m, ok := a.(spec.ModelTeller); ok && l.model == "" {
		if model := m.Model(transcript); model != "" {
			opts[attention.OptModel] = model
		}
	}
	if g, ok := a.(spec.ContextGauge); ok && l.contextTokens == "" {
		if used, limit, ok := spec.Context(g, transcript, l.cwd, "", l.toldWindow(), e.getenv); ok && limit > 0 {
			opts[attention.OptContextTokens] = strconv.FormatInt(used, 10)
		}
	}
	return len(opts) > 0 && e.optsOf(ctx, pane, opts) == nil
}
