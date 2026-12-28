package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A plan's name in the Act lines is the agent's own: agy is `agy`
// everywhere, and Claude's plan is Claude.
func TestPlanNames(t *testing.T) {
	t.Parallel()
	a := &app{reg: Registry()}
	for _, c := range []struct{ agent, group, want string }{
		{"agy", "", "agy"},
		{"agy", "gemini", "Gemini"},
		{"agy", "3p", "agy Claude and GPT"},
		{"claude", "", "Claude"},
	} {
		if got := a.planName(c.agent, c.group); got != c.want {
			t.Errorf("planName(%q, %q) = %q; want %q", c.agent, c.group, got, c.want)
		}
	}
}

// The read behind a drawn dashboard prints nothing: the terminal is raw,
// on the alternate screen, and a line there lands in the drawing. Its
// errors go to the log.
func TestDashRereadPrintsNothing(t *testing.T) {
	t.Parallel()
	// A runtime folder below a file: the scan cannot make its lock.
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"HOME": t.TempDir(), "XDG_STATE_HOME": t.TempDir(), "XDG_RUNTIME_DIR": filepath.Join(file, "run")}
	var stdout, stderr bytes.Buffer
	a := newApp(&stdout, &stderr, func(k string) string { return env[k] })
	if _, err := a.dashReread(); err != nil {
		t.Fatalf("dashReread: %v", err)
	}
	if stdout.Len() > 0 || stderr.Len() > 0 {
		t.Errorf("dashReread printed stdout %q, stderr %q; want nothing", &stdout, &stderr)
	}
	log, err := os.ReadFile(a.logPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(log), "tokens scan: ") {
		t.Errorf("log %q; want the scan's error", log)
	}
}
