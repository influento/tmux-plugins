# f-auto-handoff-hand-an-idle-claude-session-off-befor-261129-1453 — auto-handoff: hand an idle claude session off before its cache goes cold

Starts after f-agents-that-start-agents-recognised-owned-flagged-261129-0106
merges (both change the watcher and the prompt claim). Its check is written
from the findings of spike
s-claude-code-across-clear-messages-crons-subagents-261129-1448.

## Why

A Claude Code session that sits idle past its prompt cache's TTL is woken
on a cold cache and re-reads its whole context uncached (about $2 on Opus at
250k). Claude Code's own idle compaction is refused silently near the usage
limit. The auditor's spec (outside this repo)
and its prototype show that a handoff typed into the idle pane while the
cache is warm costs about $0.08, and the cleared session starts small.
Reviewed with the user on 2026-11-29; what was agreed:

- Off by default: `@agent_handoff` on or off, globally, and per pane to opt
  out. Lives in the watcher, behind the Claude adapter.
- Idle trigger: the cache goes cold at the last main-agent model call's
  time plus its TTL (1 h or 5 min, from the transcript's `cache_creation`).
  The watcher fires `@agent_handoff_lead` before that. A cache already cold
  (a suspend, a 5 min TTL) is a skip.
- Near-full trigger: at a turn end with the context share at or above
  `@agent_handoff_full` (90 %), hand off once no focused client shows the
  pane, or at the idle deadline.
- The panel shows the time left to an armed pane's handoff (`↻ 12m`).
- Skips (the session goes cold as today): the pane not idle, a draft in the
  input box, a key in the last seconds, context under
  `@agent_handoff_min_tokens` (120k), a background shell, Monitor,
  subagent or nested run; crons and wakeups only if the spike shows that
  `/clear` drops them.
- The handoff turn types `@agent_handoff_prompt` (`/handoff`). The skill
  (workshop-handoff's) answers with one block between a line `~~~handoff`
  and a line `~~~` as the turn's last message, and writes no file. The
  answer is read from the transcript. Zero or several blocks, an empty one,
  `@agent_handoff_timeout` (5 min), a permission ask, or a tool that changes
  state (Edit, Write, NotebookEdit, SendMessage, Agent, CronCreate,
  CronDelete, TaskStop) stop the cycle with no `/clear`. Bash and read-only
  tools are allowed.
- A handoff's files live in one folder per session that both modes share
  (auto, and `/handoff` typed by the user, where the skill copies):
  `~/.local/state/handoff/<old session id>/` (0700/0600). tmux-agent types
  `/handoff auto` (the default of `@agent_handoff_prompt`; with `auto` the
  skill copies nothing), saves the block there as `handoff.md` with a
  header (old session id, transcript path, cwd, pane, time, the uuids of
  the prompt and the answer), and copies the sources of the block's
  `Drafts:` line and each other path in the block that lies under the
  session's scratchpad: regular files only, no links, with a cap per file
  and in total. tmux-agent computes each kept path itself, never from the
  block, and rewrites the paths in the saved block.
- `/clear` only if no turn started since the handoff turn ended (the done
  flag's time as the mark, under the pane lock), typed right after the
  block is read; confirmed by SessionStart `source: clear` on the pane,
  else a needs-you flag. If a turn started in between (a background job's
  notice starts one by itself), no `/clear`: the saved handoff is stale
  and never delivered, also not at a later `/clear` the user types; the
  next turn end arms a fresh cycle.
- Delivery is reactive: nothing is typed after `/clear`. The new session
  gets the handoff as SessionStart `additionalContext` from a hook command
  of its own (`tmux-agent hook` prints nothing). An entry in the old
  transcript after the answer adds "a turn arrived after this handoff; read
  the last entries of <old transcript>".
- The handoff turn's own end arms nothing; after a skip or a stop nothing
  re-arms until a real new turn.
- Log each cycle; the panel's label shows done and stopped cycles only.
- `tmux-agent handoff undo [PANE]` ends the new session and revives the old
  one through the adapter's resume (`tmux-agent revive`).
- Measured once in a scratch pane on Opus at about 250k in a real project's
  folder: the handoff turn's cache read, and ts-gate's Stop hook a no-op.
  Turning it on for a project is the user's decision.

## Check

<written after the spike's findings, agreed with the user>

## Proof

### Agreement on the Why

- 2026-11-29, on the spec review: "1. can we proactively know when cache will get invalidated so we get handoff it in time? ... if we already late and cache is cold there is no reason for it. Until.. Maybe we also should force it on turn end if there are less than 10% of context left for session become autocompact. 2. Agree 3. Yeah I agree. so no handoff on handoff. ... 4. I likely agree. 5. Whatsd the problem with pending cron/scheduled wakeup? ... 6. Make it holistic overall I agree. 7. ok I guiess 8. I agree 9. ... have a wrapper overall on commands which would route it to proper command under the hood is a good think likely ... 10. ok I guess. Im ok with tests."
- 2026-11-29, on the order and the near-full trigger: "After it merges (Recommended)"; "Yes, in this item (Recommended)".
- 2026-11-29, on the countdown and near-full waiting until the user leaves the pane, crons carried by the handoff, undo through revive: "1. I agree 2. good 3. yeah 4. cool".
- 2026-11-29, on workshop-handoff's findings (copy every scratchpad path in the block; a turn before /clear makes the handoff stale, never delivered, next turn end re-arms): "Accept both (Recommended)".
- 2026-11-29, on where a handoff's files live, now that a typed /handoff also copies drafts: "~/.local/state/handoff/<id>/ (Recommended)".
