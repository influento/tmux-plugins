# w-release-and-test-time-run-the-serial-tests-in-para-261203-1421 — release and test time: run the serial tests in parallel, the tag builds without testing again

## Why

A release takes about 15 minutes from `make release` to installed agents,
and every merge runs the full suite. The user wants that cut by at least
half; a change that saves less is not worth building.

User: approved both entries and their checks; the 50% bar is the time
from the push to main to the published release (6.5-10.5 min over the
last 6 releases); `make release` waits for CI on main instead of running
the tests locally; this item makes the tests parallel, the item
w-the-contract-e2e-tests-take-104-s-make-the-slowest-261202-1857 keeps
the slow single tests (2026-12-03)

## Entries

### feature: the serial tests run in parallel

What changes: every top-level test in `tmux-agent/internal/contract` and
`tmux-revive/internal/revive`, and every test in `tmux-agent/internal/cli`
that sets no process-wide state (no `InPane`, no `t.Setenv`), runs with
`t.Parallel`, but the panel's tests (see the bug entry). What breaks
under parallel runs gets its cause found and fixed, with no longer
timeout. On CI the contract tests run on a runner of their own, the rest
with vet on another (`make test-run PKGS=...`), each with Go's build
cache of the last run; never its test results (`-count=1`).

User: the panel tests serial and the two CI runners came from "whatever
measure yourself what does work" (2026-12-03): one CI job measured 3 min
14 s to 3 min 50 s for the test step, over 1b.

Checks:
- 1a: `go test -race -count=1 ./...` with the dotfiles scripts (as
  `make test`) passes on this machine, wall time ≤ 78 s.
  pass, 2026-12-03, 00bff11: wall 59s
  pass, 2026-12-03, 83bf55a (after the review): wall 56s
- 1b: 5 CI runs of the branch all pass, each "Vet and test" step ≤ 3 min.
  pass, 2026-12-03, 00bff11: run 47153987563, attempts 1-5 all success,
  slowest step 1 min 54 s, whole runs 2:10 to 2:33

No test: the checks are runs of the suite; no test judges the suite's own
wall time.

Failed before:
- 1a: wall 157s (load ~25, 2026-12-03, 31b8a7b)
- 1b: "Vet and test" 14:07:00 to 14:12:58, 5 min 58 s (run 47122934388, a61454f)

### feature: a tag publishes without testing again

What changes: on a `v*` tag CI runs no tests: it waits for the CI run of
the push to main for the same commit, then builds and publishes if that
run passed, and fails without publishing if it failed or there is none.
`make release` waits for that same run instead of running the tests
locally, and tags only after it passed.

Checks:
- 2a: the script that asks GitHub for a commit's main run exits 0 for
  `a61454f` (passed), 1 for `1c75de6` (failed), and 1 after its timeout
  for a commit with no main run.
  pass, 2026-12-03, 87dcb23: a61454f exit 0, 1c75de6 exit 1 (failure),
  8a5166e exit 1 (none, after 15 s)
  pass, 2026-12-03, 83bf55a (after the review): same exits
- 2b: the next release (at the user's go) goes from the push to main to
  published in ≤ 5 min 15 s, and the tag's job has no test step.
  not run yet: needs the next release, at the user's go

No test: the script asks GitHub's API, a service no other test uses.

Failed before:
- 2a: `scripts/ci-passed.sh` does not exist at 8a5166e

Old test: .github/workflows/ci.yml — one job ran vet and every test, also on a
tag; now two shards (contract; vet and the rest, entry 1) with Go's build
cache, and a tag's job runs no tests: it waits for main's run (this entry).

Old test: Makefile — `make release` ran `make test` before the tag; now it
waits for main's CI on HEAD (this entry); `test` is `vet test-run`, with
`PKGS` for CI's shards (entry 1).

### bug: tests made parallel fail under the load of parallel runs

What was wrong: with the serial tests parallel, full local runs failed
intermittently, each time another test.

Root cause:
- revive `TestProgramAndShell` swaps the package variable `procRoot`
  (fakeProc), which the code under test of other tests reads: the race
  detector reported it. It stays serial.
- revive `TestTmuxHookDeathShowsNothing` swaps tmux-revive for a stub that
  exits 3 right after the session starts, while tmux-init's own
  `run-shell -b` jobs (`scrollback-loop`, `shutdown-guard`) can still be
  starting: under load they ran the stub, and tmux showed their exit
  (the pane's text named exactly those two jobs). The stub now passes
  every command but the save to the real program.
- cli `TestPanelMoveWhileReloading` and `TestPanelHeldKey` pressed keys
  once the last window's name showed on the panel, while that window's
  flag reload, which moves its row above w-one, could still be on its
  way: the log shows that place moving the cursor (row 5 → 6) after the
  test's first key. They wait for the settled rows (`waitPanelRows`).
- cli `TestPanelKeyBackDuringGo` holds the go inside its tmux command (a
  hook that waits) while it presses a key, waits for the cursor and sends
  two reports. tmux-agent ends each tmux call after 2 s
  (`cli.go`, `tmux.Client{Timeout: 2 * time.Second}`): under load those
  steps took longer, the call was killed (CI log with a probe: `sidebar go
  ended: tmux join-pane ...: signal: killed: context deadline exceeded`,
  2.2 s after the go started), and the go gave the key's row up as done,
  as it is meant to on an error. The only window the test guards is a tmux
  call in flight, so no other hold avoids the limit.
- cli `TestPanelHeldKey` (CI, after the settled-rows fix): 69 keys 30 ms
  apart, then the client on the top row within 10 s; under parallel load
  each go took ~0.4 s and the client was still on its way at 10 s.
- contract `TestPromptIdleNeedsYou/orphan`: a bug of the launcher, the
  next entry.

Old test: tmux-agent/internal/cli/sidebar_test.go — TestPanelMoveWhileReloading
and TestPanelHeldKey waited for the last window's name on the panel; now
they wait for the settled rows before the first key (root cause above).

Old test: tmux-revive/internal/revive/revive_test.go — TestTmuxHookDeathShowsNothing's
stub died with exit 3 on every call; now only on the hook's save, and
tmux-init's own jobs run the real program (root cause above).

User: "Hunt them now" (the panel races, rather than keep the panel tests
serial; 2026-12-03)

User: "whatever measure yourself what does work and report me about
results to compare with release time before you actions and after"
(2026-12-03)

Decision: the panel's tests (`tmux-agent/internal/cli/sidebar_test.go`)
stay serial, as on main: their limits (the 2 s tmux call, 5-10 s waits)
are part of what they check, and a machine loaded by parallel tests
misses them. The two settled-rows fixes stay.

Decision: `-parallel 8` on CI's 4 vCPUs was measured and dropped: two
runs, 4 and 6 tests failed on their time limits.

User: approved the entry and its checks: "go on" (2026-12-03)

Checks:
- 3a: the 1b CI runs, and the full local runs after the fixes, show
  none of these failures.
  pass, 2026-12-03, 00bff11: the 5 runs of 1b and full local runs 14-15

Failed before:
- `TestProgramAndShell`: WARNING: DATA RACE ... fakeProc() helpers_test.go:36
- `TestTmuxHookDeathShowsNothing`: pane %0 shows the hook's end: "'tmux-revive --tmux-hook scrollback-loop' returned 3\n'tmux-revive --tmux-hook shutdown-guard' returned 3..."
- `TestPanelMoveWhileReloading`: cursor moved from =proj-a:4 to =proj-a:0, then to =proj-a:4 (client on =proj-a:0)
- `TestPanelKeyBackDuringGo`: timed out after 5s waiting for the client and the cursor on w-two
- `TestPromptIdleNeedsYou/orphan`: timed out after 10s waiting for needs-you orphaned: own-a ended

### bug: a launcher that waits for the lock in vain records nothing

What was wrong: when another tmux-agent process keeps the lock for the
launcher's whole wait (2 s, a busy machine), the launcher's end does not
flag the agents its agent owned (orphaned), and its start does not record
the run on the pane (`@agent_run`, the start's channel). Seen as
`TestPromptIdleNeedsYou/orphan` failing: once locally (load 36), once in
14 CI runs of the contract tests.

Root cause: `register` and `finish` (`agent/launch.go`) gave the lock's
wait and their work one 2 s deadline: a wait that used it all left every
tmux call after it failing at once. Log of the repro: `going on without
the lock: ... context deadline exceeded`, then `owners end: tmux list-panes
...: context deadline exceeded`. Now the work's 2 s start after the lock.

User: approved the entry and its checks: "go on" (2026-12-03)

Checks:
- 4a: `go test -race -count=1 -run 'TestRunRegistersWhileLockBusy|TestOwnerEndsWhileLockBusy' ./tmux-agent/internal/contract`
  prints `ok` (each test keeps the lock until the launcher logged that it
  waited in vain, then lets it go).
  pass, 2026-12-03, 00bff11
  pass, 2026-12-03, 83bf55a (after the review)

Failed before:
- 4a: `owner_test.go:137: timed out after 10s waiting for kid-a orphaned`; `launcher_test.go:1187: timed out after 10s waiting for the run's record`
- `TestPromptIdleNeedsYou/orphan`: `prompt_test.go:305: timed out after 10s waiting for needs-you orphaned: own-a ended` (CI run 47145986432, attempt 5)

## Review

Review 1 (83bf55a): no findings. The reviewer ran `make test`, `scripts/ci-passed.sh`
on v0.3.58's commit (the tag's `$GITHUB_SHA` finds the main run) and
checked both CI shards ran every package; it judged every old-test change
right. 1b and 3a not run again: no code changed since 00bff11.

## Notes

Measured on 2026-12-03 (to measure again before proposing checks):

- A release: `make release` (vet, the full suite, tag) ~3 min; CI on the
  tag ~6 min: setup 30 s, vet and test 5 min, build and publish 37 s; the
  dotfiles pin and install 24 s; restarts ~10-15 s per agent. CI on the
  push to main runs the same tests on the same commit, at the same time.
- Local suite (16 cores, `.git/workbench-tests/go-gate.xml` of 15:42):
  contract wall 118 s: 53 of its 101 top tests are not `t.Parallel`
  (together 85 s, run one after another before the parallel ones), the
  parallel 49 together 96 s, the slowest test 21 s
  (TestPromptNotSubmitted). cli 62 s and revive 42 s: no test parallel.
  contract and revive tests set no process-wide state (no Setenv, no
  InPane); cli has 6 Setenv and 9 InPane, which must stay serial.
- CI (4 vCPU): contract 226 s, cli 88 s, revive 50 s, conformance 48 s.

Ideas, estimates only:
- The serial tests that can run in parallel do (contract, revive, the cli
  tests without process-wide state): local suite ~2 min to ~40 s, CI test
  step 5 min to ~2.
- The tag's CI job does not test again: it builds and publishes once CI on
  the push to main passed for the same commit, waiting for it if needed.
- Not worth it (measured): a plugins-only dotfiles install (24 s in all),
  parallel agent restarts.

Related: w-the-contract-e2e-tests-take-104-s-make-the-slowest-261202-1857
(not started, another session's) makes the slowest single tests fast.
The slowest test is this item's floor; agree with the user where each
part goes before both work in the same files.

User: "create a separate item to optimize tests time and the rest related
to release and depends on tmux-plugins side and run it" (2026-12-03); the
50% bar: "if not at least 50% cut Id not do anything".

User, final message (2026-12-03): approve the two bug entries "go on";
merge "yes"; check 2b waits for the next release.
