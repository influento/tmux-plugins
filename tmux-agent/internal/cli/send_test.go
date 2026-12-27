package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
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

// TestTypingFails: a prompt whose typing fails leaves its pane as free as
// it was, with a label, also when a wait came with it.
func TestTypingFails(t *testing.T) {
	t.Parallel()
	cases := map[string]func(a *app, pane string) error{
		"send --wait": func(a *app, pane string) error {
			return a.sendCommand([]string{"--wait", pane, "hello"}, strings.NewReader(""))
		},
		"a job's text": func(a *app, pane string) error {
			return a.deliverPrompt(t.Context(), pane, "job:1", "hello")
		},
		"a schedule's prompt": func(a *app, pane string) error {
			sc := store.Schedule{ID: "s1", Agent: "claude", Session: "sess-1", Text: "hello", Due: 1}
			if err := a.env.Store.SaveSchedule(sc); err != nil {
				return err
			}
			return a.giveSchedule(t.Context(), sc, true)
		},
	}
	for name, deliver := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
			caller := s.Display(t, "proj-a:0.0", "#{pane_id}")
			claude := filepath.Join(t.TempDir(), "claude")
			if err := os.Symlink("/bin/bash", claude); err != nil {
				t.Fatal(err)
			}
			pane := s.MustTmux(t, "new-window", "-d", "-t", "proj-a:", "-P", "-F", "#{pane_id}",
				claude, "-c", `printf '──────\r\n❯\r\n──────\r\n'; read -r _`)
			s.WaitForContent(t, pane, "❯")
			s.MustTmux(t, "set-option", "-p", "-t", pane, "@agent", "claude")
			s.MustTmux(t, "set-option", "-p", "-t", pane, "@agent_session", "sess-1")

			env := map[string]string{
				"TMUX":            s.Socket + "," + s.Display(t, caller, "#{pid}") + ",0",
				"TMUX_PANE":       caller,
				"XDG_RUNTIME_DIR": s.RuntimeDir,
				"XDG_STATE_HOME":  s.StateHome,
				"HOME":            s.Home,
			}
			a := newApp("test", io.Discard, io.Discard, func(k string) string { return env[k] })
			a.tmux, a.core.Tmux, a.env.Tmux = s.Client, s.Client, s.Client

			var claimed atomic.Value // the pane's flag as the typing starts
			s.Relay(t, func(c tmuxtest.Sent) bool {
				if !slices.Contains(c.Args, "paste-buffer") {
					return true
				}
				flag, _ := s.Client.Display(t.Context(), pane, "#{@attention}")
				claimed.Store(flag)
				// The wait's channel is on the pane, and the paste fails.
				if i := slices.Index(c.Args, attention.OptWait); i >= 0 {
					_, _ = s.Client.Run(t.Context(), "set-option", "-p", "-t", pane, attention.OptWait, c.Args[i+1])
				}
				return false
			})
			if err := deliver(a, pane); err == nil {
				t.Fatal("no error, though the typing failed")
			}
			if claimed.Load() != string(attention.Working) {
				t.Fatalf("the pane's flag was %v as the typing started, want working", claimed.Load())
			}
			if got := s.Display(t, pane, "#{@attention}"); got != "" {
				t.Errorf("the pane's flag is %q, want none", got)
			}
			if got := s.Display(t, pane, "#{"+attention.OptWait+"}"); got != "" {
				t.Errorf("the pane still has the wait's channel %q", got)
			}
			if got := s.Display(t, pane, "#{@labels}"); !strings.Contains(got, "prompt not submitted") {
				t.Errorf("the pane's labels are %q, want one of the failed prompt", got)
			}
		})
	}
}

// muteAgent is an agent whose transcript never gets an answer.
type muteAgent struct{ agent.Agent }

func (muteAgent) Answers(string, int) []agent.Answer { return nil }

// TestAnswerWaitEnds: the look for an answer ends with the wait's time, or
// after answerWait when the wait has longer.
func TestAnswerWaitEnds(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name          string
		timeout, took time.Duration
		code          int
	}{
		{name: "the wait's time is over", timeout: 250 * time.Millisecond, took: 250 * time.Millisecond, code: 1},
		{name: "no answer comes", timeout: time.Minute, took: answerWait, code: exitNoAnswer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), tc.timeout)
				defer cancel()
				a := &app{reg: agent.NewRegistry(muteAgent{agent.Generic("mute")})}
				begin := time.Now()
				_, err := a.answerSince(ctx, agent.AgentPane{Pane: "%1", Agent: "mute"}, begin)
				if ce, ok := errors.AsType[*codeError](err); !ok || ce.code != tc.code {
					t.Errorf("error %v, want one with exit code %d", err, tc.code)
				}
				if took := time.Since(begin); took < tc.took || took > tc.took+answerPoll {
					t.Errorf("the look took %v, want %v and at most one more poll", took, tc.took)
				}
			})
		})
	}
}
