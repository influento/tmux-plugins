# w-auto-handoff-a-peer-s-message-to-a-moving-pane-fin-261202-1911 — auto-handoff: a peer's message to a moving pane finds two agents under its name

## Why

During a move, another agent's SendMessage to the pane's name can find two
agents under that name, and Claude Code then sends nothing: the message is
lost unless the sender's model picks one. Seen once in 6 runs of
`tmux-agent/scripts/check-move.sh` on 2026-12-02 (Claude Code 2.1.334), in
the item w-auto-handoff-a-moved-session-shows-its-handoff-to-261202-1740.

User: "create item for that to review" (2026-12-02).

## Entries

### spike: which process is the second agent under the pane's name

Questions:
1. Which process was the second `mv…-a` (ref `621d9a`, "no activity
   shown"): the run that prepares the new session (`claude -p --name
   <the pane's name>`, `Prepare` in `agent/claude/handoff.go`), or another?
2. Does a `claude -p` run with `--name` count as a SendMessage target, and
   for how long (while it runs, or its session file after it)?
3. If it is the preparing run: can it name the new session without
   registering under the name, and does the in-place switch then keep the
   name?

Findings:

## Review

## Notes

- What run 6 showed, session b's tool result: "Not sent — 2 agents are named
  'mv1640894-a' ('mv1640894-a' on this machine, 'mv1640894-a' on this
  machine); asked Claude to pick one", with `mv1640894-a [bfc0c3], active 3
  seconds ago` and `mv1640894-a [621d9a], no activity shown`. Session a was
  at the handoff turn's end, its Stop hooks held by check-move's gate.
- Reading the 2.1.334 binary did not settle question 2: the agent listing
  keeps only kinds `interactive` and `bg`; SendMessage's own resolution was
  not followed to the end.
- The user's headless-guard hook bans running `claude -p` by hand. Ask the
  user whether a diagnostic in check-move.sh, which only watches tmux-agent's
  own preparing run, is fine before using it: on a failed wait, list the
  files in `~/.claude/sessions/` that carry the pane's name, with each
  process's command line.
