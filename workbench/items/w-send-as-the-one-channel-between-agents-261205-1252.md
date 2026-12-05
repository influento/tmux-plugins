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
  proj-a`.
- The same run: a new test passes in which a prompt typed into `proj-b` as
  the user types it, whose text is that line, gets no such context.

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
- The same run: a new test passes in which a `SendMessage` to a name no
  pane has gets no answer from the hook (the call goes through).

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
- The same run: a new test passes in which a compaction's SessionStart
  gives the same context.
- `make test-run PKGS=./tmux-agent/internal/cli`: a new test passes in
  which every subcommand `tmux-agent --help` lists is either in the
  agents' set or in the set left out, so a new or renamed command fails the
  test until it is put in one.

User (2026-12-05): approved; what agents know of their commands must
survive a compaction, and must change whenever tmux-agent's commands do.

### feature: the agent list gives no SendMessage address

What changes: `tmux-agent list --json` no longer gives an agent's native
address (`native`: `via`, `to`); agents reach each other only by `send`.

Checks:

- `make test-run PKGS=./tmux-agent/internal/contract`: a new test passes
  in which `list --json`, with the stub agent's session file naming it
  `proj-b`, gives `proj-b`'s row with no `native` key.

User (2026-12-05): "go on".

### spike: what SendMessage exchanges cost, from the transcripts

Questions (no tokens spent: transcripts only):

1. Of the SendMessage calls, how many had a reply, and how many model
   calls did an exchange take (median, p90, p99, worst)?
2. How often did a reply wake a sender whose cache had gone cold, and what
   did that cost at the adapter's prices?
3. What would the same exchanges have cost through `send --wait`?

A live comparison of the two spends tokens: it waits for the user's quota.

Findings:

Outside: workshop's `tmux-peers` skill picks send for every message, stops
naming `tmux-agent prompt` (send replaced it), and leaves the commands'
usage to the session-start context; the workshop agent does it, once a
release has send.

## Review

## Notes
