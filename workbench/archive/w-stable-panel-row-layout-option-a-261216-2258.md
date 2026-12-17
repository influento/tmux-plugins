# w-stable-panel-row-layout-option-a-261216-2258 — Stable panel row layout (Option A)

## Why

Stop agent rows in the tmux-agent panel from jumping horizontally and vertically as live state changes or as the cursor moves. Today, live indicators (`♨`, `⧗`, `▣`) sit at the start of line 2 and push the branch sideways when they appear or disappear, a clean `main` branch hides line 2 so a commit changes the row's height, and opening a row moves line 1's columns to a line of their own and swaps the model column for tokens. Switching to the approved Option A layout keeps lines 1 and 2 fixed in height and alignment, right-aligns live indicators on line 2, and places open-row details strictly below line 2.

User: go on (2026-12-17)

## Entries

### feature: Stable two-line agent rows with right-aligned live indicators

What changes:
- Line 1 stays as today (flag, mark, name with `⑂` subagents and nested runs after it, model short name or role, context share, age) and never wraps its columns onto a separate line; a name too long for its column truncates with `…` in place.
- Line 2 is always rendered for agent rows, including on a clean `main`/`master` branch, and shows the shortened folder (`~/…` / `…/a/b`) when outside git, so a row never changes height by itself.
- Line 2 splits into a stable left side and a live right-aligned side (aligned to line 1's right edge):
  - Left: `← <owner>` first in the by-state view, then the git label (`⎇ branch`, ` wt`, `↑N ↓N *`) or shortened folder outside git, then other labels (jobgate wait, handoff/move, custom labels) joined by ` · `. Cut with `…` to fit beside the right side.
  - Right: warm/cold (`♨` + age with existing colours, or `cold · WHY` in Red), then `⧗N` (active jobs), then `▣N` (box processes), space-separated. Never cut or shifted.
- Applies identically in the tree view, the by-state view, and on task rows. Detached boxes keep one row per box.

Failed before:
- `TestPanelOptionALineTwo/clean_main_shows_line_2_closed`: `clean main lines = 1, want 2`
- `TestPanelOptionALineTwo/live_indicators_right-aligned_without_shifting_branch`: `live line 2 = "      ♨  7s · ⧗ 2 jobs · ▣ 1 · ⎇ main …", want suffix ⧗2 ▣1`
- `TestPanelOptionALineTwo/long_branch_truncates_while_right_side_stays_intact`: `line 2 = "      cold · under 40k · ⧗ 1 job · ▣ 2…", want intact right side`
- `TestPanelOptionALineTwo/long_name_truncates_on_line_1_without_wrapping_columns`: `line 1 = " ● ✳  a-very-long-window-name-that-ove…", want truncated name with opus, 60%, 3m on line 1`

Checks:
- `go test -race ./tmux-agent/internal/attention/... -run TestPanelOptionALineTwo` passes: verifies clean `main` and outside-git folder on closed line 2, right-aligned `♨`/`cold · WHY`/`⧗N`/`▣N` without shifting the left side, left-side `…` truncation when tight, line-1 name truncation without wrapping columns, by-state `← owner` + task rows, and detached boxes.
  Test: TestPanelOptionALineTwo
- Human check: live demo on a throwaway tmux server in Ghostty confirms the Option A layout, colours, alignment, and non-jumping transitions.
  User: lgtm (2026-12-17)

### feature: Open-row details below line 2 without repeating line 2

What changes:
- An open (selected) agent row keeps lines 1 and 2 identical to its closed state (no column swap for tokens, no line-1 column wrapping, no re-wrapping or repeating of line 2's labels or cold reason).
- Below line 2, the open row shows only what lines 1 and 2 do not show:
  - Full left-side labels (wrapped, with their colours) only when line 2 truncated them (never repeating labels that already fit or right-side indicators).
  - Full model and effort · tokens in context (e.g. `opus 5.5 high · 610k in context`) when present.
  - Full name when line 1 truncated it.
  - One line per active job (`⧗ <command/summary> <age>`), from both native (`@agent_jobs`) and tmux-agent-managed jobs.
  - One line per box process (`▣ <command> <age> <folder>`), capped at 3 lines plus `+N more` when more than 3 exist (also on detached box rows).

Decision:
- When line 2 truncates its left-side labels (e.g. a long worktree branch hiding `wt ↑N *` or a trailing `jobgate`/move label), the open row wraps the full left-side labels below line 2; labels that already fit and right-side indicators (`♨`, `cold · WHY`, `⧗`, `▣`) are never repeated.

User: Show the full left-side labels in the open row only when line 2 truncated them (never repeating what already fits or the right side) (2026-12-17)

Failed before:
- `TestPanelOptionAOpenRow`: `open lines 1-2 differ from closed` (open row wrapped line 1, swapped model for `610k`, repeated `cold · under 40k`, and listed all 5 processes without `▣` prefix or `+2 more`)

Checks:
- `go test -race ./tmux-agent/internal/attention/... -run TestPanelOptionAOpenRow` passes: verifies open lines 1 and 2 match closed lines 1 and 2 byte-for-byte, detail lines show `<model> · <tokens> in context`, full name only when cut on line 1, `⧗` job lines with age, at most 3 `▣` process lines + `+N more`, and never repeat line 2's labels or cold reason.
  Test: TestPanelOptionAOpenRow
- `go test -race ./tmux-agent/internal/cli/... -run TestPickRowsOpenJobs` passes: verifies end-to-end through `tmux-agent pick-rows --fzf --open=…` that active jobs appear on the open row with `⧗` and age.
  Test: TestPickRowsOpenJobs
- Human check: live demo confirms moving the cursor onto rows opens details cleanly below line 2 with no jump in lines 1 and 2.
  User: lgtm (2026-12-17)

## Review

- Finding 1 (real): when line 2 cuts a long branch or trailing label (e.g. worktree flags or jobgate wait), the open row did not show them anywhere. Fixed after user approval by wrapping the full left-side labels below line 2 only when line 2 actually truncated them, never repeating what already fits or right-side indicators.

## Notes
