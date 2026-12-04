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

User: approved the Why, entries 1-4 and their checks: "go on" (2026-12-04)

## Entries

### feature: the contract tests that ran alone run in parallel

What changes: the nine top-level tests of `tmux-agent/internal/contract`
without `t.Parallel` (TestRunProcessTree, TestRunCtrlZ, TestRunEnd,
TestRunNestedAgent, TestRoster, TestSendBusy, TestSendWaitsOnUser,
TestSendStart, TestPromptGone) call it: none changes what the process
shares, and they ran one after another before every parallel test
(6.6 s of a 40.4 s run with one or two tests running).

Failed before: 9 lines, from `launcher_test.go: TestRunProcessTree` to `send_test.go: TestPromptGone`

Checks:
- 1: `awk '/^func Test/ && !/TestMain/ {n=$2; sub(/\(.*/,"",n); getline l; if (l !~ /t\.Parallel\(\)/) print FILENAME": "n}' tmux-agent/internal/contract/*_test.go`
  prints nothing.
  pass, 2026-12-04, a8fe3aa
  pass, 2026-12-04, 090f1f3
  pass, 2026-12-04, 0f3ac28
  pass, 2026-12-04, 6f47675

### feature: a handoff test's move fires at the turn's end

What changes: `fireSoon`, the lead the handoff tests set, is the cache's
whole hour, so a move fires at the turn's end instead of a second after
the turn's model call. The 108 handoff leaves are 62% of the package's
leaf time; most move once or twice.

Failed before: `--- PASS: TestHandoffAfterStop (3.56s)`; with the lead 59m59s,
`TestHandoffFiresAtTurnEnd` printed `typed 1.168s after the turn's model call, want under a second`

Checks:
- 2: `go test -race -count=1 -run '^TestHandoffFiresAtTurnEnd$' ./tmux-agent/internal/contract/`
  prints `ok`: the move is typed under 1 s after the turn's model call
  (a lead a second short of the hour types it 1 s after at the soonest).
  Before, as `TestHandoffAfterStop` under 2.5 s: pass on a8fe3aa
  (1.95 s) and 090f1f3 (1.70 s), fail on 0f3ac28 (2.55 s), on one code:
  the load.
  pass, 2026-12-04, 6f47675

User: shown that the timing checks 2 and 4 passed and failed on the same
code with the load, the user chose "Measures load can't move" (2026-12-04);
check 2 measured from the turn's end missed 0.3 s at a load of 24
(0.35-0.43 s), so it counts from the turn's model call, under 1 s, and
check 4 counts the run's first half: "go on with your suggestions"
(2026-12-04).

Old test: tmux-agent/internal/contract/handofflog_test.go — TestHandoffLog's
"held messages" case wanted no line after the new session's first turn;
now it wants the skip that turn's end logs (a context under the minimum):
the move fires at the turn's end (this entry), and the 1 s lead had only
hidden that skip behind the test's next step.

### feature: cases with an agent each run in parallel

What changes: TestPromptNotSubmitted runs `/clear` and `/compact` each on
its own agent, in parallel, each followed by a prompt that works; each
waits out send's 10 s receipt wait, which is what it checks.

Failed before: `--- PASS: TestPromptNotSubmitted (20.95s)`

Checks:
- 3a: `go test -race -count=1 -run '^TestPromptNotSubmitted$' -v ./tmux-agent/internal/contract/`
  prints `--- PASS: TestPromptNotSubmitted` under 15 s.
  pass, 2026-12-04, a8fe3aa (its cases end at 11.0 and 11.2 s)
  pass, 2026-12-04, 090f1f3 (its cases end at 10.75 and 10.89 s)
  pass, 2026-12-04, 0f3ac28 (its cases end at 11.11 and 11.37 s)
  pass, 2026-12-04, 6f47675 (its cases end at 10.91 and 11.08 s)
- 3b: dropped, see the User line below.

Old test: tmux-agent/internal/contract/send_test.go — TestPromptNotSubmitted
sent `/clear` and `/compact` to one agent, then a prompt (`answer 3`); now
each goes to its own agent, followed by its own prompt (`answer 2`): the
two cases run in parallel (this entry). What each checks is the same.

User: TestPromptNoRunningAgent's cases in parallel stalled on a launcher
that Ctrl-Z stopped while it held tmux-agent's lock; asked whether to fix
that here or backlog it, the user chose "Backlog it" (2026-12-04): the
test stays serial, check 3b is dropped.

### feature: the contract package runs faster

What changes: entries 1-3 together.

Failed before: `6.5` from the run of main's tests that gave `ok ... 40.365s`

Checks:
- 4: `go test -race -count=1 -json ./tmux-agent/internal/contract/ | scripts/test-gaps.sh 8`
  prints under 1: the seconds of the run's first half in which fewer
  than 8 tests ran.
  pass, 2026-12-04, 6f47675: `0`, the load 9.3 at the start and 20.9 at
  the end
  Before, as the package's `ok` time (under 32 s, then 38 s, at a load
  under 10): 36.5 s on a8fe3aa, 35.9 s on 090f1f3, 43.0 s on 0f3ac28.

User: check 4 failed at 36.5 s; asked whether to find the CPU cost,
accept 36.5 s or drop the check, the user chose "Find the CPU cost"
(2026-12-04): the 32 s target stays.

### bug: a look fires on options set after it read the pane

What was wrong: in a full contract run without `-race`,
TestHandoffSkips/in_a_mode and TestHandoffHeldFirst failed: a move fired
though the test had put the pane in copy mode, or left held messages,
before it set the lead that fires.

Root cause: a watcher's look read the pane (its mode, flag, holds) at
its start, and the handoff options later, in a second tmux call (in
`armed` and in the look at a move). A look already running when the test
changed the pane and then the lead acted on the new lead with the old
pane. With the 1 s lead such a look only planned a later one, unless the
turn's call was over 1 s old; the lead of the whole hour (entry 2) fires
at once. The look now reads the options in the same call as the pane.

Failed before: `panic: runtime error: invalid memory address or nil pointer dereference` (the look went on to fire)

Checks:
- 5: `go test -race -count=1 -run '^TestCallWrittenDuringALook$' -v ./tmux-agent/internal/agent/`
  prints `--- PASS: TestCallWrittenDuringALook/options_set_during_a_look`.
  pass, 2026-12-04, 642e38b
  pass, 2026-12-04, 090f1f3
  pass, 2026-12-04, 0f3ac28
  pass, 2026-12-04, 6f47675

User: approved this entry and its check, and the merge: "go on"
(2026-12-04)

Old test: tmux-agent/internal/agent/handoff_test.go — "the time a move
fires" gave `armed` a pane state it built; now it reads the pane's, as
the options come with it (this entry).

### spike: what uses the CPU in the contract tests

Questions:
- How much CPU does a run of the package take, tmux servers and every
  process they start included?
- What share is the test binary started as `tmux-agent` (a hook, the
  launcher, a watcher, a send), built with `-race`, and what does one
  start cost?
- What cut would bring the package under 32 s without weakening what a
  test proves?

Findings (2026-12-04, each run of the package in a cgroup of its own,
CPU summed over every process in it, load under 10 at the start):
- A run with `-race` takes 289 s of CPU in 34 s (8.5 cores; 139 s of it
  system time); the same tests built without `-race` take 189 s in 29 s.
  The 15 cores less the other sessions' load are the limit: wall follows
  CPU, so the waits the entries took out freed slots but no CPU.
- By program (sampled every 20 ms, 168 s of the 289 s seen): 970 hooks
  61 s (63 ms each; 25 ms without `-race`), 250 launchers 42 s, the test
  process 31 s, tmux servers 11 s, 63 sends 9 s. Not seen: processes
  shorter than 20 ms, mostly tmux clients.
- A hook makes about 15 tmux calls (TestHandoffAfterStop: 273 calls, 192
  from its hooks, 73 from its launcher), mostly display-message,
  set-option and list-panes; a tmux call costs 2.6 ms of CPU. About
  15,000 calls a run: some 40 s.
- The tests' own polling costs nothing measurable: WaitFor at 50 ms
  instead of 20 ms left the CPU at 289 s.
- What reaches 32 s: the stand-in for tmux-agent built without `-race`
  (29 s, 100 s of CPU less), but then a race in a hook, a launcher or a
  watcher goes unseen in these tests. Fewer tmux calls per hook (one
  batched read and one write) would save part of the 40 s, and make
  every real hook faster too; it alone does not reach 32 s.

User: shown that only tmux-agent without the race detector reaches 32 s,
the user chose "Keep race, accept ~34 s" (2026-12-04): the race detector
stays, check 4's target is 38 s, and batching a hook's tmux calls goes to
the backlog.

Decision: the tests that wait out a product timeout keep it: send's 10 s
receipt wait, its 5 s answer wait, the held prompt's 5 s first look, the
move's 3 s start-hook grace, the notifier's 2.5 s settle. That wait is
what each checks; a shorter one needs a setting only tests use.

## Review

Review 1 (2026-12-04, at 65a280a): no bugs shown. The reviewer checked
the live read's field indexes after the merge of the handoff options,
every reader of the option that was `handoffOn`, and that a move's look
still gets the live read again after its steps; all six old-test changes
judged right. Not run: `check-move.sh` on the real Claude Code (the
user's account, model calls).

## Notes
