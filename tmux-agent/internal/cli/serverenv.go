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

// serverVarsOf holds the $TMUX whose server's serverVars a process has.
const serverVarsOf = "TMUX_AGENT_VARS_OF"

// serverVarsFor are the variables that give a child process the serverVars
// of getenv, a serverEnv's result, with no read of its own.
func serverVarsFor(getenv func(string) string) []string {
	vars := []string{serverVarsOf + "=" + getenv("TMUX")}
	for _, k := range serverVars {
		vars = append(vars, k+"="+getenv(k))
	}
	return vars
}

// serverEnvTimeout bounds the read of the server's environment.
const serverEnvTimeout = 2 * time.Second

// serverEnv is getenv with serverVars as the global environment of the
// tmux server in $TMUX has them (unset where it has none), so every run
// on one server shares one lock, one watcher per pane and one set of held
// prompts, also a run from a shell that exported other folders. Outside
// tmux, or when the server does not answer, it is getenv; so it is below a
// panel, which gave its processes these variables (serverVarsFor): the read
// waits while tmux is busy with a move, and a move runs several of them.
func serverEnv(ctx context.Context, c *tmux.Client, getenv func(string) string) func(string) string {
	if getenv("TMUX") == "" || getenv(serverVarsOf) == getenv("TMUX") {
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
