package cli

import (
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
)

// labelServer is a tmux server with windows proj-a and proj-b, and a
// tmux-agent that records its calls.
func labelServer(t *testing.T) (srv *tmuxtest.Server, paneA, paneB string) {
	t.Helper()
	sb := sandbox(t)
	sb.Stub(t, "tmux-agent", tmuxtest.StubScript)
	srv = tmuxtest.StartIn(t, sb, tmuxtest.Options{})
	paneA = srv.MustTmux(t, "new-window", "-d", "-n", "proj-a", "-P", "-F", "#{pane_id}")
	paneB = srv.MustTmux(t, "new-window", "-d", "-n", "proj-b", "-P", "-F", "#{pane_id}")
	return srv, paneA, paneB
}

// reports are the tmux-agent report calls for pane, each as one line.
func reports(srv *tmuxtest.Server, pane string) []string {
	var out []string
	for _, c := range srv.Calls("tmux-agent") {
		if slices.Contains(c.Args, pane) {
			out = append(out, strings.Join(c.Args, " "))
		}
	}
	return out
}

func TestWaitShowsLabel(t *testing.T) {
	t.Parallel()
	srv, paneA, paneB := labelServer(t)
	began := srv.Dir + "/began"
	ex := startCmd(t, srv.Command(t, paneA, "jobgate", "run", "--exclusive", "--", "sh", "-c", "touch "+began+"; sleep 1"))
	tmuxtest.WaitFor(t, 3*time.Second, "the exclusive command", exists(began))
	h := startCmd(t, srv.Command(t, paneB, "jobgate", "run", "--", "true"))
	h.wait(t, 5*time.Second)
	ex.wait(t, 5*time.Second)
	got := reports(srv, paneB)
	want := []string{
		"report --source jobgate --pane " + paneB + " --text waiting for resources: proj-a runs exclusive --ttl 31m0s",
		"report --source jobgate --pane " + paneB + " --clear",
	}
	if !slices.Equal(got, want) {
		t.Errorf("tmux-agent calls:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestCancelledWaitClearsLabel(t *testing.T) {
	t.Parallel()
	srv, paneA, paneB := labelServer(t)
	began := srv.Dir + "/began"
	startCmd(t, srv.Command(t, paneA, "jobgate", "run", "--exclusive", "--", "sh", "-c", "touch "+began+"; sleep 30"))
	tmuxtest.WaitFor(t, 3*time.Second, "the exclusive command", exists(began))
	h := startCmd(t, srv.Command(t, paneB, "jobgate", "run", "--", "true"))
	tmuxtest.WaitFor(t, 3*time.Second, "the wait's label", func() bool { return len(reports(srv, paneB)) == 1 })
	if err := h.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if _, code := h.wait(t, 5*time.Second); code != 128+int(syscall.SIGTERM) {
		t.Errorf("exit %d, want %d", code, 128+int(syscall.SIGTERM))
	}
	got := reports(srv, paneB)
	if len(got) != 2 || !strings.HasSuffix(got[1], " --clear") {
		t.Errorf("tmux-agent calls:\n%s\nwant the label set, then cleared", strings.Join(got, "\n"))
	}
}

// tmux-agent report refuses a label text past 64 characters, so a wait
// behind a window with a long name still shows within them.
func TestLongWaitLabelFits(t *testing.T) {
	t.Parallel()
	srv, paneA, paneB := labelServer(t)
	srv.MustTmux(t, "rename-window", "-t", paneA, "tmux-plugins-claude-with-a-long-name")
	began := srv.Dir + "/began"
	ex := startCmd(t, srv.Command(t, paneA, "jobgate", "run", "--exclusive", "--", "sh", "-c", "touch "+began+"; sleep 1"))
	tmuxtest.WaitFor(t, 3*time.Second, "the exclusive command", exists(began))
	startCmd(t, srv.Command(t, paneB, "jobgate", "run", "--", "true")).wait(t, 5*time.Second)
	ex.wait(t, 5*time.Second)
	var text string
	for _, c := range srv.Calls("tmux-agent") {
		if i := slices.Index(c.Args, "--text"); i >= 0 && slices.Contains(c.Args, paneB) {
			text = c.Args[i+1]
		}
	}
	if n := utf8.RuneCountInString(text); n == 0 || n > 64 || !strings.HasPrefix(text, "waiting for resources: tmux-plugins-claude") {
		t.Errorf("label text %q (%d characters); want the wait within 64", text, n)
	}
}
