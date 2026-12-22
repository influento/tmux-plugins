package contract

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
)

// hookStandIn is an agent that sends one hook for each line typed in, as
// "EVENT FIELDS", after a SessionStart. Each hook's environment carries
// its number, STUB_HOOK_NO, for note; once it ends, the stand-in
// writes sent.NO.
const hookStandIn = `#!/usr/bin/env bash
set -uo pipefail
d=%[1]s sid=%[2]s ag=$(basename "$0")
# agy usage, which a turn's end starts: slow, and no hook
[[ $ag == agy && ${1-} == usage ]] && { sleep 3; exit 1; }
tr=$d/$ag.transcript
: > "$tr"
stty -echo
send() {
  local p
  if [[ $ag == agy ]]; then
    p="{\"hookEventName\":\"$2\",\"conversationId\":\"$sid\",\"transcriptPath\":\"$tr\",\"cwd\":\"$PWD\"${3-}}"
  else
    p="{\"hook_event_name\":\"$2\",\"session_id\":\"$sid\",\"transcript_path\":\"$tr\",\"cwd\":\"$PWD\"${3-}}"
  fi
  STUB_HOOK_NO=$1 tmux-agent hook "$ag" <<< "$p" > /dev/null
  : > "$d/sent.$1"
}
send 0 SessionStart ',"source":"startup"'
n=0
while IFS= read -r line; do
  n=$((n + 1))
  fields=
  [[ $line == *" "* ]] && fields=${line#* }
  send "$n" "${line%%%% *}" "$fields"
done
`

// hookCalls is an agent in a pane of its own that sends the hooks the
// test types, and counts the tmux calls each one makes.
type hookCalls struct {
	*env
	pane string
	sent int

	mu    sync.Mutex
	calls map[string][]string // by the hook's number, as sent.N has it
	slow  bool                // each call takes 200 ms more
}

// note keeps a call that a hook process made, with STUB_HOOK_NO in its
// environment.
func (h *hookCalls) note(c tmuxtest.Sent) bool {
	argv, _ := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", c.PID)) // a process that is gone: no hook
	if !strings.Contains(string(argv), "\x00hook\x00") {
		return true
	}
	environ, _ := os.ReadFile(fmt.Sprintf("/proc/%d/environ", c.PID))
	h.mu.Lock()
	for kv := range strings.SplitSeq(string(environ), "\x00") {
		if no, ok := strings.CutPrefix(kv, "STUB_HOOK_NO="); ok {
			h.calls[no] = append(h.calls[no], strings.Join(c.Args, " "))
		}
	}
	slow := h.slow
	h.mu.Unlock()
	if slow {
		time.Sleep(200 * time.Millisecond)
	}
	return true
}

func newHookCalls(t *testing.T, agent string) *hookCalls {
	t.Helper()
	e := newEnv(t)
	h := &hookCalls{env: e, calls: map[string][]string{}}
	if err := os.WriteFile(filepath.Join(e.Bin, agent), fmt.Appendf(nil, hookStandIn, e.dir, sessionA), 0o755); err != nil {
		t.Fatal(err)
	}
	e.Relay(t, h.note)
	out, stderr, code := e.start(t, "--name", "proj-b", "--cwd", e.Home, "--timeout", "10s", "--", agent)
	if code != 0 {
		t.Fatalf("start: exit %d, %q", code, stderr)
	}
	h.pane = out
	h.waitSent(t, "0", "SessionStart")
	return h
}

// waitSent waits until the stand-in sent hook no.
func (h *hookCalls) waitSent(t *testing.T, no, what string) {
	t.Helper()
	tmuxtest.WaitFor(t, 10*time.Second, "the hook of "+what, func() bool {
		_, err := os.Stat(filepath.Join(h.dir, "sent."+no))
		return err == nil
	})
}

// send types one hook into the stand-in and returns the tmux calls it made.
func (h *hookCalls) send(t *testing.T, line string) []string {
	t.Helper()
	h.sent++
	no := strconv.Itoa(h.sent)
	h.MustTmux(t, "send-keys", "-t", h.pane, "-l", line)
	h.MustTmux(t, "send-keys", "-t", h.pane, "Enter")
	h.waitSent(t, no, line)
	return h.callsOf(no)
}

func (h *hookCalls) callsOf(no string) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.calls[no])
}

// atMost fails when a hook made more than limit tmux calls under the
// lock: the read of the server's folders comes before it, first.
func atMost(t *testing.T, what string, calls []string, limit int) {
	t.Helper()
	if len(calls) > 0 && calls[0] == "show-environment -g" {
		calls = calls[1:]
	}
	if len(calls) > limit {
		t.Errorf("%s made %d tmux calls, want at most %d:\n%s", what, len(calls), limit, strings.Join(calls, "\n"))
	}
}

// A hook holds tmux-agent's lock while it runs, so agents whose turns end
// together wait on each other's tmux calls: a hook that changes a pane's
// state makes few, and a tool call while the agent works makes one.
func TestHookTmuxCallsClaude(t *testing.T) {
	t.Parallel()
	h := newHookCalls(t, "claude")
	atMost(t, "SessionStart", h.callsOf("0"), 6)
	h.send(t, `UserPromptSubmit ,"prompt_id":"p1","prompt":"go"`)
	atMost(t, "PreToolUse while working", h.send(t, `PreToolUse ,"tool_name":"Bash","tool_input":{"command":"ls"}`), 1)
	h.send(t, `PostToolUse ,"tool_name":"Bash","tool_input":{"command":"ls"},"tool_response":{}`)
	atMost(t, "Stop of a working turn", h.send(t, `Stop ,"prompt_id":"p1","last_assistant_message":"done"`), 7)
	if got := h.paneOpt(t, h.pane, "@attention"); got != "done" {
		t.Fatalf("the flag after Stop = %q, want done", got)
	}
	atMost(t, "UserPromptSubmit after a done turn", h.send(t, `UserPromptSubmit ,"prompt_id":"p2","prompt":"again"`), 7)
	if got := h.paneOpt(t, h.pane, "@attention"); got != "working" {
		t.Fatalf("the flag after the prompt = %q, want working", got)
	}
	atMost(t, "PreToolUse while working", h.send(t, `PreToolUse ,"tool_name":"Read","tool_input":{"file_path":"x"}`), 1)
	atMost(t, "Stop of a working turn", h.send(t, `Stop ,"prompt_id":"p2","last_assistant_message":"done"`), 7)
}

func TestHookTmuxCallsAgy(t *testing.T) {
	t.Parallel()
	h := newHookCalls(t, "agy")
	h.send(t, `PreInvocation ,"invocationNum":0,"lastUserInput":"go"`)
	atMost(t, "PreToolUse while working", h.send(t, `PreToolUse ,"toolCall":{"name":"run_command","args":{}}`), 1)
	h.send(t, `PostToolUse ,"toolCall":{"name":"run_command","args":{}}`)
	atMost(t, "Stop of a working turn", h.send(t, `Stop ,"terminationReason":"STOP","fullyIdle":true`), 7)
	if got := h.paneOpt(t, h.pane, "@attention"); got != "done" {
		t.Fatalf("the flag after Stop = %q, want done", got)
	}
	atMost(t, "PreInvocation after a done turn", h.send(t, `PreInvocation ,"invocationNum":0,"lastUserInput":"again"`), 7)
	if got := h.paneOpt(t, h.pane, "@attention"); got != "working" {
		t.Fatalf("the flag after the prompt = %q, want working", got)
	}
	atMost(t, "PreToolUse while working", h.send(t, `PreToolUse ,"toolCall":{"name":"view_file","args":{}}`), 1)
	atMost(t, "Stop of a working turn", h.send(t, `Stop ,"terminationReason":"STOP","fullyIdle":true`), 7)
}

// The agy usage that an agy turn's end starts runs outside the agent: it
// is no run of the turn's, which would hold the turn working. Its hook's
// tmux calls are slow here, so agy usage has started before the hook
// looks for runs.
func TestAgyLimitsHoldNoTurn(t *testing.T) {
	t.Parallel()
	h := newHookCalls(t, "agy")
	h.send(t, `PreInvocation ,"invocationNum":0,"lastUserInput":"go"`)
	h.mu.Lock()
	h.slow = true
	h.mu.Unlock()
	h.send(t, `Stop ,"terminationReason":"STOP","fullyIdle":true`)
	if got, runs := h.paneOpt(t, h.pane, "@attention"), h.paneOpt(t, h.pane, "@agent_nested"); got != "done" || runs != "" {
		t.Errorf("after Stop the flag is %q and the runs %q; want done and none", got, runs)
	}
}
