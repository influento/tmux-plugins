package cli

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Every command's agent layer writes its errors to the log, and what
// explains them only with TMUX_AGENT_DEBUG set.
func TestEnvLogs(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, debug string
		wantDebug   bool
	}{
		{name: "errors alone"},
		{name: "with TMUX_AGENT_DEBUG", debug: "1", wantDebug: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			state := t.TempDir()
			env := map[string]string{"XDG_STATE_HOME": state, "XDG_RUNTIME_DIR": t.TempDir(), "TMUX_AGENT_DEBUG": tc.debug}
			a := newApp("test", io.Discard, io.Discard, func(k string) string { return env[k] })
			if a.env.Log == nil || a.env.Debug == nil {
				t.Fatal("newApp left the agent layer without a log")
			}
			a.env.Log("an %s", "error")
			a.env.Debug("a %s", "detail")
			data, err := os.ReadFile(filepath.Join(state, "tmux-agent", "log"))
			if err != nil {
				t.Fatal(err)
			}
			if got := string(data); !strings.Contains(got, " an error\n") || strings.Contains(got, " a detail\n") != tc.wantDebug {
				t.Errorf("log = %q, want the error, and the detail: %v", got, tc.wantDebug)
			}
		})
	}
}
