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
  pass 2026-12-06, 7cb03ae

Failed before: `keep_test.go:183: timed out after 10s waiting for the line Reply with only: ok`
Old test: tmux-agent/internal/contract/launcher_test.go — the stub agent's SessionStart source comes from `STUB_SOURCE`, `startup` by default, so a test can start it as a resume.

### feature: warming has its own floor, 40k

What changes: an agent that keeps warm pings an idle session of at least
`@agent_warm_min_tokens` (40000) tokens of context; a move keeps
`@agent_handoff_min_tokens` (120000).

Checks:

- A new test passes in which an idle 45k session of an agent that keeps
  warm gets a ping at its fire time.
  pass 2026-12-06, 7cb03ae
- A new test passes in which an idle 35k session of such an agent is
  skipped with `context 35000 under 40000 tokens`.
  pass 2026-12-06, 7cb03ae

Failed before: `keep_test.go:197: timed out after 10s waiting for the line Reply with only: ok`; `keep_test.go:203: timed out after 10s waiting for the log to say handoff %0: skipped: context 35000 under 40000 tokens`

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
  pass 2026-12-06, 7cb03ae
- The user, in the live demo: warm and cold sessions are told apart at a
  glance.
  User (2026-12-06): "Yes, keep this look" (♨ with its age while warm; Red `cold · why` once the cache expired).

Failed before: `warm_test.go:45: warm in its first hour: "", want ♨  10m`; `warm_test.go:48: gone cold: "", want "\x1b[38;2;243;139;168mcold · on screen"`
Old test: tmux-agent/internal/attention/pick_test.go — TestRowWarm expected `♨  cold` for a session kept warm no more; it expects `cold`, and `cold · 24h over` with a why: a cold session shows cold and why, no ♨.
Decision: the watcher keeps `@agent_warm` for every idle agent with a `Handoffer`, auto-handoff on or not; with it off the why is `off`. A session whose why nobody wrote (a stopped move, a cold resume) shows `cold` alone.

## Review

Review 1 (c932da2):

- Real, fixed: a restart counted `@agent_warm_for` again from the last ping (armResumed took the last call, the ping's, for the turn's end). The session record now keeps the last real turn's end (`turn_ended`), and a resume takes it. Guard: `TestWarmResumedKeepsWarmFor`; failed before: `keep_test.go:248: timed out after 10s waiting for the log to say handoff %0: skipped: kept warm for 1h0m0s`.
- Real, fixed: `handoff undo` armed the pane, and the old session moved again with no new turn. A resume that undoes a move no longer arms. Guard: `TestHandoffUndoDisarmed`; failed before: `keep_test.go:271: @agent_move = ".../move.json", want ""`.
- Edge, fixed: at the default 24h the cold reason read `1d over`, not the approved `24h over`. It now shows the window as the option writes it (`warmForShown`, unit test `TestWarmForShown`).

User (2026-12-06), on the merge: "yes"

## Notes
