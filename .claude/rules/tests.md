---
paths:
  - "**/*_test.go"
---

# Tests: this project's own

The rules for every project are in `workshop-tests.md`. What this project
adds:

- Process-wide state here also means `InPane` and revive's `procRoot`
  through `fakeProc`. The panel's tests
  (`tmux-agent/internal/cli/sidebar_test.go`) stay serial: a tmux call of
  tmux-agent ends after 2 s, which a machine loaded by parallel tests
  misses.
- A stub stands in only for the call under test and passes every other
  call to the real program: tmux-init's own background jobs can start
  after the swap and run the stub.
- A test that presses panel keys waits for the panel's settled rows
  (`waitPanelRows`), not one name on the screen, as a reload can still
  move the cursor.
- A new test keeps the time limit of its type (`.claude/workshop.conf`).
  When one of CI's test jobs (contract; vet and the rest) grows past
  3 min, split it again.
