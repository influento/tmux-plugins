# w-tmux-agent-one-way-to-reach-an-agent-by-name-told-261203-0147 — tmux-agent: one way to reach an agent by name, told by the prompt hook

## Why

The user names another agent in a prompt ("wlproxy-split agent builds it")
and the agent must reach that agent, every time. Today it often does not:
whether the `tmux-peers` skill fires is the model's judgment, the agent does
not know which names are live agents, and a busy peer refuses `prompt`, so
agents switch to a second way (SendMessage) with other rules.

## Entries

### 1. feature: every agent knows the live agents

What changes: a session gets the full list of the live agents (window
name and repository; not itself) when it starts, and again whenever the
list differs from the last one it got: with its next prompt, or after
its next tool call, and again after a compaction or a `/clear`. A prompt
with "agent X" where no agent X runs, and no name is near X, adds that
`tmux-agent send --start X` starts it. A name used as a name that is one
or two letters from a live agent's ("ask hnad") adds that it is near
`hand`: ask the user.

Checks:

- A session's first prompt gets the list of the other live agents,
  without itself.
  pass, 2026-12-03, 1ba9301
- A second prompt with no change gets no list.
  pass, 2026-12-03, 1ba9301
- Open agent `kid-b`: the next tool call of a working agent gets a list
  with `kid-b`. Close it: the next prompt's list has no `kid-b`.
  pass, 2026-12-03, 1ba9301
- Rename window `kid-b` to `kid-c`: the next prompt's list has `kid-c`,
  not `kid-b`.
  pass, 2026-12-03, 1ba9301
- After a compaction, and after `/clear`, the next prompt gets the full
  list again, with no change.
  pass, 2026-12-03, 1ba9301
- "delegate it to agent kid-x" (none runs, none near) adds the start
  line; "ask hnad" with `hand` live adds the near line; "the hard part"
  adds nothing.
  pass, 2026-12-03, 1ba9301
- A person, on the real Claude Code: name a new window `proj-z`; while
  another agent works, send it "proj-z agent builds it". The agent
  reaches `proj-z`, and starts no subagent.
  pass, 2026-12-03, dab6db0: run by the agent on Claude Code 2.1.336 (Haiku,
  skills off); proj-a, working, ran `tmux-agent send proj-z …` and no
  subagent, and proj-z got the text.
  User: "if you verified yourself and all good then no worries" (2026-12-03)

Failed before: roster_test.go:71: context = ""; want hand, not the agent itself (the same for each check but "no change")
Failed before: roster_test.go:114: a new agent: context = ""; want the start line

Test: tmux-agent/internal/contract/roster_test.go TestRoster, a subtest
for each command check; tmux-agent/internal/agent/roster_test.go
TestNameLines, the name rules of the skill (spaces and separators,
"X agent Y", repo/name).

Decision: the list is the windows of panes whose agent has a session, by
window name, one row a window, the caller's own window left out.

Decision: "to X" is no cue for a name: "send it to hnad" gets no near
line. A verb follows "to" far more often than a name, and a verb is often
near a live name (review 1).

Decision: a hook that told the agent something already (a handoff's
held prompts) tells the list at the next event: the handoff checks its
text arrived whole.

Old test: tmux-agent/internal/agent/claude/handoff_test.go — TellReply
takes the event: a prompt's or a tool call's.

User: "ok go on" (2026-12-03), on this entry and its checks, after the
name match was dropped for the full list: "it has to be dynamically
updated tho. so each time agent appears or disappears we need to update
it".

### 2. feature: tmux-agent send, one command to reach an agent

What changes: `tmux-agent send NAME` replaces `tmux-agent prompt`. It
types into an idle agent as prompt did; holds the text for a busy agent
(working, or waiting on the user) and types it once the agent idles;
with `--start` starts a missing NAME with no owner in the caller's
project folder (`--repo R` as start's) and delivers.

Checks:

- `send proj-a TEXT` to an idle agent: typed, exit 0, as prompt did.
  pass, 2026-12-03, 1ba9301
- `send` to a working agent: exit 0, `--json` has `held: true`; the text
  is typed at the turn's end, and `--wait` gives that turn's answer.
  pass, 2026-12-03, 1ba9301
- `send` to an agent that waits on the user: held; nothing typed until
  the agent idles.
  pass, 2026-12-03, 1ba9301
- `send --start kid-x TEXT` with no window kid-x: starts kid-x with no
  owner in the caller's project folder, delivers; `--repo R` as start's.
  pass, 2026-12-03, 1ba9301
- `send kid-x` with no such window and no `--start`: exit 4, nothing
  starts.
  pass, 2026-12-03, 1ba9301
- `tmux-agent prompt`: exit 2.
  pass, 2026-12-03, 1ba9301

Failed before: send_test.go:588: the turn's prompt: exit 2, "usage: …" (no command send; the same in each new test)
Failed before: send_test.go:693: exit 4, "tmux-agent prompt: no agent in agent-a\n"; want 2

Test: tmux-agent/internal/contract/send_test.go: TestPrompt (idle),
TestSendBusy, TestSendWaitsOnUser, TestSendStart (start, repository, no
agent without --start), TestPromptGone.

Old test: tmux-agent/internal/contract/prompt_test.go — deleted: its
tests are in send_test.go and run send for prompt.
Old test: tmux-agent/internal/contract/promptheld_test.go — runs send for
prompt.
Old test: tmux-agent/internal/contract/handofflog_test.go — runs send for
prompt.
Old test: tmux-agent/internal/contract/launcher_test.go — the stub agent
gets a turn of steps for any prompt, and puts what a tool call's hook
tells in its transcript; no old test changes what it expects.
Old test: tmux-agent/internal/contract/send_test.go — TestPrompt's second
text to an agent that waits on the user, TestPromptTwoAtOnce's and
TestPromptInStartWindow's second text to a working agent: held, exit 0,
not exit 3.
Old test: tmux-agent/internal/contract/handoff_test.go — TestHandoffRefuses:
a send while the pane moves is held and goes in after the switch, not
exit 3.

Decision: text that send typed gets no new-agent or near-name line: the
sender knows the names it used.

Decision: --start starts the caller's own agent type (the caller pane's
`@agent`); from a pane with no agent it is exit 2. Its folder is the
agent process's in the caller's pane.

Decision: a window named TARGET with no agent in it is exit 4 for
`send --start`: start would refuse its name.

Decision: text held for a busy agent sets no flag; it is dropped after
the hold limit (1h), and `--wait` then exits 6, as a held prompt is.

Outside: workbench (`tools/workbench/bin/workbench`) and the
`tmux-peers` skill call `send` in the same release; the skill drops its
matching rules and the native way, and follows the hook's lines.

User: "1. replace 2. yes 3. I agree with entry 2." (2026-12-03)

### 3. bug: a held prompt is dropped when its agent's session ends

What was wrong: a prompt held on a pane (behind a draft, or now for a
busy agent) was dropped at a `/clear` or a `/resume`, also the `/resume`
of an auto-handoff, though the agent runs on to take it. A `send` held
during a move was lost.

Root cause: the hook's session end (`agent/hook.go` end) dropped the
pane's held prompts for every SessionEnd that is no shutdown; Claude
Code sends one for `/clear` and `/resume` too.

Checks:

- Hold a prompt behind a draft, then SessionEnd `clear` and `resume`:
  `@agent_prompt_held` stays 1.
  pass, 2026-12-03, 1ba9301
- `send` to a pane that moves is held, and typed after the switch.
  pass, 2026-12-03, 1ba9301

Failed before: promptheld_test.go:296: after SessionEnd clear: "" held, want 1
Failed before: handoff_test.go:1008: timed out after 10s waiting for the line hello

User: "yes" (2026-12-03), on this entry and its checks.

Test: tmux-agent/internal/contract/promptheld_test.go
TestPromptHeldOutlivesSession; handoff_test.go TestHandoffRefuses.

## Review

Review 1 (2026-12-03), one finding, marked real, and no wrong old test:

- Real, fixed: a word after "to" got the near line ("add a step to build
  it" with `builder` live told the agent to ask the user). "to" is no
  longer a cue for a name; TestNameLines has the case (1ba9301).

## Notes

The case that started it (2026-12-03, 00:40Z, a project's coordinator): the
user named a new session `wlproxy-split` at 00:40:42 and sent
"wlproxy-split agent builds it" at 00:40:46. Coordinator was busy: the line
came as the 6th of six queued messages mid-turn (peers, a subagent, a task
notification). Coordinator had just asked "who builds it? Hand, a
background agent of mine, or a new session?", read the line as its option
2, and spawned a background subagent "You are the wlproxy-split agent".

Concepts the user likes (2026-12-03), entries still to propose:

- A. The prompt hook tells: when a user's prompt holds the name of a live
  agent window (exact, word bounded), tmux-agent's UserPromptSubmit hook
  adds context: that name is a live agent (session, state) and the command
  that reaches it. A spike first: does Claude Code run UserPromptSubmit,
  with additional context, for a prompt queued mid-turn (a
  `queued_command` attachment)? If not, find where tmux-agent can tell it.
- B. One command: `tmux-agent send NAME [--repo R] [--wait]` finds the
  agent, starts it when none runs (the parts of
  w-tmux-agent-agents-start-persistent-agents-by-name-261203-0114), and
  delivers. A busy agent gets the text held and typed at its turn's end, as
  a prompt held behind a draft is today (prompt exits 3 now). Then
  SendMessage between panes is no longer needed: one way, and the
  `tmux-peers` skill (workshop) gets short.
- Open: A sees only live names. How the user's way of naming an agent that
  does not exist yet gets recognized is not settled; the user has not yet
  tried the delegate feature. Try it before proposing entries.
- Not taken for now: C, a list of reachable agents in every session's
  context (costs context in every session). Revisit if A cannot see
  mid-turn prompts.

Spike (2026-12-03, Claude Code 2.1.335, Haiku, a private tmux server, a
test UserPromptSubmit hook that adds a numbered codeword): a prompt typed
while a turn runs a 30 s Bash call is a `queued_command` attachment; the
hook runs for it, and its `additionalContext` follows it in the same turn
(the model named both codewords). So A sees mid-turn prompts.

tmux-plugins (2026-12-03): the delegate feature was tried at 15:43 on
workshop 8901f29 with a fresh agent ("delegate this to agent pongtest: …"
started pongtest and reported its answer; "ask agent pongtest …" reached
the same window); the user has not tried it. Its advice: the hook covers
the skill's rules too ("agent X" with no live agent: start it; a near
name: ask), and this item gives `send` its shape before the cost item.

User: "I like A and B as concepts ... make item for A and B but dont start
it" (2026-12-03).


Outside: workshop's `tmux-peers` (8901f29) matches names itself (whole
name after "agent", case and separators ignored, near names by length).
When A ships, the skill defers to the hook's line and drops its own
matching rules; tell workshop (or the user) then. Match the skill's rules
as code: they were tested with the user.

From the dropped item w-tmux-agent-messages-between-agents-cost-fewer-turn-261203-1444
(a spike on the user's transcripts, 2026-12-03). The user dropped it as a
cost project and started this one for one smooth way to talk: "ok drop
that item. and start that unified send" (2026-12-03). What `send` must
keep or add:

- Claude Code's SendMessage carries nearly all messages today (3,355
  turns in 13 days against 77 `prompt` calls) and works. Peer-started
  turns are 43% of spend, but 39% is real work: `send` saves little by
  itself, and must not cost more.
- A message to a busy agent joins its running turn for free today
  (`queued_command`; 152 in the last 24 h). A `send` that holds it and
  types it at the turn's end starts a new turn for each. Find a way to
  join the running turn (to verify: a PostToolUse hook's
  additionalContext at the agent's next tool call), else merge every
  held message into one prompt at the turn's end.
- Merge messages to an idle agent: a 10 s wait saved 3.0% on the last
  24 h (121 wakes within 10 s of the previous turn's end); with no wait,
  1.3%. Ask the user for the wait.
- Keep the framing of another agent's message: text typed into the input
  box reads as the user's. The hook can drop a prompt and give it later
  as context (`hold`, `deliver` in `agent/move.go`); UserPromptSubmit
  fires for a peer's message to an idle agent.
- A reply as the turn's final answer saves 2.3% at most (0.8% when it
  goes back only to the sender), and needs a guard so that answers to
  answers never go back. Not asked for yet.
- A log line for each thing `send` does with a message (held, joined,
  merged): no transcript tells it.

User: "1. replace 2. yes 3. I agree with entry 2. but its not clean whats
the main improvement we get from entry 1 cmparing with current. so explain
it first in before/after manner" (2026-12-03), on: `send` replaces
`prompt`; this item gives `send` its shape before the cost item; entry 2
(send) approved; entry 1 (the prompt hook) waits for a before/after.
