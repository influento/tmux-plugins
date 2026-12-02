# w-auto-handoff-the-move-starts-a-new-interactive-ses-261202-1933 — auto-handoff: the move starts a new interactive session with the handoff as its first prompt

Dropped: the user builds it in w-auto-handoff-a-moved-session-shows-its-handoff-to-261202-1740

## Why

A user who comes back to a pane that auto-handoff moved must see what goes
on there. Today the move prepares the new session with a `claude -p` run and
switches the running agent with an in-place `/resume`, which draws only what
fits the pane: a long handoff loses its header and its start, also in tmux's
history. The user wants the move to work as a person does it by hand: the
handoff, then a new interactive session as the replacement, started before
the old one ends, with the handoff as its real first prompt.

User: "Id prefer even to have interactive sessions instead with real
handoff-clear-paste handoff logic"; "but we still can create new itneractive
session as a replacement before ending old one. the only thing to make sure
is that other agents will be able to refer to that new session referring to
old one. but if there will be issues its something to figure out as part of
tmux-agents communication feature" (2026-12-02).

## Entries

<to propose: start with a spike on the real Claude Code (questions below),
then the entries that replace the prepare and switch steps>

## Review

## Notes

What the item w-auto-handoff-a-moved-session-shows-its-handoff-to-261202-1740
found (Claude Code 2.1.334), which this item builds on:

- The in-place `/resume NEW` draws only the pane's height of the new session;
  ctrl+o and ctrl+l do not bring the rest. A freshly started `claude
  --resume NEW` draws all of it into tmux's history.
- A restart of the agent process (SIGTERM, then `claude --resume NEW` with
  the run's arguments) showed the whole handoff, but lost all the user set in
  the running agent: Shift+Tab's mode (manual became auto), `/effort`, and by
  the same cause `/model`, the approvals for the session and `/add-dir`
  folders. A new interactive session meets the same question: what it must
  take over from the old one.
- `/exit` opens a dialog while the session has jobs ("Background work is
  running …"); SIGTERM ends Claude Code without one, in about 0.6 s, with
  SessionEnd `other`.
- Reading a run's arguments to start it again needs Claude Code's whole flag
  table, to drop a first prompt (`claude --agent wb-worker Work the item …`).
- A first prompt that tmux-agent pastes (`paste-buffer -p`) may show folded
  as "[Pasted text #1 +N lines]": not checked yet how it shows once sent.
- A pasted first prompt starts a model turn at once; today's prepared session
  asks no model until the user or a held message comes.
- A SendMessage to a name whose process is gone fails to its sender; once a
  process runs under the name again, sends arrive, with the note "messaging
  a new session for the first time under a previously used name". Two live
  agents under one name make Claude Code send nothing (item
  w-auto-handoff-a-peer-s-message-to-a-moving-pane-fin-261202-1911).
- The session's jobs come back when a session with Claude Code's carry row
  is resumed; they also live on across `/clear` (spike
  s-claude-code-across-clear-messages-crons-subagents-261129-1448).

Questions for the spike:
1. How does a long first prompt show in the chat once sent, pasted or typed?
2. Where does the new session run: in the same pane (the old agent ends
   first) or in a new pane or window that takes the old one's place?
3. What of the old agent's state must the new one take over, and how: mode,
   model, effort, approvals, added folders, jobs, name, owner, task?
