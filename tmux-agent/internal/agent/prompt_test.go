package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
)

// PaneNow and AgentPanes evaluate Moving against Env.Now rather than
// wall-clock time, matching Env.busy.
func TestAgentPaneMovingUsesEnvNow(t *testing.T) {
	t.Parallel()
	self, err := readProc(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2020, 1, 1, 12, 0, 0, 0, time.UTC)
	deadline := base.Add(time.Minute).UnixMilli()

	movePath := filepath.Join(t.TempDir(), moveFile)
	moveBytes, err := json.Marshal(move{
		Version:  moveVersion,
		Step:     moveTyped,
		Deadline: deadline,
		Pid:      os.Getpid(),
		Start:    self.start,
		Old:      "s-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := writeFile(movePath, moveBytes); err != nil {
		t.Fatal(err)
	}

	keepBytes, err := json.Marshal(keep{
		Kind:     keepWarm,
		Step:     keepIsTyped,
		Deadline: deadline,
		Pid:      os.Getpid(),
		Start:    self.start,
		Session:  "s-1",
	})
	if err != nil {
		t.Fatal(err)
	}

	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	pane := s.Display(t, "proj-a:0.0", "#{pane_id}")
	s.MustTmux(t, "set-option", "-p", "-t", pane, optAgent, "fakeagent",
		";", "set-option", "-p", "-t", pane, optSession, "s-1")

	now := base
	e := &Env{Tmux: s.Client, Now: func() time.Time { return now }}

	for _, tc := range []struct {
		name string
		opt  string
		val  string
	}{
		{"move", OptMove, movePath},
		{"keep", OptKeep, string(keepBytes)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s.MustTmux(t, "set-option", "-pu", "-t", pane, OptMove,
				";", "set-option", "-pu", "-t", pane, OptKeep,
				";", "set-option", "-p", "-t", pane, tc.opt, tc.val)

			now = base
			p, ok, err := e.PaneNow(context.Background(), pane)
			if err != nil || !ok {
				t.Fatalf("PaneNow before deadline: ok=%v err=%v", ok, err)
			}
			if !p.Moving {
				t.Errorf("PaneNow before deadline: Moving = false, want true")
			}
			ps, err := e.AgentPanes(context.Background())
			if err != nil || len(ps) != 1 {
				t.Fatalf("AgentPanes before deadline: len=%d err=%v", len(ps), err)
			}
			if !ps[0].Moving {
				t.Errorf("AgentPanes before deadline: Moving = false, want true")
			}

			now = base.Add(time.Minute)
			p, ok, err = e.PaneNow(context.Background(), pane)
			if err != nil || !ok {
				t.Fatalf("PaneNow at deadline: ok=%v err=%v", ok, err)
			}
			if p.Moving {
				t.Errorf("PaneNow at deadline: Moving = true, want false")
			}
			ps, err = e.AgentPanes(context.Background())
			if err != nil || len(ps) != 1 {
				t.Fatalf("AgentPanes at deadline: len=%d err=%v", len(ps), err)
			}
			if ps[0].Moving {
				t.Errorf("AgentPanes at deadline: Moving = true, want false")
			}
		})
	}
}
