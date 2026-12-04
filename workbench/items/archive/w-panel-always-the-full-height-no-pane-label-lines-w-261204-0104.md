# w-panel-always-the-full-height-no-pane-label-lines-w-261204-0104 — panel: always the full height; no pane label lines while it is in a window

## Why

The panel always has the full height of its window: a move between windows
never resizes it, so fzf never clears and redraws it. While the panel is in
a window, that window shows no pane label lines (the panel lists the
window's panes with their flags); they come back when the panel leaves.

User: approved the Why and the entry with checks 1–4, knowing that their own
tmux.conf has the label lines off already: "Approve, build it" (2026-12-04).

## Entries

### feature: the window that holds the panel shows no label lines

What changes: the panel's arrival (open, a move) turns its window's label
lines off in the same command list, before the join; its departure (a
move, a close) gives the window what tmux-agent gives a window without a
panel: `top` split, `off` single, none of its own with `@attention_borders
off`. `borders` and the sweep keep them off while the panel is there.

Checks:

1. `go test ./tmux-agent/internal/sidebar -run TestPanelFullHeight` prints
   `ok`: the panel opens in a single-pane window, moves into a split window
   with label lines and back, twice, then once through follow; its height is
   the window's each time, and its terminal gets no resize (a SIGWINCH
   logger as the panel's command logs nothing).
   pass 2026-12-04 5759a49; pass 2026-12-04 08eba06 (after the review, rebased on main)
2. `go test ./tmux-agent/internal/sidebar -run TestPanelLabelLines` prints
   `ok`: a split window with lines `top` has `off` while the panel is in it,
   `top` again after the panel moves away, and after it closes there; with
   `@attention_borders off`, no `pane-border-status` of its own after the
   panel leaves.
   pass 2026-12-04 5759a49; pass 2026-12-04 08eba06 (after the review, rebased on main)
3. `go test ./tmux-agent/internal/attention -run TestBordersWithPanel`
   prints `ok`: Borders on a split window that holds the panel gives `off`,
   also with `@attention_borders off` and the global `top`.
   pass 2026-12-04 5759a49; pass 2026-12-04 08eba06 (after the review, rebased on main)
4. A person: in a demo with the default config (label lines on), moving
   between split and single-pane windows with the panel open, the panel
   never blanks; its window has no label lines; they come back after the
   panel closes.
   User: "Yes, looks right" (2026-12-04, in the demo on 08eba06).

Failed before:

- check 1: `panel in @1 29 rows high, want the window's 30`
- check 2: `@1: pane-border-status = "top", want "off"`
- check 3: `split window with the panel: pane-border-status = "top", want off`

Decision: the lines go off before the join, not after it: a join into a
window with lines, then lines off, gives the panel's terminal 29 rows and
then 30 (seen on tmux 3.8 with a SIGWINCH logger; check 1 fails that way).
Check 1 waits 300 ms after each move: tmux sends a pane's resizes at most
every 250 ms, and drops a size that comes back before it sends.

Decision: a preset (the panel breaks out to a window of its own for a
moment) is left as it was: that window has the global lines, which are off
unless tmux.conf turns them on globally.

Old test: tmux-agent/internal/sidebar/sidebar_test.go — `switchFirst`
switched the client before a command list that starts with `join-pane`; it
now looks for `join-pane` anywhere in the list, since a move's list starts
by turning the lines off. TestFollowLeavesTheNextSwitch expects what it did.

User: merge: "Merge" (2026-12-04).

## Review

Review 1 (23b0b56): no bug shown. It ran the panel on a private tmux 3.8
server with a real client: open, follow, go, step, a split and a kill in the
panel's window, a preset, a session switch, a kill of the panel's window,
`@attention_borders off` with the global `top`, a detach; the lines followed
the panel each time, and the panel kept the full height. The three test
changes were judged right.

## Notes

From the main session, 2026-12-04:

- In a split window, tmux-agent sets `pane-border-status top` (`attention.Core.Borders`). The line takes the top row of every pane in the window, the panel's too: 40x29 there, 40x30 in a window without lines. Each move between the two kinds resizes fzf, which clears and redraws the whole panel; a loaded machine shows the blank frame. tmux's server log showed `%1 resize 40x29` at the join into a split window.
- tmux 3.8 takes `set -p … pane-border-status off` on the panel's pane but ignores it (still 40x29): the lines are per window.
- The user chose: the panel always the full height; while it is in a window, that window shows no label lines (the panel lists the window's panes with their flags); they come back when it leaves. User: "yeah would be nice for it to always take 100vh in terms of css. so full screen height", "could be always same size of max height possible", and picked "Full height, no lines" (2026-12-04).
- The main panes are resized anyway as the panel joins and leaves (its 40 columns), so the row can go in the same command list.
- Replaces the backlog entry "Panel: a move between a window with border lines and one without redraws the whole panel".
