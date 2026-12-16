#!/usr/bin/env bash
# shellcheck disable=SC2329  # tidy, lint, fmt and tests are called through run
# go-gate: go.mod against the imports, the approved modules, golangci-lint (lint
# and format), the gate's own rules, the code no program reaches (deadcode), the
# tests with -race. Modes: none (the whole project), --local (what the Stop hook
# runs: format on the branch's changed files, the tests from Go's test cache,
# less the packages of the test types light_skip names),
# --fix (the linters' fixes and the formatters, nothing else), --fmt <file>...
# (the formatters on those files: the format hook's), --legacy (the
# files that fail lint, format or the gate's own rules, for install's
# go-gate-legacy.txt). Every check runs even when another fails.
set -uo pipefail
cd "$(dirname "$0")/../.." || exit 1
# HEAD as this run starts, for record_green (lib.sh).
SEEN=$(git rev-parse -q --verify HEAD 2>/dev/null)
FAIL=0
MODE="${1:-}"
TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT

# A go.work above the worktree would join the main checkout's modules into the
# build: off, unless git tracks one here.
if git ls-files --error-unmatch go.work >/dev/null 2>&1; then export GOWORK="$PWD/go.work"; else export GOWORK=off; fi
# A non-empty GOFLAGS replaces the one `go env -w` wrote for every project, and
# -mod=readonly stops a build from writing go.mod.
if [ -f vendor/modules.txt ]; then GOFLAGS=-mod=vendor; else GOFLAGS=-mod=readonly; fi
export GOFLAGS
# shellcheck source-path=SCRIPTDIR source=toolchain.sh
. go-gate/scripts/toolchain.sh
# shellcheck source-path=SCRIPTDIR/../../../shared source=lib.sh
. go-gate/scripts/lib.sh
# shellcheck source-path=SCRIPTDIR/../../../shared source=test-lock.sh
. go-gate/scripts/test-lock.sh

# The gate's tools, each in its own module under go-gate/ (outside ./...): the
# path of the cached build, which then runs with the project's settings.
tool() {
  local bin
  bin=$(GOWORK=off GOFLAGS=-mod=readonly jobgate_run go -C "$1" tool -n "$2" 2>"$TMP/build.err") && { echo "$bin"; return; }
  cat "$TMP/build.err" >&2
  echo "go-gate could not build $2 from $1 (a first build downloads its modules)" >&2
  return 1
}
LINT_BIN=$(tool go-gate/golangci golangci-lint) || exit 1
CHECK_BIN=$(tool go-gate check) || exit 1
DEADCODE_BIN=$(tool go-gate deadcode) || exit 1
check() { "$CHECK_BIN" "$PWD" "$@"; }
run() { "$@" || FAIL=1; }
LINT_FLAGS=(--output.text.print-issued-lines=false --show-stats=false)

CONFIG="$TMP/golangci.yml"
check config > "$CONFIG" || exit 1

if [ "$MODE" = "--fmt" ]; then
  shift
  [ $# -gt 0 ] || exit 0
  "$LINT_BIN" fmt -c "$CONFIG" "$@"
  exit
fi
# A go list that fails must not leave lint and tests with nothing to check.
PKGS=()
if PKG_LIST=$(check pkgs 2>&1); then
  [ -z "$PKG_LIST" ] || mapfile -t PKGS <<<"$PKG_LIST"
else
  printf '%s\n' "$PKG_LIST"; echo "go-gate could not list the packages: fix go.mod or the error above."; FAIL=1
fi

if [ "$MODE" = "--fix" ]; then
  [ ${#PKGS[@]} -gt 0 ] || { echo "no Go packages"; exit 0; }
  jobgate_run "$LINT_BIN" run -c "$CONFIG" "${LINT_FLAGS[@]}" --fix ./...; l=$?
  "$LINT_BIN" fmt -c "$CONFIG" ./...; f=$?
  exit $((l > f ? l : f))
fi

if [ "$MODE" = "--legacy" ]; then
  { [ ${#PKGS[@]} -eq 0 ] || jobgate_run "$LINT_BIN" run -c "$CONFIG" "${LINT_FLAGS[@]}" ./...; jobgate_run "$CHECK_BIN" "$PWD" rules; jobgate_run "$CHECK_BIN" "$PWD" only-tests "$DEADCODE_BIN"; } 2>&1 | check legacy
  exit 0
fi

FILES=()
if [ "$MODE" = "--local" ]; then
  RANGE=$(local_base go-gate)
  mapfile -t CHANGED < <(changed_files "$RANGE" | check excluded)
  printf '%s\n' "${CHANGED[@]}" \
    | grep -qE '\.go$|(^|/)testdata/|^(go\.mod|go\.sum|go\.work|go\.work\.sum|vendor/.*|go-gate/.*|go-gate-legacy\.txt|\.claude/workshop\.conf)$' \
    || { echo "no Go or config changes"; record_green go-gate "$SEEN"; exit 0; }
  # A legacy file stays in: golangci-lint fmt skips a named file that formatters.exclusions.paths matches.
  for f in "${CHANGED[@]}"; do
    [[ "$f" == *.go && -e "$f" ]] && FILES+=("$f")
  done
  [ ${#FILES[@]} -gt 0 ] || echo "== no changed Go files; project-wide checks only =="
  # The format check runs on the changed files alone, so the lint runs without the formatters.
  check config --local > "$TMP/golangci-local.yml" || exit 1
fi
# The packages to test. The light run leaves out those of the test types that
# light_skip names, by import path, the classname of Go's JUnit report (lib.sh,
# light_left_out); the full run tests them all.
TEST_PKGS=("${PKGS[@]}") LEFT_OUT=()
if [ "$MODE" = "--local" ] && [ ${#PKGS[@]} -gt 0 ] && light_skipping; then
  ALL_PKGS=("${PKGS[@]}")
  [ "${PKGS[*]}" != ./... ] || mapfile -t ALL_PKGS < <(go list -e ./... 2>/dev/null)
  # A go list that prints nothing must not leave no test to run.
  [ ${#ALL_PKGS[@]} -gt 0 ] || ALL_PKGS=("${PKGS[@]}")
  mapfile -t LEFT_OUT < <(printf '%s\n' "${ALL_PKGS[@]}" | light_left_out)
  TEST_PKGS=()
  for p in "${ALL_PKGS[@]}"; do
    printf '%s\n' "${LEFT_OUT[@]}" | cut -f2 | grep -qxF -- "$p" || TEST_PKGS+=("$p")
  done
fi

tidy() {
  local out
  out=$(go mod tidy -diff 2>&1) && return
  printf '%s\n' "$out"
  echo "go.mod or go.sum does not match the imports: run go mod tidy."
  return 1
}
lint() {
  [ ${#PKGS[@]} -gt 0 ] || return 0
  local cfg="$CONFIG" out
  [ "$MODE" != "--local" ] || cfg="$TMP/golangci-local.yml"
  out=$(jobgate_run "$LINT_BIN" run -c "$cfg" "${LINT_FLAGS[@]}" ./... 2>&1) && return
  printf '%s\n' "$out"
  grep -qE '\((gofumpt|goimports)\)$' <<<"$out" && echo "Run bash go-gate/scripts/gate.sh --fix to format these files."
  return 1
}
fmt() {
  [ ${#FILES[@]} -gt 0 ] || return 0
  local out
  out=$("$LINT_BIN" fmt -c "$CONFIG" --diff "${FILES[@]}" 2>&1)
  [ -n "$out" ] || return 0
  printf '%s\n' "$out"
  echo "Run bash go-gate/scripts/gate.sh --fix to format these files."
  return 1
}
tests() {
  local log
  log=$(test_log go-gate); rm -f "$log"
  [ ${#PKGS[@]} -gt 0 ] || { echo "no Go packages: no tests ran"; return 0; }
  light_note go-gate "${LEFT_OUT[@]}"
  # Every package left out: no go test, so no-test-ran has nothing to count.
  [ ${#TEST_PKGS[@]} -gt 0 ] || return 0
  local args=(-race) rc
  # -race needs cgo, which is off without a C compiler.
  if [ "$(go env CGO_ENABLED)" != 1 ]; then
    args=(); echo "go-gate: cgo is off, so the tests run without -race. Install a C compiler (gcc) to turn it on."
  fi
  # The full run shuffles the order; a shuffled run is never cached, so --local
  # runs from Go's test cache: only the packages a change reaches run again.
  [ "$MODE" = "--local" ] || args+=(-shuffle=on)
  # -p: test binaries at once; -parallel: the t.Parallel tests of one binary.
  local workers trc
  workers=$(test_workers)
  [ -z "$workers" ] || args+=(-p "$workers" -parallel "$workers")
  # shellcheck disable=SC2016  # the inner shell's $0 and $@: go test's output into the file
  test_locked go-gate "$MODE" sh -c 'exec "$@" > "$0" 2>&1' "$TMP/test.json" go test "${args[@]}" -json "${TEST_PKGS[@]}"; trc=$?
  [ "$trc" -ne "$TEST_LOCK_TIMED_OUT" ] || return 1
  # Written beside the log and renamed: a reader never sees half of it.
  check tests "$log.$$" < "$TMP/test.json"; rc=$?
  # go test can fail before any test event: a go.mod it cannot use, a bad flag.
  [ "$rc" -ne 0 ] || [ "$trc" -eq 0 ] || { echo "go test failed (exit $trc)"; rc=1; }
  # A report that fails is only said: the tests judge the run.
  if [ -n "${WORKSHOP_TEST_REPORTS:-}" ]; then
    local sum report="$WORKSHOP_TEST_REPORTS/go-gate.xml"
    { sum=$(tool go-gate gotestsum) && "$sum" --format none --junitfile "$report" --raw-command -- cat "$TMP/test.json" >/dev/null 2>&1; } ||
      echo "go-gate: gotestsum could not write $report, so the run has no test report"
  fi
  if [ "$rc" -eq 0 ]; then rm -f "$log.$$"; else mv -f "$log.$$" "$log"; echo "full test output: $log"; fi
  return "$rc"
}

run tidy
run check deps
run lint
run fmt
run jobgate_run "$CHECK_BIN" "$PWD" rules
run jobgate_run "$CHECK_BIN" "$PWD" only-tests "$DEADCODE_BIN"
run tests
if [ -z "$MODE" ]; then
  mapfile -t LEGACY < <(check legacy-files)
  legacy_reminder go-gate "${LEGACY[@]}"
fi
[ "$FAIL" -ne 0 ] || record_green go-gate "$SEEN"
exit $FAIL
