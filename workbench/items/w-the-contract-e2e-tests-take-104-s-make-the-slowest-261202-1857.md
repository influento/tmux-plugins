# w-the-contract-e2e-tests-take-104-s-make-the-slowest-261202-1857 — the contract e2e tests take 104 s: make the slowest fast

## Why

Every `workbench merge` runs the full gate, and the e2e package
`tmux-agent/internal/contract` sets its length: 104 s wall in the last full
run, while every other package but `cli` (57 s) and `revive` (44 s) ends
under 31 s. The stop no longer runs it (the light run leaves out
`test_type.e2e` since workshop d5596de), so a slow contract test now costs
time at each merge, and a fix after a failed merge pays it again.

The slowest tests in the last full run (`.git/workbench-tests/go-gate.xml`,
2026-12-02):

| test | time |
|---|---|
| TestPromptNotSubmitted | 20.8 s |
| TestPrompt | 7.1 s |
| TestHandoffNoLauncher | 5.9 s |
| TestPromptAnswerOfItsOwnTurn | 5.7 s |
| TestRunNamesTheAgent | 5.4 s |
| TestHandoffLog | 5.3 s |
| TestPromptNoRunningAgent | 5.2 s |
| TestHandoffAfterStop | 4.6 s |

TestPromptNotSubmitted is over the 15 s limit that merge sets for a new e2e
test. Find why each one waits (a fixed sleep, a timeout the test waits
out, serial setup), make it wait on the event instead, or run it in
parallel, without weakening what it proves.

## Entries

<one '### <bug|feature|spike>: <title>' for each thing that the work does, with the lines of its kind>

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

## Notes
