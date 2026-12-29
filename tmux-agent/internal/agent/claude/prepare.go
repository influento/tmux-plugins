package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/influento/tmux-plugins/internal/shell"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/internal/adapter"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
)

// SessionHint: a first turn that a message starts lacks the list of
// deferred tools, and the model then thinks that it cannot answer.
func (Claude) SessionHint() string {
	return "About this session: the line \"" + prepareHead + "\" above, and the handoff after it, are tmux-agent's, not the user's. " +
		"To answer a message of another session, load SendMessage first (ToolSearch with `select:SendMessage`) and send to the address in the message's `from`; that session sees only what you send. " +
		"A notice that the previous session asked for with notify_when_idle does not come: ask again if you still wait for one."
}

// The run that prepares a session: claude -p with a prompt that its own
// hook blocks. It asks no model, and writes the session's transcript with
// the start hook's context in it (2.1.332). The reason is what the session
// shows when it opens, after Claude Code's "UserPromptSubmit operation
// blocked by hook:", so its header says that no prompt of the user's was;
// the handoff follows, for the user who comes back to the pane.
const (
	preparePrompt = "Moved here by a handoff."
	prepareHead   = "tmux-agent auto-handoff: this session continues the previous one. " +
		"Not your prompt: nothing of yours was blocked. The previous session's handoff:"
)

// The files of the run: what its hooks print.
const (
	contextFile = "context.json"
	blockFile   = "block.json"
)

// claudeEnv is what Claude Code gives the commands a session runs.
var claudeEnv = []string{"CLAUDECODE", "CLAUDE_CODE_SESSION_ID", "CLAUDE_CODE_CHILD_SESSION", "CLAUDE_CODE_ENTRYPOINT"}

// saidMax is how much of a failed run's output its error holds.
const saidMax = 500

// Prepare runs claude -p with none of the user's settings, so that no hook
// of theirs runs, and no MCP servers.
func (c Claude) Prepare(ctx context.Context, p spec.Preparation) error {
	files := map[string]hookOutput{
		contextFile: {Specific: hookSpecific{Event: startEvent, Context: p.Text}},
		blockFile:   {Decision: "block", Reason: prepareHead + "\n\n" + p.Handoff, Specific: hookSpecific{Event: promptEvent, Suppress: true}},
	}
	for name, out := range files {
		data, err := json.Marshal(out)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(p.Files, name), data, 0o600); err != nil {
			return err
		}
	}
	type command struct {
		Type    string `json:"type"`
		Command string `json:"command"`
		Timeout int    `json:"timeout"`
	}
	type group struct {
		Hooks []command `json:"hooks"`
	}
	cat := func(name string) []group {
		return []group{{Hooks: []command{{"command", "cat " + shell.Quote(filepath.Join(p.Files, name)), 10}}}}
	}
	settings, err := json.Marshal(map[string]map[string][]group{
		"hooks": {startEvent: cat(contextFile), promptEvent: cat(blockFile)},
	})
	if err != nil {
		return err
	}
	args := []string{"-p", "--setting-sources=", "--strict-mcp-config", "--settings", string(settings), "--session-id", p.Session, preparePrompt}
	cmd := exec.CommandContext(ctx, c.Command(), args...)
	cmd.Dir = p.Dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second
	cmd.Env = slices.DeleteFunc(slices.Clone(p.Env), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return slices.Contains(claudeEnv, name)
	})
	if said, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(said[:min(len(said), saidMax)])))
	}
	if err := closeBlocked(p.Transcript); err != nil {
		return err
	}
	return nameSession(p.Transcript, p.Session, p.Name)
}

// Prepared: the blocked prompt leaves a system line and its synthetic
// answer, a model an assistant line of its own.
func (c Claude) Prepared(transcript, text string) bool {
	for _, line := range adapter.TailLines(transcript, handoffTail) {
		var e transcriptRow
		if bytes.Contains(line, []byte(`"assistant"`)) && json.Unmarshal(line, &e) == nil && e.Type == "assistant" && e.Message.Model != syntheticModel {
			return false
		}
	}
	return c.HoldsContext(transcript, text)
}

// TranscriptOf: the sessions of a project share a folder. /resume finds
// only those of its own project.
func (Claude) TranscriptOf(old, session string) string {
	return filepath.Join(filepath.Dir(old), session+".jsonl")
}

// HoldsContext looks for text in the attachment Claude Code writes for
// what it gave the model of a hook's context.
func (Claude) HoldsContext(transcript, text string) bool {
	for _, line := range adapter.TailLines(transcript, handoffTail) {
		if !bytes.Contains(line, []byte(`"hook_additional_context"`)) {
			continue
		}
		var e struct {
			Attachment struct {
				Type    string   `json:"type"`
				Content []string `json:"content"`
			} `json:"attachment"`
		}
		if json.Unmarshal(line, &e) != nil || e.Attachment.Type != "hook_additional_context" {
			continue
		}
		for _, c := range e.Attachment.Content {
			if strings.TrimSpace(c) == strings.TrimSpace(text) {
				return true
			}
		}
	}
	return false
}
