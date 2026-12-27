package agent

import (
	"context"
	"testing"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/git"
)

type hookOnlyAgent struct{ Generic }

func (hookOnlyAgent) ReadHook([]byte) (Event, bool, error) { return Event{}, false, nil }

type hookEnvOnlyAgent struct{ Generic }

func (hookEnvOnlyAgent) ReadHookEnv(context.Context, []byte, func(string) string) (Event, bool, error) {
	return Event{}, false, nil
}

// A start waits for the session of an agent with hooks, whichever way the
// agent reads them; one without hooks is ready at its launch.
func TestRegisterHoldsStartForHooks(t *testing.T) {
	t.Parallel()
	s := tmuxtest.Start(t, tmuxtest.Options{})
	channel := NewStartChannel()
	for _, c := range []struct {
		name string
		a    Agent
		want string
	}{
		{"no hooks", Generic("fakeagent"), ""},
		{"HookReader", hookOnlyAgent{"fakeagent"}, channel},
		{"HookEnvReader", hookEnvOnlyAgent{"fakeagent"}, channel},
	} {
		t.Run(c.name, func(t *testing.T) {
			pane := s.MustTmux(t, "new-window", "-d", "-P", "-F", "#{pane_id}", "sleep 600")
			e := &Env{
				Tmux: s.Client, Registry: NewRegistry(), Pane: pane,
				Core: &attention.Core{Tmux: s.Client, Changed: func(context.Context) {}},
				Git:  func(context.Context, string) (git.Head, error) { return git.Head{}, git.ErrNotARepo },
				Getenv: func(k string) string {
					if k == StartEnv {
						return channel
					}
					return ""
				},
			}
			starting := func() string { return s.Display(t, pane, "#{"+OptStarting+"}") }
			e.register(c.a, nil, false)
			if got := starting(); got != c.want {
				t.Fatalf("after the launch the pane holds the start %q, want %q", got, c.want)
			}
			if err := e.Apply(context.Background(), c.a, Event{Kind: SessionStart, SessionID: "s-1"}); err != nil {
				t.Fatal(err)
			}
			if got := starting(); got != "" {
				t.Errorf("after the session's start the pane still holds the start %q", got)
			}
		})
	}
}
