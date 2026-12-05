# w-context-per-adapter-warm-compact-or-handoff-261205-0241 — Context per adapter: warm, compact or handoff

## Why

An agent's session keeps its context as long as it can, at the lowest
cost, chosen per adapter, as the spike
w-idle-sessions-warm-vs-handoff-vs-compact-261204-1303 found: an idle
session is kept warm (its prompt cache renewed) instead of being handed
off; only at the compaction threshold (a context share of about 90–95%)
does it compact, with the adapter's own compaction where it has one
(Claude Code's `/compact`), and a handoff only for an agent without one or
where it cannot run.

User (2026-12-05): "lets do that"; keep warm instead of compact until the
threshold. The Why, the entries and their checks wait for the user's
approval.

## Entries

<one '### <bug|feature|spike>: <title>' for each thing that the work does, with the lines of its kind>

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

## Notes

From the backlog (the user, 2026-12-05: "for tmux-agents we need to have
some layer over compactions. so for each agent we use separate thing. like
adapter. and for claude we use built in compact. so maybe for some other
agent we will use handoff"; "ye make it an item"):

- Auto-handoff becomes a layer over what each agent does with an idle or
  full session, chosen by its adapter.
- Claude Code: keep an idle session warm (rewound pings up to a cap, about
  a day) instead of a move, and use its built-in `/compact` when full.
- The handoff stays for an agent without its own compaction, or when
  `/compact` can't run (workshop's rewritten handoff skill).
- Found in w-idle-sessions-warm-vs-handoff-vs-compact-261204-1303:
  - warm is the cheapest for an idle session and works on Opus;
  - the rewritten handoff skill is on par with `/compact` (8 moves: live
    86% vs 79%, same wrong answers, about 4 points of noise), at about
    the same cost.
- Open:
  - does a scripted keepalive ping fit the consumer terms;
  - does a PreCompact hook fire for each `/compact`.
- The user's ban (2026-12-04): no headless or scripted Claude session in
  any form. Checks that need a real Claude Code run are the user's to run
  by hand, or through tmux-agent's own launcher.
