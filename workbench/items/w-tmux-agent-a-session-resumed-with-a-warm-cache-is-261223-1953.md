# w-tmux-agent-a-session-resumed-with-a-warm-cache-is-261223-1953 — tmux-agent: a session resumed with a warm cache is pinged

## Why

A session resumed while its prompt cache is warm keeps that cache warm: the
ping goes in also when the agent draws its input box after the ping is due.

## Entries

<one '### <bug|feature|spike>: <title>' for each thing that the work does, with the lines of its kind>

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

## Notes

From the backlog, to be verified:

- A session resumed with a warm cache may never be pinged (bug): when the
  ping is due at the resume, the watcher's one look comes before the agent has
  drawn its input box, logs `skipped: the agent is not idle at an empty input
  box` and does not try again. Shown by a stub that draws its box 1 s late.
  `TestWarmResumed` passed and failed on the same code because of it, and is
  deleted: bring it back with the fix, with a late box.
