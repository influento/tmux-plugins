# w-jobgate-no-short-job-waits-long-every-agent-in-a-b-261214-1711 — jobgate: no short job waits long; every agent in a box; an events log

## Why

A short job (a 20 s gate) must never wait long behind long jobs or a
measurement, whichever agent runs it and whether its repository has
workshop or not. Today it can wait up to the 30 min cap in three ways
(a waiting exclusive, a full CPU, an aged long job). tmux-agent owns the
whole logic: it puts every agent in a box of its own, and jobgate decides
from what it sees there, registered or not. An events log keeps every
decision, so the history shows whether it is efficient, what to improve,
and every error.

Agreed with the jobgate agent, 2026-12-14; the deck:
https://claude.ai/artifact/39p7rtoi57vDADRhEGvXCS

User: "approve. build it here. use jobgate as 2nd brain and reviewer of what
you or the agent you will create to build it will do" (2026-12-14): the
entries and their checks, built on main, the jobgate agent reviewing.

## Entries

### spike: a cap on the other boxes keeps a measurement's timings

Questions:
- Does `cpu.max` on the other agents' scopes remove the 8-10% slowdown a
  build on the other cores gives a single-core benchmark? At 5% of a
  core, at 1%?
- Can the user write `cpu.max` of a `systemd-run --user --scope` scope
  without root here?
If no cap protects the timings: stop, and ask the user.

Findings (2026-12-14, this machine, load ~7 from other agents):
- A single-core Python benchmark (pinned to CPU 0, 15 runs each,
  interleaved in 3 rounds) beside an unpinned `go build -a std` loop in a
  user unit under `agents.slice`: alone (the unit frozen) median 0.612 s;
  beside the build +33%; the build capped at 5% of a core -8%, at 1% -8%
  (both within the alone runs' spread, 0.53-0.86 s: the other agents'
  load is the noise left). A 5% cap removes the build's effect; 1% is no
  better. The cap is 5%.
- The CPU controller is off under `agents.slice` until a unit there has a
  CPU setting: `systemctl --user set-property --runtime UNIT CPUQuota=N%`
  turns it on and writes `cpu.max`. After that the user writes `cpu.max`
  and `cgroup.freeze` directly, without root.
- The machine's guard hook refuses `systemd-run` from an agent's shell; the
  user started the test unit by hand. The launcher's own call is not an
  agent's shell command.
### feature: an events log, and stats that judge the rules

What changes: `$XDG_STATE_HOME/jobgate/events.jsonl`, one JSON line per
event, moved to `.old` past 16 MiB. Every line has `ts`, `event`,
`job_id`. Events: `ask` (key, kind, class short/long/unknown, expected
ms, window, pane, box, boxed), `wait` (`reason_code`: exclusive, cooldown,
cpu_full, mem_low, queue; only when it changes), `start` (waited ms, CPU
stall, memory available, running count), `end` (run ms, exit, CPU ms,
forced, released), `cap_on`/`cap_off` (sample, boxes, each box's CPU ms
and throttled ms, `off_reason` end/released/recovered), `sample` (length,
gap before, jobs held, CPU stall at start and end), `error` (where, what).
`runs.jsonl` gains class, expected ms, held ms. `jobgate log [--since D]
[--json]` reads the events. Each `stats` section comes with the step that
writes its events: here, short and long jobs' waits (p50, p90, worst,
against the 2 min target) and errors by kind.

Checks:
- After `jobgate run -- true`, `jobgate log --json` shows an `ask`, a
  `start` and an `end` line with one `job_id`.
  pass, 2026-12-14, 39bd811
- A heavy job held by an exclusive one writes one `wait` line with
  `reason_code` `exclusive`, and no second one while the reason stays.
  pass, 2026-12-14, 39bd811
- An unreadable jobs folder writes an `error` line.
  pass, 2026-12-14, 39bd811
- `events.jsonl` past 16 MiB moves to `events.jsonl.old`.
  pass, 2026-12-14, 39bd811
- `jobgate stats` shows the short jobs' wait p50, p90 and worst, and the
  2 min target beside them.
  pass, 2026-12-14, 39bd811

Failed before: `jobgate: unknown command "log"`; `jobgate stats` printed
no SHORT JOBS line (its first line: `RUNS  WAIT p50  p90  worst ...`).
Old test: jobgate/internal/cli/run_test.go — TestStats reads `stats
--json` as an object now (its `keys` are the old list); same expectations.
Old test: jobgate/internal/gate/decide_test.go and runs_test.go — call
`Decide` through its verdict, and `Classify` for the expected time; same
expectations.

### feature: every agent runs in a box of its own

What changes: tmux-agent's launcher runs each agent in
`agents.slice/agent-<n>.scope` (`systemd-run --user --scope`); a machine
without it starts the agent as before. `tmux-agent list --json` and
jobgate's `ask` line name the box.

Checks:
- An agent the launcher starts, and a process that agent starts, are in
  the same `agent-<n>.scope` (`/proc/<pid>/cgroup`).
  pass, 2026-12-14, b7f7c6f
- Without `systemd-run`, the agent starts as before, and jobgate's `ask`
  line has `boxed: false`.
  pass, 2026-12-14, b7f7c6f
- `tmux-agent list --json` shows each agent's box.
  pass, 2026-12-14, b7f7c6f

Failed before: `check-box.sh` on the binaries of b58b969: `FAIL: the pane's
box: , want agent-2685980.scope`, and the same for the agent, its child and
`list --json`.

Decision: the launcher makes its box through systemd's D-Bus call
`StartTransientUnit` (busctl), not the scope command: that one starts a
process of its own and cannot move the running launcher. "Without" the
scope command in the check means a machine without the user's systemd (no
busctl, or no answer within 2 s): the agent starts as before, with no box.
Tests: `TestRunAsksForABox` (the launcher asks for its box; with no answer
the agent runs as before), `TestListBox`, `TestAskWithoutBox` (jobgate),
`TestInCgroup`; the real machine: `tmux-agent/scripts/check-box.sh`.

### feature: a short job never waits for a full CPU or a long job

What changes: a job whose expected time (median of its key's last runs)
is 1 min or less, or whose key has no runs, is short: it starts at once
while the CPU is full. A long job queues then, shortest first, aging only
among long jobs. Memory below the floor holds every new job: a short one
5 min at most, a long one 30.

Checks:
- With CPU stall at 60%, a job with no runs starts at once, and a job
  whose key's median is 10 min waits with `reason_code` `cpu_full`.
  pass, 2026-12-14, 51aa6cf
- A long job that has waited 25 min does not start before a short job
  that waits beside it.
  pass, 2026-12-14, 51aa6cf
- With memory below the floor, a short job waits, then starts after
  5 min with `forced` in its `end` line.
  pass, 2026-12-14, 51aa6cf
- `jobgate stats` counts the jobs that counted as short and ran over
  1 min, apart from the unknown ones.
  pass, 2026-12-14, 51aa6cf

Tests: `TestFullCPUShortStartsLongWaits` (cli, check 1),
`TestDecideShortAndLong` (gate: checks 2 and 3, with a fixed clock: the
5 min and the 25 min cannot run for real), `TestStatsRanLong` (cli,
check 4).

Failed before:
- `TestFullCPUShortStartsLongWaits`: `job [jobgate run --key repo new -- true] still runs after 5s`
- `TestDecideShortAndLong`: `Decide = start true forced false reason "" (), want false false "queue"` (the long job that waited 25 min),
  `Decide = start false forced false reason "mem_low" (memory low: 2.0 GiB free), want true true "mem_low"`
- `TestStatsRanLong`: `stats --json: short_ran_long 0, new_ran_long 0, want 2 and 1`

Old test: jobgate/internal/gate/decide_test.go — `TestDecideHeavy` expected
a 1 min job to wait at 80% CPU stall, a 20 min job that waited 25 min to
go before a new 1 min one, and that 1 min job to wait; now the CPU case
is the 20 min job's, the long job waits and the short one goes first.
`TestDecideFullThenShortestFirst` expected the 1 min job to wait on a
full CPU; now it starts. The entry changes both: a short job never waits
for a full CPU or a long job.

### feature: a measurement caps the other boxes for one sample

What changes: `--exclusive` is one sample, `--max` 2 min by default. It
starts at once, only behind another exclusive run, and caps every other
agent's box (`cpu.max`, the spike's value) while it runs; new registered
jobs wait for it. After a sample that held a job or throttled a box, the
next exclusive run waits a gap as long as that sample. The caps go at the
sample's end, at `--max`, and when its holder dies (the next jobgate call
and tmux-agent's sweep). Without boxes, an exclusive run waits for the
running registered jobs, as today. `jobgate stats` adds samples: count,
length, gaps, boxes capped and their throttled time.

Checks:
- An exclusive run starts at once beside a running heavy job, caps every
  other agent's box and not its own, and removes the caps at its end.
  pass, 2026-12-14, dc00f9c
- A heavy job asked during a sample starts at the sample's end, at most
  `--max` after its ask.
  pass, 2026-12-14, dc00f9c
- After a sample that held a job, the next exclusive run waits a gap as
  long as that sample; after one that held and throttled nothing, it
  starts at once.
  pass, 2026-12-14, dc00f9c
- After the holder of a sample is killed with SIGKILL, the caps are gone
  within 10 s, and the `cap_off` line says `recovered`.
  pass, 2026-12-14, dc00f9c
- Without boxes, an exclusive run waits for a running heavy job, as
  today.
  pass, 2026-12-14, dc00f9c

Tests: `TestSampleCapsOtherBoxes`, `TestHeavyStartsAtSampleEnd`,
`TestGapAfterSample`, `TestKilledSampleUncaps` (cli, a fake cgroup tree;
checks 1-4), `TestExclusiveWaitsForRunningHeavy` (check 5, old),
`TestDecideSample` (gate), `TestStatsSamples`; the real cgroups:
`tmux-agent/scripts/check-box.sh` caps and uncaps a real box.

Failed before (the tests on 6d4dc62, with only the names they need):
- `TestSampleCapsOtherBoxes`: `the exclusive run began 2.013955342s after it was asked, beside a heavy job in another box: want at once`
- `TestGapAfterSample`: `an exclusive run after a 1 s sample that held a job took 3.174227ms: want a gap of about 1 s`
- `TestKilledSampleUncaps`: `agent-2's cpu.max during the sample: "max 100000", want "5000 100000"`
- `TestHeavyStartsAtSampleEnd` passed there: the old exclusive run held
  heavy jobs until its end or `--max` too. What the entry changes there is
  the default `--max`, 20 min to 2 min, which no test runs.

User: on the 2 min default without a test, and on the release and the
archive (2026-12-14): "If we are done, then yes, you can release that
shit. Default check. Yeah, release check, whatever do. Archive shit, you
know what to do, my friend. Go on."

Decision: the caps of a holder that died go through the holder's guard
(`jobgate guard ID`, its own session, a look each 0.5 s) and each
jobgate decision, not tmux-agent's sweep: the guard needs no other
program to run within the 10 s, and tmux-agent stays without jobgate's
files.

Decision: a waiting exclusive run holds new heavy jobs only while it
waits for running jobs no cap reaches (without boxes: all of them);
waiting for a gap or another exclusive run, it holds none.

Old test: jobgate/internal/gate/decide_test.go — `TestDecideHeavy`'s
"behind a waiting exclusive" expected every waiting exclusive run to
hold a heavy job; now only one that waits for running jobs does, and two
cases show that a wait for a gap or another exclusive run holds nothing.

## Review

Step reviews by the jobgate agent (the user's word: it reviews each step).

Step 1 (39bd811):
- real, fixed: exclusive runs counted in the short and long jobs' waits;
  only heavy jobs count now (guard: TestStatsShortTarget with an
  exclusive run in its input).
- edge, fixed: a machine that cannot be read wrote an error event at each
  200 ms look of a wait; now once per job and error (guard:
  TestMachineErrorOncePerWait).
- edge, fixed: a job ended by a signal while it waited showed `ran 0s` in
  `jobgate log`; it shows how long it waited (guard:
  TestSignalledEndShowsWait). `tmux-agent report` errors now carry the
  job's id.

Step 2 (b7f7c6f), by the jobgate agent:
- real, fixed: the login shell after a run (`--then-shell`) stayed in the
  agent's box, so a measurement's cap would have slowed the user's plain
  shell. The launcher now moves to `tmux-shell-<pid>.scope` in the slice
  it came from before it becomes the shell (tmux's pane scope is gone by
  then). Guard: `check-box.sh`, failed before with `FAIL: the box of the
  shell after the run: agent-2859228.scope, want` (empty).
- edge, fixed: a cgroup below a box did not count as the box; `InCgroup`
  now finds `agents.slice/agent-*.scope` anywhere in the path (guard:
  `TestInCgroup`, "a cgroup below a box").
- edge, left: systemd moving the launcher just after the 2 s limit leaves
  the agent in its box with no `@agent_box`; step 4's caps go by the
  cgroup tree, not the option, so it is still capped.

Step 3 (51aa6cf), by the jobgate agent:
- edge, fixed: `--wait-max 0` (never forced) still forced a short job
  past low memory at 5 min; the 5 min cap now only shortens a longer
  cap (guard: `TestDecideShortAndLong`, "a short job with no wait cap",
  failed before with `want false false "mem_low"`).
- checked: a short job waits only for an exclusive (until step 4) or low
  memory; short jobs wait only while those hold, so they cannot starve a
  long one; a job file from an older jobgate counts as short.

Step 4 (dc00f9c), by the jobgate agent:
- real, fixed: a sample whose command could not start (exit 127) left
  its caps for the guard, logged as `recovered`; the uncap now runs on
  every way out of the command (guard: `TestMissingCommandUncaps`, failed
  before with `agent-2's cpu.max once the run exited: "5000 100000"`).
- real, fixed: `Cap` wrote `cpu.max` before `gate.caps`, so a death or a
  failed write in between left caps that no record named, for good. The
  record now comes first (guard: `TestCapRecordsFirst`, failed before
  with `agent-2's cpu.max: "5000 100000" ... capped with no record`).
- edge, fixed: the guard took a released holder for a live one, and a
  broken `gate.caps` made it log twice a second; it now lifts the caps
  once its holder does not run, and logs each error once.
- edge, left: a box made during a sample runs uncapped for that sample;
  an older jobgate (v0.6.1) waits behind an exclusive that waits for a
  gap, until it is upgraded.

The whole item (535378a..3959b4c), by the jobgate-review agent, at the
user's word; fixed with the jobgate agent, by the bugfix skill:
- real, fixed (class A): a jobgate outside the user's systemd that
  recovered a dead holder's caps wrote to relative paths, dropped
  `gate.caps`, and left the boxes capped for good. Cause: `Uncap` wrote
  through the caller's boxes, not the slice the caps were made in. The
  caps now record their slice. Repro: the reviewer's script (a sample in
  a boxed proc, `kill -9`, then a run from `/system.slice/cron.service`)
  printed `after unboxed recover agent-2 cpu.max: 5000 100000`, now `max
  100000`. Guard: `TestUncapFromOutsideTheBoxes`, failed before with
  `agent-2's cpu.max after an uncap from outside the boxes: "5000 100000"`.
- real, fixed (class A): at `--max` the holder said released before it
  lifted its caps, so a decision in between logged them `recovered`.
  Cause: the order. Now the caps go first. Repro: the reviewer's script
  (the lock held across the `--max` mark) printed `off_reason:
  "recovered"`, now `"released"`. Guard: `TestReleaseUncapsFirst`, failed
  before with `the holder is released while its caps are on`.
- edge, fixed: a `Cap` that wrote no record still logged `cap_on` and
  started a guard; now neither.
- edge, fixed: the shell after a run went to a new scope even when its
  origin lived on (a parent shell's scope, tmux's own service); it now
  goes back there first. Guard: `check-box.sh`, "a run with a live
  origin", failed before with `.../app.slice/tmux-shell-3304612.scope,
  want .../app.slice/tmux-spawn-....scope`.
- edge, left (the jobgate agent agrees): `Uncap` drops `gate.caps` when a
  `cpu.max` write fails for a reason other than a gone box; the error is
  logged. A retry would log a `cap_off` at each decision.

## Notes
