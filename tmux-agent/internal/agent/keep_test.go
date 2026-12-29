package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/proc"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// keeper is an agent that hands off, whose cache goes cold at expiry, with
// a context of 200k tokens, that always idles at an empty box. What it types
// in the test's pane is a shell's command line.
type keeper struct {
	Generic
	spec.Handoffer // nil: only what the steps ask is here
	expiry         time.Time
}

func (k keeper) CacheExpiry(string) (last, expiry time.Time, short, ok bool) {
	return k.expiry.Add(-time.Hour), k.expiry, false, true
}
func (keeper) LastCallWritten(string, time.Time) bool               { return true }
func (keeper) BackgroundWork(int, string, func(string) string) bool { return false }
func (keeper) HandoffPrompt() string                                { return "handoff-now" }
func (keeper) ContextUsed(string) (int64, string, bool)             { return 200_000, "", true }
func (keeper) ContextLimit(string, string, string, int64, func(string) string) int64 {
	return 400_000
}
func (keeper) Named([]string) string                               { return "" }
func (keeper) WithName(args []string, _ string) []string           { return args }
func (keeper) RenameInput(string) string                           { return "" }
func (keeper) Ready(int, string, string, func(string) string) bool { return true }

// compacter compacts its own context; done tells that it did.
type compacter struct {
	keeper
	done bool
}

func (compacter) CompactInput() string               { return "compact-now" }
func (c compacter) Compacted(string, time.Time) bool { return c.done }

// warmer keeps its idle sessions warm.
type warmer struct{ keeper }

func (warmer) WarmPrompt() string              { return "warm-now" }
func (warmer) WarmFor() time.Duration          { return 24 * time.Hour }
func (warmer) RewindInput() string             { return "rewind-now" }
func (warmer) RewindKey(string, string) string { return "" }

// keepPane is a pane of its own server, armed with auto-handoff on, and
// an Env for it whose clock stands at now.
func keepPane(t *testing.T, now time.Time) (*tmuxtest.Server, *Env) {
	t.Helper()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	pane := s.Display(t, "proj-a:0.0", "#{pane_id}")
	s.MustTmux(t, "set-option", "-p", "-t", pane, OptHandoff, "on", ";", "set-option", "-p", "-t", pane, OptArmed, "1")
	dir := t.TempDir()
	return s, &Env{
		Tmux: s.Client, Pane: pane, Store: &store.Store{Dir: filepath.Join(dir, "state")},
		Core:   &attention.Core{Tmux: s.Client},
		Now:    func() time.Time { return now },
		Getenv: func(k string) string { return map[string]string{"HOME": dir}[k] },
	}
}

// liveNow is the pane's live record, of session s-1, whose turn ended at
// ended, at share percent of its context.
func liveNow(t *testing.T, e *Env, a Agent, share string, ended time.Time) live {
	t.Helper()
	l, err := e.readLive(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	l.agent, l.session, l.context, l.turnEnded, l.transcript = a.Name(), "s-1", share, ended, "t.jsonl"
	return l
}

func screenOf(t *testing.T, s *tmuxtest.Server, pane string) string {
	t.Helper()
	return s.MustTmux(t, "capture-pane", "-p", "-t", pane)
}

func waitTyped(t *testing.T, s *tmuxtest.Server, pane, text string) {
	t.Helper()
	tmuxtest.WaitFor(t, 5*time.Second, text+" typed", func() bool { return strings.Contains(screenOf(t, s, pane), text) })
}

// typedNone waits until the pane's shell echoes a marker typed after what
// the step typed, then tells that text is not on the screen.
func typedNone(t *testing.T, s *tmuxtest.Server, pane, text string) {
	t.Helper()
	s.MustTmux(t, "send-keys", "-t", pane, "-l", "marker-end")
	waitTyped(t, s, pane, "marker-end")
	if got := screenOf(t, s, pane); strings.Contains(got, text) {
		t.Errorf("%s typed:\n%s", text, got)
	}
}

func handoffLog(t *testing.T, e *Env) []store.Handoff {
	t.Helper()
	rows, err := store.ReadRows[store.Handoff](filepath.Join(e.Store.Dir, "handoffs.jsonl"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return rows
}

func moveRecorded(e *Env) bool {
	_, err := os.Stat(filepath.Join(e.dirOf("s-1"), moveFile))
	return err == nil
}

// A session that ends a turn full compacts, the agent's own way, when the
// agent idles; not at a lower share, nor while a subagent runs.
func TestFullCompacts(t *testing.T) {
	t.Parallel()
	now := time.Now().Truncate(time.Second)
	for _, tc := range []struct {
		name, share string
		subagents   []string
		typed       bool
	}{
		{name: "at 92", share: "92", typed: true},
		{name: "at 89", share: "89"},
		{name: "a subagent runs", share: "92", subagents: []string{"sub-1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, e := keepPane(t, now)
			a := compacter{keeper: keeper{Generic: "fakeagent", expiry: now.Add(2 * time.Hour)}}
			l := liveNow(t, e, a, tc.share, now)
			l.subagents = tc.subagents
			if err := e.armed(context.Background(), &watchState{a: a, process: os.Getpid()}, a, l); err != nil {
				t.Fatal(err)
			}
			if !tc.typed {
				typedNone(t, s, e.Pane, "compact-now")
				return
			}
			waitTyped(t, s, e.Pane, "compact-now")
			if k, ok := readKeep(s.Display(t, e.Pane, "#{"+OptKeep+"}")); !ok || k.Kind != keepCompact {
				t.Errorf("record %+v, want a compaction", k)
			}
			if moveRecorded(e) {
				t.Error("a move record was written")
			}
		})
	}
}

// A compaction that does not end in its time moves the session.
func TestFullCompactFails(t *testing.T) {
	t.Parallel()
	now := time.Now().Truncate(time.Second)
	s, e := keepPane(t, now)
	a := compacter{keeper: keeper{Generic: "fakeagent", expiry: now.Add(2 * time.Hour)}}
	l := liveNow(t, e, a, "92", now.Add(-6*time.Minute))
	p, err := proc.ReadProc(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	k := keep{
		Kind: keepCompact, Step: keepIsTyped, Typed: now.Add(-5 * time.Minute).UnixMilli(), Deadline: now.UnixMilli(),
		Pid: os.Getpid(), Start: p.Start, Session: "s-1", Agent: a.Name(),
	}
	if err := e.keepStep(context.Background(), &watchState{a: a, process: os.Getpid()}, a, l, k); err != nil {
		t.Fatal(err)
	}
	waitTyped(t, s, e.Pane, "handoff-now")
	if !moveRecorded(e) {
		t.Error("no move record")
	}
	got := handoffLog(t, e)
	if len(got) == 0 || got[0].What != compactFailed {
		t.Errorf("logged %+v, want a %s line first", got, compactFailed)
	}
}

// A compaction that ends asks for another look so an armed pane schedules its
// next warm ping right away instead of re-compacting or going cold.
func TestCompactDoneSchedulesLook(t *testing.T) {
	t.Parallel()
	now := time.Now().Truncate(time.Second)
	s, e := keepPane(t, now)
	a := compacter{keeper: keeper{Generic: "fakeagent", expiry: now.Add(time.Hour)}, done: true}
	l := liveNow(t, e, a, "92", now.Add(-time.Minute))
	p, err := proc.ReadProc(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	k := keep{
		Kind: keepCompact, Step: keepIsTyped, Typed: now.Add(-10 * time.Second).UnixMilli(), Deadline: now.Add(time.Minute).UnixMilli(),
		Pid: os.Getpid(), Start: p.Start, Session: "s-1", Agent: a.Name(),
	}
	w := &watchState{a: a, process: os.Getpid()}
	if err := e.keepStep(context.Background(), w, a, l, k); err != nil {
		t.Fatal(err)
	}
	if w.next <= 0 {
		t.Fatalf("w.next = %v, want > 0 to re-arm handoff after compact", w.next)
	}
	l2 := liveNow(t, e, a, "92", now.Add(-time.Minute))
	if got, ok := readKeep(l2.keep); !ok || got.Step != keepIsDone {
		t.Fatalf("OptKeep = %q, want step %s", l2.keep, keepIsDone)
	}
	if err := e.moveStep(context.Background(), w, l2); err != nil {
		t.Fatal(err)
	}
	typedNone(t, s, e.Pane, "compact-now")
	if want := time.Hour - defaultLead; w.next != want {
		t.Errorf("w.next after moveStep = %v, want %v", w.next, want)
	}
}

// A session compacted since its turn's end, whose share still reads full, is
// not compacted again at its time: it moves, as an idle one does.
func TestCompactedSinceTurnMoves(t *testing.T) {
	t.Parallel()
	now := time.Now().Truncate(time.Second)
	s, e := keepPane(t, now)
	a := compacter{keeper: keeper{Generic: "fakeagent", expiry: now.Add(time.Minute)}}
	ended := now.Add(-time.Hour)
	l := liveNow(t, e, a, "92", ended)
	k, err := json.Marshal(keep{Kind: keepCompact, Step: keepIsDone, Typed: ended.Add(time.Second).UnixMilli()})
	if err != nil {
		t.Fatal(err)
	}
	l.keep = string(k)
	if err := e.armed(context.Background(), &watchState{a: a, process: os.Getpid()}, a, l); err != nil {
		t.Fatal(err)
	}
	waitTyped(t, s, e.Pane, "handoff-now")
	if got := screenOf(t, s, e.Pane); strings.Contains(got, "compact-now") {
		t.Errorf("compact-now typed:\n%s", got)
	}
	if m, ok := readMove(filepath.Join(e.dirOf("s-1"), moveFile)); !ok || m.Trigger != store.TriggerIdle {
		t.Errorf("move record %+v (ok=%v), want trigger %s", m, ok, store.TriggerIdle)
	}
}

// An idle session gets its ping for up to a day after its last real turn.
func TestWarmCap(t *testing.T) {
	t.Parallel()
	now := time.Now().Truncate(time.Second)
	for _, tc := range []struct {
		name  string
		ended time.Duration
		typed bool
	}{
		{name: "23h50m", ended: 23*time.Hour + 50*time.Minute, typed: true},
		{name: "24h10m", ended: 24*time.Hour + 10*time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, e := keepPane(t, now)
			a := warmer{keeper{Generic: "fakeagent", expiry: now.Add(time.Minute)}}
			l := liveNow(t, e, a, "40", now.Add(-tc.ended))
			if err := e.armed(context.Background(), &watchState{a: a, process: os.Getpid()}, a, l); err != nil {
				t.Fatal(err)
			}
			if tc.typed {
				waitTyped(t, s, e.Pane, "warm-now")
				return
			}
			typedNone(t, s, e.Pane, "warm-now")
		})
	}
}

// warmerFor keeps its idle sessions warm for limit when no option says.
type warmerFor struct {
	warmer
	limit time.Duration
}

func (w warmerFor) WarmFor() time.Duration { return w.limit }

// Each agent's sessions are kept warm for its own time: its option, else
// the option of all agents, else its adapter's. agent-a keeps 12h, agent-b
// 24h, agent-c none. off or a zero time turns warming off, over the
// options and the adapter's time below it.
func TestWarmForAgent(t *testing.T) {
	t.Parallel()
	now := time.Now().Truncate(time.Second)
	for _, tc := range []struct {
		name, agent string
		limit       time.Duration
		opts        []string
		over        string // the skip's why; "" for a ping
		cold        string // the session's cold why; "" for none to check
	}{
		{name: "a's off over all", agent: "agent-a", limit: 12 * time.Hour, opts: []string{"@agent_warm_for", "10h", ";", "set-option", "-g", "@agent_warm_for_agent-a", "off"}, over: whyWarmOff, cold: coldOff},
		{name: "a's 0 over all", agent: "agent-a", limit: 12 * time.Hour, opts: []string{"@agent_warm_for", "14h", ";", "set-option", "-g", "@agent_warm_for_agent-a", "0"}, over: whyWarmOff, cold: coldOff},
		{name: "all agents' 0s", agent: "agent-b", limit: 24 * time.Hour, opts: []string{"@agent_warm_for", "0s"}, over: whyWarmOff, cold: coldOff},
		{name: "c off by its adapter", agent: "agent-c", over: whyWarmOff, cold: coldOff},
		{name: "c off under the least context", agent: "agent-c", opts: []string{"@agent_warm_min_tokens", "300000"}, over: whyWarmOff, cold: coldOff},
		{name: "c's option over its adapter", agent: "agent-c", opts: []string{"@agent_warm_for_agent-c", "14h"}},
		{name: "c's option over all agents' off", agent: "agent-c", opts: []string{"@agent_warm_for", "off", ";", "set-option", "-g", "@agent_warm_for_agent-c", "14h"}},
		{name: "a past its 12h", agent: "agent-a", limit: 12 * time.Hour, over: "kept warm for 12h0m0s"},
		{name: "b under its 24h", agent: "agent-b", limit: 24 * time.Hour},
		{name: "a's option", agent: "agent-a", limit: 12 * time.Hour, opts: []string{"@agent_warm_for_agent-a", "14h"}},
		{name: "another agent's option", agent: "agent-b", limit: 24 * time.Hour, opts: []string{"@agent_warm_for_agent-a", "2h"}},
		{name: "all agents' option", agent: "agent-b", limit: 24 * time.Hour, opts: []string{"@agent_warm_for", "10h"}, over: "kept warm for 10h0m0s"},
		{name: "own over all", agent: "agent-a", limit: 12 * time.Hour, opts: []string{"@agent_warm_for", "10h", ";", "set-option", "-g", "@agent_warm_for_agent-a", "14h"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, e := keepPane(t, now)
			if len(tc.opts) > 0 {
				s.MustTmux(t, append([]string{"set-option", "-g"}, tc.opts...)...)
			}
			a := warmerFor{warmer{keeper{Generic: Generic(tc.agent), expiry: now.Add(time.Minute)}}, tc.limit}
			l := liveNow(t, e, a, "40", now.Add(-13*time.Hour))
			l.warm = attention.Warm{Since: now.Add(-13 * time.Hour).Unix(), Until: now.Add(time.Minute).Unix()}.String() // cacheStep's, before the look
			if err := e.armed(context.Background(), &watchState{a: a, process: os.Getpid()}, a, l); err != nil {
				t.Fatal(err)
			}
			if tc.over == "" {
				waitTyped(t, s, e.Pane, "warm-now")
				return
			}
			typedNone(t, s, e.Pane, "warm-now")
			if got := handoffLog(t, e); len(got) != 1 || got[0].Why != tc.over {
				t.Errorf("logged %+v, want a skip: %s", got, tc.over)
			}
			if w := s.Display(t, e.Pane, "#{"+attention.OptWarm+"}"); tc.cold != "" && !strings.HasSuffix(w, " "+tc.cold) {
				t.Errorf("%s = %q, want why %s", attention.OptWarm, w, tc.cold)
			}
		})
	}
}

type errWarmForTmux struct {
	want string
	err  error
	runs int
}

func (f *errWarmForTmux) Run(context.Context, ...string) (string, error) {
	f.runs++
	return "", nil
}

func (f *errWarmForTmux) Output(_ context.Context, args ...string) (string, error) {
	if slices.Contains(args, f.want) {
		return "", f.err
	}
	return "", nil
}

func (f *errWarmForTmux) Option(context.Context, string, string, string) (string, bool, error) {
	return "", false, nil
}

func (f *errWarmForTmux) LoadBuffer(context.Context, string, []byte) error {
	f.runs++
	return nil
}

// Failing to read @agent_warm_for_<agent> returns the error instead of falling
// back to the general or adapter default, so an agent set to off is not pinged.
func TestWarmForOptionError(t *testing.T) {
	t.Parallel()
	now := time.Now().Truncate(time.Second)
	wantErr := errors.New("tmux output failed")
	a := warmer{keeper{Generic: "fakeagent", expiry: now.Add(time.Minute)}}
	ft := &errWarmForTmux{want: "#{" + optWarmFor + "_" + a.Name() + "}", err: wantErr}
	e := &Env{
		Tmux:  ft,
		Pane:  "%1",
		Store: &store.Store{Dir: t.TempDir()},
		Core:  &attention.Core{Tmux: ft},
		Now:   func() time.Time { return now },
	}
	o := handoffOpts{on: true, full: 90, lead: 2 * time.Minute, warmFor: 10 * time.Hour, warmForSet: true}
	if d, err := e.warmFor(context.Background(), a, a, o); !errors.Is(err, wantErr) || d != 0 {
		t.Fatalf("warmFor = (%v, %v), want (0, %v)", d, err, wantErr)
	}
	l := live{
		agent: a.Name(), session: "s-1", context: "40", turnEnded: now.Add(-time.Hour),
		transcript: "t.jsonl", handoff: o,
	}
	w := &watchState{a: a, process: os.Getpid()}
	if err := e.armed(context.Background(), w, a, l); !errors.Is(err, wantErr) {
		t.Fatalf("armed = %v, want %v", err, wantErr)
	}
	if w.next <= 0 {
		t.Errorf("watchState.next = %v, want > 0", w.next)
	}
	if ft.runs != 0 {
		t.Errorf("tmux Run/LoadBuffer called %d times, want 0", ft.runs)
	}
	if got := handoffLog(t, e); len(got) != 0 {
		t.Errorf("logged %+v, want none", got)
	}
}

// compact on an agent that does not compact its own context moves it.
func TestCompactWithoutOwn(t *testing.T) {
	t.Parallel()
	now := time.Now().Truncate(time.Second)
	s, e := keepPane(t, now)
	a := keeper{Generic: "fakeagent", expiry: now.Add(2 * time.Hour)}
	l := liveNow(t, e, a, "40", now)
	if _, c, _, err := e.compactNow(context.Background(), &watchState{a: a, process: os.Getpid()}, l, time.Minute); err != nil || c != nil {
		t.Fatalf("compactNow: %v, %v; want a move", c, err)
	}
	waitTyped(t, s, e.Pane, "handoff-now")
	if !moveRecorded(e) {
		t.Error("no move record")
	}
}

// compactNow returns the saved keep record directly from startKeep,
// matching what was stored in OptKeep.
func TestCompactNowReturnsSavedKeep(t *testing.T) {
	t.Parallel()
	now := time.Now().Truncate(time.Second)
	s, e := keepPane(t, now)
	a := compacter{keeper: keeper{Generic: "fakeagent", expiry: now.Add(2 * time.Hour)}}
	l := liveNow(t, e, a, "40", now)
	timeout := 2 * time.Minute

	got, c, transcript, err := e.compactNow(context.Background(), &watchState{a: a, process: os.Getpid()}, l, timeout)
	if err != nil {
		t.Fatalf("compactNow: %v", err)
	}
	if c == nil {
		t.Fatal("compactNow returned nil Compactor")
	}
	if transcript != l.transcript {
		t.Errorf("transcript = %q, want %q", transcript, l.transcript)
	}
	waitTyped(t, s, e.Pane, "compact-now")

	stored, ok := readKeep(s.Display(t, e.Pane, "#{"+OptKeep+"}"))
	if !ok {
		t.Fatal("OptKeep was not saved")
	}
	if got != stored {
		t.Errorf("returned keep = %+v, want stored %+v", got, stored)
	}
	if got.Kind != keepCompact || got.Step != keepIsTyped || !got.ByCommand {
		t.Errorf("returned keep = %+v, want compact/typed/ByCommand", got)
	}
	if got.Typed != now.UnixMilli() || got.Deadline != now.Add(timeout).UnixMilli() {
		t.Errorf("Typed=%d Deadline=%d, want %d and %d", got.Typed, got.Deadline, now.UnixMilli(), now.Add(timeout).UnixMilli())
	}
	if got.Pid != os.Getpid() || got.Session != "s-1" || got.Agent != a.Name() || got.Before != 200_000 {
		t.Errorf("returned keep = %+v, unexpected metadata", got)
	}
}

// compacterOnly compacts its own context without implementing Handoffer.
type compacterOnly struct {
	Generic
	done bool
}

func (compacterOnly) CompactInput() string                     { return "compact-now" }
func (c compacterOnly) Compacted(string, time.Time) bool       { return c.done }
func (compacterOnly) ContextUsed(string) (int64, string, bool) { return 200_000, "", true }
func (compacterOnly) ContextLimit(string, string, string, int64, func(string) string) int64 {
	return 400_000
}

// A Compactor-only adapter (no Handoffer) auto-compacts when full, disarms
// when below full or already compacted, and logs compact-failed without
// attempting a move on timeout.
func TestCompactorOnlyAutoCompacts(t *testing.T) {
	t.Parallel()
	now := time.Now().Truncate(time.Second)

	t.Run("full compacts", func(t *testing.T) {
		t.Parallel()
		s, e := keepPane(t, now)
		a := compacterOnly{Generic: "fakeagent"}
		l := liveNow(t, e, a, "92", now)
		if err := e.moveStep(context.Background(), &watchState{a: a, process: os.Getpid()}, l); err != nil {
			t.Fatal(err)
		}
		waitTyped(t, s, e.Pane, "compact-now")
		if k, ok := readKeep(s.Display(t, e.Pane, "#{"+OptKeep+"}")); !ok || k.Kind != keepCompact {
			t.Errorf("record %+v, want a compaction", k)
		}
		if moveRecorded(e) {
			t.Error("a move record was written")
		}
	})

	t.Run("below full disarms", func(t *testing.T) {
		t.Parallel()
		s, e := keepPane(t, now)
		a := compacterOnly{Generic: "fakeagent"}
		l := liveNow(t, e, a, "85", now)
		if err := e.moveStep(context.Background(), &watchState{a: a, process: os.Getpid()}, l); err != nil {
			t.Fatal(err)
		}
		typedNone(t, s, e.Pane, "compact-now")
		if armed := s.Display(t, e.Pane, "#{"+OptArmed+"}"); armed != "" {
			t.Errorf("OptArmed = %q, want empty", armed)
		}
	})

	t.Run("timeout logs failure and disarms", func(t *testing.T) {
		t.Parallel()
		s, e := keepPane(t, now)
		a := compacterOnly{Generic: "fakeagent"}
		l := liveNow(t, e, a, "92", now.Add(-6*time.Minute))
		p, err := proc.ReadProc(os.Getpid())
		if err != nil {
			t.Fatal(err)
		}
		k := keep{
			Kind: keepCompact, Step: keepIsTyped, Typed: now.Add(-5 * time.Minute).UnixMilli(), Deadline: now.UnixMilli(),
			Pid: os.Getpid(), Start: p.Start, Session: "s-1", Agent: a.Name(),
		}
		if err := e.keepStep(context.Background(), &watchState{a: a, process: os.Getpid()}, nil, l, k); err != nil {
			t.Fatal(err)
		}
		if moveRecorded(e) {
			t.Error("a move record was written")
		}
		if armed := s.Display(t, e.Pane, "#{"+OptArmed+"}"); armed != "" {
			t.Errorf("OptArmed = %q, want empty", armed)
		}
		got := handoffLog(t, e)
		if len(got) == 0 || got[0].What != compactFailed {
			t.Errorf("logged %+v, want %s", got, compactFailed)
		}
	})
}

// The window a session was kept warm for shows as the option sets it.
func TestWarmForShown(t *testing.T) {
	t.Parallel()
	for d, want := range map[time.Duration]string{
		24 * time.Hour:   "24h",
		90 * time.Minute: "1h30m",
		5 * time.Minute:  "5m",
		30 * time.Second: "30s",
	} {
		if got := warmForShown(d); got != want {
			t.Errorf("warmForShown(%v) = %q, want %q", d, got, want)
		}
	}
}

// A compaction keeps the session, so a background job (heldTasks or
// BackgroundWork) must not skip it, for either a Handoffer+Compactor or a
// Compactor-only adapter.
func TestCompactBesideJob(t *testing.T) {
	t.Parallel()
	now := time.Now().Truncate(time.Second)

	t.Run("handoffer and compactor with held tasks", func(t *testing.T) {
		t.Parallel()
		s, e := keepPane(t, now)
		a := compacter{keeper: keeper{Generic: "fakeagent", expiry: now.Add(time.Minute)}}
		l := liveNow(t, e, a, "92", now)
		l.held, l.heldBy = true, heldTasks
		if err := e.armed(context.Background(), &watchState{a: a, process: os.Getpid()}, a, l); err != nil {
			t.Fatal(err)
		}
		waitTyped(t, s, e.Pane, "compact-now")
		if k, ok := readKeep(s.Display(t, e.Pane, "#{"+OptKeep+"}")); !ok || k.Kind != keepCompact {
			t.Errorf("record %+v, want a compaction", k)
		}
		if got := handoffLog(t, e); len(got) != 0 {
			t.Errorf("logged %+v, want no skip", got)
		}
	})

	t.Run("compactor-only (agy) with held tasks", func(t *testing.T) {
		t.Parallel()
		s, e := keepPane(t, now)
		a := compacterOnly{Generic: "fakeagent"}
		l := liveNow(t, e, a, "92", now)
		l.held, l.heldBy = true, heldTasks
		if err := e.moveStep(context.Background(), &watchState{a: a, process: os.Getpid()}, l); err != nil {
			t.Fatal(err)
		}
		waitTyped(t, s, e.Pane, "compact-now")
		if k, ok := readKeep(s.Display(t, e.Pane, "#{"+OptKeep+"}")); !ok || k.Kind != keepCompact {
			t.Errorf("record %+v, want a compaction", k)
		}
		if got := handoffLog(t, e); len(got) != 0 {
			t.Errorf("logged %+v, want no skip", got)
		}
	})
}

// A job that holds the turn keeps a move off, the one a warm ping lets
// through; runs and Stop hooks that hold the turn keep a ping off too.
func TestHeldTurnSkips(t *testing.T) {
	t.Parallel()
	now := time.Now().Truncate(time.Second)
	mover := keeper{Generic: "fakeagent", expiry: now.Add(time.Minute)}
	pinger := warmer{mover}
	for _, tc := range []struct {
		name   string
		a      spec.Handoffer
		mode   string
		heldBy string
		why    string
	}{
		{name: "a move beside a job", a: mover, heldBy: heldTasks, why: "background jobs run"},
		{name: "a move a warmer is set to, beside a job", a: pinger, mode: HandoffMove, heldBy: heldTasks, why: "background jobs run"},
		{name: "a ping beside runs", a: pinger, heldBy: heldRuns, why: "nested runs run"},
		{name: "a ping beside Stop hooks", a: pinger, heldBy: heldHooks, why: "nested runs run"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, e := keepPane(t, now)
			a := tc.a.(Agent)
			l := liveNow(t, e, a, "40", now.Add(-time.Hour))
			l.held, l.heldBy = true, tc.heldBy
			l.warm = attention.Warm{Since: now.Add(-time.Hour).Unix(), Until: now.Add(time.Minute).Unix()}.String() // cacheStep's, before the look
			if tc.mode != "" {
				l.handoff.mode = tc.mode
			}
			if err := e.armed(context.Background(), &watchState{a: a, process: os.Getpid()}, tc.a, l); err != nil {
				t.Fatal(err)
			}
			got := handoffLog(t, e)
			if len(got) != 1 || got[0].What != store.HandoffSkipped || got[0].Why != tc.why {
				t.Errorf("logged %+v, want one skip: %s", got, tc.why)
			}
			if k := s.Display(t, e.Pane, "#{"+OptKeep+"}"); k != "" {
				t.Errorf("%s = %q, want none", OptKeep, k)
			}
			if w := s.Display(t, e.Pane, "#{"+attention.OptWarm+"}"); !strings.HasSuffix(w, " "+coldBusy) {
				t.Errorf("%s = %q, want why %s", attention.OptWarm, w, coldBusy)
			}
			if moveRecorded(e) {
				t.Error("a move record was written")
			}
		})
	}
}

// An idle turn a job holds shows its cache's state; one that runs or
// Stop hooks hold shows none, as the agent is not idle.
func TestCacheStateOfHeldTurn(t *testing.T) {
	t.Parallel()
	now := time.Now().Truncate(time.Second)
	for _, tc := range []struct {
		name, heldBy string
		shown        bool
	}{
		{name: "a job", heldBy: heldTasks, shown: true},
		{name: "runs", heldBy: heldRuns},
		{name: "Stop hooks", heldBy: heldHooks},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, e := keepPane(t, now)
			a := warmer{keeper{Generic: "fakeagent", expiry: now.Add(time.Minute)}}
			l := liveNow(t, e, a, "40", now.Add(-time.Hour))
			l.held, l.heldBy = true, tc.heldBy
			v, err := e.cacheStep(context.Background(), &watchState{a: a, process: os.Getpid()}, l)
			if err != nil {
				t.Fatal(err)
			}
			opt := s.Display(t, e.Pane, "#{"+attention.OptWarm+"}")
			if shown := v != "" && opt == v; shown != tc.shown {
				t.Errorf("returned %q, %s = %q; want shown %v", v, attention.OptWarm, opt, tc.shown)
			}
		})
	}
}

// warmerOnly is a Warmer with no Rewinder or Handoffer.
type warmerOnly struct{ Generic }

func (warmerOnly) WarmPrompt() string     { return "warm-now" }
func (warmerOnly) WarmFor() time.Duration { return 12 * time.Hour }

// rewinderOnly is a Warmer + Rewinder + DraftReader with no Handoffer.
type rewinderOnly struct {
	Generic
	holds   bool
	draft   bool
	key     string
	onHolds func()
	onDraft func()
}

func (*rewinderOnly) WarmPrompt() string                { return "warm-now" }
func (*rewinderOnly) WarmFor() time.Duration            { return 12 * time.Hour }
func (*rewinderOnly) RewindInput() string               { return "rewind-now" }
func (r *rewinderOnly) RewindKey(string, string) string { return r.key }
func (r *rewinderOnly) InputHolds(string, string) bool {
	if r.onHolds != nil {
		r.onHolds()
	}
	return r.holds
}
func (*rewinderOnly) ClearInput(string) []string { return []string{"C-u"} }
func (r *rewinderOnly) Draft(string) (draft, ok bool) {
	if r.onDraft != nil {
		r.onDraft()
	}
	return r.draft, true
}
func (*rewinderOnly) ContextUsed(string) (int64, string, bool) { return 100_000, "", true }
func (*rewinderOnly) ContextLimit(string, string, string, int64, func(string) string) int64 {
	return 400_000
}

// A non-Handoffer Warmer+Rewinder runs through the rewind and clear steps,
// logs "warmed", and keeps OptKeep done so warmBase schedules the next ping.
func TestWarmRewindWithoutHandoffer(t *testing.T) {
	t.Parallel()
	now := time.Now().Truncate(time.Second)
	s, e := keepPane(t, now)
	a := &rewinderOnly{Generic: "fakeagent", key: "Up"}
	p, err := proc.ReadProc(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	l := liveNow(t, e, a, "25", now.Add(-time.Hour))
	k := keep{
		Kind: keepWarm, Step: keepIsAnswered, Typed: now.Add(-time.Second).UnixMilli(), Deadline: now.Add(time.Minute).UnixMilli(),
		Pid: os.Getpid(), Start: p.Start, Session: "s-1", Agent: a.Name(),
	}
	w := &watchState{a: a, process: os.Getpid()}

	// Step 1: answered -> types RewindInput and moves to rewinding.
	if err := e.keepStep(context.Background(), w, nil, l, k); err != nil {
		t.Fatal(err)
	}
	waitTyped(t, s, e.Pane, "rewind-now")
	got, ok := readKeep(s.Display(t, e.Pane, "#{"+OptKeep+"}"))
	if !ok || got.Step != keepIsRewinding {
		t.Fatalf("after answered: OptKeep = %+v (ok=%v), want step %s", got, ok, keepIsRewinding)
	}

	// Step 2: rewinding with restored prompt in input box -> moves to clearing.
	a.key = ""
	a.holds = true
	a.draft = true
	if err := e.keepStep(context.Background(), w, nil, l, got); err != nil {
		t.Fatal(err)
	}
	got, ok = readKeep(s.Display(t, e.Pane, "#{"+OptKeep+"}"))
	if !ok || got.Step != keepIsClearing {
		t.Fatalf("after rewind: OptKeep = %+v (ok=%v), want step %s", got, ok, keepIsClearing)
	}

	// Step 3: clearing once input box is empty -> warmed, OptKeep stays done for warmBase.
	a.holds = false
	a.draft = false
	if err := e.keepStep(context.Background(), w, nil, l, got); err != nil {
		t.Fatal(err)
	}
	got, ok = readKeep(s.Display(t, e.Pane, "#{"+OptKeep+"}"))
	if !ok || got.Step != keepIsDone {
		t.Fatalf("after clear: OptKeep = %+v (ok=%v), want step %s", got, ok, keepIsDone)
	}
	l.keep = s.Display(t, e.Pane, "#{"+OptKeep+"}")
	if base := warmBase(l); !base.Equal(time.UnixMilli(k.Typed)) {
		t.Errorf("warmBase = %v, want %v", base, time.UnixMilli(k.Typed))
	}
	if logs := handoffLog(t, e); len(logs) != 1 || logs[0].What != keptWarm {
		t.Errorf("logged %+v, want one %s", logs, keptWarm)
	}
}

// goalWarmer keeps warm a session whose goal is open or not.
type goalWarmer struct {
	warmer
	open bool
}

func (g goalWarmer) ReadGoal(transcript string, last spec.GoalRead) spec.GoalRead {
	return spec.GoalRead{Transcript: transcript, To: last.To + 1, Open: g.open}
}

// goalMover moves a session whose goal is open or not.
type goalMover struct {
	keeper
	open bool
}

func (g goalMover) ReadGoal(string, spec.GoalRead) spec.GoalRead { return spec.GoalRead{Open: g.open} }

// Each try to keep a session warm reads its goal on from the last try's read.
func TestGoalReadGoesOn(t *testing.T) {
	t.Parallel()
	w := &watchState{a: goalWarmer{open: true}}
	for range 2 {
		if why, _, err := (&Env{}).keepOrMove(context.Background(), w, nil, live{transcript: "t.jsonl"}, move{}, time.Hour); err != nil || why != whyGoal {
			t.Fatalf("keepOrMove = %q, %v; want %q", why, err, whyGoal)
		}
	}
	if want := (spec.GoalRead{Transcript: "t.jsonl", To: 2, Open: true}); w.goal != want {
		t.Errorf("goal read = %+v, want %+v", w.goal, want)
	}
}

// A ping or a move types a prompt, which wakes a session's open goal:
// neither goes to such a session, and the session shows why once its
// cache goes cold. A closed goal leaves both as they were.
func TestOpenGoalSkips(t *testing.T) {
	t.Parallel()
	now := time.Now().Truncate(time.Second)
	for _, tc := range []struct {
		name, mode, typed string
		open              bool
	}{
		{name: "ping, goal open", mode: "on", typed: "warm-now", open: true},
		{name: "ping, no goal", mode: "on", typed: "warm-now"},
		{name: "move, goal open", mode: HandoffMove, typed: "handoff-now", open: true},
		{name: "move, no goal", mode: HandoffMove, typed: "handoff-now"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, e := keepPane(t, now)
			s.MustTmux(t, "set-option", "-p", "-t", e.Pane, OptHandoff, tc.mode, ";",
				"set-option", "-p", "-t", e.Pane, attention.OptWarm, fmt.Sprintf("%d %d", now.Add(-time.Hour).Unix(), now.Add(time.Minute).Unix()))
			k := keeper{Generic: "fakeagent", expiry: now.Add(time.Minute)}
			var a interface {
				Agent
				spec.Handoffer
			} = goalMover{k, tc.open}
			if tc.typed == "warm-now" {
				a = goalWarmer{warmer{k}, tc.open}
			}
			l := liveNow(t, e, a, "40", now.Add(-time.Hour))
			if err := e.armed(context.Background(), &watchState{a: a, process: os.Getpid()}, a, l); err != nil {
				t.Fatal(err)
			}
			if !tc.open {
				waitTyped(t, s, e.Pane, tc.typed)
				return
			}
			typedNone(t, s, e.Pane, tc.typed)
			if got := handoffLog(t, e); len(got) != 1 || got[0].What != store.HandoffSkipped || got[0].Why != "a goal is open" {
				t.Errorf("logged %+v, want a skip: a goal is open", got)
			}
			if got := s.Display(t, e.Pane, "#{"+attention.OptWarm+"}"); !strings.HasSuffix(got, " goal open") {
				t.Errorf("%s = %q, want why: goal open", attention.OptWarm, got)
			}
		})
	}
}

type hookCompacter struct {
	compacter
	onCheck func() bool
}

func (h hookCompacter) ProcessNames() []string { return []string{h.Name()} }

func (h hookCompacter) Compacted(string, time.Time) bool {
	if h.onCheck != nil {
		return h.onCheck()
	}
	return false
}

func compactTestPane(t *testing.T, now *time.Time, onCheck func() bool) (*tmuxtest.Server, *Env) {
	t.Helper()
	s, e := keepPane(t, *now)
	e.Now = func() time.Time { return *now }
	pid, err := strconv.Atoi(s.Display(t, e.Pane, "#{pane_pid}"))
	if err != nil {
		t.Fatal(err)
	}
	p, err := proc.ReadProc(pid)
	if err != nil {
		t.Fatal(err)
	}
	a := hookCompacter{
		compacter: compacter{keeper: keeper{Generic: Generic(p.Comm), expiry: now.Add(2 * time.Hour)}},
		onCheck:   onCheck,
	}
	e.Registry = NewRegistry(a)
	s.MustTmux(t, "set-option", "-p", "-t", e.Pane, optAgent, a.Name(), ";",
		"set-option", "-p", "-t", e.Pane, optSession, "s-1")
	return s, e
}

// Canceling Compact clears its OptKeep record so the pane does not stay
// busy until the compaction deadline.
func TestCompactCancelClearsKeep(t *testing.T) {
	t.Parallel()
	now := time.Now().Truncate(time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var s *tmuxtest.Server
	var e *Env
	var sawKeep bool
	s, e = compactTestPane(t, &now, func() bool {
		if k, ok := readKeep(s.Display(t, e.Pane, "#{"+OptKeep+"}")); ok && k.ByCommand {
			sawKeep = true
		}
		cancel()
		return false
	})
	err := e.Compact(ctx, time.Minute)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Compact = %v, want context.Canceled", err)
	}
	if !sawKeep {
		t.Fatal("OptKeep was not set with ByCommand before cancel")
	}
	if got := s.Display(t, e.Pane, "#{"+OptKeep+"}"); got != "" {
		t.Errorf("OptKeep after cancel = %q, want empty", got)
	}
}

// When Compact hits its deadline, cleanup runs even if ctx is already
// canceled, and never clears a newer OptKeep record.
func TestCompactTimeoutCleanup(t *testing.T) {
	t.Parallel()
	t.Run("clears own keep with canceled ctx", func(t *testing.T) {
		t.Parallel()
		now := time.Now().Truncate(time.Second)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		s, e := compactTestPane(t, &now, func() bool {
			now = now.Add(2 * time.Minute)
			cancel()
			return false
		})
		err := e.Compact(ctx, time.Minute)
		if !errors.Is(err, ErrNotCompacted) {
			t.Fatalf("Compact = %v, want ErrNotCompacted", err)
		}
		if got := s.Display(t, e.Pane, "#{"+OptKeep+"}"); got != "" {
			t.Errorf("OptKeep after timeout = %q, want empty", got)
		}
		if logs := handoffLog(t, e); len(logs) != 1 || logs[0].What != compactFailed {
			t.Errorf("logged %+v, want one %s", logs, compactFailed)
		}
	})

	t.Run("preserves newer keep record", func(t *testing.T) {
		t.Parallel()
		now := time.Now().Truncate(time.Second)
		var s *tmuxtest.Server
		var e *Env
		newer := keep{Kind: keepWarm, Step: keepIsTyped, Typed: now.Add(time.Second).UnixMilli(), Deadline: now.Add(5 * time.Minute).UnixMilli()}
		s, e = compactTestPane(t, &now, func() bool {
			if err := e.saveKeep(context.Background(), newer); err != nil {
				t.Errorf("saveKeep: %v", err)
			}
			now = now.Add(2 * time.Minute)
			return false
		})
		err := e.Compact(context.Background(), time.Minute)
		if !errors.Is(err, ErrNotCompacted) {
			t.Fatalf("Compact = %v, want ErrNotCompacted", err)
		}
		got, ok := readKeep(s.Display(t, e.Pane, "#{"+OptKeep+"}"))
		if !ok || got.Typed != newer.Typed {
			t.Errorf("OptKeep = %+v (ok=%v), want newer record Typed=%d", got, ok, newer.Typed)
		}
	})
}

// compactStep and warmStep schedule the exact next look delay for each
// state without overwriting w.next along the way.
func TestKeepStepScheduling(t *testing.T) {
	t.Parallel()
	now := time.Now().Truncate(time.Second)
	p, err := proc.ReadProc(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	baseKeep := func(kind, step string, left time.Duration) keep {
		return keep{
			Kind: kind, Step: step,
			Typed: now.Add(-time.Second).UnixMilli(), Deadline: now.Add(left).UnixMilli(),
			Pid: os.Getpid(), Start: p.Start, Session: "s-1", Agent: "fakeagent",
		}
	}

	t.Run("compact waiting schedules left", func(t *testing.T) {
		t.Parallel()
		_, e := keepPane(t, now)
		a := compacter{keeper: keeper{Generic: "fakeagent", expiry: now.Add(time.Hour)}}
		l := liveNow(t, e, a, "92", now.Add(-time.Minute))
		w := &watchState{a: a, process: os.Getpid()}
		left := 30 * time.Second
		if err := e.keepStep(context.Background(), w, a, l, baseKeep(keepCompact, keepIsTyped, left)); err != nil {
			t.Fatal(err)
		}
		if w.next != left {
			t.Errorf("w.next = %v, want %v", w.next, left)
		}
	})

	t.Run("warm typed schedules left", func(t *testing.T) {
		t.Parallel()
		_, e := keepPane(t, now)
		a := &rewinderOnly{Generic: "fakeagent"}
		l := liveNow(t, e, a, "25", now.Add(-time.Hour))
		w := &watchState{a: a, process: os.Getpid()}
		left := 45 * time.Second
		if err := e.keepStep(context.Background(), w, nil, l, baseKeep(keepWarm, keepIsTyped, left)); err != nil {
			t.Fatal(err)
		}
		if w.next != left {
			t.Errorf("w.next = %v, want %v", w.next, left)
		}
	})

	t.Run("warm kept pingStays schedules left", func(t *testing.T) {
		t.Parallel()
		s, e := keepPane(t, now)
		a := &rewinderOnly{Generic: "fakeagent"}
		l := liveNow(t, e, a, "25", now.Add(-time.Hour))
		left := time.Minute
		k := baseKeep(keepWarm, keepIsAnswered, left)
		k.Kept = true
		if err := e.saveKeep(context.Background(), k); err != nil {
			t.Fatal(err)
		}
		w := &watchState{a: a, process: os.Getpid()}
		if err := e.keepStep(context.Background(), w, nil, l, k); err != nil {
			t.Fatal(err)
		}
		if w.next != left {
			t.Errorf("w.next = %v, want %v", w.next, left)
		}
		if got := s.Display(t, e.Pane, "#{"+OptKeep+"}"); got != "" {
			t.Errorf("OptKeep = %q, want empty", got)
		}
	})

	t.Run("warm kept pingStays error keeps left retry", func(t *testing.T) {
		t.Parallel()
		_, e := keepPane(t, now)
		a := &rewinderOnly{Generic: "fakeagent"}
		l := liveNow(t, e, a, "25", now.Add(-time.Hour))
		left := time.Minute
		k := baseKeep(keepWarm, keepIsAnswered, left)
		k.Kept = true
		e.Pane = "%999"
		w := &watchState{a: a, process: os.Getpid()}
		if err := e.keepStep(context.Background(), w, nil, l, k); err == nil {
			t.Fatal("keepStep = nil, want error for missing pane")
		}
		if w.next != left {
			t.Errorf("w.next = %v, want %v", w.next, left)
		}
	})

	t.Run("warm without rewinder warmed error retries in 1ms", func(t *testing.T) {
		t.Parallel()
		_, e := keepPane(t, now)
		a := warmerOnly{Generic: "fakeagent"}
		l := liveNow(t, e, a, "25", now.Add(-time.Hour))
		e.Pane = "%999"
		w := &watchState{a: a, process: os.Getpid()}
		if err := e.keepStep(context.Background(), w, nil, l, baseKeep(keepWarm, keepIsAnswered, time.Minute)); err == nil {
			t.Fatal("keepStep = nil, want error for missing pane")
		}
		if w.next != time.Millisecond {
			t.Errorf("w.next = %v, want %v", w.next, time.Millisecond)
		}
	})

	t.Run("warm rewinding saveKeep error keeps rewindLook", func(t *testing.T) {
		t.Parallel()
		_, e := keepPane(t, now)
		a := &rewinderOnly{
			Generic: "fakeagent",
			holds:   true,
			onHolds: func() { e.Pane = "%999" },
		}
		l := liveNow(t, e, a, "25", now.Add(-time.Hour))
		w := &watchState{a: a, process: os.Getpid()}
		if err := e.keepStep(context.Background(), w, nil, l, baseKeep(keepWarm, keepIsRewinding, time.Minute)); err == nil {
			t.Fatal("keepStep = nil, want error for missing pane")
		}
		if w.next != rewindLook {
			t.Errorf("w.next = %v, want %v", w.next, rewindLook)
		}
	})

	t.Run("warm clearing warmed error keeps retry delay", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name string
			h    spec.HandoffTurner
			want time.Duration
		}{
			{name: "without handoffer", h: nil, want: time.Millisecond},
			{name: "with handoffer", h: keeper{Generic: "fakeagent"}, want: rewindLook},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				_, e := keepPane(t, now)
				a := &rewinderOnly{
					Generic: "fakeagent",
					onDraft: func() { e.Pane = "%999" },
				}
				l := liveNow(t, e, a, "25", now.Add(-time.Hour))
				w := &watchState{a: a, process: os.Getpid()}
				if err := e.keepStep(context.Background(), w, tc.h, l, baseKeep(keepWarm, keepIsClearing, time.Minute)); err == nil {
					t.Fatal("keepStep = nil, want error for missing pane")
				}
				if w.next != tc.want {
					t.Errorf("w.next = %v, want %v", w.next, tc.want)
				}
			})
		}
	})

	t.Run("warm rewind caps look at left when shorter than rewindLook", func(t *testing.T) {
		t.Parallel()
		_, e := keepPane(t, now)
		a := &rewinderOnly{Generic: "fakeagent"}
		l := liveNow(t, e, a, "25", now.Add(-time.Hour))
		w := &watchState{a: a, process: os.Getpid()}
		short := 50 * time.Millisecond
		if err := e.keepStep(context.Background(), w, nil, l, baseKeep(keepWarm, keepIsRewinding, short)); err != nil {
			t.Fatal(err)
		}
		if w.next != short {
			t.Errorf("w.next = %v, want %v", w.next, short)
		}
	})

	t.Run("warmed schedules immediate look", func(t *testing.T) {
		t.Parallel()
		_, e := keepPane(t, now)
		a := &rewinderOnly{Generic: "fakeagent"}
		l := liveNow(t, e, a, "25", now.Add(-time.Hour))
		w := &watchState{a: a, process: os.Getpid()}
		if err := e.keepStep(context.Background(), w, nil, l, baseKeep(keepWarm, keepIsClearing, time.Minute)); err != nil {
			t.Fatal(err)
		}
		if w.next != time.Millisecond {
			t.Errorf("w.next = %v, want %v", w.next, time.Millisecond)
		}
	})
}
