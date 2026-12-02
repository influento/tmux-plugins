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

Root cause: the query stays because `toggleSearch` clears it after
`hide-input`, and fzf 0.75 undoes every query change made while the input
is hidden (`src/terminal.go`, `doAction`'s `currentInput`). Only the hide's
own reload got an empty query, through its forced `FZF_QUERY=`.

Checks:

1. `go test -race -run 'TestPanelSearchHideClearsQuery' ./tmux-agent/internal/cli/`
   prints `ok`: the search `two`, hidden with Esc and with `/`, then one
   reload: every row shows.
2. A person, in the real panel: `/`, type a query, Esc (and again with `/`
   to hide): every row shows, and still shows after a few seconds.

Failed before: `zz_repro_test.go:28: after Escape and a reload, w-one filtered out again:` (and the same for `/`), a scratch copy of check 1's test, 2026-12-02, at 694c77b

## Review

## Notes
