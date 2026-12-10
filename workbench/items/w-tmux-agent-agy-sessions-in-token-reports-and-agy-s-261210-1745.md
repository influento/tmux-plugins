# w-tmux-agent-agy-sessions-in-token-reports-and-agy-s-261210-1745 — tmux-agent: agy sessions in token reports, and agy's item-summary flag

## Why

Token reports must count agy sessions the way they count Claude sessions,
by folder and by title, so the spend of agy and Claude agents can be
compared per project. An agy agent that runs `workbench summary` must flag
its pane "needs you", as a Claude agent does. Found in the token analysis
of the agents of proj-a (agent-a, agent-b, agent-c, agent-d).

User: "approve with tmux-plugins-agy and if all good start it" (2026-12-10).
tmux-plugins-agy found the Why and entries sound, and added the
`<ADDITIONAL_METADATA>` check of the first entry and the subagents entry.

## Entries

### bug: agy sessions show title `?` in token reports

What was wrong: `tmux-agent tokens` shows `?` as the title of every agy
session.
Root cause: agy wraps every prompt in `<USER_REQUEST>…</USER_REQUEST>`,
often followed by `<ADDITIONAL_METADATA>…</ADDITIONAL_METADATA>`, and
`agy/title.go` skips any prompt that starts with `<`.
Checks:
- Given a transcript whose first USER_EXPLICIT prompt is
  `<USER_REQUEST>\nfix the gate\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nThe current local time is: 2026-12-10T02:01:23+02:00.\n</ADDITIONAL_METADATA>`,
  the title is `fix the gate`.
- A wrapped slash command (`/compact` inside `<USER_REQUEST>`) gives no
  title.

### bug: `tokens --path` leaves out every agy session

What was wrong: `tmux-agent tokens --path FOLDER` lists no agy session.
Root cause: agy's transcript has no folder, so the tally's `Cwd` is empty,
and `tally/attribute.go` filters only on it. The session record holds the
folder.
Checks:
- On the user's data, `tmux-agent tokens --by session --since 2d --path
  ~/dev/projects/proj-a` lists sess-1 (agent-a), sess-2 (agent-b)
  and sess-3 (agent-c) next to sess-4 (agent-d), each with a title, the
  tallies written before the fix included.

### bug: "item summary waits for you" never fires for agy

What was wrong: an agy turn that ran `workbench summary` flags the pane
done, not needs-you.
Root cause: `agy/command.go` decodes tool args as `map[string]string`;
`transcript_full.jsonl`, the transcript agy's hooks name, writes
`WaitMsBeforeAsync` as a number and `IsDaemon` as a bool, so the line
fails to decode and is skipped.
Checks:
- An agy turn that ends after `run_command` `workbench summary <id> "x"`
  with those typed args, in `transcript_full.jsonl`, flags the pane
  needs-you with `item summary waits for you`.
- Any other agy transcript reader with the same fault gets its own bug
  entry in this item.
- The BACKLOG entry of this bug is deleted.

### bug: agy subagent readers drop steps of `transcript_full.jsonl`

What was wrong: subagent records and their tokens miss every step whose
tool args are typed.
Root cause: `agy/subagents.go:112` (`subagentIndex`) and `:367`
(`readSubagentTranscript`) decode tool args as `map[string]string`, so a
PLANNER_RESPONSE with a number or bool arg fails to decode: an
`invoke_subagent` beside such a call is not found, and a child's step
loses its tokens, model and `send_message` result.
Checks:
- A parent `transcript_full.jsonl` whose PLANNER_RESPONSE has
  `invoke_subagent` beside a `read_file` with `"StartLine": 1` gives that
  subagent.
- A child `transcript_full.jsonl` whose steps have typed args gives the
  tokens, model and `send_message` result of every step.

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

## Notes
