# w-a-warm-ping-goes-on-while-background-jobs-run-261215-0853 — a warm ping goes on while background jobs run

## Why

An idle session that runs a background job stays warm. A background job tells nothing about when the agent wakes: it can run for hours without a message. While it runs, the cache must not go cold for want of a warm ping.

## Entries

### bug: a background job keeps the warm ping from firing

What was wrong: an idle Claude Code session whose background shell ran (a 14 h night watcher) got no warm ping; the watcher skipped it with `a background shell runs`, `@agent_warm` why `busy`, and the cache went cold 3 min later. The shell's end woke the agent 8 h later on a cold cache (about 226k tokens re-read).

Root cause: (to confirm with the bugfix skill) warm pings and moves share `Env.hindrance` (`tmux-agent/internal/agent/handoff.go`); its `BackgroundWork` case (`a background shell runs`) and its `tasksHeld` case (`background jobs run`) skip a ping too, though only a move needs them: a job cannot follow the agent to a new session, but a ping stays in the session. Open question for a check on the real Claude Code: does the ping's `/rewind` disturb a running background shell or its task notification?

Checks: (to propose to the user)

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

## Notes
