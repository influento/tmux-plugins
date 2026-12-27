package cli

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// TestRunWatchWorkerLongLineDoesNotHang: a stdout line over the 256 KiB
// scanner limit logs the scanner error, terminates the child instead of
// deadlocking on cmd.Wait, and cleans up the job.
func TestRunWatchWorkerLongLineDoesNotHang(t *testing.T) {
	t.Parallel()
	stateHome := t.TempDir()
	runtimeDir := t.TempDir()
	env := map[string]string{
		"XDG_STATE_HOME":  stateHome,
		"XDG_RUNTIME_DIR": runtimeDir,
		"HOME":            t.TempDir(),
	}
	a := newApp("test", io.Discard, io.Discard, func(k string) string { return env[k] })

	j := store.ManagedJob{
		ID:      "j-longline",
		Kind:    agent.JobKindWatch,
		Command: []string{"sh", "-c", `head -c 350000 /dev/zero | tr '\0' 'a'; sleep 60`},
		Cwd:     t.TempDir(),
	}
	if err := a.env.Store.SaveJob(j); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	done := make(chan error, 1)
	go func() { done <- a.runWatchWorker(ctx, j) }()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("runWatchWorker: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("runWatchWorker hung on a line exceeding the scanner limit")
	}

	if _, ok, err := a.env.Store.LoadJob(j.ID); err != nil {
		t.Fatalf("LoadJob: %v", err)
	} else if ok {
		t.Fatalf("job %s still present in store after scanner error", j.ID)
	}

	logData, err := os.ReadFile(a.logPath)
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	if !strings.Contains(string(logData), "job j-longline: read stdout:") || !strings.Contains(string(logData), "token too long") {
		t.Fatalf("log = %q, want scanner token-too-long error for j-longline", string(logData))
	}
}

// TestRunWatchWorkerCancelDuringDelivery: cancelling sigCtx while
// deliverPrompt is waiting for a receipt aborts delivery promptly instead of
// blocking until receiptWait/promptDeliverTimeout expires.
func TestRunWatchWorkerCancelDuringDelivery(t *testing.T) {
	t.Parallel()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	caller := s.Display(t, "proj-a:0.0", "#{pane_id}")
	claude := filepath.Join(t.TempDir(), "claude")
	if err := os.Symlink("/bin/bash", claude); err != nil {
		t.Fatal(err)
	}
	// A fake claude pane that draws an idle prompt and never sends a
	// UserPromptSubmit hook, so deliverPrompt blocks in receipt().
	pane := s.MustTmux(t, "new-window", "-d", "-t", "proj-a:", "-P", "-F", "#{pane_id}",
		claude, "-c", `printf '──────\r\n❯\r\n──────\r\n'; while read -r _; do :; done`)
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

	j := store.ManagedJob{
		ID:      "j-cancel",
		Kind:    agent.JobKindWatch,
		Pane:    pane,
		Command: []string{"sh", "-c", "echo event-one; sleep 60"},
		Cwd:     s.Home,
	}
	if err := a.env.Store.SaveJob(j); err != nil {
		t.Fatal(err)
	}

	sigCtx, cancelSig := context.WithCancel(t.Context())
	defer cancelSig()

	done := make(chan error, 1)
	go func() { done <- a.runWatchWorker(sigCtx, j) }()

	// Wait until deliverPrompt has claimed the pane and entered typing/receipt.
	tmuxtest.WaitFor(t, 5*time.Second, "pane claimed as working", func() bool {
		return s.Display(t, pane, "#{@attention}") == string(attention.Working)
	})

	start := time.Now()
	cancelSig()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("runWatchWorker: %v", err)
		}
	case <-time.After(4 * time.Second):
		t.Fatalf("runWatchWorker did not exit promptly after sigCtx cancel (waited %s)", time.Since(start))
	}

	if _, ok, err := a.env.Store.LoadJob(j.ID); err != nil {
		t.Fatalf("LoadJob: %v", err)
	} else if ok {
		t.Fatalf("job %s still present in store after cancel", j.ID)
	}
	if got := s.Display(t, pane, "#{@attention}"); got != "" {
		t.Errorf("pane @attention after cancel = %q, want none", got)
	}
}
