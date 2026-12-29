package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/handoff"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/proc"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
)

// Apply reads the pane and applies ev to it, as a hook does once it read
// the pane.
func (e *Env) Apply(ctx context.Context, a Agent, ev spec.Event) error {
	l, err := e.readLive(ctx)
	return e.apply(ctx, a, ev, hookRead{live: l, liveErr: err})
}

// A decision pending on one tool stays when another tool, run beside it,
// finishes; it goes when its own tool finishes, or when any tool or turn
// starts, since the agent then went on.
func TestWorkingKeepsAPendingDecision(t *testing.T) {
	for _, c := range []struct {
		name string
		ev   spec.Event
		want attention.State
	}{
		{"another tool finished", spec.Event{Kind: spec.Working, Tool: "k2", ToolEnd: true}, attention.NeedsYou},
		{"its own tool finished", spec.Event{Kind: spec.Working, Tool: "k1", ToolEnd: true}, attention.Working},
		{"a tool started", spec.Event{Kind: spec.Working, Tool: "k2"}, attention.Working},
		{"a turn started", spec.Event{Kind: spec.Working}, attention.Working},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// The flag lives with its owner, the pane's command.
			s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a", Command: "exec bash -c 'exec -a fakeagent sleep 600'"})
			pane := s.Display(t, "proj-a:0.0", "#{pane_id}")
			core := &attention.Core{Tmux: s.Client}
			tmuxtest.WaitFor(t, 5*time.Second, "the pane to run fakeagent", func() bool {
				return s.Display(t, pane, "#{pane_current_command}") == "fakeagent"
			})
			e := &Env{
				Tmux: s.Client, Core: core, Registry: NewRegistry(), Pane: pane,
				Nested: func([]string, int) bool { return false },
			}
			ctx := context.Background()
			a := Generic("fakeagent")
			if err := e.Apply(ctx, a, spec.Event{Kind: spec.NeedsInput, Tool: "k1", Reason: "Bash(make)"}); err != nil {
				t.Fatal(err)
			}
			if err := e.Apply(ctx, a, c.ev); err != nil {
				t.Fatal(err)
			}
			got, _, err := core.FlagOf(ctx, pane)
			if err != nil {
				t.Fatal(err)
			}
			if got != c.want {
				t.Errorf("flag = %s, want %s", got, c.want)
			}
		})
	}
}

type emptyReplyAgent struct {
	Generic
	ev spec.Event
	ok bool
}

func (a emptyReplyAgent) ReadHook(context.Context, []byte, func(string) string) (spec.Event, bool, error) {
	return a.ev, a.ok, nil
}
func (emptyReplyAgent) EmptyReply(spec.Event) []byte { return []byte("{}") }

func TestEmptyReplyer(t *testing.T) {
	t.Parallel()
	var got []byte
	e := &Env{
		Registry: NewRegistry(),
		Reply:    func(b []byte) { got = append([]byte(nil), b...) },
	}
	// Outside tmux (Pane == ""), EmptyReplyer still emits its empty reply.
	if err := e.Hook(context.Background(), emptyReplyAgent{Generic: "fakeagent"}, []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	if string(got) != "{}" {
		t.Fatalf("reply = %q, want {}", got)
	}
}

type envHookAgent struct {
	Generic
	gotEnv string
}

func (a *envHookAgent) ReadHook(_ context.Context, _ []byte, getenv func(string) string) (spec.Event, bool, error) {
	if getenv != nil {
		a.gotEnv = getenv("TEST_HOOK_ENV")
	}
	return spec.Event{Kind: spec.SessionStart, SessionID: "11111111-2222-4333-8444-555555555555"}, true, nil
}

// A HookReader receives getenv in Env.Hook and is recognized as having hooks
// by register (holding @agent_starting instead of signaling start immediately).
func TestHookReaderEnvAndRegister(t *testing.T) {
	t.Parallel()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	pane := s.Display(t, "proj-a:0.0", "#{pane_id}")
	ch := NewStartChannel()
	a := &envHookAgent{Generic: "fakeagent"}
	e := &Env{
		Tmux: s.Client, Core: &attention.Core{Tmux: s.Client}, Registry: NewRegistry(a), Pane: pane,
		Nested: func([]string, int) bool { return false },
		Getenv: func(k string) string {
			switch k {
			case StartEnv:
				return ch
			case "TEST_HOOK_ENV":
				return "from-env"
			}
			return ""
		},
	}
	e.register(a, nil, false)
	if got := s.Display(t, pane, "#{"+OptStarting+"}"); got != ch {
		t.Fatalf("%s = %q, want %q (HookReader holds start channel)", OptStarting, got, ch)
	}
	if err := e.Hook(context.Background(), a, []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	if a.gotEnv != "from-env" {
		t.Fatalf("getenv(TEST_HOOK_ENV) = %q, want %q", a.gotEnv, "from-env")
	}
}

type apiRenamerAgent struct {
	Generic
	ev      spec.Event
	renamed []string
}

func (a *apiRenamerAgent) ReadHook(context.Context, []byte, func(string) string) (spec.Event, bool, error) {
	return a.ev, true, nil
}

func (a *apiRenamerAgent) RenameSession(_ context.Context, session, name string, _ func(string) string) (bool, error) {
	a.renamed = append(a.renamed, session+":"+name)
	return true, nil
}

func TestSessionRenamerSyncsOnHook(t *testing.T) {
	t.Parallel()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a", Command: "exec bash -c 'exec -a fakeagent sleep 600'"})
	pane := s.Display(t, "proj-a:0.0", "#{pane_id}")
	tmuxtest.WaitFor(t, 5*time.Second, "the pane to run fakeagent", func() bool {
		return s.Display(t, pane, "#{pane_current_command}") == "fakeagent"
	})
	if _, err := s.Client.Run(context.Background(), "set-option", "-p", "-t", pane, OptName, "proj-a-fake"); err != nil {
		t.Fatal(err)
	}
	a := &apiRenamerAgent{
		Generic: "fakeagent",
		ev:      spec.Event{Kind: spec.SessionStart, SessionID: "11111111-2222-4333-8444-555555555555"},
	}
	e := &Env{
		Tmux: s.Client, Core: &attention.Core{Tmux: s.Client}, Registry: NewRegistry(a), Pane: pane,
		Nested: func([]string, int) bool { return false },
	}
	if err := e.Hook(context.Background(), a, []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	if len(a.renamed) != 1 || a.renamed[0] != "11111111-2222-4333-8444-555555555555:proj-a-fake" {
		t.Fatalf("renamed = %v, want [11111111-2222-4333-8444-555555555555:proj-a-fake]", a.renamed)
	}
	if got := s.Display(t, pane, "#{"+OptNameGiven+"}"); got != "proj-a-fake" {
		t.Fatalf("%s = %q, want %q", OptNameGiven, got, "proj-a-fake")
	}
	// A second hook with the same name does not rename again.
	a.ev = spec.Event{Kind: spec.Working, SessionID: "11111111-2222-4333-8444-555555555555"}
	if err := e.Hook(context.Background(), a, []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	if len(a.renamed) != 1 {
		t.Fatalf("renamed again unexpectedly: %v", a.renamed)
	}
	// After a window rename changes @agent_name, the next hook syncs the new name.
	if _, err := s.Client.Run(context.Background(), "set-option", "-p", "-t", pane, OptName, "new-name"); err != nil {
		t.Fatal(err)
	}
	if err := e.Hook(context.Background(), a, []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	if len(a.renamed) != 2 || a.renamed[1] != "11111111-2222-4333-8444-555555555555:new-name" {
		t.Fatalf("renamed = %v, want second rename to new-name", a.renamed)
	}
}

// tasksEnv is a pane whose agent's turn started, with the states the core
// notified.
func tasksEnv(t *testing.T) (e *Env, a *subAgent, s *tmuxtest.Server, apply func(spec.Event), notified func() []attention.State) {
	t.Helper()
	e, a, _, s = subEnv(t)
	var mu sync.Mutex
	var states []attention.State
	e.Core.Notify = func(_ string, st attention.State) {
		mu.Lock()
		defer mu.Unlock()
		states = append(states, st)
	}
	apply = func(ev spec.Event) {
		t.Helper()
		ev.SessionID = sessionA
		if err := e.Apply(context.Background(), a, ev); err != nil {
			t.Fatal(err)
		}
	}
	notified = func() []attention.State {
		mu.Lock()
		defer mu.Unlock()
		return append([]attention.State(nil), states...)
	}
	apply(spec.Event{Kind: spec.Working, Submitted: true, Prompt: "run the gate"})
	return e, a, s, apply, notified
}

// wantFlag fails t unless pane's flag is st, with reason when one is given.
func wantFlag(t *testing.T, e *Env, st attention.State, reason string) {
	t.Helper()
	got, why, err := e.Core.FlagOf(context.Background(), e.Pane)
	if err != nil {
		t.Fatal(err)
	}
	if got != st || (reason != "" && why != reason) {
		t.Errorf("flag = %s %q, want %s %q", got, why, st, reason)
	}
}

// A turn that ends while the agent awaits background tasks it will wake
// on shows its own end, here its asks, notified, and is held by the tasks
// inside tmux-agent. The next turn end that awaits none ends the hold; a
// prompt of the user's and the session's end drop it.
func TestTurnHeldByTasks(t *testing.T) {
	const placeholder = "Running the gate, I will report back.\n\n## 🔴 Needs you\n\n1. **Wait** for the gate\n"
	const asks = "1 ask: Wait for the gate"
	held := func(t *testing.T, e *Env, s *tmuxtest.Server, notified []attention.State) {
		t.Helper()
		wantFlag(t, e, attention.NeedsYou, asks)
		if got := s.Display(t, e.Pane, "#{"+optHeld+"}|#{"+optAsks+"}"); got != heldTasks+"|"+asks {
			t.Errorf("held|asks = %q, want %q", got, heldTasks+"|"+asks)
		}
		if !slices.Equal(notified, []attention.State{attention.NeedsYou}) {
			t.Errorf("notified %v for the turn's asks, want needs-you once", notified)
		}
	}
	t.Run("the next turn end", func(t *testing.T) {
		e, _, s, apply, notified := tasksEnv(t)
		apply(spec.Event{Kind: spec.TurnEnd, Awaits: 1, Answer: placeholder})
		held(t, e, s, notified())
		apply(spec.Event{Kind: spec.Working, Submitted: true, Delivered: true, Prompt: "<task-notification>done</task-notification>"})
		apply(spec.Event{Kind: spec.TurnEnd, Answer: "The gate passed."})
		wantFlag(t, e, attention.Done, "turn ended")
		if got := s.Display(t, e.Pane, "#{"+optHeld+"}"); got != "" {
			t.Errorf("held = %q after the turn that awaits nothing, want gone", got)
		}
	})
	t.Run("a turn end with no wake between", func(t *testing.T) {
		e, _, s, apply, _ := tasksEnv(t)
		apply(spec.Event{Kind: spec.TurnEnd, Awaits: 1, Answer: placeholder})
		apply(spec.Event{Kind: spec.TurnEnd, Answer: "The gate passed."})
		wantFlag(t, e, attention.Done, "turn ended")
		if got := s.Display(t, e.Pane, "#{"+optHeld+"}"); got != "" {
			t.Errorf("held = %q, want gone", got)
		}
	})
	t.Run("a prompt of the user's", func(t *testing.T) {
		e, _, s, apply, notified := tasksEnv(t)
		apply(spec.Event{Kind: spec.TurnEnd, Awaits: 1, Answer: placeholder})
		held(t, e, s, notified())
		apply(spec.Event{Kind: spec.Working, Submitted: true, Prompt: "and the docs"})
		wantFlag(t, e, attention.Working, "")
		if got := s.Display(t, e.Pane, "#{"+optHeld+"}"); got != "" {
			t.Errorf("held = %q after the user's prompt, want gone", got)
		}
	})
	for _, wake := range []spec.Event{
		{Kind: spec.Working, Submitted: true, Delivered: true, Prompt: "<task-notification>done</task-notification>"},
		{Kind: spec.Working, Submitted: true, Delivered: true, Prompt: "run the gate"}, // agy: the prompt it took last
	} {
		t.Run("a wake is no receipt: "+wake.Prompt, func(t *testing.T) {
			e, _, s, apply, _ := tasksEnv(t)
			apply(spec.Event{Kind: spec.TurnEnd, Awaits: 1, Answer: placeholder})
			got := s.Display(t, e.Pane, "#{"+optPromptGot+"}")
			if err := e.paneOpts(context.Background(), map[string]string{optPromptSent: spec.PromptKey("status")}); err != nil {
				t.Fatal(err)
			}
			apply(wake)
			if now := s.Display(t, e.Pane, "#{"+optPromptGot+"}|#{"+optPromptSent+"}"); now != got+"|"+spec.PromptKey("status") {
				t.Errorf("got|sent = %q after the wake, want %q: the typed prompt waits for its own receipt", now, got+"|"+spec.PromptKey("status"))
			}
		})
	}
	t.Run("the session's end", func(t *testing.T) {
		e, _, s, apply, notified := tasksEnv(t)
		apply(spec.Event{Kind: spec.TurnEnd, Awaits: 1, Answer: placeholder})
		held(t, e, s, notified())
		apply(spec.Event{Kind: spec.SessionEnd, End: spec.EndExited})
		if got := s.Display(t, e.Pane, "#{"+optHeld+"}"); got != "" {
			t.Errorf("held = %q after the session's end, want gone", got)
		}
	})
}

// A turn held by background tasks keeps its waiter (send --wait) waiting
// for the turn the tasks wake; a cancel or the session's end ends that
// turn for good and wakes the waiter, also after the user looked at the
// pane.
func TestHeldTurnEndWakesItsWaiter(t *testing.T) {
	t.Parallel()
	const channel = "wait-held"
	for _, c := range []struct {
		name  string
		seen  bool
		after spec.Event
	}{
		{"a cancel", false, spec.Event{Kind: spec.TurnEnd, Canceled: true}},
		{"the session's end", false, spec.Event{Kind: spec.SessionEnd, End: spec.EndExited}},
		{"a cancel after the user looked", true, spec.Event{Kind: spec.TurnEnd, Canceled: true}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e, _, s, apply, _ := tasksEnv(t)
			s.MustTmux(t, "set-option", "-p", "-t", e.Pane, attention.OptWait, channel)
			apply(spec.Event{Kind: spec.TurnEnd, Awaits: 1, Answer: "Running the gate."})
			if c.seen {
				if err := e.Core.Seen(context.Background(), e.Pane); err != nil {
					t.Fatal(err)
				}
			}
			if got := s.Display(t, e.Pane, "#{"+attention.OptWait+"}"); got != channel {
				t.Fatalf("wait = %q while the tasks run, want %q: its turn goes on", got, channel)
			}
			apply(c.after)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if err := s.Client.WaitFor(ctx, channel); err != nil {
				t.Errorf("the waiter was not woken after %s: %v", c.name, err)
			}
		})
	}
}

// A turn the user cuts short is not held by the agent's background
// tasks: the cancel clears the flag, also of a turn that was held.
func TestCanceledTurnNotHeldByTasks(t *testing.T) {
	for _, c := range []struct {
		name   string
		before []spec.Event
	}{
		{"a working turn", nil},
		{"a held turn", []spec.Event{{Kind: spec.TurnEnd, Awaits: 1}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, _, s, apply, _ := tasksEnv(t)
			for _, ev := range c.before {
				apply(ev)
			}
			apply(spec.Event{Kind: spec.TurnEnd, Awaits: 1, Canceled: true})
			wantFlag(t, e, "", "")
			if got := s.Display(t, e.Pane, "#{"+optHeld+"}"); got != "" {
				t.Errorf("held = %q after a cancel, want gone", got)
			}
		})
	}
}

// Once the agent's own turn ended, what its subagents do is no turn of its:
// their tools leave the flag, and a decision one waits on, asked before or
// after that end, gives way to the turn's end again.
func TestSubagentEventsAfterTurnEnd(t *testing.T) {
	ask := spec.Event{Kind: spec.NeedsInput, By: "a1", Tool: "t1", Reason: "Bash(ls)"}
	end := spec.Event{Kind: spec.TurnEnd, Subagents: []string{"a1"}}
	granted := spec.Event{Kind: spec.Working, By: "a1", Tool: "t1", ToolEnd: true}
	for _, c := range []struct {
		name   string
		events []spec.Event
		want   attention.State
	}{
		{"a tool", []spec.Event{end, {Kind: spec.Working, By: "a1", Tool: "t1"}}, attention.Done},
		{"it asks", []spec.Event{end, ask}, attention.NeedsYou},
		{"it asked, and was answered", []spec.Event{end, ask, granted}, attention.Done},
		{"it asked before the turn's end", []spec.Event{ask, end}, attention.NeedsYou},
		{"it asked before the turn's end, and was answered", []spec.Event{ask, end, granted}, attention.Done},
		{"its report starts a turn", []spec.Event{end, {Kind: spec.Working, Submitted: true, Delivered: true, Prompt: "<task-notification>"}}, attention.Working},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, _, _, apply, _ := tasksEnv(t)
			apply(spec.Event{Kind: spec.SubagentStart, By: "a1", Subagent: &spec.Subagent{ID: "a1"}})
			for _, ev := range c.events {
				apply(ev)
			}
			wantFlag(t, e, c.want, "")
		})
	}
}

func TestParseLive(t *testing.T) {
	t.Parallel()

	for _, dropped := range []string{optReason, OptRevive} {
		if strings.Contains(liveFormat, dropped) {
			t.Errorf("liveFormat still queries unread option %q", dropped)
		}
	}
	if got, want := len(strings.Split(liveFormat, "\x1f")), len(liveSpec)+handoff.OptsFields; got != want {
		t.Fatalf("liveFormat has %d fields, want %d", got, want)
	}

	if _, err := parseLive("%1", ""); !errors.Is(err, errPaneGone) {
		t.Fatalf("parseLive empty = %v, want errPaneGone", err)
	}

	vals := make([]string, len(liveSpec)+handoff.OptsFields)
	set := func(format, v string) {
		for i, col := range liveSpec {
			if col.format == format {
				vals[i] = v
				return
			}
		}
		t.Fatalf("format %q not in liveSpec", format)
	}
	set("#{"+optAgent+"}", "claude")
	set("#{"+optSession+"}", "s-1")
	set("#{"+optState+"}", string(attention.Working))
	set("#{automatic-rename}", "1")
	set("#{"+attention.OptSubagents+"}", "a1 a2")
	set("#{"+optHeld+"}", heldTasks)
	set("#{pane_pid}", "4242")
	set("#{"+handoff.OptTurnEnded+"}", "1700000000123")
	set("#{pane_id}", "%7")
	set("#{window_id}", "@3")
	set("#{@attention_failed}", "1")
	set("#{"+optCleared+"}", "old-sess")
	set("#{"+attention.OptWait+"}", "chan-w")
	vals[len(liveSpec)] = handoff.OptionOff // OptHandoff

	got, err := parseLive("%7", strings.Join(vals, "\x1f"))
	if err != nil {
		t.Fatalf("parseLive: %v", err)
	}
	if got.agent != "claude" || got.session != "s-1" || got.state != string(attention.Working) {
		t.Errorf("basic fields = %q %q %q", got.agent, got.session, got.state)
	}
	if !got.autoRename || !slices.Equal(got.subagents, []string{"a1", "a2"}) {
		t.Errorf("autoRename=%v subagents=%v", got.autoRename, got.subagents)
	}
	if !got.held || got.heldBy != heldTasks || got.panePid != 4242 {
		t.Errorf("held=%v heldBy=%q panePid=%d", got.held, got.heldBy, got.panePid)
	}
	if !got.turnEnded.Equal(time.UnixMilli(1700000000123)) {
		t.Errorf("turnEnded = %v, want 1700000000123ms", got.turnEnded)
	}
	if got.pane != "%7" || got.windowID != "@3" || !got.flagFailed || got.cleared != "old-sess" || got.promptWait != "chan-w" {
		t.Errorf("tail fields: pane=%q windowID=%q flagFailed=%v cleared=%q", got.pane, got.windowID, got.flagFailed, got.cleared)
	}
	if got.handoff.On || got.handoff.Mode != handoff.OptionOff {
		t.Errorf("handoff = %+v, want on=false mode=%q", got.handoff, handoff.OptionOff)
	}
}

func TestLiveIsLive(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		l    live
		want bool
	}{
		{"empty", live{}, false},
		{"session", live{session: "s-1"}, true},
		{"cleared", live{cleared: "s-old"}, true},
		{"interactive run", live{run: "1234"}, true},
		{"one-shot run", live{run: "1234", oneShot: "1"}, false},
		{"one-shot flag without run", live{oneShot: "1"}, false},
		{"session with one-shot", live{session: "s-1", run: "1234", oneShot: "1"}, true},
		{"cleared with one-shot", live{cleared: "s-old", run: "1234", oneShot: "1"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := tc.l.isLive()
			if got != tc.want {
				t.Errorf("live.isLive() = %v, want %v", got, tc.want)
			}
			p := AgentPane{
				Session: tc.l.session,
				Cleared: tc.l.cleared,
				Run:     tc.l.run,
				OneShot: tc.l.oneShot == "1",
			}
			if p.live() != got {
				t.Errorf("AgentPane.live() = %v, live.isLive() = %v", p.live(), got)
			}
		})
	}
}

func TestOptionGroups(t *testing.T) {
	t.Parallel()

	groups := []struct {
		name string
		opts []string
	}{
		{"turnStateOpts", turnStateOpts},
		{"turnWorkOpts", turnWorkOpts},
		{"turnOpts", turnOpts},
		{"liveOpts", liveOpts},
		{"sessionOpts", sessionOpts},
		{"runOpts", runOpts},
		{"afterTurnOpts", afterTurnOpts},
	}
	for _, g := range groups {
		seen := make(map[string]bool, len(g.opts))
		for _, o := range g.opts {
			if seen[o] {
				t.Errorf("%s contains duplicate option %q", g.name, o)
			}
			seen[o] = true
		}
	}

	containsAll := func(supName string, sup []string, subName string, sub []string) {
		t.Helper()
		for _, o := range sub {
			if !slices.Contains(sup, o) {
				t.Errorf("%s is missing %q from %s", supName, o, subName)
			}
		}
	}
	containsAll("turnOpts", turnOpts, "turnStateOpts", turnStateOpts)
	containsAll("turnOpts", turnOpts, "turnWorkOpts", turnWorkOpts)
	containsAll("liveOpts", liveOpts, "turnWorkOpts", turnWorkOpts)
	containsAll("sessionOpts", sessionOpts, "turnOpts", turnOpts)
	containsAll("sessionOpts", sessionOpts, "liveOpts", liveOpts)

	for _, o := range runOpts {
		if slices.Contains(sessionOpts, o) {
			t.Errorf("option %q is in both runOpts and sessionOpts", o)
		}
	}

	cleared := clearOpts(runOpts, sessionOpts, afterTurnOpts)
	wantCount := len(runOpts) + len(sessionOpts) + len(afterTurnOpts)
	if len(cleared) != wantCount {
		t.Errorf("clearOpts(runOpts, sessionOpts, afterTurnOpts) has %d entries, want %d", len(cleared), wantCount)
	}
	for k, v := range cleared {
		if v != "" {
			t.Errorf("clearOpts[%q] = %q, want empty", k, v)
		}
	}
}

type errHookTmux struct {
	err    error
	called chan struct{}
}

func (f *errHookTmux) Run(context.Context, ...string) (string, error) { return "", f.err }
func (f *errHookTmux) Output(context.Context, ...string) (string, error) {
	close(f.called)
	return "", f.err
}

func (f *errHookTmux) Option(context.Context, string, string, string) (string, bool, error) {
	return "", false, f.err
}
func (f *errHookTmux) LoadBuffer(context.Context, string, []byte) error { return f.err }

// Hook must join its TurnEnd /proc scan goroutine before returning, even when
// applyLocked returns early on an error.
func TestHookTurnEndJoinsProcScan(t *testing.T) {
	root := t.TempDir()
	pidDir := filepath.Join(root, "42")
	if err := os.MkdirAll(pidDir, 0o700); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(pidDir, "stat")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	old := proc.Root
	proc.Root = root
	t.Cleanup(func() { proc.Root = old })

	opened := make(chan *os.File, 1)
	go func() {
		defer close(opened)
		if f, err := os.OpenFile(fifo, os.O_WRONLY, 0); err == nil {
			opened <- f
		}
	}()
	var writer *os.File
	t.Cleanup(func() {
		if writer != nil {
			_ = writer.Close()
			return
		}
		if r, err := os.OpenFile(fifo, os.O_RDONLY|syscall.O_NONBLOCK, 0); err == nil {
			_ = r.Close()
		}
		if f, ok := <-opened; ok && f != nil {
			_ = f.Close()
		}
	})

	wantErr := errors.New("tmux unavailable")
	ft := &errHookTmux{err: wantErr, called: make(chan struct{})}
	a := emptyReplyAgent{Generic: "fakeagent", ev: spec.Event{Kind: spec.TurnEnd}, ok: true}
	e := &Env{
		Tmux:     ft,
		Core:     &attention.Core{Tmux: ft},
		Registry: NewRegistry(a),
		Pane:     "%1",
		Nested:   func([]string, int) bool { return false },
		Lineage:  func([]string) (string, string) { return "", "" },
	}

	hookDone := make(chan error, 1)
	go func() {
		hookDone <- e.Hook(context.Background(), a, []byte(`{}`))
	}()

	select {
	case <-ft.called:
	case <-time.After(2 * time.Second):
		t.Fatal("readHook was not called")
	}
	select {
	case writer = <-opened:
	case <-time.After(2 * time.Second):
		t.Fatal("processTree did not open stat FIFO")
	}

	select {
	case err := <-hookDone:
		t.Fatalf("Hook returned before /proc scan finished (err=%v)", err)
	case <-time.After(20 * time.Millisecond):
	}

	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	writer = nil

	select {
	case err := <-hookDone:
		if !errors.Is(err, wantErr) {
			t.Fatalf("Hook err = %v, want %v", err, wantErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Hook did not return after /proc scan finished")
	}
}

type outputHookTmux struct {
	out string
}

func (f outputHookTmux) Run(context.Context, ...string) (string, error)    { return "", nil }
func (f outputHookTmux) Output(context.Context, ...string) (string, error) { return f.out, nil }
func (f outputHookTmux) Option(context.Context, string, string, string) (string, bool, error) {
	return "", false, nil
}
func (f outputHookTmux) LoadBuffer(context.Context, string, []byte) error { return nil }

func TestReadHookLiveFieldWithDelimiter(t *testing.T) {
	t.Parallel()

	vals := make([]string, len(liveSpec)+handoff.OptsFields)
	set := func(format, v string) {
		for i, col := range liveSpec {
			if col.format == format {
				vals[i] = v
				return
			}
		}
		t.Fatalf("format %q not in liveSpec", format)
	}
	wantAsks := "first\nL"
	set("#{"+optAgent+"}", "claude")
	set("#{"+optAsks+"}", wantAsks)
	set("#{pane_id}", "%7")
	liveLine := readLive + strings.Join(vals, "\x1f")
	if !strings.Contains(liveLine, "\n"+readLive) {
		t.Fatalf("test setup: liveLine does not contain %q", "\n"+readLive)
	}

	t.Run("live only", func(t *testing.T) {
		t.Parallel()
		e := &Env{Tmux: outputHookTmux{out: liveLine}, Pane: "%7"}
		h, err := e.readHook(context.Background(), Generic("claude"), spec.Event{Kind: spec.Working})
		if err != nil {
			t.Fatalf("readHook: %v", err)
		}
		if h.liveErr != nil {
			t.Fatalf("liveErr = %v, want nil", h.liveErr)
		}
		if h.live.agent != "claude" || h.live.pane != "%7" || h.live.asks != wantAsks {
			t.Errorf("live = agent:%q pane:%q asks:%q, want claude %%7 %q", h.live.agent, h.live.pane, h.live.asks, wantAsks)
		}
	})

	t.Run("with owner prefix", func(t *testing.T) {
		t.Parallel()
		ownerLine := readOwner + strings.Join([]string{"%7", "42", "proj-a", "claude", "", "", "", "s-1", ""}, "\x1f")
		e := &Env{Tmux: outputHookTmux{out: ownerLine + "\n" + liveLine}, Pane: "%7"}
		h, err := e.readHook(context.Background(), Generic("claude"), spec.Event{Kind: spec.SessionStart})
		if err != nil {
			t.Fatalf("readHook: %v", err)
		}
		if h.liveErr != nil {
			t.Fatalf("liveErr = %v, want nil", h.liveErr)
		}
		if h.live.agent != "claude" || h.live.pane != "%7" || h.live.asks != wantAsks {
			t.Errorf("live = agent:%q pane:%q asks:%q, want claude %%7 %q", h.live.agent, h.live.pane, h.live.asks, wantAsks)
		}
		if got, ok := h.owners["%7"]; !ok || got.window != "proj-a" {
			t.Errorf("owners[%%7] = %+v (ok=%v), want window proj-a", got, ok)
		}
	})
}

type recordRunTmux struct {
	calls [][]string
}

func (r *recordRunTmux) Run(_ context.Context, args ...string) (string, error) {
	r.calls = append(r.calls, slices.Clone(args))
	return "", nil
}
func (r *recordRunTmux) Output(context.Context, ...string) (string, error) { return "", nil }
func (r *recordRunTmux) Option(context.Context, string, string, string) (string, bool, error) {
	return "", false, nil
}
func (r *recordRunTmux) LoadBuffer(context.Context, string, []byte) error { return nil }

func TestOptsOfSorted(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	t.Run("empty", func(t *testing.T) {
		t.Parallel()
		rec := &recordRunTmux{}
		e := &Env{Tmux: rec}
		if err := e.optsOf(ctx, "%1", nil); err != nil {
			t.Fatalf("optsOf(nil): %v", err)
		}
		if err := e.optsOf(ctx, "%1", map[string]string{}); err != nil {
			t.Fatalf("optsOf(empty): %v", err)
		}
		if len(rec.calls) != 0 {
			t.Fatalf("calls = %v, want none", rec.calls)
		}
	})

	t.Run("sorted keys", func(t *testing.T) {
		t.Parallel()
		rec := &recordRunTmux{}
		e := &Env{Tmux: rec}
		opts := map[string]string{
			"@z_opt": "last",
			"@a_opt": "first",
			"@m_opt": "",
			"@b_opt": "second",
			"@d_opt": "",
		}
		want := []string{
			"set-option", "-p", "-t", "%7", "@a_opt", "first",
			";", "set-option", "-p", "-t", "%7", "@b_opt", "second",
			";", "set-option", "-pu", "-t", "%7", "@d_opt",
			";", "set-option", "-pu", "-t", "%7", "@m_opt",
			";", "set-option", "-p", "-t", "%7", "@z_opt", "last",
		}
		for range 10 {
			if err := e.optsOf(ctx, "%7", opts); err != nil {
				t.Fatalf("optsOf: %v", err)
			}
		}
		for i, got := range rec.calls {
			if !slices.Equal(got, want) {
				t.Fatalf("call %d = %q, want %q", i, got, want)
			}
		}
	})
}
