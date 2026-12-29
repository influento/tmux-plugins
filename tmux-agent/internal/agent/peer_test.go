package agent

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"

	"github.com/influento/tmux-plugins/internal/lockfile"
	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
)

// peerAgent is an agent with a channel of its own, whose hook is ev.
type peerAgent struct {
	Generic
	ev        spec.Event
	addresses func(session string) []string
}

// ProcessNames: agentWindow's process is a sleep, fakeagent in argv[0] alone.
func (*peerAgent) ProcessNames() []string { return []string{"sleep"} }

func (a *peerAgent) ReadHook(context.Context, []byte, func(string) string) (spec.Event, bool, error) {
	return a.ev, true, nil
}

func (a *peerAgent) PeerAddresses(_ int, session string, _ func(string) string) []string {
	return a.addresses(session)
}

func (*peerAgent) RefuseReply(_ spec.Event, why string) ([]byte, error) { return []byte(why), nil }

// The hook of a message to an agent in another pane looks for that agent
// before it takes the lock, and refuses the message.
func TestPeerReadWithoutLock(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	other := agentWindow(t, s)
	s.MustTmux(t, "rename-window", "-t", other, "proj-b")
	lock := filepath.Join(s.RuntimeDir, "lock")
	reads := 0
	a := &peerAgent{
		Generic: "fakeagent",
		ev:      spec.Event{Kind: spec.Working, SessionID: sessionA, Tool: "SendMessage", PeerTo: "peer-b"},
		addresses: func(session string) []string {
			reads++
			// Not TryLock: see unlockedGitEnv.
			ctx, cancel := context.WithTimeout(ctx, time.Second)
			defer cancel()
			unlock, err := lockfile.Lock(ctx, lock)
			if err != nil {
				t.Errorf("the addresses were read under the lock: %v", err)
			} else {
				unlock()
			}
			if session == sessionB {
				return []string{"peer-b"}
			}
			return nil
		},
	}
	var reply string
	e := &Env{
		Tmux: s.Client, Core: &attention.Core{Tmux: s.Client}, Registry: NewRegistry(a),
		Pane:     s.Display(t, "proj-a:0.0", "#{pane_id}"),
		LockPath: lock,
		Nested:   func([]string, int) bool { return false },
		Getenv:   func(string) string { return "" },
		Reply:    func(b []byte) { reply = string(b) },
	}
	s.MustTmux(t, "set-option", "-p", "-t", other, optAgent, a.Name())
	s.MustTmux(t, "set-option", "-p", "-t", other, optSession, sessionB)

	if err := e.Hook(ctx, a, nil); err != nil {
		t.Fatal(err)
	}
	if reads != 1 {
		t.Errorf("the addresses were read %d times, want 1", reads)
	}
	if want := "use tmux-agent send proj-b"; !strings.Contains(reply, want) {
		t.Errorf("reply = %q, want %q", reply, want)
	}
}
