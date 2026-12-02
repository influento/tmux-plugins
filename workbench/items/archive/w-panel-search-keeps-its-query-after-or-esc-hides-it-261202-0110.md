# w-panel-search-keeps-its-query-after-or-esc-hides-it-261202-0110 — panel search keeps its query after / or Esc hides it

## Why

In the panel, `/` or Esc hides the search and must clear its query, so the
panel lists every row again. Today the query stays: the next reload filters
by it, and the panel shows no rows while the search is hidden.

User: "Approve, item" (the Why, the entry and its checks), 2026-12-02

## Entries

### bug: hiding the search keeps the query

What was wrong: after `/`, a query, and Esc or `/`, the panel shows all
rows for a moment, then no rows (or only the matches) at the next reload:
an age's tick, a flag, a move.

Root cause: fzf 0.75 puts back the query an action started with when the
action ends with the input hidden (`src/terminal.go`, `doAction`'s
`currentInput`). The key's `transform` is one action, and it ended with
`hide-input`, so its `clear-query` was undone, before or after the hide.
Only the hide's own reload got an empty query, through its forced
`FZF_QUERY=`. The fix clears the query as its own action before the
transform; the change event's reload then lists every row.

Checks:

1. `go test -race -run 'TestPanelSearchHideClearsQuery' ./tmux-agent/internal/cli/`
   prints `ok`: the search `two`, hidden with Esc and with `/`, then one
   reload: every row shows.
   pass, 2026-12-02, at 155e606
2. A person, in the real panel: `/`, type a query, Esc (and again with `/`
   to hide): every row shows, and still shows after a few seconds.
   User: "merge it" (no word on this check), 2026-12-02

Failed before: `sidebar_test.go:640: Escape, then a reload: w-one filtered out again:` (check 1), 2026-12-02, at 305a233

## Review

Review 1: no findings.

## Notes

User: "Backlog it, merge" (an intermittent panel test, `TestPanelOpensCursorRow` by its log, failed once in the merge's checks; not this item's code), 2026-12-02
