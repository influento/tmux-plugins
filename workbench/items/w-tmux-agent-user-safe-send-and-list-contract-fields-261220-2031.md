# w-tmux-agent-user-safe-send-and-list-contract-fields-261220-2031 — tmux-agent: user-safe send and list contract fields

## Why

External user-facing tools (speech tools, GUIs, mobile/Telegram bridges, cross-machine lists) need to inspect live agent state and deliver the user's prompts safely through `tmux-agent` without letting agents spoof user identity or polluting cross-agent analytics.

User: Two items: Step 1 (user-safe send + list fields) first, then Step 2 (event stream) (2026-12-20).

## Entries

### feature: Detect user vs agent caller in send

What changes:
Decide whether `tmux-agent send` came from an agent or from the user using process context (never a CLI flag that an agent could spoof). A caller inside an agent's systemd scope (`agents.slice/agent-*.scope`) or running below an agent process is that agent, keeping `this prompt came from agent <window>` and cross-agent event attribution. Any other caller (for example a Sway hotkey or speech daemon outside every agent box) is the user: empty `from` (no `this prompt came from agent ...` line), user-prompt `nameLines` still run, and `events.jsonl` logs `by: "send-user"` with empty `from` so cross-agent analytics ignores it. Update the `AGENTS.md` rule ("only agents run `send`, never the user") in the same commit.

Checks:
- `tmux-agent send` from outside every agent box and with no agent ancestor delivers the prompt without `this prompt came from agent ...`, runs user `nameLines`, and logs `events.jsonl` with empty `from` and `by: "send-user"`.
- `tmux-agent send` from inside an agent's box (`agents.slice/agent-*.scope`) or below an agent process still injects `this prompt came from agent <window>` and logs `from: "<window>"`.
- A forked child inside an agent's box still counts as that agent and cannot spoof a user prompt.

### feature: Add version, visible, and agent_state to list --json

What changes:
Add `version` (`contractVersion`), `visible` (bool, reusing `Core.Visible`: whether the pane is visible on a focused client), and `agent_state` (`@agent_state`, so callers can distinguish a permission prompt/dialog that `send` holds from turn-end asks where `@agent_state` is `done` and `send` accepts immediately) to `tmux-agent list --json`. Delete the `Version field in list --json` entry from `workbench/BACKLOG.md`.

Checks:
- `tmux-agent list --json` includes `"version": 1`, `"visible": true|false`, and `"agent_state"` on agent rows.
- A pane on a focused client reports `"visible": true`; a pane on an unfocused client or non-active window reports `"visible": false`.
- A pane flagged `needs-you` from turn-end asks reports `"state": "needs-you"` and `"agent_state": "done"`, while a permission prompt reports `"state": "needs-you"` and `"agent_state": "needs-you"`.

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

## Notes
