# w-tmux-agent-agy-sessions-in-token-reports-and-agy-s-261210-1745 — tmux-agent: agy sessions in token reports, and agy's item-summary flag

## Why

Token reports must count agy sessions the way they count Claude sessions,
by folder and by title, so the spend of agy and Claude agents can be
compared per project. An agy agent that runs `workbench summary` must flag
its pane "needs you", as a Claude agent does. Found in the token analysis
of the agents of proj-a (agent-a, agent-b, agent-c, agent-d).

User: "approve with tmux-plugins-agy and if all good start it" (2026-12-10).
tmux-plugins-agy found the Why and entries sound, and added the
`<ADDITIONAL_METADATA>` check of the first entry and the subagents entry.

## Entries

### bug: agy sessions show title `?` in token reports

What was wrong: `tmux-agent tokens` shows `?` as the title of every agy
session.
Root cause: agy wraps every prompt in `<USER_REQUEST>…</USER_REQUEST>`,
often followed by `<ADDITIONAL_METADATA>…</ADDITIONAL_METADATA>`, and
`agy/title.go` skips any prompt that starts with `<`.
Checks:
- Given a transcript whose first USER_EXPLICIT prompt is
  `<USER_REQUEST>\nfix the gate\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nThe current local time is: 2026-12-10T02:01:23+02:00.\n</ADDITIONAL_METADATA>`,
  the title is `fix the gate`.
  pass 2026-12-10 4f27f4c
- A wrapped slash command (`/compact` inside `<USER_REQUEST>`) gives no
  title.
  pass 2026-12-10 4f27f4c
Failed before: `Title = ("", false), want ("fix the gate", false)`
Decision: the wrapped slash-command check passed before the change too: it
guards the unwrap, which must still skip a command.
Tests: `agy/transcript_test.go` `TestTitleWrapped`.

### bug: `tokens --path` leaves out every agy session

What was wrong: `tmux-agent tokens --path FOLDER` lists no agy session.
Root cause: agy's transcript has no folder, so the tally's `Cwd` is empty,
and `tally/attribute.go` filters only on it. The session record holds the
folder.
Checks:
- On the user's data, `tmux-agent tokens --by session --since 2d --path
  ~/dev/projects/proj-a` lists sess-1 (agent-a), sess-2 (agent-b)
  and sess-3 (agent-c) next to sess-4 (agent-d), each with a title, the
  tallies written before the fix included.
  pass 2026-12-10 4f27f4c
Failed before: the report listed only `sess-4 proj-a · title-a`.
Decision: agy's tallies have their own reader version (one past the
generic one), so a tally read before the fix is read again once. Until a
release has this, the installed tmux-agent reads them again too, and writes
them back without folder and title; each build's pass reads them again.
Tests: `cli/tokens_agy_test.go` `TestTokensAgySession` (a new session, and
a tally written before the fix).

### bug: "item summary waits for you" never fires for agy

What was wrong: an agy turn that ran `workbench summary` flags the pane
done, not needs-you.
Root cause: `agy/command.go` decodes tool args as `map[string]string`;
`transcript_full.jsonl`, the transcript agy's hooks name, writes
`WaitMsBeforeAsync` as a number and `IsDaemon` as a bool, so the line
fails to decode and is skipped.
Checks:
- An agy turn that ends after `run_command` `workbench summary <id> "x"`
  with those typed args, in `transcript_full.jsonl`, flags the pane
  needs-you with `item summary waits for you`.
  pass 2026-12-10 4f27f4c
- Any other agy transcript reader with the same fault gets its own bug
  entry in this item.
  pass 2026-12-10 4f27f4c
  (`subagents.go` was the only other; its entry is below. `tasks.go`
  already read args leniently.)
- The BACKLOG entry of this bug is deleted.
  pass 2026-12-10 4f27f4c
Failed before: `flag = done "turn ended", want needs-you "item summary waits for you"`
Tests: `agent/asks_test.go` `TestTurnEndNeedsYou/agy_workbench_summary`.
Old test: tmux-agent/internal/agent/asks_test.go — the Claude-only `turn` helper now calls `turnOf`, which takes the adapter and its Stop payload; the old subtests send the same Claude payload and expect what they did.

### bug: agy subagent readers drop steps of `transcript_full.jsonl`

What was wrong: subagent records and their tokens miss every step whose
tool args are typed.
Root cause: `agy/subagents.go:112` (`subagentIndex`) and `:367`
(`readSubagentTranscript`) decode tool args as `map[string]string`, so a
PLANNER_RESPONSE with a number or bool arg fails to decode: an
`invoke_subagent` beside such a call is not found, and a child's step
loses its tokens, model and `send_message` result.
Checks:
- A parent `transcript_full.jsonl` whose PLANNER_RESPONSE has
  `invoke_subagent` beside a `read_file` with `"StartLine": 1` gives that
  subagent.
  pass 2026-12-10 4f27f4c
- A child `transcript_full.jsonl` whose steps have typed args gives the
  tokens, model and `send_message` result of every step.
  pass 2026-12-10 4f27f4c
Failed before: `ReadSubagent tokens = &{Input:30 … CacheRead:1200 Output:1}, want Input=1230 CacheRead=2200 Output=31`; type and role were empty.
Decision: the child reader reads the child's `transcript.jsonl`
(`childTranscriptPath`), so the test writes the typed args there.
Tests: `agy/subagents_test.go` `TestSubagentTypedArgs`.

## Review

Review 1 (at b28d629) found nothing. Edge it noted, not a finding: seven
agy sessions show `?` as their folder, as tmux-agent has no record of them
(six probe runs of test sandboxes, one session of 2026-12-06).

## Notes

User: "yes" to the merge (2026-12-10).
