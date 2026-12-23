# w-tmux-agent-a-session-resumed-with-a-warm-cache-is-261223-1953 — tmux-agent: a session resumed with a warm cache is pinged

## Why

A session resumed while its prompt cache is warm keeps that cache warm: the
ping goes in also when the agent draws its input box after the ping is due.

## Entries

### bug: a session resumed with a warm cache is never pinged when its box is late

An idle session the user resumed keeps its cache warm, however long the agent
takes to draw its input box.

- What was wrong: the ping was due at the resume, the agent had not drawn its
  box yet, and the ping was dropped for good.
- Root cause: `armed` (`agent/handoff.go`) skips, and so disarms, on any
  "not idle at an empty input box", because it takes a box that is not there
  yet for the user's draft. Only the user's keys and a mode looked again.
- Checks:
  1. `go test ./tmux-agent/internal/contract -run 'TestWarmResumed$' -v`
     prints `--- PASS: TestWarmResumed`: a session resumed with the ping due,
     whose agent draws its box 1 s late, gets the ping.
     Test: TestWarmResumed
- Failed before: `handoff %0: skipped: the agent is not idle at an empty input box`,
  `--- FAIL: TestWarmResumed (11.82s)`
- Decision: with no box on the screen (a slow start, a dialog, vim's normal
  mode) the watcher looks again each second for the agent's first 10 s, then
  every 10 s, until the cache goes cold. A move or compaction of
  Claude Code that is due does the same; an agy compaction is skipped, as before. A draft in the box still ends the wait at once.

### bug: a session resumed with a warm cache is never pinged when its status file is late

An idle session the user resumed keeps its cache warm, also when the agent
tells that it idles only after the ping is due.

- What was wrong: 2 of 5 runs of `TestWarmResumed` got no ping, with no
  word in the log. The ping was due before the agent had written its status
  file, and nothing looked again.
- Root cause: `follow` (`agent/watch.go`) asked for a watch on the status file
  before it existed, which inotify refuses, so its first write woke no look;
  `armed` relies on that write ("its status file looks again").
- Checks:
  1. `go test ./tmux-agent/internal/contract -run 'TestWarmResumedLateStatus$' -v`
     prints `--- PASS: TestWarmResumedLateStatus`: a session resumed with the
     ping due, whose agent writes its status file 1 s late, gets the ping.
     Test: TestWarmResumedLateStatus
- Failed before: `timed out after 10s waiting for the line Reply with only: ok`,
  `--- FAIL: TestWarmResumedLateStatus (12.14s)`

Old test: tmux-agent/internal/cli/sidebar_test.go — TestPanelHeldKey is
deleted. It passed and failed on the same code: on a loaded machine fzf takes
its keys slower than the test sends them, past its 5 s limit. It is outside
this item's area, and in `workbench/BACKLOG.md`.

## Review

- Edge, not fixed: a due compaction of an agy session is dropped until the next
  turn's end when a dialog covers its input box. It did so before this item:
  agy tells no time at which its cache goes cold, so nothing bounds the wait.
  The Decision and `AGENTS.md` said otherwise, and are corrected.

User: "yes" to the merge, with the edge left, the status file fix not
reviewed and TestPanelHeldKey deleted, 2026-12-23.
