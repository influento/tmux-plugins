package agent

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/handoff"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/internal/files"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/proc"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
)

// PaneNow and AgentPanes evaluate Moving against Env.Now rather than
// wall-clock time, matching Env.busy.
func TestAgentPaneMovingUsesEnvNow(t *testing.T) {
	t.Parallel()
	self, err := proc.ReadProc(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2020, 1, 1, 12, 0, 0, 0, time.UTC)
	deadline := base.Add(time.Minute).UnixMilli()

	movePath := filepath.Join(t.TempDir(), "move.json")
	moveBytes, err := json.Marshal(map[string]any{"version": 1, "step": "typed", "deadline": deadline, "pid": os.Getpid(), "start": self.Start, "old": "s-1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := files.Write(movePath, moveBytes); err != nil {
		t.Fatal(err)
	}

	keepBytes, err := json.Marshal(map[string]any{"kind": "warm", "step": "typed", "deadline": deadline, "pid": os.Getpid(), "start": self.Start, "session": "s-1"})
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
		{"move", handoff.OptMove, movePath},
		{"keep", handoff.OptKeep, string(keepBytes)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s.MustTmux(t, "set-option", "-pu", "-t", pane, handoff.OptMove,
				";", "set-option", "-pu", "-t", pane, handoff.OptKeep,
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

type countDisplayTmux struct {
	attention.Tmux
	displays int
}

func (c *countDisplayTmux) Output(ctx context.Context, args ...string) (string, error) {
	if len(args) > 0 && args[0] == "display-message" {
		c.displays++
	}
	return c.Tmux.Output(ctx, args...)
}

// ClaimForPrompt reads the pane's live options in one display-message call
// (including attention.OptWait), without separate PaneNow or takesPrompt
// queries.
func TestClaimForPromptSingleDisplayRead(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("gone pane", func(t *testing.T) {
		t.Parallel()
		s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
		pane := s.Display(t, "proj-a:0.0", "#{pane_id}")
		a := apiOnlyIdler{}
		e := newPromptHeldTestEnv(t, s, pane, a)
		counter := &countDisplayTmux{Tmux: s.Client}
		e.Tmux = counter

		_, _, err := e.ClaimForPrompt(ctx, "%9999", Prompt{Text: "hi", From: "peer-a"})
		if !errors.Is(err, ErrNoAgentRuns) {
			t.Fatalf("ClaimForPrompt(gone) err = %v, want ErrNoAgentRuns", err)
		}
		if counter.displays != 1 {
			t.Errorf("display-message calls = %d, want 1", counter.displays)
		}
	})

	sleepBin, err := exec.LookPath("sleep")
	if err != nil {
		t.Fatalf("look up sleep: %v", err)
	}
	for _, tc := range []struct {
		name      string
		opts      map[string]string
		wantClaim PromptClaim
		wantErr   error
	}{
		{
			name: "tasks held without wait claims",
			opts: map[string]string{
				optHeld:           heldTasks,
				attention.OptWait: "",
			},
			wantClaim: PromptClaimed,
		},
		{
			name: "tasks held with wait holds",
			opts: map[string]string{
				optHeld:           heldTasks,
				attention.OptWait: "chan-a",
			},
			wantClaim: PromptHeld,
		},
		{
			name: "closing returns ErrClosing",
			opts: map[string]string{
				attention.OptClosing: "1",
			},
			wantErr: ErrClosing,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			agentBin := filepath.Join(t.TempDir(), "api-idler")
			if err := os.Symlink(sleepBin, agentBin); err != nil {
				t.Fatalf("symlink sleep: %v", err)
			}
			s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
			pane := s.MustTmux(t, "new-window", "-d", "-P", "-F", "#{pane_id}", agentBin+" 600")
			tmuxtest.WaitFor(t, 5*time.Second, "the pane to run api-idler", func() bool {
				return s.Display(t, pane, "#{pane_current_command}") == "api-idler"
			})
			a := apiOnlyIdler{}
			e := newPromptHeldTestEnv(t, s, pane, a)
			opts := map[string]string{
				optAgent:   a.Name(),
				optSession: "sess-1",
				optState:   string(attention.Done),
			}
			maps.Copy(opts, tc.opts)
			if err := e.optsOf(ctx, pane, opts); err != nil {
				t.Fatalf("optsOf: %v", err)
			}

			counter := &countDisplayTmux{Tmux: s.Client}
			e.Tmux = counter

			claim, _, err := e.ClaimForPrompt(ctx, pane, Prompt{Text: "hello", From: "peer-a"})
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("ClaimForPrompt err = %v, want %v", err, tc.wantErr)
			}
			if tc.wantErr == nil && claim != tc.wantClaim {
				t.Fatalf("ClaimForPrompt claim = %v, want %v", claim, tc.wantClaim)
			}
			if counter.displays != 1 {
				t.Errorf("display-message calls = %d, want 1", counter.displays)
			}
		})
	}
}

func TestTookPrompt(t *testing.T) {
	for _, c := range []struct {
		name, got string // got is the text the agent told, "" for none
		want      bool
	}{
		{"same text", "run the tests", true},
		{"white space changed", "run\n the  tests", true},
		{"other text", "draft run the tests", false},
		{"text not told", "", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := make([]string, agentPaneFields)
			f[11] = "1000 " + spec.PromptKey(c.got) // optPromptGot
			p := parseAgentPane(strings.Join(f, "\x1f"), time.UnixMilli(2000))
			if got := p.TookPrompt("run the tests"); got != c.want {
				t.Errorf("TookPrompt = %v, want %v", got, c.want)
			}
		})
	}
	t.Run("no receipt", func(t *testing.T) {
		if (AgentPane{}).TookPrompt("run the tests") {
			t.Error("TookPrompt = true for a pane with no receipt")
		}
	})
}
