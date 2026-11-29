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

Run on 2026-11-29, Claude Code 2.1.332, Haiku 5.5, five sessions on a
throwaway tmux server (`setup.sh`, `hook.sh` and `reqs.py` in this item's
folder). The sessions ran with `--setting-sources project,local` and the
probe settings only: no user hooks, `crossSessionInbound: accept`, the same
permission mode on each side. `hooks.log` holds every hook event, with the
temp folder as `$T`. Transcripts were read with `reqs.py`, then deleted.

Setup fact: the prototype's `"crossSessionInbound": "refuse"` is not a
value Claude Code knows (it knows `accept` and `hold`). An unknown value
holds every inbound message. That is why the prototype's probes refused
messages.

1. **Messages: yes, they arrive. A reply goes back only if the new session
   loads SendMessage first.** After `/clear`, `probe-b` found `probe-a`
   with ListAgents under the same name and `[ref]` (`cf5524`) and sent to
   it. The message woke the new session (UserPromptSubmit
   `<cross-session-message from-name="probe-b">`, new session id
   `3cf5df4f`). The new session answered in its own pane only. Twice it
   said that it had no SendMessage tool. When the message told it to load
   SendMessage with ToolSearch, it did, and `probe-b` got `PONG`. The
   cause is finding 5.
2. **Crons and `/loop` wakeups: they live on and fire into the new
   session.** A session-only CronCreate job (`* * * * *`) fired at 17:00:22
   in `aea95803`. `/clear` at 17:00:38 made `40cd53a8`, and the job fired
   there at 17:01:22, 17:02:22 and 17:03:22. A `/loop` ScheduleWakeup (60 s)
   made at 17:01:04 in `8ecea5fc` survived the `/clear` at 17:01:11. It
   fired at 17:03:00 in `520adb03`, and that turn scheduled the next one,
   so the loop goes on in the new session. Neither job shows in the status
   file or the process tree.
3. **Subagents: a running subagent goes on, and its report wakes the new
   session.** A background subagent in the middle of a foreground
   100 s `python3 time.sleep` at the `/clear` (17:05:08, `e205c8e9` →
   `5b58116e`) went on. It wrote its log line at 17:06:30 and handed back
   at 17:06:32. The hand-back (`<agent-message>`) woke the new session. The
   same held for a subagent that waited on its own background shell at
   the `/clear`. Claude Code woke it again when the shell ended (a second
   SubagentStart with the same `agent_id`). After the `/clear`, the
   subagent's hooks carry the **new** session id. Its SubagentStart came
   under the old one. Its files are split: the history up to the `/clear`
   stays in `<old session>/subagents/agent-<id>.jsonl`, with a meta file
   that never says `finished`. The rest is in `<new session>/subagents/`,
   whose meta says `finished`. Background Bash jobs also survive, as the
   prototype found: one woke the new session with its `<task-notification>`.
4. **SessionStart(`clear`) `additionalContext` reaches the first turn,
   whatever wakes it.** The code word was in the first API request of the
   new session (`reqs.py`: `KESTREL` in the request's new blobs, as a
   system message "SessionStart hook additional context: …"). This held
   for each kind of wake: a peer message, a background Bash notification,
   a subagent's hand-back, a cron fire, a `/loop` wakeup and a typed
   prompt. Each woken model named the code word in its first reply.
5. **A turn that a typed prompt does not start lacks the session's
   environment block in its first request (not only after `/clear`).**
   The first request of such a turn has no `environment`,
   `deferred_tools_delta`, `agent_listing_delta`, `mcp_instructions_delta`
   or `skill_listing` attachments. So the model does not see the
   environment section, the list of deferred tools (SendMessage,
   CronCreate/CronDelete/CronList, Monitor, TaskStop, ScheduleWakeup…), the
   agent types or the skills. This held for a peer message, a task
   notification, a subagent hand-back, a cron fire and a `/loop` wakeup,
   after `/clear` and in a fresh session that a peer message woke first
   (`probe-e`). The hook's context makes no difference: a plain `/clear`
   (no hook output) and then a peer message gave the same gap. A typed
   prompt after `/clear` had the block, with and without the hook's
   context. The block comes with the session's next request after a tool
   result (the cron turn's second request had it) or with the next typed
   prompt. A woken turn that answers with no tool call never sees it, and
   neither do the woken turns after it.

What this means for auto-handoff (input for the feature's check, not
decisions):

- Delivery by SessionStart `additionalContext` works for every way a
  cleared session wakes (finding 4).
- The first turn of the cleared session will, in most cases, be one that
  no typed prompt starts. It then does not know that SendMessage or any
  other deferred tool exists (finding 5), so it cannot act on "Reports
  to". The delivered context would have to name the tools that it needs
  and say to load them with ToolSearch.
- Session crons and `/loop` wakeups wake the new session (finding 2). The
  spec's skip test (status `shell`, the process tree) does not see them.
  The handoff's "In flight" must name them: the new session cannot list
  them without loading CronList (finding 5).
- A subagent that runs at the handoff reports to the new session, and its
  hooks and files move to the new session id (finding 3). The spec's skip
  while one runs avoids this.

Outside auto-handoff (read from tmux-agent's code, not run): a subagent
that runs at a `/clear` the user types is lost to tmux-agent's records
today. The new session's SessionStart empties `@agent_subagents`, so the
panel's ⑂ count goes while the subagent runs. Its SubagentStop completes
a record under the new session that has no prompt and only the tokens
after the `/clear`. The old session's record never completes. This is a
candidate for `workbench/BACKLOG.md`.
