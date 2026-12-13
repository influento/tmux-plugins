# w-the-contract-test-run-ends-in-a-drain-of-2-5-to-6-261213-0117 — The contract test run ends in a drain of 2.5 to 6.5 s

## Why

Every merge runs the full gate, and the e2e package
`tmux-agent/internal/contract` sets its length (40.8 s on 2026-12-13, at a
load of 13 to 25). Its last seconds run few tests, and how many depends on
the run: go test starts the parallel top-level tests in no fixed order, and
a test's parallel subtests only once their parent has run, behind every
top-level test still waiting. A long subtest whose parent starts late ends
the run alone (TestPromptNotSubmitted's 12 s cases: the backlog's drain of
2.5 to 6.5 s), and a subtest's own parallel subtests queue at the end twice
(TestHandoffLog's cases started at 38.2 s of 39.8 s). The run should end
when its work ends, whatever the order.

User: approved the Why, entries 1 and 2 and their checks: "yes" (2026-12-13)

## Entries

### feature: the longest cases start in the run's first half

What changes: the 15 subtests that took 5 s or more become top-level
tests, each with its own env: TestPromptNotSubmitted's two,
TestHandoffNoHook's two, TestPromptHeldAgy queued and no box, TestPromptHeld
wait and cleared, TestHandoffUnread nobody looks, TestPrompt an agent that
ends, TestHandoffStops an interrupt, TestHandoffAsks nobody answers,
TestHandoffShown unfocused, split and full. Every top-level test starts
before any subtest queued behind it (by 17.6 s in the run above), so a
12 s case ends by about 30 s.

No test: the check reads the test suite itself.

Decision: the line is 5 s in the run of 2026-12-13; the longest subtest
left is 4.5 s.

Old test: tmux-agent/internal/contract/send_test.go — TestPromptNotSubmitted's two cases and TestPrompt's "an agent that ends" are top-level tests, each with its own env and agent (the last ran on TestPrompt's agent after its other cases; `bye` ends any); what each checks is the same (this entry).
Old test: tmux-agent/internal/contract/handoff_test.go — TestHandoffNoHook's two modes, TestHandoffStops' interrupt, TestHandoffUnread's nobody looks and TestHandoffAsks' nobody answers are top-level tests; their parents' closures are package helpers; what each checks is the same (this entry).
Old test: tmux-agent/internal/contract/handoffshown_test.go — TestHandoffShown's unfocused, split and full are top-level tests; its closures are package helpers; what each checks is the same (this entry).
Old test: tmux-agent/internal/contract/promptheld_test.go — TestPromptHeld's cleared and wait, and TestPromptHeldAgy's two cases, are top-level tests; what each checks is the same (this entry).

Failed before: `0`

Checks:
- 1: `go test -list . ./tmux-agent/internal/contract/ | grep -cxE 'Test(PromptNotSubmitted(Clear|Compact)|HandoffNoHook(NoHook|NoStart)|PromptHeldAgy(Queued|NoBox)|PromptHeld(Wait|Cleared)|HandoffUnreadNobodyLooks|PromptAgentThatEnds|HandoffStopsInterrupt|HandoffAsksNobodyAnswers|HandoffShown(Unfocused|Split|Full))'`
  prints `15`.
  pass, 2026-12-13, 7dd86c7
  pass, 2026-12-13, a290c55

### feature: no subtest has subtests of its own

What changes: TestHandoffLog's "moved" and "stopped" cases, the cases of
`each` inside TestRunCtrlCTrapped's and TestRunCtrlZ's cases, and
TestReviveCommandOfAGoneAgent's "killed" commands become direct cases of
their test, so no case queues twice.

No test: the check reads the test suite itself.

Old test: tmux-agent/internal/contract/handofflog_test.go — TestHandoffLog's "moved" and "stopped" cases are its own cases, named `moved …` and `stopped …`; what each checks is the same (this entry).
Old test: tmux-agent/internal/contract/launcher_test.go — `each` takes a name, so TestRunCtrlCTrapped's and TestRunCtrlZ's cases are `Ctrl-C claude` and so on, not cases of a case; what each checks is the same (this entry).
Old test: tmux-agent/internal/contract/revive_test.go — TestReviveCommandOfAGoneAgent's "killed" runs status, seen and sweep in a loop, not as cases, each error naming the command; what it checks is the same (this entry).

Failed before: 7 lines, from `TestRunCtrlCTrapped/Ctrl-C` to `TestHandoffLog/stopped`

Checks:
- 2: `go test -race -count=1 -json ./tmux-agent/internal/contract/ | jq -rn '[inputs|select(.Action=="run")|.Test]|. as $a|.[]|select(contains("/")) as $s|select($a|any(startswith($s+"/")))'`
  prints nothing.
  pass, 2026-12-13, 7dd86c7
  pass, 2026-12-13, a290c55

### bug: TestPromptNoRunningAgent's Ctrl-Z case fails 1 run in 15

What was wrong: in a full contract run at a load of 18, the case that
stops the agent with Ctrl-Z waited 10 s for the shell (alone it takes
0.3 s), on code where it passed in 19 other runs (5 alone, 14 full, at
loads up to 53).

Root cause: not found. 20 runs here, the last 12 with diagnostics of the
agent's pane (processes, lock holder, screen, log), never failed again.
Ruled out in the code, also by a read of tmux-plugins-agy: a nested
stop-gate read lock, a look that holds the gate for long, a stop that
/proc does not show yet after wait4, a Ctrl-Z before the agent runs, and a
stop by SIGTSTP that does not take. A tmux or git child of the watcher
that the Ctrl-Z stops holds the stop up by its 2 s timeout at most.

User: "we already had backlog entry. so we either fix it now or kill it" (2026-12-13); with no cause found, the case is removed.
User: approved this entry and its check, and the merge: "yes" (2026-12-13)

Old test: tmux-agent/internal/contract/send_test.go — TestPromptNoRunningAgent's agent-c case (a Ctrl-Z stops the agent; send refuses the pane) is deleted: no cause found for its failure (this entry). The SIGTERM and SIGKILL cases stay; send's refusal of a stopped agent has no test now.

Failed before: `send_test.go:254: timed out after 10s waiting for the shell`

Checks:
- 3: `grep -c '"agent-c", sessionC' tmux-agent/internal/contract/send_test.go`
  prints `0` (it printed `1` before).
  pass, 2026-12-13, 5a40f56
  pass, 2026-12-13, a290c55

## Review

Review 1 (a290c55): no bugs shown; it judged the 6 changed old test files right and the deletion of the Ctrl-Z case right by its User: line.

## Notes

From BACKLOG.md:

- The contract run ends in a drain of 2.5 to 6.5 s with fewer than 8
  tests running: parallel subtests, which go test queues after every
  top-level test (`TestHandoffLog`'s "moved" cases twice, as subtests of
  a subtest), and `TestPromptNotSubmitted`'s two cases of 11 s each,
  which wait out send's receipt. Starting the tests that wait out a
  product timeout first, as top-level tests, would cut part of it.
  Measured 2026-12-04 with `scripts/test-gaps.sh` over the whole run.
