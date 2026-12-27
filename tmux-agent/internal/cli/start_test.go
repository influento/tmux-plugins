package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux"
	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

func newStartTestApp(t *testing.T, s *tmuxtest.Server, caller string) *app {
	t.Helper()
	server := s.Display(t, caller, "#{pid}")
	getenv := func(k string) string {
		return map[string]string{
			"TMUX":            s.Socket + "," + server + ",0",
			"TMUX_PANE":       caller,
			"XDG_RUNTIME_DIR": s.RuntimeDir,
			"XDG_STATE_HOME":  s.StateHome,
			"HOME":            s.Home,
		}[k]
	}
	var out, errb bytes.Buffer
	a := newApp("test", &out, &errb, getenv)
	a.tmux = s.Client
	a.core.Tmux = s.Client
	a.env.Tmux = s.Client
	a.side.Tmux = s.Client
	// Keep any window that openWindow starts alive until it is explicitly
	// closed, so cleanup tests prove startAgent closed the window itself.
	holder := filepath.Join(t.TempDir(), "hold.sh")
	if err := os.WriteFile(holder, []byte("#!/bin/sh\nexec sleep 60\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	a.self = holder
	return a
}

func TestStartAgentValidationDoesNotOrphanTask(t *testing.T) {
	t.Parallel()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	caller := s.Display(t, "proj-a:0.0", "#{pane_id}")
	a := newStartTestApp(t, s, caller)

	wantNoTasks := func(t *testing.T) {
		t.Helper()
		tasks, err := a.env.Store.Tasks()
		if err != nil {
			t.Fatalf("Store.Tasks: %v", err)
		}
		if len(tasks) != 0 {
			t.Fatalf("orphan tasks persisted: %+v", tasks)
		}
	}

	t.Run("bad repo", func(t *testing.T) {
		_, err := a.startAgent(t.Context(), startOpts{
			agent: "fakeagent",
			repo:  "no-such-repo",
			bind:  true,
			task:  store.Task{Source: "tool-a", ID: "t-repo", Title: "repo"},
		}, 5*time.Second)
		var ce *codeError
		if !errors.As(err, &ce) || ce.code != exitNoRepo {
			t.Fatalf("err = %v, want exit code %d", err, exitNoRepo)
		}
		wantNoTasks(t)
	})

	t.Run("bad cwd", func(t *testing.T) {
		_, err := a.startAgent(t.Context(), startOpts{
			agent: "fakeagent",
			cwd:   filepath.Join(s.Home, "no-such-dir"),
			bind:  true,
			task:  store.Task{Source: "tool-a", ID: "t-cwd", Title: "cwd"},
		}, 5*time.Second)
		if err == nil {
			t.Fatal("expected error for nonexistent cwd")
		}
		wantNoTasks(t)
	})

	t.Run("agent name in use", func(t *testing.T) {
		s.MustTmux(t, "set-option", "-p", "-t", caller, agent.OptName, "taken-agent")
		t.Cleanup(func() {
			s.MustTmux(t, "set-option", "-pu", "-t", caller, agent.OptName)
		})
		_, err := a.startAgent(t.Context(), startOpts{
			agent: "fakeagent",
			name:  "taken-agent",
			cwd:   s.Home,
			bind:  true,
			task:  store.Task{Source: "tool-a", ID: "t-agent", Title: "agent"},
		}, 5*time.Second)
		var ce *codeError
		if !errors.As(err, &ce) || ce.code != exitNameInUse {
			t.Fatalf("err = %v, want exit code %d", err, exitNameInUse)
		}
		wantNoTasks(t)
	})

	t.Run("existing window joins task", func(t *testing.T) {
		pane := s.MustTmux(t, "new-window", "-d", "-P", "-F", "#{pane_id}", "-n", "existing-win")
		_, err := a.startAgent(t.Context(), startOpts{
			agent: "fakeagent",
			name:  "existing-win",
			cwd:   s.Home,
			bind:  true,
			task:  store.Task{Source: "tool-a", ID: "t-existing", Title: "existing"},
		}, 5*time.Second)
		var ce *codeError
		if !errors.As(err, &ce) || ce.code != exitNameInUse {
			t.Fatalf("err = %v, want exit code %d", err, exitNameInUse)
		}
		if got := s.MustTmux(t, "show-options", "-pqv", "-t", pane, attention.OptTask); got != "tool-a/t-existing" {
			t.Errorf("@agent_task = %q, want %q", got, "tool-a/t-existing")
		}
		if _, ok, err := a.env.Store.LoadTask("tool-a", "t-existing"); err != nil || !ok {
			t.Errorf("LoadTask = (%v, %v), want task open", ok, err)
		}
	})
}

// A window's name is no tmux format: it shows as it was given, from start
// and from a schedule that starts a new agent.
func TestStartAgentNameIsNoFormat(t *testing.T) {
	t.Parallel()
	const name = "c#S"
	for _, tc := range []struct {
		name string
		open func(t *testing.T, a *app, dir string) error
	}{
		{"start", func(t *testing.T, a *app, dir string) error {
			t.Helper()
			_, err := a.startAgent(t.Context(), startOpts{agent: "fakeagent", name: name, cwd: dir, noOwner: true}, 5*time.Second)
			return err
		}},
		{"schedule", func(t *testing.T, a *app, dir string) error {
			t.Helper()
			_, err := a.openFor(t.Context(), store.Schedule{ID: "sc-1", Agent: "fakeagent", Window: name, Dir: dir})
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
			a := newStartTestApp(t, s, s.Display(t, "proj-a:0.0", "#{pane_id}"))
			// It ends start's wait, then keeps the window open.
			holder := "#!/bin/sh\ntmux wait-for -S \"$" + agent.StartEnv + "\"\nexec sleep 60\n"
			if err := os.WriteFile(a.self, []byte(holder), 0o700); err != nil {
				t.Fatal(err)
			}
			// No launcher runs, so the agent counts as ended: only the
			// window matters here.
			err := tc.open(t, a, s.Home)
			ws, listErr := a.windows(t.Context())
			if listErr != nil {
				t.Fatal(listErr)
			}
			if len(ws) != 2 || ws[1].name != name {
				t.Errorf("windows = %+v, want a second one named %q (opening it: %v)", ws, name, err)
			}
		})
	}
}

func TestStartAgentPostOpenFailureClosesWindow(t *testing.T) {
	t.Parallel()

	windowCount := func(t *testing.T, a *app) int {
		t.Helper()
		ws, err := a.windows(t.Context())
		if err != nil {
			t.Fatalf("windows: %v", err)
		}
		return len(ws)
	}

	t.Run("MarkScheduled failure", func(t *testing.T) {
		t.Parallel()
		s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
		caller := s.Display(t, "proj-a:0.0", "#{pane_id}")
		a := newStartTestApp(t, s, caller)
		a.env.Tmux = &tmux.Client{Socket: filepath.Join(t.TempDir(), "no-server")}

		before := windowCount(t, a)
		_, err := a.startAgent(t.Context(), startOpts{
			agent:    "fakeagent",
			name:     "sched-fail",
			cwd:      s.Home,
			noOwner:  true,
			numbered: true,
			schedule: "sc-1",
		}, 5*time.Second)
		if err == nil {
			t.Fatal("expected MarkScheduled error")
		}
		if got := windowCount(t, a); got != before {
			t.Errorf("window count = %d, want %d (newly opened window should be closed)", got, before)
		}
	})

	t.Run("openTask failure", func(t *testing.T) {
		t.Parallel()
		s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
		caller := s.Display(t, "proj-a:0.0", "#{pane_id}")
		a := newStartTestApp(t, s, caller)
		// Block tasks/tool-a with a regular file so SaveTask fails after openWindow.
		tasksDir := filepath.Join(s.StateHome, "tmux-agent", "tasks")
		if err := os.MkdirAll(tasksDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tasksDir, "tool-a"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}

		before := windowCount(t, a)
		_, err := a.startAgent(t.Context(), startOpts{
			agent:   "fakeagent",
			name:    "open-task-fail",
			cwd:     s.Home,
			noOwner: true,
			bind:    true,
			task:    store.Task{Source: "tool-a", ID: "t-1", Title: "one"},
		}, 5*time.Second)
		if err == nil {
			t.Fatal("expected openTask error")
		}
		if got := windowCount(t, a); got != before {
			t.Errorf("window count = %d, want %d (newly opened window should be closed)", got, before)
		}
	})

	t.Run("BindTask failure rolls back new task and closes window", func(t *testing.T) {
		t.Parallel()
		s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
		caller := s.Display(t, "proj-a:0.0", "#{pane_id}")
		a := newStartTestApp(t, s, caller)
		a.env.Tmux = &tmux.Client{Socket: filepath.Join(t.TempDir(), "no-server")}

		before := windowCount(t, a)
		_, err := a.startAgent(t.Context(), startOpts{
			agent:    "fakeagent",
			name:     "bind-new-fail",
			cwd:      s.Home,
			noOwner:  true,
			numbered: true,
			bind:     true,
			task:     store.Task{Source: "tool-a", ID: "t-new", Title: "new"},
		}, 5*time.Second)
		if err == nil {
			t.Fatal("expected BindTask error")
		}
		if got := windowCount(t, a); got != before {
			t.Errorf("window count = %d, want %d (newly opened window should be closed)", got, before)
		}
		if _, ok, err := a.env.Store.LoadTask("tool-a", "t-new"); err != nil || ok {
			t.Errorf("LoadTask = (%v, %v), want newly created task removed", ok, err)
		}
	})

	t.Run("BindTask failure keeps existing task and closes window", func(t *testing.T) {
		t.Parallel()
		s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
		caller := s.Display(t, "proj-a:0.0", "#{pane_id}")
		a := newStartTestApp(t, s, caller)
		if err := a.env.Store.SaveTask(store.Task{Source: "tool-a", ID: "t-old", Title: "old"}); err != nil {
			t.Fatal(err)
		}
		a.env.Tmux = &tmux.Client{Socket: filepath.Join(t.TempDir(), "no-server")}

		before := windowCount(t, a)
		_, err := a.startAgent(t.Context(), startOpts{
			agent:    "fakeagent",
			name:     "bind-old-fail",
			cwd:      s.Home,
			noOwner:  true,
			numbered: true,
			bind:     true,
			task:     store.Task{Source: "tool-a", ID: "t-old", Title: "old"},
		}, 5*time.Second)
		if err == nil {
			t.Fatal("expected BindTask error")
		}
		if got := windowCount(t, a); got != before {
			t.Errorf("window count = %d, want %d (newly opened window should be closed)", got, before)
		}
		if _, ok, err := a.env.Store.LoadTask("tool-a", "t-old"); err != nil || !ok {
			t.Errorf("LoadTask = (%v, %v), want pre-existing task kept", ok, err)
		}
	})
}

func TestCloseLinkedOrGroupedWindow(t *testing.T) {
	t.Parallel()
	type setup struct {
		name string
		make func(t *testing.T, s *tmuxtest.Server) (caller, paneID, winID string, keep []string)
	}
	setups := []setup{
		{
			name: "group",
			make: func(t *testing.T, s *tmuxtest.Server) (string, string, string, []string) {
				t.Helper()
				caller := s.Display(t, "proj-a:0.0", "#{pane_id}")
				otherWin := s.Display(t, "proj-a:0.0", "#{window_id}")
				paneID := s.MustTmux(t, "new-window", "-d", "-P", "-F", "#{pane_id}", "-n", "win-a")
				winID := s.Display(t, paneID, "#{window_id}")
				s.MustTmux(t, "new-session", "-d", "-t", "proj-a", "-s", "proj-b")
				return caller, paneID, winID, []string{"proj-a:" + otherWin, "proj-b:" + otherWin}
			},
		},
		{
			name: "link",
			make: func(t *testing.T, s *tmuxtest.Server) (string, string, string, []string) {
				t.Helper()
				caller := s.Display(t, "proj-a:0.0", "#{pane_id}")
				otherA := s.Display(t, "proj-a:0.0", "#{window_id}")
				paneID := s.MustTmux(t, "new-window", "-d", "-P", "-F", "#{pane_id}", "-n", "win-a")
				winID := s.Display(t, paneID, "#{window_id}")
				otherB := s.MustTmux(t, "new-session", "-d", "-P", "-F", "#{window_id}", "-s", "proj-b")
				s.MustTmux(t, "link-window", "-s", "=proj-a:win-a", "-t", "=proj-b:")
				return caller, paneID, winID, []string{"proj-a:" + otherA, "proj-b:" + otherB}
			},
		},
		{
			name: "group-only-window",
			make: func(t *testing.T, s *tmuxtest.Server) (string, string, string, []string) {
				t.Helper()
				s.MustTmux(t, "rename-window", "-t", "=proj-a:0", "win-a")
				paneID := s.Display(t, "=proj-a:win-a.0", "#{pane_id}")
				winID := s.Display(t, paneID, "#{window_id}")
				caller := s.MustTmux(t, "new-session", "-d", "-P", "-F", "#{pane_id}", "-s", "main")
				mainWin := s.Display(t, caller, "#{window_id}")
				s.MustTmux(t, "new-session", "-d", "-t", "proj-a", "-s", "proj-c")
				return caller, paneID, winID, []string{"main:" + mainWin}
			},
		},
		{
			name: "link-only-window",
			make: func(t *testing.T, s *tmuxtest.Server) (string, string, string, []string) {
				t.Helper()
				s.MustTmux(t, "rename-window", "-t", "=proj-a:0", "win-a")
				paneID := s.Display(t, "=proj-a:win-a.0", "#{pane_id}")
				winID := s.Display(t, paneID, "#{window_id}")
				caller := s.MustTmux(t, "new-session", "-d", "-P", "-F", "#{pane_id}", "-s", "main")
				mainWin := s.Display(t, caller, "#{window_id}")
				otherC := s.MustTmux(t, "new-session", "-d", "-P", "-F", "#{window_id}", "-s", "proj-c")
				s.MustTmux(t, "link-window", "-s", "=proj-a:win-a", "-t", "=proj-c:")
				return caller, paneID, winID, []string{"main:" + mainWin, "proj-c:" + otherC}
			},
		},
	}
	assertAfterClose := func(t *testing.T, s *tmuxtest.Server, winID string, keep []string) {
		t.Helper()
		live := strings.Split(strings.TrimSpace(s.MustTmux(t, "list-windows", "-a", "-F", "#{session_name}:#{window_id}")), "\n")
		for _, entry := range live {
			if strings.HasSuffix(entry, ":"+winID) {
				t.Errorf("window %s still open (%s)", winID, entry)
			}
		}
		for _, want := range keep {
			if !slices.Contains(live, want) {
				t.Errorf("expected %s to survive, live windows = %v", want, live)
			}
		}
	}
	for _, tc := range setups {
		t.Run("close/"+tc.name, func(t *testing.T) {
			t.Parallel()
			s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
			caller, _, winID, keep := tc.make(t, s)
			a := newStartTestApp(t, s, caller)
			if err := a.closeWindows(t.Context(), []string{"--json", "win-a"}); err != nil {
				t.Fatalf("closeWindows: %v", err)
			}
			var got closedJSON
			if err := json.Unmarshal(a.stdout.(*bytes.Buffer).Bytes(), &got); err != nil {
				t.Fatalf("decode closedJSON: %v", err)
			}
			if len(got.Closed) != 1 || got.Closed[0].Window != winID || got.Closed[0].Name != "win-a" {
				t.Fatalf("closed = %+v, want one window %s (win-a)", got.Closed, winID)
			}
			assertAfterClose(t, s, winID, keep)
		})

		t.Run("task-end/"+tc.name, func(t *testing.T) {
			t.Parallel()
			s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
			caller, paneID, winID, keep := tc.make(t, s)
			a := newStartTestApp(t, s, caller)
			task := store.Task{Source: "tool-a", ID: "t-1", Title: "one"}
			if err := a.env.Store.SaveTask(task); err != nil {
				t.Fatalf("SaveTask: %v", err)
			}
			if err := a.env.BindTask(t.Context(), task, []string{paneID}); err != nil {
				t.Fatalf("BindTask: %v", err)
			}
			if bound, err := a.boundPanes(t.Context(), task.Key()); err != nil || len(bound) != 1 {
				t.Fatalf("boundPanes = (%+v, %v), want 1 pane", bound, err)
			}
			code, err := a.taskEnd(t.Context(), []string{"t-1", "--source", "tool-a", "--close", "--json"})
			if err != nil || code != 0 {
				t.Fatalf("taskEnd = (%d, %v), want (0, nil)", code, err)
			}
			var got endedJSON
			if err := json.Unmarshal(a.stdout.(*bytes.Buffer).Bytes(), &got); err != nil {
				t.Fatalf("decode endedJSON: %v", err)
			}
			if len(got.Closed) != 1 || got.Closed[0].Window != winID || got.Closed[0].Name != "win-a" {
				t.Fatalf("closed = %+v, want one window %s (win-a)", got.Closed, winID)
			}
			assertAfterClose(t, s, winID, keep)
		})
	}
}
