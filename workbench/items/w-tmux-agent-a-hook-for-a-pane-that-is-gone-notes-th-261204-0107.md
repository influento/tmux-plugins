# w-tmux-agent-a-hook-for-a-pane-that-is-gone-notes-th-261204-0107 — tmux-agent: a hook for a pane that is gone notes the session's end

## Why

<what the work is for, seen from the project's domain>

## Entries

<one '### <bug|feature|spike>: <title>' for each thing that the work does, with the lines of its kind>

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

## Notes

From the backlog (its entry goes):

- A hook for a pane that is gone fails instead of noting the session's end
  (bug): tmux 3.8 answers `display-message -p -t %99` for a missing pane
  with empty fields and exit 0, so `Apply` never takes its `isGone` branch;
  a SessionEnd then fails at `paneOpts` with "no such pane", and the
  session's record gets no end. Found by a review, 2026-11-28.

Checked again 2026-12-04 on main: `tmux display-message -p -t %99999` still exits 0 with empty fields.
