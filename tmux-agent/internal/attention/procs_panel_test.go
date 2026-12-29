package attention

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
)

var testANSI = regexp.MustCompile("\x1b\\[[0-9;]*m")

func stripANSI(s string) string { return testANSI.ReplaceAllString(s, "") }

func TestPanelProcesses(t *testing.T) {
	t.Parallel()
	rows := []Row{
		{
			Rank: 2, Pane: "%1", Window: "proj-a", WindowID: "@1",
			Session: "main", SessionID: "$0", Target: "main:0.0",
			Agent: "claude", IsAgent: true, State: string(Working), Age: "5m",
			Box: "agent-100.scope",
			Procs: []BoxProc{
				{PID: 104, Command: "node dev.js", Cwd: "/work/proj-a", Age: "3m"},
				{PID: 105, Command: "esbuild --watch", Cwd: "/work/proj-a", Age: "3m"},
			},
		},
	}
	detached := []DetachedBox{
		{
			Box: "agent-200.scope", Commands: []string{"sway", "swaybg"},
			Window: "proj-a", WindowID: "@1", Cwd: "/work/proj-a", Age: "2h",
			Procs: []BoxProc{
				{PID: 201, Command: "sway --config /tmp/c", Cwd: "/work/proj-a", Age: "2h"},
				{PID: 202, Command: "swaybg -o HEADLESS-1", Cwd: "/work/proj-a", Age: "2h"},
			},
		},
		{
			Box: "agent-300.scope", Commands: []string{"adb"},
			Window: "old-win", WindowID: "@99", Cwd: "/work/phone", Age: "1d",
			Procs: []BoxProc{
				{PID: 301, Command: "adb fork-server", Cwd: "/work/phone", Age: "1d"},
			},
		},
	}

	for _, view := range []View{TreeView, StateView} {
		t.Run(string(view), func(t *testing.T) {
			t.Parallel()
			p := Panel{View: view, Width: 39, Current: "main", Detached: detached}
			got := RenderPickRows(rows, []string{"main"}, p)

			// Find the live agent row.
			var agentRow *PickRow
			var detachedLabel bool
			var detRows []PickRow
			for i := range got {
				if got[i].Key == "%1" {
					agentRow = &got[i]
				}
				if got[i].Label == "detached" {
					detachedLabel = true
				}
				if strings.HasPrefix(got[i].Key, "box:") {
					detRows = append(detRows, got[i])
				}
			}
			if agentRow == nil {
				t.Fatalf("live agent row not found in %v", view)
			}
			closed := stripANSI(agentRow.Display())
			if !strings.Contains(closed, ProcGlyph+" 2") {
				t.Errorf("closed agent row = %q, want %q", closed, ProcGlyph+" 2")
			}
			if strings.Contains(closed, "node dev.js") {
				t.Errorf("closed agent row should not list processes: %q", closed)
			}
			if agentRow.Give != "agent-100.scope" {
				t.Errorf("agentRow.Give = %q, want agent-100.scope", agentRow.Give)
			}

			agentRow.Open = true
			opened := stripANSI(agentRow.Display())
			if !strings.Contains(opened, ProcGlyph+" node dev.js") || !strings.Contains(opened, ProcGlyph+" esbuild") {
				t.Errorf("open agent row = %q, want both processes listed", opened)
			}

			if !detachedLabel {
				t.Errorf("missing detached group label in %v", view)
			}
			if len(detRows) != 2 {
				t.Fatalf("got %d detached rows, want 2", len(detRows))
			}

			// First detached box's source window @1 still exists -> Target jumps to =main:0.
			d0 := detRows[0]
			if d0.Target != "=main:0" {
				t.Errorf("d0.Target = %q, want =main:0", d0.Target)
			}
			if d0.Kill != "box:agent-200.scope" || d0.Give != "box:agent-200.scope" {
				t.Errorf("d0 Kill=%q Give=%q, want box:agent-200.scope", d0.Kill, d0.Give)
			}
			d0Closed := stripANSI(d0.Display())
			if !strings.Contains(d0Closed, "sway, swaybg") || !strings.Contains(d0Closed, "proj-a") || !strings.Contains(d0Closed, "2h") {
				t.Errorf("d0 closed = %q, want commands, source window, age", d0Closed)
			}
			d0.Open = true
			d0Open := stripANSI(d0.Display())
			if !strings.Contains(d0Open, "sway --config") || !strings.Contains(d0Open, "swaybg") {
				t.Errorf("d0 open = %q, want process details", d0Open)
			}

			// Second detached box's source window @99 is gone -> Target is box:agent-300.scope.
			d1 := detRows[1]
			if d1.Target != "box:agent-300.scope" {
				t.Errorf("d1.Target = %q, want box:agent-300.scope", d1.Target)
			}
		})
	}
}

// Every group of the panel shows a folder below the home folder from ~.
func TestPanelShortensHome(t *testing.T) {
	t.Parallel()
	rows := []Row{{
		Rank: 2, Pane: "%1", Window: "alpha", WindowID: "@1",
		Session: "proj-a", SessionID: "$0", Target: "proj-a:0.0",
		Agent: "claude", IsAgent: true, State: string(Working), Cwd: "/home/user/agent",
		Box:   "agent-100.scope",
		Procs: []BoxProc{{PID: 104, Command: "serve", Cwd: "/home/user/live"}},
	}}
	for _, view := range Views {
		t.Run(string(view), func(t *testing.T) {
			got := RenderPickRows(rows, []string{"proj-a"}, Panel{
				View: view, Width: 39, Home: "/home/user",
				Detached: []DetachedBox{{
					Box: "agent-200.scope", Commands: []string{"serve"}, Window: "beta",
					Procs: []BoxProc{{PID: 201, Command: "serve", Cwd: "/home/user/detached"}},
				}},
				Schedules: []PanelSchedule{{ID: "s1", Agent: "claude", Window: "gamma", Dir: "/home/user/sched"}},
			})
			var shown strings.Builder
			for _, r := range got {
				r.Open = true
				shown.WriteString(stripANSI(r.Display()) + "\n")
			}
			for _, want := range []string{"~/agent", "serve ~/live", "serve ~/detached", "starts in ~/sched"} {
				if !strings.Contains(shown.String(), want) {
					t.Errorf("the open rows do not show %q:\n%s", want, shown.String())
				}
			}
		})
	}
}

// PickRowsNext gives the rows the user's home folder.
func TestPickRowsNextShortensHome(t *testing.T) {
	t.Parallel()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home folder:", err)
	}
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	cmd := s.Display(t, "proj-a:0", "#{pane_current_command}")
	s.MustTmux(t, "set-option", "-p", "-t", "proj-a:0", "@agent", cmd)
	s.MustTmux(t, "set-option", "-p", "-t", "proj-a:0", "@agent_cwd", filepath.Join(home, "proj-cwd"))
	rows, _, err := (&Core{Tmux: s.Client}).PickRowsNext(context.Background(), Panel{View: TreeView, Width: 39})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(rows, func(r PickRow) bool { return strings.Contains(stripANSI(r.Display()), "~/proj-cwd") }) {
		t.Errorf("no row shows ~/proj-cwd: %+v", rows)
	}
}

func TestPickRowsNextCallsBoxesOnce(t *testing.T) {
	t.Parallel()
	tmuxtest.Require(t, "tmux")
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	pane := s.MustTmux(t, "display-message", "-p", "-t", "=proj-a:", "#{pane_id}")
	cmd := s.MustTmux(t, "display-message", "-p", "-t", pane, "#{pane_current_command}")
	s.MustTmux(t, "set-option", "-p", "-t", pane, "@agent", cmd)
	s.MustTmux(t, "set-option", "-p", "-t", pane, OptBox, "agent-100.scope")

	var calls int
	c := &Core{
		Tmux: s.Client,
		Boxes: func(context.Context, int64) (map[string][]BoxProc, []DetachedBox) {
			calls++
			return map[string][]BoxProc{
				"agent-100.scope": {{PID: 104, Command: "node dev.js", Age: "3m"}},
			}, []DetachedBox{
				{Box: "agent-200.scope", Commands: []string{"adb"}, Age: "1h"},
			}
		},
	}

	got, _, err := c.PickRowsNext(context.Background(), Panel{View: TreeView, Width: 39, Current: "proj-a"})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("Boxes called %d times, want 1", calls)
	}
	var sawLive, sawDetached bool
	for _, r := range got {
		if r.Key == pane && strings.Contains(stripANSI(r.Display()), ProcGlyph+" 1") {
			sawLive = true
		}
		if r.Key == "box:agent-200.scope" {
			sawDetached = true
		}
	}
	if !sawLive {
		t.Errorf("live box process count missing from pane row %s", pane)
	}
	if !sawDetached {
		t.Errorf("detached box row missing from PickRowsNext output")
	}
}
