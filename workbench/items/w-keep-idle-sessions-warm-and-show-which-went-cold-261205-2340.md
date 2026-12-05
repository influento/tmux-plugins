# w-keep-idle-sessions-warm-and-show-which-went-cold-261205-2340 — keep idle sessions warm, and show which went cold

## Why

An idle agent session the user comes back to still has its prompt cache
warm, and the panel shows at a glance which sessions are warm and which
went cold, and why. Today a session that went cold without a ping and one
that is warm on its own both show nothing.

The floor for warming, from the user's last 30 days (777 idle stretches
over an hour of interactive sessions, Opus 5.5 list prices, a ping every
57 min for up to 24 h against one rewrite of the context): warming saved
per stretch +$0.24 at 200k+, +$0.25 at 120–200k, +$0.14 at 80–120k, +$0.03
at 60–80k, −$0.12 at 40–60k. The loss below 60k comes only from sessions
never come back to (45% of all stretches, closed sessions included, which
are never pinged); for a session the user comes back to within 24 h,
warming costs less at every size (break-even after about 35 h).

User (2026-12-06): "it seems like keeping warm 40k also make sense"; "yeah
agree on those" (the Why and the three entries with their checks).

## Entries

### bug: a resumed session is not kept warm until its next turn ends

What was wrong: a session resumed while its cache is still warm (a restart
onto a new launcher, a tmux-revive restore) gets no ping and goes cold.
Seen 2026-12-06: coordinator (169k context) after its restart onto
v0.3.60.

Root cause: only a real turn's end arms a pane (`arm`), and the end of the
run before the resume clears the arm.

Escaped from: w-context-per-adapter-warm-compact-or-handoff-261205-0241

Checks:

- `make test-run PKGS=./tmux-agent/internal/contract`: a new test passes
  in which a resumed stub session, its last model call 10 min before the
  resume, gets `Reply with only: ok` typed at its fire time with no new
  turn.

### feature: warming has its own floor, 40k

What changes: an agent that keeps warm pings an idle session of at least
`@agent_warm_min_tokens` (40000) tokens of context; a move keeps
`@agent_handoff_min_tokens` (120000).

Checks:

- A new test passes in which an idle 45k session of an agent that keeps
  warm gets a ping at its fire time.
- A new test passes in which an idle 35k session of such an agent is
  skipped with `context 35000 under 40000 tokens`.

### feature: the panel shows every idle agent's cache state

What changes: no idle agent's cache state is left blank. Proposed look:
`♨` for every warm idle session, in its first hour too; `cold · <why>` in
Red (#f38ba8) once its cache expired, the why from the skip or stop (for
example `cold · on screen`, `cold · under 40k`, `cold · 24h over`). A live
demo settles the look before any layout question.

Checks:

- `make test-run PKGS=./tmux-agent/internal/attention`: a new test passes
  in which an idle agent in its first hour shows `♨` on its row's second
  line, and one whose cache expired without a ping shows `cold · <why>`.
- The user, in the live demo: warm and cold sessions are told apart at a
  glance.

## Review

## Notes
