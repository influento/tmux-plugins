package cli

import (
	"bytes"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
)

// TestSendAfterSlowStart: the time send --start waits for the agent does not
// count for the delivery of the prompt.
func TestSendAfterSlowStart(t *testing.T) {
	t.Parallel()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	dir := t.TempDir()
	stub := filepath.Join(dir, "agy")
	if err := os.Symlink("/bin/bash", stub); err != nil {
		t.Fatal(err)
	}
	caller := s.MustTmux(t, "new-window", "-d", "-t", "proj-a:", "-n", "own-a", "-P", "-F", "#{pane_id}", stub, "-c", "read -r _")
	s.MustTmux(t, "set-option", "-p", "-t", caller, "@agent", "agy")
	s.MustTmux(t, "set-option", "-p", "-t", caller, "@agent_session", "sess-1")
	tmuxtest.WaitFor(t, 5*time.Second, "the caller's agent", func() bool {
		return s.Display(t, caller, "#{pane_current_command}") == "agy"
	})

	// The launcher's stand-in: an agent that is ready, and works, so send
	// holds the prompt and returns.
	launcher := filepath.Join(dir, "launcher")
	script := `#!/usr/bin/env bash
exec ` + stub + ` -c '
tmux set-option -p -t "$TMUX_PANE" @agent agy
tmux set-option -p -t "$TMUX_PANE" @agent_session sess-2
tmux set-option -p -t "$TMUX_PANE" @attention working
tmux wait-for -S "$TMUX_AGENT_START"
read -r _'
`
	if err := os.WriteFile(launcher, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	env := map[string]string{
		"TMUX":            s.Socket + "," + s.Display(t, caller, "#{pid}") + ",0",
		"TMUX_PANE":       caller,
		"XDG_RUNTIME_DIR": s.RuntimeDir,
		"XDG_STATE_HOME":  s.StateHome,
		"HOME":            s.Home,
	}
	// The process's first Notify starts the runtime's signal goroutine, which
	// must not belong to the bubble.
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	signal.Stop(sig)

	// The bubble's clock moves only in these sleeps, not while tmux answers.
	// Two looks at TMUX_PANE are in the start, within startWait; the two
	// after it bring the whole past commandTimeout.
	const look = 8 * time.Second
	synctest.Test(t, func(t *testing.T) {
		var errb bytes.Buffer
		a := newApp("test", io.Discard, &errb, func(k string) string { return env[k] })
		a.getenv = func(k string) string {
			if k == "TMUX_PANE" {
				time.Sleep(look)
			}
			return env[k]
		}
		a.self = launcher
		a.tmux, a.core.Tmux, a.env.Tmux = s.Client, s.Client, s.Client
		begin := time.Now()
		if err := a.sendCommand([]string{"--start", "kid-x", "hello"}, strings.NewReader("")); err != nil {
			t.Fatalf("send --start after a slow start: %v", err)
		}
		if took := time.Since(begin); took <= commandTimeout {
			t.Fatalf("the send took %s; the test needs more than %s", took, commandTimeout)
		}
		if !strings.Contains(errb.String(), "held") {
			t.Errorf("stderr = %q, want the prompt held", errb.String())
		}
	})
	if got := s.Display(t, "kid-x", "#{@agent_prompt_held}"); got != "1" {
		t.Errorf("prompts held for the started agent = %q, want 1", got)
	}
}
