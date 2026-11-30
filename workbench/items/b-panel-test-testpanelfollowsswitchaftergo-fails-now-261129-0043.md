# b-panel-test-testpanelfollowsswitchaftergo-fails-now-261129-0043 — Panel test TestPanelFollowsSwitchAfterGo fails now and then in CI

Worked on 2026-11-30 on the branch `fix-panel-follow`, without workbench's
process (the user dropped it for this bug): no review, no test book.

## Why

User (2026-11-29): "if Im not wrong on github CI failed again today can
you check". CI run 46198054997 (the main push of 8782e89, 2026-11-28
22:43 UTC) failed in one test; the tag run of the same commit passed.

```
--- FAIL: TestPanelFollowsSwitchAfterGo (5.61s)
    sidebar_test.go:594: timed out after 5s waiting for the client on w-three
    sidebar_test.go:129: tmux-agent log (<nil>):
        2026-11-28T22:44:58.127Z 54198 subagents scan claude: 0 filled
        2026-11-28T22:44:58.127Z 54199 tokens scan claude: 0 read
        2026-11-28T22:44:58.345Z 54336 place: client on =proj-a:0, cursor row 2 → 2 =proj-a:0: the client's window, noted in .want (.want "", .gone "", a go running false) [fzf after unbind]
        2026-11-28T22:44:58.511Z 54463 place: client on =proj-a:0, cursor row 2 → 3 =proj-a:0: the row in .want, where the client is (.want "@0", .gone "@0", a go running false) [fzf after rebind]
        2026-11-28T22:44:58.598Z 54507 go to the row in .want =proj-a:1: client /dev/pts/3 @0 → @1, panel %1 @0 → @1 [fzf after rebind]
        2026-11-28T22:44:58.665Z 54507 sidebar go /dev/pts/3 to "%2", moved true, FZF_ACTION "rebind"
        2026-11-28T22:44:58.727Z 54571 follow: client "/dev/pts/3" on @1, panel %1 in @1
        2026-11-28T22:44:58.819Z 54557 follow: client "/dev/pts/3" on @1, panel %1 in @1
```

The test presses Up in the panel to move the client from w-one to
w-three, just after it flags two windows (each flag reloads the panel).
In the log a place and a go from fzf's `rebind` take the client to w-two
(`=proj-a:1`); no go for the Up shows. Not yet known: a race in the test
(Up pressed while a reload runs) or in the panel (a key pressed during a
reload is lost or undone), which a user would see as an arrow that does
not move the client.

## Root cause

The reported failure is a race in the test. Up goes to w-two because the
test waited only for the name `w-three` on the screen. A new window shows
first as a plain row below w-one, and its flag's reload moves it above. The
`go to =proj-a:1` in the log is the Up itself: `[fzf after rebind]` is the
action before the key. The same fault was in `openPanelSearch`,
`openPanelRows` and `TestPanelTracesMoves`.

One full run of the `cli` package after that fix failed in
`TestPanelOpensRowOnMouseAndHeldKey`, with a bug in the panel. From its log
and the code, three bugs in the panel, all fixed here:

1. A key back to the last go's row, pressed while the next go runs, is
   undone because `.gone` still named that row, so place took the move for
   done.
2. Place puts the cursor back on the row a go left because it read the
   client's window before `.want` and `.gone`, and the go ended between.
3. A go leaves the client behind because it read `.want` again after it
   saw it empty (a key's write under way), and took that row for done.

## Check

None agreed: the user dropped it for this bug. The user (2026-11-30): the
three other tests, yes; no guard for the test race, yes; the `.want`/`.gone`
bug here, yes; bugs 2 and 3: "nah lets ifnish them here. just change
existing item. I allow you that."

No test: the reported test race — it needs the panel's `.open` file held
from outside; the user agreed.

## Proof

Each test below ran red on the code before its fix and green after. `make
test` on the final code: all packages ok, `cli` 53.690s.

The reported test's body, its reload held open for 1 s, before:

```
    zz_repro_test.go:54: timed out after 5s waiting for the client on w-three
--- FAIL: TestZZRepro (5.47s)
```

After, with `waitPanelRows`:

```
--- PASS: TestZZRepro (1.57s)
```

The other tests under the same hold, before and after:

```
--- FAIL: TestPanelSearchFollowsSwitch (5.62s)
    sidebar_test.go:726: timed out after 5s waiting for the client on w-ten
--- FAIL: TestPanelSearchKeepsMove (5.61s)
    sidebar_test.go:736: timed out after 5s waiting for the client on w-ten
--- FAIL: TestPanelTracesMoves (5.41s)
    sidebar_test.go:764: timed out after 5s waiting for the go in the log
--- FAIL: TestPanelOpensCursorRow (5.58s)
    sidebar_test.go:827: timed out after 5s waiting for the cursor on short-one
```

```
--- PASS: TestPanelSearchFollowsSwitch (2.70s)
--- PASS: TestPanelSearchKeepsMove (2.69s)
--- PASS: TestPanelTracesMoves (4.65s)
--- PASS: TestPanelOpensCursorRow (4.82s)
```

The panel bugs, before:

```
    sidebar_test.go:729: cursor on =proj-a:2 after the key back and reloads, want =proj-a:1
    sidebar_test.go:732: timed out after 5s waiting for the client and the cursor on w-two
--- FAIL: TestPanelKeyBackDuringGo (5.99s)
    sidebar_test.go:824: place printed "unbind(focus)+pos(3)+rebind(focus)\n", want the cursor on row 2, w-two's
    sidebar_test.go:827: .want = "@0", <nil> after place, want %1
--- FAIL: TestPanelPlaceDuringGoEnd (0.65s)
    sidebar_test.go:848: client on =proj-a:0 after the go, want =proj-a:1
--- FAIL: TestPanelGoDuringKeyWrite (0.56s)
```

After:

```
--- PASS: TestPanelKeyBackDuringGo (0.98s)
--- PASS: TestPanelPlaceDuringGoEnd (0.62s)
--- PASS: TestPanelGoDuringKeyWrite (0.61s)
```
