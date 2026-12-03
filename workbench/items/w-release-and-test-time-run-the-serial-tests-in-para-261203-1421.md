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
`t.Parallel`. What breaks under parallel runs gets its cause found and
fixed, with no longer timeout.

Checks:
- 1a: `go test -race -count=1 ./...` with the dotfiles scripts (as
  `make test`) passes on this machine, wall time ≤ 78 s.
- 1b: 5 CI runs of the branch all pass, each "Vet and test" step ≤ 3 min.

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
- 2b: the next release (at the user's go) goes from the push to main to
  published in ≤ 5 min 15 s, and the tag's job has no test step.

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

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

