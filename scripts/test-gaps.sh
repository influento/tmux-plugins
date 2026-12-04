#!/usr/bin/env bash
# test-gaps.sh N: reads `go test -json` of one package on stdin and prints
# the seconds of the run's first half in which fewer than N tests ran: tests
# that run alone, before the parallel ones. Only tests without subtests
# count: a parent runs while it waits for its subtests. The second half is
# left out: there the run drains, and parallel subtests, which go test
# queues last, end it at times that load moves.
set -euo pipefail

readonly STEP_SECONDS=0.5

main() {
  [[ $# -eq 1 && $1 =~ ^[0-9]+$ ]] || { echo "usage: test-gaps.sh N < go-test.json" >&2; exit 2; }
  jq -n --argjson n "$1" --argjson step "$STEP_SECONDS" '
    def secs: (sub("\\.[0-9]+"; "") | strptime("%Y-%m-%dT%H:%M:%S%z") | mktime)
      + ((capture("\\.(?<f>[0-9]+)").f // "0") | "0." + . | tonumber);
    [inputs | select(.Test and (.Action == "pass" or .Action == "fail"))
      | {test: .Test, end: (.Time | secs), elapsed: .Elapsed}]
    | (map(.test)) as $names
    | map(select(.test as $t | $names | any(startswith($t + "/")) | not)
      | {start: (.end - .elapsed), end})
    | (map(.start) | min) as $first
    | (map(.end) | max) as $last
    | [range($first; ($first + $last) / 2; $step) as $at
      | select([.[] | select(.start <= $at + $step / 2 and $at + $step / 2 < .end)] | length < $n)]
    | length * $step'
}

main "$@"
