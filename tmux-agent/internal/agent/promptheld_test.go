package agent

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
)

// apiOnlyIdler is an Idler + DraftReader with no StatusFile whose IdleSince
// returns ok=false (matching Agy when ANTIGRAVITY_LS_ADDRESS is absent).
type apiOnlyIdler struct{}

func (apiOnlyIdler) Name() string                               { return "api-idler" }
func (apiOnlyIdler) Command() string                            { return "api-idler" }
func (apiOnlyIdler) ProcessNames() []string                     { return []string{"api-idler"} }
func (apiOnlyIdler) StatusFile(int, func(string) string) string { return "" }
func (apiOnlyIdler) IdleSince(int, string, func(string) string) (time.Time, bool) {
	return time.Time{}, false
}
func (apiOnlyIdler) Draft(string) (draft, ok bool) { return false, true }

func newPromptHeldTestEnv(t *testing.T, s *tmuxtest.Server, pane string, a Agent) *Env {
	t.Helper()
	server := s.Display(t, pane, "#{pid}")
	getenv := func(k string) string {
		return map[string]string{
			"TMUX":            s.Socket + "," + server + ",0",
			"XDG_RUNTIME_DIR": s.RuntimeDir,
		}[k]
	}
	return &Env{
		Tmux:     s.Client,
		Core:     &attention.Core{Tmux: s.Client},
		Registry: NewRegistry(a),
		Pane:     pane,
		LockPath: filepath.Join(s.RuntimeDir, "lock"),
		Getenv:   getenv,
	}
}

func TestHeldPromptDrainsWithoutStatusFile(t *testing.T) {
	t.Parallel()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	pane := s.MustTmux(t, "display-message", "-p", "#{pane_id}")
	a := apiOnlyIdler{}
	e := newPromptHeldTestEnv(t, s, pane, a)
	ctx := context.Background()

	// Set pane idle with a held prompt.
	if err := e.optsOf(ctx, pane, map[string]string{
		optAgent:   a.Name(),
		optSession: "sess-1",
		optState:   string(attention.Done),
	}); err != nil {
		t.Fatalf("optsOf: %v", err)
	}
	if _, err := e.holdPrompt(ctx, pane, a, "hello from peer", "coordinator", "", ""); err != nil {
		t.Fatalf("holdPrompt: %v", err)
	}

	l, err := e.readLive(ctx)
	if err != nil {
		t.Fatalf("readLive: %v", err)
	}
	w := &watchState{a: a, process: os.Getpid()}
	typed, err := e.heldStep(ctx, w, l)
	if err != nil {
		t.Fatalf("heldStep: %v", err)
	}
	if !typed {
		t.Fatalf("heldStep typed = false (heldNext=%v); want true when idle at empty box with no StatusFile", w.heldNext)
	}
	if got := s.Display(t, pane, "#{"+OptPromptHeld+"}"); got != "" {
		t.Errorf("%s = %q after drain, want empty", OptPromptHeld, got)
	}
}

func TestPromptQueuedDoesNotFlagDraft(t *testing.T) {
	t.Parallel()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	pane := s.MustTmux(t, "display-message", "-p", "#{pane_id}")
	a := apiOnlyIdler{}
	e := newPromptHeldTestEnv(t, s, pane, a)
	ctx := context.Background()

	// Idle pane with empty box, one prompt already held (e.g. queued while busy).
	if err := e.optsOf(ctx, pane, map[string]string{
		optAgent:   a.Name(),
		optSession: "sess-1",
		optState:   string(attention.Done),
	}); err != nil {
		t.Fatalf("optsOf: %v", err)
	}
	if _, err := e.holdPrompt(ctx, pane, a, "first prompt", "coordinator", "", ""); err != nil {
		t.Fatalf("holdPrompt: %v", err)
	}

	l, err := e.readLive(ctx)
	if err != nil {
		t.Fatalf("readLive: %v", err)
	}
	// A second prompt arriving while another is already queued must not be
	// mistaken for a user draft in the input box.
	if by, err := e.holdsPrompt(ctx, pane, a); err != nil {
		t.Fatalf("holdsPrompt: %v", err)
	} else if by != "" {
		t.Fatalf("holdsPrompt = %q on empty box with queued prompt; want none (queueing is separate from user draft)", by)
	}
	if !e.idle(&watchState{a: a, process: os.Getpid()}, l) {
		t.Errorf("idle = false for Idler with no StatusFile, want true")
	}
}

// A prompt held while the agent worked is typed once the turn ends held
// only by background tasks: the agent idles at its input box meanwhile.
// Not while a send --wait waits on that turn: the tasks' wake answers it.
func TestHeldPromptTypedWhileTasksHeld(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, wait string
		typed      bool
	}{
		{"no wait", "", true},
		{"a send waits", "chan-a", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
			// The core flags only a pane its agent runs in.
			pane := s.MustTmux(t, "new-window", "-d", "-P", "-F", "#{pane_id}", "exec bash -c 'exec -a api-idler sleep 600'")
			tmuxtest.WaitFor(t, 5*time.Second, "the pane to run api-idler", func() bool {
				return s.Display(t, pane, "#{pane_current_command}") == "api-idler"
			})
			a := apiOnlyIdler{}
			e := newPromptHeldTestEnv(t, s, pane, a)
			ctx := context.Background()
			if err := e.optsOf(ctx, pane, map[string]string{optAgent: a.Name(), optSession: "sess-1", attention.OptWait: c.wait}); err != nil {
				t.Fatalf("optsOf: %v", err)
			}
			if err := e.markWorking(ctx, a, "sess-1"); err != nil {
				t.Fatalf("markWorking: %v", err)
			}
			if _, err := e.holdPrompt(ctx, pane, a, "hello from peer", "coordinator", "", ""); err != nil {
				t.Fatalf("holdPrompt: %v", err)
			}
			if err := e.Apply(ctx, a, Event{Kind: TurnEnd, SessionID: "sess-1", Awaits: 1}); err != nil {
				t.Fatalf("Apply: %v", err)
			}
			l, err := e.readLive(ctx)
			if err != nil {
				t.Fatalf("readLive: %v", err)
			}
			if l.heldBy != heldTasks {
				t.Fatalf("held = %q, want %q", l.heldBy, heldTasks)
			}
			w := &watchState{a: a, process: os.Getpid()}
			typed, err := e.heldStep(ctx, w, l)
			if err != nil {
				t.Fatalf("heldStep: %v", err)
			}
			if typed != c.typed {
				t.Errorf("heldStep typed = %v (heldNext=%v), want %v", typed, w.heldNext, c.typed)
			}
			want := "done" // the turn's own end, while a send waits on the wake
			if c.typed {
				want = "working"
			}
			if got := s.Display(t, pane, "#{@attention}"); got != want {
				t.Errorf("flag %q, want %s", got, want)
			}
		})
	}
}
