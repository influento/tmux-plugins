package contract

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/shell"
	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
)

// heldPane is a named stub that draws Claude Code's input box, in a
// window of its own, and the env it runs in.
type heldPane struct {
	*env
	pane, tag string
}

// startBoxed starts a named stub (an input box, a status file) in window
// name, as a user does, and waits for its box.
func startBoxed(t *testing.T, e *env, name string) *heldPane {
	t.Helper()
	return startBoxedAs(t, e, name, sessionA)
}

// startBoxedAs is startBoxed with the agent's session.
func startBoxedAs(t *testing.T, e *env, name, session string) *heldPane {
	t.Helper()
	pane := e.MustTmux(t, "new-window", "-d", "-t", "proj-a:", "-n", name, "-P", "-F", "#{pane_id}")
	e.WaitForContent(t, pane, "$")
	e.MustTmux(t, "send-keys", "-t", pane, "-l", "TMUX_AGENT_DEBUG=1 STUB_MODE=named STUB_TAG="+name+" STUB_SESSION="+session+" tmux-agent run claude")
	e.MustTmux(t, "send-keys", "-t", pane, "Enter")
	e.waitExists(t, name+".drawn")
	tmuxtest.WaitFor(t, 10*time.Second, name+"'s session", func() bool { return e.paneOpt(t, pane, "@agent_session") == session })
	return &heldPane{env: e, pane: pane, tag: name}
}

// send runs tmux-agent send with args as a tool
// call of the stub in h, below its agent process, as an agent does, and
// returns its exit code and error output.
func (h *heldPane) send(t *testing.T, args ...string) (int, string) {
	t.Helper()
	for _, f := range []string{".tool.rc", ".tool.err"} {
		if err := os.Remove(filepath.Join(h.dir, h.tag+f)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
	}
	h.typeLine(t, "tool tmux-agent send "+shell.Join(args))
	code := h.number(t, h.tag+".tool.rc")
	stderr, err := os.ReadFile(filepath.Join(h.dir, h.tag+".tool.err")) // written before rc
	if err != nil {
		t.Fatal(err)
	}
	return code, string(stderr)
}

// typeLine types a line into the stub, as the user would with send-keys,
// and waits for its box.
func (h *heldPane) typeLine(t *testing.T, line string) {
	t.Helper()
	h.sayTo(t, h.pane, h.tag, line)
}

// lines is what the stub got, one line a prompt or a command.
func (h *heldPane) lines() []string {
	b, _ := os.ReadFile(filepath.Join(h.dir, h.tag+".lines"))
	return strings.Fields(strings.ReplaceAll(string(b), " ", "_"))
}

// got reports whether the stub got the line text.
func (h *heldPane) got(text string) bool {
	for _, l := range h.lines() {
		if l == strings.ReplaceAll(text, " ", "_") {
			return true
		}
	}
	return false
}

// seenByWatcher writes the agent's transcript, which its watcher reads,
// and waits until that look kept the prompt held: the watcher looked at
// the draft that stands, and no look runs on.
func (h *heldPane) seenByWatcher(t *testing.T) {
	t.Helper()
	held := func() int { return strings.Count(h.log(t), "prompt "+h.pane+": held, ") }
	before := held()
	h.writeTranscript(t)
	tmuxtest.WaitFor(t, 5*time.Second, h.tag+"'s watcher to look at the held prompt", func() bool { return held() > before })
}

// log is tmux-agent's log.
func (h *heldPane) log(t *testing.T) string {
	t.Helper()
	b, _ := os.ReadFile(filepath.Join(h.StateHome, "tmux-agent", "log"))
	return string(b)
}

// writeTranscript writes a model call to the agent's transcript, which
// wakes its watcher.
func (h *heldPane) writeTranscript(t *testing.T) {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(h.dir, h.tag+".transcript"), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = fmt.Fprintf(f, `{"type":"assistant","isSidechain":false,"message":{"id":"msg_w","usage":{"input_tokens":10000,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"output_tokens":1}}}`+"\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		t.Fatal(err)
	}
}

// flag is the pane's flag and its reason.
func (h *heldPane) flag(t *testing.T) string {
	t.Helper()
	return h.paneOpt(t, h.pane, "@attention") + " " + h.paneOpt(t, h.pane, "@attention_reason")
}

// callerWindow is the name of the window prompt runs from. A fixed name:
// the window starts as sh, and tmux renames it bash a moment later. A
// send from it is the user's: no agent runs it.
const callerWindow = "proj-a-caller"

// A prompt to an agent whose input box holds the user's draft, or whose
// user just typed, is held: it types nothing, and the pane is needs-you
// until the watcher types it, once the agent idles at an empty box with
// no key for a moment.
func TestPromptHeld(t *testing.T) {
	t.Parallel()
	t.Run("draft", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		h := startBoxed(t, e, "agent-a")
		h.typeLine(t, "draft hello")
		e.MustTmux(t, "rename-window", "-t", e.pane, callerWindow)
		start := time.Now()
		out, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "agent-a", "peer says hi")
		if code != 0 || !strings.Contains(out+stderr, "held") {
			t.Fatalf("exit %d, %q %q; want 0 and held", code, out, stderr)
		}
		if took := time.Since(start); took > 3*time.Second {
			t.Errorf("prompt took %v, want it at once", took)
		}
		if h.got("peer says hi") || h.got("hellopeer says hi") {
			t.Errorf("the agent got %q", h.lines())
		}
		if screen := e.MustTmux(t, "capture-pane", "-p", "-t", h.pane); !strings.Contains(screen, "❯ hello") {
			t.Errorf("the box lost the draft:\n%s", screen)
		}
		if got, want := h.flag(t), "needs-you prompt from the user waits behind your draft"; got != want {
			t.Errorf("flag = %q, want %q", got, want)
		}
	})
	t.Run("left", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		e.MustTmux(t, "set-option", "-g", "focus-events", "on")
		if _, stderr, code := e.tmuxAgent(t, "tmux-init"); code != 0 {
			t.Fatalf("tmux-init: exit %d, %s", code, stderr)
		}
		h := startBoxed(t, e, "agent-a")
		e.MustTmux(t, "select-window", "-t", h.pane)
		c := e.Attach(t, "proj-a", 120, 40)
		c.Focus(t)
		h.typeLine(t, "draft hello")
		held := time.Now()
		if _, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "agent-a", "peer says hi"); code != 0 {
			t.Fatalf("exit %d, %q", code, stderr)
		}
		h.seenByWatcher(t)
		h.typeLine(t, "clear")
		left := time.Now()
		e.MustTmux(t, "select-window", "-t", e.pane)
		tmuxtest.WaitFor(t, 3*time.Second, "the held prompt after the user left", func() bool { return h.got("peer says hi") })
		if took := time.Since(left); took > 3*time.Second {
			t.Errorf("delivered %v after the user left, want 3s or less", took)
		}
		if took := time.Since(held); took >= 5*time.Second {
			t.Errorf("delivered %v after the hold: by the held prompt's own look, not the user's leaving", took)
		}
	})
	t.Run("sent", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		h := startBoxed(t, e, "agent-a")
		h.typeLine(t, "draft hello")
		if _, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "agent-a", "peer says hi"); code != 0 {
			t.Fatalf("exit %d, %q", code, stderr)
		}
		h.typeLine(t, " world") // the draft, sent
		tmuxtest.WaitFor(t, 10*time.Second, "the held prompt", func() bool { return h.got("peer says hi") })
		if got := h.lines(); len(got) != 3 || got[1] != "hello_world" || got[2] != "peer_says_hi" {
			t.Errorf("the agent got %q, want the draft's turn, then the held prompt", got)
		}
	})
	t.Run("keys", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		h := startBoxed(t, e, "agent-a")
		e.MustTmux(t, "select-window", "-t", h.pane)
		c := e.Attach(t, "proj-a", 120, 40)
		// The user types until send looked, however long it takes to start:
		// a key, and its erase, so the box stays empty.
		var keyAt time.Time
		sent, typed := make(chan struct{}), make(chan struct{})
		c.Type(t, "x\x7f")
		go func() {
			defer close(typed)
			for {
				keyAt = time.Now()
				c.Type(t, "x\x7f")
				select {
				case <-sent:
					return
				case <-time.After(300 * time.Millisecond):
				}
			}
		}()
		out, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "agent-a", "peer says hi")
		close(sent)
		<-typed
		if code != 0 || !strings.Contains(out+stderr, "held") {
			t.Fatalf("exit %d, %q %q; want 0 and held", code, out, stderr)
		}
		tmuxtest.WaitFor(t, 10*time.Second, "the held prompt", func() bool { return h.got("peer says hi") })
		if gap := time.Since(keyAt); gap < time.Second {
			t.Errorf("typed %v after the user's key, want a pause", gap)
		}
	})
	t.Run("expired", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		e.MustTmux(t, "set-option", "-g", "@agent_prompt_hold", "2s")
		h := startBoxed(t, e, "agent-a")
		h.typeLine(t, "draft hello")
		if _, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "agent-a", "peer says hi"); code != 0 {
			t.Fatalf("exit %d, %q", code, stderr)
		}
		tmuxtest.WaitFor(t, 6*time.Second, "the needs-you flag to go", func() bool { return !strings.Contains(h.flag(t), "waits behind") })
		h.typeLine(t, "clear")
		logged := func() bool {
			b, _ := os.ReadFile(filepath.Join(e.StateHome, "tmux-agent", "log"))
			return strings.Contains(string(b), "dropped") && strings.Contains(string(b), "held")
		}
		tmuxtest.WaitFor(t, 2*time.Second, "the drop in the log", logged)
		if got := e.paneOpt(t, h.pane, "@agent_prompt_held"); got != "" {
			t.Errorf("@agent_prompt_held = %q after the drop", got)
		}
		if h.got("peer says hi") {
			t.Errorf("the agent got the dropped prompt: %q", h.lines())
		}
	})
	t.Run("placeholder", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		h := startBoxed(t, e, "agent-a")
		h.typeLine(t, "placeholder")
		out, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "agent-a", "peer says hi")
		if code != 0 || strings.Contains(out+stderr, "held") {
			t.Fatalf("exit %d, %q %q; want 0, not held", code, out, stderr)
		}
		if !h.got("peer says hi") {
			t.Errorf("the agent got %q, want the prompt at once", h.lines())
		}
	})
}

func TestPromptHeldWait(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	h := startBoxed(t, e, "agent-a")
	h.typeLine(t, "draft hello")
	done := e.promptBackground(t, "--wait", "--timeout", "14s", "agent-a", "peer says hi")
	tmuxtest.WaitFor(t, 5*time.Second, "the hold", func() bool { return strings.Contains(h.flag(t), "waits behind") })
	h.seenByWatcher(t)
	h.typeLine(t, "clear")
	r := <-done
	if r.code != 0 || r.out != "done: peer says hi" {
		t.Errorf("exit %d, %q, %q; want 0 and the answer", r.code, r.out, r.stderr)
	}
}

func TestPromptHeldCleared(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	h := startBoxed(t, e, "agent-a")
	h.typeLine(t, "draft hello")
	if _, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "agent-a", "peer says hi"); code != 0 {
		t.Fatalf("exit %d, %q", code, stderr)
	}
	h.seenByWatcher(t)
	h.typeLine(t, "clear") // no event, no file: only the held prompt's own look sees it
	if h.got("peer says hi") {
		t.Fatal("fixture: delivered before the draft was cleared")
	}
	tmuxtest.WaitFor(t, 12*time.Second, "the held prompt", func() bool { return h.got("peer says hi") })
	tmuxtest.WaitFor(t, 2*time.Second, "the working flag", func() bool {
		return strings.HasPrefix(h.flag(t), "working") || strings.HasPrefix(h.flag(t), "done")
	})
	if f := h.flag(t); strings.Contains(f, "waits behind") {
		t.Errorf("flag = %q after the delivery", f)
	}
	tmuxtest.WaitFor(t, 5*time.Second, "the held prompt's turn to end", func() bool { return strings.HasPrefix(h.flag(t), "done") })
	if f := h.flag(t); strings.Contains(f, "waits behind") || !strings.HasPrefix(f, "done") {
		t.Errorf("flag = %q after the held prompt's turn, want done", f)
	}
}

// A held prompt is typed in after a tmux-agent command ran on the
// server from a shell with another runtime folder, as a demo's
// `tmux-init` did with its own XDG_RUNTIME_DIR and the user's $TMUX.
func TestPromptHeldForeignRuntime(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	h := startBoxed(t, e, "agent-a")
	h.typeLine(t, "draft hello")
	if _, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "agent-a", "peer says hi"); code != 0 {
		t.Fatalf("exit %d, %q", code, stderr)
	}
	h.seenByWatcher(t)
	cmd := e.Command(t, e.pane, "tmux-agent", "tmux-init")
	cmd.Env = append(cmd.Env, "XDG_RUNTIME_DIR="+filepath.Join(e.RuntimeDir, "o"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("tmux-init: %v: %s", err, out)
	}
	// A watcher looked since: the pane's, which keeps the prompt held, or
	// one of the other runtime folder, which finds none held there.
	before := strings.Count(h.log(t), "prompt "+h.pane+": held, ")
	h.writeTranscript(t)
	tmuxtest.WaitFor(t, 5*time.Second, "a watcher's look", func() bool {
		return strings.Count(h.log(t), "prompt "+h.pane+": held, ") > before || !strings.Contains(h.flag(t), "waits behind")
	})
	h.typeLine(t, "clear")
	tmuxtest.WaitFor(t, 12*time.Second, "the held prompt", func() bool { return h.got("peer says hi") })
}

// A held prompt waits for the pane's agent, not for its session: a
// /clear or /resume ends the session, and the agent runs on to take it.
func TestPromptHeldOutlivesSession(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	h := startBoxed(t, e, "agent-a")
	h.typeLine(t, "draft hello")
	if _, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "agent-a", "peer says hi"); code != 0 {
		t.Fatalf("send: exit %d, %q", code, stderr)
	}
	for _, reason := range []string{"clear", "resume"} {
		b, err := json.Marshal(hookEvent("SessionEnd", sessionA, "reason", reason))
		if err != nil {
			t.Fatal(err)
		}
		if _, stderr, code := e.tmuxAgentIn(t, h.pane, string(b), "hook", "claude"); code != 0 {
			t.Fatalf("hook: exit %d, %q", code, stderr)
		}
		if n := e.paneOpt(t, h.pane, "@agent_prompt_held"); n != "1" {
			t.Errorf("after SessionEnd %s: %q held, want 1", reason, n)
		}
	}
}

// agyStandIn draws agy's screen: an empty input box, the queued prompt
// that agy 1.5.28 draws above it, or a dialog with no box, as the file
// $tag.screen says (empty, queued, dialog). It takes each line typed in
// as a prompt: it notes it in $tag.lines and sends the hooks of a turn.
// "asks TEXT" is a turn whose answer ends with a Needs you section; the
// warm ping's answer is "ok". Each prompt goes into the transcript as agy
// writes it, before its hook, and each answer's call reads the tokens in
// $tag.tokens (none without).
// "tool COMMAND" is a turn whose tool call runs COMMAND below the agent,
// then waits while turn.hold is there, as the Claude Code stub's. A fresh
// one (started 0) sends SessionStart only at its first prompt, as agy
// does for a new chat.
const agyStandIn = `#!/usr/bin/env bash
set -uo pipefail
[[ ${1-} == usage ]] && exit 1 # the limits' reading, which a turn's end starts
d=%[1]s tag=%[2]s sid=%[3]s started=%[4]s
tr=$d/$tag.agy.jsonl
: > "$tr"
stty -echo
hook() {
  printf '{"hookEventName":"%%s","conversationId":"%%s","transcriptPath":"%%s","cwd":"%%s"%%s}\n' "$1" "$sid" "$tr" "$PWD" "${2-}" | tmux-agent hook agy > /dev/null
}
[[ $started == 1 ]] && hook SessionStart
step=0
taken=()
rule=$(printf '─%%.0s' {1..60})
shown=-
draw() {
  local s
  s=$(cat "$d/$tag.screen" 2> /dev/null)
  [[ $s == "$shown" ]] && return
  shown=$s
  printf '\e[2J\e[H'
  case $s in
    queued) printf '\e[90m▸ a queued question (alt+m to send immediately)\e[39m\n%%s\n\e[94m>\e[39m\n%%s\n  Press up to edit queued messages\n' "$rule" "$rule" ;;
    new) printf '  Antigravity CLI 1.5.25\n\n\n%%s\n\e[94m>\e[39m\n%%s\n? for shortcuts\n' "$rule" "$rule" ;;
    dialog) printf '  Gemini 4 Neon\n  Gemini 4 Hydrogen\nKeyboard: ↑/↓ Navigate  enter Select  esc Go Back\n' ;;
    *) printf '%%s\n\e[94m>\e[39m\n%%s\n? for shortcuts\n' "$rule" "$rule" ;;
  esac
}
rewind() {
  local saved c sel i restored
  local -a items=("${taken[@]}" "(current)")
  sel=$((${#items[@]} - 1))
  draw_rewind() {
    printf '\e[2J\e[HRewind Conversation\n\n'
    for i in "${!items[@]}"; do
      if [[ $i == "$sel" ]]; then printf '> %%s\n' "${items[i]}"; else printf '  %%s\n' "${items[i]}"; fi
    done
  }
  saved=$(stty -g)
  stty -icanon -echo
  draw_rewind
  while IFS= read -rsn1 c; do
    if [[ $c == $'\e' ]]; then
      if ! read -rsn2 -t 0.1 c; then break; fi
      case $c in
        '[A') ((sel > 0)) && sel=$((sel - 1)) ;;
        '[B') ((sel < ${#items[@]} - 1)) && sel=$((sel + 1)) ;;
      esac
      draw_rewind
      continue
    fi
    [[ -z $c ]] || continue
    ((sel == ${#items[@]} - 1)) && break
    restored=${items[sel]}
    printf '%%s\n' "$restored" >> "$d/$tag.rewound"
    taken=("${taken[@]:0:sel}")
    printf '\e[2J\e[H%%s\n\e[94m>\e[39m %%s\n%%s\n' "$rule" "$restored" "$rule"
    while IFS= read -rsn1 c; do
      if [[ $c == $'\x15' ]]; then
        break
      fi
    done
    stty "$saved"
    shown=-
    draw
    return
  done
  stty "$saved"
  shown=-
  draw
}
draw
buf=
while :; do
  if IFS= read -r -t 0.05 part; then
    line=$buf$part
    buf=
    line=${line//$'\e'/}
    line=${line//\[200~/}
    line=${line//\[201~/}
    printf '%%s\n' "$line" >> "$d/$tag.lines"
    if [[ $line == "/rewind" ]]; then
      rewind
      continue
    fi
    taken+=("$line")
    if [[ $shown == new ]]; then # agy draws the chat once it takes a prompt
      rm -f "$d/$tag.screen"
      draw
    fi
    [[ -e $d/$tag.sid ]] && sid=$(cat "$d/$tag.sid") # the chat after a /new
    [[ $started == 1 ]] || { started=1; hook SessionStart; }
    printf '{"step_index":%%d,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"%%s","content":"<USER_REQUEST>\\n%%s\\n</USER_REQUEST>"}\n' "$((step++))" "$(date -u +%%Y-%%m-%%dT%%H:%%M:%%SZ)" "$line" >> "$tr"
    hook PreInvocation ",\"invocationNum\":0,\"lastUserInput\":\"$line\""
    if [[ $line == "tool "* ]]; then
      bash -c "${line#tool }" > "$d/$tag.tool.out" 2> "$d/$tag.tool.err"
      echo "$?" > "$d/$tag.tool.rc"
      while [[ -e $d/turn.hold ]]; do sleep 0.02; done
    fi
    content="reply: $line"
    [[ $line == "asks "* ]] && content="Written.\\n\\n## 🔴 Needs you\\n\\n- **${line#asks }**"
    [[ $line == "Reply with only: ok" ]] && content=ok
    tokens=$(cat "$d/$tag.tokens" 2> /dev/null || echo 0)
    printf '{"step_index":%%d,"type":"PLANNER_RESPONSE","created_at":"%%s","model":"gemini-4-neon-medium","input_tokens":%%d,"output_tokens":1,"content":"%%s"}\n' "$((step++))" "$(date -u +%%Y-%%m-%%dT%%H:%%M:%%SZ)" "$tokens" "$content" >> "$tr"
    hook Stop ',"terminationReason":"STOP","fullyIdle":true'
    shown=-
  else
    buf+=$part
  fi
  draw
done
`

// agyPane is an agy stand-in in a window of its own.
type agyPane struct {
	*env
	pane, tag string
}

// startAgy starts the agy stand-in in window name, its box empty.
func startAgy(t *testing.T, e *env, name string) *agyPane {
	t.Helper()
	a := startAgyStandIn(t, e, name, true)
	tmuxtest.WaitFor(t, 5*time.Second, name+"'s session", func() bool { return e.paneOpt(t, a.pane, "@agent_session") == sessionA })
	return a
}

// startAgyStandIn starts the agy stand-in in window name, its box empty;
// started: it sends SessionStart at once, else at its first prompt.
func startAgyStandIn(t *testing.T, e *env, name string, started bool) *agyPane {
	t.Helper()
	flag := "0"
	if started {
		flag = "1"
	}
	if err := os.WriteFile(filepath.Join(e.Bin, "agy"), fmt.Appendf(nil, agyStandIn, e.dir, name, sessionA, flag), 0o755); err != nil {
		t.Fatal(err)
	}
	out, stderr, code := e.start(t, "--name", name, "--cwd", e.Home, "--timeout", "10s", "--", "agy")
	if code != 0 {
		t.Fatalf("start: exit %d, %q", code, stderr)
	}
	return &agyPane{env: e, pane: out, tag: name}
}

// show has the stand-in draw screen, and waits until the pane shows want.
func (a *agyPane) show(t *testing.T, screen, want string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(a.dir, a.tag+".screen"), []byte(screen), 0o600); err != nil {
		t.Fatal(err)
	}
	a.WaitForContent(t, a.pane, want)
}

// lines are the prompts the stand-in got.
func (a *agyPane) lines() string {
	b, _ := os.ReadFile(filepath.Join(a.dir, a.tag+".lines"))
	return string(b)
}

// flag is the pane's flag and its reason.
func (a *agyPane) flag(t *testing.T) string {
	t.Helper()
	return a.paneOpt(t, a.pane, "@attention") + " " + a.paneOpt(t, a.pane, "@attention_reason")
}

// A prompt to an agy whose user queued a prompt during its turn, or that
// shows no input box, is held until agy shows an empty box: agy would
// send a queued prompt and the text as one, and a dialog would take it.
func TestPromptHeldAgyQueued(t *testing.T) {
	t.Parallel()
	promptHeldAgy(t, "queued", "alt+m to send immediately", "waits behind your draft", true)
}

func TestPromptHeldAgyNoBox(t *testing.T) {
	t.Parallel()
	promptHeldAgy(t, "dialog", "Gemini 4 Hydrogen", "waits for the input box", false)
}

// promptHeldAgy holds a prompt to an agy that shows screen, until it shows
// an empty box. atOnce: flagged as send holds it, not after a second look.
func promptHeldAgy(t *testing.T, screen, shows, reason string, atOnce bool) {
	t.Helper()
	e := newEnv(t)
	e.MustTmux(t, "rename-window", "-t", e.pane, callerWindow)
	// The watcher logs each look that keeps a prompt held.
	e.MustTmux(t, "set-environment", "-g", "TMUX_AGENT_DEBUG", "1")
	a := startAgy(t, e, "agy-a")
	a.show(t, screen, shows)
	if _, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "agy-a", "peer says hi"); code != 0 {
		t.Fatalf("send: exit %d, %q; want 0", code, stderr)
	}
	if got := a.lines(); got != "" {
		t.Errorf("the stand-in got %q, want nothing while it shows %s", got, screen)
	}
	want := "needs-you prompt from the user " + reason
	if got := a.flag(t); atOnce && got != want {
		t.Errorf("flag = %q, want %q", got, want)
	} else if !atOnce && strings.HasPrefix(got, "needs-you") {
		t.Errorf("flag = %q as send held the prompt, want none before a second look", got)
	}
	tmuxtest.WaitFor(t, 3*time.Second, "the flag "+want, func() bool { return a.flag(t) == want })
	tmuxtest.WaitFor(t, 5*time.Second, "the watcher to keep the prompt held", func() bool {
		b, _ := os.ReadFile(filepath.Join(e.StateHome, "tmux-agent", "log"))
		return strings.Contains(string(b), "prompt "+a.pane+": held, ")
	})
	if got := a.lines(); got != "" {
		t.Errorf("the stand-in got %q from the watcher while it shows %s", got, screen)
	}
	a.show(t, "empty", "? for shortcuts")
	tmuxtest.WaitFor(t, 8*time.Second, "the held prompt", func() bool { return a.lines() != "" })
	if got := a.lines(); got != "peer says hi\n" {
		t.Errorf("the stand-in got %q, want the held prompt alone", got)
	}
}

// A prompt held on an agy that has sent no hook yet (a new chat, a trust
// dialog on screen) is typed once agy shows an empty box: agy sends its
// first hook only at its first prompt.
func TestPromptHeldAgyFresh(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.MustTmux(t, "rename-window", "-t", e.pane, callerWindow)
	a := startAgyStandIn(t, e, "agy-a", false)
	a.show(t, "dialog", "Gemini 4 Hydrogen")
	if _, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "agy-a", "peer says hi"); code != 0 {
		t.Fatalf("send: exit %d, %q; want 0", code, stderr)
	}
	want := "needs-you prompt from the user waits for the input box"
	tmuxtest.WaitFor(t, 3*time.Second, "the flag "+want, func() bool { return a.flag(t) == want })
	if got := a.lines(); got != "" {
		t.Errorf("the stand-in got %q while it shows a dialog, want nothing", got)
	}
	a.show(t, "empty", "? for shortcuts")
	tmuxtest.WaitFor(t, 8*time.Second, "the held prompt", func() bool { return a.lines() != "" })
	if got := a.lines(); got != "peer says hi\n" {
		t.Errorf("the stand-in got %q, want the held prompt alone", got)
	}
}

// A turn of agy's that asks nothing drops the asks of its turn before,
// which a prompt from another agent parked: as for Claude Code.
func TestPromptAgyAsksDropped(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	a := startAgy(t, e, "agy-a")
	if _, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "--wait", "--timeout", "20s", "agy-a", "asks Approve the entry"); code != 3 || !strings.Contains(stderr, "1 ask: Approve the entry") {
		t.Fatalf("the turn that asks: exit %d, %q; want 3", code, stderr)
	}
	if out, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "--wait", "--timeout", "20s", "agy-a", "review done"); code != 0 || out != "reply: review done" {
		t.Fatalf("a prompt to the idle agent: exit %d, %q, %q; want 0 and the reply", code, out, stderr)
	}
	e.wantAsksDropped(t, a.pane)
}

// Closing a pane whose launcher runs with a held prompt removes the hold file
// from the runtime folder.
func TestPromptHeldPaneClosed(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	h := startBoxed(t, e, "agent-a")
	h.typeLine(t, "draft hello")
	if _, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "agent-a", "peer says hi"); code != 0 {
		t.Fatalf("send: exit %d, %q", code, stderr)
	}
	server := e.Display(t, h.pane, "#{pid}")
	holdFile := filepath.Join(e.RuntimeDir, "tmux-agent", "prompts-"+server+"-"+strings.TrimPrefix(h.pane, "%")+".json")
	if _, err := os.Stat(holdFile); err != nil {
		t.Fatalf("hold file %s missing before close: %v", holdFile, err)
	}
	e.MustTmux(t, "kill-pane", "-t", h.pane)
	tmuxtest.WaitFor(t, 5*time.Second, "hold file to be removed after pane close", func() bool {
		_, err := os.Stat(holdFile)
		return os.IsNotExist(err)
	})
}
