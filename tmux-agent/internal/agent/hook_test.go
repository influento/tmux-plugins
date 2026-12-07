package agent

import (
	"context"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
)

// A decision pending on one tool stays when another tool, run beside it,
// finishes; it goes when its own tool finishes, or when any tool or turn
// starts, since the agent then went on.
func TestWorkingKeepsAPendingDecision(t *testing.T) {
	for _, c := range []struct {
		name string
		ev   Event
		want attention.State
	}{
		{"another tool finished", Event{Kind: Working, Tool: "k2", ToolEnd: true}, attention.NeedsYou},
		{"its own tool finished", Event{Kind: Working, Tool: "k1", ToolEnd: true}, attention.Working},
		{"a tool started", Event{Kind: Working, Tool: "k2"}, attention.Working},
		{"a turn started", Event{Kind: Working}, attention.Working},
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
			if err := e.Apply(ctx, a, Event{Kind: NeedsInput, Tool: "k1", Reason: "Bash(make)"}); err != nil {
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
	ev Event
	ok bool
}

func (a emptyReplyAgent) ReadHook([]byte) (Event, bool, error) { return a.ev, a.ok, nil }
func (emptyReplyAgent) EmptyReply(Event) []byte                { return []byte("{}") }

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

type apiRenamerAgent struct {
	Generic
	ev      Event
	renamed []string
}

func (a *apiRenamerAgent) ReadHook([]byte) (Event, bool, error) { return a.ev, true, nil }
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
		ev:      Event{Kind: SessionStart, SessionID: "11111111-2222-4333-8444-555555555555"},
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
	a.ev = Event{Kind: Working, SessionID: "11111111-2222-4333-8444-555555555555"}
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
