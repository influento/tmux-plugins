# w-jobgate-heavy-jobs-share-the-machine-a-precise-mea-261213-2249 — jobgate: heavy jobs share the machine, a precise measurement runs alone

## Why

Agents on one machine run heavy jobs (gates, builds, test suites) and
precise measurements. A host-wide lock made every job wait for the whole
session of whoever held it, while most cores sat idle, and the waiting
agents counted as busy. jobgate lets heavy jobs share the machine at low
priority at once, holds them back only while a precise measurement runs
or the machine is full, and never leaves a job stuck.

User: "Im not approving shit on that big boss ask tmux-plugins-agy he's your copilot here", 2026-12-14
User (tmux-plugins-agy, as the user asked): "approved, with four small changes before coding": two exclusive runs never overlap and an exclusive command is not niced; a cancelled wait clears its label; a Decision for a key with no history; a waiting agent still takes `send`. 2026-12-14

## Entries

### feature: a heavy job runs at once, at low priority

Failed before (every jobgate check): `bin/jobgate: no such file or directory`; `go test ./jobgate/...`: `setup failed`.

What changes: `jobgate run -- CMD...` runs CMD at nice 19 when nothing
holds it back, and exits with CMD's exit code.

Checks:

- `bin/jobgate run -- sh -c 'ps -o ni= -p $$'` prints `19`.
  pass, 2026-12-14, 70061df (TestHeavyRunsNiced)
- `bin/jobgate run -- sh -c 'exit 3'; echo $?` prints `3`.
  pass, 2026-12-14, 70061df (TestHeavyRunsNiced)
- Two heavy jobs started together run at the same time (a test: both
  commands are running at one moment).
  pass, 2026-12-14, 70061df (TestHeavyJobsOverlap)

### feature: an exclusive run holds heavy jobs back, only while it runs

What changes: `jobgate run --exclusive -- CMD...` lets no new heavy job
start, waits for the running heavy jobs and any other exclusive run to
end, runs CMD at the caller's priority, and lets the heavy jobs go when CMD
ends. Two exclusive runs never overlap.

Checks:

- A test: a heavy job started while an exclusive command runs starts its
  command only after the exclusive command ended.
  pass, 2026-12-14, 70061df (TestHeavyWaitsForExclusive)
- A test: an exclusive asked while a heavy command runs starts its command
  only after the heavy command ended, and a heavy job asked meanwhile
  starts after the exclusive one.
  pass, 2026-12-14, 70061df (TestExclusiveWaitsForRunningHeavy)
- A test: of two exclusive runs asked together, the second's command
  starts only after the first's ended.
  pass, 2026-12-14, 70061df (TestExclusivesNeverOverlap)
- `bin/jobgate run --exclusive -- sh -c 'ps -o ni= -p $$'` prints `0`.
  pass, 2026-12-14, 70061df (TestExclusiveNotNiced: the caller's niceness)

### feature: no job stays stuck

What changes: every wait ends. A killed holder frees the others at once;
an exclusive run past `--max` (default 20m) lets heavy jobs in and goes on
running; a heavy job that waited `--wait-max` (default 30m) runs anyway;
when jobgate cannot read its state or the machine's, CMD runs at nice 19.
Each of these writes a line to jobgate's log.

Checks:

- A test: SIGKILL of an exclusive jobgate lets a waiting heavy job start
  within 1 s.
  pass, 2026-12-14, 70061df (TestKilledHolderFreesWaiters)
- A test: an exclusive run with `--max 1s` whose command runs 3 s lets a
  waiting heavy job start after about 1 s, and its own command still ends
  with its exit code.
  pass, 2026-12-14, 70061df (TestExclusiveReleasedAfterMax)
- A test: a heavy job with `--wait-max 1s` behind a longer exclusive run
  starts after about 1 s.
  pass, 2026-12-14, 70061df (TestWaitMax)
- A test: with `XDG_RUNTIME_DIR` an unwritable folder, `jobgate run -- sh
  -c 'ps -o ni= -p $$'` prints `19` and exits 0.
  pass, 2026-12-14, 70061df (TestFailOpen)

### feature: when the machine is full, the shortest job goes first

What changes: a heavy job waits while CPU stall (`/proc/pressure/cpu`) is
over its limit or `MemAvailable` is under its floor. Of the waiting jobs,
the one with the least expected run time minus time waited starts first.
The expected run time is the median of the last runs of the same key (the
git repository's root and the command; `--key` sets it), from jobgate's
log of runs.

Checks:

- A unit test: with stall over the limit no job starts; when it drops, of
  a waiting 1 min job and a waiting 20 min job the 1 min job starts first.
  pass, 2026-12-14, 70061df (TestDecideFullThenShortestFirst)
- A unit test: a 20 min job that has waited 25 min starts before a 1 min
  job that just came.
  pass, 2026-12-14, 70061df (TestDecideHeavy)
- A unit test: memory under the floor holds a job back like stall does.
  pass, 2026-12-14, 70061df (TestDecideHeavy)

Decision: a key with no runs in the log counts as 60 s: a new command
neither jumps ahead of a short gate nor starves behind long ones.

### feature: status and stats

What changes: `jobgate status [--json]` lists the running and the waiting
jobs, with why each waits; `jobgate stats [--json]` gives each key's
number of runs and its wait and run times (median, p90, worst) from the log
of runs.

Checks:

- A test: `jobgate status --json` lists a running exclusive job, and a
  waiting heavy job whose reason names the exclusive one.
  pass, 2026-12-14, 70061df (TestStatus)
- A test: `jobgate stats --json` over a log of known runs gives the
  medians, p90s and worst times computed by hand.
  pass, 2026-12-14, 70061df (cli and gate TestStats)

### feature: the agent's pane shows the wait

What changes: a job that waits in a tmux pane sets the pane's label
(`tmux-agent report --source jobgate`) to `waiting for resources: <why>`,
which names the holder (its window's name when it runs in a pane); the
label goes when the job starts, or when the wait ends with SIGINT or
SIGTERM. Without tmux-agent nothing is shown. An agent that runs jobgate
as a background shell still takes `tmux-agent send` while it waits: that
is tmux-agent's hold of a turn that awaits tasks, which
`TestSendReachesTasksHeldAgent` covers already.

Checks:

- A test on a private tmux server: a heavy job waiting in a pane behind an
  exclusive one in window `proj-a` sets the label text `waiting for
  resources: proj-a runs exclusive`; once the job starts the label is
  gone.
  pass, 2026-12-14, 70061df (TestWaitShowsLabel)
- A test on a private tmux server: a waiting job that gets SIGTERM exits
  and leaves no `jobgate` label on its pane.
  pass, 2026-12-14, 70061df (TestCancelledWaitClearsLabel)

### feature: agents learn jobgate

What changes: what tmux-agent tells an agent of its commands (at a
session's start, resume, `/clear` and compaction) includes jobgate's usage
when jobgate is on PATH.

Checks:

- A test: the commands text tmux-agent gives an agent contains `jobgate
  run` when a jobgate is on PATH, and no jobgate line when none is.
  pass, 2026-12-14, 70061df (TestSessionStartJobgate, TestSessionStartNoJobgate)

Failed before: `channel_test.go:239: the context has no jobgate usage:`

### feature: jobgate is released with the plugins

What changes: `make build` and `make dist` build jobgate too; the release
has `jobgate-linux-amd64` and `jobgate-linux-arm64` in `SHA256SUMS`.

Checks:

- `make dist` lists `jobgate-linux-amd64` and `jobgate-linux-arm64` in
  `dist/SHA256SUMS`.
  pass, 2026-12-14, 70061df
- `bin/jobgate --version` prints the version `make build` gave it.
  pass, 2026-12-14, 70061df (`v0.5.1-17-ga679919`)

Outside: dotfiles installs jobgate from the release. The workshop gates and
the other projects' scripts call `jobgate run`, and their precise measurements
`jobgate run --exclusive`; the host lock they used before (run-live) goes.
Before they switch, they log how long gates wait under run-live, the
baseline that `jobgate stats` is compared with.

## Review

Reviewed by tmux-plugins-agy in place of `workbench review`, which needs a
worktree ("he's your copilot here", the user, 2026-12-14):

- real: a wait label past 64 characters (`waiting for resources: ` and a long
  window name) was refused by `tmux-agent report` (`bad label: text longer
  than 64 characters`), so no label showed. Fixed: jobgate cuts the text to
  64 characters with an ellipsis; guard `TestLongWaitLabelFits` (red: a 74
  character text); seen on a private server with the real binaries.
- real: `TestKilledHolderFreesWaiters` started the heavy job before the
  exclusive one joined, so it could run at once. Fixed: the test waits
  for the exclusive command first.
- real: go-gate's findings in `jobgate/` (an unchecked type assertion,
  `exec.Command` without a context, a helper's `testing.TB` name, format).
  Fixed; `gate.sh --local` passes.

Second review, by a fresh agent at the user's word ("can you run another
agent to review it first", 2026-12-14):

- real: an exclusive run past `--wait-max` started beside another
  exclusive one. Fixed: `--wait-max` takes an exclusive job past heavy
  jobs only (`Job.WaitMax`, decided in `gate.Decide`); guard
  `TestExclusiveWaitMaxNeverOverlaps` (red: the second ran beside the first).
- real: an exclusive run past `--max` (released) let a second exclusive
  start. Fixed: a released exclusive still holds other exclusives back (the
  approved "two exclusive runs never overlap"); guard
  `TestReleasedExclusiveHoldsExclusives` (red: the second ran beside it).
- real: a jobgate run inside a jobgate run waited on its own parent until
  `--wait-max`. Fixed: a job's command carries `JOBGATE_JOB`; a run inside
  a live job runs at once, as it is; guards `TestNestedRunStartsAtOnce`,
  `TestNestedRunBesideWaitingExclusive` (red: still running after 5 s).
- edge, fixed: a missing command given as a path exited 1 when exclusive,
  127 when heavy; now 127 both.
- edge, left: a waiting job stopped with SIGSTOP or Ctrl-Z keeps its place
  in line, and holds the jobs ranked after it until their `--wait-max`.
- edge, left: when a job's command ends by a signal, only its direct child
  gets it (SIGTERM passed on, Pdeathsig); grandchildren run on, beside a
  later exclusive run.

Third review, by tmux-plugins-agy at the user's word ("ask
tmux-plugins-agy for review now", 2026-12-14): the second review's fixes
hold; two edge findings, both fixed:

- edge: a job that had waited kept its reason while it ran, so `status`
  said a running job waits. Fixed: a start clears it; the log of runs
  keeps the last reason; guard `TestStartedJobShowsNoWait` (red: `sh runs
  exclusive` on a running job).
- edge: a relative `gitdir:` (a submodule, a worktree made with
  `--relative-paths`) gave the key `..`, shared across repositories.
  Fixed: it resolves from the `.git` file's folder, and only a
  `.git/worktrees/` gitdir counts as its main checkout's; guard
  `TestRepoRoot` (red: `repoRoot(.../repo/sub) = ..`).

## Notes

Design agreed with tmux-plugins-agy (2026-12-13/14): no cpuset pinning (a
test on this machine: a heavy build on the other cores slowed a
single-core benchmark by 8%, pinned or not; pinning saved 2 points and
needs root); no declared CPU, memory or duration; no rewriting of agents'
commands in hooks. The NVMe scheduler is `none`, so ionice does nothing.
