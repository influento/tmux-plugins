# s-claude-code-across-clear-messages-crons-subagents-261129-1448 — claude code across /clear: messages, crons, subagents, handoff context

## Why

Auto-handoff in tmux-agent (the auditor's spec,
outside this repo, reviewed with the
user 2026-11-29) clears an idle Claude Code session after a handoff and
delivers the handoff only when something next wakes the new session. Which
sessions it may clear, and whether delivery works at all, depend on what
Claude Code 2.1.332 does across `/clear`. The prototype did not test these.
The feature's check is written from these findings.

Method: real Claude Code on Haiku in scratch panes of a throwaway tmux
server, working folders from `mktemp -d`; `/clear` typed by hand; a
SessionStart hook script that prints `additionalContext` with a code word.
No live agent pane is touched.

## Questions

1. Does a SendMessage from another session reach a session after `/clear`
   (by its name), and does the new session answer it?
2. Does a CronCreate job made before `/clear` still fire after it, and into
   which session? Same for a ScheduleWakeup of a `/loop`.
3. What happens to a background subagent that runs at `/clear`: does it go
   on, and does its report reach the new session?
4. Does SessionStart(`clear`) `additionalContext` reach the first turn of the
   new session when that turn is woken by a peer message, and when it is
   woken by a background task's notification (not by a typed prompt)?

## Findings

