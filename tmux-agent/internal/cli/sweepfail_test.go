package cli_test

import (
	"os"
	"strings"
	"testing"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/cli"
)

// failAgentSweep makes tmux refuse the read that the sweep of agents gone
// without a word starts with, the first of the agent sweeps.
func failAgentSweep(t *testing.T, s *tmuxtest.Server) {
	t.Helper()
	s.Relay(t, func(c tmuxtest.Sent) bool {
		return !strings.HasSuffix(c.Args[len(c.Args)-1], "#{pane_current_command}\x1f#{pid}")
	})
}

// A sweep of the agents that fails stops neither the sweeps after it nor
// the command's own work, and the command still reports it. Serial: InPane
// sets the environment.
func TestFailedSweepBlocksNothing(t *testing.T) {
	const flag, counts = "#{@attention}", "#{@attention_status}"
	for _, c := range []struct {
		cmd    string
		format string // what the command's own work changes in the pane
		before string
	}{
		{cmd: "seen", format: flag, before: "done"},
		{cmd: "jump", format: flag, before: "done"},
		{cmd: "status", format: counts, before: "old"},
		{cmd: "list"},
		{cmd: "sweep"},
	} {
		t.Run(c.cmd, func(t *testing.T) {
			s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
			pane := s.Display(t, "proj-a:0.0", "#{pane_id}")
			s.InPane(t, pane)
			var out, errb strings.Builder
			if code := cli.Main("test", []string{"tmux-agent", "flag", "done"}, strings.NewReader(""), &out, &errb); code != 0 {
				t.Fatalf("flag exits %d: %s", code, errb.String())
			}
			// A nested run that is gone: the last agent sweep takes it off.
			s.MustTmux(t, "set-option", "-p", "-t", pane, "@agent", "claude", ";",
				"set-option", "-p", "-t", pane, "@agent_nested", "claude", ";",
				"set-option", "-g", "@attention_status", "old")
			failAgentSweep(t, s)

			out.Reset()
			if code := cli.Main("test", []string{"tmux-agent", c.cmd}, strings.NewReader(""), &out, &errb); code != 1 || errb.Len() == 0 {
				t.Errorf("exits %d with stderr %q, want 1 and the sweep's error", code, errb.String())
			}
			if got := s.Display(t, pane, "#{@agent_nested}"); got != "" {
				t.Errorf("the pane still lists the nested run %q: the later sweeps did not run", got)
			}
			if c.format != "" {
				if got := s.Display(t, pane, c.format); got == c.before {
					t.Errorf("%s is still %q", c.format, got)
				}
			}
			if c.cmd == "list" && !strings.Contains(out.String(), pane) {
				t.Errorf("list prints %q, want the row of %s", out.String(), pane)
			}
		})
	}
}

// The picker opens though a sweep of the agents failed, which only the log
// tells. Serial: InPane sets the environment.
func TestPickAfterAFailedSweep(t *testing.T) {
	tmuxtest.Require(t, "tmux")
	sb := tmuxtest.NewSandbox(t)
	open(t, gatedFzf(t, sb, "=proj-b:"))
	s := tmuxtest.StartIn(t, sb, tmuxtest.Options{Session: "proj-a"})
	s.MustTmux(t, "new-session", "-d", "-s", "proj-b")
	s.Attach(t, "proj-a", 100, 30)
	s.InPane(t, s.Display(t, "proj-a:0.0", "#{pane_id}"))
	t.Setenv("PATH", sb.Bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	failAgentSweep(t, s)

	if err := cli.Pick(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(s.MustTmux(t, "list-clients", "-F", "#{client_session}")); got != "proj-b" {
		t.Errorf("the client is in %q, want the picked proj-b", got)
	}
}
