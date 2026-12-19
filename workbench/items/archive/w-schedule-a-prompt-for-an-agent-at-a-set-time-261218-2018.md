# w-schedule-a-prompt-for-an-agent-at-a-set-time-261218-2018 — schedule: a prompt for an agent at a set time

## Why

The user and their agents often agree on something to do later: "judge agy's
warming from 19 December", "clean up the old copies once 24 hours have
passed". Today the user has to remember it. tmux-agent gets a schedule of its
own: at the set time it gives the prompt to the agent it is for, also when
that agent was closed meanwhile.

User (2026-12-18):

- "we likely need to have again some the tmux agent level implementation, and
  then there will be adapters per agent. So that way there will be unified
  CLI comments for tmux agent, and under the hood they will use the necessary
  adapter to the specific agent."
- Agreed: no agent's own scheduling is used under the hood. tmux-agent owns
  the schedule and the clock; an adapter does only what differs per agent
  (start, resume, type the prompt), which mostly exists.
- "ok start agent to build scheduler", as the answer to two proposals, which
  stand unless the user says otherwise: one-time schedules first, and agents
  may schedule things themselves, with every schedule visible in the panel
  and removable by the user.

The shape the user saw:

    tmux-agent schedule add --at "tomorrow 10:00" --to proj-a "Check ..."
    tmux-agent schedule list | rm ID | run ID

- Clock: a small systemd user timer looks for due schedules. What came due
  while the machine was off or the user logged out runs once, at the next
  login.
- The agent is open: the prompt goes in as `send` types it, so it waits
  behind a draft, a dialog or a turn.
- The agent is closed: its session is resumed in a new window, then gets the
  prompt.
- A prompt that needs an approval shows the usual `?` and notifies.
- What agents are told: a short wait inside the session uses the agent's own
  timer; what must survive the session goes through `tmux-agent schedule`.

User (2026-12-19), on a schedule for a conversation or for a new agent: "both
should be possible depends on what I say in schedule task", "every agent
should be able to schedule to create a new agent or to basically create
schedule for some existing agent (including himself)".

User (2026-12-19), after the review: "why clear should fail it I didnt get";
"also recurring schedule should be possible as well I think"; "we need to make
sure that in UI it shows time when it will trigger at how much
days/hours/minutes left (like 1d 5h or 5h:45m or 25m)".

Out of scope: schedules that wait for an event (the next unlock).

Measured on 2026-12-18 in the agents' transcripts: Claude Code made 14 cron
jobs, all but two of them tests; the two were one-time clean-ups a day later.
agy made 231 timers, none repeating; those sampled were waits of 20 to 90 s.
Claude Code's jobs live in the session's memory and end with it.

Settle these before the code, and show the user the answer with the plan:

- What `--to` holds on to: a session goes on under a new id after a move or
  a `/clear`, and a window can be renamed or closed. Say what happens when
  neither is found at the due time; a prompt must never be lost in silence.
- Who installs the timer. Prefer that tmux-agent does it itself (it already
  talks to systemd for the boxes), so that dotfiles needs no change; else an
  `Outside:` line. The clock's process has no `$TMUX`, and the tmux server
  may not run yet.
- How a prompt that comes from a schedule is told apart from the user's own:
  the agent must be told who scheduled it and when, and that it is not the
  user's approval of anything. An agent must not give itself a "yes" later.
- Two looks at once must not deliver twice; a crash between the claim and
  the typing must not lose the prompt.
- What times `--at` takes. Keep it to a few forms; `list` shows the resolved
  local time.

The panel's change is a UI change: AGENTS.md asks for a live demo first. The
demo, and every test, runs on a private tmux server with its own state
folder, and never installs a timer into the user's systemd. Sessions and
windows of the user are not touched.

## Entries

The answers to the questions of the Why:

- `--to` holds on to the conversation (the agent and its session id), not to
  the window. The session is followed through a move, a move taken back, a
  `/clear` and agy's `/new`, and into any window it is resumed in. When its
  agent is closed at the due time, the conversation is resumed in a new
  window under its old name. When it cannot be resumed (its transcript or
  its folder is gone), nothing is given to another agent: the schedule stays
  in the list as failed, with the reason, and the user is notified.
- tmux-agent installs the timer itself: a service and a timer file in
  `$XDG_RUNTIME_DIR/systemd/user/`, gone at logout, written by `schedule add`
  and by `tmux-init`, stopped when no schedule is left. The timer has tmux
  run the look (`tmux -S SOCKET run-shell -b`), so the look has the tmux
  server's environment, and with no server nothing happens until tmux
  starts. Nothing changes in dotfiles.
- The prompt's first line says that it is scheduled, who set it and when,
  and that it approves nothing. It is in the text, not only in the hook's
  context, so whatever reads the transcript sees it.
- One look runs at a time (a lock). A schedule goes only when the agent's
  prompt hook saw it: until then each look tries again, and says so when it
  gives up.
- `--at` takes `HH:MM` (the next one), `tomorrow HH:MM`, `YYYY-MM-DD HH:MM`
  and `+30m`, `+24h`, `+3d`.

### feature: add, list and remove a schedule

What changes: `tmux-agent schedule add --at TIME [--to TARGET] [TEXT]` keeps
a one-time prompt for an agent, the caller's own by default;
`schedule list [--json]` shows each one with its local time, its agent, its
state and who set it; `schedule rm ID` removes it; `schedule run ID` gives it
now.

Checks:

- `tmux-agent schedule add --at "tomorrow 10:00" --to proj-a "Check it"`
  prints an id, and `tmux-agent schedule list` shows that id with tomorrow's
  date and 10:00, `proj-a` and `Check it`; after `schedule rm ID` the list is
  empty.
  Test: TestScheduleAddListRemove
- `schedule add --at` with each form above gives the time it names; a time
  that is past, or in any other form, ends with exit 2 and keeps nothing.
  Test: TestParseAt
  Test: TestScheduleAddListRemove
- `schedule add --to` a name that no agent has ends with exit 4 and keeps
  nothing.
  Test: TestScheduleAddListRemove

Failed before: each test of this item ran on the code before it, after the
code was written: `schedule ["add" ...]: exit 2, usage:`, and for the last
entry `the session's start does not tell "tmux-agent schedule add --at TIME"`.

Decision: a `--to` agent whose session cannot be resumed later (agy before
its first prompt, a `claude -p` run) is refused with exit 4.

### feature: the clock

What changes: a systemd user timer looks each minute while a schedule is
open.

Checks:

- `schedule add` writes the two unit files and starts the timer; `schedule
  rm` of the last one stops it; `tmux-init` starts it again when a schedule is
  open, and not when none is.
  Test: TestScheduleClock
- `systemd-analyze --user verify` on the two files prints nothing and exits
  0.
  Test: TestScheduleClock

Decision: with no tmux server nothing is given until tmux starts. With two
servers, the one that added a schedule or ran `tmux-init` last gives them.

### feature: the prompt reaches an open agent once

What changes: a due schedule is typed into its agent as `send` does, and
waits as `send` waits.

Checks:

- A due schedule's agent gets its text once, under a first line that names
  the schedule, who set it and when, and says that it approves nothing; the
  schedule is gone from the list.
  Test: TestScheduleOpenAgent
- Two looks started at once give the agent the prompt once.
  Test: TestScheduleOpenAgent
- With a draft in the agent's input box, the prompt waits, also past
  `@agent_prompt_hold`, and goes in once the box is empty.
  Test: TestScheduleBehindDraft
- A look killed between the claim and the typing: a later look gives the
  prompt.
  Test: TestScheduleLookKilled
- A schedule an agent sets says `set by agent NAME`, one set from the user's
  shell `set by the user`.
  Test: TestScheduleSetByAgent
  Test: TestScheduleOpenAgent

Decision: the first line also means that a schedule cannot run a command of
the input box (`/compact`, `!ls`): the agent gets it as text.

Decision: a prompt that did not arrive 3 times makes the schedule `failed`,
with a notification.

### feature: a closed agent is resumed for its prompt

What changes: the conversation is resumed in a new window, then gets the
prompt.

Checks:

- After the agent's window closed, a due schedule opens a window under the
  agent's old name that runs the same session, which gets the prompt once.
  Test: TestScheduleClosedAgent
- With the transcript gone, the look opens no window and sends a
  notification; `schedule list` shows the schedule as `failed` with the
  reason, and it stays until `rm` or `run`.
  Test: TestScheduleTranscriptGone
- On a tmux server younger than 2 minutes, a due schedule whose session does
  not run yet waits: a restore may bring the session back.
  Test: TestScheduleClosedAgent

### feature: a schedule follows its conversation

What changes: a session that goes on under a new id keeps its schedules.

Checks:

- After a `/clear`, a due schedule goes to the new session in the same pane.
  Test: TestScheduleFollowsClear
- After a move (auto-handoff) it goes to the new session, and after
  `handoff undo` to the old one again.
  Test: TestScheduleFollowsMove
- After agy's `/new`, a schedule due before the new chat's first prompt is
  that prompt: no second window opens for the old session. (Added after the
  plan: the answers above promised `/new`, and no check showed it.)
  Failed before: `the new chat got "" in session ""`
  Test: TestScheduleFollowsAgyNew
- After a `/clear` with no prompt after it, and the window closed, a due
  schedule resumes the conversation from before the `/clear`, which gets the
  prompt. (Added on 2026-12-19, at the user's word.)
  Test: TestScheduleClearedClosed

Decision: a `/resume` of another conversation by hand is not followed: the
schedule stays with the conversation it was set for.

### feature: a schedule starts a new agent

What changes: `schedule add --at TIME --start AGENT [--name NAME]
[--cwd DIR | --repo NAME] [TEXT]` keeps a prompt for an agent that starts at
that time in a window of its own. Added on 2026-12-19, at the user's word.

Checks:

- A due one opens one window with a new agent under NAME in DIR, which gets
  the text once, marked as any schedule's; the schedule is gone. The same for
  agy, whose session starts only at its first prompt.
  Test: TestScheduleStart
  Test: TestScheduleStartAgy
- An agent that names no folder gives its own.
  Test: TestScheduleStartByAgent
- A look killed once the window is open: a later look gives that agent the
  prompt and opens no second window.
  Test: TestScheduleStartKilled
- An unknown agent, or `--start` with `--to`, ends with exit 2; a folder or a
  repository that is not there with exit 4; nothing is kept.
  Test: TestScheduleStartRefused
- A folder gone at the due time makes the schedule `failed`, with a
  notification.
  Test: TestScheduleStartFolderGone
- `schedule list` and `pick-rows` show that the agent is new, and its folder.
  Test: TestScheduleStart

Decision: a new agent waits for the server's first 2 minutes too, as a
resumed one does.

### feature: a schedule repeats

What changes: `schedule add --at TIME --every N[m|h|d|w]|weekdays` gives its
prompt again and again, for a conversation or for a new agent, until `rm`.
Added on 2026-12-19, at the user's word.

Checks:

- Once its prompt arrived, the schedule stays with its next time: `--at 10:00
  --every 1d` gives each day's 10:00, also over a clock change; `weekdays`
  leaves out Saturday and Sunday; any other form ends with exit 2.
  Test: TestScheduleRepeats
  Test: TestNextRun
- Times missed while the machine was off give one prompt, not one each.
  Test: TestScheduleRepeats
- `schedule run ID` gives it now and leaves its times as they were.
  Test: TestScheduleRepeats
- With `--start`, the next prompt goes to the agent that the last one
  started while it runs, else to a new one.
  Test: TestScheduleRepeatsNew
- A prompt that did not arrive 3 times sends a notification, and the next
  time goes on.
  Test: TestScheduleRepeatMissed

Failed before: `schedule ["add" ... "--every" "1d" ...]: exit 2, usage:`, here
and for the time left.

Decision: a repeating schedule whose session or folder is gone stops as
`failed`, as any other does.

### feature: the time left

What changes: `schedule list` and the panel show how long it is until each
schedule. Added on 2026-12-19, at the user's word.

Checks:

- A schedule 29 hours ahead shows `1d 5h`, one 345 minutes ahead `5h 45m`, one
  25 minutes ahead `25m`, beside its time, in the list and the panel.
  Test: TestScheduleTimeLeft
- The open panel counts down by itself.
  Test: TestTimeLeft
- For the user to judge: how the row looks in the panel.
  User (2026-12-19): "Im not sure what did you show Ive seen nothing but I
  think you implemented it as we discussed so merge it". Not seen live.

### feature: closing an agent tells of its schedules

What changes: when an agent that has a schedule is closed, or ends, a
notification says so; the schedule stays.

User (2026-12-19): asked to check at a close for attached schedules, and to
remove them, as they would fail. They do not fail: the conversation reopens.
Offered to keep and tell, keep in silence, pause or remove, the user chose
"Keep it and tell me".

Checks:

- Closing the window of an agent with a schedule sends one notification with
  the agent's name, the time, the time left and the prompt; so does the
  agent's own exit. The schedule is still in the list. An agent without one
  sends none.
  Test: TestScheduleToldAtClose
- The agent resumed by hand before the time gets the prompt in its window; no
  second one opens.
  Test: TestScheduleToldAtClose

Failed before: `timed out after 10s waiting for the notification`

Decision: nothing is told when tmux itself ends (a reboot, a logout, `tmux
kill-server`), as the restore brings the agents back.

Decision: closing the agent that a repeating `--start` schedule opened tells
nothing: the next time starts a new one.

### feature: schedules in the panel

What changes: the panel lists the open schedules in a group of their own,
below the sessions, in both views: the time and the agent, and on the open
row the prompt. Enter goes to the agent's window, ctrl-x removes the
schedule.

Checks:

- `tmux-agent pick-rows` shows a `scheduled` group with a row for the
  schedule, and none without schedules.
  Test: TestSchedulePanel
- `tmux-agent kill` with that row's key removes the schedule.
  Test: TestSchedulePanel
- For the user to judge: how the group looks in the panel (live demo).
  User (2026-12-18, at the demo): "I like that its kind of separate group",
  and it stays below the sessions.

### feature: agents know of it

What changes: a session's start tells the agent `schedule`, and when to use
it instead of its own timer.

Checks:

- The context of a session's start holds the usage of `tmux-agent schedule`
  and the line that says which waits go there.
  Test: TestScheduleTold

## Review

Review 1, 2026-12-19, at c4b1824. No wrong change to an old test.

1. Real, fixed: a prompt held in a pane was typed into another conversation
   that the user resumed there. The watcher now gives it back, and the next
   look finds the schedule's own conversation.
   Failed before: `the other conversation got ["turn in B" "[scheduled prompt ...`
   The first fix still typed it while the pane was between the two
   conversations, seen under load: `heldStep = (true, <nil>), want typed false`
   Test: TestScheduleHeldStaysWithSession
   Test: TestHeldPromptOfSchedule
2. Real, fixed: a pane that kept a killed run's session hid the resumed one,
   so three looks opened three windows. Only panes where an agent runs count
   now, in `schedule list` and the panel too.
   Failed before: `schedule ["look"]: exit 1, ... the agent started another session`
   Test: TestScheduleKilledRun
3. Real, fixed: after a logout, `schedule rm` of the last failed schedule
   exited 1, as systemd no longer knew the timer. The real systemctl's exit
   5 for a unit it does not know now counts as stopped.
   Failed before: `schedule ["rm" ...]: exit 1, ... Unit tmux-agent-schedule.timer not loaded.`
   Test: TestScheduleRemoveNoClock
4. Edge, fixed at the user's word (2026-12-19): after a `/clear` with no
   prompt after it and the window closed, the schedule failed, as the new
   session was never written. It now resumes the one before the `/clear`.
   Failed before: `failed: its session could not be resumed: its transcript or its folder is gone`
   Test: TestScheduleClearedClosed
5. Edge, not worth a fix: an agent stopped with Ctrl-Z gets the prompt once
   it goes on; until then `schedule run` says that it is about to end.

## Notes
