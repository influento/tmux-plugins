# w-dashboard-click-test-can-read-a-half-drawn-header-261217-2157 — dashboard click test can read a half-drawn header

Dropped: the half-drawn header cannot be shown: the first frame's header comes to tmux in one read, and later frames keep each chip in its column

## Why

From the backlog:

`TestDashboardClick` (contract) can read a header that tmux took only in
part (not seen): it waits until `last 7d` shows, then reads the header's
first line once for the chip `[30d]`. The chips are drawn to the right of
`last 7d`, in the same write. A capture loop from the Enter caught no
such header in 3 runs at load 9 (2026-12-17), as the header comes in the
frame's first chunk. If it fails with `the header … has no "[30d]"`, wait
for the chip in `click`.

Solve it with the bugfix skill, or, if it cannot be shown or is not worth fixing, remove it (and its test, for a flaky test whose cause is not found) and say why.

Ship one item at a time: other items run beside this one, and `make release` races when two ship at once. Before `workbench merge --yes`, wait until no `make release` runs (`pgrep -f 'make release'`).

User: go on run agents for them. claude for odds agy for even (2026-12-17)

## Entries

### spike: can `TestDashboardClick` read a header without its chips?

Questions:

1. Can the screen show `last 7d` in the header while the chip `[30d]`
   to its right is not drawn yet?
2. After a click, can the next chip's column be read from a header that
   is half old and half new?

Findings (2026-12-18, at 7cc35f6):

1. No. The header is the frame's first line, and the frame is one
   write that starts with `\x1b[H`. With the fixtures at 200 columns,
   the header is 1000 bytes, and `[30d]` is at byte 567 of the frame
   (measured with a test that was then deleted). The first frame comes
   to a drained pty: before it there are only the shell's echo and
   `openTerm`'s escapes. tmux 3.8's `window_pane_read_callback` gives
   each read to `input_parse_pane`, which parses the whole read before
   tmux runs another command, `capture-pane` too (tmux 3.8 source,
   `window.c`, `input.c`). A pty reader that reads 4096 bytes after
   each poll, as libevent does, read 300 frames of a frame like this
   one (31 KB, the same escapes), each after a pause as between the
   dashboard's draws, with random reader delays of up to 3 and 30 ms.
   It found no read boundary inside the header, and none inside a
   control line at bytes 1036 to 2636. Each first read held the whole
   header. A read boundary lands inside a line only when the reader
   falls behind frames that are written back to back: 75 of 500 headers
   were split, with no pause between the frames and a reader delay of
   up to 30 ms. A private tmux server that got such frames showed a
   half-old, half-new header 2 times in 4354 captures.
2. No harm. A later frame writes the header over the old one, in place,
   with no clear. The chips are right-aligned to the screen's width, so
   each chip stays in the same column in the old header and in the new
   one (`View.header`). A split read can show part of the new header and
   part of the old one, but each chip is still in its correct column.
   The background read's redraw gives the same header again.

The bug cannot be shown, so it gets no fix. The test is not flaky, so
it stays as it is. The backlog entry was deleted when this item was
made.

## Review

No code changed: nothing to review.

## Notes

User: drop (2026-12-18), on "Drop?"
