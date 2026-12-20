# w-tmux-agent-event-stream-log-follow-261220-2121 — tmux-agent: event stream (log --follow)

## Why

External tools (speech tools, live dashboards, GUIs, cross-machine lists) need a push-based event stream from `tmux-agent` instead of polling `list --json`. This graduates the parked "Event stream" entry in `workbench/BACKLOG.md` into the contract.

User: Two items: Step 1 (user-safe send + list fields) first, then Step 2 (event stream) (2026-12-20).
User: yes (2026-12-20).
User: Merge? yes (2026-12-21).

## Entries

### feature: Add --follow mode to tmux-agent log

What changes:
Add `--follow` to `tmux-agent log` (for both `--json` and aligned output, honoring `--window`, `--session`, `--since`, and `--tail`). Watch the state folder with inotify (never polling), handling startup before `events.jsonl` exists and seamless rotation when `events.jsonl` moves to `events.jsonl.old` and is recreated. Keep the lock-free `events.jsonl` v1 format with nanosecond `at` (no `seq` counter) and no prompt or answer text. Document the catch-up contract in `AGENTS.md`: start `log --follow --json` from the end, take a `list --json` snapshot, and apply only lines with `at` after the snapshot. Delete the "Event stream" entry from `workbench/BACKLOG.md`.

Checks:
- `tmux-agent log --follow --json --tail 0` emits new JSON lines as events are appended to `events.jsonl`, and exits cleanly on `SIGINT`/`SIGTERM`.
  Test: TestLogFollowFilters
  Test: TestLogFollow
- `tmux-agent log --follow --json` keeps streaming across rotation (`events.jsonl` renamed to `events.jsonl.old` and recreated) without missing or duplicating lines.
  Test: TestLogFollow
  Test: TestFollowAcrossMoves
- `tmux-agent log --follow --json` works when `events.jsonl` does not exist yet at startup and emits lines once created.
  Test: TestLogFollow
  Test: TestFollowFromNoFile
- `--window` and `--session` filters apply to followed lines, filling missing window/session from prior pane events as `events.Fill` does.
  Test: TestLogFollowFilters

Failed before: `tmux-agent log --follow --json --tail 0` printed the usage (flag not defined).
Decision: `--tail N` given is the last N lines, 0 none, with or without `--follow` (as `tail -n 0`); before, an explicit `--tail 0` printed all lines. Without `--tail` all lines print, as before.
Decision: `events.Fill` became `events.Filler`, which keeps each pane's window and session from one followed line to the next; `Read` reads through the same `Follower`, so a last line not yet ended (a write under way) waits.

### feature: Emit label change events in events.jsonl

What changes:
Emit a `label` event to `events.jsonl` whenever a pane's label is genuinely added, changed, or cleared (`Core.Report`). Do not emit an event when a reported label matches the existing label (for example, the git label re-reported at every turn end when nothing changed).

Checks:
- `tmux-agent report --source S --text T` emits a `label` event in `events.jsonl` and appears in `tmux-agent log --follow --json`.
  Test: TestLogFollow
- Re-reporting the same label (unchanged source, text, and tokens) emits no event.
  Test: TestLogFollow
- `tmux-agent report --source S --clear` emits a `label` event for the cleared source.
  Test: TestLogFollow

Failed before: `tmux-agent report --source tool-a --text x` exited 0 and wrote no `events.jsonl`.
Decision: the line is `event: label` with `source`, `from` and `to` (the label's shown text before and after, empty for none) and the new `tokens`; lines stay `v: 1` (fields added, none changed).
Decision: a report that changes only the label's time (`--ttl`) writes no line, and a label that goes past its time writes none: no process sees it go.

### bug: The documented catch-up loses changes made just after the snapshot

What was wrong:
The catch-up in AGENTS.md (start `log --follow --json --tail 0`, note the time, take `list --json`) lost a change made just after the snapshot on a log that had moved to `.old` once: neither the snapshot nor the stream held it.

Root cause:
A change after the snapshot was lost because the stream started at `--tail 0`, the end of the log at the end of the follower's first read, a moment the tool cannot know; and `--since` could not name the tool's own time.

Checks:
- Note T, take `list --json`, start `tmux-agent log --follow --json --since T`, report a label: the stream holds the label's line, also with a 16 MiB `events.jsonl.old`.
  Test: TestLogFollowSinceTime

Failed before: the reviewer's script (16 MiB `.old`, `--tail 0`): `snapshot has it: 0  stream has it: 0` in 2 of 3 runs; `log --follow --json --since 2026-01-05T10:00:00.000000200Z` exited 2 (TestLogFollowSinceTime: `log --follow ended`).
Decision: `--since` takes an RFC 3339 time, in `tally.Since`, so `tokens --since` takes one too.

## Review

- Review 1, finding 1 (real): the catch-up with `--tail 0` lost changes made just after the snapshot on a rotated log. Fixed: `--since` takes an RFC 3339 time, and AGENTS.md's catch-up is now note T, `list --json`, `log --follow --json --since T` (bug entry above). With the reviewer's script the new recipe gave `stream has it: 1` in 3 of 3 runs.
- Old tests: the reviewer judged both changes right (events_test.go only adds tests; jobgate's TestStartedJobShowsNoWait, flaky, in the backlog).

## Notes
