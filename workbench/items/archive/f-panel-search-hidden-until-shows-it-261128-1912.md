# f-panel-search-hidden-until-shows-it-261128-1912 — Panel search hidden until / shows it

Worked on main without the workbench ceremony, as the user asked for
the panel's items (2026-11-28).

## Why

User (2026-11-28): "can we also make search not selected by default. id
prefer to have some hotkey in sidebar for it. for instance / so it should
toggle search (like focused/unfocused) and by default it should be
unfocused". Picked: hiding the search clears the query ("Clear it"), and
Esc with the search shown hides it, a second Esc closes the panel ("Hide
search").

## Check

1. The panel opens without the search line; letters type nothing.
2. `/` shows the search; typing filters; `/` hides it, clears the query,
   and all rows come back.
3. Esc with the search shown does the same; Esc with it hidden closes the
   panel.

Test: `TestPanelSearchToggles` covers 1-3.

## Proof

Hide without a reload (a cleared query fires no change event) left no
rows:

```
--- FAIL: TestPanelSearchToggles (6.39s)
    sidebar_test.go:567: timed out after 5s waiting for /: the search hidden and cleared
    sidebar_test.go:566: screen:
          [tree] state                    tab ⇄
```

With the reload, fzf 0.75 gave it the old $FZF_QUERY (seen in a bare fzf:
`hide-input+clear-query+reload-sync(echo r=x$FZF_QUERY)` showed `r=xzz`);
the reload now runs with `FZF_QUERY=` and the test passes.

Break (`--no-input` removed):

```
--- FAIL: TestPanelSearchToggles (0.79s)
    sidebar_test.go:553: the search shows at the start:
          [tree] state                    tab ⇄
         search
```

Tests changed, as a query now needs `/` first (Why: "by default it
should be unfocused"): `TestPanelSearchFollowsSwitch`,
`TestPanelSearchKeepsMove` (their shared helper), `TestPanelSearchWithoutMatch`
press `/` before typing; `TestPanelReloadDuringMoveOpensCursorRow` posts
`show-input+put(...)`.

Review (2026-11-28) found the hidden search also in `tmux-agent pick`
outside the panel, which the Why did not ask for: it is now the panel's
only (`opts.Listen`), and `panelSkipsSessionLines`, which drives that
picker, types its query as before.
