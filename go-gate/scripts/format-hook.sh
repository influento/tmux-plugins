#!/usr/bin/env bash
# The gate's format hook, a PostToolUse hook on the edit tools: it formats the
# Go file that the tool wrote with the gate's own formatters (gate.sh --fmt),
# so a format-only failure never reaches the Stop hook. It never blocks: a
# file that does not parse stays as it is, and the Stop hook reports it.
set -uo pipefail
cd "${CLAUDE_PROJECT_DIR:-.}" || exit 0
FILE=$(python3 -I -c '
import json, sys
try:
    print(json.load(sys.stdin).get("tool_input", {}).get("file_path", ""))
except (ValueError, AttributeError):
    pass
' 2>/dev/null)
case "$FILE" in *.go) ;; *) exit 0 ;; esac
ROOT=$(pwd -P)
FILE=$(readlink -f "$FILE" 2>/dev/null) && [ -f "$FILE" ] || exit 0
case "$FILE" in "$ROOT"/*) ;; *) exit 0 ;; esac
bash go-gate/scripts/gate.sh --fmt "${FILE#"$ROOT"/}" >/dev/null 2>&1 || true
exit 0
