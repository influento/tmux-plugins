package typein

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
)

func TestMain(m *testing.M) { tmuxtest.Main(m) }

// lossyShell drops what is typed at its first prompt up to a C-u, having
// drawn %s for it, and only then runs a shell that works. An Enter
// pressed at the first prompt is lost, and the command with it.
const lossyShell = `#!/bin/bash
cd
stty raw -echo
printf '%%s' "$PROMPT_TEXT"
IFS= read -r -N 1 _
%s
IFS= read -r -d $'\x15' _
stty sane
printf '\r\n'
exec /bin/sh
`

// startShell starts a server whose default shell is the script.
func startShell(t *testing.T, script, prompt string, width int) (*tmuxtest.Server, string) {
	t.Helper()
	tmuxtest.Require(t, "bash")
	sb := tmuxtest.NewSandbox(t)
	sb.Setenv("PS1", "$ ")
	sb.Setenv("PROMPT_TEXT", prompt)
	shell := filepath.Join(sb.Bin, "testsh")
	if err := os.WriteFile(shell, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	s := tmuxtest.StartIn(t, sb, tmuxtest.Options{
		Config: "set -g default-shell " + shell + "\n", Width: width, Height: 20,
	})
	return s, shell
}

// Enter waits for the shell's own echo of the whole command: not for the
// same text in the prompt, nor for a suggestion drawn after the cursor.
func TestCommandRunsOnlyOnceEchoed(t *testing.T) {
	t.Parallel()
	const text = "touch ran"
	for _, c := range []struct{ name, prompt, drawn string }{
		{"text in the prompt", "~/" + text + " $ ", ""},
		{"text in the prompt, a part echoed", "~/" + text + " $ ", "printf 'touch'"},
		{"a suggestion completes a part", "$ ", `printf 'touch \033[90mran\033[0m\033[3D'`},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s, shell := startShell(t, fmt.Sprintf(lossyShell, c.drawn), c.prompt, 80)
			if err := Shell(t.Context(), s.Client, "main:", text, shell); err != nil {
				t.Fatal(err)
			}
			waitRan(t, s, "ran")
		})
	}
}

// A command that wraps shows whole, with wide characters in it and in the
// prompt.
func TestWrappedWideCommandRuns(t *testing.T) {
	t.Parallel()
	s, shell := startShell(t, "#!/bin/bash\ncd\nexport PS1='日本 ❯ '\nexec /bin/bash --norc\n", "", 30)
	if err := Shell(t.Context(), s.Client, "main:", "touch a-long-name-that-wraps-日本語-日本語", shell); err != nil {
		t.Fatal(err)
	}
	waitRan(t, s, "a-long-name-that-wraps-日本語-日本語")
}

// A command that is over before the first look at it ends the wait for a
// program to start: the shell shows its next prompt. Not parallel, as it
// checks a time.
func TestFastCommandEndsTheWait(t *testing.T) {
	s, shell := startShell(t, "#!/bin/sh\nexec /bin/sh\n", "", 80)
	entered := make(chan time.Time, 1)
	s.Relay(t, func(c tmuxtest.Sent) bool {
		if slices.Contains(c.Args, "Enter") {
			entered <- time.Now()
		}
		return true
	})
	if err := Shell(t.Context(), s.Client, "main:", ":", shell); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(<-entered); took >= startWait {
		t.Errorf("Shell returned %v after Enter, want less than %v", took, startWait)
	}
}

// waitRan waits for the file that the typed command makes.
func waitRan(t *testing.T, s *tmuxtest.Server, name string) {
	t.Helper()
	tmuxtest.WaitFor(t, 2*time.Second, "the typed command to run", func() bool {
		_, err := os.Stat(filepath.Join(s.Home, name))
		return err == nil
	})
}

func TestParseState(t *testing.T) {
	t.Parallel()
	pid, at, err := parseState("1234 5 10 200")
	if err != nil {
		t.Fatalf("parseState valid: unexpected error: %v", err)
	}
	want := cursor{x: 5, y: 10, history: 200}
	if pid != 1234 || at != want {
		t.Fatalf("parseState valid = (%d, %+v), want (1234, %+v)", pid, at, want)
	}

	for _, c := range []struct {
		name string
		in   string
	}{
		{"empty", ""},
		{"too few fields", "1234 5 10"},
		{"too many fields", "1234 5 10 200 1"},
		{"malformed pid", "abc 5 10 200"},
		{"malformed cursor_x", "1234 x 10 200"},
		{"malformed cursor_y", "1234 5 y 200"},
		{"malformed history_size", "1234 5 10 z"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if _, _, err := parseState(c.in); err == nil {
				t.Errorf("parseState(%q) succeeded, want error", c.in)
			}
		})
	}
}
