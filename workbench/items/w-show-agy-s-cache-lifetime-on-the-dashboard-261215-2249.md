# w-show-agy-s-cache-lifetime-on-the-dashboard-261215-2249 — Show agy's cache lifetime on the dashboard

## Why

Show agy's cache lifetime (`cache_life`: unwarmed idle gaps, warmed idle gaps, and warm pings) on the `tmux-agent dashboard` screen so the user can see how often the cache survives each idle gap and judge whether agy's warming keeps the cache over time.

User: "A is fine for me." (2026-12-16) — approved Layout A (inside Block 6–7, with `hit, no ping` / `hit, after ping` / `warm pings` wording), four idle rows (`5–30m`, `30–60m`, `1–2h`, `>2h`), the fewer-than-10 `few` rule, and the 80% / 50% colours.

## Entries

### feature: Show cache lifetime on the dashboard screen

What changes: Render `Dashboard.CacheLife` inside Block `6–7` (*Workflow and keep-warm*) in `tmux-agent/internal/dashboard/view.go`, grouping `5–10m` and `10–30m` into `5–30m` (`5–30m`, `30–60m`, `1–2h`, `>2h`), showing `hit, no ping`, `hit, after ping`, and `warm pings` with `< 10` returns marked `kept/returns · few` (no rate) and `0` returns as `–` (`warm pings: none yet` for `0` pings), colouring rates `>= 80%` Green (`#a6e3a1`), `50%–79%` Yellow (`#f9e2af`), and `< 50%` Red (`#f38ba8`), omitting the section when `CacheLife` is empty, and updating `AGENTS.md` to document what the screen shows.

Checks:

1. `go test -race ./tmux-agent/internal/dashboard/...` passes unit tests covering: `5–10m` + `10–30m` collapsing into `5–30m`; `>= 10` returns showing `%` and `(kept/returns)`; `1–9` returns showing `kept/returns · few` with no `%`; `0` returns showing `–` (and `none yet` for `pings`); and empty `CacheLife` omitting the cache lifetime section.
2. *(Person check)* Run `tmux-agent dashboard` on real data (`1`/`7`/`3` periods and `a` agent filter) and confirm Layout A, colours, and `few` labels read clearly at both 2-column and 3-column widths.

## Review

## Notes
