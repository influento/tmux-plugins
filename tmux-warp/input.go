package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux"
)

const (
	inputTimeout = 10 * time.Second
	// pollInterval is the wait between two reads of an option not yet set.
	pollInterval = 10 * time.Millisecond
)

// Pane-scoped tmux user options used to pass command-prompt input into this
// binary. Scoping to the pane isolates concurrent runs on the same server.
// The query/label is stored via set-option (no shell), so input containing
// shell or tmux metacharacters is stored literally and never executed.
const (
	optQuery = "@warp_query"
	optLabel = "@warp_label"
)

// readOptionValue polls a pane-scoped tmux user option until it is set,
// returning its value. The command-prompt template sets the option on submit;
// until then the option is unset, so we keep polling. If done is non-nil and
// closes before the option is seen (e.g. the user cancelled the prompt with
// Esc), readOptionValue does one final read and returns ok=false if still
// unset. ok is false on timeout or cancellation: ctx bounds each read too, so
// a server that does not answer cannot hold the wait past it. Any other tmux
// failure, such as a server that is gone, is an error at once.
func readOptionValue(ctx context.Context, paneID, name string, done <-chan struct{}) (string, bool, error) {
	var c tmux.Client
	readOnce := func() (string, bool, error) {
		v, set, err := c.Option(ctx, "-p", paneID, name)
		if err != nil {
			if ctx.Err() != nil {
				return "", false, nil
			}
			return "", false, err
		}
		if set {
			v = strings.TrimRight(v, "\n\r")
			debugLogf("readOptionValue: %s=%q", name, v)
			return v, true, nil
		}
		return "", false, nil
	}

	if v, ok, err := readOnce(); err != nil || ok {
		return v, ok, err
	}

	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-done:
			v, ok, err := readOnce()
			if err == nil && !ok {
				debugLogf("readOptionValue: prompt closed without setting %s", name)
			}
			return v, ok, err
		case <-ctx.Done():
			debugLogf("readOptionValue: timeout on %s", name)
			return "", false, nil
		case <-ticker.C:
			if v, ok, err := readOnce(); err != nil || ok {
				return v, ok, err
			}
		}
	}
}

// promptChar spawns a tmux command-prompt -1 and polls for the result.
// Used for label selection after the overlay is rendered. The keypress is stored
// in a pane-scoped tmux option (not run through a shell) and read back.
func promptChar(ctx context.Context, paneID, prompt string) (byte, bool, error) {
	if _, err := tmuxCmd(ctx, "set-option", "-pu", "-t", paneID, optLabel); err != nil { // clear any stale value
		return 0, false, err
	}
	defer func() {
		// The label goes also when ctx ended the prompt.
		if _, err := tmuxCmd(context.WithoutCancel(ctx), "set-option", "-pu", "-t", paneID, optLabel); err != nil {
			debugLogf("clear %s: %v", optLabel, err)
		}
	}()

	debugLogf("promptChar: spawning command-prompt prompt=%q", prompt)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Not through tmuxCmd: without -b, command-prompt holds its client until
	// the prompt is dismissed, and the answer is read by polling below.
	// Omit -t inside the template: command-prompt substitutes %1 anywhere in the
	// template, which would corrupt pane IDs such as %1 or %10. Without -t,
	// set-option -p targets the active pane of the prompt's client.
	// %%% escapes quotation marks and tmux double-quote specials so ' or " does
	// not break the template.
	cmd := exec.CommandContext(ctx, "tmux", "command-prompt", "-1", "-p", prompt, `set-option -p `+optLabel+` "%%%"`)
	if err := cmd.Start(); err != nil {
		return 0, false, fmt.Errorf("command-prompt: %w", err)
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	defer func() {
		cancel()
		<-done
	}()

	s, ok, err := readOptionValue(ctx, paneID, optLabel, done)
	if err != nil || !ok || len(s) == 0 {
		return 0, false, err
	}
	return s[0], true, nil
}

var debugLogger *log.Logger

func initDebugLog() {
	// Off unless explicitly enabled; the log records search queries, so it must
	// not be written by default.
	if os.Getenv("TMUX_WARP_DEBUG") == "" {
		return
	}
	// O_NOFOLLOW, mode 0600, and a per-user path keep another local user from
	// reading our queries or symlinking the log onto one of our files.
	f, err := os.OpenFile(debugLogPath(), os.O_CREATE|os.O_WRONLY|os.O_TRUNC|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return
	}
	debugLogger = log.New(f, "", log.LstdFlags|log.Lmicroseconds)
}

// debugLogPath picks a per-user, non-world-writable location for the debug log.
func debugLogPath() string {
	if p := os.Getenv("TMUX_WARP_LOG"); p != "" {
		return p
	}
	if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
		return filepath.Join(dir, "tmux-warp.log")
	}
	return filepath.Join(os.TempDir(), fmt.Sprintf("tmux-warp-%d.log", os.Getuid()))
}

func debugLogf(format string, args ...any) {
	if debugLogger != nil {
		debugLogger.Printf(format, args...)
	}
}
