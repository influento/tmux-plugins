# w-tmux-agent-event-stream-log-follow-261220-2121 — tmux-agent: event stream (log --follow)

## Why

External tools (speech tools, live dashboards, GUIs, cross-machine lists) need a push-based event stream from `tmux-agent` instead of polling `list --json`. This graduates the parked "Event stream" entry in `workbench/BACKLOG.md` into the contract.

User: Two items: Step 1 (user-safe send + list fields) first, then Step 2 (event stream) (2026-12-20).
User: yes (2026-12-20).

## Entries

### feature: Add --follow mode to tmux-agent log

What changes:
Add `--follow` to `tmux-agent log` (for both `--json` and aligned output, honoring `--window`, `--session`, `--since`, and `--tail`). Watch the state folder with inotify (never polling), handling startup before `events.jsonl` exists and seamless rotation when `events.jsonl` moves to `events.jsonl.old` and is recreated. Keep the lock-free `events.jsonl` v1 format with nanosecond `at` (no `seq` counter) and no prompt or answer text. Document the catch-up contract in `AGENTS.md`: start `log --follow --json` from the end, take a `list --json` snapshot, and apply only lines with `at` after the snapshot. Delete the "Event stream" entry from `workbench/BACKLOG.md`.

Checks:
- `tmux-agent log --follow --json --tail 0` emits new JSON lines as events are appended to `events.jsonl`, and exits cleanly on `SIGINT`/`SIGTERM`.
- `tmux-agent log --follow --json` keeps streaming across rotation (`events.jsonl` renamed to `events.jsonl.old` and recreated) without missing or duplicating lines.
- `tmux-agent log --follow --json` works when `events.jsonl` does not exist yet at startup and emits lines once created.
- `--window` and `--session` filters apply to followed lines, filling missing window/session from prior pane events as `events.Fill` does.

### feature: Emit label change events in events.jsonl

What changes:
Emit a `label` event to `events.jsonl` whenever a pane's label is genuinely added, changed, or cleared (`Core.Report`). Do not emit an event when a reported label matches the existing label (for example, the git label re-reported at every turn end when nothing changed).

Checks:
- `tmux-agent report --source S --text T` emits a `label` event in `events.jsonl` and appears in `tmux-agent log --follow --json`.
- Re-reporting the same label (unchanged source, text, and tokens) emits no event.
- `tmux-agent report --source S --clear` emits a `label` event for the cleared source.

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

## Notes
