package attention

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux"
	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
)

// panes starts a server with one window of two panes, named w-a.
func panes(t *testing.T) (s *tmuxtest.Server, p1, p2 string) {
	t.Helper()
	s = tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	p1 = s.Display(t, "proj-a:0.0", "#{pane_id}")
	p2 = s.MustTmux(t, "split-window", "-d", "-P", "-F", "#{pane_id}", "-t", p1)
	s.MustTmux(t, "rename-window", "-t", p1, "w-a")
	return s, p1, p2
}

// wantMarks checks a pane's failed and drawn marks, its window's, and the
// status counts.
func wantMarks(t *testing.T, s *tmuxtest.Server, step, pane, paneFailed, paneMark, winFailed, winMark, status string) {
	t.Helper()
	format := "#{@attention_failed}|#{@attention_mark}|#{@attention_win_failed}|#{@attention_win_mark}|#{@attention_status}"
	got := s.Display(t, pane, format)
	if want := strings.Join([]string{paneFailed, paneMark, winFailed, winMark, status}, "|"); got != want {
		t.Errorf("%s: pane failed|mark|window failed|mark|status =\n  %q\nwant\n  %q", step, got, want)
	}
}

// A failed run is a done flag with a mark: the pane and its window carry
// it, the counts show it apart, and it goes with the flag or with a done
// that did not fail. Each pane and window carries the mark tmux.conf draws.
func TestFailedMark(t *testing.T) {
	s, p1, p2 := panes(t)
	c := &Core{Tmux: s.Client}
	ctx := context.Background()
	set := func(pane string, f Flag) {
		t.Helper()
		if _, _, err := c.Set(ctx, pane, f); err != nil {
			t.Fatal(err)
		}
	}
	const red, peach, green, blue, sep = "#[fg=#f38ba8]", "#[fg=#fab387]", "#[fg=#a6e3a1]", "#[fg=#89b4fa]", "#[fg=#7f849c]│"
	failed := Flag{State: Done, Reason: FailedPrefix + "exit 3", Failed: true}

	set(p1, Flag{State: Working})
	wantMarks(t, s, "working", p1, "", blue+"● ", "", blue+"● ", blue+"● 1  "+sep)

	set(p1, failed)
	wantMarks(t, s, "failed", p1, "1", peach+"✗ ", "1", peach+"✗ ", peach+"✗ 1  #[fg=#7f849c]│")
	title, body, ok, err := c.Notification(ctx, p1, Done)
	if err != nil || !ok || title != "w-a failed" || body != "exit 3" {
		t.Errorf("notification = %q %q %v %v, want \"w-a failed\" \"exit 3\"", title, body, ok, err)
	}

	set(p2, Flag{State: Done, Reason: "turn ended"})
	wantMarks(t, s, "beside a done", p2, "", green+"✓ ", "1", peach+"✗ ", peach+"✗ 1  "+green+"✓ 1  "+sep)

	set(p2, Flag{State: NeedsYou})
	wantMarks(t, s, "beside a needs-you", p2, "", red+"? ", "", red+"? ", red+"? 1  "+peach+"✗ 1  "+sep)

	set(p2, Flag{State: Done, Reason: "turn ended"})
	set(p1, Flag{State: Done, Reason: "turn ended"})
	wantMarks(t, s, "done again without failing", p1, "", green+"✓ ", "", green+"✓ ", green+"✓ 2  "+sep)

	set(p1, failed)
	if err := c.Seen(ctx, p1); err != nil {
		t.Fatal(err)
	}
	wantMarks(t, s, "seen", p1, "", "", "", green+"✓ ", green+"✓ 1  "+sep)

	if _, _, err := c.Set(ctx, p1, Flag{State: Working, Failed: true}); err == nil || !strings.Contains(err.Error(), "only a done flag") {
		t.Errorf("a failed working flag: err = %v, want refused", err)
	}
}

// A mark keeps the colours it was drawn in; Redraw draws them all in the
// theme's colours now.
func TestRedrawUsesTheTheme(t *testing.T) {
	s, p1, p2 := panes(t)
	c := &Core{Tmux: s.Client}
	ctx := context.Background()
	if _, _, err := c.Set(ctx, p1, Flag{State: Done, Reason: FailedPrefix + "exit 1", Failed: true}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.Set(ctx, p2, Flag{State: Working}); err != nil {
		t.Fatal(err)
	}
	s.MustTmux(t, "set-option", "-g", "@color_peach", "#aa0000", ";",
		"set-option", "-g", "@color_blue", "#0000aa")
	// A stale mark on a pane without a flag goes too.
	p3 := s.MustTmux(t, "new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "proj-a")
	s.MustTmux(t, "set-option", "-p", "-t", p3, "@attention_mark", "#[fg=red]? ")
	if err := c.Redraw(ctx); err != nil {
		t.Fatal(err)
	}
	// The window shows its best-ranked pane: done ranks before working.
	wantMarks(t, s, "p1", p1, "1", "#[fg=#aa0000]✗ ", "1", "#[fg=#aa0000]✗ ",
		"#[fg=#0000aa]● 1  #[fg=#aa0000]✗ 1  #[fg=#7f849c]│")
	wantMarks(t, s, "p2", p2, "", "#[fg=#0000aa]● ", "1", "#[fg=#aa0000]✗ ",
		"#[fg=#0000aa]● 1  #[fg=#aa0000]✗ 1  #[fg=#7f849c]│")
	if got := s.Display(t, p3, "#{@attention_mark}|#{@attention_win_mark}"); got != "|" {
		t.Errorf("idle pane marks = %q, want none", got)
	}
}

// A flag whose owner is gone is swept, and its marks with it.
func TestSweepDropsMarks(t *testing.T) {
	s, p1, _ := panes(t)
	c := &Core{Tmux: s.Client}
	ctx := context.Background()
	if _, _, err := c.Set(ctx, p1, Flag{State: Working, Owner: "fakeagent"}); err != nil {
		t.Fatal(err)
	}
	// Set sweeps as it renders the counts, and the pane runs sh, not the
	// owner: the flag is gone by the time Set returns.
	tmuxtest.WaitFor(t, 5*time.Second, "the sweep", func() bool {
		return s.Display(t, p1, "#{@attention}") == ""
	})
	wantMarks(t, s, "swept", p1, "", "", "", "", "")
}

// A flag that goes leaves the time it was set in @attention_idle_at: for a
// done flag seen, when the turn ended. The panel counts an idle agent's
// age from it.
func TestClearKeepsTheFlagTime(t *testing.T) {
	s, p1, _ := panes(t)
	ended := time.Unix(1_700_000_000, 0)
	c := &Core{Tmux: s.Client, Now: func() time.Time { return ended }}
	ctx := context.Background()
	if _, _, err := c.Set(ctx, p1, Flag{State: Done}); err != nil {
		t.Fatal(err)
	}
	c.Now = func() time.Time { return ended.Add(time.Hour) }
	if err := c.Clear(ctx, p1); err != nil {
		t.Fatal(err)
	}
	if got := s.Display(t, p1, "#{@attention}|#{@attention_at}|#{@attention_idle_at}"); got != "||1700000000" {
		t.Errorf("flag|at|idle_at = %q, want ||1700000000", got)
	}
}

// signals counts the wait-for signals of channel among the tmux calls it
// passes on.
type signals struct {
	Tmux
	channel string
	n       int
}

func (s *signals) Run(ctx context.Context, args ...string) (string, error) {
	for i := 0; i+2 < len(args); i++ {
		if args[i] == "wait-for" && args[i+1] == "-S" && args[i+2] == s.channel {
			s.n++
		}
	}
	return s.Tmux.Run(ctx, args...)
}

// A window in two sessions (grouped or linked) is listed once per session:
// a sweep wakes a prompt that waits on its pane once. A second wake no
// prompt waits for stays in the server.
func TestSweepSignalsOnce(t *testing.T) {
	s, p1, _ := panes(t)
	s.MustTmux(t, "new-session", "-d", "-t", "proj-a", "-s", "proj-b")
	s.MustTmux(t, "set-option", "-p", "-t", p1, "@attention", "working", ";",
		"set-option", "-p", "-t", p1, "@attention_owner", "fakeagent", ";",
		"set-option", "-p", "-t", p1, OptWait, "chan-a")
	sig := &signals{Tmux: s.Client, channel: "chan-a"}
	c := &Core{Tmux: sig}
	if _, err := c.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	if sig.n != 1 {
		t.Errorf("the sweep signalled the waiter %d times, want 1", sig.n)
	}
}

// A pane counts once in the status, whether its window is in one session
// or, grouped or linked, in several.
func TestStatusCountsPaneOnce(t *testing.T) {
	s, p1, p2 := panes(t)
	s.MustTmux(t, "new-session", "-d", "-t", "proj-a", "-s", "proj-b") // grouped
	s.MustTmux(t, "new-session", "-d", "-s", "proj-c")
	s.MustTmux(t, "link-window", "-d", "-s", "proj-a:0", "-t", "proj-c:5")
	c := &Core{Tmux: s.Client}
	ctx := context.Background()
	for pane, f := range map[string]Flag{p1: {State: Working}, p2: {State: Done, Failed: true}} {
		if _, _, err := c.Set(ctx, pane, f); err != nil {
			t.Fatal(err)
		}
	}
	const want = "#[fg=#89b4fa]● 1  #[fg=#fab387]✗ 1  #[fg=#7f849c]│"
	if got := s.Display(t, p1, "#{@attention_status}"); got != want {
		t.Errorf("after Set: @attention_status = %q, want %q", got, want)
	}
	if err := c.Status(ctx); err != nil {
		t.Fatal(err)
	}
	if got := s.Display(t, p1, "#{@attention_status}"); got != want {
		t.Errorf("after Status: @attention_status = %q, want %q", got, want)
	}
}

// errRender is the failure of a noRender's calls.
var errRender = errors.New("render refused")

// noRender refuses the calls that write the status counts, which follow a
// flag's own write.
type noRender struct{ Tmux }

func (n noRender) Run(ctx context.Context, args ...string) (string, error) {
	if slices.Contains(args, "@attention_status") {
		return "", errRender
	}
	return n.Tmux.Run(ctx, args...)
}

// A flag that was written has its side effects also when the counts after
// it fail: a retry finds the flag set, and would not run them.
func TestWrittenFlagKeepsItsSideEffects(t *testing.T) {
	s, p1, _ := panes(t)
	ctx := context.Background()
	for _, tc := range []struct {
		name  string
		setup []string // options of the pane, name then value
		act   func(c *Core) error
		want  []string
		state string
	}{
		{
			name:  "needs-you",
			setup: []string{"@attention", "working"},
			act: func(c *Core) error {
				_, changed, err := c.Set(ctx, p1, Flag{State: NeedsYou, Reason: "asks"})
				if !changed {
					t.Error("needs-you: Set reports no change")
				}
				return err
			},
			want:  []string{"flag needs-you", "changed", "notify needs-you"},
			state: "needs-you",
		},
		{
			name:  "done with a flag for after the turn",
			setup: []string{"@attention", "working", OptClosing, "1", OptAfterTurn, "orphaned"},
			act: func(c *Core) error {
				_, _, err := c.Set(ctx, p1, Flag{State: Done})
				return err
			},
			want: []string{
				"flag done", "changed", "notify done", "close",
				"flag needs-you", "changed", "notify needs-you",
			},
			state: "needs-you",
		},
		{
			name:  "done whose turn no longer goes on",
			setup: []string{"@attention", "done", OptGoesOn, "1", OptClosing, "1"},
			act: func(c *Core) error {
				_, _, err := c.Set(ctx, p1, Flag{State: Done})
				return err
			},
			want:  []string{"flag done", "changed", "close"},
			state: "done",
		},
		{
			name:  "clear",
			setup: []string{"@attention", "working", OptClosing, "1", OptAfterTurn, "orphaned"},
			act:   func(c *Core) error { return c.Clear(ctx, p1) },
			want: []string{
				"flag idle", "changed", "close",
				"flag needs-you", "changed", "notify needs-you",
			},
			state: "needs-you",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, o := range []string{"@attention", OptGoesOn, OptClosing, OptAfterTurn} {
				s.MustTmux(t, "set-option", "-pu", "-t", p1, o)
			}
			for o := range slices.Chunk(tc.setup, 2) {
				s.MustTmux(t, "set-option", "-p", "-t", p1, o[0], o[1])
			}
			var got []string
			c := &Core{
				Tmux:    noRender{s.Client},
				Now:     func() time.Time { return time.UnixMilli(1) }, // a closing mark of 1 is young
				Notify:  func(_ string, st State) { got = append(got, "notify "+st.String()) },
				Changed: func(context.Context) { got = append(got, "changed") },
				Close:   func(string) { got = append(got, "close") },
				OnFlag:  func(f FlagChange) { got = append(got, "flag "+f.To) },
			}
			if err := tc.act(c); !errors.Is(err, errRender) {
				t.Errorf("error = %v, want the render's", err)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("side effects = %q, want %q", got, tc.want)
			}
			if st := s.Display(t, p1, "#{@attention}"); st != tc.state {
				t.Errorf("flag = %q, want %q", st, tc.state)
			}
		})
	}
}

// Each field Core.read reads holds what tmux keeps for it, and EventFormat
// keeps sep intact in info.
func TestReadFields(t *testing.T) {
	t.Parallel()
	s, p1, _ := panes(t)
	ctx := context.Background()
	s.MustTmux(t, "set-option", "-g", "@color_red", "#112233")
	for opt, v := range map[string]string{
		"@attention":        string(Done),
		"@attention_reason": "reason-a",
		"@attention_failed": "1",
		OptWait:             "chan-a",
		OptGoesOn:           "1",
		OptClosing:          "1000",
		OptAfterTurn:        "after-a",
		OptAfterTurnOwner:   "owner-a",
		"@guard_test":       "open",
	} {
		s.MustTmux(t, "set-option", "-p", "-t", p1, opt, v)
	}
	c := &Core{
		Tmux:         s.Client,
		ChangedGuard: "#{@guard_test}",
		EventFormat:  "a" + sep + "b",
	}
	got, err := c.read(ctx, p1)
	if err != nil {
		t.Fatal(err)
	}
	if got.st != Done || got.reason != "reason-a" ||
		!got.lk.failed || !got.lk.goesOn ||
		got.wait != "chan-a" || !got.closing ||
		got.afterTurn != "after-a" || got.afterTurnOwner != "owner-a" ||
		!got.panels || got.col.NeedsYou != "#112233" || got.info != "a"+sep+"b" {
		t.Errorf("read = %+v", got)
	}
	s.MustTmux(t, "set-option", "-pu", "-t", p1, "@guard_test")
	got, err = c.read(ctx, p1)
	if err != nil {
		t.Fatal(err)
	}
	if got.panels {
		t.Errorf("panels = true with empty ChangedGuard, want false")
	}
}

// Each field Core.Sweep reads from a scan row reaches its consumer, and
// EventFormat keeps sep intact in FlagChange.Info.
func TestSweepFields(t *testing.T) {
	t.Parallel()
	s, p1, _ := panes(t)
	ctx := context.Background()
	wantPID, err := strconv.Atoi(s.Display(t, p1, "#{pane_pid}"))
	if err != nil {
		t.Fatal(err)
	}
	for opt, v := range map[string]string{
		"@attention":        string(Done),
		"@attention_owner":  "fakeagent",
		"@attention_failed": "1",
		OptGoesOn:           "1",
		OptWait:             "chan-s",
		OptClosing:          "1000",
	} {
		s.MustTmux(t, "set-option", "-p", "-t", p1, opt, v)
	}
	sig := &signals{Tmux: s.Client, channel: "chan-s"}
	var gotPID int
	var gotOwner string
	var gotFlag FlagChange
	var closed string
	c := &Core{
		Tmux:        sig,
		Now:         func() time.Time { return time.UnixMilli(1000) },
		EventFormat: "x" + sep + "y",
		OwnerRuns: func(pid int, owner string) bool {
			gotPID, gotOwner = pid, owner
			return false
		},
		OnFlag: func(fc FlagChange) { gotFlag = fc },
		Close:  func(pane string) { closed = pane },
	}
	dropped, err := c.Sweep(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !dropped {
		t.Fatal("Sweep dropped = false, want true")
	}
	if gotPID != wantPID || gotOwner != "fakeagent" {
		t.Errorf("OwnerRuns(%d, %q), want (%d, %q)", gotPID, gotOwner, wantPID, "fakeagent")
	}
	if sig.n != 1 {
		t.Errorf("signals = %d, want 1", sig.n)
	}
	if closed != p1 {
		t.Errorf("closed = %q, want %q", closed, p1)
	}
	if gotFlag.Pane != p1 || gotFlag.From != "failed" || gotFlag.To != "idle" ||
		!gotFlag.Swept || gotFlag.Info != "x"+sep+"y" {
		t.Errorf("OnFlag = %+v", gotFlag)
	}
}

// killOnTmux intercepts tmux calls to close a pane mid-settle.
type killOnTmux struct {
	Tmux
	onOutput func(out string, args []string) string
	onRun    func(args []string)
}

func (k *killOnTmux) Output(ctx context.Context, args ...string) (string, error) {
	out, err := k.Tmux.Output(ctx, args...)
	if err == nil && k.onOutput != nil {
		out = k.onOutput(out, args)
	}
	return out, err
}

func (k *killOnTmux) Run(ctx context.Context, args ...string) (string, error) {
	if k.onRun != nil {
		k.onRun(args)
	}
	return k.Tmux.Run(ctx, args...)
}

// A pane that closes during settle (between write and scan, between scan and
// render, or during a sweep's roll-up) must not abort the global
// @attention_status update.
func TestSettleUpdatesStatusWhenPaneCloses(t *testing.T) {
	t.Parallel()
	const wantStatus = "#[fg=#89b4fa]● 1  #[fg=#7f849c]│"
	ctx := context.Background()

	t.Run("gone before scan", func(t *testing.T) {
		t.Parallel()
		s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
		p1 := s.Display(t, "proj-a:0.0", "#{pane_id}")
		p2 := s.MustTmux(t, "new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "proj-a")
		base := &Core{Tmux: s.Client}
		if _, _, err := base.Set(ctx, p1, Flag{State: Done}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := base.Set(ctx, p2, Flag{State: Working}); err != nil {
			t.Fatal(err)
		}
		killed := false
		c := &Core{
			Tmux: &killOnTmux{
				Tmux: s.Client,
				onOutput: func(out string, args []string) string {
					if killed || !slices.Contains(args, "list-panes") {
						return out
					}
					killed = true
					s.MustTmux(t, "kill-pane", "-t", p1)
					var kept []string
					for l := range strings.SplitSeq(out, "\n") {
						if !strings.HasPrefix(l, scanPane+sep+p1+sep) {
							kept = append(kept, l)
						}
					}
					return strings.Join(kept, "\n")
				},
			},
		}
		if err := c.Clear(ctx, p1); err != nil {
			t.Fatalf("Clear = %v, want nil", err)
		}
		if got := s.Display(t, p2, "#{@attention_status}"); got != wantStatus {
			t.Errorf("@attention_status = %q, want %q", got, wantStatus)
		}
	})

	t.Run("gone before render", func(t *testing.T) {
		t.Parallel()
		s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
		p1 := s.Display(t, "proj-a:0.0", "#{pane_id}")
		p2 := s.MustTmux(t, "new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "proj-a")
		base := &Core{Tmux: s.Client}
		if _, _, err := base.Set(ctx, p1, Flag{State: Done}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := base.Set(ctx, p2, Flag{State: Working}); err != nil {
			t.Fatal(err)
		}
		killed := false
		c := &Core{
			Tmux: &killOnTmux{
				Tmux: s.Client,
				onRun: func(args []string) {
					if !killed && slices.Contains(args, "@attention_status") {
						killed = true
						s.MustTmux(t, "kill-pane", "-t", p1)
					}
				},
			},
		}
		if err := c.Clear(ctx, p1); err != nil {
			t.Fatalf("Clear = %v, want nil", err)
		}
		if got := s.Display(t, p2, "#{@attention_status}"); got != wantStatus {
			t.Errorf("@attention_status = %q, want %q", got, wantStatus)
		}
	})

	t.Run("gone before sweep rollUp", func(t *testing.T) {
		t.Parallel()
		s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
		p1 := s.Display(t, "proj-a:0.0", "#{pane_id}")
		p2 := s.MustTmux(t, "new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "proj-a")
		p3 := s.MustTmux(t, "new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "proj-a")
		base := &Core{Tmux: s.Client}
		if _, _, err := base.Set(ctx, p1, Flag{State: Done}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := base.Set(ctx, p2, Flag{State: Working}); err != nil {
			t.Fatal(err)
		}
		// p3 has a dead owner so settle's sweep drops it and enters the dropped branch.
		s.MustTmux(t, "set-option", "-p", "-t", p3, "@attention", "done", ";",
			"set-option", "-p", "-t", p3, "@attention_owner", "fakeagent")
		killed := false
		c := &Core{
			Tmux: s.Client,
			OnFlag: func(fc FlagChange) {
				if !killed && fc.Swept && fc.Pane == p3 {
					killed = true
					s.MustTmux(t, "kill-pane", "-t", p1)
				}
			},
		}
		if err := c.Clear(ctx, p1); err != nil {
			t.Fatalf("Clear = %v, want nil", err)
		}
		if got := s.Display(t, p2, "#{@attention_status}"); got != wantStatus {
			t.Errorf("@attention_status = %q, want %q", got, wantStatus)
		}
	})
}

// failSet refuses Set's write call for a given state.
type failSet struct {
	Tmux
	state State
	err   error
}

func (f failSet) Output(ctx context.Context, args ...string) (string, error) {
	if slices.Contains(args, "@attention") && slices.Contains(args, string(f.state)) {
		return "", f.err
	}
	return f.Tmux.Output(ctx, args...)
}

// Deferred flags (OptAfterTurn, OptUnread) stay stored when Set fails, and
// are unset in the same command once Set writes them.
func TestDeferredFlagKeptWhenSetFails(t *testing.T) {
	t.Parallel()
	s, p1, _ := panes(t)
	ctx := context.Background()
	errWrite := errors.New("write refused")

	t.Run("afterTurn on Set Done", func(t *testing.T) {
		s.MustTmux(t, "set-option", "-p", "-t", p1, "@attention", "working", ";",
			"set-option", "-p", "-t", p1, OptAfterTurn, "orphaned", ";",
			"set-option", "-p", "-t", p1, OptAfterTurnOwner, "sh")
		failing := &Core{Tmux: failSet{Tmux: s.Client, state: NeedsYou, err: errWrite}}
		if _, _, err := failing.Set(ctx, p1, Flag{State: Done}); !errors.Is(err, errWrite) {
			t.Fatalf("Set(Done) = %v, want %v", err, errWrite)
		}
		if got := s.Display(t, p1, "#{"+OptAfterTurn+"}|#{"+OptAfterTurnOwner+"}"); got != "orphaned|sh" {
			t.Fatalf("after failed afterTurn: opts = %q, want %q", got, "orphaned|sh")
		}
		ok := &Core{Tmux: s.Client}
		if err := ok.Clear(ctx, p1); err != nil {
			t.Fatalf("Clear retry = %v", err)
		}
		if got := s.Display(t, p1, "#{@attention}|#{@attention_reason}|#{@attention_owner}|#{"+OptAfterTurn+"}|#{"+OptAfterTurnOwner+"}"); got != "needs-you|orphaned|sh||" {
			t.Errorf("after retry = %q, want %q", got, "needs-you|orphaned|sh||")
		}
	})

	t.Run("afterTurn on Clear", func(t *testing.T) {
		s.MustTmux(t, "set-option", "-p", "-t", p1, "@attention", "working", ";",
			"set-option", "-p", "-t", p1, OptAfterTurn, "asks", ";",
			"set-option", "-p", "-t", p1, OptAfterTurnOwner, "sh")
		failing := &Core{Tmux: failSet{Tmux: s.Client, state: NeedsYou, err: errWrite}}
		if err := failing.Clear(ctx, p1); !errors.Is(err, errWrite) {
			t.Fatalf("Clear = %v, want %v", err, errWrite)
		}
		if got := s.Display(t, p1, "#{"+OptAfterTurn+"}|#{"+OptAfterTurnOwner+"}"); got != "asks|sh" {
			t.Fatalf("after failed afterTurn: opts = %q, want %q", got, "asks|sh")
		}
	})

	t.Run("RestoreUnread", func(t *testing.T) {
		s.MustTmux(t, "set-option", "-pu", "-t", p1, "@attention", ";",
			"set-option", "-pu", "-t", p1, OptAfterTurn, ";",
			"set-option", "-pu", "-t", p1, OptAfterTurnOwner, ";",
			"set-option", "-p", "-t", p1, OptUnread, "1700000000000 n asks")
		failing := &Core{Tmux: failSet{Tmux: s.Client, state: NeedsYou, err: errWrite}}
		if _, _, ok, err := failing.RestoreUnread(ctx, p1, "sh"); ok || !errors.Is(err, errWrite) {
			t.Fatalf("RestoreUnread = ok=%v err=%v, want false, %v", ok, err, errWrite)
		}
		if got := s.Display(t, p1, "#{"+OptUnread+"}"); got != "1700000000000 n asks" {
			t.Fatalf("after failed RestoreUnread: %s = %q, want kept", OptUnread, got)
		}
		okCore := &Core{Tmux: s.Client}
		st, reason, ok, err := okCore.RestoreUnread(ctx, p1, "sh")
		if err != nil || !ok || st != NeedsYou || reason != "asks" {
			t.Fatalf("RestoreUnread retry = %q %q %v %v, want needs-you asks true nil", st, reason, ok, err)
		}
		if got := s.Display(t, p1, "#{@attention}|#{@attention_reason}|#{"+OptUnread+"}"); got != "needs-you|asks|" {
			t.Errorf("after RestoreUnread retry = %q, want %q", got, "needs-you|asks|")
		}
	})

	t.Run("RestoreUnread drops inapplicable unread", func(t *testing.T) {
		s.MustTmux(t, "set-option", "-p", "-t", p1, "@attention", "working", ";",
			"set-option", "-p", "-t", p1, OptUnread, "1700000000000 0 done reason")
		okCore := &Core{Tmux: s.Client}
		st, reason, ok, err := okCore.RestoreUnread(ctx, p1, "sh")
		if err != nil || ok || st != "" || reason != "" {
			t.Fatalf("RestoreUnread on working = %q %q %v %v, want empty false nil", st, reason, ok, err)
		}
		if got := s.Display(t, p1, "#{"+OptUnread+"}"); got != "" {
			t.Errorf("%s = %q, want unset", OptUnread, got)
		}
	})
}

// refreshes notes the clients that each successful tmux call redraws, and
// lists a client that is gone first in every scan when gone is set.
type refreshes struct {
	Tmux
	gone  string
	calls [][]string
}

func (r *refreshes) Output(ctx context.Context, args ...string) (string, error) {
	out, err := r.Tmux.Output(ctx, args...)
	if r.gone != "" && slices.Contains(args, "list-clients") {
		out = scanClient + sep + r.gone + "\n" + out
	}
	return out, err
}

func (r *refreshes) Run(ctx context.Context, args ...string) (string, error) {
	out, err := r.Tmux.Run(ctx, args...)
	var names []string
	for _, cmd := range tmux.Commands(args) {
		if cmd[0] == "refresh-client" {
			names = append(names, cmd[len(cmd)-1])
		}
	}
	if err == nil && len(names) > 0 {
		r.calls = append(r.calls, names)
	}
	return out, err
}

// A flag change redraws every client in one tmux call; a client that
// detached since the scan does not keep the others from their redraw.
func TestFlagRedrawsEveryClient(t *testing.T) {
	t.Parallel()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	pane := s.Display(t, "proj-a:0.0", "#{pane_id}")
	s.Attach(t, "proj-a", 80, 24)
	s.Attach(t, "proj-a", 80, 24)
	names := strings.Split(s.MustTmux(t, "list-clients", "-F", "#{client_name}"), "\n")
	if len(names) != 2 {
		t.Fatalf("clients = %q, want 2", names)
	}
	for _, tc := range []struct {
		name, gone string
		state      State
		want       [][]string
	}{
		{"all attached", "", Working, [][]string{names}},
		{"one detached", "/dev/pts/gone", Done, [][]string{names[:1], names[1:]}},
	} {
		r := &refreshes{Tmux: s.Client, gone: tc.gone}
		if _, _, err := (&Core{Tmux: r}).Set(context.Background(), pane, Flag{State: tc.state}); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if !slices.EqualFunc(r.calls, tc.want, slices.Equal) {
			t.Errorf("%s: clients redrawn per call = %q, want %q", tc.name, r.calls, tc.want)
		}
	}
}
