// Package agent is tmux-agent's agent layer: the contract every integration
// implements, the launcher every agent starts through, the neutral events
// and what they do to flags, records and window titles. It knows no agent;
// adapters translate their agent's hooks and arguments into this package's
// terms, and only the CLI imports them, to register them.
package agent

import (
	"context"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/git"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
	"github.com/influento/tmux-plugins/tmux-agent/internal/tally"
)

// Agent is the one required part of an integration: with only a name and a
// command, the launcher reports start, end and exit code.
type Agent interface {
	// Name is the registry key, the argument of `hook` and `run`, and the
	// name of the shell function shell-init defines.
	Name() string
	// Command is the program the launcher runs.
	Command() string
}

// HookReader turns the agent's hook payload into a neutral event, with
// access to the hook's context and environment (for example to resolve child
// subagent conversations via a local API). ok is false for an event that
// means nothing to the pane. With a nil getenv it asks no such API.
type HookReader interface {
	ReadHook(ctx context.Context, payload []byte, getenv func(string) string) (ev Event, ok bool, err error)
}

// OneShotter tells a run that is one turn (claude -p) from an interactive
// one. Without it every run is interactive.
type OneShotter interface {
	OneShot(args []string) bool
}

// Resumer builds the arguments that resume a session, and reads which
// session a run's arguments resume. Without it a restore leaves a shell.
type Resumer interface {
	ResumeArgs(session string) []string
	ResumedSession(args []string) string
}

// Roler reads the role an agent process runs as from its arguments: the
// agent type a tool started it with (claude --agent wb-reviewer); "" for
// none.
type Roler interface {
	Role(args []string) string
}

// ProcessNamer lists the names the agent's processes run under. An adapter
// with hook events needs it: it is how a hook tells the run's own agent from
// one started inside it.
type ProcessNamer interface {
	ProcessNames() []string
}

// Titler reads a session's title from the agent's transcript, or returns
// "": the token report names a session's rows by it. A title the agent
// gave the session itself is sure, and replaces a stand-in (such as the
// first prompt's first words).
type Titler interface {
	Title(transcript string) (title string, sure bool)
}

// Namer names an agent's session, the name its own channel (Peer) knows
// it by. The launcher starts the agent under its window's name, and a
// window renamed later renames the running session through its input box.
type Namer interface {
	// Named is the name args start the agent under; "" for none.
	Named(args []string) string
	// WithName returns args that start the agent under name, in place of
	// a name they give.
	WithName(args []string, name string) []string
	// RenameInput is the text that, typed into the agent's input box and
	// sent with Enter, renames its running session.
	RenameInput(name string) string
	// Ready tells that the agent process pid idles in session at an
	// empty input box that takes text, from the agent's own files and the
	// pane's screen (capture-pane -e): a rename typed in then joins no
	// draft, answers no dialog and queues behind no turn.
	Ready(pid int, session, screen string, getenv func(string) string) bool
}

// SessionRenamer renames a running session out of band (for example via a
// local HTTP API) rather than through CLI flags or typing into the TUI.
// The launcher still names the tmux window (<repo>-<agent>) and tracks
// @agent_name; hooks call RenameSession whenever @agent_name differs from
// @agent_name_given. ok is false when the agent's API is not reachable from
// the caller's environment.
type SessionRenamer interface {
	RenameSession(ctx context.Context, session, name string, getenv func(string) string) (ok bool, err error)
}

// DraftReader reads, from the pane's screen (capture-pane -e), whether the
// agent's input box holds a draft: text the user typed and did not send,
// which a prompt typed in would join. ok is false where it reads no box
// that takes text (Ready would say no): a prompt then waits until it reads
// an empty one.
type DraftReader interface {
	Draft(screen string) (draft, ok bool)
}

// ApprovalReader reads, from the pane's screen (capture-pane -e), whether
// the agent is showing a permission/approval prompt waiting on the user,
// and returns a short reason for the needs-you flag. Used for agents that
// have no PermissionRequest hook.
type ApprovalReader interface {
	ApprovalPrompt(screen string) (reason string, waiting bool)
}

// InputCommander tells text that the agent's input box takes as a command
// of its own, not as a prompt: typed in, it starts no turn.
type InputCommander interface {
	InputCommand(text string) bool
}

// SessionClearer is an agent that clears its conversation in place,
// starting a fresh session in the same process at a command typed into its
// input box.
type SessionClearer interface {
	ClearSessionInput() string
}

// SessionCleaner removes per-session runtime files an adapter cached on disk
// once the session ends, and prunes stale files whose sessions no longer run.
type SessionCleaner interface {
	CleanSession(session string, getenv func(string) string)
	PruneSessions(server int, live map[string]bool, now time.Time, getenv func(string) string) error
}

// PrePasteKeyer gives tmux key names (for send-keys) to send before
// paste-buffer when typing into the agent's input box.
type PrePasteKeyer interface {
	PrePasteKeys() []string
}

// Teller gives the agent text beside an event, through what the event's
// hook prints: Tells reports the events whose hook can, TellReply is what
// it prints, for text of at most ContextMax bytes.
type Teller interface {
	Tells(ev Event) bool
	TellReply(ev Event, text string) ([]byte, error)
	ContextMax() int
}

// ToolNoter adds a line of the adapter's own to the tmux-agent commands
// that a session's start and a compaction tell its agent (a Teller): how
// that agent must run them.
type ToolNoter interface {
	ToolNote() string
}

// EmptyReplyer gives the hook stdout an agent expects when the hook has
// nothing else to say (for example "{}" when the agent parses every hook's
// stdout as JSON). Without it, a hook prints nothing unless it replies. ev is
// the zero Event for a payload that could not be read.
type EmptyReplyer interface {
	EmptyReply(ev Event) []byte
}

// LazyStarter is an agent whose SessionStart hook does not fire when its
// TUI opens, only when its first prompt runs. The launcher's watcher checks
// the pane's screen (capture-pane -p) with StartupReady and signals start
// once the TUI's input box is ready, instead of waiting for SessionStart.
type LazyStarter interface {
	StartupReady(screen string) bool
}

// EmptyChatReader is an agent whose new conversation (agy's /new or /clear)
// sends no hook until its first prompt, so only the screen (capture-pane -p
// -e) tells that the pane's session is over. The agent's FileWatcher must
// name a file the agent writes at the command: it wakes the watcher.
type EmptyChatReader interface {
	EmptyChat(screen string) bool
}

// Interrupter reads from the agent's transcript when the user last cut a
// turn short (declined a permission, pressed Esc). The agent sends no hook
// for that, so without it a working or needs-you flag stays until the next
// prompt.
type Interrupter interface {
	Interrupted(transcript string) (at time.Time, ok bool)
}

// Idler reads, from a file the agent keeps for its running process, when
// that process went idle in a session: the end of a turn that sends no
// hook and writes nothing to the transcript (Esc before the first token).
// ok is false while the process works or waits on the user, or when its
// file says nothing of that session. StatusFile is the file the watcher
// follows for it; "" for an agent that keeps none, whose IdleSince asks a
// server and so is not called under the lock (askIdle).
type Idler interface {
	IdleSince(ctx context.Context, pid int, session string, getenv func(string) string) (at time.Time, ok bool)
	StatusFile(pid int, getenv func(string) string) string
}

// SubagentWaiter tells, from the transcript, that an agent whose process
// file (Idler) counts it as busy while its subagents run idles at its
// prompt: its last turn ended at, and it awaits their reports.
type SubagentWaiter interface {
	AwaitsSubagents(transcript string) (at time.Time, ok bool)
}

// Peer is an agent's own channel between two of its sessions: Claude
// Code's SendMessage. Agents reach one another through tmux-agent send
// alone, which finds a pane during a move, has a receipt and tells the
// agent who sent: a tool call that sends in the channel (Event.PeerTo) to
// an agent in another pane is refused.
type Peer interface {
	// PeerAddresses are the addresses in the channel of session, which
	// the agent process pid runs; none when the agent does not tell them.
	PeerAddresses(pid int, session string, getenv func(string) string) []string
	// RefuseReply is what a tool call's hook prints so that the agent
	// does not make the call; why goes to the model.
	RefuseReply(ev Event, why string) ([]byte, error)
}

// Answerer reads the agent's answers from its transcript: the text of each
// turn's last message, oldest first, at most the last n.
type Answerer interface {
	Answers(transcript string, n int) []Answer
}

// Recapper reads what a session was about from its transcript, for the
// list of sessions to resume (resume.go).
type Recapper interface {
	Recap(transcript string) (Recap, error)
}

// Recap is what a transcript tells of its session; "" for what it does not.
// A warm ping and its answer count for nothing in it.
type Recap struct {
	Dir     string // the folder the agent resumes the session in
	Branch  string // the branch of the last line
	Name    string // the session's name, its window's
	Role    string // the role the agent ran as (Roler)
	OneShot bool   // a run of one prompt
	// First and Last are the first and the last prompt, as typed, and
	// Answer the text of the last turn's end. At is the time of the later
	// of Last and Answer.
	First, Last, Answer string
	At                  time.Time
}

// LastCommander reads from the agent's transcript the shell command of the
// last turn's last tool call: "" when that call ran no shell, or the turn
// made none.
type LastCommander interface {
	LastCommand(transcript string) string
}

// BlockedReader reads from the agent's transcript why the last turn's last
// tool call is waiting on the user to allow and retry it (Claude Code's
// auto mode block); "" when the turn ended without one.
type BlockedReader interface {
	Blocked(transcript string) string
}

// Answer is the text an agent ended a turn with, and when it wrote it.
type Answer struct {
	Text string
	At   time.Time
}

// ContextGauge reads how full the agent's context is: the tokens its last
// model call held (with the call's model), which change only with the
// transcript, and the limit they count against, which changes with the
// settings. Both are read again each time, so a changed setting shows at
// the next turn end. ok is false before the first model call. cwd is the
// session's folder now; start, when known, the folder the agent process
// started in, for a reader whose environment is not the agent's (a watcher).
// window is the context window the agent gave its status line command
// (StatusReader), 0 when it gave none.
type ContextGauge interface {
	ContextUsed(transcript string) (used int64, model string, ok bool)
	ContextLimit(model, cwd, start string, window int64, getenv func(string) string) int64
}

// Context reads the used tokens and limit from g, returning ok=false before
// the first model call.
func Context(g ContextGauge, transcript, cwd, start string, window int64, getenv func(string) string) (used, limit int64, ok bool) {
	used, model, ok := g.ContextUsed(transcript)
	if !ok {
		return 0, 0, false
	}
	return used, g.ContextLimit(model, cwd, start, window, getenv), true
}

// ModelTeller reads the model the agent's last model call ran on, and its
// effort, as the panel shows them; "" before the first call.
type ModelTeller interface {
	Model(transcript string) string
}

// ModelSplitter splits what its ModelTeller tells into the model's short
// name, for the panel's model column, and its effort on the panel's scale
// (1 to attention.EffortLevels, 0 for unknown).
type ModelSplitter interface {
	ModelParts(model string) (name string, level int)
}

// Status is what an agent tells its status line command.
type Status struct {
	Session string // the session it is of
	Window  int64  // the context window the agent counts with, in tokens; 0 for not told
	Project string // the folder the agent started in
	// How much of the account's limits is used; nil for not told.
	FiveHour, SevenDay *store.Limit
}

// StatusReader reads the input the agent gives its status line command. ok
// is false for input that names no session, or neither a window nor a limit.
type StatusReader interface {
	ReadStatus(input []byte) (s Status, ok bool)
}

// FileWatcher names the files and folders of the agent's own that the
// watcher follows for the session whose transcript is given, beside the
// transcript: a subagent's files, say. A path that does not exist yet is
// followed once it does.
type FileWatcher interface {
	WatchedFiles(transcript string) []string
}

// SubagentReader reads a session's subagents from the agent's own files,
// which hold more than its hooks: the result, the tokens, how each ended.
// The files can be large, so full reads run outside the hook, after the
// subagent ended (see ScanSubagents).
type SubagentReader interface {
	// SubagentIDs lists the subagents in the files of the session whose
	// transcript is given.
	SubagentIDs(transcript string) ([]string, error)
	// ReadSubagent reads one of them. Its Outcome is "" while it runs; the
	// rest of the files is then left unread.
	ReadSubagent(transcript, id string) (Subagent, error)
	// SubagentSessions lists every session whose files hold subagents.
	SubagentSessions(getenv func(string) string) ([]SessionFiles, error)
	// SubagentEnded tells from the agent's files, without reading a
	// history, how a subagent ended; "" while it runs. A subagent the user
	// stops sends no hook, so only its files tell.
	SubagentEnded(transcript, id string) Outcome
	// SubagentSize is the history's bytes, without a read; 0 when it is
	// gone. A subagent that goes on after its end, at a message its agent
	// sends it, gets a larger one.
	SubagentSize(transcript, id string) (int64, error)
}

// Pricer tells what a model's tokens cost at list price.
type Pricer interface {
	Price(model string) (tally.Price, bool)
}

// SessionFiles names a session and its transcript.
type SessionFiles struct {
	Session, Transcript string
}

// Subagent is what an event or the agent's files tell about one subagent.
type Subagent struct {
	ID, Type, Description, Prompt, Result, Model, Effort, Transcript string
	Depth                                                            int
	Started, Ended                                                   time.Time
	Outcome                                                          Outcome
	Tokens                                                           *Tokens
	Size                                                             int64 // of the history read
	// Elsewhere is the session whose files hold the subagent's start,
	// when that is not the session read: the files of a subagent that ran
	// across a /clear are split.
	Elsewhere string
}

// Tokens are the tokens a subagent's model calls used, by kind.
type Tokens = store.Tokens

// Outcome is how a subagent ended.
type Outcome string

// The outcomes. The zero Outcome is a subagent that still runs.
const (
	OutcomeDone    Outcome = "done"    // it finished and reported
	OutcomeStopped Outcome = "stopped" // the user stopped it
	OutcomeUnknown Outcome = "unknown" // its files stop without saying
)

// Compactor is an agent that compacts its own context at a command typed
// into its input box (keep.go). A full session compacts that way, not by a
// move.
type Compactor interface {
	CompactInput() string
	// Compacted reports whether the transcript has a compaction that ended
	// at or after since.
	Compacted(transcript string, since time.Time) bool
}

// Warmer keeps an idle session's prompt cache warm (keep.go): a prompt
// that reads the whole context, for up to WarmFor after the session's last
// real turn. An idle session is kept warm, not moved.
type Warmer interface {
	WarmPrompt() string
	// WarmFor is how long after its last real turn the adapter keeps an
	// idle session warm when no option says; 0 keeps none warm.
	WarmFor() time.Duration
}

// GoalReader is an agent whose session can hold a goal that every prompt
// wakes: the agent's turn ends check it, and an unmet one takes the turn on.
// A ping or a move types a prompt, so neither goes to a session whose goal
// is open (keep.go).
type GoalReader interface {
	// ReadGoal goes on from last, its previous answer (zero for none): the
	// watcher asks again every few seconds, of transcripts of 100 MB and more.
	ReadGoal(transcript string, last GoalRead) GoalRead
}

// GoalRead is what a transcript told of its session's goal.
type GoalRead struct {
	Transcript string
	To         int64 // the offset after the last whole line read
	Open       bool
}

// InputClearer inspects the agent's input box on screen and gives the tmux
// key names that empty it.
type InputClearer interface {
	// InputHolds reports whether the input box on the screen (capture-pane
	// -e) holds exactly text; ClearInput is the tmux key names (for
	// send-keys) that empty the box on screen.
	InputHolds(screen, text string) bool
	ClearInput(screen string) []string
}

// Rewinder is a Warmer that takes each ping back with the agent's rewind,
// so that the session keeps no trace of it. Without it, the ping stays in
// the session.
type Rewinder interface {
	InputClearer
	// RewindInput, typed into the input box, opens the agent's rewind.
	RewindInput() string
	// RewindKey is the next key (a tmux key name) that takes the rewind
	// on the screen (capture-pane -e) back to before prompt; "" while the
	// screen shows no step of it.
	RewindKey(screen, prompt string) string
}

// CacheReader reads when an idle session's prompt cache goes cold, which is
// when its move is due.
type CacheReader interface {
	// CacheExpiry reads, from the transcript, the main agent's last model
	// call (last) and when the cache it used goes cold; short is a cache
	// kept for minutes, not an hour. ok is false when no call tells.
	CacheExpiry(transcript string) (last, expiry time.Time, short, ok bool)
	// LastCallWritten reports whether the transcript has the last model
	// call of the main agent's turn that ended at ended.
	LastCallWritten(transcript string, ended time.Time) bool
}

// HandoffTurner starts the turn that writes the handoff, and tells what
// keeps it from starting or spoils it.
type HandoffTurner interface {
	// HandoffPrompt is the text typed in to start the handoff turn.
	HandoffPrompt() string
	// BackgroundWork reports whether work the agent process pid started
	// in session runs on in the background (a shell).
	BackgroundWork(pid int, session string, getenv func(string) string) bool
	// Joined reports whether a message joined a running turn since.
	Joined(transcript string, since time.Time) bool
	// UsageLimited reports whether the main agent's last answer, at or
	// after since, says that the account's usage limit was reached.
	UsageLimited(transcript string, since time.Time) bool
}

// HandoffSaver is what turns the handoff the agent wrote into the text for
// the new session, of at most the Teller's ContextMax bytes.
type HandoffSaver interface {
	Teller
	// ScratchFiles are the paths in text that lie in a folder the agent
	// gave the session of the transcript for its own files, ScratchPaths
	// those in any session's. SpellPaths is text with those that it names
	// several of at once spelled out, each in full.
	ScratchFiles(text, transcript string) []string
	ScratchPaths(text string) []string
	SpellPaths(text string) string
	// SessionHint is what a prepared session must know of the agent's own
	// ways: how to answer a message, and what a move loses.
	SessionHint() string
}

// SessionPreparer makes the new session on disk, beside the old one.
type SessionPreparer interface {
	// SameProject reports whether a session started in dir is kept beside
	// transcript, where the agent finds it; TranscriptOf is the transcript
	// of session there.
	SameProject(transcript, dir string) bool
	TranscriptOf(old, session string) string
	// Prepare makes a session on disk whose context is p.Text, and asks no
	// model. Prepared reports whether the session holds text whole and no
	// model was asked in it.
	Prepare(ctx context.Context, p Preparation) error
	Prepared(transcript, text string) bool
	// CarryJobs makes the session of transcript to have jobs, and none of
	// ended (ids), once it is resumed; from is the transcript of the session
	// that has them now.
	CarryJobs(from, to string, jobs []Job, ended []string) error
}

// SessionTeller tells which session a running agent process is in.
type SessionTeller interface {
	// SessionOf is the session the agent process pid is in now.
	SessionOf(pid int, getenv func(string) string) (session string, ok bool)
}

// PromptHolder keeps prompts from a session that moves, and gives them to
// the agent afterwards, as a hook's context (Teller).
type PromptHolder interface {
	Teller
	// HoldReply is what a prompt's hook prints so that the agent drops the
	// prompt, with no model asked; why is shown to the user.
	HoldReply(why string) ([]byte, error)
	// HoldsContext reports whether the transcript holds text whole as what
	// a hook gave the agent.
	HoldsContext(transcript, text string) bool
}

// Handoffer moves an idle session to a new one before its prompt cache goes
// cold (handoff.go): a prompt that makes the agent write what the next
// session needs, a new session prepared beside the old one that holds it,
// then one switch to that session in the same process (ResumeInput). The
// shared code asks it for results; how the agent gets there is its own. A
// move needs every part; a step takes only the part that it uses.
type Handoffer interface {
	CacheReader
	HandoffTurner
	HandoffSaver
	SessionPreparer
	ResumeInputer
	SessionTeller
	PromptHolder
	InputClearer
}

// Preparation is the session a SessionPreparer prepares.
type Preparation struct {
	Session    string
	Transcript string   // where the agent keeps the session (TranscriptOf)
	Text       string   // what the new session's agent gets
	Handoff    string   // the handoff as the previous session wrote it, for the user
	Name       string   // the name the new session takes; "" for none
	Dir        string   // the folder the run starts in
	Files      string   // a folder for the run's own files
	Env        []string // the run's environment
}

// Job is a prompt an agent is to get at a set time, which lives in its
// session alone.
type Job struct {
	ID        string `json:"id"`
	Schedule  string `json:"schedule"` // five cron fields, local time
	Recurring bool   `json:"recurring"`
	Prompt    string `json:"prompt"`
	Cut       bool   `json:"cut,omitempty"` // the prompt is not whole
}

// ResumeInputer gives the text that, typed into the agent's input box,
// leaves its session for session in the same process. Without it, a
// session goes back by ending the agent and resuming (Resumer).
type ResumeInputer interface {
	ResumeInput(session string) string
}

// Marker gives the glyph and the colour (#rrggbb) the panel marks the
// agent's windows with. Without it the agent gets the panel's default mark.
type Marker interface {
	Mark() (glyph, colour string)
}

// Generic is an agent the registry does not know: a name that is also its
// command. It gets what the launcher reports and nothing else.
type Generic string

// Name is the agent's name.
func (g Generic) Name() string { return string(g) }

// Command is the program, the same as the name.
func (g Generic) Command() string { return string(g) }

// CommandName is the name tmux shows for an agent's pane: the command's
// base name, which the launcher puts in argv[0].
func CommandName(a Agent) string { return filepath.Base(a.Command()) }

// Registry holds the known agents.
type Registry struct {
	agents []Agent
}

// NewRegistry returns a registry of agents.
func NewRegistry(agents ...Agent) *Registry {
	return &Registry{agents: slices.Clone(agents)}
}

// Lookup returns the registered agent of that name.
func (r *Registry) Lookup(name string) (Agent, bool) {
	for _, a := range r.agents {
		if a.Name() == name {
			return a, true
		}
	}
	return nil, false
}

// Get returns the registered agent of that name, else a generic one.
func (r *Registry) Get(name string) Agent {
	if a, ok := r.Lookup(name); ok {
		return a
	}
	return Generic(name)
}

// ModelParts splits the model of the named agent (ModelSplitter); "" for
// an agent that does not.
func (r *Registry) ModelParts(name, model string) (short string, level int) {
	a, _ := r.Lookup(name)
	if s, ok := a.(ModelSplitter); ok {
		return s.ModelParts(model)
	}
	return "", 0
}

// ByProcess is the agent whose process names hold name.
func (r *Registry) ByProcess(name string) (Agent, bool) {
	for _, a := range r.agents {
		if p, ok := a.(ProcessNamer); ok && slices.Contains(p.ProcessNames(), name) {
			return a, true
		}
	}
	return nil, false
}

// Agents returns the registered agents.
func (r *Registry) Agents() []Agent { return slices.Clone(r.agents) }

// CommandNames returns the names tmux shows for the registered agents'
// panes.
func (r *Registry) CommandNames() []string {
	var names []string
	for _, a := range r.agents {
		names = append(names, CommandName(a))
	}
	return names
}

// ProcessNames returns the process names of every registered agent.
func (r *Registry) ProcessNames() []string {
	var names []string
	for _, a := range r.agents {
		if p, ok := a.(ProcessNamer); ok {
			names = append(names, p.ProcessNames()...)
		}
	}
	return names
}

// Kind is what a neutral event is about.
type Kind int

// The neutral events. The zero Kind is no event.
const (
	_             Kind = iota
	SessionStart       // a session began, resumed, or replaced the last one (/clear)
	Working            // a turn started, or a tool started or finished
	NeedsInput         // the agent waits on a decision
	TurnEnd            // a turn finished
	SessionEnd         // the session ended
	SubagentStart      // a subagent started
	SubagentEnd        // a subagent ended
	Compacted          // the agent compacted its context
)

var kindNames = [...]string{
	"none", "session-start", "working", "needs-input", "turn-end",
	"session-end", "subagent-start", "subagent-end", "compacted",
}

func (k Kind) String() string {
	if int(k) < 0 || int(k) >= len(kindNames) {
		return "kind-" + strconv.Itoa(int(k))
	}
	return kindNames[k]
}

// End is how a session ended.
type End string

// The ends.
const (
	EndExited  End = "exited"  // the user ended it, or it finished by itself
	EndKilled  End = "killed"  // the launcher got SIGHUP or SIGTERM
	EndUnknown End = "unknown" // the agent cannot tell: a kill, or a one-shot run ending
)

// Event is one neutral event, the same for every agent.
type Event struct {
	Kind Kind
	// Name is the agent's own name for the event, for the log: set also
	// on an event the adapter drops.
	Name       string
	SessionID  string // empty when the agent did not say
	Transcript string
	Cwd        string
	// Resume marks a SessionStart that continues an earlier session, and
	// Clear a SessionEnd or SessionStart where a new session replaces the
	// last one in the same process: its subagents run on.
	Resume, Clear bool
	// Reason is what a NeedsInput event waits on, as the flag shows it.
	Reason string
	// Tool identifies the tool call a Working or NeedsInput event is about,
	// so a decision pending on one tool is not cleared when another tool
	// that ran beside it finishes. Empty when there is none.
	Tool string
	// ToolEnd marks a Working event sent when a tool finished.
	ToolEnd bool
	// By is the subagent that sent the event; "" for the agent itself. The
	// agent's subagents run beside it, in its session and pane.
	By string
	// Subagents are, on a TurnEnd, the subagents still running, by the ids
	// their events carry in By. Each one's report starts another turn.
	Subagents []string
	// Awaits is, on a TurnEnd, how many pieces of background work the agent
	// started and awaits, other than subagents where it tells them apart
	// (a shell, a task): their end wakes it with a new turn.
	Awaits int
	// ActiveJobs are, on a TurnEnd, all running or scheduled jobs the agent
	// reports (shells, monitors, one-shot timers, recurring crons).
	ActiveJobs []ActiveJob
	// Canceled is true on a TurnEnd when the user cut the turn short: the
	// flag clears instead of marking the pane done.
	Canceled bool
	// End is how a SessionEnd ended.
	End End
	// Submitted marks the Working event of a prompt the agent took, and
	// Prompt is its text when the agent tells it.
	Submitted bool
	Prompt    string
	// Delivered marks a prompt that no person wrote: another agent's
	// message, a background job's notice. A scheduled job's prompt carries
	// no mark.
	Delivered bool
	// PromptID names the prompt whose turn the event is of, when the agent
	// tells it: a message that joins a running turn carries that turn's.
	PromptID string
	// Answer is, on a TurnEnd, the turn's last message, and Jobs are the
	// session's scheduled jobs; JobsKnown tells that the agent gave them.
	Answer    string
	Jobs      []Job
	JobsKnown bool
	// PeerTo is, on a Working event of a tool call that sends in the
	// agent's own channel (Peer), the address it sends to.
	PeerTo string
	// Alters names the tool a Working event is about to run when it changes
	// what a handoff hands on: a file, a message sent, an agent started.
	Alters string
	// Subagent is what the event tells about a subagent: the one a
	// SubagentStart or SubagentEnd is about, or on a Working event one that
	// the agent's tool call started, with its prompt. nil for none.
	Subagent *Subagent
	// head is the checkout of Cwd when the hook read it ahead (readAhead).
	head func() (git.Head, error)
	// procs is the process tree when the hook read it ahead.
	procs func() map[int][]proc
}
