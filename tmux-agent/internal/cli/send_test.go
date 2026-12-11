package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
)

// TestSendPrePasteKeys guards that `tmux-agent send` sends Escape before
// pasting into an agy pane (so agy in vim INSERT mode leaves INSERT mode
// before Enter submits, rather than inserting a newline), and does not send
// Escape before pasting into a claude pane.
func TestSendPrePasteKeys(t *testing.T) {
	t.Parallel()

	// box is the agent's empty input box: send holds a prompt to a screen
	// with none.
	cases := []struct {
		agent      string
		box        string
		wantPrefix string
	}{
		{agent: "agy", box: `──────\r\n>\r\n──────\r\n`, wantPrefix: "\x1b\x1b[200~"},
		{agent: "claude", box: `──────\r\n❯\r\n──────\r\n`, wantPrefix: "\x1b[200~"},
	}

	for _, tc := range cases {
		t.Run(tc.agent, func(t *testing.T) {
			t.Parallel()
			s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
			// Caller pane (separate from target pane; send refuses its own pane).
			caller := s.Display(t, "proj-a:0.0", "#{pane_id}")

			dir := t.TempDir()
			outPath := filepath.Join(dir, "pty.bin")
			readyPath := filepath.Join(dir, "ready")
			scriptPath := filepath.Join(dir, "reader.sh")
			binPath := filepath.Join(dir, tc.agent)
			if err := os.Symlink("/bin/bash", binPath); err != nil {
				t.Fatalf("symlink %s: %v", binPath, err)
			}
			// Start a raw-mode PTY reader under the agent's process name so
			// ClaimForPrompt sees a running agent process, and record every byte
			// received up to CR, then set @agent_prompt_got as receipt.
			scriptBody := `stty raw -echo
printf '\033[?2004h'
printf '` + tc.box + `'
touch "$1"
: > "$2"
while :; do
  hex=$(dd bs=1 count=1 2>/dev/null | od -An -tx1 | tr -d ' \n')
  [ -z "$hex" ] && break
  printf "\\x$hex" >> "$2"
  [ "$hex" = "0d" ] && break
done
tmux set-option -p -t "$TMUX_PANE" @agent_prompt_got "$(( $(date +%s%3N) + 1000 )) -"
sleep 5
`
			if err := os.WriteFile(scriptPath, []byte(scriptBody), 0o700); err != nil {
				t.Fatalf("write script: %v", err)
			}

			target := s.MustTmux(t, "new-window", "-d", "-t", "proj-a:", "-n", "win-"+tc.agent, "-P", "-F", "#{pane_id}", binPath, scriptPath, readyPath, outPath)
			tmuxtest.WaitFor(t, 5*time.Second, "pane ready", func() bool {
				_, err := os.Stat(readyPath)
				return err == nil
			})
			s.WaitForContent(t, target, "──────")

			s.MustTmux(t, "set-option", "-p", "-t", target, "@agent", tc.agent)
			s.MustTmux(t, "set-option", "-p", "-t", target, "@agent_session", "sess-1")
			s.MustTmux(t, "set-option", "-p", "-t", target, "@agent_state", string(attention.Done))

			server := s.Display(t, caller, "#{pid}")
			getenv := func(k string) string {
				return map[string]string{
					"TMUX":            s.Socket + "," + server + ",0",
					"TMUX_PANE":       caller,
					"XDG_RUNTIME_DIR": s.RuntimeDir,
					"XDG_STATE_HOME":  s.StateHome,
					"HOME":            s.Home,
				}[k]
			}
			var out, errb bytes.Buffer
			a := newApp("test", &out, &errb, getenv)
			a.tmux = s.Client
			a.core.Tmux = s.Client
			a.env.Tmux = s.Client

			const prompt = "hello from peer"
			if err := a.sendCommand([]string{target, prompt}, strings.NewReader("")); err != nil {
				t.Fatalf("sendCommand: %v (stderr: %s)", err, errb.String())
			}

			gotBytes, err := os.ReadFile(outPath)
			if err != nil {
				t.Fatalf("read pty capture: %v", err)
			}
			want := tc.wantPrefix + prompt + "\x1b[201~\r"
			if string(gotBytes) != want {
				t.Fatalf("pty bytes = %q, want %q", string(gotBytes), want)
			}
		})
	}
}
