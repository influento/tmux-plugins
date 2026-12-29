package agent

import (
	"context"
	"maps"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/proc"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"

	"github.com/influento/tmux-plugins/internal/lockfile"
	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/git"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// The git label follows the agent's folder: set at the session's start,
// read again at each turn end and when the folder changes (a worktree),
// not on every tool call; gone when the session ends.
func TestGitLabelFollowsTheFolder(t *testing.T) {
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a", Command: "exec bash -c 'exec -a fakeagent sleep 600'"})
	pane := s.Display(t, "proj-a:0.0", "#{pane_id}")
	tmuxtest.WaitFor(t, 5*time.Second, "the pane to run fakeagent", func() bool {
		return s.Display(t, pane, "#{pane_current_command}") == "fakeagent"
	})
	heads := map[string]git.Head{
		"/src/proj-a":                  {Branch: "main"},
		"/src/proj-a/.wt/feat-a":       {Branch: "feat-a", Worktree: true},
		"/src/proj-a/.wt/feat-a/inner": {Branch: "feat-a", Worktree: true},
	}
	calls := 0
	e := &Env{
		Tmux: s.Client, Core: &attention.Core{Tmux: s.Client}, Registry: NewRegistry(), Pane: pane,
		Nested: func([]string, int) bool { return false },
		Git: func(_ context.Context, dir string) (git.Head, error) {
			calls++
			if h, ok := heads[dir]; ok {
				return h, nil
			}
			return git.Head{}, git.ErrNotARepo
		},
	}
	ctx := context.Background()
	a := Generic("fakeagent")
	for _, step := range []struct {
		name  string
		ev    spec.Event
		want  string
		calls int
	}{
		{"start", spec.Event{Kind: spec.SessionStart, Cwd: "/src/proj-a"}, "⎇ main", 1},
		{"a tool, same folder", spec.Event{Kind: spec.Working, Cwd: "/src/proj-a"}, "⎇ main", 1},
		{"into a worktree", spec.Event{Kind: spec.Working, Cwd: "/src/proj-a/.wt/feat-a"}, "⎇ feat-a wt", 2},
		{"turn end", spec.Event{Kind: spec.TurnEnd, Cwd: "/src/proj-a/.wt/feat-a"}, "⎇ feat-a wt", 3},
		{"no folder", spec.Event{Kind: spec.Working}, "⎇ feat-a wt", 3},
		{"outside git", spec.Event{Kind: spec.Working, Cwd: "/tmp/scratch"}, "", 4},
		{"back", spec.Event{Kind: spec.TurnEnd, Cwd: "/src/proj-a"}, "⎇ main", 5},
		{"end", spec.Event{Kind: spec.SessionEnd, End: spec.EndExited}, "", 5},
	} {
		if err := e.Apply(ctx, a, step.ev); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		got := ""
		for _, l := range attention.ParseLabels(s.Display(t, pane, "#{@labels}"), 0) {
			if l.Source == GitSource {
				got = l.Shown()
			}
		}
		if got != step.want || calls != step.calls {
			t.Errorf("%s: label %q after %d git calls, want %q after %d", step.name, got, calls, step.want, step.calls)
		}
	}
}

// The label shows commits ahead (↑), behind (↓) and uncommitted changes
// (*) after the branch and wt; tokens give the same to tools.
func TestGitLabelAheadBehindDirty(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		h      git.Head
		text   string
		tokens map[string]string
	}{
		{git.Head{Branch: "main"}, "⎇ main", map[string]string{"branch": "main"}},
		{git.Head{Branch: "main", Ahead: 3}, "⎇ main ↑3", map[string]string{"branch": "main", "ahead": "3"}},
		{git.Head{Branch: "main", Behind: 2}, "⎇ main ↓2", map[string]string{"branch": "main", "behind": "2"}},
		{git.Head{Branch: "main", Dirty: true}, "⎇ main *", map[string]string{"branch": "main", "dirty": "1"}},
		{
			git.Head{Branch: "w-item", Worktree: true, Ahead: 5, Dirty: true},
			"⎇ w-item wt ↑5 *",
			map[string]string{"branch": "w-item", "worktree": "1", "ahead": "5", "dirty": "1"},
		},
		{
			git.Head{Branch: "w-item", Worktree: true, Ahead: 3, Behind: 1, Repo: "proj-a"},
			"⎇ w-item wt ↑3 ↓1",
			map[string]string{"branch": "w-item", "worktree": "1", "ahead": "3", "behind": "1", "repo": "proj-a"},
		},
	} {
		l := gitLabel(c.h)
		if l.Text != c.text || !maps.Equal(l.Tokens, c.tokens) {
			t.Errorf("gitLabel(%+v) = %q %v, want %q %v", c.h, l.Text, l.Tokens, c.text, c.tokens)
		}
	}
}

// An agent that enters a worktree changes its transcript and its folder in
// one event: one tmux call sets both, and the session's record gets both.
func TestPlaceSetsTranscriptAndFolderInOneCall(t *testing.T) {
	t.Parallel()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	pane := s.Display(t, "proj-a:0.0", "#{pane_id}")
	st := &store.Store{Dir: t.TempDir()}
	e := &Env{
		Tmux: s.Client, Core: &attention.Core{Tmux: s.Client}, Registry: NewRegistry(), Pane: pane, Store: st,
		Git: func(context.Context, string) (git.Head, error) { return git.Head{Branch: "feat-a"}, nil },
	}
	a := Generic("fakeagent")
	calls := callsNaming(t, s, "set-option", optTranscript, optCwd)
	ev := spec.Event{Kind: spec.Working, Cwd: "/src/proj-a/.wt/feat-a", Transcript: "/t/new.jsonl"}
	if err := e.place(context.Background(), a, ev, live{cwd: "/src/proj-a", transcript: "/t/old.jsonl"}, "sess-1", nil); err != nil {
		t.Fatal(err)
	}
	if got := calls(); len(got) != 1 {
		t.Errorf("%d tmux calls set the transcript and the folder, want 1:\n%s", len(got), strings.Join(got, "\n"))
	}
	if got, want := s.Display(t, pane, "#{"+optTranscript+"}|#{"+optCwd+"}"), ev.Transcript+"|"+ev.Cwd; got != want {
		t.Errorf("the pane has %q, want %q", got, want)
	}
	rec, _, err := st.Load(a.Name(), "sess-1")
	if err != nil || rec.Transcript != ev.Transcript || rec.Cwd != ev.Cwd {
		t.Errorf("the record has transcript %q and folder %q (%v), want the event's", rec.Transcript, rec.Cwd, err)
	}
}

// callsNaming watches the server's clients from now on. The function it
// returns gives the calls so far of command that name one of opts.
func callsNaming(t *testing.T, s *tmuxtest.Server, command string, opts ...string) func() []string {
	t.Helper()
	var mu sync.Mutex
	var calls []string
	s.Relay(t, func(c tmuxtest.Sent) bool {
		line := strings.Join(c.Args, " ")
		if slices.Contains(c.Args, command) && slices.ContainsFunc(opts, func(o string) bool { return strings.Contains(line, o) }) {
			mu.Lock()
			calls = append(calls, line)
			mu.Unlock()
		}
		return true
	})
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(calls)
	}
}

// unlockedGitEnv is an Env on pane whose git fails the test when it runs
// while the lock is held, then calls during, when not nil. reads counts its
// runs.
func unlockedGitEnv(t *testing.T, s *tmuxtest.Server, a Agent, pane string, during func()) (e *Env, reads *int) {
	t.Helper()
	reads = new(int)
	lock := filepath.Join(s.RuntimeDir, "lock")
	return &Env{
		Tmux: s.Client, Core: &attention.Core{Tmux: s.Client}, Registry: NewRegistry(a), Pane: pane,
		LockPath: lock,
		Getenv: func(k string) string {
			if k == "XDG_RUNTIME_DIR" {
				return s.RuntimeDir
			}
			return ""
		},
		Git: func(ctx context.Context, _ string) (git.Head, error) {
			*reads++
			// Not TryLock: a process another test forks holds a lock let go
			// until its exec. A caller that holds it does so until git ends.
			ctx, cancel := context.WithTimeout(ctx, time.Second)
			defer cancel()
			unlock, err := lockfile.Lock(ctx, lock)
			if err != nil {
				t.Errorf("git read %d ran under the lock: %v", *reads, err)
				return git.Head{}, git.ErrNotARepo
			}
			unlock()
			if during != nil {
				during()
			}
			return git.Head{Branch: "main", Repo: "proj-a"}, nil
		},
	}, reads
}

// namedAgent is a fileAgent that takes a name at its start.
type namedAgent struct{ fileAgent }

func (namedAgent) Named([]string) string                               { return "" }
func (namedAgent) WithName(args []string, _ string) []string           { return args }
func (namedAgent) RenameInput(string) string                           { return "" }
func (namedAgent) Ready(int, string, string, func(string) string) bool { return false }

// Git is slow beside the lock's wait, past which hooks go ahead unlocked:
// the launcher and the sweep read a checkout without the lock.
func TestGitRunsWithoutTheLock(t *testing.T) {
	t.Parallel()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	t.Run("register", func(t *testing.T) {
		pane := s.Display(t, "proj-a:0.0", "#{pane_id}")
		a := namedAgent{}
		e, reads := unlockedGitEnv(t, s, a, pane, nil)
		if got, want := e.register(a, nil, false), "proj-a-"+a.Name(); got != want {
			t.Errorf("name = %q, want %q", got, want)
		}
		if got := s.Display(t, pane, "#{@labels}"); *reads == 0 || !strings.Contains(got, `"branch":"main"`) {
			t.Errorf("after %d reads labels = %q, want branch main", *reads, got)
		}
	})

	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(s.Dir, "fakeagent")
	write(t, bin, sleep+" 600\n")
	for _, tc := range []struct {
		name  string
		moved bool // the pane goes to another folder while git reads
		want  string
	}{
		{name: "sweep", want: `"branch":"main"`},
		{name: "sweep, folder left meanwhile", moved: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := fileAgent{}
			pane := s.MustTmux(t, "new-window", "-d", "-P", "-F", "#{pane_id}", "exec bash -c 'exec -a fakeagent sh "+bin+"'")
			pid, err := strconv.Atoi(s.Display(t, pane, "#{pane_pid}"))
			if err != nil {
				t.Fatal(err)
			}
			tmuxtest.WaitFor(t, 5*time.Second, "the agent", func() bool {
				return proc.FirstAgentBelow(pid, a.ProcessNames(), proc.ProcessTree()) > 0 &&
					s.Display(t, pane, "#{pane_current_command}") == "fakeagent"
			})
			e, reads := unlockedGitEnv(t, s, a, "", func() {
				if tc.moved {
					s.MustTmux(t, "set-option", "-p", "-t", pane, optCwd, "/new")
				}
			})
			if err := e.SweepAgents(t.Context()); err != nil {
				t.Fatal(err)
			}
			got := s.Display(t, pane, "#{@labels}")
			if *reads == 0 || tc.want == "" && got != "" || !strings.Contains(got, tc.want) {
				t.Errorf("after %d reads labels = %q, want %q", *reads, got, tc.want)
			}
		})
	}
}
