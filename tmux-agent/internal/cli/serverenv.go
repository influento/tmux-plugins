package cli

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux"
)

// serverVars are the variables that place tmux-agent's own files: its
// lock, the watchers' sockets, the held prompts, the records and the log.
var serverVars = []string{"HOME", "XDG_STATE_HOME", "XDG_RUNTIME_DIR"}

// serverEnvTimeout bounds the read of the server's environment.
const serverEnvTimeout = 2 * time.Second

// serverEnv is getenv with serverVars as the global environment of the
// tmux server in $TMUX has them (unset where it has none), so every run
// on one server shares one lock, one watcher per pane and one set of held
// prompts, also a run from a shell that exported other folders. Outside
// tmux, or when the server does not answer, it is getenv.
func serverEnv(ctx context.Context, c *tmux.Client, getenv func(string) string) func(string) string {
	if getenv("TMUX") == "" {
		return getenv
	}
	ctx, cancel := context.WithTimeout(ctx, serverEnvTimeout)
	defer cancel()
	out, err := c.Output(ctx, "show-environment", "-g")
	if err != nil {
		return getenv
	}
	server := map[string]string{}
	for line := range strings.Lines(out) {
		if k, v, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "="); ok && slices.Contains(serverVars, k) {
			server[k] = v
		}
	}
	return func(k string) string {
		if slices.Contains(serverVars, k) {
			return server[k]
		}
		return getenv(k)
	}
}
