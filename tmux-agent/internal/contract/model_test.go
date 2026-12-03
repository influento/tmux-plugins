package contract

import (
	"os"
	"path/filepath"
	"testing"
)

// A session's start sets the pane's model: the model of the transcript's
// last main-agent call and that call's effort, as the panel shows them.
func TestModelOfPane(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	transcript := filepath.Join(e.dir, "s.jsonl")
	line := `{"type":"assistant","isSidechain":false,"effort":"medium","perTurnEffort":"high","message":{"model":"claude-opus-5-5","usage":{"input_tokens":10,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"output_tokens":1}}}` + "\n"
	if err := os.WriteFile(transcript, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	hooks := e.hooks(t, "start.jsonl", hookEvent("SessionStart", sessionA, "source", "startup", "cwd", e.Home, "transcript_path", transcript))
	e.launch(t, "rc", "STUB_MODE=wait STUB_HOOK="+shellQuote(hooks)+" tmux-agent run claude")
	e.file(t, "agent.pid")
	e.wantOpt(t, "@agent_model", "opus 5.5 high")
}
