package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux"
)

// A failed daemon-reload leaves the reload pending so the next startClock
// retries it even though the unit files on disk already match.
func TestStartClockRetriesFailedReload(t *testing.T) {
	rt := t.TempDir()
	bin := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "systemctl.log")
	failReload := filepath.Join(t.TempDir(), "fail-reload")
	sockFile := filepath.Join(t.TempDir(), "socket")

	writeExec := func(name, script string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeExec("tmux", "#!/bin/sh\ncat '"+sockFile+"'\n")
	writeExec("systemctl", "#!/bin/sh\n"+
		"printf '%s\\n' \"$*\" >> '"+logPath+"'\n"+
		"if [ \"$2\" = daemon-reload ] && [ -e '"+failReload+"' ]; then\n"+
		"  echo 'transient reload error' >&2\n"+
		"  exit 1\n"+
		"fi\n")

	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))

	readCalls := func() []string {
		t.Helper()
		b, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Split(strings.TrimSpace(string(b)), "\n")
	}
	setSocket := func(s string) {
		t.Helper()
		if err := os.WriteFile(sockFile, []byte(s+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	setFailReload := func(fail bool) {
		t.Helper()
		if fail {
			if err := os.WriteFile(failReload, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			return
		}
		if err := os.Remove(failReload); err != nil {
			t.Fatal(err)
		}
	}

	a := &app{
		getenv: func(k string) string {
			if k == "XDG_RUNTIME_DIR" {
				return rt
			}
			return ""
		},
		tmux: &tmux.Client{Timeout: 2 * time.Second},
	}

	// First call: unit files are written, daemon-reload fails.
	setSocket("/run/user/1000/tmux-1000/sock-a")
	setFailReload(true)
	if err := a.startClock(t.Context()); err == nil {
		t.Fatal("startClock succeeded when daemon-reload failed")
	}

	// Second call: unit files already match, but reload must be retried.
	setFailReload(false)
	if err := a.startClock(t.Context()); err != nil {
		t.Fatalf("second startClock: %v", err)
	}

	// Third call: nothing changed and reload succeeded, so reload is skipped.
	if err := a.startClock(t.Context()); err != nil {
		t.Fatalf("third startClock: %v", err)
	}

	// Fourth call: socket path changes and daemon-reload fails.
	setSocket("/run/user/1000/tmux-1000/sock-b")
	setFailReload(true)
	if err := a.startClock(t.Context()); err == nil {
		t.Fatal("startClock succeeded when daemon-reload failed after socket change")
	}

	// Fifth call: socket path matches what is on disk, reload is retried.
	setFailReload(false)
	if err := a.startClock(t.Context()); err != nil {
		t.Fatalf("fifth startClock: %v", err)
	}

	want := []string{
		"--user daemon-reload",
		"--user daemon-reload",
		"--user start tmux-agent-schedule.timer",
		"--user start tmux-agent-schedule.timer",
		"--user daemon-reload",
		"--user daemon-reload",
		"--user start tmux-agent-schedule.timer",
	}
	if got := readCalls(); !slices.Equal(got, want) {
		t.Errorf("systemctl calls =\n%v\nwant:\n%v", got, want)
	}
}
