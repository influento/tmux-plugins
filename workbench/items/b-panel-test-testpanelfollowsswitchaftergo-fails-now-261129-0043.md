# b-panel-test-testpanelfollowsswitchaftergo-fails-now-261129-0043 — Panel test TestPanelFollowsSwitchAfterGo fails now and then in CI

Not started: opened on 2026-11-29 to be worked later (user: "open bug
item but dont start it. just commit it for now we do it later").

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

<not yet found>

## Check

<to agree with the user when the item starts>

## Proof
