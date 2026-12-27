package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/lockfile"
	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// While one tmux-agent holds the job lock, another cannot take it.
func TestLockJobsExcludes(t *testing.T) {
	t.Parallel()
	env := map[string]string{"XDG_RUNTIME_DIR": t.TempDir(), "HOME": t.TempDir()}
	a := newApp("test", io.Discard, io.Discard, func(k string) string { return env[k] })
	path := filepath.Join(env["XDG_RUNTIME_DIR"], "tmux-agent", "jobs.lock")

	unlock, err := a.lockJobs(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if again, ok, err := lockfile.TryLock(path); err != nil {
		t.Fatal(err)
	} else if ok {
		again()
		t.Error("the job lock was free while lockJobs held it")
	}
	unlock()
	// A concurrent test that forks while lockJobs holds the fd briefly keeps
	// the lock until exec closes the fd; Lock waits past that window.
	waitCtx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	again, err := lockfile.Lock(waitCtx, path)
	if err != nil {
		t.Fatalf("the job lock after unlock: %v; want free", err)
	}
	again()
}

// TestRunWatchWorkerLongLineDoesNotHang: a stdout line over the 256 KiB
// scanner limit logs the scanner error, terminates the child instead of
// deadlocking on cmd.Wait, and cleans up the job.
func TestRunWatchWorkerLongLineDoesNotHang(t *testing.T) {
	t.Parallel()
	stateHome := t.TempDir()
	runtimeDir := t.TempDir()
	env := map[string]string{
		"XDG_STATE_HOME":  stateHome,
		"XDG_RUNTIME_DIR": runtimeDir,
		"HOME":            t.TempDir(),
	}
	a := newApp("test", io.Discard, io.Discard, func(k string) string { return env[k] })

	j := store.ManagedJob{
		ID:      "j-longline",
		Kind:    agent.JobKindWatch,
		Command: []string{"sh", "-c", `head -c 350000 /dev/zero | tr '\0' 'a'; sleep 60`},
		Cwd:     t.TempDir(),
	}
	if err := a.env.Store.SaveJob(j); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	done := make(chan error, 1)
	go func() { done <- a.runWatchWorker(ctx, j) }()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("runWatchWorker: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("runWatchWorker hung on a line exceeding the scanner limit")
	}

	if _, ok, err := a.env.Store.LoadJob(j.ID); err != nil {
		t.Fatalf("LoadJob: %v", err)
	} else if ok {
		t.Fatalf("job %s still present in store after scanner error", j.ID)
	}

	logData, err := os.ReadFile(a.logPath)
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	if !strings.Contains(string(logData), "job j-longline: read stdout:") || !strings.Contains(string(logData), "token too long") {
		t.Fatalf("log = %q, want scanner token-too-long error for j-longline", string(logData))
	}
}

// TestRunWatchWorkerCancelDuringDelivery: cancelling sigCtx while
// deliverPrompt is waiting for a receipt aborts delivery promptly instead of
// blocking until receiptWait/promptDeliverTimeout expires.
func TestRunWatchWorkerCancelDuringDelivery(t *testing.T) {
	t.Parallel()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	caller := s.Display(t, "proj-a:0.0", "#{pane_id}")
	claude := filepath.Join(t.TempDir(), "claude")
	if err := os.Symlink("/bin/bash", claude); err != nil {
		t.Fatal(err)
	}
	// A fake claude pane that draws an idle prompt and never sends a
	// UserPromptSubmit hook, so deliverPrompt blocks in receipt().
	pane := s.MustTmux(t, "new-window", "-d", "-t", "proj-a:", "-P", "-F", "#{pane_id}",
		claude, "-c", `printf '──────\r\n❯\r\n──────\r\n'; while read -r _; do :; done`)
	s.WaitForContent(t, pane, "❯")
	s.MustTmux(t, "set-option", "-p", "-t", pane, "@agent", "claude")
	s.MustTmux(t, "set-option", "-p", "-t", pane, "@agent_session", "sess-1")

	env := map[string]string{
		"TMUX":            s.Socket + "," + s.Display(t, caller, "#{pid}") + ",0",
		"TMUX_PANE":       caller,
		"XDG_RUNTIME_DIR": s.RuntimeDir,
		"XDG_STATE_HOME":  s.StateHome,
		"HOME":            s.Home,
	}
	a := newApp("test", io.Discard, io.Discard, func(k string) string { return env[k] })
	a.tmux, a.core.Tmux, a.env.Tmux = s.Client, s.Client, s.Client

	j := store.ManagedJob{
		ID:      "j-cancel",
		Kind:    agent.JobKindWatch,
		Pane:    pane,
		Command: []string{"sh", "-c", "echo event-one; sleep 60"},
		Cwd:     s.Home,
	}
	if err := a.env.Store.SaveJob(j); err != nil {
		t.Fatal(err)
	}

	sigCtx, cancelSig := context.WithCancel(t.Context())
	defer cancelSig()

	done := make(chan error, 1)
	go func() { done <- a.runWatchWorker(sigCtx, j) }()

	// Wait until deliverPrompt has claimed the pane and entered typing/receipt.
	tmuxtest.WaitFor(t, 5*time.Second, "pane claimed as working", func() bool {
		return s.Display(t, pane, "#{@attention}") == string(attention.Working)
	})

	start := time.Now()
	cancelSig()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("runWatchWorker: %v", err)
		}
	case <-time.After(4 * time.Second):
		t.Fatalf("runWatchWorker did not exit promptly after sigCtx cancel (waited %s)", time.Since(start))
	}

	if _, ok, err := a.env.Store.LoadJob(j.ID); err != nil {
		t.Fatalf("LoadJob: %v", err)
	} else if ok {
		t.Fatalf("job %s still present in store after cancel", j.ID)
	}
	if got := s.Display(t, pane, "#{@attention}"); got != "" {
		t.Errorf("pane @attention after cancel = %q, want none", got)
	}
}

func readHeldPromptTexts(t *testing.T, runtimeDir, serverPID, pane string) []string {
	t.Helper()
	p := filepath.Join(runtimeDir, "tmux-agent", "prompts-"+serverPID+"-"+strings.TrimPrefix(pane, "%")+".json")
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read held prompts %s: %v", p, err)
	}
	var ps []struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(data, &ps); err != nil {
		t.Fatalf("unmarshal held prompts: %v (%s)", err, string(data))
	}
	out := make([]string, len(ps))
	for i, item := range ps {
		out[i] = item.Text
	}
	return out
}

func startWorkingWatchPane(t *testing.T) (*tmuxtest.Server, *app, string, string) {
	t.Helper()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	caller := s.Display(t, "proj-a:0.0", "#{pane_id}")
	serverPID := s.Display(t, caller, "#{pid}")
	claude := filepath.Join(t.TempDir(), "claude")
	if err := os.Symlink("/usr/bin/sleep", claude); err != nil {
		t.Fatal(err)
	}
	pane := s.MustTmux(t, "new-window", "-d", "-t", "proj-a:", "-P", "-F", "#{pane_id}", claude, "60")
	tmuxtest.WaitFor(t, 3*time.Second, "pane runs claude", func() bool {
		return s.Display(t, pane, "#{pane_current_command}") == "claude"
	})
	s.MustTmux(t, "set-option", "-p", "-t", pane, "@agent", "claude")
	s.MustTmux(t, "set-option", "-p", "-t", pane, "@agent_session", "sess-1")
	// Mark the agent working so deliverPrompt holds prompts deterministically.
	s.MustTmux(t, "set-option", "-p", "-t", pane, "@attention", string(attention.Working))

	env := map[string]string{
		"TMUX":            s.Socket + "," + serverPID + ",0",
		"TMUX_PANE":       caller,
		"XDG_RUNTIME_DIR": s.RuntimeDir,
		"XDG_STATE_HOME":  s.StateHome,
		"HOME":            s.Home,
	}
	a := newApp("test", io.Discard, io.Discard, func(k string) string { return env[k] })
	a.tmux, a.core.Tmux, a.env.Tmux = s.Client, s.Client, s.Client
	return s, a, pane, serverPID
}

// TestRunWatchWorkerStartFailureReportsToAgent: a watch command that fails to
// start reports the error to its target agent and cleans up the job.
func TestRunWatchWorkerStartFailureReportsToAgent(t *testing.T) {
	t.Parallel()
	s, a, pane, serverPID := startWorkingWatchPane(t)

	j := store.ManagedJob{
		ID:      "j-startfail",
		Kind:    agent.JobKindWatch,
		Pane:    pane,
		Name:    "missing",
		Command: []string{filepath.Join(t.TempDir(), "does-not-exist")},
		Cwd:     s.Home,
	}
	if err := a.env.Store.SaveJob(j); err != nil {
		t.Fatal(err)
	}
	if err := a.runWatchWorker(t.Context(), j); err != nil {
		t.Fatalf("runWatchWorker: %v", err)
	}
	if _, ok, err := a.env.Store.LoadJob(j.ID); err != nil {
		t.Fatalf("LoadJob: %v", err)
	} else if ok {
		t.Fatalf("job %s still present in store after start failure", j.ID)
	}
	texts := readHeldPromptTexts(t, s.RuntimeDir, serverPID, pane)
	if len(texts) != 1 || !strings.HasPrefix(texts[0], "[job j-startfail missing] failed to start: ") {
		t.Fatalf("held prompts = %q, want one failed-to-start notice", texts)
	}
}

// TestRunWatchWorkerExitReportsToAgent: a watch command that exits delivers
// its exit code (and stderr, if any) to its target agent after stdout lines.
func TestRunWatchWorkerExitReportsToAgent(t *testing.T) {
	t.Parallel()
	s, a, pane, serverPID := startWorkingWatchPane(t)

	jFail := store.ManagedJob{
		ID:      "j-fail",
		Kind:    agent.JobKindWatch,
		Pane:    pane,
		Command: []string{"sh", "-c", "echo event-one; echo watch-boom >&2; exit 2"},
		Cwd:     s.Home,
	}
	if err := a.env.Store.SaveJob(jFail); err != nil {
		t.Fatal(err)
	}
	if err := a.runWatchWorker(t.Context(), jFail); err != nil {
		t.Fatalf("runWatchWorker (fail): %v", err)
	}
	if _, ok, err := a.env.Store.LoadJob(jFail.ID); err != nil {
		t.Fatalf("LoadJob: %v", err)
	} else if ok {
		t.Fatalf("job %s still present in store after exit", jFail.ID)
	}

	jOK := store.ManagedJob{
		ID:      "j-ok",
		Kind:    agent.JobKindWatch,
		Pane:    pane,
		Command: []string{"sh", "-c", "echo all-good"},
		Cwd:     s.Home,
	}
	if err := a.env.Store.SaveJob(jOK); err != nil {
		t.Fatal(err)
	}
	if err := a.runWatchWorker(t.Context(), jOK); err != nil {
		t.Fatalf("runWatchWorker (ok): %v", err)
	}
	if _, ok, err := a.env.Store.LoadJob(jOK.ID); err != nil {
		t.Fatalf("LoadJob: %v", err)
	} else if ok {
		t.Fatalf("job %s still present in store after exit", jOK.ID)
	}

	texts := readHeldPromptTexts(t, s.RuntimeDir, serverPID, pane)
	want := []string{
		"[job j-fail] event-one",
		"[job j-fail] exited 2\nwatch-boom",
		"[job j-ok] all-good",
		"[job j-ok] exited 0",
	}
	if len(texts) != len(want) {
		t.Fatalf("held prompts = %q, want %q", texts, want)
	}
	for i := range want {
		if texts[i] != want[i] {
			t.Errorf("held prompt[%d] = %q, want %q", i, texts[i], want[i])
		}
	}
}

// killLeftBehind kills, at the test's end, the process whose id a job's
// command wrote to pidFile.
func killLeftBehind(t *testing.T, pidFile string) {
	t.Helper()
	t.Cleanup(func() {
		data, err := os.ReadFile(pidFile)
		if err != nil {
			t.Errorf("read pid of the process left behind: %v", err)
			return
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
		if err != nil {
			t.Errorf("pid of the process left behind: %v", err)
			return
		}
		_ = syscall.Kill(pid, syscall.SIGKILL)
	})
}

// TestRunShellWorkerReportsExitPastDaemon: a command that exits 0 and leaves a
// process holding its output still reports that exit and its output.
func TestRunShellWorkerReportsExitPastDaemon(t *testing.T) {
	t.Parallel()
	s, a, pane, serverPID := startWorkingWatchPane(t)
	pidFile := filepath.Join(t.TempDir(), "pid")
	killLeftBehind(t, pidFile)

	j := store.ManagedJob{
		ID:      "j-daemon",
		Kind:    agent.JobKindShell,
		Pane:    pane,
		Command: []string{"sh", "-c", `sleep 60 & echo $! > "$0"; echo started`, pidFile},
		Cwd:     s.Home,
	}
	if err := a.env.Store.SaveJob(j); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() { done <- a.runShellWorker(t.Context(), j) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("runShellWorker: %v", err)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("runShellWorker waits on a process its command left behind")
	}

	texts := readHeldPromptTexts(t, s.RuntimeDir, serverPID, pane)
	if want := "[job j-daemon] exited 0\nstarted"; len(texts) != 1 || texts[0] != want {
		t.Fatalf("held prompts = %q, want %q", texts, want)
	}
}

// TestRunShellWorkerCutsOutputBetweenCharacters: output past the limit that
// would be cut inside a character reaches the agent from the next one on.
func TestRunShellWorkerCutsOutputBetweenCharacters(t *testing.T) {
	t.Parallel()
	s, a, pane, serverPID := startWorkingWatchPane(t)

	j := store.ManagedJob{
		ID:      "j-cut",
		Kind:    agent.JobKindShell,
		Pane:    pane,
		Command: []string{"printf", "%s", strings.Repeat("é", jobOutputLimit) + "x"},
		Cwd:     s.Home,
	}
	if err := a.env.Store.SaveJob(j); err != nil {
		t.Fatal(err)
	}
	if err := a.runShellWorker(t.Context(), j); err != nil {
		t.Fatalf("runShellWorker: %v", err)
	}

	texts := readHeldPromptTexts(t, s.RuntimeDir, serverPID, pane)
	want := "[job j-cut] exited 0\n" + strings.Repeat("é", jobOutputLimit/2-1) + "x"
	if len(texts) != 1 || texts[0] != want {
		t.Fatalf("held prompts = %q, want %q", texts, want)
	}
}

func TestTailBuffer(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		writes []string
		want   string
	}{
		{"all kept", []string{"é€"}, "é€"},
		{"cut between characters", []string{"aé€"}, "é€"},
		{"cut inside a character in one write", []string{"😀abcd"}, "abcd"},
		{"cut inside a character across writes", []string{"é€", "a"}, "€a"},
		{"character split between writes", []string{"abcd\xe2", "\x82\xac"}, "cd€"},
		{"uncut output stays as written", []string{"\x80\x80"}, "\x80\x80"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			b := &tailBuffer{limit: 5}
			for _, w := range c.writes {
				if n, err := b.Write([]byte(w)); n != len(w) || err != nil {
					t.Fatalf("Write(%q) = %d, %v", w, n, err)
				}
			}
			if got := b.String(); got != c.want {
				t.Errorf("String() = %q, want %q", got, c.want)
			}
		})
	}
}

// waitResultRetry waits until job id has failed to deliver its result.
func waitResultRetry(t *testing.T, a *app, id string) {
	t.Helper()
	tmuxtest.WaitFor(t, 5*time.Second, "a failed delivery", func() bool {
		data, _ := os.ReadFile(a.logPath)
		return strings.Contains(string(data), "job "+id+": result not delivered")
	})
}

// TestJobResultKeptUntilDelivered: a result whose agent cannot take it keeps
// its job, and goes in once the agent can.
func TestJobResultKeptUntilDelivered(t *testing.T) {
	t.Parallel()
	s, a, pane, serverPID := startWorkingWatchPane(t)
	// A pane that is to close takes no prompt.
	s.MustTmux(t, "set-option", "-p", "-t", pane, attention.OptClosing, strconv.FormatInt(time.Now().UnixMilli(), 10))

	j := store.ManagedJob{ID: "j-keep", Kind: agent.JobKindShell, Pane: pane, Command: []string{"echo", "result"}, Cwd: s.Home}
	if err := a.env.Store.SaveJob(j); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- a.runShellWorker(t.Context(), j) }()
	waitResultRetry(t, a, j.ID)
	if _, ok, err := a.env.Store.LoadJob(j.ID); err != nil || !ok {
		t.Fatalf("the job of an undelivered result: ok %v, err %v, want it kept", ok, err)
	}

	s.MustTmux(t, "set-option", "-p", "-u", "-t", pane, attention.OptClosing)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("runShellWorker: %v", err)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("the result was not delivered once the agent could take it")
	}
	texts := readHeldPromptTexts(t, s.RuntimeDir, serverPID, pane)
	if want := "[job j-keep] exited 0\nresult"; len(texts) != 1 || texts[0] != want {
		t.Errorf("held prompts = %q, want %q once", texts, want)
	}
	if _, ok, err := a.env.Store.LoadJob(j.ID); err != nil || ok {
		t.Errorf("the job of a delivered result: ok %v, err %v, want it gone", ok, err)
	}
}

// TestJobResultCancelledWhileKept: a cancel ends a job that waits to deliver
// its result.
func TestJobResultCancelledWhileKept(t *testing.T) {
	t.Parallel()
	s, a, pane, _ := startWorkingWatchPane(t)
	// A pane that is to close takes no prompt.
	s.MustTmux(t, "set-option", "-p", "-t", pane, attention.OptClosing, strconv.FormatInt(time.Now().UnixMilli(), 10))

	j := store.ManagedJob{ID: "j-drop", Kind: agent.JobKindShell, Pane: pane, Command: []string{"true"}, Cwd: s.Home}
	if err := a.env.Store.SaveJob(j); err != nil {
		t.Fatal(err)
	}
	sigCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- a.runShellWorker(sigCtx, j) }()
	waitResultRetry(t, a, j.ID)
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("runShellWorker: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a cancelled job still waits to deliver its result")
	}
	if _, ok, err := a.env.Store.LoadJob(j.ID); err != nil || ok {
		t.Errorf("the cancelled job: ok %v, err %v, want it gone", ok, err)
	}
}

// TestJobResultJoinedToDraftGivenOnce: a result that the agent took together
// with other text is not given again.
func TestJobResultJoinedToDraftGivenOnce(t *testing.T) {
	t.Parallel()
	s, a, pane, _ := startWorkingWatchPane(t)
	got := filepath.Join(t.TempDir(), "got")
	// The pane's stub shows an empty input box, and tells of each line it
	// reads as a prompt of other text.
	stub := s.Display(t, pane, "#{pane_start_command}")
	stub = strings.Trim(strings.Fields(stub)[0], `"`)
	if err := os.Remove(stub); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/bin/bash", stub); err != nil {
		t.Fatal(err)
	}
	s.MustTmux(t, "respawn-pane", "-k", "-t", pane, stub, "-c", `printf '──────\r\n❯\r\n──────\r\n'
while read -r l; do
  echo "$l" >> "$0"
  tmux set-option -p -t "$TMUX_PANE" @agent_prompt_got "$(( $(date +%s%3N) + 1000 )) other"
done`, got)
	s.WaitForContent(t, pane, "❯")
	s.MustTmux(t, "set-option", "-p", "-u", "-t", pane, "@attention")

	j := store.ManagedJob{ID: "j-joined", Kind: agent.JobKindShell, Pane: pane, Command: []string{"true"}, Cwd: s.Home}
	if err := a.env.Store.SaveJob(j); err != nil {
		t.Fatal(err)
	}
	if err := a.runShellWorker(t.Context(), j); err != nil {
		t.Fatalf("runShellWorker: %v", err)
	}
	data, err := os.ReadFile(got)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(data), "[job j-joined] exited 0"); n != 1 {
		t.Errorf("the agent got the result %d times, want once: %q", n, data)
	}
	logged, _ := os.ReadFile(a.logPath)
	if !strings.Contains(string(logged), "the agent got other text") || strings.Contains(string(logged), "result not delivered") {
		t.Errorf("log = %q, want the joined text told, and no other try", logged)
	}
}

// TestRunShellWorkerCancelPastDaemon: a cancelled job ends though a process
// outside its process group, which no signal reaches, holds its output.
func TestRunShellWorkerCancelPastDaemon(t *testing.T) {
	t.Parallel()
	env := map[string]string{
		"XDG_STATE_HOME":  t.TempDir(),
		"XDG_RUNTIME_DIR": t.TempDir(),
		"HOME":            t.TempDir(),
	}
	a := newApp("test", io.Discard, io.Discard, func(k string) string { return env[k] })
	pidFile := filepath.Join(t.TempDir(), "pid")
	killLeftBehind(t, pidFile)

	j := store.ManagedJob{
		ID:      "j-cancel-daemon",
		Kind:    agent.JobKindShell,
		Command: []string{"sh", "-c", `setsid sh -c 'echo $$ > "$0"; exec sleep 60' "$0" & sleep 60`, pidFile},
		Cwd:     t.TempDir(),
	}
	if err := a.env.Store.SaveJob(j); err != nil {
		t.Fatal(err)
	}

	sigCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- a.runShellWorker(sigCtx, j) }()
	tmuxtest.WaitFor(t, 5*time.Second, "the daemon's pid", func() bool {
		data, _ := os.ReadFile(pidFile)
		return strings.HasSuffix(string(data), "\n")
	})
	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("runShellWorker: %v", err)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("cancelled runShellWorker waits on a process its command left behind")
	}
	if _, ok, err := a.env.Store.LoadJob(j.ID); err != nil {
		t.Fatalf("LoadJob: %v", err)
	} else if ok {
		t.Fatalf("job %s still present in store after cancel", j.ID)
	}
}

// TestGiveAndCancelRefuseNoJob: give and cancel of a job that is missing, or
// whose process died, exit exitNoAgent and leave the job lock to the next
// command. The dead one's record and its pane's label go.
func TestGiveAndCancelRefuseNoJob(t *testing.T) {
	t.Parallel()
	s, a, pane, _ := startWorkingWatchPane(t)

	refused := func(what, id string, err error) {
		t.Helper()
		ce, ok := errors.AsType[*codeError](err)
		if !ok || ce.code != exitNoAgent || ce.msg != "no job "+id {
			t.Errorf("%s: error %v, want exit %d, no job %s", what, err, exitNoAgent, id)
		}
	}
	for _, tc := range []struct {
		name string
		run  func(id string) error
	}{
		{"give", func(id string) error { return a.jobGive([]string{id, pane}) }},
		{"cancel", func(id string) error { return a.jobCancel([]string{id}) }},
	} {
		refused(tc.name+" missing", "j-missing", tc.run("j-missing"))

		j := store.ManagedJob{
			ID: "j-dead", Kind: agent.JobKindShell, Pane: pane, Command: []string{"true"},
			PID: os.Getpid(), StartTicks: agent.ProcStart(os.Getpid()),
		}
		if err := a.env.Store.SaveJob(j); err != nil {
			t.Fatal(err)
		}
		if err := a.env.SyncPaneJobsLabel(t.Context(), pane); err != nil {
			t.Fatal(err)
		}
		if got := s.Display(t, pane, "#{@labels}"); !strings.Contains(got, `"jobs"`) {
			t.Fatalf("labels with a live job = %q, want a jobs label", got)
		}
		j.StartTicks = "1" // its pid is now another process's
		if err := a.env.Store.SaveJob(j); err != nil {
			t.Fatal(err)
		}
		refused(tc.name+" dead", j.ID, tc.run(j.ID))
		if _, ok, err := a.env.Store.LoadJob(j.ID); err != nil || ok {
			t.Errorf("%s: the dead job: ok %v, err %v, want it gone", tc.name, ok, err)
		}
		if got := s.Display(t, pane, "#{@labels}"); strings.Contains(got, `"jobs"`) {
			t.Errorf("%s: labels after the dead job = %q, want no jobs label", tc.name, got)
		}
	}
}
