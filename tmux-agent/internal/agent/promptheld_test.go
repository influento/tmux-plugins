package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/events"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// apiOnlyIdler is an Idler + DraftReader with no StatusFile whose IdleSince
// returns ok=false (matching Agy when ANTIGRAVITY_LS_ADDRESS is absent).
type apiOnlyIdler struct{}

func (apiOnlyIdler) Name() string                               { return "api-idler" }
func (apiOnlyIdler) Command() string                            { return "api-idler" }
func (apiOnlyIdler) ProcessNames() []string                     { return []string{"api-idler"} }
func (apiOnlyIdler) StatusFile(int, func(string) string) string { return "" }
func (apiOnlyIdler) IdleSince(context.Context, int, string, func(string) string) (time.Time, bool) {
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
	if _, err := e.holdPrompt(ctx, pane, a, Prompt{Text: "hello from peer", From: "coordinator"}, ""); err != nil {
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
	if _, err := e.holdPrompt(ctx, pane, a, Prompt{Text: "first prompt", From: "coordinator"}, ""); err != nil {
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
	if !e.idle(t.Context(), &watchState{a: a, process: os.Getpid()}, l) {
		t.Errorf("idle = false for Idler with no StatusFile, want true")
	}
}

// A schedule's held prompt goes into its own conversation alone: it waits
// while the pane is between two, and leaves a pane that went to another.
func TestHeldPromptOfSchedule(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, session string
		typed, given  bool
	}{
		{"its conversation", "sess-1", true, true},
		{"between two", "", false, true},
		{"another conversation", "sess-2", false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
			pane := s.MustTmux(t, "display-message", "-p", "#{pane_id}")
			a := apiOnlyIdler{}
			e := newPromptHeldTestEnv(t, s, pane, a)
			e.Store = &store.Store{Dir: t.TempDir()}
			ctx := context.Background()
			sc := store.Schedule{ID: "s-00000001", Text: "Check it", Agent: a.Name(), Session: "sess-1", Pane: pane, Given: 1}
			if err := e.Store.SaveSchedule(sc); err != nil {
				t.Fatal(err)
			}
			if err := e.optsOf(ctx, pane, map[string]string{optAgent: a.Name(), optSession: c.session, optState: string(attention.Done)}); err != nil {
				t.Fatal(err)
			}
			if _, err := e.holdPrompt(ctx, pane, a, SchedulePrompt(sc), ""); err != nil {
				t.Fatal(err)
			}
			l, err := e.readLive(ctx)
			if err != nil {
				t.Fatal(err)
			}
			typed, err := e.heldStep(ctx, &watchState{a: a, process: os.Getpid()}, l)
			if err != nil || typed != c.typed {
				t.Errorf("heldStep = (%v, %v), want typed %v", typed, err, c.typed)
			}
			if sc, ok, err := e.Store.LoadSchedule(sc.ID); err != nil || !ok || (sc.Given != 0) != c.given {
				t.Errorf("the schedule after the look: %+v, %v, %v; want given %v", sc, ok, err, c.given)
			}
		})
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
			if _, err := e.holdPrompt(ctx, pane, a, Prompt{Text: "hello from peer", From: "coordinator"}, ""); err != nil {
				t.Fatalf("holdPrompt: %v", err)
			}
			if err := e.Apply(ctx, a, spec.Event{Kind: spec.TurnEnd, SessionID: "sess-1", Awaits: 1}); err != nil {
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

func TestHeldPromptFileRemoved(t *testing.T) {
	t.Parallel()
	t.Run("non-wait typed", func(t *testing.T) {
		t.Parallel()
		s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
		pane := s.MustTmux(t, "display-message", "-p", "#{pane_id}")
		a := apiOnlyIdler{}
		e := newPromptHeldTestEnv(t, s, pane, a)
		ctx := context.Background()
		if err := e.optsOf(ctx, pane, map[string]string{optAgent: a.Name(), optSession: "sess-1", optState: string(attention.Done)}); err != nil {
			t.Fatalf("optsOf: %v", err)
		}
		if _, err := e.holdPrompt(ctx, pane, a, Prompt{Text: "hello", From: "peer-a"}, ""); err != nil {
			t.Fatalf("holdPrompt: %v", err)
		}
		path, err := e.heldPath(ctx, pane)
		if err != nil {
			t.Fatalf("heldPath: %v", err)
		}
		l, err := e.readLive(ctx)
		if err != nil {
			t.Fatalf("readLive: %v", err)
		}
		w := &watchState{a: a, process: os.Getpid()}
		if typed, err := e.heldStep(ctx, w, l); err != nil || !typed {
			t.Fatalf("heldStep = (%v, %v), want (true, nil)", typed, err)
		}
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("hold file %s still exists after typing non-wait prompt (err=%v)", path, err)
		}
	})
	t.Run("wait consumed", func(t *testing.T) {
		t.Parallel()
		s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
		pane := s.MustTmux(t, "display-message", "-p", "#{pane_id}")
		a := apiOnlyIdler{}
		e := newPromptHeldTestEnv(t, s, pane, a)
		ctx := context.Background()
		if err := e.optsOf(ctx, pane, map[string]string{optAgent: a.Name(), optSession: "sess-1", optState: string(attention.Done)}); err != nil {
			t.Fatalf("optsOf: %v", err)
		}
		id, err := e.holdPrompt(ctx, pane, a, Prompt{Text: "hello", From: "peer-a", Wait: "chan-w"}, "")
		if err != nil {
			t.Fatalf("holdPrompt: %v", err)
		}
		path, err := e.heldPath(ctx, pane)
		if err != nil {
			t.Fatalf("heldPath: %v", err)
		}
		l, err := e.readLive(ctx)
		if err != nil {
			t.Fatalf("readLive: %v", err)
		}
		w := &watchState{a: a, process: os.Getpid()}
		if typed, err := e.heldStep(ctx, w, l); err != nil || !typed {
			t.Fatalf("heldStep = (%v, %v), want (true, nil)", typed, err)
		}
		typedAt, waits, err := e.HeldPrompt(ctx, pane, id)
		if err != nil || waits || typedAt.IsZero() {
			t.Fatalf("HeldPrompt = (%v, %v, %v), want (non-zero, false, nil)", typedAt, waits, err)
		}
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("hold file %s still exists after HeldPrompt consumed typed record (err=%v)", path, err)
		}
	})
	t.Run("wait expired", func(t *testing.T) {
		t.Parallel()
		s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
		pane := s.MustTmux(t, "display-message", "-p", "#{pane_id}")
		a := apiOnlyIdler{}
		e := newPromptHeldTestEnv(t, s, pane, a)
		now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
		e.Now = func() time.Time { return now }
		ctx := context.Background()
		if err := e.optsOf(ctx, pane, map[string]string{optAgent: a.Name(), optSession: "sess-1", optState: string(attention.Done)}); err != nil {
			t.Fatalf("optsOf: %v", err)
		}
		if _, err := e.holdPrompt(ctx, pane, a, Prompt{Text: "hello", From: "peer-a", Wait: "chan-w"}, ""); err != nil {
			t.Fatalf("holdPrompt: %v", err)
		}
		path, err := e.heldPath(ctx, pane)
		if err != nil {
			t.Fatalf("heldPath: %v", err)
		}
		l, err := e.readLive(ctx)
		if err != nil {
			t.Fatalf("readLive: %v", err)
		}
		w := &watchState{a: a, process: os.Getpid()}
		if typed, err := e.heldStep(ctx, w, l); err != nil || !typed {
			t.Fatalf("heldStep = (%v, %v), want (true, nil)", typed, err)
		}
		if w.heldNext <= 0 {
			t.Fatalf("w.heldNext = %v after typing wait prompt, want > 0 to schedule prune", w.heldNext)
		}
		now = now.Add(typedKeep + time.Second)
		l, err = e.readLive(ctx)
		if err != nil {
			t.Fatalf("readLive: %v", err)
		}
		if _, err := e.heldStep(ctx, w, l); err != nil {
			t.Fatalf("heldStep prune: %v", err)
		}
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("hold file %s still exists after typedKeep elapsed (err=%v)", path, err)
		}
	})
}

// failingTmux fails the first command that has the argument at: before tmux
// runs it, or, with ran, after, as when only its reply is lost. onFail, if
// set, is called as it fails.
type failingTmux struct {
	attention.Tmux
	at     string
	ran    bool
	onFail func()
	failed bool
}

var errFailingTmux = errors.New("tmux failed")

func (f *failingTmux) Run(ctx context.Context, args ...string) (string, error) {
	if f.failed || !slices.Contains(args, f.at) {
		return f.Tmux.Run(ctx, args...)
	}
	f.failed = true
	if f.ran {
		if _, err := f.Tmux.Run(ctx, args...); err != nil {
			return "", err
		}
	}
	if f.onFail != nil {
		f.onFail()
	}
	return "", errFailingTmux
}

func TestHeldPromptTypingFails(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, wait, at string
		ran            bool // tmux did it, so the prompt is typed
		cancel         bool // the look's context ends with the failure
		fixedClock     bool // all happens in one instant, on a whole millisecond
	}{
		{name: "paste", at: "paste-buffer"},
		{name: "paste with a wait", at: "paste-buffer", wait: "chan-w"},
		{name: "claim", at: optPromptSent, wait: "chan-w"},
		{name: "reply lost after the paste", at: "paste-buffer", wait: "chan-w", ran: true},
		{name: "context ends after the paste", at: "paste-buffer", wait: "chan-w", ran: true, cancel: true},
		{name: "paste within the claim's millisecond", at: "paste-buffer", fixedClock: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
			pane := s.MustTmux(t, "display-message", "-p", "#{pane_id}")
			a := apiOnlyIdler{}
			e := newPromptHeldTestEnv(t, s, pane, a)
			e.Core.OwnerRuns = func(int, string) bool { return true } // no sweep of the flag: the pane runs a shell
			if c.fixedClock {
				now := time.Now().Truncate(time.Millisecond)
				e.Now = func() time.Time { return now }
				e.Core.Now = e.Now
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if err := e.optsOf(ctx, pane, map[string]string{optAgent: a.Name(), optSession: "sess-1", optState: string(attention.Done)}); err != nil {
				t.Fatalf("optsOf: %v", err)
			}
			id, err := e.holdPrompt(ctx, pane, a, Prompt{Text: "hello", From: "peer-a", Wait: c.wait}, "")
			if err != nil {
				t.Fatalf("holdPrompt: %v", err)
			}
			w := &watchState{a: a, process: os.Getpid()}
			step := func() (bool, error) {
				l, err := e.readLive(ctx)
				if err != nil {
					t.Fatalf("readLive: %v", err)
				}
				return e.heldStep(ctx, w, l)
			}
			state := func() string {
				return s.Display(t, pane, "#{@attention}|#{"+optPromptSent+"}|#{"+attention.OptWait+"}|#{"+OptPromptHeld+"}")
			}
			claimed := "working|" + spec.PromptKey("hello") + "|" + c.wait + "|"

			failing := &failingTmux{Tmux: s.Client, at: c.at, ran: c.ran}
			if c.cancel {
				failing.onFail = cancel
			}
			e.Tmux = failing
			typed, err := step()
			if c.ran {
				if err != nil || !typed {
					t.Errorf("heldStep = (%v, %v), want (true, nil)", typed, err)
				}
				if got := state(); got != claimed {
					t.Errorf("pane = %q, want %q", got, claimed)
				}
				waitCtx, cancelWait := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancelWait()
				if err := s.Client.WaitFor(waitCtx, c.wait); err != nil {
					t.Errorf("the send that waits got no signal: %v", err)
				}
				return
			}
			if !errors.Is(err, errFailingTmux) || typed {
				t.Errorf("heldStep = (%v, %v), want (false, %v)", typed, err, errFailingTmux)
			}
			if got, want := state(), "|||1"; got != want {
				t.Errorf("pane after the failure = %q, want %q", got, want)
			}
			if at, waits, err := e.HeldPrompt(ctx, pane, id); err != nil || !waits {
				t.Errorf("HeldPrompt = (%v, %v, %v), want it to wait", at, waits, err)
			}
			if w.heldNext <= 0 {
				t.Errorf("heldNext = %v, want another look", w.heldNext)
			}

			if typed, err := step(); err != nil || !typed {
				t.Errorf("next heldStep = (%v, %v), want (true, nil)", typed, err)
			}
			if got := state(); got != claimed {
				t.Errorf("pane after the next look = %q, want %q", got, claimed)
			}
		})
	}
}

func TestSweepPrunesHeldFiles(t *testing.T) {
	t.Parallel()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	livePane := s.MustTmux(t, "display-message", "-p", "#{pane_id}")
	expiredPane := s.MustTmux(t, "new-window", "-d", "-P", "-F", "#{pane_id}")
	a := apiOnlyIdler{}
	e := newPromptHeldTestEnv(t, s, livePane, a)
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	e.Now = func() time.Time { return now }
	var emitted []events.Event
	e.Emit = func(ev events.Event) { emitted = append(emitted, ev) }
	ctx := context.Background()

	dir := store.RuntimeDir(e.getenv)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	server := s.Display(t, livePane, "#{pid}")
	writeJSON := func(name string, ps []heldPrompt) string {
		t.Helper()
		b, err := json.Marshal(ps)
		if err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	gonePath := writeJSON("prompts-"+server+"-99999.json", []heldPrompt{{ID: "id-gone", At: now.UnixMilli(), From: "peer-a", Text: "hi"}})
	deadServerPath := writeJSON("prompts-999999999-1.json", []heldPrompt{{ID: "id-dead", At: now.UnixMilli(), From: "peer-a", Text: "hi"}})
	expiredPath := writeJSON("prompts-"+server+"-"+strings.TrimPrefix(expiredPane, "%")+".json", []heldPrompt{
		{ID: "id-old", At: now.Add(-2 * typedKeep).UnixMilli(), From: "peer-a", Text: "old", Typed: now.Add(-2 * typedKeep).UnixMilli()},
	})
	livePath := writeJSON("prompts-"+server+"-"+strings.TrimPrefix(livePane, "%")+".json", []heldPrompt{
		{ID: "id-live", At: now.UnixMilli(), From: "peer-a", Text: "wait"},
	})

	if err := e.SweepAgents(ctx); err != nil {
		t.Fatalf("SweepAgents: %v", err)
	}
	for name, p := range map[string]string{
		"closed pane":   gonePath,
		"dead server":   deadServerPath,
		"expired typed": expiredPath,
	} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s hold file %s still exists after SweepAgents (err=%v)", name, p, err)
		}
	}
	if _, err := os.Stat(livePath); err != nil {
		t.Errorf("live waiting hold file %s was removed: %v", livePath, err)
	}
	foundDropped := false
	for _, ev := range emitted {
		if ev.Kind == events.SendDropped && ev.Pane == "%99999" {
			foundDropped = true
		}
	}
	if !foundDropped {
		t.Errorf("emitted = %+v, want send.dropped for %%99999", emitted)
	}
}

// The flag of a held prompt keeps the needs-you notice it replaces, with
// the notice's owner, but not over one that waits already. One tmux call
// reads both, beside the core's own reads of the flag.
func TestFlagHeldKeepsTheNoticeItReplaces(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, waits, waitsOwner string
		want                    string
	}{
		{"none waits", "", "", "1 asks: Merge?|owner-a"},
		{"one waits", "orphaned: proj-b ended", "owner-b", "orphaned: proj-b ended|owner-b"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
			pane := s.Display(t, "proj-a:0.0", "#{pane_id}")
			a := apiOnlyIdler{}
			e := newPromptHeldTestEnv(t, s, pane, a)
			ctx := context.Background()
			if err := e.optsOf(ctx, pane, map[string]string{
				"@attention": string(attention.NeedsYou), "@attention_reason": "1 asks: Merge?", "@attention_owner": "owner-a",
				attention.OptAfterTurn: c.waits, attention.OptAfterTurnOwner: c.waitsOwner,
			}); err != nil {
				t.Fatal(err)
			}
			calls := callsNaming(t, s, "display-message", "#{"+attention.OptAfterTurn+"}", "#{@attention_owner}")
			if err := e.flagHeld(ctx, pane, a, "proj-c", heldByDraft); err != nil {
				t.Fatal(err)
			}
			own := slices.DeleteFunc(calls(), func(l string) bool { return strings.Contains(l, "#{@attention}") })
			if len(own) != 1 {
				t.Errorf("%d tmux calls read the notice that waits and the owner, want 1:\n%s", len(own), strings.Join(own, "\n"))
			}
			if got := s.Display(t, pane, "#{"+attention.OptAfterTurn+"}|#{"+attention.OptAfterTurnOwner+"}"); got != c.want {
				t.Errorf("the notice that waits is %q, want %q", got, c.want)
			}
		})
	}
}

// A hold file that cannot be read is not taken for an empty one: a damaged
// one is kept aside and logged, and one whose read fails stays as it is.
func TestHoldFileUnreadable(t *testing.T) {
	t.Parallel()
	const damaged = `[{"id":"id-old","text":"do not lose`
	setup := func(t *testing.T) (e *Env, s *tmuxtest.Server, pane, path string, logged *strings.Builder) {
		t.Helper()
		s = tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
		pane = s.MustTmux(t, "display-message", "-p", "#{pane_id}")
		e = newPromptHeldTestEnv(t, s, pane, apiOnlyIdler{})
		logged = &strings.Builder{}
		e.Log = func(format string, args ...any) { fmt.Fprintf(logged, format+"\n", args...) }
		path, err := e.heldPath(context.Background(), pane)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		return e, s, pane, path, logged
	}
	keptAside := func(t *testing.T, path, logged string) {
		t.Helper()
		if b, err := os.ReadFile(path + ".damaged"); err != nil || string(b) != damaged {
			t.Errorf("file kept aside = %q, %v; want %q", b, err, damaged)
		}
		if !strings.Contains(logged, path+".damaged") {
			t.Errorf("log = %q, want it to name the file kept aside", logged)
		}
	}

	t.Run("damaged, a prompt is held", func(t *testing.T) {
		t.Parallel()
		e, _, pane, path, logged := setup(t)
		if err := os.WriteFile(path, []byte(damaged), 0o600); err != nil {
			t.Fatal(err)
		}
		ctx := context.Background()
		id, err := e.holdPrompt(ctx, pane, apiOnlyIdler{}, Prompt{Text: "new", From: "peer-a"}, "")
		if err != nil {
			t.Fatalf("holdPrompt: %v", err)
		}
		if _, waits, err := e.HeldPrompt(ctx, pane, id); err != nil || !waits {
			t.Errorf("HeldPrompt = %v, %v; want the new prompt to wait", waits, err)
		}
		keptAside(t, path, logged.String())
	})

	t.Run("damaged, the watcher looks", func(t *testing.T) {
		t.Parallel()
		e, s, pane, path, logged := setup(t)
		if err := os.WriteFile(path, []byte(damaged), 0o600); err != nil {
			t.Fatal(err)
		}
		w := &watchState{a: apiOnlyIdler{}, process: os.Getpid()}
		if typed, err := e.heldStep(context.Background(), w, live{promptsHeld: 1}); err != nil || typed {
			t.Errorf("heldStep = %v, %v; want nothing typed and no error", typed, err)
		}
		if got := s.Display(t, pane, "#{"+OptPromptHeld+"}"); got != "" {
			t.Errorf("%s = %q, want empty", OptPromptHeld, got)
		}
		keptAside(t, path, logged.String())
	})

	t.Run("damaged, the sweep looks", func(t *testing.T) {
		t.Parallel()
		e, _, _, path, logged := setup(t)
		if err := os.WriteFile(path, []byte(damaged), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := e.SweepAgents(context.Background()); err != nil {
			t.Fatalf("SweepAgents: %v", err)
		}
		keptAside(t, path, logged.String())
	})

	t.Run("the read fails", func(t *testing.T) {
		t.Parallel()
		e, _, pane, path, _ := setup(t)
		// A folder in the file's place: its read fails, also for root.
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
		ctx := context.Background()
		if _, err := e.holdPrompt(ctx, pane, apiOnlyIdler{}, Prompt{Text: "new", From: "peer-a"}, ""); err == nil {
			t.Error("holdPrompt = nil, want the read's error")
		}
		if _, _, err := e.HeldPrompt(ctx, pane, "id-old"); err == nil {
			t.Error("HeldPrompt = nil, want the read's error")
		}
		w := &watchState{a: apiOnlyIdler{}, process: os.Getpid()}
		if _, err := e.heldStep(ctx, w, live{promptsHeld: 1}); err == nil || w.heldNext <= 0 {
			t.Errorf("heldStep = %v, looks again in %v; want the read's error and another look", err, w.heldNext)
		}
		if _, err := os.Stat(path); err != nil {
			t.Errorf("the unreadable file is gone: %v", err)
		}
	})
}

func TestPruneHeldPrompts(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	hold := time.Hour
	var emitted []events.Event
	e := &Env{
		Pane: "%1",
		Emit: func(ev events.Event) { emitted = append(emitted, ev) },
	}
	all := []heldPrompt{
		{ID: "expired-typed", At: now.Add(-2 * time.Hour).UnixMilli(), Typed: now.Add(-2 * typedKeep).UnixMilli(), From: "peer-a"},
		{ID: "fresh-typed", At: now.Add(-2 * time.Hour).UnixMilli(), Typed: now.Add(-time.Second).UnixMilli(), From: "peer-b"},
		{ID: "expired-wait", At: now.Add(-hold).UnixMilli(), From: "peer-c", Text: "too old"},
		{ID: "fresh-wait", At: now.Add(-time.Minute).UnixMilli(), From: "peer-d", Text: "still good"},
	}

	ps, between := e.pruneHeldPrompts(context.Background(), live{windowName: "proj-a"}, all, now, hold)
	if between {
		t.Errorf("between = true, want false")
	}
	var gotIDs []string
	for _, p := range ps {
		gotIDs = append(gotIDs, p.ID)
	}
	if want := []string{"fresh-typed", "fresh-wait"}; !slices.Equal(gotIDs, want) {
		t.Errorf("kept IDs = %v, want %v", gotIDs, want)
	}
	if len(emitted) != 1 || emitted[0].Kind != events.SendDropped || emitted[0].From != "peer-c" {
		t.Errorf("emitted = %+v, want one SendDropped from peer-c", emitted)
	}
}

func TestMarkPromptTypedDoesNotMutateInput(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)

	t.Run("wait prompt keeps typed timestamp", func(t *testing.T) {
		t.Parallel()
		orig := []heldPrompt{{ID: "p1", Wait: "chan-1"}, {ID: "p2"}}
		got := markPromptTyped(orig, orig[0], now)
		if orig[0].Typed != 0 {
			t.Errorf("orig[0].Typed = %d, want 0 (input mutated)", orig[0].Typed)
		}
		if len(got) != 2 || got[0].Typed != now.UnixMilli() || got[1].Typed != 0 {
			t.Errorf("got = %+v, want p1 typed at %d and p2 untyped", got, now.UnixMilli())
		}
	})

	t.Run("plain prompt removed", func(t *testing.T) {
		t.Parallel()
		orig := []heldPrompt{{ID: "p1"}, {ID: "p2"}}
		got := markPromptTyped(orig, orig[0], now)
		if len(orig) != 2 || orig[0].ID != "p1" {
			t.Errorf("orig = %+v, want unchanged", orig)
		}
		if len(got) != 1 || got[0].ID != "p2" {
			t.Errorf("got = %+v, want only p2", got)
		}
	})
}

func TestTypeHeldPromptWriteFailDoesNotUnclaim(t *testing.T) {
	t.Parallel()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	pane := s.MustTmux(t, "display-message", "-p", "#{pane_id}")
	a := apiOnlyIdler{}
	e := newPromptHeldTestEnv(t, s, pane, a)
	ctx := context.Background()
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)

	if err := e.optsOf(ctx, pane, map[string]string{
		optAgent:          a.Name(),
		optSession:        "sess-1",
		"@attention":      string(attention.Done),
		attention.OptWait: "existing-wait",
	}); err != nil {
		t.Fatalf("optsOf: %v", err)
	}
	id, err := e.holdPrompt(ctx, pane, a, Prompt{Text: "hello", From: "peer-a", Wait: "chan-w"}, "")
	if err != nil {
		t.Fatalf("holdPrompt: %v", err)
	}
	path, err := e.heldPath(ctx, pane)
	if err != nil {
		t.Fatalf("heldPath: %v", err)
	}
	ps, err := readHeldPrompts(path)
	if err != nil {
		t.Fatalf("readHeldPrompts: %v", err)
	}
	l, err := e.readLive(ctx)
	if err != nil {
		t.Fatalf("readLive: %v", err)
	}

	// Fail writeHeld's option update before claimPrompt ever runs.
	e.Tmux = &failingTmux{Tmux: s.Client, at: OptPromptHeld}
	w := &watchState{a: a, process: os.Getpid()}
	q := heldQueue{
		path:    path,
		ps:      ps,
		first:   ps[0],
		last:    true,
		now:     now,
		expires: time.Hour,
	}
	typed, err := e.typeHeldPrompt(ctx, w, l, q)
	if typed || !errors.Is(err, errFailingTmux) {
		t.Fatalf("typeHeldPrompt = (%v, %v), want (false, %v)", typed, err, errFailingTmux)
	}
	if !w.heldTyped || w.heldNext <= 0 {
		t.Errorf("watchState = (heldTyped=%v, heldNext=%v), want retry scheduled", w.heldTyped, w.heldNext)
	}
	if got := s.Display(t, pane, "#{@attention}|#{"+attention.OptWait+"}|#{"+OptPromptHeld+"}"); got != "done|existing-wait|1" {
		t.Errorf("pane state = %q, want done|existing-wait|1 (unclaimed state preserved)", got)
	}
	if _, waits, err := e.HeldPrompt(ctx, pane, id); err != nil || !waits {
		t.Errorf("HeldPrompt = (%v, %v), want prompt still waiting", waits, err)
	}
}
