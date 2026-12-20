# w-tmux-agent-user-safe-send-and-list-contract-fields-261220-2031 — tmux-agent: user-safe send and list contract fields

Slow test: github.com/influento/tmux-plugins/tmux-agent/internal/contract > TestHandoffLog/moved_an_agent's_send — it starts a second stub agent to send from; 4.6 s alone, 17.7 s in the loaded merge gate. User: "Keep it, mark slow (Recommended)" (2026-12-20).

## Why

External user-facing tools (speech tools, GUIs, mobile/Telegram bridges, cross-machine lists) need to inspect live agent state and deliver the user's prompts safely through `tmux-agent` without letting agents spoof user identity or polluting cross-agent analytics.

User: Two items: Step 1 (user-safe send + list fields) first, then Step 2 (event stream) (2026-12-20).
User: list --json shape: "Object (Recommended)" — `{"version":1,"panes":[...]}` (2026-12-20).
User: telling asks apart: "Add `asks` too (Recommended)" (2026-12-20).
User: after review 1 found readers of the old array: "if object is better and worth to keep we can make a migration of those repos just let me know" (2026-12-20).

## Entries

### feature: Detect user vs agent caller in send

What changes:
Decide whether `tmux-agent send` came from an agent or from the user using process context (never a CLI flag that an agent could spoof). A caller inside an agent's systemd scope (`agents.slice/agent-*.scope`) or running below an agent process is that agent, keeping `this prompt came from agent <window>` and cross-agent event attribution. Any other caller (for example a Sway hotkey or speech daemon outside every agent box) is the user: empty `from` (no `this prompt came from agent ...` line), user-prompt `nameLines` still run, and `events.jsonl` logs `by: "send-user"` with empty `from` so cross-agent analytics ignores it. Update the `AGENTS.md` rule ("only agents run `send`, never the user") in the same commit.

Checks:
- `tmux-agent send` from outside every agent box and with no agent ancestor delivers the prompt without `this prompt came from agent ...`, runs user `nameLines`, and logs `events.jsonl` with empty `from` and `by: "send-user"`.
  Test: TestSendTellsSender/the_user_sends
  Test: TestEventsUserSend
- `tmux-agent send` from inside an agent's box (`agents.slice/agent-*.scope`) or below an agent process still injects `this prompt came from agent <window>` and logs `from: "<window>"`.
  Test: TestSendTellsSender/an_agent_sends
  Test: TestEventsTurn
  Test: TestEventsHeld
  Test: TestHandoffLog/moved_an_agent's_send
- A forked child inside an agent's box still counts as that agent and cannot spoof a user prompt.
  Test: TestInAgentBox

Failed before:
- TestSendTellsSender/the_user_sends: `context = "this prompt came from agent bash"; want no "this prompt came from agent "`
- TestEventsUserSend: `send.received from "proj-a-caller"; want none`
- The box check passed before in effect: send then named every caller as an agent. TestInAgentBox guards the box path that `send` now shares with `schedule add` (`Env.ByAgent`); a cgroup cannot be faked for a process the contract tests start.

Decision: a held prompt of the user's flags `prompt from the user waits behind your draft` (or `... waits for the input box`).
Decision: the handoff log names a moved session's first prompt that the user sent through `send` `the user`, as one the user typed.
Decision: the user's send keeps the `nameLines` (near names, `send --start` for a new agent) that a typed prompt gets.

### feature: Add version, visible, agent_state and asks to list --json

What changes:
`tmux-agent list --json` prints `{"version": 1, "panes": [...]}` (`contractVersion`) in place of a bare array. Each row gets `visible` (bool: the pane is the active pane of the active window of a session that a focused client shows, as `Core.Visible` decides it), and agent rows get `agent_state` (`@agent_state`) and `asks` (`@agent_asks`, the turn-end asks). A caller tells a permission prompt or dialog, which `send` holds, from turn-end asks, which `send` types at once: `send` holds when `state` and `agent_state` are needs-you and `asks` is empty. Delete the `Version field in list --json` entry from `workbench/BACKLOG.md`.

Checks:
- `tmux-agent list --json` prints an object with `"version": 1` and a `panes` array.
  Test: TestListVisible
- A pane on a focused client reports `"visible": true`; the same pane after the client loses focus, and a pane in a window that is not active, report `"visible": false`.
  Test: TestListVisible
- A permission prompt reports `"state": "needs-you"`, `"agent_state": "needs-you"` and no `asks`; a turn that ends with a `## 🔴 Needs you` section reports `"state": "needs-you"`, `"agent_state": "needs-you"` and `asks` set; a turn that ends with a question reports `"state": "needs-you"` and `"agent_state": "done"`.
  Test: TestListAgentState

Failed before:
- TestListVisible, TestListAgentState: `json: cannot unmarshal array into Go value of type struct { Version *int ...; Panes []contract.listRow ... }`

Decision: a row with no `@agent_state` (a plain shell, an agent before its first hook) has no `agent_state` field.
Outside: workshop's workbench (`tools/workbench/bin/workbench`, `name_parent`) reads `list --json` as an array: it must read `panes` of the object (or accept both shapes) before this release ships or `make dev` links it, through `workshop update`.
Outside: external readers parsing `list --json` as a bare array must read `.panes[]` (or accept both shapes).

### bug: The panel shows the pane's process folder, not the agent's

What was wrong:
An agent row outside git showed the folder of its pane's process (`pane_current_path`) on its second line, never the agent's own folder (`@agent_cwd`, from its hooks).

Root cause:
`Core.list` reads its `list-panes` fields by hand-kept indices and a hand-kept count: the format had 35 fields, the code declared 36 and read `Cwd` from `f[34]` (`pane_current_path`) and `f[35]` (empty) in place of `f[33]` and `f[34]`. Fix: the count is the format list's length, and `Cwd` reads `f[33]`, then `f[34]`.

Escaped from: w-stable-panel-row-layout-option-a-261216-2258

Checks:
- An agent row whose `@agent_cwd` is outside git shows that folder on its second line.
  Test: TestPanelAgentFolder

Failed before:
- TestPanelAgentFolder: `second line "      …/internal/attention", want the agent's folder proj-cwd`

## Review

- Review 1, finding 1 (real): the object shape breaks workbench's `name_parent` and external readers, which read an array. Shown on the branch (`TypeError: string indices must be integers`, `jq: error ... Cannot index number with string`). Not a bug of this branch's code: the user keeps the shape and migrates the readers (User line, `Outside:` lines).
- Checked, no bug: a send from a pane that has closed; agy and claude tool calls run below their agent process; the old tests that changed follow the entries and the User lines.

## Notes

User: "yes merge and reach workshop-agy and external-reader migration agents to do migration" (2026-12-20).
