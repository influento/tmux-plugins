package contract

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
)

// An agent's row shows its model on line one, in its effort's colour,
// from the theme's palette, dim for another effort. The main branch
// takes no line of its own; another branch does.
func TestModelColumn(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	pane := e.startChat(t, "agent-a", sessionA)
	e.MustTmux(t, "set", "-g", "@color_overlay1", "#090909")
	for i, name := range []string{"overlay0", "overlay2", "yellow", "peach", "red"} {
		e.MustTmux(t, "set", "-g", "@color_"+name, fmt.Sprintf("#0%[1]d0%[1]d0%[1]d", i+1))
	}
	// row is the agent's row, with its colours.
	row := func(t *testing.T) string {
		t.Helper()
		out, stderr, code := e.tmuxAgent(t, "pick-rows", "--fzf")
		if code != 0 {
			t.Fatalf("pick-rows: exit %d, %s", code, stderr)
		}
		for l := range strings.SplitSeq(out, "\x00") {
			if f := strings.Split(l, "\t"); len(f) >= 3 && strings.Contains(f[2], "agent-a") {
				return f[2]
			}
		}
		t.Fatalf("no row of agent-a in\n%q", out)
		return ""
	}
	// model has the agent make a model call, which its watcher sees, and
	// waits for the row to show name in the colour.
	model := func(t *testing.T, id, effort, colour, name string) {
		t.Helper()
		call := fmt.Sprintf(`{"type":"assistant","isSidechain":false,"effort":%q,"message":{"model":%q,"usage":{"input_tokens":1,"output_tokens":1}}}`, effort, id)
		f, err := os.OpenFile(filepath.Join(e.dir, "agent-a.transcript"), os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, err = fmt.Fprintln(f, call)
		if err := errors.Join(err, f.Close()); err != nil {
			t.Fatal(err)
		}
		want := "\x1b[38;2;" + colour + name
		tmuxtest.WaitFor(t, 5*time.Second, id+" "+effort+" as "+want, func() bool { return strings.Contains(row(t), want) })
	}
	for i, effort := range []string{"low", "medium", "high", "xhigh", "max"} {
		model(t, "claude-opus-5-5", effort, fmt.Sprintf("%d;%d;%dm", i+1, i+1, i+1), "opus")
	}
	model(t, "claude-sonnet-5-5", "other", "9;9;9m", "sonnet")
	model(t, "claude-haiku-5-5", "", "9;9;9m", "haiku")
	e.MustTmux(t, "set", "-g", "@color_yellow", "#0a0b0c")
	model(t, "claude-fable-5-2", "high", "10;11;12m", "fable")

	for _, c := range []struct {
		branch, worktree string
		lines            int
	}{{"main", "", 1}, {"master", "", 1}, {"topic", "", 2}, {"main", "1", 2}} {
		args := []string{"report", "--pane", pane, "--source", "demo", "--token", "branch=" + c.branch}
		text := "⎇ " + c.branch
		if c.worktree != "" {
			text += " wt"
			args = append(args, "--token", "worktree=1")
		}
		if _, stderr, code := e.tmuxAgent(t, append(args, "--text", text)...); code != 0 {
			t.Fatalf("report: exit %d, %s", code, stderr)
		}
		if got := row(t); strings.Count(got, "\n")+1 != c.lines {
			t.Errorf("%s: row %q, want %d lines", text, got, c.lines)
		}
	}
}
