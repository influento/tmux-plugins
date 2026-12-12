package contract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// TestAgyLazyStartAndSend verifies an agent whose SessionStart fires only on
// the first prompt (agy): `start` returns as soon as the TUI input box is
// rendered, other agents see it in their peer roster before any message, and
// `send --wait` delivers the first prompt, keeps working/wait intact across
// SessionStart, refreshes the session & transcript from the receipt, and
// returns the answer once Stop fires.
func TestAgyLazyStartAndSend(t *testing.T) {
	t.Parallel()
	e := newEnv(t)

	transcript := filepath.Join(e.Home, "agy-transcript.jsonl")
	stubPath := filepath.Join(e.Bin, "agy")
	script := `#!/bin/sh
set -eu
printf '────────────────────────────────────────────────────────────\n'
printf '> \n'
printf '────────────────────────────────────────────────────────────\n'
IFS= read -r line || exit 0
# Strip leading Escape (PrePasteKeys) and bracketed paste markers if present.
line=$(printf '%s' "$line" | tr -d '\r' | sed 's/^\x1b//; s/\x1b\[200~//g; s/\x1b\[201~//g')
sid="` + sessionA + `"
tr="` + transcript + `"
cwd="$PWD"
printf '{"hookEventName":"SessionStart","conversationId":"%s","transcriptPath":"%s","cwd":"%s"}\n' "$sid" "$tr" "$cwd" | tmux-agent hook agy >/dev/null
printf '{"hookEventName":"PreInvocation","conversationId":"%s","transcriptPath":"%s","cwd":"%s","invocationNum":0,"lastUserInput":"%s"}\n' "$sid" "$tr" "$cwd" "$line" | tmux-agent hook agy >/dev/null
now=$(date -u +"%Y-%m-%dT%H:%M:%SZ")
printf '{"type":"PLANNER_RESPONSE","created_at":"%s","content":"reply: %s"}\n' "$now" "$line" >> "$tr"
printf '{"hookEventName":"Stop","conversationId":"%s","transcriptPath":"%s","cwd":"%s","terminationReason":"STOP","fullyIdle":true}\n' "$sid" "$tr" "$cwd" | tmux-agent hook agy >/dev/null
sleep 60
`
	if err := os.WriteFile(stubPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. `tmux-agent start` returns once the TUI renders, with no SessionStart yet.
	out, stderr, code := e.start(t, "--name", "agy-a", "--cwd", e.Home, "--timeout", "10s", "--json", "--", "agy")
	if code != 0 {
		t.Fatalf("start exit %d: %s", code, stderr)
	}
	var started startResult
	if err := json.Unmarshal([]byte(out), &started); err != nil {
		t.Fatalf("%v: %q", err, out)
	}
	if started.Agent != "agy" || started.Name != "agy-a" || started.AgentSession != "" {
		t.Errorf("start = %+v; want agy named agy-a with empty agent_session", started)
	}
	if cwd := e.paneOpt(t, started.Pane, "@agent_cwd"); cwd != e.Home {
		t.Errorf("@agent_cwd = %q, want %q", cwd, e.Home)
	}

	// 2. Another agent sees `agy-a` in its peer roster before its first message.
	peerPayload := `{"hook_event_name":"UserPromptSubmit","session_id":"` + sessionB + `","cwd":"` + e.Home + `","prompt":"hi"}`
	peerOut, peerErr, peerCode := e.tmuxAgentIn(t, e.pane, peerPayload, "hook", "claude")
	if peerCode != 0 {
		t.Fatalf("peer hook exit %d: %s", peerCode, peerErr)
	}
	if !strings.Contains(peerOut, "`agy-a`") {
		t.Errorf("peer roster before first message = %q; want `agy-a`", peerOut)
	}

	// 3. `tmux-agent send --wait --json` delivers the first prompt, survives
	// SessionStart without clearing working/@attention_wait, and returns the answer.
	sendOut, sendErr, sendCode := e.tmuxAgentIn(t, e.pane, "", "send", "--wait", "--timeout", "10s", "--json", "agy-a", "hello agy")
	if sendCode != 0 {
		t.Fatalf("send exit %d: %s", sendCode, sendErr)
	}
	var sent promptResult
	if err := json.Unmarshal([]byte(sendOut), &sent); err != nil {
		t.Fatalf("%v: %q", err, sendOut)
	}
	if sent.AgentSession != sessionA {
		t.Errorf("send agent_session = %q, want %q", sent.AgentSession, sessionA)
	}
	if sent.Answer == nil || sent.Answer.Text != "reply: hello agy" {
		t.Errorf("send answer = %+v, want %q", sent.Answer, "reply: hello agy")
	}
	if got := e.paneOpt(t, started.Pane, "@agent_session"); got != sessionA {
		t.Errorf("@agent_session = %q, want %q", got, sessionA)
	}
}

// A start that resumes an agy session returns once agy draws its input
// box, as a new one does: the pane holds the session's transcript from
// the launch on, before any hook.
func TestAgyLazyStartResumed(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	script := `#!/bin/sh
printf '────────────────────────────────────────────────────────────\n'
printf '> \n'
printf '────────────────────────────────────────────────────────────\n'
sleep 60
`
	if err := os.WriteFile(filepath.Join(e.Bin, "agy"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	transcript := filepath.Join(e.Home, "agy-transcript.jsonl")
	if err := os.WriteFile(transcript, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	st := &store.Store{Dir: filepath.Join(e.StateHome, "tmux-agent")}
	if err := st.Save(store.Session{Agent: "agy", ID: sessionA, Cwd: e.Home, Transcript: transcript, End: "killed", Updated: time.Now().Unix()}); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	_, stderr, code := e.start(t, "--name", "agy-r", "--cwd", e.Home, "--timeout", "5s", "--", "agy", "--resume", sessionA)
	if code != 0 {
		t.Fatalf("start exit %d after %v: %s", code, time.Since(began), stderr)
	}
}
