---
paths:
  - "**/*_test.go"
---

# Tests stay fast

The suite and CI's test jobs run their tests in parallel; a serial test adds
its whole time to every run, and the slowest test is the release's floor.

- A test calls `t.Parallel()`. It stays serial only when it sets
  process-wide state (`InPane`, `t.Setenv`, a package variable the code
  under test reads, such as revive's `procRoot` through `fakeProc`), or is
  one of the panel's tests (`tmux-agent/internal/cli/sidebar_test.go`):
  their keys and moves have time limits (a tmux call of tmux-agent ends
  after 2 s) that a machine loaded by parallel tests misses. A serial test
  says why in a comment.
- A test that swaps a package variable stays serial; better, the code
  takes the value as a parameter.
- A stub stands in only for the call under test and passes every other
  call to the real program: tmux-init's own background jobs can start
  after the swap and run the stub.
- Wait for the settled state, never its first sign: a test that presses
  panel keys waits for the panel's settled rows (`waitPanelRows`), not
  one name on the screen, as a reload can still move the cursor.
- A new test keeps the time limit of its type (`.claude/workshop.conf`).
  When one of CI's test jobs (contract; vet and the rest) grows past
  3 min, split it again.
