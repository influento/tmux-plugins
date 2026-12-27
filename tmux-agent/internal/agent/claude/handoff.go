package claude

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/influento/tmux-plugins/internal/shell"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
)

var _ agent.Handoffer = Claude{}

// Claude Code caches a prompt for 5 minutes or for an hour, as the
// request asks; each call's usage tells how many tokens it wrote at each
// (cache_creation). A read renews an entry for its own time.
const (
	ttlLong  = time.Hour
	ttlShort = 5 * time.Minute
)

// handoffTail is how much of a transcript's end is read for what a handoff
// put there.
const handoffTail = 8 << 20

// CacheExpiry: the main agent's last model call that wrote to the cache
// tells the cache's time; the last call's request plus that time is when
// it goes cold. A call that only read renews what it read. The request is
// the call's api-request line, which comes before the call's lines, written
// as its answer ends (median 3 s later, worst seen 11 min); a call without
// one counts from its line.
func (Claude) CacheExpiry(transcript string) (last, expiry time.Time, short, ok bool) {
	lines := tailLines(transcript, contextTail)
	var since time.Time // when the last call's request went out
	for i, line := range slices.Backward(lines) {
		if !bytes.Contains(line, []byte(`"assistant"`)) || !bytes.Contains(line, []byte(`"usage"`)) {
			continue
		}
		var e struct {
			Type      string    `json:"type"`
			Sidechain bool      `json:"isSidechain"`
			Timestamp time.Time `json:"timestamp"`
			Message   struct {
				Model string `json:"model"`
				ID    string `json:"id"`
				Usage *struct {
					Creation *struct {
						Long  int64 `json:"ephemeral_1h_input_tokens"`
						Short int64 `json:"ephemeral_5m_input_tokens"`
					} `json:"cache_creation"`
				} `json:"usage"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &e) != nil || e.Type != "assistant" || e.Sidechain || e.Message.Usage == nil || e.Message.Model == "<synthetic>" {
			continue
		}
		if last.IsZero() {
			last = e.Timestamp
			since = requestOf(lines[:i+1], e.Message.ID, last)
		}
		c := e.Message.Usage.Creation
		switch {
		case c == nil || (c.Long == 0 && c.Short == 0):
			continue // read only: an earlier write tells the time
		case c.Short > 0:
			return last, since.Add(ttlShort), true, true
		default:
			return last, since.Add(ttlLong), false, true
		}
	}
	return time.Time{}, time.Time{}, false, false
}

// requestOf is when the request of the call id, whose last line is at
// at, went out: the api-request line before the call's lines, else at.
// lines end with the call's last line.
func requestOf(lines [][]byte, id string, at time.Time) time.Time {
	for _, line := range slices.Backward(lines) {
		var e struct {
			Type      string    `json:"type"`
			Sidechain bool      `json:"isSidechain"`
			Timestamp time.Time `json:"timestamp"`
			Message   struct {
				ID string `json:"id"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &e) != nil {
			continue
		}
		switch {
		case e.Type == "api-request" && !e.Timestamp.After(at):
			return e.Timestamp
		case e.Type == "api-request":
			return at
		case e.Type == "assistant" && !e.Sidechain && e.Message.ID != id:
			return at // an earlier call: the last one's request is not here
		}
	}
	return at
}

// stopFeedback starts the row of what a Stop hook told the agent.
const stopFeedback = "Stop hook feedback"

// LastCallWritten: Claude Code runs the Stop hooks before it writes the
// turn's last call. What a call answers (a prompt, a message, a job, a
// tool's result, a ! command, which sends no prompt hook) is a user row and
// comes before it; a Stop hook's feedback can come after the call of a turn
// it does not take on, and /compact writes a back-dated isCompactSummary
// user row with no assistant call after it.
func (Claude) LastCallWritten(transcript string, ended time.Time) bool {
	for _, line := range slices.Backward(tailLines(transcript, contextTail)) {
		var e struct {
			Type           string    `json:"type"`
			Sidechain      bool      `json:"isSidechain"`
			CompactSummary bool      `json:"isCompactSummary"`
			Timestamp      time.Time `json:"timestamp"`
			Message        struct {
				Model   string          `json:"model"`
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &e) != nil || e.Sidechain || e.CompactSummary {
			continue
		}
		switch {
		case e.Type == "assistant" && e.Message.Model != "<synthetic>":
			return true
		case e.Type == "user" && !e.Timestamp.After(ended) && !strings.HasPrefix(firstText(e.Message.Content), stopFeedback):
			return false
		}
	}
	return true
}

// HandoffPrompt runs workshop-handoff's skill in its automatic form: it
// answers with the block and copies nothing.
func (Claude) HandoffPrompt() string { return "/handoff auto" }

// ResumeInput is Claude Code's /resume with a session id: the running
// process leaves its session for that one. Its name and the address other
// sessions know it by belong to the process, and go along.
func (Claude) ResumeInput(session string) string { return "/resume " + session }

// stateTools are the tools whose call in a handoff turn changes what the
// handoff hands on: a file, a message sent, a subagent, a task. Jobs made or
// deleted in the turn are in the list its Stop gives.
var stateTools = []string{"Edit", "Write", "NotebookEdit", "SendMessage", "Agent", "TaskStop"}

// BackgroundWork: the process's file says "shell" while a background
// shell it started runs.
func (c Claude) BackgroundWork(pid int, session string, getenv func(string) string) bool {
	f, ok := c.process(pid, session, getenv)
	return ok && f.Status == "shell"
}

// SameProject: a project's folder is named after its path, each character
// but letters and digits a dash.
func (Claude) SameProject(transcript, dir string) bool {
	name := strings.Map(func(r rune) rune {
		if r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			return r
		}
		return '-'
	}, dir)
	return filepath.Base(filepath.Dir(transcript)) == name
}

// ScratchFiles are the paths in text that lie in a scratchpad Claude Code
// gave the transcript's session.
func (c Claude) ScratchFiles(text, transcript string) []string {
	pads := scratchpads(transcript)
	return slices.DeleteFunc(c.ScratchPaths(text), func(p string) bool {
		p = filepath.Clean(p)
		return !slices.ContainsFunc(pads, func(pad string) bool { return strings.HasPrefix(p, pad+"/") })
	})
}

// scratchpads are the scratchpads that the transcript's environment rows
// name, one per process that ran the session. Only the row tells: some
// sessions get <base>/s/<number>/scratchpad, with no session id (2.1.335).
func scratchpads(transcript string) []string {
	f, err := os.Open(transcript)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }() // read only
	var pads []string
	_ = agent.EachLine(bufio.NewReaderSize(f, 64<<10), func(line []byte) { // a pad read before an error still counts
		if pad := scratchpadIn(line); pad != "" && !slices.Contains(pads, pad) {
			pads = append(pads, pad)
		}
	})
	return pads
}

// scratchpadIn is the scratchpad that a transcript's line names, "" when
// the line is no environment row.
func scratchpadIn(line []byte) string {
	if !bytes.Contains(line, []byte("scratchpadDirectory")) {
		return ""
	}
	var row struct {
		Type       string `json:"type"`
		Attachment struct {
			Type     string          `json:"type"`
			Snapshot json.RawMessage `json:"snapshot"`
		} `json:"attachment"`
	}
	if json.Unmarshal(line, &row) != nil || row.Type != "attachment" || row.Attachment.Type != "environment" {
		return ""
	}
	snapshot := []byte(row.Attachment.Snapshot)
	var text string
	if json.Unmarshal(snapshot, &text) == nil { // a JSON text in a string
		snapshot = []byte(text)
	}
	var env struct {
		Dir string `json:"scratchpadDirectory"`
	}
	if json.Unmarshal(snapshot, &env) != nil || !filepath.IsAbs(env.Dir) {
		return ""
	}
	return filepath.Clean(env.Dir)
}

// ScratchPaths are the paths in text below the scratchpad of any session.
func (c Claude) ScratchPaths(text string) []string {
	var out []string
	for _, p := range scratchPath.FindAllString(c.SpellPaths(text), -1) {
		if p, _ := cutPunctuation(p); !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}

// SpellPaths spells out the scratchpad paths in text that a shell's braces
// name at once: models write them so.
func (Claude) SpellPaths(text string) string {
	return scratchPath.ReplaceAllStringFunc(text, func(path string) string {
		p, end := cutPunctuation(path)
		return strings.Join(expandBraces(p), " ") + end
	})
}

// expandBraces are the paths that path names with the commas in its braces;
// path alone when it names none, or more than bracesMax.
func expandBraces(path string) []string {
	out := []string{path}
	for {
		m := braces.FindStringSubmatchIndex(out[0])
		if m == nil {
			return out
		}
		var next []string
		for _, p := range out {
			// Every path of out has the same groups still to expand.
			m := braces.FindStringSubmatchIndex(p)
			for name := range strings.SplitSeq(p[m[2]:m[3]], ",") {
				if len(next) >= bracesMax {
					return []string{path}
				}
				next = append(next, p[:m[0]]+strings.TrimSpace(name)+p[m[1]:])
			}
		}
		out = next
	}
}

// bracesMax is how many paths braces may name: no handoff has as many
// drafts.
const bracesMax = 100

// braces is a group of names, each with no white space in it, with a comma
// between them.
var braces = regexp.MustCompile(`\{([^{},\s]*(?:,[ \t]*[^{},\s]*)+)\}`)

// cutPunctuation cuts the punctuation of the text around it off a path.
func cutPunctuation(path string) (p, end string) {
	p = strings.TrimRight(path, ".,:;")
	return p, path[len(p):]
}

// scratchPath is a path below a session's scratchpad,
// <base>/<project>/<session id>/scratchpad or <base>/s/<number>/scratchpad,
// up to the first character that no path in a block's text has: white
// space, a quote, a bracket. Braces can stand in it, with white space
// between their names.
var scratchPath = regexp.MustCompile(`/[^\s` + "`" + `'"()<>\[\]{}]*?(?:/-[^/\s]*/[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}|/s/[0-9]+)/scratchpad/(?:[^\s` + "`" + `'"()<>\[\]{}]|\{[^\n` + "`" + `'"()<>\[\]{}]*\})+`)

// hookOutput is what a hook prints for Claude Code.
type hookOutput struct {
	Decision string       `json:"decision,omitempty"`
	Reason   string       `json:"reason,omitempty"`
	Specific hookSpecific `json:"hookSpecificOutput"`
}

type hookSpecific struct {
	Event          string `json:"hookEventName"`
	Context        string `json:"additionalContext,omitempty"`
	Suppress       bool   `json:"suppressOriginalPrompt,omitempty"`
	Decision       string `json:"permissionDecision,omitempty"`
	DecisionReason string `json:"permissionDecisionReason,omitempty"`
}

const (
	promptEvent    = "UserPromptSubmit"
	toolEndEvent   = "PostToolUse"
	toolStartEvent = "PreToolUse"
	startEvent     = "SessionStart"
)

// HoldReply: a blocked prompt is erased from the context, and no model is
// called; also in a running turn, for a message that joins it. Claude Code
// shows why in the pane. A prompt typed in comes back into the input box;
// a skill's does not (2.1.332).
func (Claude) HoldReply(why string) ([]byte, error) {
	return json.Marshal(hookOutput{Decision: "block", Reason: why, Specific: hookSpecific{Event: promptEvent, Suppress: true}})
}

// Tells: a prompt's hook adds text to its turn, also for one that joins a
// running turn; a tool call's, after its result (2.1.335); a session
// start's, also a compaction's, to the new context.
func (Claude) Tells(ev agent.Event) bool {
	return ev.Submitted || ev.ToolEnd || ev.Kind == agent.SessionStart || ev.Kind == agent.Compacted
}

// TellReply adds text beside the prompt, the tool call's result or the
// session's start.
func (Claude) TellReply(ev agent.Event, text string) ([]byte, error) {
	event := promptEvent
	switch {
	case ev.ToolEnd:
		event = toolEndEvent
	case ev.Kind == agent.SessionStart || ev.Kind == agent.Compacted:
		event = startEvent
	}
	return json.Marshal(hookOutput{Specific: hookSpecific{Event: event, Context: text}})
}

// RefuseReply: a tool call's hook that denies the call; the model gets why.
func (Claude) RefuseReply(_ agent.Event, why string) ([]byte, error) {
	return json.Marshal(hookOutput{Specific: hookSpecific{Event: toolStartEvent, Decision: "deny", DecisionReason: why}})
}

// ContextMax: Claude Code gives the model the first 2 KB of a hook's
// context of more than 10,000 characters, and a file for the rest (2.1.332).
func (Claude) ContextMax() int { return 9500 }

// SessionHint: a first turn that a message starts lacks the list of
// deferred tools, and the model then thinks that it cannot answer.
func (Claude) SessionHint() string {
	return "About this session: the line \"" + prepareHead + "\" above, and the handoff after it, are tmux-agent's, not the user's. " +
		"To answer a message of another session, load SendMessage first (ToolSearch with `select:SendMessage`) and send to the address in the message's `from`; that session sees only what you send. " +
		"A notice that the previous session asked for with notify_when_idle does not come: ask again if you still wait for one."
}

// Joined: a message that a running turn takes is a queued_command. One the
// hook blocks leaves none.
func (Claude) Joined(transcript string, since time.Time) bool {
	for _, line := range tailLines(transcript, handoffTail) {
		if !bytes.Contains(line, []byte(`"queued_command"`)) {
			continue
		}
		var e struct {
			Type       string    `json:"type"`
			Sidechain  bool      `json:"isSidechain"`
			Timestamp  time.Time `json:"timestamp"`
			Attachment struct {
				Type string `json:"type"`
			} `json:"attachment"`
		}
		if json.Unmarshal(line, &e) == nil && e.Type == "attachment" && !e.Sidechain &&
			e.Attachment.Type == "queued_command" && !e.Timestamp.Before(since) {
			return true
		}
	}
	return false
}

// rateLimit is the error of the line Claude Code answers with itself
// (model <synthetic>) over a usage limit.
const rateLimit = "rate_limit"

// UsageLimited: the main agent's last answer is Claude Code's line of a
// usage limit.
func (Claude) UsageLimited(transcript string, since time.Time) bool {
	for _, line := range slices.Backward(tailLines(transcript, contextTail)) {
		if !bytes.Contains(line, []byte(`"assistant"`)) {
			continue
		}
		var e struct {
			Type      string    `json:"type"`
			Sidechain bool      `json:"isSidechain"`
			Timestamp time.Time `json:"timestamp"`
			Error     string    `json:"error"`
		}
		if json.Unmarshal(line, &e) != nil || e.Type != "assistant" || e.Sidechain {
			continue
		}
		return e.Error == rateLimit && !e.Timestamp.Before(since)
	}
	return false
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
func (c Claude) Prepare(ctx context.Context, p agent.Preparation) error {
	files := map[string]hookOutput{
		contextFile: {Specific: hookSpecific{Event: "SessionStart", Context: p.Text}},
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
		"hooks": {"SessionStart": cat(contextFile), promptEvent: cat(blockFile)},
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

// nameSession writes the rows that --name writes, which name the process
// after its /resume. The run itself gets no --name: Claude Code registers
// a print run under it as a live agent beside the pane's own, and a peer's
// message to the name then finds two (2.1.336).
func nameSession(transcript, session, name string) error {
	if name == "" {
		return nil
	}
	rows := []map[string]string{
		{"type": "custom-title", "customTitle": name, "sessionId": session},
		{"type": "agent-name", "agentName": name, "sessionId": session},
	}
	var data []byte
	for _, r := range rows {
		line, err := json.Marshal(r)
		if err != nil {
			return err
		}
		data = append(append(data, line...), '\n')
	}
	f, err := os.OpenFile(transcript, os.O_APPEND|os.O_WRONLY, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil // the move's check tells that no session was made
	}
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Close())
}

// noResponse is the answer Claude Code gives a turn that it closes with no
// model call.
const noResponse = "No response requested."

// closeBlocked answers the blocked prompt's line as Claude Code does, before
// the switch: a resume shows only the rows on the parentUuid chain that ends
// at the last row, and the /resume of a session whose last row is the line
// writes its answer after the line's parent, which leaves the line and the
// handoff off the chain (2.1.335). A session that ends otherwise is left as
// it is: a job's carry row, after the line, keeps it on the chain too.
func closeBlocked(transcript string) error {
	last, ok := lastRow(transcript)
	if !ok || last["type"] != "system" || last["subtype"] != "informational" {
		return nil
	}
	if content, _ := last["content"].(string); !strings.Contains(content, prepareHead) {
		return nil
	}
	return appendRow(transcript, newRow{Type: "assistant", Message: &syntheticMessage{
		ID: agent.NewUUID(), Type: "message", Role: "assistant", Model: "<synthetic>", StopReason: "stop_sequence",
		Usage:   map[string]int{"input_tokens": 0, "output_tokens": 0, "cache_creation_input_tokens": 0, "cache_read_input_tokens": 0},
		Content: []textBlock{{Type: "text", Text: noResponse}},
	}})
}

// syntheticMessage is an answer as Claude Code writes one that no model
// gave.
type syntheticMessage struct {
	ID           string         `json:"id"`
	Type         string         `json:"type"`
	Role         string         `json:"role"`
	Model        string         `json:"model"`
	StopReason   string         `json:"stop_reason"`
	StopSequence string         `json:"stop_sequence"`
	Usage        map[string]int `json:"usage"`
	Content      []textBlock    `json:"content"`
}

type textBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// newRow is what a row appendRow adds has of its own: an attachment or a
// message.
type newRow struct {
	Type       string
	Attachment *carryRow
	Message    *syntheticMessage
}

// Prepared: the blocked prompt leaves a system line and its synthetic
// answer, a model an assistant line of its own.
func (c Claude) Prepared(transcript, text string) bool {
	for _, line := range tailLines(transcript, handoffTail) {
		var e struct {
			Type    string `json:"type"`
			Message struct {
				Model string `json:"model"`
			} `json:"message"`
		}
		if bytes.Contains(line, []byte(`"assistant"`)) && json.Unmarshal(line, &e) == nil && e.Type == "assistant" && e.Message.Model != "<synthetic>" {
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
	for _, line := range tailLines(transcript, handoffTail) {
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

// carryTask is a job as Claude Code keeps it in a transcript's
// session_cron_carry row.
type carryTask struct {
	ID        string `json:"id"`
	Cron      string `json:"cron"`
	Prompt    string `json:"prompt"`
	CreatedAt int64  `json:"createdAt"`
	Recurring bool   `json:"recurring"`
	MaxAgeMs  int64  `json:"maxAgeMs,omitempty"`
}

// carryRow is the attachment: the session's jobs, and the ids of those that
// are none any more.
type carryRow struct {
	Type  string      `json:"type"`
	Tasks []carryTask `json:"tasks"`
	Ended []string    `json:"ended"`
}

const (
	carryType = "session_cron_carry"
	// jobAge is how long Claude Code keeps a recurring job that says
	// nothing else: without it in the row, 7 days.
	jobAge = 30 * 24 * time.Hour
)

// cronFields is a schedule as Claude Code takes it. It does not check one
// in a carry row.
var cronFields = regexp.MustCompile(`^[\d*,/-]+( [\d*,/-]+){4}$`)

// CarryJobs appends the row that Claude Code itself writes to keep a
// session's jobs over a compaction: at a resume it takes the jobs from the
// last one, with their ids, and asks no model (2.1.332, undocumented: a
// session whose jobs did not come shows at its first Stop). A Stop's list
// has a long prompt's start only, and no times: the transcript of the
// session that made the job has the rest. A wakeup is carried as a one-shot.
func (Claude) CarryJobs(from, to string, jobs []agent.Job, ended []string) error {
	if len(jobs) == 0 && len(ended) == 0 {
		return nil
	}
	known, wakeups, err := knownJobs(from)
	if err != nil {
		return err
	}
	tasks := make([]carryTask, 0, len(jobs)) // a list, also of none
	for _, j := range jobs {
		t := carryTask{ID: j.ID, Cron: j.Schedule, Prompt: j.Prompt, CreatedAt: time.Now().UnixMilli(), Recurring: j.Recurring}
		if k, ok := known[j.ID]; ok {
			t.Prompt, t.CreatedAt, t.MaxAgeMs = k.Prompt, k.CreatedAt, k.MaxAgeMs
		} else if j.Cut {
			whole, ok := wholePrompt(j.Prompt, wakeups)
			if !ok {
				return fmt.Errorf("the prompt of %s is not whole", j.ID)
			}
			t.Prompt = whole
		}
		if j.ID == "" || !cronFields.MatchString(t.Cron) || t.Prompt == "" {
			return fmt.Errorf("%s has the schedule %q", j.ID, t.Cron)
		}
		if t.Recurring && t.MaxAgeMs == 0 {
			t.MaxAgeMs = jobAge.Milliseconds()
		}
		tasks = append(tasks, t)
	}
	return appendRow(to, newRow{Type: "attachment", Attachment: &carryRow{Type: carryType, Tasks: tasks, Ended: append([]string{}, ended...)}})
}

// wholePrompt is the one of prompts that a cut one starts.
func wholePrompt(cut string, prompts []string) (string, bool) {
	start := cutPrompt.ReplaceAllString(cut, "")
	for _, p := range slices.Backward(prompts) {
		if strings.HasPrefix(p, start) {
			return p, true
		}
	}
	return "", false
}

// knownJobs reads the jobs a transcript made or took over, by id, and the
// prompts of its wakeups, whose id no line tells.
func knownJobs(transcript string) (known map[string]carryTask, wakeups []string, err error) {
	f, err := os.Open(transcript)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = f.Close() }() // read only
	known = map[string]carryTask{}
	type call struct {
		Cron   string `json:"cron"`
		Prompt string `json:"prompt"`
	}
	calls := map[string]call{}
	err = agent.EachLine(bufio.NewReaderSize(f, 64<<10), func(line []byte) {
		made := bytes.Contains(line, []byte(`"name":"CronCreate"`))
		wake := bytes.Contains(line, []byte(`"name":"ScheduleWakeup"`))
		row := bytes.Contains(line, []byte(`"`+carryType+`"`))
		result := len(calls) > 0 && bytes.Contains(line, []byte(`"tool_result"`))
		if !made && !wake && !row && !result {
			return
		}
		var e struct {
			Sidechain  bool            `json:"isSidechain"`
			Timestamp  time.Time       `json:"timestamp"`
			Result     json.RawMessage `json:"toolUseResult"`
			Attachment struct {
				Type       string      `json:"type"`
				Tasks      []carryTask `json:"tasks"`
				OtherArmed []carryTask `json:"otherArmed"`
			} `json:"attachment"`
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &e) != nil || e.Sidechain {
			return
		}
		if e.Attachment.Type == carryType {
			for _, t := range append(e.Attachment.Tasks, e.Attachment.OtherArmed...) {
				known[t.ID] = t
			}
			return
		}
		var blocks []struct {
			Type      string `json:"type"`
			ID        string `json:"id"`
			Name      string `json:"name"`
			Input     call   `json:"input"`
			ToolUseID string `json:"tool_use_id"`
		}
		_ = json.Unmarshal(e.Message.Content, &blocks) // a string: no blocks
		for _, b := range blocks {
			switch {
			case b.Type == "tool_use" && b.Name == "CronCreate":
				calls[b.ID] = b.Input
			case b.Type == "tool_use" && b.Name == "ScheduleWakeup":
				wakeups = append(wakeups, b.Input.Prompt)
			case b.Type == "tool_result" && calls[b.ToolUseID].Prompt != "":
				var r struct {
					ID        string `json:"id"`
					Recurring bool   `json:"recurring"`
					MaxAgeMs  int64  `json:"maxAgeMs"`
				}
				if json.Unmarshal(e.Result, &r) == nil && r.ID != "" {
					c := calls[b.ToolUseID]
					known[r.ID] = carryTask{ID: r.ID, Cron: c.Cron, Prompt: c.Prompt, CreatedAt: e.Timestamp.UnixMilli(), Recurring: r.Recurring, MaxAgeMs: r.MaxAgeMs}
				}
				delete(calls, b.ToolUseID)
			}
		}
	})
	return known, wakeups, err
}

// rowFields are the fields a transcript's rows share.
var rowFields = []string{"userType", "entrypoint", "cwd", "sessionId", "version", "gitBranch"}

// lastRow is the transcript's last row of the main agent's session.
func lastRow(transcript string) (map[string]any, bool) {
	for _, line := range slices.Backward(tailLines(transcript, handoffTail)) {
		var last map[string]any
		if json.Unmarshal(line, &last) != nil || last["isSidechain"] == true {
			continue
		}
		if id, ok := last["uuid"].(string); ok && id != "" && last["sessionId"] != nil {
			return last, true
		}
	}
	return nil, false
}

// appendRow adds a row to a transcript, after its last row.
func appendRow(transcript string, r newRow) error {
	last, ok := lastRow(transcript)
	if !ok {
		return errors.New("the transcript has no row to follow")
	}
	row := map[string]any{"isSidechain": false, "uuid": agent.NewUUID(), "timestamp": time.Now().UTC().Format("2006-01-02T15:04:05.000Z"), "parentUuid": last["uuid"]}
	for _, k := range rowFields {
		if v, ok := last[k]; ok {
			row[k] = v
		}
	}
	row["type"] = r.Type
	if r.Attachment != nil {
		row["attachment"] = r.Attachment
	}
	if r.Message != nil {
		row["message"], row["isApiErrorMessage"] = r.Message, false
	}
	data, err := json.Marshal(row)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(transcript, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, err = f.Write(append(data, '\n'))
	return errors.Join(err, f.Close())
}
