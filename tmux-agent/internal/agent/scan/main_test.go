package scan

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

func TestMain(m *testing.M) { tmuxtest.Main(m) }

// testConfig is a Config for agents, with a store and a runtime folder of its
// own, while no session runs in a pane.
func testConfig(t *testing.T, agents ...spec.Agent) *Config {
	t.Helper()
	runtimeDir := t.TempDir()
	var mu sync.Mutex
	return &Config{
		Store: &store.Store{Dir: t.TempDir()}, Registry: spec.NewRegistry(agents...),
		Lock:            func(context.Context) func() { mu.Lock(); return mu.Unlock },
		RunningSessions: func(context.Context) (map[string]bool, error) { return map[string]bool{}, nil },
		Now:             time.Now,
		Getenv:          func(k string) string { return map[string]string{"XDG_RUNTIME_DIR": runtimeDir}[k] },
		Logf:            t.Logf,
	}
}
