# w-a-held-prompt-is-never-typed-in-261217-2036 — a held prompt is never typed in

## Why

From the backlog:

A held prompt never typed in (bug): on 2026-12-17 00:00 a `send` (v0.8.5)
to a working Claude Code agent held the text (`send.held` in the event
log, `prompts-<server>-<pane>.json` in the runtime folder), and three turn
ends later it was still held, with no `@agent_prompt_held` on the pane,
no line in the log, and the agent idle. Its launcher, and so its watcher,
ran an older tmux-agent (started 2026-12-16 15:02); a dev build's `watch`
for the same pane ran beside it, and a
background shell of the agent's ran. Not shown which of these kept the
prompt. Nothing tells the sender or the user that a held prompt waits
past the turns it should have gone in at.
Seen again on 2026-12-17 00:09 on the same pane, idle: `@agent_keep` still
held a compaction's record from 2026-12-16 20:29 (`step` `done`, its `deadline`
20:34 long past, its `pid` the live agent), and while `@agent_keep` is set
`send` holds and the watcher types no held prompt. Likely cause: a done
compaction's record that is never cleared, and nothing that ends a record
past its deadline while its agent lives.

Solve it with the bugfix skill, or, if it cannot be shown or is not worth fixing, remove it (and its test, for a flaky test whose cause is not found) and say why.

User: we need to go through bugs one by one and either solve them or remove. go through bugfix protocol. (2026-12-17)

## Entries

<one '### <bug|feature|spike>: <title>' for each thing that the work does, with the lines of its kind>

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

## Notes
