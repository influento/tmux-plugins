// Package agy is the Antigravity CLI (agy) adapter: it translates agy's
// hooks.json payloads, CLI arguments and transcript.jsonl files into the
// agent layer's terms, and touches neither tmux nor flags nor records.
//
// In ~/.gemini/config/hooks.json (or .agents/hooks.json), agy sends its
// lifecycle events to `tmux-agent hook agy`:
//
//	event                     neutral event
//	SessionStart              session start
//	PreInvocation             working (Submitted on first invocation of turn)
//	PostInvocation            dropped
//	PreToolUse ask_question   needs input  "question: …"
//	PreToolUse (other)        working
//	PostToolUse               working (ToolEnd)
//	Stop                      turn end, awaiting tasks unless fullyIdle
//
// Every hook payload carries conversationId, transcriptPath and cwd in
// camelCase (protojson). agy expects a JSON object on hook stdout; when no
// Teller reply is written, EmptyReply emits "{}".
package agy

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/internal/adapter"
)

// Agy is the Antigravity CLI.
type Agy struct{}

var (
	_ agent.Agent            = Agy{}
	_ agent.HookReader       = Agy{}
	_ agent.OneShotter       = Agy{}
	_ agent.Resumer          = Agy{}
	_ agent.ResumeInputer    = Agy{}
	_ agent.Roler            = Agy{}
	_ agent.ProcessNamer     = Agy{}
	_ agent.Titler           = Agy{}
	_ agent.SessionRenamer   = Agy{}
	_ agent.DraftReader      = Agy{}
	_ agent.ApprovalReader   = Agy{}
	_ agent.InputCommander   = Agy{}
	_ agent.SessionClearer   = Agy{}
	_ agent.SessionCleaner   = Agy{}
	_ agent.PrePasteKeyer    = Agy{}
	_ agent.Teller           = Agy{}
	_ agent.ToolNoter        = Agy{}
	_ agent.EmptyReplyer     = Agy{}
	_ agent.LazyStarter      = Agy{}
	_ agent.EmptyChatReader  = Agy{}
	_ agent.Idler            = Agy{}
	_ agent.Answerer         = Agy{}
	_ agent.Recapper         = Agy{}
	_ agent.LastCommander    = Agy{}
	_ agent.ContextGauge     = Agy{}
	_ agent.ModelTeller      = Agy{}
	_ agent.ModelSplitter    = Agy{}
	_ agent.FileWatcher      = Agy{}
	_ agent.SubagentReader   = Agy{}
	_ agent.UsageReader      = Agy{}
	_ agent.UsageVersioner   = Agy{}
	_ agent.CacheLifeUnknown = Agy{}
	_ agent.Pricer           = Agy{}
	_ agent.Compactor        = Agy{}
	_ agent.Warmer           = Agy{}
	_ agent.InputClearer     = Agy{}
	_ agent.Rewinder         = Agy{}
	_ agent.Marker           = Agy{}
	_ agent.LimitReader      = Agy{}
	_ agent.ContextAdviser   = Agy{}
)

// Name is the registry name.
func (Agy) Name() string { return "agy" }

// Command is the program.
func (Agy) Command() string { return "agy" }

// ProcessNames are the names agy runs under.
func (Agy) ProcessNames() []string { return []string{"agy"} }

// Mark is agy's mark in the panel: Gemini's four-pointed star, in Google blue.
func (Agy) Mark() (glyph, colour string) { return "✦", "#8ab4f8" }

// InputCommand: agy's input box takes "/" as a slash command.
func (Agy) InputCommand(text string) bool {
	return strings.HasPrefix(text, "/")
}

// ClearSessionInput is agy's /clear command, which leaves an empty chat
// ready for a new conversation.
func (Agy) ClearSessionInput() string { return "/clear" }

// PrePasteKeys leaves vim INSERT mode before pasting: in agy's vim mode,
// Enter in INSERT mode inserts a newline instead of submitting, while Escape
// before bracketed paste leaves INSERT mode and is a no-op in NORMAL or
// default editor mode.
func (Agy) PrePasteKeys() []string { return []string{"Escape"} }

// OneShot reports a -p/--print/--prompt run: one turn, then exit.
func (Agy) OneShot(args []string) bool {
	for _, a := range args {
		if a == "--" {
			break
		}
		if a == "-p" || a == "--print" || a == "--prompt" ||
			strings.HasPrefix(a, "--print=") || strings.HasPrefix(a, "--prompt=") {
			return true
		}
	}
	return false
}

// Role is the agent type --agent names; "" for none or an invalid name.
func (Agy) Role(args []string) string { return adapter.RoleFlag(args) }

// ResumeArgs resume a conversation by ID.
func (Agy) ResumeArgs(session string) []string { return []string{"--resume", session} }

// ResumeInput switches the running agy process to session in place.
func (Agy) ResumeInput(session string) string { return "/resume " + session }

// ResumedSession is the conversation ID --resume, --conversation or -r names;
// "" for none.
func (Agy) ResumedSession(args []string) string {
	for i, a := range args {
		switch {
		case a == "--":
			return ""
		case a == "--resume" || a == "--conversation" || a == "-r":
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				return args[i+1]
			}
			return ""
		case strings.HasPrefix(a, "--resume="):
			return strings.TrimPrefix(a, "--resume=")
		case strings.HasPrefix(a, "--conversation="):
			return strings.TrimPrefix(a, "--conversation=")
		}
	}
	return ""
}

// hookContextMax is the maximum text bytes TellReply injects into a hook.
const hookContextMax = 10000

// Tells: SessionStart and PreInvocation (when a user prompt starts a turn)
// accept injectSteps system messages.
func (Agy) Tells(ev agent.Event) bool {
	return ev.Kind == agent.SessionStart || ev.Submitted
}

// toolNote: agy's sandbox shows tmux's socket folder with unsafe
// permissions, and its PATH may lack tmux-agent; run_command's
// BypassSandbox runs the command outside it.
const toolNote = "In agy, run every tmux-agent command with run_command's `BypassSandbox: true`: " +
	"inside the sandbox tmux-agent cannot reach tmux, or is not found."

func (Agy) ToolNote() string { return toolNote }

// ContextMax is the largest context text TellReply will inject.
func (Agy) ContextMax() int { return hookContextMax }

type injectReply struct {
	InjectSteps []injectStep `json:"injectSteps"`
}

type injectStep struct {
	SystemMessage injectSystemMessage `json:"systemMessage"`
}

type injectSystemMessage struct {
	SystemMessage string `json:"systemMessage"`
}

// TellReply returns the protojson injectSteps payload for SessionStart or
// PreInvocation.
func (Agy) TellReply(_ agent.Event, text string) ([]byte, error) {
	return json.Marshal(injectReply{
		InjectSteps: []injectStep{{SystemMessage: injectSystemMessage{SystemMessage: text}}},
	})
}

// EmptyReply returns the default hook stdout when no Teller reply was emitted.
// For PreToolUse, agy treats "{}" (empty decision) as deny: allow ask_question
// (which prompts the user itself) and return nil for any other PreToolUse so
// agy fails open without auto-allowing. A payload that could not be read (no
// name) may be a PreToolUse, so it gets nil too. All other events take "{}".
func (Agy) EmptyReply(ev agent.Event) []byte {
	if ev.Name == "" {
		return nil
	}
	if strings.HasPrefix(ev.Name, "PreToolUse") {
		if ev.Kind == agent.NeedsInput {
			return []byte(`{"decision":"allow"}`)
		}
		return nil
	}
	return []byte("{}")
}

// ReadHook maps one agy hooks.json payload to a neutral event and uses
// ConversationService (the transcript when a lookup fails) to route child
// subagent hooks to their root session, and the service to populate
// still-running subagents on non-idle Stops.
func (a Agy) ReadHook(ctx context.Context, payload []byte, getenv func(string) string) (agent.Event, bool, error) {
	ev, stop, ok, err := a.readHook(payload)
	if err != nil || !ok || ev.SessionID == "" || getenv == nil {
		return ev, ok, err
	}
	if root := rootConversation(ctx, ev, getenv); root != "" {
		saveLSEndpoint(root, getenv)
		childID := ev.SessionID
		childTranscript := ev.Transcript
		ev.SessionID = root
		ev.By = childID
		ev.Submitted = false
		ev.Prompt = ""
		ev.Transcript = ""
		switch ev.Kind {
		case agent.SessionStart:
			ev.Kind = agent.SubagentStart
			ev.Subagent = &agent.Subagent{ID: childID, Transcript: childTranscript}
		case agent.TurnEnd:
			ev.Kind = agent.SubagentEnd
			ev.Subagent = &agent.Subagent{ID: childID, Transcript: childTranscript}
		}
		return ev, true, nil
	}
	saveLSEndpoint(ev.SessionID, getenv)
	if stop.busy {
		if children, ok := listChildConversations(ctx, ev.SessionID, getenv); ok {
			for _, c := range children {
				if c.ID != "" && c.State.RunState != "" && c.State.RunState != "RUN_STATE_IDLE" {
					ev.Subagents = append(ev.Subagents, c.ID)
				}
			}
			if len(ev.Subagents) > 0 && stop.unknownTask {
				ev.Awaits = 0
				ev.ActiveJobs = nil
			}
		}
	}
	return ev, true, nil
}

// rootConversation is the root session of the child subagent that sent ev,
// "" for a top-level session. A lookup that fails does not say that ev has no
// parent: the transcript tells then, and the next hook asks again. An answer
// is kept, so that the hooks of each tool call do not wait on the server.
func rootConversation(ctx context.Context, ev agent.Event, getenv func(string) string) string {
	if root, ok := loadRoot(ev.SessionID, getenv); ok {
		return root
	}
	conv, ok := getConversation(ctx, ev.SessionID, getenv)
	if !ok {
		return subagentRoot(ev.Transcript)
	}
	root := ""
	if conv.Metadata.ParentConversationID != "" {
		root = cmp.Or(conv.Metadata.RootConversationID, conv.Metadata.ParentConversationID)
	}
	if conv.ID == ev.SessionID { // an answer without the conversation tells nothing to keep
		saveRoot(ev.SessionID, root, getenv)
	}
	return root
}

// stopState is what a Stop's payload says beyond its event.
type stopState struct {
	busy bool // fullyIdle is there and false
	// unknownTask: the event's one job stands for work the transcript does
	// not tell, which running subagents explain.
	unknownTask bool
}

// readHook maps one agy hooks.json payload to a neutral event without API lookups.
func (Agy) readHook(payload []byte) (agent.Event, stopState, bool, error) {
	var f adapter.Fields
	if err := json.Unmarshal(payload, &f); err != nil {
		return agent.Event{}, stopState{}, false, err
	}
	name := f.Str("hookEventName")
	ev := agent.Event{
		Name:       eventName(name, f),
		SessionID:  f.Str("conversationId"),
		Transcript: f.Str("transcriptPath"),
		Cwd:        f.Str("cwd"),
	}
	var stop stopState
	dropped := agent.Event{Name: ev.Name}
	switch name {
	case "SessionStart":
		ev.Kind = agent.SessionStart
	case "PreInvocation":
		ev.Kind = agent.Working
		if n, ok := f.Num("invocationNum"); (!ok || n == 0) && f.RawStr("lastUserInput") != "" {
			ev.Submitted = true
			ev.Prompt = f.RawStr("lastUserInput")
			// A prompt typed in is the transcript's last step when this hook
			// runs; the turn a task's end wakes repeats the last prompt, and
			// its transcript still ends at the answer before.
			last := lastStep(ev.Transcript)
			ev.Delivered = last != "" && last != "USER_INPUT"
		}
	case "PreToolUse":
		tc := f.Obj("toolCall")
		ev.Tool = toolKey(tc)
		if tc.Str("name") == "ask_question" {
			q := tc.Obj("args").Question()
			ev.Kind, ev.Reason = agent.NeedsInput, "question: "+cmp.Or(q, "agy asks")
		} else {
			ev.Kind = agent.Working
		}
	case "PostToolUse":
		tc := f.Obj("toolCall")
		ev.Kind, ev.ToolEnd, ev.Tool = agent.Working, true, toolKey(tc)
	case "Stop":
		ev.Kind = agent.TurnEnd
		ev.Canceled = f.Str("terminationReason") == "USER_CANCELED"
		// fullyIdle is false while background tasks that are no daemons,
		// or subagents, run: agy wakes the agent when they end. A recurring
		// schedule keeps it false too, but never ends: alone, it is no wait.
		idle, has := f.Bool("fullyIdle")
		stop.busy = has && !idle
		if !has || !idle {
			awaited, watchers, jobs := runningTasks(ev.Transcript)
			ev.Awaits = awaited
			ev.ActiveJobs = jobs
			if awaited == 0 && stop.busy && watchers == 0 {
				stop.unknownTask = true
				ev.Awaits = 1 // fullyIdle says one runs that the transcript does not tell
				ev.ActiveJobs = append(ev.ActiveJobs, agent.ActiveJob{
					ID:     "task",
					Kind:   agent.JobKindShell,
					Source: agent.JobSourceNative,
					Awaits: true,
				})
			}
		}
	default:
		return dropped, stopState{}, false, nil
	}
	return ev, stop, true, nil
}

func eventName(name string, f adapter.Fields) string {
	detail := ""
	switch name {
	case "PreToolUse", "PostToolUse":
		detail = f.Obj("toolCall").Str("name")
	case "Stop":
		detail = f.Str("terminationReason")
	}
	if detail == "" {
		return cmp.Or(name, "?")
	}
	return name + ":" + detail
}

// toolKey identifies a tool call so PreToolUse and PostToolUse match.
// Prefer toolCall.id when present; otherwise hash name and canonical args.
func toolKey(tc adapter.Fields) string {
	if id := tc.Str("id"); id != "" {
		sum := sha256.Sum256([]byte(id))
		return hex.EncodeToString(sum[:8])
	}
	var args any
	if raw, ok := tc["args"]; ok {
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.UseNumber()
		_ = dec.Decode(&args)
	}
	canon, err := json.Marshal(args)
	if err != nil {
		canon = nil
	}
	sum := sha256.Sum256(append([]byte(tc.Str("name")+"\x00"), canon...))
	return hex.EncodeToString(sum[:8])
}
