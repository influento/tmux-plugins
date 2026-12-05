# w-send-as-the-one-channel-between-agents-261205-1252 — send as the one channel between agents

## Why

Agents reach each other through one channel, `tmux-agent send`, not
Claude Code's own `SendMessage`. Through send a message finds its pane
also during a move, has a receipt, gives its answer in the same call, and
shows in flags, the panel and analytics; the agent that gets it knows it
came from another agent, not from the user. Today agents use SendMessage
about 60 times as often as send (about 11,800 calls against about 200 in
the user's transcripts).

User (2026-12-05, through the session of
w-move-bugs-on-claude-code-2-1-337-the-print-run-s-n-261205-0300): agents
using their built-in channel directly is "a bad thing"; send as the
default is fine; keep the native tool under tmux-agent if there is a clean
way (there is none: no CLI, the inbox socket's format is not documented,
channels are a research preview); before comparing the two on real cases,
set quotas for the measurements.

User (2026-12-05): approved entries 1 to 3 "with corrections": the line is
only `this prompt came from agent <sender>`; outside work goes to the
workshop agent.

## Entries

### feature: the agent knows a prompt send typed is an agent's

What changes: the hook of a prompt that `send` typed (the prompt its claim
names) adds a context line: `this prompt came from agent <sender's window>`.
The sender's text cannot fake or remove it: a prompt the user types gets no
such line, whatever its text.

Checks:

- `make test-run PKGS=./tmux-agent/internal/contract`: a new test passes
  in which `send` from window `proj-a` to the stub agent in `proj-b` makes
  the agent's prompt hook give a context with `this prompt came from agent
  proj-a`. (TestSendTellsSender/send)
  pass 2026-12-05, c7aaf69
- The same run: a new test passes in which a prompt typed into `proj-b` as
  the user types it, whose text is that line, gets no such context.
  (TestSendTellsSender/the_user_types_the_line)
  pass 2026-12-05, c7aaf69

Failed before: `channel_test.go:73: context = ""; want "this prompt came from agent proj-a"`;
the second check passed before the change: nothing printed the line then.
User (2026-12-05): "lets keep if they needed. if they dont make sense
anymore then remove": kept; it guards that a typed line never passes as an
agent's.

### feature: SendMessage to a live agent is refused, with send named

What changes: the PreToolUse hook denies a `SendMessage` whose address is
the native address (`Peer`) of an agent pane tmux-agent knows, with the
reason `use tmux-agent send <window>`. A SendMessage to anything else (a
subagent, a teammate, a name no pane has) goes through. `permissions.deny`
is not used: it would also end messages to subagents and teammates.

Checks:

- `make test-run PKGS=./tmux-agent/internal/contract`: a new test passes
  in which the hook's answer to a PreToolUse of `SendMessage` to `proj-b`'s
  native name denies the call with `use tmux-agent send proj-b`.
  (TestSendMessageRefused)
  pass 2026-12-05, c7aaf69
- The same run: a new test passes in which a `SendMessage` to a name no
  pane has gets no answer from the hook (the call goes through).
  (TestSendMessageRefused/a_name_no_pane_has)
  pass 2026-12-05, c7aaf69

Failed before: `channel_test.go:121: reply = {Event: Context: Decision: DecisionReason:}; want deny with use tmux-agent send proj-b`;
the second check passed before the change: the hook denied nothing then.
User (2026-12-05): kept on the same answer; it guards that a message to
anything but a live agent's pane goes through.

Decision: a session's addresses are its name and `uds:` with its process's
socket (Claude Code's `messagingSocketPath`): about 900 of the user's
SendMessage calls used a socket. A `NAME [ref]` address counts as `NAME`.
A subagent's message to an agent in a pane is refused as the agent's is.
A message to the caller's own pane, and one from a nested `claude -p` run,
go through.

Old test: tmux-agent/internal/agent/claude/status_test.go — TestPeerAddress
expected one address, the name; TestPeerAddresses expects the name and the
socket, which the refusal matches.

### feature: every agent knows its tmux-agent tools at its session's start

What changes: at a session's start (a new session, a resume, a `/clear`, a
compaction) the hook gives the agent, as context, the usage of the
tmux-agent commands an agent runs (send, read, list, start, close, adopt,
task), taken from `tmux-agent --help`'s own lines, so the text lives in one
place. Commands for the user, tmux and hooks (pick, sidebar, tokens, hook,
tmux-init) are left out.

Checks:

- `make test-run PKGS=./tmux-agent/internal/contract`: a new test passes
  in which the stub agent's SessionStart hook gives a context that holds
  the `--help` usage line of each of send, read, list, start, close, adopt
  and task, and none of pick, sidebar, tokens, hook or tmux-init.
  (TestSessionStartTools)
  pass 2026-12-05, c7aaf69
- The same run: a new test passes in which a compaction's SessionStart
  gives the same context. (TestSessionStartTools/a_compaction)
  pass 2026-12-05, c7aaf69
- `make test-run PKGS=./tmux-agent/internal/cli`: a new test passes in
  which every subcommand `tmux-agent --help` lists is either in the
  agents' set or in the set left out, so a new or renamed command fails the
  test until it is put in one. (TestAgentCommandsCover)
  pass 2026-12-05, c7aaf69

Failed before: `channel_test.go:162: the start's reply names ""`;
`tools_test.go:33:35: undefined: agentCommands`.

Old test: tmux-agent/internal/contract/hook_test.go — TestHookGonePane
expected no output from any hook; the start hook now prints the commands,
so only the hook after the pane closed must print nothing.
Old test: tmux-agent/internal/conformance/hooks_test.go — TestHookPrintsNothing
expected no output from SessionStart, as dotfiles' bash script prints
none; the start is now sent unchecked, every other event still checked.
User (2026-12-05): "fine".

User (2026-12-05): approved; what agents know of their commands must
survive a compaction, and must change whenever tmux-agent's commands do.

### feature: the agent list gives no SendMessage address

What changes: `tmux-agent list --json` no longer gives an agent's native
address (`native`: `via`, `to`); agents reach each other only by `send`.

Checks:

- `make test-run PKGS=./tmux-agent/internal/contract`: a new test passes
  in which `list --json`, with the stub agent's session file naming it
  `proj-b`, gives `proj-b`'s row with no `native` key. (TestListNoNative)
  pass 2026-12-05, c7aaf69

Failed before: `channel_test.go:207: proj-b's row has native: {`

Old test: tmux-agent/internal/contract/peer_test.go — TestListNative
expected each row's `native` address; deleted, as the key is gone.

User (2026-12-05): "go on".

### spike: what SendMessage exchanges cost, from the transcripts

Questions (no tokens spent: transcripts only):

1. Of the SendMessage calls, how many had a reply, and how many model
   calls did an exchange take (median, p90, p99, worst)?
2. How often did a reply wake a sender whose cache had gone cold, and what
   did that cost at the adapter's prices?
3. What would the same exchanges have cost through `send --wait`?

A live comparison of the two spends tokens: it waits for the user's quota.

Findings (main transcripts of 2026-11-04 to 2026-12-05; a reply is the
receiver's first SendMessage back to the sender before the sender writes
to it again; prices are the adapter's list prices):

1. 5,671 SendMessage calls by main agents (the other ~6,200 are subagents'
   and teammates'); 3,932 reached a session whose transcript is here, and
   2,248 of those got a reply. An exchange took 9 model calls at the
   median, p90 23, p99 59, worst 137 (the receiver's own: 3, 11, 44, 124).
   Its calls cost $2,284 of the $4,326 that all main calls cost. Send to
   reply took 1.4 min at the median, p90 29 min, p99 8.1 h, worst 57 h.
2. 37 of 2,248 replies woke a sender whose cache had gone cold: $73.42 of
   cache writes beyond a read, worst $5.36. A `send --wait` that waits as
   long finds the same cold cache: this cost stays.
3. Through `send --wait` the calls that only end a turn go (the sender's
   after its send, the receiver's after its reply): 3,309 calls, $218.85,
   per exchange median $0.10, p90 $0.16, p99 $0.24, worst $0.30; and 89
   ToolSearch calls with which receivers loaded SendMessage. A wait of
   hours (p99) holds the sender's turn that long, so for those a plain
   `send` and a later `read` fit better than `--wait`.

Outside: workshop's `tmux-peers` skill picks send for every message, stops
naming `tmux-agent prompt` (send replaced it), and leaves the commands'
usage to the session-start context; the workshop agent does it, once a
release has send.

## Review

Review 1 (at 2108426) showed no bug; its 5 old-test judgements agree.
- Claim (unverified there): a subagent's SendMessage to another pane's
  agent is refused, unlike the Decision then said. Not a bug: the entry
  refuses every SendMessage to a live agent's pane; the Decision was
  wrong and now says so, and TestSendMessageRefused/a_subagent's shows it.
- Could not run there: the from-line and the refusal (its PreToolUse guard
  blocks a process named claude in a pane); the contract tests run both.

## Notes

User (2026-12-05): merge "if we done".
