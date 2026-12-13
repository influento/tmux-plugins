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
- In the contract package, a case that takes 5 s or more is a top-level
  test, and a case has no cases of its own. go test starts parallel
  top-level tests in no fixed order, and a parallel subtest only once its
  parent has run, behind every top-level test still waiting; a case's own
  cases wait at the back twice. A long case that starts late ends the run
  alone.
- A new test keeps the time limit of its type (`.claude/workshop.conf`).
  When one of CI's test jobs (contract; vet and the rest) grows past
  3 min, split it again.
