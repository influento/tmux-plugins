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
User: a tmux-agent run whose folders differ from its tmux server's follows the server: "Follow the server (Recommended)" (2026-12-17)

## Entries

### bug: a run from another runtime folder strands every held prompt

What was wrong: a prompt that `send` held for an agent was never typed
in, and later prompts went in before it. Seen on workshop-claude (%188)
at 2026-12-17 00:00, 01:06 and 01:18: each sat through every turn end
until the run ended, while `@agent_prompt_held` was unset and the hold
file still held the prompt. The likely cause in the backlog was wrong:
a done compaction record (`@agent_keep`) holds nothing, as `underWay`
leaves out `done` and always has.

Root cause: tmux-agent finds its runtime folder (the watcher's lock and
socket, the hold files, the lock) from the caller's `XDG_RUNTIME_DIR`,
while the pane options it pairs them with live in the tmux server.
On 2026-12-16 20:59 an agent's demo script exported its own
`XDG_RUNTIME_DIR` and ran `bin/tmux-agent tmux-init` without `-L`, on
the user's server. Its `WatchAll` pinged each agent pane's watcher at
the demo's socket path, found none, and started a second watcher for
every agent pane (`bin/tmux-agent watch claude %188`). The lock is in
the demo folder, so nothing stopped it. That watcher's `heldStep` read
the demo's hold file, found no prompt, and `writeHeld` unset the pane's
count. The pane's own watcher then never reads its file (count 0), and
`send` types new prompts at once (count 0).

Checks:

1. A prompt held behind a draft is typed in once the draft is cleared,
   also after `tmux-agent tmux-init` ran on the server with another
   `XDG_RUNTIME_DIR`: `go test ./tmux-agent/internal/contract -run
   'TestPromptHeldForeignRuntime$'` prints `ok`.
   Test: TestPromptHeldForeignRuntime

Failed before:
- TestPromptHeldForeignRuntime: `promptheld_test.go:296: timed out after 12s waiting for the held prompt`

Decision: a run outside tmux (no `$TMUX`), or one whose server does not
answer `show-environment`, keeps its own folders: no server is known to
follow.
Decision: nothing new tells the sender or the user that a held prompt
waits past its turn ends (the backlog asked for it). With one watcher per
pane the count and the file agree again; a held prompt is still dropped
and logged after `@agent_prompt_hold`.

## Review

Review 1 (2026-12-17, a29a501): no bug found. Both old test changes were judged right.

## Notes

Old test changed: `TestHookTmuxCallsClaude` and `TestHookTmuxCallsAgy`
(`atMost` in `contract/calls_test.go`) leave out a leading
`show-environment -g`. Each run in tmux now reads its server's folders
first, before the lock: the one call per run the user agreed to. The
budgets of the calls under the lock stay as they were.

User: "Merge and ship?": yes (2026-12-17)
