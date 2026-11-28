# f-panel-lists-plain-windows-as-rows-instead-of-a-fol-261128-1900 — Panel lists plain windows as rows instead of a fold

Worked on main without the workbench ceremony, at the user's word
(2026-11-28): "create bug item but dont follow workbench ceremony do your
work in main".

## Why

User (2026-11-28): "fix that issue when its possible that none item is
selected on sidebar". The client was on proj-a:1 (agent-a, a row of
its own); the cursor stayed on proj-a's "3 more windows" fold. Place kept
the row in `.want` while its window was the client's, and a fold's target
is its session's current window: any window of the session matched.

Then (2026-11-28): "I decided that I dont like that "more windows" or
"windows" at all. how about display those in overall list? I understand
those are not agents but currently they are no navigatable". Picked from
three options: "Dim rows after agents": each session's windows without an
agent below its agents, one dim row each, no flag, share or age; sessions
with no agents list their windows; By state stays agents only. With the
fold gone, the cursor bug above has no row to happen on.

## Check

1. Live demo (dev build, throwaway server `-L wbdemo`): the panel lists
   every window without an agent as a dim row under its session's agents,
   and the arrows go to each.
2. `make test` passes.

## Proof

1. User, on the demo (2026-11-28): "Yes, ship it".

Before the fold went, the cursor bug as a test (the fold's place):

```
$ go test -race -run 'TestPanelLeavesFoldOnSwitch$' ./tmux-agent/internal/cli/
--- FAIL: TestPanelLeavesFoldOnSwitch (5.40s)
    sidebar_test.go:578: timed out after 5s waiting for the cursor on w-two
        ... place: client on =proj-a:0, cursor row 2 → 3 =proj-a:: the row in .want, where the client is (.want "$0", .gone "$0", a go running false) [fzf after rebind]
FAIL
```

Tests changed, as the fold they checked is gone: `TestRenderTree` (plain
windows as rows), `TestRenderTreeUnfolds` → `TestRenderTreeSearch`,
`TestPickLinesSteps` (a fold's row is now a plain window's), `TestStartRow`,
`panelSkipsSessionLines`, `TestPickMovesFromFold` →
`TestPickMovesFromPlainWindow`, `TestPickStaysOnFold` →
`TestPickStaysOnPlainWindow`, `TestPickReachesPaneRow`,
`TestPanelShowsFlagChanges` (a cleared flag leaves a dim row, not no row),
`TestPanelKeepsFocusedPaneOfPlainWindow`, `openPanel`; removed
`TestPanelFoldKeepsCursor` and `TestPanelLeavesFoldOnSwitch`.

Review (2026-11-28): dropping the fold column shifted fzf's fields, so a
panel and a reload sent by a launcher of the other release (agents started
before an upgrade) read each other's rows wrong, and an old panel's Enter
ran a `pick-key enter` that no longer existed. The column stays, empty,
and `pick-key enter` prints `accept`.
