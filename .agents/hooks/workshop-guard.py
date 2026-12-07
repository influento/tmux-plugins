#!/usr/bin/env python3
"""Antigravity (agy) PreToolUse guard hook.

Installed into a project as `.agents/hooks/workshop-guard.py` and registered in
`.agents/hooks.json` for `write_file|edit_file|run_command`.
Reads `.workshop/guard.json` (lock, ask, deny_cmd, ask_cmd) and emits a
PreToolUse JSON decision (`deny`, `force_ask`, or `allow`).
"""

import json
import os
import re
import sys
from pathlib import Path

ALLOW = '{"decision": "allow"}'
SPLIT_CMD = re.compile(r"(?:&&|\|\||[;|\n])")


def match_path(rel: str, rules: list[str]) -> bool:
    for r in rules:
        if r.endswith("/"):
            if rel == r[:-1] or rel.startswith(r):
                return True
        elif rel == r:
            return True
    return False


def match_command(command: str, prefixes: list[str]) -> str | None:
    for part in SPLIT_CMD.split(command):
        seg = part.strip()
        if not seg:
            continue
        for pref in prefixes:
            if seg == pref or seg.startswith(pref + " "):
                return pref
    return None


def main() -> None:
    try:
        payload = json.load(sys.stdin)
    except ValueError:
        print(ALLOW)
        return

    root = Path(__file__).resolve().parent.parent.parent
    guard_file = root / ".workshop" / "guard.json"
    if not guard_file.is_file():
        print(ALLOW)
        return
    try:
        guard = json.loads(guard_file.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        print(ALLOW)
        return

    tool = payload.get("toolCall") or {}
    name = tool.get("name") or ""
    args = tool.get("args") or {}

    if name in ("write_file", "edit_file"):
        target = args.get("Path") or args.get("path") or ""
        if not isinstance(target, str) or not target:
            print(ALLOW)
            return
        cwd = payload.get("cwd") or str(root)
        full = os.path.normpath(target if os.path.isabs(target) else os.path.join(cwd, target))
        try:
            rel = os.path.relpath(full, str(root)).replace(os.sep, "/")
        except ValueError:
            print(ALLOW)
            return
        if rel.startswith("../") or rel == "..":
            print(ALLOW)
            return
        if match_path(rel, guard.get("lock", [])):
            print(json.dumps({"decision": "deny", "reason": f"Locked by workshop: {rel} changes only through its source."}))
            return
        if match_path(rel, guard.get("ask", [])):
            print(json.dumps({"decision": "force_ask", "reason": f"Guarded by workshop: confirm edit to {rel}."}))
            return

    elif name == "run_command":
        cmd = args.get("CommandLine") or args.get("command") or ""
        if isinstance(cmd, str) and cmd:
            hit = match_command(cmd, guard.get("deny_cmd", []))
            if hit:
                print(json.dumps({"decision": "deny", "reason": f"Denied by workshop: '{hit}' requires user approval."}))
                return
            hit = match_command(cmd, guard.get("ask_cmd", []))
            if hit:
                print(json.dumps({"decision": "force_ask", "reason": f"Guarded by workshop: confirm running '{hit}'."}))
                return

    print(ALLOW)


if __name__ == "__main__":
    main()
