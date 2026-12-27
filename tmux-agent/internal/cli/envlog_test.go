package cli

import (
	"bytes"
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
			a := newApp(io.Discard, io.Discard, func(k string) string { return env[k] })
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

// A panic during hook or statusline setup (before apply runs) is recovered,
// logged, and exits 0 so PreToolUse is never blocked by exit 2.
func TestFromAgentRecoversSetupPanic(t *testing.T) {
	for _, tc := range []struct {
		name     string
		cmd      string
		panicKey string
	}{
		{name: "hook before newApp", cmd: "hook", panicKey: "XDG_STATE_HOME"},
		{name: "hook inside newApp", cmd: "hook", panicKey: "TMUX_PANE"},
		{name: "statusline inside newApp", cmd: "statusline", panicKey: "TMUX_PANE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := t.TempDir()
			t.Setenv("XDG_STATE_HOME", state)
			env := map[string]string{"XDG_STATE_HOME": state, "XDG_RUNTIME_DIR": t.TempDir()}
			getenv := func(k string) string {
				if k == tc.panicKey {
					panic("setup boom")
				}
				return env[k]
			}
			var out, errb bytes.Buffer
			code := runFromAgent(tc.cmd, []string{"claude"}, strings.NewReader("{}"), &out, &errb, getenv)
			if code != 0 {
				t.Errorf("exit = %d, want 0", code)
			}
			if out.Len() != 0 {
				t.Errorf("stdout = %q, want none", out.String())
			}
			if !strings.Contains(errb.String(), "panic: setup boom") {
				t.Errorf("stderr = %q, want panic message", errb.String())
			}
			data, err := os.ReadFile(filepath.Join(state, "tmux-agent", "log"))
			if err != nil {
				t.Fatalf("read log: %v", err)
			}
			if !strings.Contains(string(data), tc.cmd+" panic: setup boom\n") {
				t.Errorf("log = %q, want panic entry", data)
			}
		})
	}
}
