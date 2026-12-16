# shellcheck shell=bash
# Each gate's install copies this file to <gate>/scripts/lib.sh; sourced from
# the project root. The workbench and workshop CLIs source it from the workshop
# repository, so a change here reaches them at once; it names nothing outside
# itself.

# jobgate_run <command> [<arg>...]: runs a heavy command through jobgate when
# it is on PATH (nice 19; waits while an exclusive measurement runs or the
# machine is full); else runs the command directly.
jobgate_run() {
  if command -v jobgate >/dev/null 2>&1; then
    jobgate run -- "$@"
  else
    "$@"
  fi
}

# conf_file: the project's workshop.conf path (.workshop/workshop.conf, or
# .claude/workshop.conf while an older project has not migrated), else nothing.
conf_file() {
  if [ -f .workshop/workshop.conf ]; then echo .workshop/workshop.conf
  elif [ -f .claude/workshop.conf ]; then echo .claude/workshop.conf
  fi
}

# conf_value <key>: its value in workshop.conf, else nothing. The format:
# AGENTS.md in the workshop repo, ".workshop/workshop.conf".
conf_value() { conf_lookup "$1" || true; }

# conf_lookup <key>: as conf_value, and fails when no line sets the key: a key
# set to nothing is not a key left out.
conf_lookup() {
  local f line k v="" found=1
  f=$(conf_file)
  if [ -n "$f" ]; then
    while IFS= read -r line || [ -n "$line" ]; do
      line="${line#"${line%%[![:space:]]*}"}"; line="${line%"${line##*[![:space:]]}"}"
      case "$line" in '#'*) continue ;; *=*) ;; *) continue ;; esac
      k=${line%%=*}; k="${k%"${k##*[![:space:]]}"}"
      [ "$k" = "$1" ] || continue
      v=${line#*=}; v="${v#"${v%%[![:space:]]*}"}"; found=0
    done < "$f"
  fi
  printf '%s' "$v"
  return "$found"
}

# conf_list <key>: the key's comma-separated items, trimmed, one per line; no
# empty one.
conf_list() {
  local item
  local -a items=()
  IFS=, read -r -a items <<< "$(conf_value "$1")"
  for item in "${items[@]}"; do
    item="${item#"${item%%[![:space:]]*}"}"; item="${item%"${item##*[![:space:]]}"}"
    [ -z "$item" ] || printf '%s\n' "$item"
  done
}

# conf_count <key> [<default>]: the key's value when it is a positive integer,
# else the default, else nothing.
conf_count() {
  local v
  v=$(conf_value "$1")
  if [[ "$v" =~ ^[1-9][0-9]{0,8}$ ]]; then echo "$v"; elif [ -n "${2:-}" ]; then echo "$2"; fi
  return 0
}

# has_host <name>: true when hosts= in workshop.conf includes <name>.
# Default when hosts= is unset or empty: claude-code only.
has_host() {
  local want="$1" h any=0
  while IFS= read -r h; do
    [ -n "$h" ] || continue
    any=1
    [ "$h" = "$want" ] && return 0
  done < <(conf_list hosts)
  [ "$any" -eq 0 ] && [ "$want" = claude-code ]
}

# default_branch: the default branch of the repository in the current
# folder, found, never asked: origin's HEAD as a remote ref (origin/main),
# else main, else master; else HEAD.
default_branch() {
  git symbolic-ref -q --short refs/remotes/origin/HEAD 2>/dev/null && return
  local b; for b in main master; do git show-ref -q --verify "refs/heads/$b" && { echo "$b"; return; }; done
  echo HEAD
}

# Where the branch left the default branch: what --local compares against.
# Before the first commit, the empty tree: every file in the index is a change.
merge_base() {
  git rev-parse -q --verify HEAD >/dev/null || { git hash-object -t tree /dev/null; return; }
  git merge-base HEAD "$(default_branch)" 2>/dev/null || echo HEAD
}

# On the default branch, --local diffs from the commit that the gate's last
# passing run in this checkout saw, so a commit made on main is checked too.
# Why and the edge cases: ecosystems/AGENTS.md in the workshop repo, "What
# --local diffs against".

# test_log <gate>: the file that holds all that the gate's last failed test
# run printed, under the checkout's own git dir; the report names it last.
test_log() { git rev-parse --path-format=absolute --git-path "$1-tests.log" 2>/dev/null || echo "$PWD/$1-tests.log"; }

# green_file <gate>: the record, <gate>-green under the checkout's own git dir:
# each worktree has its own.
green_file() { git rev-parse --git-path "$1-green" 2>/dev/null; }

# on_default_branch: HEAD is the default branch, or the repository has none to
# compare with.
on_default_branch() {
  local d
  d=$(default_branch)
  [ "$d" = HEAD ] || [ "$(git symbolic-ref -q --short HEAD 2>/dev/null)" = "${d#origin/}" ]
}

# green_commit <gate>: the recorded commit, on the default branch and in HEAD's
# history; else nothing.
green_commit() {
  on_default_branch || return 0
  local f c=""
  f=$(green_file "$1") && [ -f "$f" ] || return 0
  read -r c < "$f" || true
  [[ "$c" =~ ^[0-9a-f]{40}([0-9a-f]{24})?$ ]] || return 0
  if git merge-base --is-ancestor "$c" HEAD 2>/dev/null; then echo "$c"; fi
}

local_base() {
  local c
  c=$(green_commit "$1")
  if [ -n "$c" ]; then echo "$c"; else merge_base; fi
}

# record_green <gate> <commit>: a passing run records the commit it saw, HEAD
# when it started; none before the first commit.
record_green() {
  [ -n "${2:-}" ] || return 0
  local f
  f=$(green_file "$1") || return 0
  { printf '%s\n' "$2" > "$f.$$" && mv -f "$f.$$" "$f"; } 2>/dev/null || rm -f "$f.$$"
}

# seed_green <gate>: on the default branch with no record that --local can
# use, record the merge base. Without it, a project whose sessions commit
# before each stop never gets a record.
seed_green() {
  git rev-parse -q --verify HEAD >/dev/null 2>&1 && on_default_branch || return 0
  [ -z "$(green_commit "$1")" ] || return 0
  record_green "$1" "$(git rev-parse -q --verify "$(merge_base)^{commit}")"
}

# tree_key: the current folder, HEAD, the changes since HEAD, and each file
# git does not track with its content, as one hash: the same key, the same
# files for --local. The Stop hook skips a gate folder whose key its last
# passing run recorded (ecosystems/AGENTS.md in the workshop repo, "Stop
# hook"). Nothing, so the gate runs, when any part cannot be read, before
# the first commit, with submodules (a change inside one shows only as
# "-dirty") and for an untracked name with a newline. hash-object without -w
# writes nothing.
tree_key() {
  local top key
  git rev-parse -q --verify HEAD >/dev/null 2>&1 || return 0
  top=$(git rev-parse --show-toplevel 2>/dev/null) && [ ! -e "$top/.gitmodules" ] || return 0
  key=$(set -o pipefail; tree_state "$top" | sha256sum) || return 0
  printf '%s\n' "${key:0:40}"
}
# tree_state <top>: what tree_key hashes; fails when a part cannot be read.
tree_state() {
  local top="$1" list f rc=0
  local -a names=() files=()
  printf '%s\n' "$PWD" && git rev-parse HEAD && git diff HEAD --binary --no-ext-diff --no-textconv || return 1
  list=$(mktemp) || return 1
  git -C "$top" ls-files -z --others --exclude-standard > "$list" || rc=1
  mapfile -d '' names < "$list" || rc=1
  rm -f "$list"
  [ "$rc" -eq 0 ] || return 1
  for f in "${names[@]}"; do
    [[ "$f" != *$'\n'* ]] || return 1
    # A nested repository, such as a worktree inside the checkout, is a folder.
    [[ "$f" == */ ]] || files+=("$f")
  done
  [ ${#files[@]} -gt 0 ] || return 0
  printf '%s\n' "${files[@]}" && printf '%s\n' "${files[@]}" | git -C "$top" hash-object --stdin-paths
}

# tree_green <gate>: the key that the Stop hook's last passing run in this
# checkout recorded. record_tree <gate> <key>: records it.
tree_green() {
  local f
  f=$(git rev-parse --git-path "$1-green-tree" 2>/dev/null) && [ -f "$f" ] || return 0
  head -n1 "$f" 2>/dev/null || true
}
record_tree() {
  [ -n "${2:-}" ] || return 0
  local f
  f=$(git rev-parse --git-path "$1-green-tree" 2>/dev/null) || return 0
  { printf '%s\n' "$2" > "$f.$$" && mv -f "$f.$$" "$f"; } 2>/dev/null || rm -f "$f.$$"
}

# changed_files <range> [<pathspec>...]: the files under the current folder
# that changed since <range>, deleted ones too, and the files git does not
# track, relative to the current folder, each once. git quotes a name with a
# byte above 0x7f by default ("src/caf\303\251.ts"), which no -e test finds:
# core.quotePath=false prints it as it is.
changed_files() {
  local range="$1"
  shift
  {
    git -c core.quotePath=false diff --relative --name-only --diff-filter=ACMRD "$range" -- . "$@"
    git -c core.quotePath=false ls-files --others --exclude-standard -- . "$@"
  } | sort -u
}

# legacy_reminder <gate> [<path>...]: a full run's last line while the gate's
# legacy list holds the paths, in its order; nothing when it holds none.
legacy_reminder() {
  local gate="$1"
  shift
  [ $# -eq 0 ] || echo "$gate-legacy.txt: $# files the gate does not check yet. To bring one in, delete its line, then fix what the gate reports in it. The first line is the one to take next: $1"
}

# The light run, --local, which the Stop hook runs, leaves out the test types
# that light_skip names; the full run runs every test. A test is e2e when its
# file or classname, as the runner's JUnit report names them, matches a glob
# of test_type.e2e; else integration when one matches a glob of
# test_type.integration; else unit. The keys and why: ecosystems/AGENTS.md in
# the workshop repo, "Light and full runs". A gate gives its tests to
# light_left_out by the names its runner reports, and leaves out what it
# prints.

# light_skip_types: the types that --local leaves out, one per line,
# integration before e2e. light_skip not set, or set with an item that is not
# integration or e2e: both. Set to nothing: none.
light_skip_types() {
  local item integration=0 e2e=0
  conf_lookup light_skip >/dev/null || { printf '%s\n' integration e2e; return 0; }
  while IFS= read -r item; do
    case "$item" in
      integration) integration=1 ;;
      e2e) e2e=1 ;;
      *) printf '%s\n' integration e2e; return 0 ;;
    esac
  done < <(conf_list light_skip)
  [ "$integration" -eq 0 ] || echo integration
  [ "$e2e" -eq 0 ] || echo e2e
}

# light_skipping: --local leaves out a type that test_type.<type> gives a
# glob, so the gate has names to look up. A project with no test_type key has
# unit tests only, and its --local runs them all.
light_skipping() {
  local t
  while IFS= read -r t; do
    [ -z "$(conf_list "test_type.$t")" ] || return 0
  done < <(light_skip_types)
  return 1
}

# glob_match <name> <glob>: the name matches the glob as Python's fnmatch reads
# it, as workbench does: * matches any run of characters, / and . too; ? one
# character; [...] a class, [!...] its complement. A backslash and ( stand for
# themselves, and [^ is a class that holds ^: bash would read an escape, an
# extglob and a complement.
glob_match() {
  local g="$2"
  g=${g//"\\"/"\\\\"}; g=${g//"("/"\\("}; g=${g//"[^"/"[\\^"}
  # shellcheck disable=SC2053  # the glob is a pattern
  [[ "$1" == $g ]]
}

# light_left_out: reads one test per line, its names separated by tabs (a file
# path, a module or package path); prints "<type><tab><line>" for each test
# whose type --local leaves out.
light_left_out() {
  local line name g type skip
  local -a e2e=() integration=() names=()
  skip=" $(light_skip_types | tr '\n' ' ')"
  mapfile -t e2e < <(conf_list test_type.e2e)
  mapfile -t integration < <(conf_list test_type.integration)
  while IFS= read -r line || [ -n "$line" ]; do
    [ -n "$line" ] || continue
    IFS=$'\t' read -r -a names <<< "$line"
    type=unit
    for name in "${names[@]}"; do
      for g in "${e2e[@]}"; do glob_match "$name" "$g" && { type=e2e; break 2; }; done
    done
    if [ "$type" = unit ]; then
      for name in "${names[@]}"; do
        for g in "${integration[@]}"; do glob_match "$name" "$g" && { type=integration; break 2; }; done
      done
    fi
    [[ "$skip" != *" $type "* ]] || printf '%s\t%s\n' "$type" "$line"
  done
}

# light_note <gate> [<line>...]: given light_left_out's lines, the one line that
# --local prints, naming the types it left out; nothing for no line. No count
# and no name in it: the Stop hook's repeat count compares the output.
light_note() {
  local gate="$1" t line types=""
  shift
  for t in integration e2e; do
    for line in "$@"; do
      [ "${line%%$'\t'*}" = "$t" ] && { types+="${types:+ and }$t"; break; }
    done
  done
  [ -z "$types" ] || echo "$gate: --local left out the $types tests (light_skip); the full run runs them, as workbench merge does."
}
