package contract

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
)

// promptResult is what `prompt --json` prints.
type promptResult struct {
	Version      int    `json:"version"`
	Pane         string `json:"pane"`
	Name         string `json:"name"`
	AgentSession string `json:"agent_session"`
	State        string `json:"state"`
	Answer       *struct {
		Text string    `json:"text"`
		At   time.Time `json:"at"`
	} `json:"answer"`
}

// tmuxAgentIn runs tmux-agent from pane with stdin; it returns stdout,
// stderr and the exit code.
func (e *env) tmuxAgentIn(t *testing.T, pane, stdin string, args ...string) (string, string, int) {
	t.Helper()
	cmd := e.Command(t, pane, "tmux-agent", args...)
	cmd.Stdin = strings.NewReader(stdin)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	code := 0
	if ee, ok := errors.AsType[*exec.ExitError](err); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return out2str(out), stderr.String(), code
}

// startChat starts a chat stub in a window of its own, named name, from
// the window's shell as a user does: tmux names the pane after the
// launcher, which the agent's flags are owned by.
func (e *env) startChat(t *testing.T, name, session string) string {
	t.Helper()
	pane := e.MustTmux(t, "new-window", "-d", "-t", "proj-a:", "-n", name, "-P", "-F", "#{pane_id}")
	e.WaitForContent(t, pane, "$")
	e.MustTmux(t, "send-keys", "-t", pane, "-l", "STUB_MODE=chat STUB_TAG="+name+" STUB_SESSION="+session+" tmux-agent run claude")
	e.MustTmux(t, "send-keys", "-t", pane, "Enter")
	tmuxtest.WaitFor(t, 10*time.Second, name+"'s session", func() bool { return e.paneOpt(t, pane, "@agent_session") == session })
	e.WaitForContent(t, pane, "❯") // its input box: send holds a prompt to a screen with none
	return pane
}

// prompt types a prompt into an agent's window, as the user would, and
// with --wait prints the turn's answer. It refuses an agent that works or
// waits on the user, a target with no agent or with two, and the caller's
// own pane; read gives the last answers.
func TestPrompt(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	paneA := e.startChat(t, "agent-a", sessionA)
	paneB := e.startChat(t, "agent-b", sessionB)
	prompt := func(t *testing.T, stdin string, args ...string) (string, string, int) {
		t.Helper()
		return e.tmuxAgentIn(t, e.pane, stdin, append([]string{"send"}, args...)...)
	}

	t.Run("wait prints the answer", func(t *testing.T) {
		out, stderr, code := prompt(t, "", "--wait", "--timeout", "20s", "agent-a", "first prompt")
		if code != 0 || out != "answer 1" {
			t.Fatalf("exit %d, %q, %s", code, out, stderr)
		}
		if b, err := os.ReadFile(filepath.Join(e.dir, "agent-a.prompt1")); err != nil || string(b) != "first prompt" {
			t.Errorf("the agent got %q, %v", b, err)
		}
		if flag := e.paneOpt(t, paneA, "@attention"); flag != "done" {
			t.Errorf("flag = %q, want done", flag)
		}
	})
	t.Run("lines from stdin are one prompt", func(t *testing.T) {
		out, stderr, code := prompt(t, "line one\nline two\n", "--wait", "--json", "--timeout", "20s", "proj-a:agent-a")
		if code != 0 {
			t.Fatalf("exit %d: %s", code, stderr)
		}
		var got promptResult
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("%v: %q", err, out)
		}
		if got.Version != 1 || got.Pane != paneA || got.Name != "agent-a" || got.AgentSession != sessionA ||
			got.State != "done" || got.Answer == nil || got.Answer.Text != "answer 2" {
			t.Errorf("prompt = %+v", got)
		}
		if b, err := os.ReadFile(filepath.Join(e.dir, "agent-a.prompt2")); err != nil || string(b) != "line one\nline two" {
			t.Errorf("the agent got %q, %v", b, err)
		}
	})
	t.Run("read gives the last answers", func(t *testing.T) {
		out, stderr, code := e.tmuxAgentIn(t, e.pane, "", "read", "--last", "2", "agent-a")
		if code != 0 || out != "answer 1\n---\nanswer 2" {
			t.Errorf("exit %d, %q, %s", code, out, stderr)
		}
	})
	t.Run("without wait it returns at once", func(t *testing.T) {
		out, stderr, code := prompt(t, "", "agent-a", "third")
		if code != 0 || out != "" {
			t.Fatalf("exit %d, %q, %s", code, out, stderr)
		}
		tmuxtest.WaitFor(t, 10*time.Second, "the third answer", func() bool {
			out, _, _ := e.tmuxAgentIn(t, e.pane, "", "read", "agent-a")
			return out == "answer 3"
		})
	})
	t.Run("an agent that asks the user", func(t *testing.T) {
		_, stderr, code := prompt(t, "", "--wait", "--timeout", "20s", "agent-b", "ask")
		if code != 3 || !strings.Contains(stderr, "waits on the user: Bash(ls)") {
			t.Errorf("exit %d, %q; want 3", code, stderr)
		}
		_, stderr, code = prompt(t, "", "agent-b", "more")
		if code != 0 || !strings.Contains(stderr, "held") {
			t.Errorf("a second prompt: exit %d, %q; want 0 and held", code, stderr)
		}
		if _, err := os.Stat(filepath.Join(e.dir, "agent-b.prompt2")); err == nil {
			t.Error("the second prompt reached the agent")
		}
	})
	t.Run("no agent", func(t *testing.T) {
		if _, stderr, code := prompt(t, "", "w-none", "hi"); code != 4 {
			t.Errorf("exit %d, %q; want 4", code, stderr)
		}
	})
	t.Run("two agents of one name", func(t *testing.T) {
		e.MustTmux(t, "rename-window", "-t", paneB, "agent-a")
		defer e.MustTmux(t, "rename-window", "-t", paneB, "agent-b")
		_, stderr, code := prompt(t, "", "agent-a", "hi")
		if code != 2 || !strings.Contains(stderr, paneA) || !strings.Contains(stderr, paneB) {
			t.Errorf("exit %d, %q; want 2 and both panes", code, stderr)
		}
	})
	t.Run("the caller's own pane", func(t *testing.T) {
		_, stderr, code := e.tmuxAgentIn(t, paneA, "", "send", "agent-a", "hi")
		if code != 2 || !strings.Contains(stderr, "own pane") {
			t.Errorf("exit %d, %q; want 2", code, stderr)
		}
	})
}

func TestPromptAgentThatEnds(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	pane := e.startChat(t, "agent-a", sessionA)
	_, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "--wait", "--timeout", "20s", pane, "bye")
	if code != 5 {
		t.Errorf("exit %d, %q; want 5", code, stderr)
	}
	if w := e.paneOpt(t, pane, "@attention_wait"); w != "" {
		t.Errorf("@attention_wait = %q after the wait", w)
	}
}

// touch creates the empty file name in the stub's folder.
func (e *env) touch(t *testing.T, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(e.dir, name), nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

// waitExists waits until the file name exists in the stub's folder.
func (e *env) waitExists(t *testing.T, name string) {
	t.Helper()
	tmuxtest.WaitFor(t, 10*time.Second, name, func() bool {
		_, err := os.Stat(filepath.Join(e.dir, name))
		return err == nil
	})
}

// promptRun is what one run of prompt printed and its exit code.
type promptRun struct {
	out, stderr string
	code        int
}

// promptBackground runs prompt in the background.
func (e *env) promptBackground(t *testing.T, args ...string) <-chan promptRun {
	t.Helper()
	ch := make(chan promptRun, 1)
	go func() {
		out, stderr, code := e.tmuxAgentIn(t, e.pane, "", append([]string{"send"}, args...)...)
		ch <- promptRun{out, stderr, code}
	}()
	return ch
}

// A window in two sessions, grouped or linked, is one agent: its pane, its
// name and each SESSION:WINDOW name it.
func TestPromptGroupedSessions(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	paneA := e.startChat(t, "agent-a", sessionA)
	e.MustTmux(t, "new-session", "-d", "-t", "proj-a", "-s", "proj-b")
	for i, target := range []string{paneA, "agent-a", "proj-a:agent-a", "proj-b:agent-a"} {
		out, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "--wait", "--timeout", "20s", target, "hello")
		if want := fmt.Sprintf("answer %d", i+1); code != 0 || out != want {
			t.Errorf("prompt %s: exit %d, %q, %q; want 0 and %q", target, code, out, stderr, want)
		}
	}
	if out, stderr, code := e.tmuxAgentIn(t, e.pane, "", "read", paneA); code != 0 || out != "answer 4" {
		t.Errorf("read %s: exit %d, %q, %q; want 0 and \"answer 4\"", paneA, code, out, stderr)
	}
}

// sessionC is a third agent session.
const sessionC = "bbbbbbbb-cccc-4ddd-8eee-ffffffffffff"

// A pane whose agent no longer runs keeps its session for a resume, and
// its shell reads the terminal: prompt refuses it (exit 4) and types
// nothing. The launcher killed with SIGTERM, or the launcher and the agent
// with SIGKILL.
func TestPromptNoRunningAgent(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for _, c := range []struct {
		name, session string
		end           func(t *testing.T, pane, launcher string)
	}{
		{"agent-a", sessionA, func(t *testing.T, pane, launcher string) {
			t.Helper()
			e.MustTmux(t, "run-shell", "kill -TERM "+launcher)
		}},
		{"agent-b", sessionB, func(t *testing.T, pane, launcher string) {
			t.Helper()
			// An agent left alone, in a group with no terminal, would end
			// only at its next read: the agent goes too.
			e.MustTmux(t, "run-shell", "kill -KILL "+launcher+" "+e.file(t, "agent-b.pid"))
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			pane := e.startChat(t, c.name, c.session)
			c.end(t, pane, e.file(t, c.name+".ppid"))
			tmuxtest.WaitFor(t, 10*time.Second, "the shell", func() bool {
				return e.Display(t, pane, "#{pane_current_command}") == "bash"
			})
			if s := e.paneOpt(t, pane, "@agent_session"); s != c.session {
				t.Fatalf("@agent_session = %q, want the session kept", s)
			}
			_, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", c.name, `touch "$STUB_DIR/`+c.name+`.typed"`)
			if code != 4 {
				t.Errorf("prompt: exit %d, %q; want 4", code, stderr)
			}
			// The shell runs what it read in order: the prompt's text before this.
			e.MustTmux(t, "send-keys", "-t", pane, "-l", `touch "$STUB_DIR/`+c.name+`.after"`)
			e.MustTmux(t, "send-keys", "-t", pane, "Enter")
			e.waitExists(t, c.name+".after")
			if _, err := os.Stat(filepath.Join(e.dir, c.name+".typed")); err == nil {
				t.Error("the shell ran the prompt's text")
			}
		})
	}
}

// A needs-you that leaves the agent idle, the asks its last turn ended
// with or the notice that its owner ended, takes another agent's prompt.
// A turn with asks of its own shows those, a turn with none drops the
// earlier asks, and the notice comes back after the turn.
func TestPromptIdleNeedsYou(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	prompt := func(t *testing.T, args ...string) (string, string, int) {
		t.Helper()
		return e.tmuxAgentIn(t, e.pane, "", append([]string{"send", "--wait", "--timeout", "20s"}, args...)...)
	}
	waitFlag := func(t *testing.T, pane, reason string) {
		t.Helper()
		tmuxtest.WaitFor(t, 10*time.Second, "needs-you "+reason, func() bool {
			return e.paneOpt(t, pane, "@attention") == "needs-you" && e.paneOpt(t, pane, "@attention_reason") == reason
		})
	}
	t.Run("asks", func(t *testing.T) {
		pane := e.startChat(t, "agent-a", sessionA)
		if _, stderr, code := prompt(t, "agent-a", "asks Approve the entry"); code != 3 || !strings.Contains(stderr, "waits on the user: 1 ask: Approve the entry") {
			t.Fatalf("the turn that asks: exit %d, %q; want 3", code, stderr)
		}
		if _, stderr, code := prompt(t, "agent-a", "asks Pick a colour"); code != 3 || !strings.Contains(stderr, "1 ask: Pick a colour") {
			t.Fatalf("a turn with asks of its own: exit %d, %q; want 3 and its own ask", code, stderr)
		}
		waitFlag(t, pane, "1 ask: Pick a colour")
		if out, stderr, code := prompt(t, "agent-a", "review done"); code != 0 || out != "answer 3" {
			t.Fatalf("a prompt to the idle agent: exit %d, %q, %q; want 0 and \"answer 3\"", code, out, stderr)
		}
		e.wantAsksDropped(t, pane)
	})
	t.Run("orphan", func(t *testing.T) {
		owner := e.startChat(t, "own-a", sessionC)
		kid := e.startFrom(t, owner, "kid-a", sessionB)
		e.MustTmux(t, "kill-pane", "-t", owner)
		waitFlag(t, kid, "orphaned: own-a ended")
		if out, stderr, code := prompt(t, "kid-a", "hello"); code != 0 || out != "answer 1" {
			t.Fatalf("a prompt to the orphan: exit %d, %q, %q; want 0 and \"answer 1\"", code, out, stderr)
		}
		waitFlag(t, kid, "orphaned: own-a ended")
	})
}

// A second prompt that comes before the agent took the first one in sees
// it working, and is held; the first prompt gets its own answer.
func TestPromptTwoAtOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.startChat(t, "agent-a", sessionA)
	first := e.promptBackground(t, "--wait", "--timeout", "20s", "agent-a", "gate")
	e.waitExists(t, "agent-a.prompt1")
	if _, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "agent-a", "second"); code != 0 || !strings.Contains(stderr, "held") {
		t.Errorf("the second prompt: exit %d, %q; want 0 and held", code, stderr)
	}
	e.touch(t, "agent-a.submit1")
	if r := <-first; r.code != 0 || r.out != "answer 1" {
		t.Errorf("the first prompt: exit %d, %q, %q; want 0 and \"answer 1\"", r.code, r.out, r.stderr)
	}
}

// A pane the user scrolls (copy mode) still gets the prompt, sent.
func TestPromptCopyMode(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	pane := e.startChat(t, "agent-a", sessionA)
	for i, keys := range []string{"emacs", "vi"} {
		e.MustTmux(t, "set-option", "-g", "mode-keys", keys)
		e.MustTmux(t, "copy-mode", "-t", pane)
		out, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "--wait", "--timeout", "10s", "agent-a", "hello")
		if want := fmt.Sprintf("answer %d", i+1); code != 0 || out != want {
			t.Errorf("mode-keys %s: exit %d, %q, %q; want 0 and %q", keys, code, out, stderr, want)
		}
	}
}

// In a window start opens, the pane's command is sh, the launcher's
// parent: a sweep keeps the agent's flag, a second prompt sees it working
// and is held, and the first gets its answer.
func TestPromptInStartWindow(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.stubEnv(t, "STUB_MODE", "chat", "STUB_TAG", "w-a", "STUB_SESSION", sessionA)
	if out, stderr, code := e.start(t, "--name", "w-a", "claude"); code != 0 {
		t.Fatalf("start: exit %d, %q, %q", code, out, stderr)
	}
	pane := e.MustTmux(t, "list-panes", "-a", "-f", "#{==:#{window_name},w-a}", "-F", "#{pane_id}")
	first := e.promptBackground(t, "--wait", "--timeout", "20s", "w-a", "hold")
	e.waitExists(t, "w-a.submitted1")
	if _, stderr, code := e.tmuxAgentIn(t, e.pane, "", "sweep"); code != 0 {
		t.Fatalf("sweep: exit %d, %q", code, stderr)
	}
	if flag := e.paneOpt(t, pane, "@attention"); flag != "working" {
		t.Errorf("after a sweep the flag is %q, want working", flag)
	}
	if _, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "w-a", "second"); code != 0 || !strings.Contains(stderr, "held") {
		t.Errorf("a second prompt: exit %d, %q; want 0 and held", code, stderr)
	}
	e.touch(t, "w-a.answer1")
	if r := <-first; r.code != 0 || r.out != "answer 1" {
		t.Errorf("the first prompt: exit %d, %q, %q; want 0 and \"answer 1\"", r.code, r.out, r.stderr)
	}
}

// promptLabel is what the pane's labels say from source prompt, or "".
func (e *env) promptLabel(t *testing.T, pane string) string {
	t.Helper()
	var labels []struct{ Source, Text string }
	if raw := e.paneOpt(t, pane, "@labels"); raw != "" {
		if err := json.Unmarshal([]byte(raw), &labels); err != nil {
			t.Fatalf("@labels %q: %v", raw, err)
		}
	}
	for _, l := range labels {
		if l.Source == "prompt" {
			return l.Text
		}
	}
	return ""
}

// Text that the agent's input box takes as a command of its own is
// refused (exit 2) unless --raw sends it.
func TestPromptCommandText(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.startChat(t, "agent-a", sessionA)
	if _, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "agent-a", "/clear"); code != 2 || !strings.Contains(stderr, "--raw") {
		t.Errorf("exit %d, %q; want 2 and a word on --raw", code, stderr)
	}
	if out, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "--wait", "--timeout", "20s", "agent-a", "first"); code != 0 || out != "answer 1" {
		t.Errorf("the next prompt: exit %d, %q, %q; want the first answer", code, out, stderr)
	}
}

// Text that starts no turn gets no receipt: prompt says so (exit 6), with
// or without --wait, gives the pane its flag back and labels it.
func TestPromptNotSubmittedClear(t *testing.T) {
	t.Parallel()
	promptNotSubmitted(t, "--raw", "/clear")
}

func TestPromptNotSubmittedCompact(t *testing.T) {
	t.Parallel()
	promptNotSubmitted(t, "--raw", "--wait", "--timeout", "30s", "/compact")
}

// promptNotSubmitted sends text, the last of args, that the stub takes as no
// prompt, with the other args, then a prompt that works.
func promptNotSubmitted(t *testing.T, args ...string) {
	t.Helper()
	e := newEnv(t)
	pane := e.startChat(t, "agent-a", sessionA)
	text := args[len(args)-1]
	args = append(append([]string{"send"}, args[:len(args)-1]...), "agent-a", text)
	_, stderr, code := e.tmuxAgentIn(t, e.pane, "", args...)
	if code != 6 || !strings.Contains(stderr, "no turn") {
		t.Errorf("exit %d, %q; want 6", code, stderr)
	}
	if flag := e.paneOpt(t, pane, "@attention"); flag != "" {
		t.Errorf("flag %q after, want none", flag)
	}
	if l := e.promptLabel(t, pane); !strings.Contains(l, "not submitted") {
		t.Errorf("label %q, want one that says not submitted", l)
	}
	// The command was the stub's first line, the prompt its second.
	if out, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "--wait", "--timeout", "20s", "agent-a", "hello"); code != 0 || out != "answer 2" {
		t.Errorf("a prompt after: exit %d, %q, %q; want answer 2", code, out, stderr)
	}
	if l := e.promptLabel(t, pane); l != "" {
		t.Errorf("label %q after a prompt that worked, want none", l)
	}
}

// A --timeout or a signal that ends the wait for the receipt ends it as no
// receipt does: the pane gets its flag back and the label, and the channel
// goes. The exit is the timeout's (1) or the signal's (130).
func TestPromptEndedBeforeReceipt(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	paneA := e.startChat(t, "agent-a", sessionA)
	paneB := e.startChat(t, "agent-b", sessionB)
	want := func(t *testing.T, pane string) {
		t.Helper()
		if flag := e.paneOpt(t, pane, "@attention"); flag != "" {
			t.Errorf("flag %q after, want none", flag)
		}
		if l := e.promptLabel(t, pane); !strings.Contains(l, "not submitted") {
			t.Errorf("label %q, want one that says not submitted", l)
		}
		if w := e.paneOpt(t, pane, "@attention_wait"); w != "" {
			t.Errorf("@attention_wait = %q after, want none", w)
		}
	}
	t.Run("timeout", func(t *testing.T) {
		_, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "--raw", "--wait", "--timeout", "2s", "agent-a", "/clear")
		if code != 1 || !strings.Contains(stderr, "no receipt") {
			t.Errorf("exit %d, %q; want 1 and no receipt", code, stderr)
		}
		want(t, paneA)
	})
	t.Run("signal", func(t *testing.T) {
		cmd := e.Command(t, e.pane, "tmux-agent", "send", "--raw", "--wait", "agent-b", "/compact")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		tmuxtest.WaitFor(t, 10*time.Second, "the prompt typed", func() bool { return e.paneOpt(t, paneB, "@attention_wait") != "" })
		if err := cmd.Process.Signal(os.Interrupt); err != nil {
			t.Fatal(err)
		}
		err := cmd.Wait()
		if ee, ok := errors.AsType[*exec.ExitError](err); !ok || ee.ExitCode() != 130 {
			t.Errorf("prompt: %v; want exit 130", err)
		}
		want(t, paneB)
	})
}

// A signal while prompt types the text, after its claim, ends it as a
// signal before the receipt does: exit 130, the pane's flag back, no channel.
func TestPromptSignalWhileTyping(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	pane := e.startChat(t, "agent-a", sessionA)
	// The hook holds load-buffer, the first tmux call after the claim,
	// until the test lets it go.
	typing, release := filepath.Join(e.dir, "typing"), filepath.Join(e.dir, "release")
	e.MustTmux(t, "set-hook", "-g", "after-load-buffer",
		"run-shell 'touch "+typing+"; until [ -e "+release+" ]; do sleep 0.02; done'")
	cmd := e.Command(t, e.pane, "tmux-agent", "send", "--wait", "agent-a", "hello")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	e.waitExists(t, "typing")
	if flag := e.paneOpt(t, pane, "@attention"); flag != "working" {
		t.Fatalf("flag %q while typing, want the claim's working", flag)
	}
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	e.touch(t, "release")
	err := cmd.Wait()
	if ee, ok := errors.AsType[*exec.ExitError](err); !ok || ee.ExitCode() != 130 {
		t.Errorf("prompt: %v; want exit 130", err)
	}
	if flag := e.paneOpt(t, pane, "@attention"); flag != "" {
		t.Errorf("flag %q after, want none", flag)
	}
	if w := e.paneOpt(t, pane, "@attention_wait"); w != "" {
		t.Errorf("@attention_wait = %q after, want none", w)
	}
}

// A prompt the agent takes after prompt gave up its receipt wait clears
// the label that says it was not submitted.
func TestPromptLateReceipt(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	pane := e.startChat(t, "agent-a", sessionA)
	_, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "--timeout", "2s", "agent-a", "gate one")
	if code != 1 || !strings.Contains(e.promptLabel(t, pane), "not submitted") {
		t.Fatalf("exit %d, %q, label %q; want 1 and the label", code, stderr, e.promptLabel(t, pane))
	}
	e.touch(t, "agent-a.submit1")
	e.waitExists(t, "agent-a.submitted1")
	if l := e.promptLabel(t, pane); l != "" {
		t.Errorf("label %q after the agent took the prompt, want none", l)
	}
}

// Text half typed in the agent's input box joins the prompt: the agent
// gets other text than was sent, and prompt says so (exit 6).
func TestPromptMergedWithDraft(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	pane := e.startChat(t, "agent-a", sessionA)
	e.MustTmux(t, "send-keys", "-t", pane, "-l", "a draft ")
	_, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "--wait", "--timeout", "20s", "agent-a", "hello")
	if code != 6 || !strings.Contains(stderr, "other text") {
		t.Errorf("exit %d, %q; want 6", code, stderr)
	}
	if l := e.promptLabel(t, pane); !strings.Contains(l, "other text") {
		t.Errorf("label %q, want one that says other text", l)
	}
}

// The answer is the prompt's own turn's: an earlier turn's answer that
// Claude Code writes after the prompt was typed is not it.
func TestPromptAnswerOfItsOwnTurn(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	pane := e.startChat(t, "agent-a", sessionA)
	if _, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "agent-a", "late"); code != 0 {
		t.Fatalf("the first prompt: exit %d, %q", code, stderr)
	}
	tmuxtest.WaitFor(t, 10*time.Second, "the first turn's end", func() bool { return e.paneOpt(t, pane, "@attention") == "done" })
	second := e.promptBackground(t, "--wait", "--timeout", "20s", "agent-a", "mute")
	tmuxtest.WaitFor(t, 10*time.Second, "the second prompt typed", func() bool { return e.paneOpt(t, pane, "@attention_wait") != "" })
	e.touch(t, "agent-a.answer1")
	if r := <-second; r.code != 5 {
		t.Errorf("the second prompt: exit %d, %q, %q; want 5, no answer", r.code, r.out, r.stderr)
	}
}

// A wait that is interrupted takes its channel off the pane.
func TestPromptInterruptedWait(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	pane := e.startChat(t, "agent-a", sessionA)
	cmd := e.Command(t, e.pane, "tmux-agent", "send", "--wait", "agent-a", "hold")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	e.waitExists(t, "agent-a.submitted1")
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	err := cmd.Wait()
	if ee, ok := errors.AsType[*exec.ExitError](err); !ok || ee.ExitCode() != 130 {
		t.Errorf("prompt: %v; want exit 130", err)
	}
	if w := e.paneOpt(t, pane, "@attention_wait"); w != "" {
		t.Errorf("@attention_wait = %q after the interrupt, want none", w)
	}
	e.touch(t, "agent-a.answer1")
}

// A signal after a turn that ended with no answer ends the look for one.
func TestPromptInterruptedAnswer(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	pane := e.startChat(t, "agent-a", sessionA)
	cmd := e.Command(t, e.pane, "tmux-agent", "send", "--wait", "agent-a", "mute")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	tmuxtest.WaitFor(t, 10*time.Second, "the turn's end", func() bool {
		return e.paneOpt(t, pane, "@attention") == "done" && e.paneOpt(t, pane, "@attention_wait") == ""
	})
	// Nothing outside send shows that it looks for the answer by now; a
	// signal before that ends the turn's wait, with the same exit.
	time.Sleep(500 * time.Millisecond)
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	err := cmd.Wait()
	if ee, ok := errors.AsType[*exec.ExitError](err); !ok || ee.ExitCode() != 130 {
		t.Errorf("prompt: %v; want exit 130", err)
	}
}

// sendTurn writes the steps of the boxed stub's next "steps" turn.
func (h *heldPane) sendTurn(t *testing.T, steps string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(h.dir, h.tag+".turn"), []byte(steps), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A text to an agent that works is held: send returns at once, the pane
// stays working, and the text goes in when the turn ends; a second one
// after that one's turn. --wait gives the answer of its text's turn.
func TestSendBusy(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	h := startBoxed(t, e, "agent-a")
	h.sendTurn(t, "wait go\nstop\n")
	e.touch(t, "go")
	if _, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "agent-a", "steps"); code != 0 {
		t.Fatalf("the turn's prompt: exit %d, %q", code, stderr)
	}
	tmuxtest.WaitFor(t, 10*time.Second, "the turn", func() bool { return h.got("steps") })
	out, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "--json", "agent-a", "first")
	var got struct {
		Held bool `json:"held"`
	}
	if code != 0 || json.Unmarshal([]byte(out), &got) != nil || !got.Held {
		t.Fatalf("a text to the working agent: exit %d, %q, %q; want 0 and held", code, out, stderr)
	}
	if flag := h.flag(t); flag != "working " {
		t.Errorf("flag = %q, want working", flag)
	}
	second := e.promptBackground(t, "--wait", "--timeout", "20s", "agent-a", "second")
	if err := os.Remove(filepath.Join(e.dir, "go")); err != nil {
		t.Fatal(err)
	}
	if r := <-second; r.code != 0 || r.out != "done: second" {
		t.Errorf("the second text: exit %d, %q, %q; want 0 and its turn's answer", r.code, r.out, r.stderr)
	}
	if lines := h.lines(); !slices.Equal(lines, []string{"steps", "first", "second"}) {
		t.Errorf("the agent got %q, want steps, first, second", lines)
	}
}

// A text to an agent that waits on the user is held: nothing is typed, and
// the pane keeps the agent's own question, until the agent idles.
func TestSendWaitsOnUser(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	h := startBoxed(t, e, "agent-a")
	h.sendTurn(t, "ask\n")
	if _, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "agent-a", "steps"); code != 0 {
		t.Fatalf("the turn's prompt: exit %d, %q", code, stderr)
	}
	tmuxtest.WaitFor(t, 10*time.Second, "the question", func() bool { return strings.HasPrefix(h.flag(t), "needs-you Bash") })
	before := h.flag(t)
	if _, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "agent-a", "later"); code != 0 || !strings.Contains(stderr, "held") {
		t.Fatalf("a text to the agent that waits: exit %d, %q; want 0 and held", code, stderr)
	}
	if h.got("later") || h.flag(t) != before {
		t.Errorf("while the agent waits: it got %q, flag %q; want nothing and %q", h.lines(), h.flag(t), before)
	}
	h.typeLine(t, "answered")
	tmuxtest.WaitFor(t, 12*time.Second, "the held text", func() bool { return h.got("later") })
	if lines := h.lines(); !slices.Equal(lines, []string{"steps", "answered", "later"}) {
		t.Errorf("the agent got %q, want steps, answered, later", lines)
	}
}

// send --start starts the caller's own agent under a name no agent has,
// with no owner, in the folder of the caller's agent (or in a repository),
// and gives it the text; without --start that name is no agent.
func TestSendStart(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	caller := e.startChat(t, "own-a", sessionA)
	t.Run("no agent without --start", func(t *testing.T) {
		if _, stderr, code := e.tmuxAgentIn(t, caller, "", "send", "kid-x", "hello"); code != 4 {
			t.Errorf("exit %d, %q; want 4", code, stderr)
		}
		if w, _ := e.Tmux("display-message", "-p", "-t", "kid-x", "#{window_id}"); w != "" {
			t.Errorf("a window kid-x opened: %s", w)
		}
	})
	t.Run("start", func(t *testing.T) {
		e.stubEnv(t, "STUB_MODE", "chat", "STUB_TAG", "kid-x", "STUB_SESSION", sessionB)
		out, stderr, code := e.tmuxAgentIn(t, caller, "", "send", "--start", "--json", "--wait", "--timeout", "20s", "kid-x", "hello")
		var got promptResult
		if code != 0 || json.Unmarshal([]byte(out), &got) != nil {
			t.Fatalf("exit %d, %q, %q", code, out, stderr)
		}
		if got.Name != "kid-x" || got.Answer == nil || got.Answer.Text != "answer 1" || !strings.Contains(out, `"started":true`) {
			t.Errorf("send = %s", out)
		}
		if b, err := os.ReadFile(filepath.Join(e.dir, "kid-x.prompt1")); err != nil || string(b) != "hello" {
			t.Errorf("the agent got %q, %v", b, err)
		}
		if dir := e.Display(t, got.Pane, "#{pane_start_path}"); dir != e.dir {
			t.Errorf("the window started in %q, want the caller's agent's %q", dir, e.dir)
		}
		if owner := e.paneOpt(t, got.Pane, "@agent_owner"); owner != "" {
			t.Errorf("owner = %q, want none", owner)
		}
	})
	t.Run("in a repository", func(t *testing.T) {
		dir := filepath.Join(e.Home, "dev", "grp-a", "proj-r")
		if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o700); err != nil {
			t.Fatal(err)
		}
		e.MustTmux(t, "set-option", "-g", "@agent_repo_root", "~/dev")
		e.stubEnv(t, "STUB_MODE", "chat", "STUB_TAG", "kid-y", "STUB_SESSION", sessionC)
		out, stderr, code := e.tmuxAgentIn(t, caller, "", "send", "--start", "--repo", "proj-r", "--json", "kid-y", "hello")
		var got promptResult
		if code != 0 || json.Unmarshal([]byte(out), &got) != nil {
			t.Fatalf("exit %d, %q, %q", code, out, stderr)
		}
		if start := e.Display(t, got.Pane, "#{pane_start_path}"); start != dir {
			t.Errorf("the window started in %q, want %q", start, dir)
		}
	})
}

// prompt is gone: send is the one way.
func TestPromptGone(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	if _, stderr, code := e.tmuxAgentIn(t, e.pane, "", "prompt", "agent-a", "hi"); code != 2 {
		t.Errorf("exit %d, %q; want 2", code, stderr)
	}
}

// A turn that ends on a placeholder while a background shell runs is
// done, and send --wait prints the answer of the turn the shell's end
// wakes, not the placeholder.
func TestSendWaitGetsAnswerAfterTasks(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	pane := e.startChat(t, "agent-a", sessionA)
	first := e.promptBackground(t, "--wait", "--timeout", "20s", "agent-a", "background")
	e.waitExists(t, "agent-a.placeholder1")
	if flag := e.paneOpt(t, pane, "@attention"); flag != "done" {
		t.Errorf("flag %q after the placeholder, want done", flag)
	}
	e.touch(t, "agent-a.wake1")
	if r := <-first; r.code != 0 || r.out != "answer 1" {
		t.Errorf("send --wait: exit %d, %q, %q; want 0 and \"answer 1\"", r.code, r.out, r.stderr)
	}
}

// An agent whose turn is held only by a background shell idles at its
// input box: a send types its prompt in, not held; the pane works on it,
// and the prompt's turn is busy to the next send.
func TestSendReachesTasksHeldAgent(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	pane := e.startChat(t, "agent-a", sessionA)
	first := e.promptBackground(t, "agent-a", "background")
	e.waitExists(t, "agent-a.placeholder1")
	if r := <-first; r.code != 0 {
		t.Fatalf("the first prompt: exit %d, %q", r.code, r.stderr)
	}
	second := e.promptBackground(t, "agent-a", "status")
	tmuxtest.WaitFor(t, 5*time.Second, "the prompt typed in, flagged working", func() bool {
		return e.paneOpt(t, pane, "@agent_prompt_sent") != "" && e.paneOpt(t, pane, "@attention") == "working"
	})
	// The typed prompt starts a turn: a third send finds the agent busy.
	if _, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "agent-a", "and the docs"); code != 0 || !strings.Contains(stderr, "held") {
		t.Errorf("a send during the typed prompt's turn: exit %d, %q; want 0 and held", code, stderr)
	}
	e.touch(t, "agent-a.wake1")
	if r := <-second; r.code != 0 || strings.Contains(r.stderr, "held") {
		t.Errorf("send: exit %d, %q; want 0, typed in, not held", r.code, r.stderr)
	}
}

// A send of the text the agent took last, into a turn held by a
// background shell, is a prompt like any other: the agent takes it, and
// send gets its receipt.
func TestSendSameTextToTasksHeldAgent(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	pane := e.startChat(t, "agent-a", sessionA)
	for i, text := range []string{"serve", "status", "status"} {
		if _, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "agent-a", text); code != 0 || strings.Contains(stderr, "held") {
			t.Fatalf("send %d %q: exit %d, %q; want 0, typed in", i+1, text, code, stderr)
		}
		e.waitExists(t, "agent-a.ended"+strconv.Itoa(i+1))
		if held := e.paneOpt(t, pane, "@agent_held"); held != "tasks" {
			t.Fatalf("after turn %d: @agent_held %q, want tasks", i+1, held)
		}
	}
}

// A send --wait owns a turn held by background tasks: a second send is
// held, not typed, so the first gets the answer of the turn the shell's
// end wakes. (A held prompt goes in once the agent idles: TestPromptHeld;
// the chat stub draws no input box.)
func TestSendWaitOwnsTasksHeldAgent(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.startChat(t, "agent-a", sessionA)
	first := e.promptBackground(t, "--wait", "--timeout", "20s", "agent-a", "background")
	e.waitExists(t, "agent-a.placeholder1")
	if _, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "agent-a", "status"); code != 0 || !strings.Contains(stderr, "held") {
		t.Errorf("the second send: exit %d, %q; want 0 and held", code, stderr)
	}
	e.touch(t, "agent-a.wake1")
	if r := <-first; r.code != 0 || r.out != "answer 1" {
		t.Errorf("send --wait: exit %d, %q, %q; want 0 and \"answer 1\"", r.code, r.out, r.stderr)
	}
}

// A turn that ends while a background shell runs shows its own state:
// done (✓), counted as done, and the panel's row says ⧗ 1 job on its second
// line while the shell runs; a send --wait on it keeps its channel. The
// shell's end wakes the agent, which works; that turn's end, with no job
// left, takes the label away.
func TestTurnEndWithJobShowsDone(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	pane := e.startChat(t, "agent-a", sessionA)
	first := e.promptBackground(t, "--wait", "--timeout", "20s", "agent-a", "background slow")
	e.waitExists(t, "agent-a.placeholder1")
	if flag, mark := e.paneOpt(t, pane, "@attention"), e.paneOpt(t, pane, "@attention_mark"); flag != "done" || !strings.Contains(mark, "✓") {
		t.Errorf("flag %q, mark %q after the placeholder; want done and ✓", flag, mark)
	}
	status := e.MustTmux(t, "show-options", "-gv", "@attention_status")
	if !strings.Contains(status, "✓ 1") || strings.Contains(status, "⧗") {
		t.Errorf("status %q, want ✓ 1 and no ⧗", status)
	}
	if rows := e.panelText(t); !strings.Contains(rows, "agent-a") || !strings.Contains(rows, "⧗1") {
		t.Errorf("the panel has no ⧗1 under agent-a's row:\n%s", rows)
	}
	if wait := e.paneOpt(t, pane, "@attention_wait"); wait == "" {
		t.Error("the send --wait's channel is gone from the pane")
	}
	e.touch(t, "agent-a.wake1")
	e.waitExists(t, "agent-a.woke1")
	if flag := e.paneOpt(t, pane, "@attention"); flag != "working" {
		t.Errorf("flag %q in the woken turn, want working", flag)
	}
	e.touch(t, "agent-a.answer1")
	if r := <-first; r.code != 0 || r.out != "answer 1" {
		t.Errorf("send --wait: exit %d, %q, %q; want 0 and \"answer 1\"", r.code, r.out, r.stderr)
	}
	if flag := e.paneOpt(t, pane, "@attention"); flag != "done" {
		t.Errorf("flag %q after the woken turn, want done", flag)
	}
	if rows := e.panelText(t); strings.Contains(rows, "⧗") {
		t.Errorf("the panel still shows ⧗ once no job runs:\n%s", rows)
	}
}

// panelText is the panel's tree as pick-rows prints it, without colours.
func (e *env) panelText(t *testing.T) string {
	t.Helper()
	out, stderr, code := e.tmuxAgent(t, "pick-rows")
	if code != 0 {
		t.Fatalf("pick-rows: exit %d, %s", code, stderr)
	}
	return ansi.ReplaceAllString(out, "")
}

// A turn that ends with a Needs you section while a background shell runs
// asks the user: needs-you, with its asks as the reason, and notifies.
func TestTurnEndWithJobAsks(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	pane := e.startChat(t, "agent-a", sessionA)
	if _, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "agent-a", "background asks"); code != 0 {
		t.Fatalf("send: exit %d, %q", code, stderr)
	}
	e.waitExists(t, "agent-a.placeholder1")
	if flag, reason := e.paneOpt(t, pane, "@attention"), e.paneOpt(t, pane, "@attention_reason"); flag != "needs-you" || reason != "1 ask: Approve the rules" {
		t.Errorf("flag %q %q, want needs-you \"1 ask: Approve the rules\"", flag, reason)
	}
	e.wantNotification(t, notification{"agent-a needs you", "1 ask: Approve the rules"})
	e.touch(t, "agent-a.wake1")
}

// A turn that ends on a question in prose asks the user: the pane is
// needs-you with the question. The agent that sent the prompt and waits
// gets the answer, as for a turn that asks nothing.
func TestSendWaitGetsProseQuestion(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	pane := e.startChat(t, "agent-a", sessionA)
	out, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "--wait", "--timeout", "20s", "agent-a", "question")
	if code != 0 || strings.TrimSpace(out) != "I looked at it. Shall I go on?" {
		t.Errorf("send --wait: exit %d, %q, %q; want 0 and the answer", code, out, stderr)
	}
	if flag, reason := e.paneOpt(t, pane, "@attention"), e.paneOpt(t, pane, "@attention_reason"); flag != "needs-you" || reason != "Shall I go on?" {
		t.Errorf("flag %q %q, want needs-you \"Shall I go on?\"", flag, reason)
	}
}

// A Needs you section of one line that ends with "?" is the turn's asks,
// not a question in prose: a send --wait on it ends with exit 3.
func TestSendWaitStopsAtOneLineAsks(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	h := startBoxed(t, e, "agent-a")
	if err := os.WriteFile(filepath.Join(e.dir, "agent-a.said"), []byte("Ready.\n\n## 🔴 Needs you\n\nShall I merge the branch?"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "--wait", "--timeout", "20s", "agent-a", "go on"); code != 3 {
		t.Errorf("send --wait: exit %d, %q; want 3, waits on the user", code, stderr)
	}
	if flag, reason := e.paneOpt(t, h.pane, "@attention"), e.paneOpt(t, h.pane, "@attention_reason"); flag != "needs-you" || reason != "Shall I merge the branch?" {
		t.Errorf("flag %q %q, want needs-you \"Shall I merge the branch?\"", flag, reason)
	}
}

// A turn that ends while a background shell runs and the agent's other
// Stop hooks still run stays working, held by the hooks, as a turn with
// no job does; once they are over it is done, held by the job.
func TestTurnWithJobHeldByOtherHooks(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	h := startBoxed(t, e, "agent-a")
	e.write(t, "beside")
	e.write(t, "tasks")
	e.MustTmux(t, "send-keys", "-t", h.pane, "-l", "go on")
	e.MustTmux(t, "send-keys", "-t", h.pane, "Enter")
	e.waitExists(t, "agent-a.stopped")
	if got := e.paneOpt(t, h.pane, "@attention") + " " + e.paneOpt(t, h.pane, "@agent_held"); got != "working hook" {
		t.Errorf("flag and hold = %q while the other hook runs, want \"working hook\"", got)
	}
	e.remove(t, "beside")
	tmuxtest.WaitFor(t, 5*time.Second, "done, held by the job", func() bool {
		return e.paneOpt(t, h.pane, "@attention") == "done" && e.paneOpt(t, h.pane, "@agent_held") == "tasks"
	})
}

// An agent whose turn ended while its subagents run idles at its input box,
// though its status file says busy: a prompt held during the turn goes in
// at the turn's end, and a send after it is typed in at once.
func TestSendReachesAgentBesideSubagents(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	h := startBoxed(t, e, "agent-a")
	e.write(t, "subagents")
	e.write(t, "turn.hold")
	e.MustTmux(t, "send-keys", "-t", h.pane, "-l", "search")
	e.MustTmux(t, "send-keys", "-t", h.pane, "Enter")
	tmuxtest.WaitFor(t, 5*time.Second, "the turn", func() bool { return e.paneOpt(t, h.pane, "@attention") == "working" })
	if _, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "agent-a", "first"); code != 0 || !strings.Contains(stderr, "held") {
		t.Fatalf("a send during the turn: exit %d, %q; want 0 and held", code, stderr)
	}
	e.remove(t, "turn.hold")
	tmuxtest.WaitFor(t, 10*time.Second, "the held prompt typed in and its turn done", func() bool {
		return h.got("first") && e.paneOpt(t, h.pane, "@attention") == "done"
	})
	if _, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "agent-a", "second"); code != 0 || strings.Contains(stderr, "held") {
		t.Errorf("a send beside subagents: exit %d, %q; want 0, typed in", code, stderr)
	}
	if lines := h.lines(); !slices.Equal(lines, []string{"search", "first", "second"}) {
		t.Errorf("the agent got %q, want search, first, second", lines)
	}
}

// Subagents that run on do not end a turn that the agent's other Stop hooks
// hold: it is done once those are over.
func TestTurnWithSubagentsHeldByOtherHooks(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	h := startBoxed(t, e, "agent-a")
	e.write(t, "beside")
	e.write(t, "subagents")
	e.MustTmux(t, "send-keys", "-t", h.pane, "-l", "search")
	e.MustTmux(t, "send-keys", "-t", h.pane, "Enter")
	e.waitExists(t, "agent-a.stopped")
	if got := e.paneOpt(t, h.pane, "@attention"); got != "working" {
		t.Errorf("flag = %q while the other hook runs, want working", got)
	}
	e.remove(t, "beside")
	tmuxtest.WaitFor(t, 5*time.Second, "done", func() bool { return e.paneOpt(t, h.pane, "@attention") == "done" })
}

// wantAsksDropped fails unless pane is done with no needs-you parked for
// later: a turn that asks nothing drops the asks of an earlier one. The
// sweep takes the lock after the turn end's hook let it go.
func (e *env) wantAsksDropped(t *testing.T, pane string) {
	t.Helper()
	if _, stderr, code := e.tmuxAgentIn(t, e.pane, "", "sweep"); code != 0 {
		t.Fatalf("sweep: exit %d, %q", code, stderr)
	}
	if flag, parked := e.paneOpt(t, pane, "@attention"), e.paneOpt(t, pane, "@attention_after_turn"); flag != "done" || parked != "" {
		t.Errorf("after a turn with no asks: flag %q, parked %q; want done and none", flag, parked)
	}
}
