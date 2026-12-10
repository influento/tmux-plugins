# w-tmux-agent-a-turn-stays-working-while-its-agent-aw-261210-1514 — tmux-agent: a turn stays working while its agent awaits a background task

## Why

An agent (agy, Claude Code) can end a turn with a placeholder ("running ts-gate, I will report back") while a background task runs, then wake itself when the task ends and give its real answer in a new turn. tmux-agent shows the pane done at the placeholder and notifies; `send --wait` returns the placeholder. The proj-a coordinator worked around it with 151 agy timers, 166 `tmux-agent read` polls and extra "report your result" prompts (agent-b ended 146 of 222 turns with a task running). One rule for every agent: the pane stays working until the agent is really done.

User: "Looks good to me. Ask also that agent to approve those. And yeah, you can start." (2026-12-10)
Advisor tmux-plugins-agy: "Approve. Both items are clean, consistent across agents, and well-checked." (2026-12-10)

## Entries

### feature: a turn held by the agent's background tasks (core, every agent)

What changes: an event at a turn end says whether the agent awaits a background task it will wake on (a bool on `agent.Event`, apart from `Subagents`: no ⑂N, no `subagents fill`). Such a turn end is not done: the pane gets a flag of its own, waiting on a task (not shown as working), held as `@agent_held tasks` (a third holder beside `hook` and runs). The flag sends no notification, and neither signals nor unsets a `send --wait`'s channel (`@attention_wait`): the wait goes on to the real answer. The next turn end with none ends the turn: done, with its notification, as today. A cancel (it wins over the hold), a prompt of the user's and the session end drop the hold, as the other holds. The watcher's idle look (agy's `runState`, Claude Code's status file) does not end a turn held by tasks. The held end sends no done notification and carries no interim asks.

Checks:
- Command: `go test -race -run TestTurnHeldByTasks ./tmux-agent/internal/agent/` — prints `ok`
  pass, 2026-12-10, 9f1638c
- Command: `go test -race -run TestCanceledTurnNotHeldByTasks ./tmux-agent/internal/agent/` — prints `ok`
  pass, 2026-12-10, 9f1638c
- Command: `go test -race -run TestWatchKeepsTasksHold ./tmux-agent/internal/agent/` — prints `ok`
  pass, 2026-12-10, 9f1638c
- Command: `go test -race -run TestSendWaitGetsAnswerAfterTasks ./tmux-agent/internal/contract/` — prints `ok`: `send --wait` prints the later turn's answer, not the placeholder
  pass, 2026-12-10, 9f1638c

Failed before:
- TestTurnHeldByTasks, TestCanceledTurnNotHeldByTasks, TestWatchKeepsTasksHold: `hook_test.go:201:30: unknown field Awaits in struct literal of type Event`
- TestSendWaitGetsAnswerAfterTasks: `send_test.go:738: send --wait: exit 0, "placeholder", ""; want 0 and "answer 1"`
- TestSendReachesTasksHeldAgent: `send_test.go:754: timed out after 5s waiting for the prompt typed in`
- TestSendWaitOwnsTasksHeldAgent: `send_test.go:774: the second send: exit 6, "tmux-agent send: agent-a started no turn (no receipt in 10s) …"; want 0 and held`
- TestStopAwaitsTasks, its case "not fully idle beside a recurring schedule": `agy_test.go:379: Kind turn-end, Awaits true; want a turn end, Awaits false`
- TestTurnEndAwaitsMark: `send_test.go:799: mark "#[fg=#89b4fa]● " after the placeholder, want ⧗ in Yellow`
- TestHeldPromptTypedWhileTasksHeld: `promptheld_test.go:157: heldStep typed = false (heldNext=59m59.985577059s); want the held prompt typed into a turn held by tasks`
- Command: `go test -race -run TestSendReachesTasksHeldAgent ./tmux-agent/internal/contract/` — prints `ok`: a send to an agent whose turn only a background shell holds is typed in, not held, and the pane stays working
  pass, 2026-12-10, 9f1638c
- Command: `go test -race -run TestHeldPromptTypedWhileTasksHeld ./tmux-agent/internal/agent/` — prints `ok`: a prompt held while the agent worked is typed once the turn is held only by tasks
  pass, 2026-12-10, 9f1638c
- Command: `go test -race -run TestSendWaitOwnsTasksHeldAgent ./tmux-agent/internal/contract/` — prints `ok`: while a `send --wait` waits on a turn held by tasks, a second send is held, and the first gets the answer of the turn the tasks' end wakes
  pass, 2026-12-10, 9f1638c
- Command: `go test -race -run TestTurnEndAwaitsMark ./tmux-agent/internal/contract/` — prints `ok`: a turn end with a running background shell gives the pane `@attention_mark` ⧗ in Yellow and `@attention_awaits` 1, the status counts `⧗ 1` and no working, notify-send gets no call, and a `send --wait`'s channel stays; the turn the shell's end wakes flags done (✓) and notifies once
  pass, 2026-12-10, 9f1638c
- Person: the panel shows a pane with a running dev server under "Waiting on a task" with ⧗ in Yellow, in the by-state view and in the tree (live demo)
- Person: an agy pane runs a 60 s background task and reports back. The panel shows it working until the report, and a `send --wait` from another agent prints the report, not the placeholder.
User: (2026-12-10) "Skip the demo" — the guard blocks stand-in agent windows named claude on a demo server; the user judges ⧗ on their real panes.
User: (2026-12-10, through tmux-plugins) "yeah go on. approve and review with tmux-plugins-agy if all good" — approves the mark as proposed (⧗, Yellow #f9e2af, "waiting on a task", own count after working, working + waiting → ● in a window, own by-state group after Working), the checks TestTurnEndAwaitsMark and TestSendWaitOwnsTasksHeldAgent, and a second review.

User: dev server, through tmux-plugins: "Own mark, not working": a turn held only by background tasks (Claude Code's shells, agy's non-daemon tasks alike) shows a flag of its own, e.g. "⧗ waiting on a task", with no done notification at the held end; another agent's send --wait still waits for the real answer, and prompts still go in as decided; the real end flags done and notifies as today. This changes what entry 1 is for, approved in this answer (2026-12-10)
User: "approve" (2026-12-10): the waiting mark as proposed (a working flag with `@attention_awaits`, as done with `@attention_failed`): glyph ⧗, reason "waiting on a task", colour Yellow #f9e2af, its own status count after working and before failed, ranked after working for the window's mark, its own group "Waiting on a task" between Working and Done in the by-state view; and the check TestTurnEndAwaitsMark
User: "Approve both" for TestSendReachesTasksHeldAgent and TestHeldPromptTypedWhileTasksHeld (2026-12-10)
User: review finding 1, through tmux-plugins: "Yes, reachable" (option A: while a turn is held only by background tasks, send and held prompts type in as for an idle agent, for Claude Code and agy alike; the panel still shows working; a send --wait still waits until the agent is really done) (2026-12-10)

Decision: while a turn is held only by background tasks, `send` and held prompts type in as for an idle agent; the panel still shows working, and a `send --wait` waits until the agent is really done. Only while no `send --wait` waits on the turn (`@attention_wait` empty): a second sender's claim would take the first's channel, and the first would get the placeholder (advisor tmux-plugins-agy, through tmux-plugins, 2026-12-10).
Decision: the warm ping and the move still skip a session whose turn background tasks hold (the user's answer did not cover them).
Decision: the prompt that wakes a held turn (Claude Code's `<task-notification>`, agy's turn again with its last prompt) is no receipt: a prompt that send typed meanwhile waits for its own, and is not taken for a draft that joined it. A send whose claim gets no receipt leaves a held turn's working flag. A prompt typed into a turn held by tasks begins a turn: until the agent takes it (`@agent_prompt_sent`), the next send finds the agent busy, and after it the prompt's hook drops the hold (advisor tmux-plugins-agy, 2026-12-10).

### feature: agy tells the non-daemon background tasks it awaits

What changes: a Stop that leaves running background tasks that are not daemons (`IsDaemon: true`) counts as awaiting, from Stop's `fullyIdle`, with the transcript as the fallback. Before the code, capture real Stop payloads in an isolated probe (a `mktemp -d` git repo with `.agents/hooks.json`, `agy -p` on flash_lite, one non-daemon and one daemon task): whether `fullyIdle: false` is emitted, and whether daemons count.

Checks:
- Command: `go test -race -run TestStopAwaitsTasks ./tmux-agent/internal/agent/agy/` — prints `ok`
  pass, 2026-12-10, 9f1638c

Decision: daemon tasks (dev servers, watchers, standing timers) do not hold a turn.
Decision: a recurring `schedule` (CronExpression) that is no daemon does not hold a turn: it never ends, and wakes the agent at each tick. A one-shot timer (DurationSeconds) does. (Advisor tmux-plugins-agy, through tmux-plugins, 2026-12-10.)

Probe (2026-12-10, agy in a `mktemp -d` git repo, `.agents/hooks.json` dumping each hook's payload, `agy -p` on Gemini 4 Neon (Low): this agy lists no flash_lite model):
- A non-daemon task (`sleep 40`, `IsDaemon: false`): the placeholder's Stop has `fullyIdle: false`; at the task's end agy wakes the agent (PreInvocation `invocationNum: 0`, `lastUserInput` the old prompt), and that turn's Stop has `fullyIdle: true`. The `-p` run waits for it ("root agent idle; waiting for 1 background task(s) to finish").
- A daemon task (`IsDaemon: true`): Stop has `fullyIdle: true`; `-p` exits and kills the daemon. Daemons do not count in `fullyIdle`.
- A recurring `schedule` (`CronExpression: "*/1 * * * *"`, `IsDaemon: false`), second probe the same way: every Stop has `fullyIdle: false`, the placeholder's and each tick's (a `SYSTEM_MESSAGE` from the task, `content=<prompt> (iteration 1)`); `-p` waits until its print timeout, then kills the task. So `fullyIdle` alone would hold the turn for good: when it is false and the transcript's running tasks are only recurring schedules, the turn does not await.
- The transcript: the `run_command` call carries `IsDaemon` (a JSON bool in `transcript_full.jsonl`, the file hooks name; the string `"false"` in `transcript.jsonl`); a `GENERIC` step says `Tool is running as a background task with task id: <id>`; its end is a `SYSTEM_MESSAGE` with `Task id "<id>" finished`.
- Real transcripts (2026-12-10, read only): agy writes one result step per tool call of an answer, in the calls' order (a turn of `read_file` ×3 and `run_command`). A `manage_task` kill's result is `Task "<id>" cancelled.`. A one-shot timer fires as a `SYSTEM_MESSAGE` `sender=<id>` with its prompt as content, and a cron's tick the same way; only a command's end says `Task id "<id>" finished`.
- Third probe (same isolated setup, a 20 s non-daemon task): at a typed prompt's PreInvocation (`invocationNum: 0`) the transcript's last step is that prompt's `USER_INPUT`; at the wake's PreInvocation (also `invocationNum: 0`, `lastUserInput` the old prompt) it is still the placeholder's `PLANNER_RESPONSE`, as agy writes the task's end message after the hook. The adapter marks such a wake Delivered.
Decision: the end of an agy task is read only from the texts seen in real transcripts (a command's `finished`, a timer's first message, a kill's `cancelled.`). An end said in other words (a still-running notice was claimed, none was seen) keeps a task running in the transcript's count; that count decides only when `fullyIdle` is missing, or false beside a recurring schedule.

### feature: Claude Code's running background shells hold its turn

What changes: a Stop whose `background_tasks` lists running shells (not Monitor) counts as awaiting. This replaces the rule that background shells never count.

Checks:
- Command: `go test -race -run TestStopAwaitsShells ./tmux-agent/internal/agent/claude/` — prints `ok`
  pass, 2026-12-10, 9f1638c

Old test: tmux-agent/internal/agent/claude/claude_test.go — the case "stop with subagents" lists a running shell beside the subagents; it now expects `Awaits` too, as a running shell awaits.
Old test: tmux-agent/internal/conformance/hooks_test.go — the case "only a shell" expected done; it now expects working with the reason "waiting on a task" (the awaiting flag), as a running shell holds the turn. The bash script (claude-tmux) flags every Stop done (the old expectation passed on it), so the case is a known bash bug in bash_test.go.
Old test: tmux-agent/internal/attention/attention_test.go — TestMark passes Mark's new awaits argument (false for the old cases, whose results stay) and adds the awaiting cases.
Old test: tmux-agent/internal/conformance/bash_test.go — the bash driver's known bugs add "only a shell" and name the background shell in the reason, as the case's expectation changed above.

Finding (2026-12-10, a real Claude Code 2.1.341 Stop payload, taken by tmux-plugins in its own session with a temporary hook): `background_tasks` entries are `{"id","type","status","description","command"}`; a Monitor is `"type": "monitor"`, a background Bash `"type": "shell"`, both `"status": "running"` while they run. Counting only a running `shell` leaves a Monitor out; the test's `monitor` case has the real entry's fields.

Finding (2026-12-10, tmux-plugins in its own Claude Code 2.1.341 session): a background shell's end starts a new turn (a `<task-notification>` prompt), and that turn ends with a Stop, so the hold ends.

Decision: a dev server started as a Claude Code background shell holds the turn, shown with the waiting-on-a-task flag, never working, until it exits, or the user prompts or cancels (the user's answer on 2026-12-10, after their complaint of 2026-11-23 in b-a-held-turn-stays-working-while-the-agent-s-backgr-261123-1714) (5 days of transcripts: 67 of 75 background shells ended by themselves; the 8 others were until-loops and a release, none a dev server).

## Review

Review 1 (2c516ac):
- Finding 1 (real): `send` to an idle Claude Code agent whose turn is held by a running background shell (a dev server) holds the prompt until the shell exits, and drops it after 1h; warm pings and moves skip the session too. Reproduced on the branch (`send` exit 0, "held"; `@agent_held tasks`, `@agent_prompt_held 1`). The approved entries ask for the hold, not for this. The user chose A: fixed in 9c961e7 (send and held prompts type into a turn held only by tasks; the prompt that wakes the turn is no receipt, so a typed prompt is not taken for a joined draft, which the new contract test showed with exit 6 first; a release without receipt keeps the held turn's flag). Warm pings and moves left as they are (Decision).
- Old tests: all 8 changed files judged right.
- Not run (edge): with the real Claude Code, whether a background shell's end wakes the agent and sends a later Stop (since shown: it does, see entry 3's finding), and what a task the user kills from the agent's UI sends (still not shown). If either sends no later Stop, the pane stays working until the user prompts.

Review 2 (7bc5fc8), with the advisor tmux-plugins-agy's review of f0d8449 (the user's word):
- Bug 1 (real; the advisor's 1, 2 and 4): agy's transcript reader kept fired one-shot timers and cancelled tasks running, and paired each task with the next task call of the answer, not its own: a command done in place beside a recurring schedule gave the schedule a command's kind. Beside a recurring schedule, every turn end stayed ⧗. Shown on the user's real transcript cut at a cron tick: 14 tasks counted as awaited, all fired timers. Fixed: a result step pairs with the tool call at its position; a timer ends at its first message, any task at a kill's `cancelled.`, a command only at `finished`; the transcript is read only when `fullyIdle` is false or missing. Guards: TestStopAwaitsTasks' cases "a command done in place …", "a fired timer …", "a cancelled task beside a recurring schedule" (each red first: `Awaits true; want … Awaits false`). On the real transcript now 0 awaited, 1 watcher.
- Bug 2 (real; the advisor's 3): a send of the text the agent took last, into a turn held by tasks, exited 6: the core took any prompt with the last receipt's key as agy's wake. Fixed: agy marks its wake Delivered (the third probe above), and the core takes only a Delivered prompt as the wake. Guards: TestSendSameTextToTasksHeldAgent (red first: `send 3 "status": exit 6 … no receipt in 10s`), TestPreInvocationWake (red first: `Delivered false, want true`).
- Old tests: all 11 changed files judged right.

Final message (2026-12-10): the user answered "go on" to "run the agy check; merge?": merged; the agy person check was not run by the user.

## Notes
