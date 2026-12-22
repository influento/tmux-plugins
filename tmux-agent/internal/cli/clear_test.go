package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
)

func newClearTestApp(t *testing.T, s *tmuxtest.Server, caller string) (*app, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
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
	return a, &out, &errb
}

func startStubAgent(t *testing.T, s *tmuxtest.Server, agentName, winName, scriptBody string) (pane, outPath string) {
	t.Helper()
	dir := t.TempDir()
	outPath = filepath.Join(dir, "pty.bin")
	readyPath := filepath.Join(dir, "ready")
	scriptPath := filepath.Join(dir, "agent.sh")
	binPath := filepath.Join(dir, agentName)
	if err := os.Symlink("/bin/bash", binPath); err != nil {
		t.Fatalf("symlink %s: %v", binPath, err)
	}
	if err := os.WriteFile(scriptPath, []byte(scriptBody), 0o700); err != nil {
		t.Fatalf("write script: %v", err)
	}
	pane = s.MustTmux(t, "new-window", "-d", "-t", "proj-a:", "-n", winName, "-P", "-F", "#{pane_id}", binPath, scriptPath, readyPath, outPath)
	tmuxtest.WaitFor(t, 5*time.Second, "pane ready", func() bool {
		_, err := os.Stat(readyPath)
		return err == nil
	})
	return pane, outPath
}

func TestClearClaude(t *testing.T) {
	t.Parallel()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	caller := s.Display(t, "proj-a:0.0", "#{pane_id}")

	script := `stty raw -echo
printf '\033[?2004h'
printf '──────\r\n❯\r\n──────\r\n'
touch "$1"
: > "$2"
while :; do
  IFS= read -r -d '' -n 1 key || break
  printf %s "$key" >> "$2"
  [ "$key" = $'\r' ] && break
done < <(cat) # one program, not some for each byte: that is slow on a loaded machine
tmux set-option -p -t "$TMUX_PANE" @agent_session "sess-2"
tmux set-option -pu -t "$TMUX_PANE" @attention
sleep infinity
`
	target, outPath := startStubAgent(t, s, "claude", "win-claude", script)
	s.WaitForContent(t, target, "──────")

	s.MustTmux(t, "set-option", "-p", "-t", target, "@agent", "claude")
	s.MustTmux(t, "set-option", "-p", "-t", target, "@agent_session", "sess-1")
	s.MustTmux(t, "set-option", "-p", "-t", target, "@attention", string(attention.Done))

	a, out, errb := newClearTestApp(t, s, caller)
	start := time.Now()
	if err := a.clearCommand([]string{"--json", "win-claude"}); err != nil {
		t.Fatalf("clearCommand: %v (stderr: %s)", err, errb.String())
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("clear took %s, want fast completion", elapsed)
	}

	var got clearedJSON
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("json output %q: %v", out.String(), err)
	}
	if got.AgentSession != "sess-2" || got.Pane != target || got.Name != "win-claude" {
		t.Errorf("clearedJSON = %+v, want session sess-2 pane %s name win-claude", got, target)
	}
	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read pty.bin: %v", err)
	}
	if want := "\x1b[200~/clear\x1b[201~\r"; string(raw) != want {
		t.Errorf("pty bytes = %q, want %q", string(raw), want)
	}
	if labels := s.Display(t, target, "#{@attention_labels}"); labels != "" {
		t.Errorf("@attention_labels = %q, want empty", labels)
	}
}

func TestClearAgy(t *testing.T) {
	t.Parallel()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	caller := s.Display(t, "proj-a:0.0", "#{pane_id}")

	script := `stty raw -echo
printf '\033[?2004h'
printf 'Prior conversation turn\r\n──────\r\n>\r\n──────\r\n'
touch "$1"
: > "$2"
while :; do
  IFS= read -r -d '' -n 1 key || break
  printf %s "$key" >> "$2"
  [ "$key" = $'\r' ] && break
done < <(cat) # one program, not some for each byte: that is slow on a loaded machine
printf '\033[2J\033[HAntigravity CLI\r\n\r\n──────\r\n>\r\n──────\r\n'
sleep infinity
`
	target, outPath := startStubAgent(t, s, "agy", "win-agy", script)
	s.WaitForContent(t, target, "Prior conversation")

	s.MustTmux(t, "set-option", "-p", "-t", target, "@agent", "agy")
	s.MustTmux(t, "set-option", "-p", "-t", target, "@agent_session", "conv-1")
	s.MustTmux(t, "set-option", "-p", "-t", target, "@attention", string(attention.Done))

	a, out, errb := newClearTestApp(t, s, caller)
	if err := a.clearCommand([]string{"--json", "win-agy"}); err != nil {
		t.Fatalf("clearCommand: %v (stderr: %s)", err, errb.String())
	}
	var got clearedJSON
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("json output %q: %v", out.String(), err)
	}
	if got.AgentSession != "" || got.Pane != target {
		t.Errorf("clearedJSON = %+v, want empty session and pane %s", got, target)
	}
	if sess := s.Display(t, target, "#{@agent_session}"); sess != "" {
		t.Errorf("@agent_session = %q, want empty", sess)
	}
	if cleared := s.Display(t, target, "#{@agent_cleared}"); cleared != "conv-1" {
		t.Errorf("@agent_cleared = %q, want conv-1", cleared)
	}
	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read pty.bin: %v", err)
	}
	if want := "\x1b\x1b[200~/clear\x1b[201~\r"; string(raw) != want {
		t.Errorf("pty bytes = %q, want %q", string(raw), want)
	}

	// Clearing an already-empty agy chat is an immediate no-op.
	out.Reset()
	if err := a.clearCommand([]string{"--json", "--timeout", "500ms", "win-agy"}); err != nil {
		t.Fatalf("second clearCommand: %v", err)
	}
}

func TestClearErrors(t *testing.T) {
	t.Parallel()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	caller := s.Display(t, "proj-a:0.0", "#{pane_id}")

	script := `stty raw -echo
printf '\033[?2004h'
printf '──────\r\n❯\r\n──────\r\n'
touch "$1"
sleep infinity
`
	target, _ := startStubAgent(t, s, "claude", "win-claude", script)
	s.WaitForContent(t, target, "──────")
	s.MustTmux(t, "set-option", "-p", "-t", target, "@agent", "claude")
	s.MustTmux(t, "set-option", "-p", "-t", target, "@agent_session", "sess-1")

	a, _, _ := newClearTestApp(t, s, caller)

	// No agent in target -> exit 4.
	err := a.clearCommand([]string{"no-such-window"})
	var ce *codeError
	if !errors.As(err, &ce) || ce.code != exitNoAgent {
		t.Fatalf("missing target: err = %v, want exit %d", err, exitNoAgent)
	}

	// Working agent -> exit 3.
	s.MustTmux(t, "set-option", "-p", "-t", target, "@attention", string(attention.Working))
	err = a.clearCommand([]string{"win-claude"})
	if !errors.As(err, &ce) || ce.code != exitBusy {
		t.Fatalf("working agent: err = %v, want exit %d", err, exitBusy)
	}

	// Idle agent that ignores /clear -> exit 6 on timeout.
	s.MustTmux(t, "set-option", "-pu", "-t", target, "@attention")
	err = a.clearCommand([]string{"--timeout", "250ms", "win-claude"})
	if !errors.As(err, &ce) || ce.code != exitNoTurn {
		t.Fatalf("timeout: err = %v, want exit %d", err, exitNoTurn)
	}

	// Draft in input box -> exit 3.
	draftScript := `stty raw -echo
printf '──────\r\n❯ half typed draft\r\n──────\r\n'
touch "$1"
sleep infinity
`
	draftTarget, _ := startStubAgent(t, s, "claude", "win-draft", draftScript)
	s.WaitForContent(t, draftTarget, "half typed draft")
	s.MustTmux(t, "set-option", "-p", "-t", draftTarget, "@agent", "claude")
	s.MustTmux(t, "set-option", "-p", "-t", draftTarget, "@agent_session", "sess-d")
	err = a.clearCommand([]string{"win-draft"})
	if !errors.As(err, &ce) || ce.code != exitBusy || !strings.Contains(err.Error(), "draft") {
		t.Fatalf("draft: err = %v, want exit %d mentioning draft", err, exitBusy)
	}
}
