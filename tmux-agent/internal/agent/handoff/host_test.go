package handoff

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/proc"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/events"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

func TestMain(m *testing.M) { tmuxtest.Main(m) }

const sessionA = "11111111-1111-4111-8111-111111111111"

// What holds a turn but background tasks, as the agent layer writes it.
const (
	heldRuns  = "1"
	heldHooks = "hook"
)

// The options in which the agent layer keeps the pane's agent and session.
const (
	optAgent   = "@agent"
	optSession = "@agent_session"
)

var errNoAgent = errors.New("no agent runs in the pane")

// paneHost is the agent layer on a private tmux server: the record of a
// pane is its options, and text goes into its shell.
type paneHost struct {
	tmux attention.Tmux
	env  *Env
}

// newEnv is an Env for pane on tm whose home and state are in dir.
func newEnv(tm attention.Tmux, pane, dir string, now func() time.Time) *Env {
	e := &Env{
		Tmux: tm, Pane: pane, Store: &store.Store{Dir: filepath.Join(dir, "state")},
		Core:    &attention.Core{Tmux: tm},
		Now:     now,
		Getenv:  func(k string) string { return map[string]string{"HOME": dir}[k] },
		Logf:    func(string, ...any) {},
		Debugf:  func(string, ...any) {},
		Emit:    func(events.Event) {},
		PrepEnv: func() []string { return nil },
	}
	e.Host = &paneHost{tmux: tm, env: e}
	return e
}

func (*paneHost) Lock(context.Context) func() { return func() {} }

func (h *paneHost) Live(ctx context.Context, pane string) (Live, error) {
	names := []string{optAgent, optSession, OptKeep, OptMove, OptMoved, OptArmed, OptRest, attention.OptWarm}
	parts := []string{"#{pane_pid}", "#{window_id}"}
	for _, n := range names {
		parts = append(parts, "#{"+n+"}")
	}
	out, err := h.tmux.Output(ctx, "display-message", "-p", "-t", pane, strings.Join(append(parts, OptsFormat), "\x1f"))
	if err != nil {
		return Live{}, err
	}
	f := strings.Split(out, "\x1f")
	pid, err := strconv.Atoi(f[0])
	if err != nil {
		return Live{}, err
	}
	return Live{
		PanePid: pid, WindowID: f[1], Agent: f[2], Session: f[3], Keep: f[4], Move: f[5], Moved: f[6],
		Armed: f[7] != "", Rest: f[8] != "", Warm: f[9], Opts: ParseHandoffOpts(f[len(parts):]),
	}, nil
}

func (h *paneHost) SetOpts(ctx context.Context, pane string, opts map[string]string) error {
	for name, v := range opts {
		args := []string{"set-option", "-p", "-t", pane, name, v}
		if v == "" {
			args = []string{"set-option", "-pu", "-t", pane, name}
		}
		if _, err := h.tmux.Run(ctx, args...); err != nil {
			return err
		}
	}
	return nil
}

func (*paneHost) Changed(context.Context) {}

func (*paneHost) Wake(string) bool { return false }

func (h *paneHost) TypeIn(ctx context.Context, pane string, in Input) (string, error) {
	screen, err := h.Screen(ctx, pane)
	if err != nil {
		return "", err
	}
	if n, ok := in.Agent.(spec.Namer); ok && !n.Ready(in.Pid, in.Live.Session, screen, h.env.Getenv) {
		return WhyReady, nil
	}
	if in.Before != nil {
		if err := in.Before(); err != nil {
			return "", err
		}
	}
	return "", h.SendText(ctx, in.Agent, pane, in.Text, in.First...)
}

func (h *paneHost) SendText(ctx context.Context, _ spec.Agent, pane, text string, first ...string) error {
	if len(first) > 0 {
		first = append(first, ";")
	}
	_, err := h.tmux.Run(ctx, append(first, "send-keys", "-t", pane, "-l", text, ";", "send-keys", "-t", pane, "Enter")...)
	return err
}

func (h *paneHost) Screen(ctx context.Context, pane string) (string, error) {
	return h.tmux.Output(ctx, "capture-pane", "-p", "-t", pane)
}

func (*paneHost) Typing(context.Context, string) (bool, error) { return false, nil }

func (h *paneHost) HoldsDraft(ctx context.Context, pane string, a spec.Agent) (bool, error) {
	dr, ok := a.(spec.DraftReader)
	if !ok {
		return false, nil
	}
	screen, err := h.Screen(ctx, pane)
	if err != nil {
		return false, err
	}
	draft, ok := dr.Draft(screen)
	return ok && draft, nil
}

func (h *paneHost) AgentPid(l Live) (int, error) {
	pid := proc.FirstAgentBelow(l.PanePid, h.env.Registry.ProcessNames(), proc.ProcessTree())
	if pid <= 0 {
		return 0, errNoAgent
	}
	return pid, nil
}

func (*paneHost) Remember(spec.Agent, string, func(*store.Session)) {}

func (*paneHost) FollowSchedules(spec.Agent, string, string) {}

// lookAt is a watcher's look at agent a, whose process is pid.
func lookAt(a spec.Agent, pid int) *Look {
	w := NewWatchState()
	return &Look{WatchState: &w, Agent: a, Process: pid}
}
