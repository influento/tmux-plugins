# w-a-turn-that-asks-shows-whatever-jobs-run-261214-2153 — A turn that asks shows ?, whatever jobs run

## Why

If an agent's turn ends with a question for the user, the panel, the window
list and the status line show ?, even while its background jobs run. A
background job is not a fourth state: it can run while the agent works (●),
is free for input (✓) or asks (?), so it shows as a label on the panel row,
never as the flag. Seen on 2026-12-14: an agent asked "Do you approve these
rules and checks?" while an 8-hour capture loop of its own ran in a
background shell. The pane showed ⧗ "waiting on a task", and the user did
not see the question.

User: "why we cannot have both? ... if agents asks something on turn end
we have to display question mark" "is that icon for background job deserves
to be in status at all btw? ... background job in theory can be running in
all 3 states" (2026-12-14). The text mock of the panel, window list and
status line, the entries and their checks: "ok lgtm go on" (2026-12-14).

## Entries

### bug: a background job hides the turn's real state

What was wrong: a turn that ends while the agent awaits background work
(`Event.Awaits`) is flagged working with `Awaits` (⧗, "waiting on a task"),
and its asks are dropped. The pane shows ⧗ in the window list, the panel's
flag column and the status line counts, for as long as the job runs (hours
for a polling loop), and a question the turn asked never shows or
notifies.

Root cause: `tmux-agent/internal/agent/hook.go` (the turn's end, about line
870): with `ev.Awaits` the turn is held (`heldTasks`) and `optAsks` is set
to "", on the assumption that the job ends soon and the next turn carries
the asks.

What changes: the turn's end flags done, or needs-you with its asks, as a
turn with no job does, whatever jobs run. ⧗ leaves the flag, the window
list, the status line counts, and the panel's by-state view (its "Waiting
on a task" group goes; such agents are under Done or Needs you). The
panel's row gets a label on its second line, `⧗ N job` (`⧗ 1 job`, the
count of running jobs), in Yellow (#f9e2af), while the jobs run. Inside
tmux-agent a turn held by tasks stays as it is where nobody sees it (e.g.
`send --wait` and its answer).

Checks:

1. (test) A turn ends with no asks while one background job runs: the
   pane flags done, the status line counts it under ✓ and not under ⧗, and
   the panel row's second line has `⧗ 1 job`.
   `go test -race -run TestTurnEndWithJobShowsDone ./tmux-agent/internal/contract/` — pass, 2026-12-15, e534e79
2. (test) A turn ends with a Needs-you section while one background job
   runs: the pane flags needs-you with the reason `<n> asks: <first
   point>`, and it notifies.
   `go test -race -run TestTurnEndWithJobAsks ./tmux-agent/internal/contract/` — pass, 2026-12-15, e534e79
3. (test) The job ends and wakes the agent: the pane shows working. When
   that turn ends with no job left, the `⧗` label is gone.
   `go test -race -run TestTurnEndWithJobShowsDone ./tmux-agent/internal/contract/` — pass, 2026-12-15, e534e79
   It could not fail before: no label existed, and the wake flagged working then too.
4. (you judge) On a demo server, an agent with a background loop shows ✓,
   then ? when it asks, in the window list, the status line and the panel,
   with `⧗ 1 job` under its row in the panel.

Failed before:
- TestTurnEndWithJobShowsDone: `send_test.go:821: flag "working", mark "#[fg=#f9e2af]⧗ " after the placeholder; want done and ✓`
- TestTurnEndWithJobAsks: `send_test.go:861: flag "working" "waiting on a task", want needs-you "1 ask: Approve the rules"`

Old test: tmux-agent/internal/contract/send_test.go — TestTurnEndAwaitsMark (⧗ in Yellow, counted apart, no notification) is deleted; TestTurnEndWithJobShowsDone replaces it. TestSendWaitGetsAnswerAfterTasks expects done after the placeholder, not working. TestSendReachesTasksHeldAgent waits for the typed prompt and the working flag together: the pane is done before the claim, whose seen clears it a moment before the working flag.
Old test: tmux-agent/internal/contract/launcher_test.go — no test changes: the chat stub gets the cases `background asks`, `background slow` and `question`; `background` writes the same placeholder as before.
Old test: tmux-agent/internal/contract/close_test.go — "held by background tasks" and TestCloseDeadlineFromWake expect done, not working, with the hold `tasks`; the window still stays until the woken turn's end.
Old test: tmux-agent/internal/conformance/hooks_test.go — "only a shell" expects done "turn ended", not working "waiting on a task".
Old test: tmux-agent/internal/conformance/bash_test.go — "only a shell" is no known bash bug any more: claude-tmux flags it done, as the Go code now does.
Old test: tmux-agent/internal/agent/hook_test.go — TestTurnHeldByTasks: the held turn's end flags needs-you with its asks and notifies once, not working with no asks; `Awaits` is a count.
Old test: tmux-agent/internal/agent/promptheld_test.go — TestHeldPromptTypedWhileTasksHeld: while a send waits, the flag is the turn's own end, done, not working.
Old test: tmux-agent/internal/agent/watch_test.go — TestWatchKeepsTasksHold: the flag after the watcher's idle look is done (the turn's end), not working; the hold stays.
Old test: tmux-agent/internal/agent/claude/claude_test.go — `Awaits` is the count of running shells: the cases expect 1 and 0 for true and false; a case of two shells is added.
Old test: tmux-agent/internal/agent/agy/agy_test.go — TestStopAwaitsTasks compares `Awaits > 0` with its cases, as `Awaits` is a count.
Old test: tmux-agent/internal/attention/attention_test.go — TestMark loses the awaits argument and its ⧗ cases; TestRollUpAwaits (a window's ⧗) is deleted.
Old test: tmux-agent/internal/attention/pick_test.go — TestRenderAwaitsByState (the "Waiting on a task" group) is deleted.

Decision: the label says `⧗ 1 job`, and `⧗ 2 jobs` from two.
Decision: the held turn's own end notifies as any turn's end; the woken turn's end notifies again.
Decision: agy's Stop with `fullyIdle: false` whose transcript tells no running task counts as 1 job.
Decision: a move skipped while jobs hold the turn says `background jobs run`.

### feature: a question in plain prose counts as an ask

What changes: a turn's last message with no Needs-you section asks the
user when its last paragraph, outside code fences, ends with `?`. The pane
flags needs-you with that sentence as the reason. A Needs-you section, a
blocked tool call and `workbench summary` keep their own reasons and come
first.

Checks:

1. (test) A turn whose answer ends "Do you approve these rules and
   checks?" flags needs-you with that sentence as the reason.
   `go test -race -run 'TestTurnEndNeedsYou/prose_question' ./tmux-agent/internal/agent/` — pass, 2026-12-15, e534e79
2. (test) A turn whose answer's last paragraph has no `?` (a `?` only in
   an earlier paragraph or in a code fence) flags done.
   `go test -race -run 'TestTurnEndNeedsYou/question_' ./tmux-agent/internal/agent/` — pass, 2026-12-15, e534e79
   It passed before too, as no prose question counted then.
3. (you judge) On the same demo server, a stub agent that asks in prose
   while a background loop runs shows ? in the panel and the status line,
   and sends a notification.

Failed before:
- TestTurnEndNeedsYou/prose_question: `asks_test.go:192: flag = done "turn ended", want needs-you "Do you approve these rules and checks?"`
- TestTurnEndNeedsYou/prose_question_in_a_list: `asks_test.go:196: flag = done "turn ended", want needs-you "Merge?"`

User: "Answer text (Recommended)" (2026-12-15): a `send --wait` whose turn ends on a question in prose gets the answer text; only a Needs-you section, a blocked tool call or an item's summary ends the wait with exit 3. Test: TestSendWaitGetsProseQuestion.
Decision: a code fence is a paragraph that asks nothing, so a message that ends with one asks nothing; a list's last point is a paragraph of its own, and its last sentence is the reason (`Merge?`).
Decision: a Needs-you section, a blocked tool call and an item's summary come before a question in prose (TestTurnEndNeedsYou's `*_before_question` cases).

### bug: a long branch hides the jobs label

What was wrong: the panel's row showed its labels on line two with the branch first, cut to the row's width. An agent in a worktree with a long branch name showed `⎇ w-a-turn-that-asks-s…`, and `⧗ 1 job` after it was cut off: the user never saw it. Found in the demo of 2026-12-15 (the contract tests' stub runs outside git, so it has no branch label).

Root cause: `tmux-agent/internal/attention/panel.go` `shownLabels` sorted only the branch first; the jobs label went among the others, after it.

Checks:

1. (test) A row with a long branch label and the jobs label shows `⧗ 1 job` first on its second line, in its colour, then the branch.
   `go test -race -run TestJobsLabelFirst ./tmux-agent/internal/attention/` — pass, 2026-12-15, dc0bd67

Failed before:
- TestJobsLabelFirst: `pick_test.go:643: labels = "      \x1b[38;2;2;2;2m⎇ a-very-long-branch-name-for-a-…\x1b[0m", want them to start with "      \x1b[38;2;1;1;1m⧗ 1 job\x1b[0m"`

## Demo

User: "Can you just, like demo me how it should work ... And we just merge. So I won't test it myself." (2026-12-15)
The machine's headless guard refused a real Claude Code session on a private tmux server. The demo ran instead in the contract sandbox (a private tmux server, an attached client, the stub agent in a git worktree), at dc0bd67, and printed what the user sees:
- A turn ends while a job runs: flag done, window list `✓ agent-a`, status `✓ 1`, panel row `✓ ✳ agent-a` with `⧗ 1 job · ⎇ …` below, notification "agent-a is done: turn ended".
- The job's end wakes the agent: `● agent-a`, status `● 1`.
- The woken turn ends with no job: `✓`, the `⧗` label gone, a second done notification.
- A turn that ends on "Started it. Shall I go on?" while a job runs: flag needs-you "Shall I go on?", window list `? agent-a`, status `? 1`, panel `?` with `⧗ 1 job` below, notification "agent-a needs you: Shall I go on?".
The person checks (bug check 4, feature check 3) are taken by this demo, on the user's word; no real Claude Code ran.

## Review

Review 1 (865d8c2):
- Bug 1 (real): a one-line Needs-you section that ends with "?" was taken for a question in prose, so a `send --wait` got exit 0, not 3. Fixed in e534e79: a message with a Needs-you section is never a prose question. Guard: TestSendWaitStopsAtOneLineAsks (red first: `send --wait: exit 0, ""; want 3, waits on the user`).
- Bug 2 (real): with a job running, a turn whose other Stop hooks still ran (the go-gate) showed done at once, not working held by the hooks. Fixed in e534e79: the hooks hold the turn whatever jobs run, and every held turn's later end (the hooks', the nested runs', the sweep's) takes the jobs from the pane's jobs label, so the tasks hold follows. Guard: TestTurnWithJobHeldByOtherHooks (red first: `flag and hold = "done tasks" while the other hook runs, want "working hook"`).
- Bug 3 (real): a window marked to close, whose turn ended with asks while a job ran, closed when the user left the pane, killing the job. Fixed in e534e79: leaving the pane closes no window whose turn tasks hold. Guard: TestCloseAfterAsks/asks_while_a_job_runs (red first: `close_test.go:277: the window closed before the turn's end`).
- Old tests: all 13 files judged right.
- Not run by the reviewer: the checks that only a person can judge.
- The bug "a long branch hides the jobs label" came after the review (found in the demo); it had no review of its own.
- Outside the item: TestStartTimeout failed once in the full suite after the fixes (load average 42); a start/launcher race, added to BACKLOG.md.

## Notes
