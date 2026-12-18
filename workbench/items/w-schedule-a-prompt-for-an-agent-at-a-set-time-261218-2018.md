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

Out of scope: repeating schedules (`--every`) and a new agent started per run
(`--start`); they stay in the backlog. Choose a stored form that they can
join without a second way to do it. Schedules that wait for an event (the
next unlock) are out too.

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

<one '### <bug|feature|spike>: <title>' for each thing that the work does, with the lines of its kind>

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

## Notes
