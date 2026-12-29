package agent

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
)

// ownerEnv is an Env whose processes hold one running launcher, and a pane
// it runs in. Its tests run alone: fakeProcs swaps the process table.
func ownerEnv(t *testing.T) (e *Env, s *tmuxtest.Server, pane string) {
	t.Helper()
	s = tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	fakeProcs(t, map[int][]string{200: {"1", "S", "tmux-agent", "fakeagent", "run", "fakeagent"}})
	pane = s.MustTmux(t, "new-window", "-d", "-P", "-F", "#{pane_id}")
	s.MustTmux(t, "set-option", "-p", "-t", pane, optRun, "200")
	return &Env{
		Tmux:     s.Client,
		Core:     &attention.Core{Tmux: s.Client},
		Registry: NewRegistry(fileAgent{}),
		LockPath: filepath.Join(s.RuntimeDir, "lock"),
	}, s, pane
}

func TestAdoptSelfRefused(t *testing.T) {
	e, s, pane := ownerEnv(t)
	if err := e.Adopt(t.Context(), pane, pane); !errors.Is(err, ErrOwnCycle) {
		t.Errorf("adopt of itself = %v, want %v", err, ErrOwnCycle)
	}
	if got := s.Display(t, pane, "#{"+attention.OptOwner+"}"); got != "" {
		t.Errorf("owner %q, want none", got)
	}
}

// An orphan flag that tmux did not take leaves the pane owned, so the next
// sweep flags it.
func TestOrphanFlagRetried(t *testing.T) {
	e, s, pane := ownerEnv(t)
	s.MustTmux(t, "set-option", "-p", "-t", pane, attention.OptOwner, "%999", ";",
		"set-option", "-p", "-t", pane, attention.OptOwnerName, "own-a")
	const reason = "orphaned: own-a ended"
	var refuse atomic.Bool
	refuse.Store(true)
	s.Relay(t, func(c tmuxtest.Sent) bool { return !refuse.Load() || !slices.Contains(c.Args, reason) })

	if err := e.SweepOwners(t.Context()); err == nil {
		t.Fatal("the sweep whose flag tmux did not take gave no error")
	}
	refuse.Store(false)
	if err := e.SweepOwners(t.Context()); err != nil {
		t.Fatal(err)
	}
	format := strings.Join([]string{"#{@attention}", "#{@attention_reason}", "#{" + attention.OptOwner + "}", "#{" + attention.OptOwnerName + "}"}, "|")
	if got, want := s.Display(t, pane, format), "needs-you|"+reason+"||"; got != want {
		t.Errorf("state|reason|owner|owner's name = %q, want %q", got, want)
	}
}

// Adopt takes back the orphan flag that waits for the turn's end, and no
// other notice that waits there.
func TestAdoptKeepsOtherNotices(t *testing.T) {
	for _, c := range []struct{ name, waits, want string }{
		{"orphan flag", "orphaned: own-a ended", "|"},
		{"asks", "1 ask: Merge?", "1 ask: Merge?|fakeagent"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, s, owner := ownerEnv(t)
			pane := s.MustTmux(t, "new-window", "-d", "-P", "-F", "#{pane_id}")
			if err := e.optsOf(t.Context(), pane, map[string]string{
				optRun: "200", "@attention": string(attention.Working),
				attention.OptAfterTurn: c.waits, attention.OptAfterTurnOwner: "fakeagent",
			}); err != nil {
				t.Fatal(err)
			}
			if err := e.Adopt(t.Context(), owner, pane); err != nil {
				t.Fatal(err)
			}
			if got := s.Display(t, pane, "#{"+attention.OptOwner+"}"); got != owner {
				t.Errorf("owner %q, want %q", got, owner)
			}
			if got := s.Display(t, pane, "#{"+attention.OptAfterTurn+"}|#{"+attention.OptAfterTurnOwner+"}"); got != c.want {
				t.Errorf("the notice that waits is %q, want %q", got, c.want)
			}
		})
	}
}

// An owner that ends while its agent's asks wait for the turn's end leaves
// them there; the turn end that drops them sets the orphan flag.
func TestOrphanWaitsBehindAsks(t *testing.T) {
	e, s, pane := ownerEnv(t)
	e.Pane = pane
	if err := e.optsOf(t.Context(), pane, map[string]string{
		"@attention":       string(attention.Working),
		attention.OptOwner: "%999", attention.OptOwnerName: "own-a",
		attention.OptAfterTurn: "1 ask: Merge?", attention.OptAfterTurnOwner: "fakeagent",
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.SweepOwners(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got, want := s.Display(t, pane, "#{@attention}|#{"+attention.OptAfterTurn+"}"), "working|1 ask: Merge?"; got != want {
		t.Errorf("after the owner's end, state|notice = %q, want %q", got, want)
	}
	if err := e.markTurnEnd(t.Context(), fileAgent{}, spec.Event{}, live{}, "", nil); err != nil {
		t.Fatal(err)
	}
	format := "#{@attention}|#{@attention_reason}|#{" + attention.OptOwner + "}|#{" + attention.OptAfterTurn + "}"
	if got, want := s.Display(t, pane, format), "needs-you|orphaned: own-a ended||"; got != want {
		t.Errorf("after the turn's end, state|reason|owner|notice = %q, want %q", got, want)
	}
}
