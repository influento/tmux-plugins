# w-tmux-agent-a-hook-for-a-pane-that-is-gone-notes-th-261204-0107 — tmux-agent: a hook for a pane that is gone notes the session's end

## Why

When a pane closes before its agent's last hook arrives, the session's
record still gets its end (exited, killed, unknown), so analytics and
resume see a finished session, and the hook logs no error.

User: "Approve" (2026-12-04), to the Why, the entry and its checks.

## Entries

### bug: a hook for a pane that is gone notes no end

What was wrong: a SessionEnd hook for a closed pane wrote no session
record and logged `no such pane`; a Stop hook for one logged the same.

Root cause: tmux 3.8 answers `display-message -p -t <pane>` for a missing
pane with empty fields and exit 0, so `liveOf` read an empty pane, and
`Apply` never took its branch for a gone pane; the first write to the pane
then failed. The read now asks for `#{pane_id}` too: an empty one is
`errPaneGone`, which `isGone` knows. `Status` keeps saying nothing for a
pane that is gone (it took the empty read as no news).

Failed before:
- TestHookGonePane/end: `the record's end = "", want exited`
- TestHookGonePane/stop: `the log got: ... set-option -p -t %1 @agent claude ... no such pane: %1`

Checks (each `go test ./tmux-agent/internal/contract -run '<name>' -v` prints
`--- PASS: <name>`):
- `TestHookGonePane/end`: a SessionEnd hook for a closed pane exits 0, and
  the session's record has end `exited`.
  pass, 2026-12-04, 9586490; pass, 2026-12-04, e8c6ce9
- `TestHookGonePane/stop`: a Stop hook for a closed pane exits 0, and the
  tmux-agent log has no line for it.
  pass, 2026-12-04, 9586490; pass, 2026-12-04, e8c6ce9

## Review

- Finding 1 (edge): the watcher of an agent outside the launcher no longer
  orphaned its owned agents when its window closed: `liveOf`'s gone error
  ended the watcher at its next look, before the agent's exit that sweeps
  the owners. Fixed: shown red on 9586490 and green on main with a
  throwaway test; a watcher now does its agent's end work (`watchEnded`)
  at its agent's exit or its pane's close, whichever comes first. No guard,
  as the rules give a review defect none.

## Notes

From the backlog (its entry goes):

- A hook for a pane that is gone fails instead of noting the session's end
  (bug): tmux 3.8 answers `display-message -p -t %99` for a missing pane
  with empty fields and exit 0, so `Apply` never takes its `isGone` branch;
  a SessionEnd then fails at `paneOpts` with "no such pane", and the
  session's record gets no end. Found by a review, 2026-11-28.

Checked again 2026-12-04 on main: `tmux display-message -p -t %99999` still exits 0 with empty fields.

User: "yes" (2026-12-04), to the merge.
