# w-auto-handoff-does-a-restart-before-the-first-promp-261203-1206 — auto-handoff: does a restart before the first prompt hide the handoff line

## Why

A user who comes back to a pane that auto-handoff moved must see that the
session continues an earlier one, and what the handoff says. On 2026-12-03
workshop %87 (moved 02:08:24, its agent restarted at 02:35:40 for v0.3.57
with `claude --resume NEW`, no prompt since) shows an empty chat: header and
input box only, not scrolled. The transcript holds the line and the model's
context holds the handoff. Whether the restart hid the line is not shown:
no one saw the screen between the move and the restart.
User: "create item to check that yourself and run it" (2026-12-03)

## Entries

### spike: what a resumed session shows of the handoff line

Questions:
1. Right after a move with no prompt, does the screen (scrolled to its
   start) show the "tmux-agent auto-handoff:" line and the handoff?
2. After the agent is ended and started again with `claude --resume NEW`
   (as the release restart and tmux-revive do), before any prompt, does it?
3. If 2 is no: does the first prompt after the resume still give the model
   the handoff (the SessionStart context)?

Findings:
1. Yes. Right after the move, with no prompt, the screen shows Claude
   Code's "UserPromptSubmit operation blocked by hook:", then the
   "tmux-agent auto-handoff: …" line and the whole handoff.
2. No. After `/exit` and `tmux-agent run claude … --resume NEW` in the
   pane's shell, the session (the same id) shows the header and the input
   box only, scrolled to its start: neither the line nor the handoff. A
   resumed Claude Code 2.1.335 does not draw the blocked prompt's
   informational row again, though the transcript keeps it. This is what
   workshop %87 shows.
3. Yes. The new transcript keeps the SessionStart context ("Handoff from
   the previous session"), and the first prompt after the resume got "The
   owner is KIWI, and yes, the previous session's handoff says so." The
   line still does not show after that prompt: only the prompt and its
   answer are drawn.
Run 2026-12-03 14:05-14:08 on a private tmux server, installed tmux-agent
v0.3.58, Claude Code 2.1.335, Haiku, fullscreen TUI, 150x44.
4. Why 2: a resume draws only the rows on the `parentUuid` chain that
   ends at the transcript's last row, so it does show a session's history.
   The `/resume NEW` of the switch writes a synthetic "No response
   requested." assistant row with the same parent as the blocked prompt's
   informational row (the SessionStart context attachment), so the line
   is on a side branch that the chain skips. (The spike first said the
   prepare run writes the row: six moved transcripts show `entrypoint`
   `cli` on it, `sdk-cli` on the prepare run's rows, and its time after the
   logged switch, 03:17:11.041 typed, 03:17:11.112 written.) A move that
   carries a job is not hit: the carry row follows the line. Shown 2026-12-03 without a
   model call: the moved session's first 20 rows, copied to a new
   session, resume with no line; the same rows with the assistant row's
   `parentUuid` set to the informational row's `uuid` resume with the
   line and the whole handoff.

### feature: a resumed moved session shows the handoff line

What changes: after the prepare run, before the switch, tmux-agent writes
the synthetic "No response requested." row itself, after the blocked
prompt's informational row in the new session's transcript (its
`parentUuid` that row's `uuid`), so the switch's `/resume` finds the turn
closed and writes none of its own. Then every resume (a restart for an
upgrade, tmux-revive, Claude Code's own `/resume`) draws the
"tmux-agent auto-handoff:" line and the handoff.

Checks:
1. Command: `tmux-agent/scripts/check-move.sh` gets a step: after a move,
   before any prompt, the agent ends and its session is resumed; it prints
   `ok: a resumed session shows the handoff` (today: `FAILED`). Real Claude
   Code, Haiku.
   pass 2026-12-03 33e74cf
   pass 2026-12-03 7e28d17 (after the review)
2. Command: a Go test on a transcript as Claude Code 2.1.335 writes it:
   after the change, the `parentUuid` chain from the last row passes the
   informational row, and the SessionStart context row stays on it.
   pass 2026-12-03 33e74cf (`TestPrepareKeepsLineOnChain`)
   pass 2026-12-03 7e28d17 (after the review)
3. Person: after a restart of a moved pane, its screen shows the
   "tmux-agent auto-handoff:" line.
   User: "thats what I see" (2026-12-03), with a screenshot of a demo on
   7e28d17: a moved session resumed with `tmux-agent revive claude NEW`
   and the user's settings shows the line and the whole handoff.
User: "yes" (2026-12-03), to the merge.

Failed before:
1. `FAILED: a resumed session shows the handoff` (shown: empty)
2. `chain from the last row = [u-switch u-context u-hook]; want it to pass u-line and u-context`

Decision: a prepared session whose last row is not the blocked prompt's
line (a later Claude Code that closes the turn itself, a job's carry row)
is left as it is; check-move.sh's step shows when that stops working.
Decision: the switch, in check 2's test, is modelled on what six moved
transcripts of 2.1.334 and 2.1.335 show: an open turn gets a synthetic
answer after its last row that is not the system's.

User: "ok go on start item" (2026-12-03), after the proposal of this entry
and its checks.
User: "all good" (2026-12-03), to the changed What changes (tmux-agent
writes the closing row, as the switch writes Claude Code's own) and the two
Decision lines.

## Review

Review 1 (on 324cb48) found no bug. It ran check-move.sh on the real
Claude Code: on both panes the switch wrote no synthetic row of its own,
and the line stays on the chain, with and without a job.

## Notes

Run on a private tmux server with the installed tmux-agent v0.3.58 and
Claude Code's Haiku, modelled on `tmux-agent/scripts/check-move.sh`; the
script stays outside the repository.

Finding 4 without a model: copy a moved session's rows before its first
prompt to a new session id in a project folder of a temp dir (sessionId
and cwd rewritten), then `claude --setting-sources= --strict-mcp-config
--settings '{"tui":"fullscreen"}' --resume ID` in a private tmux and
capture the pane. `claude -p` outside tmux-agent's prepare is blocked on
this machine by the user's hook: do not use it in tests by hand.
Live example: workshop %87 (07c3e57a), moved before the fix, stays blank.
