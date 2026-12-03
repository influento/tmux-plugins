#!/usr/bin/env bash
# ci-passed.sh SHA [TIMEOUT]: waits for the CI run of the push to main at
# commit SHA to end. Exits 0 if it passed, 1 if it failed or no run ended
# within TIMEOUT seconds. A release publishes only a commit this passes:
# the tag's own job runs no tests.
set -euo pipefail

readonly POLL_SECONDS=10
readonly DEFAULT_TIMEOUT_SECONDS=1800

main() {
  [[ $# -ge 1 && $# -le 2 ]] || { echo "usage: ci-passed.sh SHA [TIMEOUT]" >&2; exit 2; }
  local sha=$1 deadline=$((SECONDS + ${2:-$DEFAULT_TIMEOUT_SECONDS})) run
  while :; do
    # The newest run of the commit's push to main; a re-run keeps its id.
    run=$(gh run list --workflow ci.yml --branch main --event push --commit "$sha" --limit 1 \
      --json databaseId,status,conclusion --jq '.[0] // empty | "\(.databaseId) \(.status) \(.conclusion)"')
    case "$run" in
      *" completed success") echo "CI on main passed for $sha: run ${run%% *}" >&2; exit 0 ;;
      *" completed "*) echo "CI on main did not pass for $sha: run ${run%% *}, ${run##* }" >&2; exit 1 ;;
    esac
    if ((SECONDS >= deadline)); then
      echo "CI on main: no run ended for $sha in time (${run:-none})" >&2
      exit 1
    fi
    sleep "$POLL_SECONDS"
  done
}

main "$@"
