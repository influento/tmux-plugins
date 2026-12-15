# w-show-agy-s-cache-lifetime-on-the-dashboard-261215-2249 — Show agy's cache lifetime on the dashboard

## Why

Show agy's cache lifetime (`cache_life`: unwarmed idle gaps, warmed idle gaps, and warm pings) on the `tmux-agent dashboard` screen so the user can see how often the cache survives each idle gap and judge whether agy's warming keeps the cache over time.

User: "A is fine for me." (2026-12-16) — approved Layout A (inside Block 6–7, with `hit, no ping` / `hit, after ping` / `warm pings` wording), four idle rows (`5–30m`, `30–60m`, `1–2h`, `>2h`), the fewer-than-10 `few` rule, and the 80% / 50% colours.

## Entries

### feature: Show cache lifetime on the dashboard screen

What changes: Render `Dashboard.CacheLife` inside Block `6–7` (*Workflow and keep-warm*) in `tmux-agent/internal/dashboard/view.go`, grouping `5–10m` and `10–30m` into `5–30m` (`5–30m`, `30–60m`, `1–2h`, `>2h`), showing `hit, no ping`, `hit, after ping`, and `warm pings` with `< 10` returns marked `kept/returns · few` (no rate) and `0` returns as `–` (`warm pings: none yet` for `0` pings), colouring rates `>= 80%` Green (`#a6e3a1`), `50%–79%` Yellow (`#f9e2af`), and `< 50%` Red (`#f38ba8`), omitting the section when `CacheLife` is empty, and updating `AGENTS.md` to document what the screen shows.

Checks:

1. `go test -race ./tmux-agent/internal/dashboard/...` passes unit tests covering: `5–10m` + `10–30m` collapsing into `5–30m`; `>= 10` returns showing `%` and `(kept/returns)`; `1–9` returns showing `kept/returns · few` with no `%`; `0` returns showing `–` (and `none yet` for `pings`); and empty `CacheLife` omitting the cache lifetime section.
   Failed before: `view_test.go:38:12: undefined: lifeLabel` (build failed)
   Test: `tmux-agent/internal/dashboard/view_test.go` (`TestWorkflowCacheLife`, `TestWorkflowCacheLifePings`, `TestWorkflowNoCacheLife`); written on `View.workflow` alone: the dashboard is an interactive terminal screen, and no other test of the project drives one.
   pass 2026-12-16 1dffc5d
   pass 2026-12-16 e958868 (after review 1)
2. *(Person check)* Run `tmux-agent dashboard` on real data (`1`/`7`/`3` periods and `a` agent filter) and confirm Layout A, colours, and `few` labels read clearly at both 2-column and 3-column widths.
   User: "I don't remember what it's about. I mean, let's say it's good enough. Merge it. And ask your parent agent to basically check it." (2026-12-16) — accepted without a look; tmux-plugins-agy asked to check it.

Decision: the table needs 77 columns inside its card (more for counts of 4 digits): a 2-column screen under about 164 columns wide cuts its right-hand spans.
User: "let's say it's good enough. Merge it." (2026-12-16)

## Review

- Review 1, real: cells ran together at 4-digit counts (`91% (1479/1614)81% (204/249)`), as the cell width was a fixed 15. Fixed: the cells take the widest cell's width plus a space, at least 15.

## Notes
