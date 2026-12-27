package cli

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux"
)

const (
	// callTimeout bounds each tmux and tmux-agent call.
	callTimeout = 5 * time.Second
	// labelSource is the tmux-agent source of the wait's label.
	labelSource = "jobgate"
	// labelMax is the longest label text tmux-agent report takes
	// (attention.MaxLabelText); it refuses a longer one.
	labelMax = 64
)

// report sets or clears the wait's label on the agent's pane through
// tmux-agent. Without a pane or tmux-agent it shows nothing.
func (a *App) report(id, pane string, args ...string) bool {
	if pane == "" {
		return false
	}
	path, err := exec.LookPath("tmux-agent")
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	argv := append([]string{"report", "--source", labelSource, "--pane", pane}, args...)
	if out, err := exec.CommandContext(ctx, path, argv...).CombinedOutput(); err != nil {
		a.fail(id, "tmux-agent report", fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out))))
		return false
	}
	return true
}

// fit cuts s to at most n characters, its last one an ellipsis.
func fit(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// name is what a wait behind this job calls it: its tmux window's name,
// else its command's.
func (a *App) name(cmd []string) string {
	if pane := a.Getenv("TMUX_PANE"); pane != "" && a.Getenv("TMUX") != "" {
		c := &tmux.Client{Timeout: callTimeout}
		if n, err := c.Display(context.Background(), pane, "#{window_name}"); err == nil && n != "" {
			return n
		}
	}
	return filepath.Base(cmd[0])
}
