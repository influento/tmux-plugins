# w-tmux-revive-a-terminal-restores-onto-a-server-not-261212-0101 — tmux-revive: a terminal restores onto a server not yet restored, sessions or not

## Why

A tmux server that died comes back in full in the terminals that were on
it, each on its own session, also when something started a new server
before the first terminal opened (a plain `tmux` typed in the fallback
shell). dotfiles' tmux-attach runs `tmux-revive attach` again when its
client exits after a server died (outside, below); tmux-revive gives it
the restore, the session per terminal, and an exit code that says a retry
would only wait again.

User: "1. do all in 1 2. all in 1 3. if other approved Im ok do all in 1"
(2026-12-12). tmux-plugins-agy approved every entry and check, after the
fix that a reattach reads the restored snapshot's clients, not the newest
save's; dotfiles approved the interface (`--reattach`, exit 3) and made
D1 to D3.

## Entries

### feature: attach restores onto every server not yet marked ready

What changes: `tmux-revive attach` adds the newest snapshot to any server
without `@revive_ready`, sessions or not: the `bare()` gate goes. Sessions
and windows the server has stay as they are; a saved session whose name
the server has gets the windows it lacks (by `@revive_id`), as restore does
today. Saves stay blocked until the server is ready. An attach that waited
on the save lock while another restore ran checks `@revive_ready` again
under that lock and does not restore on top.

Checks:

- `go test ./tmux-revive/internal/conformance -run TestOpenRestoresOntoAServerNotYetRestored`
  prints `ok`: a server with a live session `proj-x` of 2 windows and no
  `@revive_ready`, a saved `proj-a`: a terminal restores once, the server
  has `proj-x` and `proj-a`, the terminal is on `proj-a`, and a second
  terminal does not restore again.
  pass 2026-12-12 e0ba166; pass 2026-12-12 8805bff
- `go test ./tmux-revive/internal/revive -run TestAttachBehindARestoreDoesNotRestoreAgain`
  prints `ok`: an attach that waits on the save lock, held by a restore
  that marks the server ready, restores 0 times.
  pass 2026-12-12 e0ba166; pass 2026-12-12 8805bff

Failed before: `attach_test.go:228: restores = 0, want 1`; `TestAttachBehindARestoreDoesNotRestoreAgain` did not compile (`too many arguments in call to r.Attach`).

Decision: to keep a new server empty on purpose, `tmux set -g @revive_ready 1`
before the first terminal; its near-empty snapshot then becomes the newest,
and `restore --from` still reaches the older ones.

Old test: tmux-revive/internal/conformance/attach_test.go — `TestOpenNeverRestoresOntoLiveWork` expected 0 restores onto a server with live work; it now expects the restore, and runs for tmux-revive only (dotfiles' bash tmux-attach keeps the old rule).
Old test: tmux-revive/internal/conformance/doc.go — the package comment named "never onto live work" among the kept rules; it now says tmux-revive parts from the script there, and that test runs tmux-revive alone.
Old test: tmux-revive/internal/revive/helpers_test.go — `TestBareAndLastUsed` also checked `bare()`, which goes; it is `TestLastUsed` now, without the windows count that only `bare()` read.

### feature: a retried attach lands each terminal on its own session

What changes: each save records each client's tty and session. A restore
keeps, on the server, the tty and session of each client in the snapshot
it restored from: the save right after a restore has no clients yet, and
the second and later terminals must still find theirs. `tmux-revive attach
--reattach` lands on the session that this terminal's tty had in that
kept list, when the server has it; else on the session used last, as
without the flag. Without `--reattach` attach never reads the tty: Linux
reuses `/dev/pts/N`, so a new window must not take an old client's
session. `tmux-revive --help` lists `--reattach`: tmux-attach passes it
only then.

Checks:

- `go test ./tmux-revive/internal/revive -run TestReattachLandsOnTheTtysSession`
  prints `ok`: clients on `proj-a` and `proj-b` are saved, the server dies;
  `attach --reattach` from `proj-a`'s tty restores and lands on `proj-a`,
  then `attach --reattach` from `proj-b`'s tty lands on `proj-b` without a
  second restore, and one from a tty with no saved client lands on the
  session used last.
  pass 2026-12-12 e0ba166; pass 2026-12-12 8805bff
- `go test ./tmux-revive/internal/revive -run TestAttachWithoutReattachIgnoresTheTty`
  prints `ok`: the same snapshot, `attach` without the flag from
  `proj-b`'s tty lands on the session used last.
  pass 2026-12-12 e0ba166; pass 2026-12-12 8805bff
- `go run ./tmux-revive --help | grep -c -- '--reattach'` prints a number
  of 1 or more.
  pass 2026-12-12 e0ba166; pass 2026-12-12 8805bff
- Person: on a demo server (its own `TMUX_TMPDIR` and `XDG_STATE_HOME`),
  three Ghostty windows run tmux-attach (with dotfiles' D1) on three
  sessions; `tmux kill-server` on the demo server; each window comes back
  on its own session, restored once.
  User: "dgf about demo. we see in live if shit will happen as they say. go on" (2026-12-12): not run; checked in live use.

Failed before: `snap.Clients undefined` and `too many arguments in call to r.Attach` (no compile); `--help` check printed `0`.

### feature: attach exits 3 when tmux does not answer

What changes: `tmux-revive attach` that gives up because the server takes
connections but does not answer exits 3, not 1, so tmux-attach gives the
plain shell at once and does not wait another 3 minutes on a retry.

Checks:

- `go test ./tmux-revive/internal/revive -run TestAttachFailsWhenServerDoesNotAnswer`
  prints `ok`, with the exit code 3.
  pass 2026-12-12 e0ba166; pass 2026-12-12 8805bff

Failed before: `attach exited exit status 1, want exit code 3`

Old test: tmux-revive/internal/revive/revive_test.go — `TestAttachFailsWhenServerDoesNotAnswer` expected any non-zero exit; it now expects 3.

Outside: dotfiles (its agent, agreed): D1 tmux-attach runs `tmux-revive attach`
once more when it exited non-zero, not 3, after 5 s or more (bash's
`SECONDS`), printing "tmux server exited, restoring", with `--reattach`
when `tmux-revive --help` lists it; a failed retry gives the plain shell,
exit 0 closes the window. D2 the messages say the server exited, and the
plain shell's says "Run tmux-attach to restore (plain tmux does not restore
on its own)." D3 `workstation/environment.d/10-local-bin.conf` puts
`~/.local/bin` first on the systemd user PATH.

## Review

Review 1 (at a911b89): no findings. After it, 8805bff only reformats a struct literal in attach_test.go (go-gate). The reviewer ran three script(1) terminals through kill-server and a D1-like retry: each came back on its own session after one restore; it also checked a plain `tmux` before the first terminal.

## Notes
