# w-panel-always-the-full-height-no-pane-label-lines-w-261204-0104 — panel: always the full height; no pane label lines while it is in a window

## Why

<what the work is for, seen from the project's domain>

## Entries

<one '### <bug|feature|spike>: <title>' for each thing that the work does, with the lines of its kind>

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

## Notes

From the main session, 2026-12-04:

- In a split window, tmux-agent sets `pane-border-status top` (`attention.Core.Borders`). The line takes the top row of every pane in the window, the panel's too: 40x29 there, 40x30 in a window without lines. Each move between the two kinds resizes fzf, which clears and redraws the whole panel; a loaded machine shows the blank frame. tmux's server log showed `%1 resize 40x29` at the join into a split window.
- tmux 3.8 takes `set -p … pane-border-status off` on the panel's pane but ignores it (still 40x29): the lines are per window.
- The user chose: the panel always the full height; while it is in a window, that window shows no label lines (the panel lists the window's panes with their flags); they come back when it leaves. User: "yeah would be nice for it to always take 100vh in terms of css. so full screen height", "could be always same size of max height possible", and picked "Full height, no lines" (2026-12-04).
- The main panes are resized anyway as the panel joins and leaves (its 40 columns), so the row can go in the same command list.
- Replaces the backlog entry "Panel: a move between a window with border lines and one without redraws the whole panel".
