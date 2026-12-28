// Package claude is the Claude Code adapter: it translates Claude Code's
// hook payloads, arguments and transcripts into the agent layer's terms, and
// touches neither tmux nor flags nor records.
//
// Dotfiles' settings.json sends all of Claude Code's hook events, without
// matchers, to `tmux-agent hook claude`; the filtering the matchers did is
// done here:
//
//	event                                    neutral event
//	SessionStart                             session start; resume for source
//	                                         resume; compacted for source compact
//	UserPromptSubmit, PreToolUse, PostToolUse working
//	PreToolUse AskUserQuestion               needs input  "question: …"
//	PermissionRequest                        needs input  "Bash(…)", "Edit(file)"
//	Notification elicitation_dialog,         needs input  the message
//	  agent_needs_input (others: dropped)
//	Stop                                     turn end, with the subagents
//	                                         background_tasks lists running,
//	                                         awaiting its running shells
//	SessionEnd                               session end: unknown for reason
//	                                         "other" (a kill, or a -p run
//	                                         ending), exited otherwise
//	SubagentStart, SubagentStop              subagent start, subagent end;
//	                                         dropped with an empty type
//	                                         (Claude Code's hidden helpers)
//	PostToolUse Agent                        working, with the subagent the
//	                                         call started and its prompt
//
// Every event carries the session's folder (cwd), which follows the agent
// into a worktree (EnterWorktree, claude -w). A subagent's tool hooks carry
// its agent_id: the event says it came from that subagent.
//
// A turn the user cuts short (Esc, a declined permission) sends no hook;
// Interrupted reads it from the transcript for the agent layer's sweep.
// Esc before the first token writes no transcript line either: IdleSince
// reads it from the file Claude Code keeps for its process.
package claude

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/internal/adapter"
)

// Claude is Claude Code.
type Claude struct{}

var (
	_ agent.Agent          = Claude{}
	_ agent.HookReader     = Claude{}
	_ agent.OneShotter     = Claude{}
	_ agent.Resumer        = Claude{}
	_ agent.ResumeInputer  = Claude{}
	_ agent.Roler          = Claude{}
	_ agent.ProcessNamer   = Claude{}
	_ agent.Titler         = Claude{}
	_ agent.Namer          = Claude{}
	_ agent.DraftReader    = Claude{}
	_ agent.InputCommander = Claude{}
	_ agent.SessionClearer = Claude{}
	_ agent.Teller         = Claude{}
	_ agent.Interrupter    = Claude{}
	_ agent.Idler          = Claude{}
	_ agent.SubagentWaiter = Claude{}
	_ agent.Peer           = Claude{}
	_ agent.Answerer       = Claude{}
	_ agent.Recapper       = Claude{}
	_ agent.LastCommander  = Claude{}
	_ agent.BlockedReader  = Claude{}
	_ agent.ContextGauge   = Claude{}
	_ agent.ModelTeller    = Claude{}
	_ agent.ModelSplitter  = Claude{}
	_ agent.StatusReader   = Claude{}
	_ agent.FileWatcher    = Claude{}
	_ agent.SubagentReader = Claude{}
	_ agent.UsageReader    = Claude{}
	_ agent.UsageVersioner = Claude{}
	_ agent.RunOwner       = Claude{}
	_ agent.Pricer         = Claude{}
	_ agent.Compactor      = Claude{}
	_ agent.Warmer         = Claude{}
	_ agent.GoalReader     = Claude{}
	_ agent.InputClearer   = Claude{}
	_ agent.Rewinder       = Claude{}
	_ agent.Handoffer      = Claude{}
	_ agent.Marker         = Claude{}
	_ agent.ContextAdviser = Claude{}
)

// Name is the registry name.
func (Claude) Name() string { return "claude" }

// Command is the program.
func (Claude) Command() string { return "claude" }

// ProcessNames are the names claude runs under. An npm-installed claude
// runs as node and sets its process name to claude.
func (Claude) ProcessNames() []string { return []string{"claude"} }

// pastedBlock is how Claude Code hands its hooks a prompt that is one long
// paste: the pasted text between tags that carry one id.
var pastedBlock = regexp.MustCompile(`(?s)^\s*<pasted_content id="([^"]*)">(.*)</pasted_content id="([^"]*)">\s*$`)

// unpasted is the text of a prompt that is one pasted block, else the
// prompt as it is: text typed beside a paste is part of the prompt.
func unpasted(prompt string) string {
	if m := pastedBlock.FindStringSubmatch(prompt); m != nil && m[1] == m[3] {
		return m[2]
	}
	return prompt
}

// deliveredMarks are what a prompt starts with that no person wrote:
// another session's SendMessage, a background task's notice, a subagent's
// report, and Claude Code's notices about other sessions (2.1.332).
var deliveredMarks = []string{"<cross-session-message", "<task-notification", "<agent-message", "[Cross-session "}

// InputCommand: Claude Code's input box takes "/" as a slash command and
// "!" as a shell command.
func (Claude) InputCommand(text string) bool {
	return strings.HasPrefix(text, "/") || strings.HasPrefix(text, "!")
}

// ClearSessionInput is Claude Code's /clear command, which ends the
// current session and starts a fresh one in the same process.
func (Claude) ClearSessionInput() string { return "/clear" }

// Mark is Claude Code's mark in the panel: its spinner's star, in its colour.
func (Claude) Mark() (glyph, colour string) { return "✳", "#d97757" }

// OneShot reports a -p/--print run: one turn, then exit.
func (Claude) OneShot(args []string) bool {
	for _, a := range args {
		if a == "--" {
			break
		}
		if a == "-p" || a == "--print" || strings.HasPrefix(a, "--print=") {
			return true
		}
	}
	return false
}

// Role is the agent type --agent names (claude --agent wb-reviewer): a
// definition of the user's or a project's. "" for none, or for a name
// that is no plain word.
func (Claude) Role(args []string) string { return adapter.RoleFlag(args) }

// ResumeArgs resume a session.
func (Claude) ResumeArgs(session string) []string { return []string{"--resume", session} }

// ResumedSession is the session --resume (or -r) names; "" for none, or for
// --resume without an id, which opens a picker.
func (Claude) ResumedSession(args []string) string {
	for i, a := range args {
		switch {
		case a == "--":
			return ""
		case a == "--resume" || a == "-r":
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				return args[i+1]
			}
			return ""
		case strings.HasPrefix(a, "--resume="):
			return strings.TrimPrefix(a, "--resume=")
		}
	}
	return ""
}

// ReadHook maps one hook payload to a neutral event.
func (Claude) ReadHook(_ context.Context, payload []byte, _ func(string) string) (agent.Event, bool, error) {
	var f adapter.Fields
	if err := json.Unmarshal(payload, &f); err != nil {
		return agent.Event{}, false, err
	}
	name := f.Str("hook_event_name")
	ev := agent.Event{Name: eventName(name, f), SessionID: f.Str("session_id"), Transcript: f.Str("transcript_path"), Cwd: f.Str("cwd"), By: f.Str("agent_id")}
	dropped := agent.Event{Name: ev.Name}
	switch name {
	case "SessionStart":
		source := f.Str("source")
		if source == "compact" {
			// Compaction restarts the session, mid-turn or at /compact:
			// only the context changed.
			ev.Kind = agent.Compacted
			break
		}
		ev.Kind, ev.Resume, ev.Clear = agent.SessionStart, source == "resume", source == "clear"
	case "SessionEnd":
		reason := f.Str("reason")
		ev.Kind, ev.End, ev.Clear = agent.SessionEnd, agent.EndExited, reason == "clear"
		if reason == "other" {
			ev.End = agent.EndUnknown
		}
	case "UserPromptSubmit":
		ev.Kind, ev.Submitted, ev.Prompt = agent.Working, true, unpasted(f.Str("prompt"))
		ev.PromptID = f.Str("prompt_id")
		ev.Delivered = slices.ContainsFunc(deliveredMarks, func(m string) bool { return strings.HasPrefix(ev.Prompt, m) })
	case "PreToolUse":
		ev.Tool = toolKey(f)
		tool := f.Str("tool_name")
		if tool == "AskUserQuestion" {
			q := f.Obj("tool_input").Question()
			ev.Kind, ev.Reason = agent.NeedsInput, "question: "+cmp.Or(q, "Claude asks")
		} else {
			ev.Kind = agent.Working
		}
		if ev.By == "" && slices.Contains(stateTools, tool) {
			ev.Alters = tool
		}
		if tool == sendMessage {
			ev.PeerTo = peerTo(f.Obj("tool_input").Str("to"))
		}
	case "PostToolUse":
		ev.Kind, ev.ToolEnd, ev.Tool = agent.Working, true, toolKey(f)
		ev.Subagent = spawned(f)
	case "PermissionRequest":
		ev.Kind, ev.Tool = agent.NeedsInput, toolKey(f)
		ev.Reason = label(cmp.Or(f.Str("tool_name"), "tool"), f.Obj("tool_input"))
	case "Notification":
		switch f.Str("notification_type") {
		case "elicitation_dialog", "agent_needs_input":
			ev.Kind, ev.Reason = agent.NeedsInput, adapter.TruncRunes(cmp.Or(f.Str("message"), "needs input"), 64)
		default:
			return dropped, false, nil
		}
	case "Stop":
		ev.Kind = agent.TurnEnd
		ev.PromptID, ev.Answer = f.Str("prompt_id"), f.RawStr("last_assistant_message")
		ev.Jobs, ev.JobsKnown = sessionJobs(f)
		ev.Subagents, ev.Awaits, ev.ActiveJobs = backgroundTasks(f, ev.Jobs)
	case "SubagentStart", "SubagentStop":
		if f.Str("agent_type") == "" || ev.By == "" {
			return dropped, false, nil
		}
		ev.Kind = agent.SubagentStart
		ev.Subagent = &agent.Subagent{ID: ev.By, Type: f.Str("agent_type")}
		if name == "SubagentStop" {
			ev.Kind, ev.Subagent.Transcript = agent.SubagentEnd, f.Str("agent_transcript_path")
		}
	default:
		return dropped, false, nil
	}
	return ev, true, nil
}

// peerRef is the ref ListAgents puts after a session's name when two
// share it: "NAME [REF]".
var peerRef = regexp.MustCompile(` \[[^\]]*\]$`)

// peerTo is SendMessage's address to as PeerAddresses gives one: a
// session's name without the ref after it.
func peerTo(to string) string { return peerRef.ReplaceAllString(to, "") }

// eventName is a hook's event name for the log, with what tells its kind
// of that event apart: SessionStart's source, SessionEnd's reason,
// Notification's type, a tool's name.
func eventName(name string, f adapter.Fields) string {
	detail := ""
	switch name {
	case "SessionStart":
		detail = f.Str("source")
	case "SessionEnd":
		detail = f.Str("reason")
	case "Notification":
		detail = f.Str("notification_type")
	case "PreToolUse", "PostToolUse", "PermissionRequest":
		detail = f.Str("tool_name")
	case "SubagentStart", "SubagentStop":
		detail = f.Str("agent_type")
	}
	if detail == "" {
		return cmp.Or(name, "?")
	}
	return name + ":" + detail
}

// backgroundTasks decodes a Stop's background_tasks once and returns the
// running subagent ids, the count of running shells that wake the agent on
// exit, and the unified ActiveJob view (running shells, running monitors,
// and scheduled session_crons). A subagent's id is the agent_id its own
// hooks carry: Claude Code 2.1.322 runs every subagent in the background,
// and the turn that started it ends while it works. A shell's end wakes
// the agent, as a subagent's report does; a Monitor ("monitor") does not
// count.
func backgroundTasks(f adapter.Fields, crons []agent.Job) (subagents []string, awaits int, active []agent.ActiveJob) {
	var tasks []adapter.Fields
	if raw, ok := f["background_tasks"]; ok {
		_ = json.Unmarshal(raw, &tasks) // not a list: none
	}
	for _, t := range tasks {
		if t.Str("status") != "running" {
			continue
		}
		switch t.Str("type") {
		case "subagent":
			subagents = append(subagents, t.Str("id"))
		case "shell":
			awaits++
			active = append(active, activeTaskJob(t, agent.JobKindShell, true))
		case "monitor":
			active = append(active, activeTaskJob(t, agent.JobKindMonitor, false))
		}
	}
	for _, c := range crons {
		kind := agent.JobKindTimer
		if c.Recurring {
			kind = agent.JobKindCron
		}
		active = append(active, agent.ActiveJob{
			ID:       c.ID,
			Kind:     kind,
			Source:   agent.JobSourceNative,
			Summary:  adapter.TruncRunes(adapter.FirstLine(c.Prompt), 64),
			Schedule: c.Schedule,
		})
	}
	return subagents, awaits, active
}

func activeTaskJob(t adapter.Fields, kind string, awaits bool) agent.ActiveJob {
	summary := adapter.TruncRunes(adapter.FirstLine(cmp.Or(t.RawStr("description"), t.RawStr("command"), t.RawStr("name"))), 64)
	return agent.ActiveJob{
		ID:      t.Str("id"),
		Kind:    kind,
		Source:  agent.JobSourceNative,
		Summary: summary,
		Awaits:  awaits,
	}
}

// cutPrompt ends a job's prompt that a Stop gives only the start of.
var cutPrompt = regexp.MustCompile(`… \[\+\d+ chars\]$`)

// sessionJobs are the session's crons and wakeups as a Stop's session_crons lists
// them: what will wake this session, live, after fires, deletes, a /clear.
func sessionJobs(f adapter.Fields) (jobs []agent.Job, ok bool) {
	raw, ok := f["session_crons"]
	if !ok {
		return nil, false
	}
	var crons []adapter.Fields
	if json.Unmarshal(raw, &crons) != nil {
		return nil, false
	}
	for _, c := range crons {
		prompt := c.RawStr("prompt")
		jobs = append(jobs, agent.Job{
			ID: c.Str("id"), Schedule: c.Str("schedule"), Recurring: c.Str("recurring") == "true",
			Prompt: prompt, Cut: cutPrompt.MatchString(prompt),
		})
	}
	return jobs, true
}

// spawned is the subagent an Agent tool call started, from its
// PostToolUse: the id it got, and what it was asked. nil for another tool.
func spawned(f adapter.Fields) *agent.Subagent {
	if name := f.Str("tool_name"); name != "Agent" && name != "Task" {
		return nil
	}
	resp, in := f.Obj("tool_response"), f.Obj("tool_input")
	id := resp.Str("agentId")
	if id == "" {
		return nil
	}
	return &agent.Subagent{
		ID: id, Type: in.Str("subagent_type"), Description: cmp.Or(resp.Str("description"), in.Str("description")),
		Prompt: cmp.Or(resp.RawStr("prompt"), in.RawStr("prompt")), Model: resp.Str("resolvedModel"),
	}
}

// label is a short name for what a tool wants: Bash(the command),
// Edit(the file).
func label(tool string, input adapter.Fields) string {
	switch tool {
	case "Bash":
		return "Bash(" + adapter.TruncRunes(input.Str("command"), 48) + ")"
	case "Edit", "Write", "Read", "NotebookEdit":
		p := input.Str("file_path")
		return tool + "(" + p[strings.LastIndexByte(p, '/')+1:] + ")"
	case "Grep", "Glob":
		return tool + "(" + adapter.TruncRunes(input.Str("pattern"), 32) + ")"
	}
	return tool
}

// toolKey identifies a tool call by its name and input, which a
// permission request and the tool's end both carry. Keys are compared,
// never shown, so a hash keeps the pane option short.
func toolKey(f adapter.Fields) string {
	var input any
	if raw, ok := f["tool_input"]; ok {
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.UseNumber()
		_ = dec.Decode(&input) // no input: the name alone
	}
	key := []byte(f.Str("tool_name") + "\x00")
	if canon, err := json.Marshal(input); err == nil { // maps marshal with sorted keys
		key = append(key, canon...)
	}
	sum := sha256.Sum256(key)
	return hex.EncodeToString(sum[:8])
}

// ContextAdvice is what Claude Code's sessions with huge contexts should do.
func (Claude) ContextAdvice() string { return "compact or move earlier" }
