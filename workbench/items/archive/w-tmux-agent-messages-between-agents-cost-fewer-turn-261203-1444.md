# w-tmux-agent-messages-between-agents-cost-fewer-turn-261203-1444 — tmux-agent: messages between agents cost fewer turns

Dropped: the user: drop it as a cost project; its constraints went to the unified send item (2026-12-03)

## Why

Turns that another agent's message starts are 41% of all agent spend, and
each wakes an agent that rereads a large context. Many of those turns only
send a reply, an ack or an FYI. Agents should talk to each other with fewer
model turns, with no change to models and no loss of what gets through.

## Entries

### spike: which of the four is worth it, and how each fits

Questions:
1. Through which channel do the messages that start turns come:
   Claude Code's SendMessage or `tmux-agent prompt`?
2. What does each of the four save on the user's data, at list prices?
   What does each cost (latency, extra wakes, risk)?
3. Where can tmux-agent act on a message: in `prompt`, in the held
   prompts, or in the agent's hook?

Findings (2026-12-03; main interactive sessions, turns that started
2026-11-20 to 2026-12-02; 7,265 turns, list prices; the same window as
the audit):

1. SendMessage carries them all. Turns that a peer's message starts are
   44.3% of spend (3,355 turns; the audit's 41%). Agents ran
   `tmux-agent prompt` 77 times in that window (66 with `--wait`). Every
   option must act on Claude Code's messages, not only on `prompt`.
2. tmux-agent's hook sees each message. A message to an idle agent sends
   UserPromptSubmit (spike s-claude-code-across-clear-…, finding 1). The
   hook can drop it with no model call, keep it, and give it as context
   with a later prompt: auto-handoff does this (`hold`, `deliver` in
   `agent/move.go`). A message to a working agent joins the turn as a
   `queued_command` and wakes nothing: 1,280 messages joined 667 turns.
3. Claude Code already merges what comes during a turn. Each turn that a
   message starts holds exactly one message (3,183 of 3,355; the rest none
   that the tag shows).
4. Option 1, the reply is the final answer. 983 turns ended with a reply
   to the sender and then one call with no tool: those calls are 2.0% of
   spend (3.0% for a last send to anyone). The send call itself stays: it
   becomes the final answer. tmux-agent cannot call SendMessage. It must
   type the answer into the sender's pane, and a busy sender refuses
   `prompt` today (exit 3): it needs the held delivery of the `send`
   that w-tmux-agent-one-way-to-reach-an-agent-by-name-told-261203-0147
   plans. Risks: 711 turns (2.0%) answer a message in text only, which
   reaches no one today. If every answer went back, each would wake its
   sender, and two agents could answer each other's answers without end.
   So a reply must be asked for, and an answer to a reply never goes back.
5. Option 2, merge. With no delay there is little to merge: a message
   that starts a turn within 2 s of a peer turn's end, 195 turns, first
   and last calls 0.7%. To merge more, a message to an idle agent must
   wait D seconds: D=10 s 1.7%, 30 s 3.1%, 60 s 4.5%. Each hop of a
   back-and-forth then waits D longer. Only the wake's calls are saved:
   the work in the merged turn stays.
6. Option 3, later. Turns that a message starts and that use no tool
   (nobody sees what they write): 711, 2.0%. Turns that only send (329
   answer the sender, 1.8%; 265 relay to others, 1.8%). A later message
   saves its whole turn, also the cold-cache rewrite: text-only turns cost
   median $0.061, p99 $1.55. Messages with a copy ("cc") in their first
   line woke 438 turns (5.1%); 217 of them did no work (1.0%). How much is
   saved depends on senders who mark what needs no action: from 2.0% (the
   text-only turns) to about 3.8%.
7. Option 4, the log. The transcripts tell how each message arrived (it
   woke a turn, it joined one): this spike measured from them alone. No
   transcript tells what tmux-agent did with a message (held, given
   later, merged, an answer sent back). A log line for each of those
   belongs to the entry that adds the action, as handoffs.jsonl has a
   line for each move.
8. The audit's 12-18% counted whole turns. Options 1 and 2 save only the
   wake's calls; the work stays. Together, realistic: 1 at 2.0%, 3 at 2
   to 4%, 2 at 0.7% with no delay. About 5%, or 8% with a 30 s delay.
   Turns that a message starts and that do other work are 38.7% of spend:
   no messaging option touches them.
9. Tails: the share of spend that peer messages start, by session (147
   sessions over $5): median 23%, p90 76%, p99 90%, worst 96%. The five
   sessions that spend most on them hold 14% of all spend. A peer turn
   costs median $0.17, p90 $0.95, p99 $3.87.
10. The last 24 h (2026-12-02 15:00Z to 12-03 15:00Z, 1,027 turns, $407;
    the agents follow the audit's message rules, auto-handoff on but for
    an evening). Peer-started turns are still 43% of spend (457 turns),
    but the waste the rules aimed at is mostly gone: text-only turns 0.8%
    (2.0% over the 13 days, 3.6% on the worst day), turns that only answer
    the sender 0.5%, turns that only relay 2.6%. Turns that do other work
    are 39.1% of spend: 327 turns, 2,220 calls, the calls' context median
    200k. Their first calls are 7.4%, their last calls with no tool 4.5%,
    their send calls 3.4%; the rest is the work (Bash reads and checks
    27%).
11. Options on the last 24 h:
    - Merge with a wait: 121 wakes came within 10 s of the agent's
      previous turn end (96 after a peer turn; 49 from another sender
      than that turn's), first and last calls 3.0%; 30 s: 201, 5.0%;
      2 s, so no real wait: 50, 1.3%. One hub session holds 40% of it.
    - The final answer as the message: 172 peer turns end with a send and
      one call more, 2.3%; only 57 of those (0.8%) answer the turn's
      sender. The rest send on to a third agent: an answer that goes back
      to the sender only saves a third of it.
    - Later: at most 1.3% (text-only and answer-only turns): the rules
      took most of it.
    - Sends split over several calls: 0.7%. Copies are no longer seen.
12. Larger than every messaging option: the context the work runs at.
    The part of cache reads above 150k tokens is 7.1% of spend in peer
    turns and 15.0% in all turns (above 100k: 11.6% and 25.0%), before
    what a new session spends to orient itself. Auto-handoff's `full`
    trigger moves at 90% (about 330k). Cold wakes by a message: 7, their
    first calls 2.5%, after moves were undone and while auto-handoff was
    off.

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

## Notes

From the cost audit (2026-12-03; main interactive sessions 11-20..12-02,
list prices as weights): turns that another agent's message starts are 41%
of all spend; their receivers sit at a median of 240k context, about $0.05
a wake to reread it. Proposed entries, to propose with checks:

1. A reply is the turn's final answer: the recipient's last message goes
   back to the sender on its own, without blocking the sender (`prompt
   --wait` blocks). Today a reply costs a SendMessage call (calls that only
   send: 8.4% of spend) and one more to end the turn (no tool right after a
   send: 4.1%).
2. Held messages merge: at a turn's end, every message held for a pane
   goes in as one prompt; the watcher types them one at a time now. 1,703
   wakes came within 3 minutes of that agent's previous message-started
   turn: about 5%.
3. A channel that does not wake (`send --later`): the message waits for
   the recipient's next prompt and comes as its context, as auto-handoff
   hands on held prompts. Message-started turns that did no work (acks,
   FYIs, a reply): 5.6%.
4. A message log, like handoffs.jsonl: time, sender, recipient, size, and
   whether it woke the recipient (now, merged, later). Without it 1-3 can
   not be measured.

1-3 overlap (an ack-only turn counts in 1 and 3): about 12-18% together.
Outside: a tmux-peers rule (answer the sender; no copies to keep others
informed; --later for what needs no action) after `send` ships.

Related: w-tmux-agent-one-way-to-reach-an-agent-by-name-told-261203-0147
(not started) plans one `tmux-agent send` command and the prompt hook that
names live agents. 1 and 3 build on how a message is sent; agree with the
user which item gives `send` its shape before both change it.

The repo is public: keep data here as shares, no project or window names.
The source data is tmux-plugins-analytics' (window), which can be asked.

User: "what about proposals from the cost audit? can we make an item and
run worker to explore it?" (2026-12-03).

