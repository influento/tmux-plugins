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
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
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
func (Claude) Role(args []string) string {
	role := ""
	for i, a := range args {
		if a == "--" {
			break
		}
		if a == "--agent" && i+1 < len(args) {
			role = args[i+1]
		} else if v, ok := strings.CutPrefix(a, "--agent="); ok {
			role = v
		}
	}
	if !validRole.MatchString(role) {
		return ""
	}
	return role
}

// validRole is an agent type's name as the panel can show it.
var validRole = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,63}$`)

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

// fields is a JSON object read leniently: a field of another type than
// expected reads as empty, never as an error.
type fields map[string]json.RawMessage

// str returns a field as text: a string as it is, a number or a boolean as
// written, anything else as "". Newlines become spaces, so a value fits a
// tmux option and a flag.
func (f fields) str(key string) string {
	raw, ok := f[key]
	if !ok {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		t := strings.TrimSpace(string(raw))
		if t == "" || t == "null" || t[0] == '{' || t[0] == '[' || t[0] == '"' {
			return ""
		}
		s = t
	}
	return strings.ReplaceAll(s, "\n", " ")
}

func (f fields) obj(key string) fields {
	var o fields
	if raw, ok := f[key]; ok {
		_ = json.Unmarshal(raw, &o) // not an object: no fields
	}
	return o
}

// ReadHook maps one hook payload to a neutral event.
func (Claude) ReadHook(_ context.Context, payload []byte, _ func(string) string) (agent.Event, bool, error) {
	var f fields
	if err := json.Unmarshal(payload, &f); err != nil {
		return agent.Event{}, false, err
	}
	name := f.str("hook_event_name")
	ev := agent.Event{Name: eventName(name, f), SessionID: f.str("session_id"), Transcript: f.str("transcript_path"), Cwd: f.str("cwd"), By: f.str("agent_id")}
	dropped := agent.Event{Name: ev.Name}
	switch name {
	case "SessionStart":
		source := f.str("source")
		if source == "compact" {
			// Compaction restarts the session, mid-turn or at /compact:
			// only the context changed.
			ev.Kind = agent.Compacted
			break
		}
		ev.Kind, ev.Resume, ev.Clear = agent.SessionStart, source == "resume", source == "clear"
	case "SessionEnd":
		ev.Kind, ev.End, ev.Clear = agent.SessionEnd, agent.EndExited, f.str("reason") == "clear"
		if f.str("reason") == "other" {
			ev.End = agent.EndUnknown
		}
	case "UserPromptSubmit":
		ev.Kind, ev.Submitted, ev.Prompt = agent.Working, true, unpasted(f.str("prompt"))
		ev.PromptID = f.str("prompt_id")
		ev.Delivered = slices.ContainsFunc(deliveredMarks, func(m string) bool { return strings.HasPrefix(ev.Prompt, m) })
	case "PreToolUse":
		ev.Tool = toolKey(f)
		if f.str("tool_name") == "AskUserQuestion" {
			q := f.obj("tool_input").question()
			ev.Kind, ev.Reason = agent.NeedsInput, "question: "+or(q, "Claude asks")
		} else {
			ev.Kind = agent.Working
		}
		if name := f.str("tool_name"); ev.By == "" && slices.Contains(stateTools, name) {
			ev.Alters = name
		}
		if f.str("tool_name") == sendMessage {
			ev.PeerTo = peerTo(f.obj("tool_input").str("to"))
		}
	case "PostToolUse":
		ev.Kind, ev.ToolEnd, ev.Tool = agent.Working, true, toolKey(f)
		ev.Subagent = f.spawned()
	case "PermissionRequest":
		ev.Kind, ev.Tool = agent.NeedsInput, toolKey(f)
		ev.Reason = label(or(f.str("tool_name"), "tool"), f.obj("tool_input"))
	case "Notification":
		switch f.str("notification_type") {
		case "elicitation_dialog", "agent_needs_input":
			ev.Kind, ev.Reason = agent.NeedsInput, truncRunes(or(f.str("message"), "needs input"), 64)
		default:
			return dropped, false, nil
		}
	case "Stop":
		ev.Kind, ev.Subagents, ev.Awaits = agent.TurnEnd, f.running("subagent"), len(f.running("shell"))
		ev.PromptID, ev.Answer = f.str("prompt_id"), f.rawStr("last_assistant_message")
		ev.Jobs, ev.JobsKnown = f.jobs()
		ev.ActiveJobs = f.activeJobs(ev.Jobs)
	case "SubagentStart", "SubagentStop":
		if f.str("agent_type") == "" || ev.By == "" {
			return dropped, false, nil
		}
		ev.Kind = agent.SubagentStart
		ev.Subagent = &agent.Subagent{ID: ev.By, Type: f.str("agent_type")}
		if f.str("hook_event_name") == "SubagentStop" {
			ev.Kind, ev.Subagent.Transcript = agent.SubagentEnd, f.str("agent_transcript_path")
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
func eventName(name string, f fields) string {
	detail := ""
	switch name {
	case "SessionStart":
		detail = f.str("source")
	case "SessionEnd":
		detail = f.str("reason")
	case "Notification":
		detail = f.str("notification_type")
	case "PreToolUse", "PostToolUse", "PermissionRequest":
		detail = f.str("tool_name")
	case "SubagentStart", "SubagentStop":
		detail = f.str("agent_type")
	}
	if detail == "" {
		return or(name, "?")
	}
	return name + ":" + detail
}

// running are the ids of the tasks of type kind that a Stop's
// background_tasks lists as running. A subagent's is the agent_id its own
// hooks carry: Claude Code 2.1.322 runs every subagent in the background,
// and the turn that started it ends while it works. A shell's end wakes
// the agent, as a subagent's report does; a Monitor ("monitor") does not
// count.
func (f fields) running(kind string) []string {
	var tasks []fields
	if raw, ok := f["background_tasks"]; ok {
		_ = json.Unmarshal(raw, &tasks) // not a list: none
	}
	var ids []string
	for _, t := range tasks {
		if t.str("type") == kind && t.str("status") == "running" {
			ids = append(ids, t.str("id"))
		}
	}
	return ids
}

// cutPrompt ends a job's prompt that a Stop gives only the start of.
var cutPrompt = regexp.MustCompile(`… \[\+\d+ chars\]$`)

// jobs are the session's crons and wakeups as a Stop's session_crons lists
// them: what will wake this session, live, after fires, deletes, a /clear.
func (f fields) jobs() (jobs []agent.Job, ok bool) {
	raw, ok := f["session_crons"]
	if !ok {
		return nil, false
	}
	var crons []fields
	if json.Unmarshal(raw, &crons) != nil {
		return nil, false
	}
	for _, c := range crons {
		prompt := c.rawStr("prompt")
		jobs = append(jobs, agent.Job{
			ID: c.str("id"), Schedule: c.str("schedule"), Recurring: c.str("recurring") == "true",
			Prompt: prompt, Cut: cutPrompt.MatchString(prompt),
		})
	}
	return jobs, true
}

// activeJobs normalizes running shells, running monitors, and scheduled
// session_crons into the unified ActiveJob view.
func (f fields) activeJobs(crons []agent.Job) []agent.ActiveJob {
	var tasks []fields
	if raw, ok := f["background_tasks"]; ok {
		_ = json.Unmarshal(raw, &tasks)
	}
	var out []agent.ActiveJob
	for _, t := range tasks {
		if t.str("status") != "running" {
			continue
		}
		var kind string
		var awaits bool
		switch t.str("type") {
		case "shell":
			kind, awaits = agent.JobKindShell, true
		case "monitor":
			kind, awaits = agent.JobKindMonitor, false
		default:
			continue
		}
		summary := truncRunes(firstLineOf(or(t.str("description"), or(t.str("command"), t.str("name")))), 64)
		out = append(out, agent.ActiveJob{
			ID:      t.str("id"),
			Kind:    kind,
			Source:  agent.JobSourceNative,
			Summary: summary,
			Awaits:  awaits,
		})
	}
	for _, c := range crons {
		kind := agent.JobKindTimer
		if c.Recurring {
			kind = agent.JobKindCron
		}
		out = append(out, agent.ActiveJob{
			ID:       c.ID,
			Kind:     kind,
			Source:   agent.JobSourceNative,
			Summary:  truncRunes(firstLineOf(c.Prompt), 64),
			Schedule: c.Schedule,
		})
	}
	return out
}

func firstLineOf(s string) string {
	s = strings.TrimSpace(s)
	if line, _, ok := strings.Cut(s, "\n"); ok {
		return strings.TrimSpace(line)
	}
	return s
}

// spawned is the subagent an Agent tool call started, from its
// PostToolUse: the id it got, and what it was asked. nil for another tool.
func (f fields) spawned() *agent.Subagent {
	if name := f.str("tool_name"); name != "Agent" && name != "Task" {
		return nil
	}
	resp, in := f.obj("tool_response"), f.obj("tool_input")
	id := resp.str("agentId")
	if id == "" {
		return nil
	}
	return &agent.Subagent{
		ID: id, Type: in.str("subagent_type"), Description: or(resp.str("description"), in.str("description")),
		Prompt: or(resp.rawStr("prompt"), in.rawStr("prompt")), Model: resp.str("resolvedModel"),
	}
}

// rawStr returns a string field as it is, newlines kept; "" for another
// type.
func (f fields) rawStr(key string) string {
	var s string
	if raw, ok := f[key]; ok {
		_ = json.Unmarshal(raw, &s) // not a string: ""
	}
	return s
}

// question is the first question an AskUserQuestion input asks.
func (f fields) question() string {
	var qs []fields
	if raw, ok := f["questions"]; ok {
		_ = json.Unmarshal(raw, &qs) // not a list: no question
	}
	if len(qs) == 0 {
		return ""
	}
	return qs[0].str("question")
}

// label is a short name for what a tool wants: Bash(the command),
// Edit(the file).
func label(tool string, input fields) string {
	switch tool {
	case "Bash":
		return "Bash(" + truncRunes(input.str("command"), 48) + ")"
	case "Edit", "Write", "Read", "NotebookEdit":
		p := input.str("file_path")
		return tool + "(" + p[strings.LastIndexByte(p, '/')+1:] + ")"
	case "Grep", "Glob":
		return tool + "(" + truncRunes(input.str("pattern"), 32) + ")"
	}
	return tool
}

// toolKey identifies a tool call by its name and input, which a
// permission request and the tool's end both carry. Keys are compared,
// never shown, so a hash keeps the pane option short.
func toolKey(f fields) string {
	var input any
	if raw, ok := f["tool_input"]; ok {
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.UseNumber()
		_ = dec.Decode(&input) // no input: the name alone
	}
	canon, _ := json.Marshal(input) // maps marshal with sorted keys
	sum := sha256.Sum256(append([]byte(f.str("tool_name")+"\x00"), canon...))
	return hex.EncodeToString(sum[:8])
}

func truncRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

func or(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

// ContextAdvice is what Claude Code's sessions with huge contexts should do.
func (Claude) ContextAdvice() string { return "compact or move earlier" }
