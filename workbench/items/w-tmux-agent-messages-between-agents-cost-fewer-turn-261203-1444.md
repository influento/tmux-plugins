# w-tmux-agent-messages-between-agents-cost-fewer-turn-261203-1444 — tmux-agent: messages between agents cost fewer turns

## Why

Turns that another agent's message starts are 41% of all agent spend, and
each wakes an agent that rereads a large context. Many of those turns only
send a reply, an ack or an FYI. Agents should talk to each other with fewer
model turns, with no change to models and no loss of what gets through.

## Entries

<proposed by the item's session; start with a spike: which of the four is worth it on the user's data, and how each fits tmux-agent prompt and the held prompts>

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

