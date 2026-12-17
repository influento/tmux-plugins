# w-a-contract-test-agent-outlives-its-test-261217-2157 — a contract test agent outlives its test

## Why

From the backlog:

A contract test's agent outlived its test (bug): on 2026-12-17 a
`claude run claude` from 2026-11-29 (pid 3119811, `TMUX` a `tt*`
sandbox server) still ran; the sandbox's cleanup kills processes by its
`TMUXTEST_CALLS` marker, which this one did not stop.

Solve it with the bugfix skill, or, if it cannot be shown or is not worth fixing, remove it (and its test, for a flaky test whose cause is not found) and say why.

Ship one item at a time: other items run beside this one, and `make release` races when two ship at once. Before `workbench merge --yes`, wait until no `make release` runs (`pgrep -f 'make release'`).

User: go on run agents for them. claude for odds agy for even (2026-12-17)

## Entries

### bug: a test process that dies leaves its sandbox running for good

What was wrong: a test process that ends before its cleanups run (killed
by a signal, a Stop hook's timeout, or the panic of `-test.timeout`)
leaves its whole sandbox: the tmux server, the panes' programs and the
sandbox's folders. On 2026-12-17 the sandbox of a `TestPrompt` run of
2026-11-29 still ran: its tmux server (pid 3119735), three shells, the
launcher `claude run claude` (3119811) and the stub agent, with its folders
`/tmp/TestPrompt1251856161` and `/tmp/tt3558029828`. Nothing in it was
ever stopped: not a marker that missed one process.

Root cause: the sandbox is stopped only by `t.Cleanup` in the test process
that made it, because nothing else knows that a sandbox's owner is gone.
A process that dies runs no cleanups.

Checks:

1. A sandbox whose test process was killed is stopped, and its folders
   removed, by the next test run that makes a sandbox:
   `d=$(mktemp -d) && go test -c -o "$d/c.test" ./tmux-agent/internal/contract && (cd tmux-agent/internal/contract && TMPDIR="$d" "$d/c.test" -test.run '^TestPrompt$' -test.timeout 1s); TMPDIR="$d" go test -count=1 -run '^TestSandboxStopsLeftovers$' ./internal/tmux/tmuxtest >/dev/null; grep -lsz "$d/" /proc/[0-9]*/environ | wc -l; ls "$d"; rm -rf "$d"`
   prints `0` and then only `c.test`.

   Test: TestDeadTestsSandboxGoes
   pass 2026-12-18 on d82a01e + the change

Failed before: `10`, then `c.test`, `TestPrompt2855229204`, `tt1656466310`;
TestDeadTestsSandboxGoes: `process 4189357 of a dead test's sandbox still runs`

Decision: sandboxes left by test runs from before this change carry no
lock, and nothing stops them; the one of 2026-11-29 and 22 leftover test
folders in `/tmp` stay until the user removes them.

## Review

Review 1 (2026-12-18, e785001): no bug found. The reviewer ran the item's check (11 processes left before, 0 after) and read the reaper against live cleanups, a second reaper and a sandbox still being made. Old tests: tmuxtest.go's stopLeftovers now shares its loop with the reaper (stopAll), and still fails a test whose processes outlive the sandbox.

## Notes

User (2026-12-18), on the final message: old leftovers: "yes" (killed
the 2026-11-29 sandbox's processes, removed its folders and 21 other
leftover `/tmp/Test*` folders); merge and ship: "merge no shop" (merged,
not shipped).
