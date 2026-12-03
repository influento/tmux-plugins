# w-tmux-agent-one-way-to-reach-an-agent-by-name-told-261203-0147 — tmux-agent: one way to reach an agent by name, told by the prompt hook

## Why

The user names another agent in a prompt ("wlproxy-split agent builds it")
and the agent must reach that agent, every time. Today it often does not:
whether the `tmux-peers` skill fires is the model's judgment, the agent does
not know which names are live agents, and a busy peer refuses `prompt`, so
agents switch to a second way (SendMessage) with other rules.

## Entries

<proposed by the item's session; see Notes>

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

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

User: "I like A and B as concepts ... make item for A and B but dont start
it" (2026-12-03).


Outside: workshop's `tmux-peers` (8901f29) matches names itself (whole
name after "agent", case and separators ignored, near names by length).
When A ships, the skill defers to the hook's line and drops its own
matching rules; tell workshop (or the user) then. Match the skill's rules
as code: they were tested with the user.

Related: the cost audit's proposals for messages between agents are in
w-tmux-agent-messages-between-agents-cost-fewer-turn-261203-1444.
