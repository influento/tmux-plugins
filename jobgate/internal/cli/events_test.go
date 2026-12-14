package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/jobgate/internal/gate"
)

// logged is what `jobgate log --json` prints.
func logged(t *testing.T, sb *tmuxtest.Sandbox) []gate.Event {
	t.Helper()
	out, err := sb.Cmd(t, "jobgate", "log", "--json").Output()
	if err != nil {
		t.Fatalf("jobgate log: %v", err)
	}
	var events []gate.Event
	dec := json.NewDecoder(bytes.NewReader(out))
	for dec.More() {
		var e gate.Event
		if err := dec.Decode(&e); err != nil {
			t.Fatalf("jobgate log printed %q: %v", out, err)
		}
		events = append(events, e)
	}
	return events
}

func TestRunEvents(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	if out, err := sb.Cmd(t, "jobgate", "run", "--", "true").CombinedOutput(); err != nil {
		t.Fatalf("jobgate run: %v: %s", err, out)
	}
	events := logged(t, sb)
	var kinds []string
	for _, e := range events {
		kinds = append(kinds, string(e.Event))
		if e.JobID == "" || e.JobID != events[0].JobID {
			t.Errorf("event %s has job id %q, want the ask's %q", e.Event, e.JobID, events[0].JobID)
		}
	}
	if got := strings.Join(kinds, " "); got != "ask start end" {
		t.Errorf("events = %s, want ask start end", got)
	}
}

func TestWaitEventOnce(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	began, end := filepath.Join(sb.Dir, "began"), filepath.Join(sb.Dir, "end")
	ex := start(t, sb, "run", "--exclusive", "--", "sh", "-c", "touch "+began+"; sleep 1.5; touch "+end)
	tmuxtest.WaitFor(t, 3*time.Second, "the exclusive command", exists(began))
	h := start(t, sb, "run", "--", "true")
	h.wait(t, 5*time.Second)
	ex.wait(t, 5*time.Second)
	var asked string
	var waits []gate.Event
	for _, e := range logged(t, sb) {
		if e.Event == gate.EventAsk && e.Kind == gate.Heavy {
			asked = e.JobID
		}
		if e.Event == gate.EventWait && e.JobID == asked {
			waits = append(waits, e)
		}
	}
	if len(waits) != 1 || waits[0].Reason != gate.ReasonExclusive {
		t.Errorf("the heavy job's wait events = %+v, want one with reason_code exclusive", waits)
	}
}

func TestErrorEvent(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	dir := filepath.Join(sb.RuntimeDir, "jobgate")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	_, _ = sb.Cmd(t, "jobgate", "run", "--", "true").CombinedOutput()
	for _, e := range logged(t, sb) {
		if e.Event == gate.EventError && e.Err != "" {
			return
		}
	}
	t.Error("an unreadable jobs folder wrote no error event")
}

func TestEventsMoveToOld(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	dir := filepath.Join(sb.StateHome, "jobgate")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "events.jsonl")
	if err := os.WriteFile(path, bytes.Repeat([]byte("{}\n"), (16<<20)/3+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := sb.Cmd(t, "jobgate", "run", "--", "true").CombinedOutput(); err != nil {
		t.Fatalf("jobgate run: %v: %s", err, out)
	}
	if _, err := os.Stat(path + ".old"); err != nil {
		t.Errorf("events.jsonl past 16 MiB did not move to events.jsonl.old: %v", err)
	}
	if fi, err := os.Stat(path); err != nil || fi.Size() >= 1<<20 {
		t.Errorf("events.jsonl after the move: %v, %v; want a new small file", fi, err)
	}
}

func TestStatsShortTarget(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	dir := filepath.Join(sb.StateHome, "jobgate")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var runs strings.Builder
	for _, w := range []string{"0", "1000", "30000", "90000"} {
		runs.WriteString(`{"key":"repo gate","kind":"heavy","class":"short","wait_ms":` + w + `,"run_ms":20000}` + "\n")
	}
	runs.WriteString(`{"key":"repo suite","kind":"heavy","class":"long","wait_ms":600000,"run_ms":1500000}` + "\n")
	runs.WriteString(`{"key":"repo bench","kind":"exclusive","class":"short","wait_ms":900000,"run_ms":30000}` + "\n")
	if err := os.WriteFile(filepath.Join(dir, "runs.jsonl"), []byte(runs.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := sb.Cmd(t, "jobgate", "stats").Output()
	if err != nil {
		t.Fatal(err)
	}
	want := "SHORT JOBS (expected 1m0s or less, or new): 4 runs, wait p50 1s, p90 1m30s, worst 1m30s, target 2m0s"
	if !strings.Contains(string(out), want) {
		t.Errorf("stats printed:\n%s\nwant the line %q", out, want)
	}
}

func TestMachineErrorOncePerWait(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	sb.Setenv(procEnv, filepath.Join(sb.Dir, "no-proc"))
	began := filepath.Join(sb.Dir, "began")
	ex := start(t, sb, "run", "--exclusive", "--", "sh", "-c", "touch "+began+"; sleep 1.5")
	tmuxtest.WaitFor(t, 3*time.Second, "the exclusive command", exists(began))
	start(t, sb, "run", "--", "true").wait(t, 5*time.Second)
	ex.wait(t, 5*time.Second)
	n := 0
	for _, e := range logged(t, sb) {
		if e.Event == gate.EventError && e.Where == "read the machine" {
			n++
		}
	}
	if n > 2 {
		t.Errorf("one machine that could not be read wrote %d error events over two jobs, want one per job at most", n)
	}
}

func TestSignalledEndShowsWait(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	began := filepath.Join(sb.Dir, "began")
	ex := start(t, sb, "run", "--exclusive", "--", "sh", "-c", "touch "+began+"; sleep 2")
	tmuxtest.WaitFor(t, 3*time.Second, "the exclusive command", exists(began))
	h := start(t, sb, "run", "--", "true")
	waiting(t, sb, gate.Heavy)
	if err := h.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	h.wait(t, 5*time.Second)
	ex.wait(t, 5*time.Second)
	out, err := sb.Cmd(t, "jobgate", "log").Output()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "exit 143, waited") {
		t.Errorf("log of a job ended while it waited:\n%s\nwant its end to say how long it waited", out)
	}
}

// A job outside an agent's box says so in its ask.
func TestAskWithoutBox(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	if out, err := sb.Cmd(t, "jobgate", "run", "--", "true").CombinedOutput(); err != nil {
		t.Fatalf("jobgate run: %v: %s", err, out)
	}
	for _, e := range logged(t, sb) {
		if e.Event == gate.EventAsk {
			if e.Boxed == nil || *e.Boxed {
				t.Errorf("ask outside a box has boxed %v, want false", e.Boxed)
			}
			return
		}
	}
	t.Error("no ask event")
}
