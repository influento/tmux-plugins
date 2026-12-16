#!/usr/bin/env bash
# The Stop hook of every gate: its install copies this file in as
# <gate>/scripts/stop-hook.sh, and the gate is the folder it sits in. What it
# does and why: ecosystems/AGENTS.md in the workshop repo, "Stop hook".
set -uo pipefail
HOST=claude-code
[ "${1:-}" != "--agy" ] || { HOST=agy; shift; }
GATE=$(basename "$(dirname "$(dirname "$0")")")
# shellcheck source-path=SCRIPTDIR source=lib.sh
. "$(dirname "$0")/lib.sh"

allow_stop() {
  [ "$HOST" = agy ] && printf '{}\n'
  exit 0
}

block_stop() {
  if [ "$HOST" = agy ]; then
    printf '%s' "$1" | python3 -I -c 'import json,sys; print(json.dumps({"decision":"continue","reason":sys.stdin.read()}))'
    exit 0
  fi
  printf '%s\n' "$1" >&2
  exit 2
}

IN=$(cat)
if [ "$HOST" = agy ]; then
  AGY_META=$(printf '%s' "$IN" | python3 -I -c '
import json, sys
try:
    d = json.load(sys.stdin)
except ValueError:
    d = {}
tr = d.get("terminationReason") or ""
wp = d.get("workspacePaths") or []
cwd = (wp[0] if isinstance(wp, list) and wp and isinstance(wp[0], str) else "") or (d.get("cwd") or "")
cid = d.get("conversationId") or ""
print(tr); print(cwd); print(cid)
' 2>/dev/null || true)
  TERM_REASON=$(printf '%s\n' "$AGY_META" | sed -n '1p')
  PROJ_DIR=$(printf '%s\n' "$AGY_META" | sed -n '2p')
  AGY_SID=$(printf '%s\n' "$AGY_META" | sed -n '3p')
  [ -z "$TERM_REASON" ] || [ "$TERM_REASON" = "NO_TOOL_CALL" ] || allow_stop
  cd "${PROJ_DIR:-$(cd "$(dirname "$0")/../.." && pwd -P)}" || allow_stop
else
  cd "${CLAUDE_PROJECT_DIR:-.}" || allow_stop
fi
# Per gate: FINDING, the lines a failure prints, one of which the last block
# quotes; KEEP, the lines the repeat count compares, each with REPORT; NORMALIZE, a sed -E script
# that drops from them what changes between two runs of the same failure; ALL,
# the command that prints all of the output.
# A failed test's assertion lines, under its FAIL line in the gate's report
# (failed-tests.py, go-gate's check/tests.go): another assertion is another failure.
REPORT='^  [^ ]'
case "$GATE" in
  ts-gate)
    FINDING='error|unused|FAIL'
    # A line that names a file, with or without :line:col: knip's items under its
    # section header, biome's unformatted files, a cycle's files. The hash keeps
    # them, so another unused export is another failure. Not a bare :line:col:
    # vitest's "Start at" clock is HH:MM:SS.
    KEEP="$FINDING|$REPORT|"'\.[[:alpha:]]+(:[0-9]+)*([[:space:]]|$)'
    # The tools print their run times (biome's "Checked … in", vitest's "Start at"
    # and "Duration") in lines that KEEP leaves out. A failed npm ci names its log
    # file by the time it started (_logs/<time>-debug-0.log).
    NORMALIZE='s#_logs/[^[:space:]]*-debug(-[0-9]+)?\.log#_logs/N-debug.log#'
    ALL='npm run ts-gate:local'
    ;;
  py-gate)
    FINDING='error|^[^ ]+:[0-9]+:|FAILED|^FAIL |DEP0|BROKEN'
    KEEP="$FINDING|$REPORT"
    # pytest's run time at the end of its summary, the number of its temp folder
    # (pytest-N), an object's address.
    NORMALIZE='s/ in [0-9.]+s( \([0-9:]+\))?$//; s/pytest-[0-9]+/pytest-N/g; s/0x[0-9a-fA-F]+/0x/g'
    ALL='bash py-gate/scripts/gate.sh --local'
    ;;
  go-gate)
    FINDING='error|^[^ ]+:[0-9]+:|FAIL|no-test-ran|^diff |does not match|DATA RACE'
    KEEP="$FINDING|$REPORT"
    # A run time, the shuffle seed, a goroutine's number, an address,
    # t.TempDir's numbered folder.
    NORMALIZE='s/ ?\([0-9.]+m?s\)//g; s/[[:space:]]+[0-9.]+m?s$//; s/-test\.shuffle [0-9]+/-test.shuffle N/; s/goroutine [0-9]+/goroutine N/g; s/0x[0-9a-fA-F]+/0x/g; s#(/Test[^/ ]*)[0-9]+/[0-9]+#\1N/N#g'
    ALL='bash go-gate/scripts/gate.sh --local'
    ;;
  *) echo "stop-hook.sh: no gate named $GATE" >&2; exit 1 ;;
esac

PAUSE=$(conf_value pause_file)
# shellcheck disable=SC2016,SC2088  # the conf's literal ~/ and $XDG_RUNTIME_DIR/
case "$PAUSE" in
  '~/'*) PAUSE=$HOME/${PAUSE#'~/'} ;;
  '$XDG_RUNTIME_DIR/'*) PAUSE=${XDG_RUNTIME_DIR:-/run/user/$(id -u)}/${PAUSE#'$XDG_RUNTIME_DIR/'} ;;
esac
[ -z "$PAUSE" ] || [ ! -e "$PAUSE" ] || allow_stop
seed_green "$GATE"
# When worked-in.py fails: this checkout.
HERE=$(pwd -P)
mapfile -t TOPS < <(printf '%s' "$IN" | python3 -I "$GATE/scripts/worked-in.py" "$GATE" 2>/dev/null || echo "$HERE")
OUT="" RED=0
for TOP in "${TOPS[@]}"; do
  # Taken before the run: a file that changes during it makes the next stop run.
  KEY=$(cd "$TOP" && tree_key)
  [ -z "$KEY" ] || [ "$KEY" != "$(cd "$TOP" && tree_green "$GATE")" ] || continue
  RUN=$(cd "$TOP" && bash "$GATE/scripts/gate.sh" --local 2>&1) && { (cd "$TOP" && record_tree "$GATE" "$KEY"); continue; }
  RED=1
  [ "$TOP" = "$HERE" ] || RUN="== in $TOP =="$'\n'"$RUN"
  OUT+="${OUT:+$'\n'}$RUN"
done
[ "$RED" -eq 1 ] || allow_stop
CAP=$(conf_count "$GATE.repeat_cap" 3)
MAX_LINES=$(conf_count "$GATE.output_lines" 80)

if [ "$HOST" = agy ]; then
  SID="$AGY_SID"
else
  SID=$(printf '%s' "$IN" | sed -n 's/.*"session_id"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -1)
fi
SAME=1
if [ -n "$SID" ]; then
  MARK="${TMPDIR:-/tmp}/$GATE-stop-$SID"
  # Another order, or what NORMALIZE drops, must not make the same failures look new.
  # In the C locale each byte is a character: a path that is not UTF-8 matches
  # [^ ], and grep does not take the output for binary.
  FINDINGS=$(printf '%s\n' "$OUT" | LC_ALL=C grep -iE "$KEEP" | LC_ALL=C sed -E "$NORMALIZE" | LC_ALL=C sort || true)
  HASH=$(printf '%s' "${FINDINGS:-$OUT}" | sha256sum | cut -c1-16)
  read -r LAST N 2>/dev/null < "$MARK" || { LAST=""; N=0; }
  [ "$HASH" = "$LAST" ] && SAME=$((N + 1))
  printf '%s %s\n' "$HASH" "$SAME" > "$MARK"
fi
[ "$SAME" -le "$CAP" ] || allow_stop

LINES=$(printf '%s\n' "$OUT" | wc -l)
if [ "$LINES" -gt "$MAX_LINES" ]; then
  OUT=$(printf '%s\n' "$OUT" | head -n "$MAX_LINES"; echo "… $((LINES - MAX_LINES)) more lines; run $ALL for all of it")
fi
MSG=""
if [ "$SAME" -eq "$CAP" ]; then
  # A message no FINDING names (the dependency check's) gets the output's first
  # line, not an empty quote.
  QUOTE=$(printf '%s\n' "$OUT" | LC_ALL=C grep -m1 -iE "$FINDING" || printf '%s\n' "$OUT" | LC_ALL=C grep -m1 -v '^== in .* ==$')
  MSG=$(printf 'The gate failed the same way %s times. Do not try again. Ask the user what to do, through the question prompt of your environment. Quote this line to the user:\n%s\nThe next stop is allowed.\n' \
    "$CAP" "$(printf '%s\n' "$QUOTE" | cut -c1-120)")
fi
MSG+="${MSG:+$'\n'}$OUT"
block_stop "$MSG"
