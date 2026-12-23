# w-tmuxtest-test-servers-of-a-cut-off-suite-run-are-c-261223-1953 — tmuxtest: test servers of a cut-off suite run are cleaned up

## Why

A test suite run that is cut off leaves nothing running on the user's machine
once the next run makes a sandbox: no tmux servers, stub agents or folders.

## Entries

<one '### <bug|feature|spike>: <title>' for each thing that the work does, with the lines of its kind>

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

## Notes

From the backlog, to be verified:

- Test servers of a cut-off suite run stay (bug): 23 private tmux servers,
  with their stub agents and folders, still ran hours after suite runs that
  were cut off, though later runs made sandboxes. `tmuxtest` is meant to stop
  and remove each sandbox whose lock is free when the next one is made. The
  cause is not known.
