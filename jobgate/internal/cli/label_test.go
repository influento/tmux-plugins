package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/jobgate/internal/gate"
)

// labelServer is a tmux server with windows proj-a and proj-b, and a
// tmux-agent that records its calls.
func labelServer(t *testing.T) (srv *tmuxtest.Server, paneA, paneB string) {
	t.Helper()
	sb := sandbox(t)
	sb.Stub(t, "tmux-agent", tmuxtest.StubScript)
	srv = tmuxtest.StartIn(t, sb, tmuxtest.Options{})
	paneA = srv.MustTmux(t, "new-window", "-d", "-n", "proj-a", "-P", "-F", "#{pane_id}")
	paneB = srv.MustTmux(t, "new-window", "-d", "-n", "proj-b", "-P", "-F", "#{pane_id}")
	return srv, paneA, paneB
}

// reports are the tmux-agent report calls for pane, each as one line.
func reports(srv *tmuxtest.Server, pane string) []string {
	var out []string
	for _, c := range srv.Calls("tmux-agent") {
		if slices.Contains(c.Args, pane) {
			out = append(out, strings.Join(c.Args, " "))
		}
	}
	return out
}

func TestWaitShowsLabel(t *testing.T) {
	t.Parallel()
	srv, paneA, paneB := labelServer(t)
	began := srv.Dir + "/began"
	ex := startCmd(t, srv.Command(t, paneA, "jobgate", "run", "--exclusive", "--", "sh", "-c", "touch "+began+"; sleep 1"))
	tmuxtest.WaitFor(t, 3*time.Second, "the exclusive command", exists(began))
	h := startCmd(t, srv.Command(t, paneB, "jobgate", "run", "--", "true"))
	h.wait(t, 5*time.Second)
	ex.wait(t, 5*time.Second)
	got := reports(srv, paneB)
	want := []string{
		"report --source jobgate --pane " + paneB + " --text waiting for resources: proj-a runs exclusive --ttl 31m0s",
		"report --source jobgate --pane " + paneB + " --clear",
	}
	if !slices.Equal(got, want) {
		t.Errorf("tmux-agent calls:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestCancelledWaitClearsLabel(t *testing.T) {
	t.Parallel()
	srv, paneA, paneB := labelServer(t)
	began := srv.Dir + "/began"
	startCmd(t, srv.Command(t, paneA, "jobgate", "run", "--exclusive", "--", "sh", "-c", "touch "+began+"; sleep 30"))
	tmuxtest.WaitFor(t, 3*time.Second, "the exclusive command", exists(began))
	h := startCmd(t, srv.Command(t, paneB, "jobgate", "run", "--", "true"))
	tmuxtest.WaitFor(t, 3*time.Second, "the wait's label", func() bool { return len(reports(srv, paneB)) == 1 })
	if err := h.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if _, code := h.wait(t, 5*time.Second); code != 128+int(syscall.SIGTERM) {
		t.Errorf("exit %d, want %d", code, 128+int(syscall.SIGTERM))
	}
	got := reports(srv, paneB)
	if len(got) != 2 || !strings.HasSuffix(got[1], " --clear") {
		t.Errorf("tmux-agent calls:\n%s\nwant the label set, then cleared", strings.Join(got, "\n"))
	}
}

// tmux-agent report refuses a label text past 64 characters, so a wait
// behind a window with a long name still shows within them.
func TestLongWaitLabelFits(t *testing.T) {
	t.Parallel()
	srv, paneA, paneB := labelServer(t)
	srv.MustTmux(t, "rename-window", "-t", paneA, "tmux-plugins-claude-with-a-long-name")
	began := srv.Dir + "/began"
	ex := startCmd(t, srv.Command(t, paneA, "jobgate", "run", "--exclusive", "--", "sh", "-c", "touch "+began+"; sleep 1"))
	tmuxtest.WaitFor(t, 3*time.Second, "the exclusive command", exists(began))
	startCmd(t, srv.Command(t, paneB, "jobgate", "run", "--", "true")).wait(t, 5*time.Second)
	ex.wait(t, 5*time.Second)
	var text string
	for _, c := range srv.Calls("tmux-agent") {
		if i := slices.Index(c.Args, "--text"); i >= 0 && slices.Contains(c.Args, paneB) {
			text = c.Args[i+1]
		}
	}
	if n := utf8.RuneCountInString(text); n == 0 || n > 64 || !strings.HasPrefix(text, "waiting for resources: tmux-plugins-claude") {
		t.Errorf("label text %q (%d characters); want the wait within 64", text, n)
	}
}

func TestWaitLabelUpdatesOnlyOnReasonChange(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	sb.Stub(t, "tmux-agent", tmuxtest.StubScript)
	proc := busyProc(t, sb.Dir)
	writeFile := func(rel, body string) {
		t.Helper()
		p := filepath.Join(proc, rel)
		tmp := p + ".tmp"
		if err := os.WriteFile(tmp, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, p); err != nil {
			t.Fatal(err)
		}
	}
	writeFile("meminfo", "MemTotal: 60000000 kB\nMemAvailable: 2000000 kB\n")
	sb.Setenv(procEnv, proc)

	stateDir := filepath.Join(sb.StateHome, "jobgate")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	runs := strings.Repeat(`{"key":"proj-a suite","kind":"heavy","run_ms":600000,"exit":0}`+"\n", 3)
	if err := os.WriteFile(filepath.Join(stateDir, "runs.jsonl"), []byte(runs), 0o600); err != nil {
		t.Fatal(err)
	}

	srv := tmuxtest.StartIn(t, sb, tmuxtest.Options{})
	pane := srv.MustTmux(t, "new-window", "-d", "-n", "proj-a", "-P", "-F", "#{pane_id}")

	h := startCmd(t, srv.Command(t, pane, "jobgate", "run", "--key", "proj-a suite", "--", "true"))
	tmuxtest.WaitFor(t, 3*time.Second, "the mem_low label", func() bool { return len(reports(srv, pane)) == 1 })

	// Change the free memory while still under the floor: same Reason, different Why.
	writeFile("meminfo", "MemTotal: 60000000 kB\nMemAvailable: 1000000 kB\n")
	time.Sleep(500 * time.Millisecond)

	// Restore memory while CPU is still busy: Reason changes from mem_low to cpu_full.
	writeFile("meminfo", "MemTotal: 60000000 kB\nMemAvailable: 30000000 kB\n")
	tmuxtest.WaitFor(t, 3*time.Second, "the cpu_full label", func() bool {
		for _, r := range reports(srv, pane) {
			if strings.Contains(r, "CPU stall") {
				return true
			}
		}
		return false
	})

	// Change the CPU stall while still over the limit: same Reason, different numeric Why.
	writeFile(filepath.Join("pressure", "cpu"), "some avg10=75.00 avg60=75.00 avg300=75.00 total=1\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=0\n")
	time.Sleep(500 * time.Millisecond)

	// Clear CPU pressure so the job starts and finishes.
	writeFile(filepath.Join("pressure", "cpu"), "some avg10=1.00 avg60=1.00 avg300=1.00 total=1\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=0\n")
	if out, code := h.wait(t, 5*time.Second); code != 0 {
		t.Fatalf("jobgate run exited %d: %s", code, out)
	}

	got := reports(srv, pane)
	want := []string{
		"report --source jobgate --pane " + pane + " --text waiting for resources: memory low: 1.9 GiB free --ttl 31m0s",
		"report --source jobgate --pane " + pane + " --text waiting for resources: machine busy: CPU stall 60% --ttl 31m0s",
		"report --source jobgate --pane " + pane + " --clear",
	}
	if !slices.Equal(got, want) {
		t.Errorf("tmux-agent calls:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestWaitLabelUpdatesOnHolderChange(t *testing.T) {
	t.Parallel()
	srv, paneA, paneB := labelServer(t)
	paneC := srv.MustTmux(t, "new-window", "-d", "-n", "proj-c", "-P", "-F", "#{pane_id}")

	beganA, endA := srv.Dir+"/began-a", srv.Dir+"/end-a"
	beganB, endB := srv.Dir+"/began-b", srv.Dir+"/end-b"
	waitForFile := func(began, end string) string {
		return "touch " + began + "; while [ ! -f " + end + " ]; do sleep 0.05; done"
	}

	exA := startCmd(t, srv.Command(t, paneA, "jobgate", "run", "--exclusive", "--", "sh", "-c", waitForFile(beganA, endA)))
	tmuxtest.WaitFor(t, 3*time.Second, "proj-a exclusive command", exists(beganA))

	exB := startCmd(t, srv.Command(t, paneB, "jobgate", "run", "--exclusive", "--", "sh", "-c", waitForFile(beganB, endB)))
	tmuxtest.WaitFor(t, 3*time.Second, "proj-b waiting behind proj-a", func() bool {
		return len(reports(srv, paneB)) == 1
	})

	exC := startCmd(t, srv.Command(t, paneC, "jobgate", "run", "--exclusive", "--", "true"))
	wantA := "report --source jobgate --pane " + paneC + " --text waiting for resources: proj-a runs exclusive --ttl 31m0s"
	tmuxtest.WaitFor(t, 3*time.Second, "proj-c label naming proj-a", func() bool {
		return slices.Contains(reports(srv, paneC), wantA)
	})

	// Finish proj-a so proj-b runs exclusive while proj-c still waits.
	if err := os.WriteFile(endA, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, code := exA.wait(t, 5*time.Second); code != 0 {
		t.Fatalf("proj-a exited %d: %s", code, out)
	}
	tmuxtest.WaitFor(t, 3*time.Second, "proj-b exclusive command", exists(beganB))

	wantB := "report --source jobgate --pane " + paneC + " --text waiting for resources: proj-b runs exclusive --ttl 31m0s"
	tmuxtest.WaitFor(t, 3*time.Second, "proj-c label naming proj-b", func() bool {
		return slices.Contains(reports(srv, paneC), wantB)
	})

	// Verify jobgate status reports proj-c waiting for proj-b.
	statusOut, err := srv.Command(t, paneC, "jobgate", "status", "--json").Output()
	if err != nil {
		t.Fatalf("jobgate status --json: %v", err)
	}
	var jobs []gate.Job
	if err := json.Unmarshal(statusOut, &jobs); err != nil {
		t.Fatalf("jobgate status JSON %q: %v", statusOut, err)
	}
	var jobC *gate.Job
	for i := range jobs {
		if jobs[i].Name == "proj-c" {
			jobC = &jobs[i]
			break
		}
	}
	if jobC == nil || jobC.State != gate.Waiting || jobC.Why != "proj-b runs exclusive" {
		t.Errorf("status for proj-c = %+v, want waiting with why %q", jobC, "proj-b runs exclusive")
	}

	// Finish proj-b so proj-c runs and clears its label.
	if err := os.WriteFile(endB, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, code := exB.wait(t, 5*time.Second); code != 0 {
		t.Fatalf("proj-b exited %d: %s", code, out)
	}
	if out, code := exC.wait(t, 5*time.Second); code != 0 {
		t.Fatalf("proj-c exited %d: %s", code, out)
	}

	got := reports(srv, paneC)
	wantFirstB := "report --source jobgate --pane " + paneC + " --text waiting for resources: proj-b is first to run exclusive --ttl 31m0s"
	wantClear := "report --source jobgate --pane " + paneC + " --clear"
	if len(got) < 3 || got[0] != wantA || got[len(got)-1] != wantClear || !slices.Contains(got, wantB) {
		t.Errorf("tmux-agent calls for proj-c:\n%s\nwant %q, then %q, ending with %q", strings.Join(got, "\n"), wantA, wantB, wantClear)
	}
	for _, r := range got[1 : len(got)-1] {
		if r != wantB && r != wantFirstB {
			t.Errorf("unexpected intermediate report for proj-c: %q", r)
		}
	}

	// EventWait must still be emitted only once for proj-c since Reason stayed exclusive.
	logOut, err := srv.Command(t, paneC, "jobgate", "log", "--json").Output()
	if err != nil {
		t.Fatalf("jobgate log --json: %v", err)
	}
	var projCID string
	var waits []gate.Event
	dec := json.NewDecoder(bytes.NewReader(logOut))
	for dec.More() {
		var e gate.Event
		if err := dec.Decode(&e); err != nil {
			t.Fatalf("jobgate log JSON: %v", err)
		}
		if e.Event == gate.EventAsk && e.Window == "proj-c" {
			projCID = e.JobID
		}
		if e.Event == gate.EventWait && e.JobID == projCID {
			waits = append(waits, e)
		}
	}
	if len(waits) != 1 || waits[0].Reason != gate.ReasonExclusive {
		t.Errorf("proj-c wait events = %+v, want 1 with reason exclusive", waits)
	}
}

// WaitMax does not end a wait behind another exclusive job: its label is
// renewed before its time is over, though the reason stays the same.
func TestLongWaitRenewsLabel(t *testing.T) {
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	stub := "#!/bin/sh\necho \"$*\" >>'" + calls + "'\n"
	if err := os.WriteFile(filepath.Join(dir, "tmux-agent"), []byte(stub), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	env := map[string]string{"XDG_RUNTIME_DIR": filepath.Join(dir, "runtime"), "XDG_STATE_HOME": filepath.Join(dir, "state")}
	a := &App{
		Stdout: io.Discard, Stderr: io.Discard, Proc: quietProc(t, dir), Limits: gate.DefaultLimits,
		Getenv: func(k string) string { return env[k] },
	}
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		holder, err := a.dir().Join(gate.Job{ID: "1-1", Name: "proj-a", Kind: gate.Exclusive, State: gate.Running, Asked: now})
		if err != nil {
			t.Fatal(err)
		}
		defer holder.Leave()
		job := gate.Job{ID: "2-2", Name: "proj-b", Pane: "%2", Kind: gate.Exclusive, State: gate.Waiting, Asked: now, WaitMax: 10 * time.Second}
		lease, err := a.dir().Join(job)
		if err != nil {
			t.Fatal(err)
		}
		defer lease.Leave()
		sigs := make(chan os.Signal, 1)
		time.AfterFunc(100*time.Second, func() { sigs <- syscall.SIGTERM })
		if w := a.wait(&job, lease, gate.Boxes{}, sigs); w.sig != syscall.SIGTERM {
			t.Errorf("wait ended with %+v, want SIGTERM", w)
		}
	})
	b, err := os.ReadFile(calls)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Split(strings.TrimSpace(string(b)), "\n")
	set := "report --source jobgate --pane %2 --text waiting for resources: proj-a runs exclusive --ttl 1m10s"
	// Set at 0 s, and again at each half of its 70 s.
	want := []string{set, set, set, "report --source jobgate --pane %2 --clear"}
	if !slices.Equal(got, want) {
		t.Errorf("tmux-agent calls:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
