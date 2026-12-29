package agent

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// A job or box record that cannot be read is told, and hides none of the
// others.
func TestDamagedRecordHidesNoOther(t *testing.T) {
	var logged []string
	st := &store.Store{Dir: t.TempDir()}
	env := &Env{
		Tmux:  fakeBoxTmux{server: testServer},
		Store: st,
		Log:   func(format string, args ...any) { logged = append(logged, fmt.Sprintf(format, args...)) },
	}
	if err := st.SaveJob(store.ManagedJob{ID: "job-a", Pane: "%1"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveBox(store.BoxMeta{Box: "agent-55.scope", WindowID: "@1", Window: "proj-a", Server: testServer}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"jobs/bad.json", "boxes/bad.json"} {
		if err := os.WriteFile(filepath.Join(st.Dir, p), []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	views, err := env.ListJobs(context.Background(), "")
	if len(views) != 1 || views[0].ID != "job-a" {
		t.Errorf("ListJobs = %+v, want job-a", views)
	}
	if err == nil || !strings.Contains(err.Error(), "bad.json") {
		t.Errorf("ListJobs error = %v, want one that names bad.json", err)
	}
	if n := env.managedJobCount("%1"); n != 1 {
		t.Errorf("managedJobCount = %d, want 1", n)
	}
	env.updateBoxWindow(context.Background(), "@1", "proj-b")
	if m, _, err := st.LoadBox("agent-55.scope"); err != nil || m.Window != "proj-b" {
		t.Errorf("box window = %q, %v; want proj-b", m.Window, err)
	}
	if len(logged) != 2 {
		t.Errorf("logged %q, want a line for the job and one for the box", logged)
	}
}

func TestBoxRecordErrorsAreLogged(t *testing.T) {
	t.Parallel()
	const box = "agent-55.scope"
	tests := []struct {
		name, record string
		act          func(*Env)
		want         string // in the one line logged
	}{
		{"damaged record", "{", func(e *Env) {
			e.recordBox(context.Background(), box, "agent-a", "sess-1", "", "/work/proj-a")
		}, box},
		// SaveBox refuses the box name in this record, whoever runs the test.
		{"rename not saved", `{"box":"a/b","window_id":"@1","window":"proj-a","server":"` + testServer + `"}`, func(e *Env) {
			e.updateBoxWindow(context.Background(), "@1", "proj-b")
		}, "a/b"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var logged []string
			st := &store.Store{Dir: t.TempDir()}
			if err := os.Mkdir(filepath.Join(st.Dir, "boxes"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(st.Dir, "boxes", box+".json"), []byte(tt.record), 0o600); err != nil {
				t.Fatal(err)
			}
			tt.act(&Env{
				Tmux:  fakeBoxTmux{server: testServer},
				Store: st,
				Log:   func(format string, args ...any) { logged = append(logged, fmt.Sprintf(format, args...)) },
			})
			if len(logged) != 1 || !strings.Contains(logged[0], tt.want) {
				t.Errorf("logged %q, want one line that names %s", logged, tt.want)
			}
		})
	}
}

func TestJobProcessAlive(t *testing.T) {
	fakeProcs(t, map[int][]string{
		10: {"1", "S", "tmux-agent", "tmux-agent", "job", "_worker", "j-1"},
		11: {"1", "Z", "tmux-agent", "tmux-agent"},
		12: {"1", "X", "tmux-agent", "tmux-agent"},
	})
	setStarts(t, 1700000000, map[int]int64{10: 500, 11: 600, 12: 700})

	if got := ProcStart(10); got != "500" {
		t.Errorf("ProcStart(10) = %q, want 500", got)
	}
	if got := ProcStart(999); got != "" {
		t.Errorf("ProcStart(999) = %q, want empty", got)
	}
	if got := ProcStart(0); got != "" {
		t.Errorf("ProcStart(0) = %q, want empty", got)
	}

	cases := []struct {
		name  string
		pid   int
		start string
		want  bool
	}{
		{"live matching start", 10, "500", true},
		{"live legacy empty start", 10, "", true},
		{"live reused pid", 10, "499", false},
		{"zombie matching start", 11, "600", false},
		{"zombie empty start", 11, "", false},
		{"dead state X", 12, "700", false},
		{"missing pid", 999, "500", false},
		{"non-positive pid", 0, "500", false},
	}
	for _, tc := range cases {
		if got := JobProcessAlive(tc.pid, tc.start); got != tc.want {
			t.Errorf("%s: JobProcessAlive(%d, %q) = %v, want %v", tc.name, tc.pid, tc.start, got, tc.want)
		}
	}
}

func TestLiveManagedJobsPrunesZombieAndReusedPID(t *testing.T) {
	fakeProcs(t, map[int][]string{
		20: {"1", "S", "tmux-agent", "tmux-agent"},
		21: {"1", "Z", "tmux-agent", "tmux-agent"},
		22: {"1", "S", "other", "other"},
	})
	setStarts(t, 1700000000, map[int]int64{20: 100, 21: 200, 22: 999})

	st := &store.Store{Dir: t.TempDir()}
	for _, j := range []store.ManagedJob{
		{ID: "j-live", Pane: "%1", PID: 20, StartTicks: "100"},
		{ID: "j-zombie", Pane: "%1", PID: 21, StartTicks: "200"},
		{ID: "j-reused", Pane: "%1", PID: 22, StartTicks: "300"},
		{ID: "j-missing", Pane: "%1", PID: 99, StartTicks: "400"},
	} {
		if err := st.SaveJob(j); err != nil {
			t.Fatal(err)
		}
	}

	env := &Env{Store: st}
	live, err := env.liveManagedJobs()
	if err != nil {
		t.Fatalf("liveManagedJobs: %v", err)
	}
	if len(live) != 1 || live[0].ID != "j-live" {
		t.Fatalf("live = %+v, want only j-live", live)
	}
	for _, id := range []string{"j-zombie", "j-reused", "j-missing"} {
		if _, ok, err := st.LoadJob(id); err != nil || ok {
			t.Errorf("stale job %s still in store (ok=%v, err=%v)", id, ok, err)
		}
	}
}

// tmux lists a window that is in two sessions once for each: its jobs show
// once all the same.
func TestListJobsOfLinkedWindow(t *testing.T) {
	t.Parallel()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	pane := s.MustTmux(t, "new-window", "-d", "-P", "-F", "#{pane_id}", "-n", "win-a")
	s.MustTmux(t, "new-session", "-d", "-s", "proj-b")
	s.MustTmux(t, "link-window", "-s", "=proj-a:win-a", "-t", "=proj-b:")
	s.MustTmux(t, "set-option", "-p", "-t", pane, optJobs, formatJobs([]spec.ActiveJob{
		{ID: "cron-1", Kind: "cron", Source: spec.JobSourceNative},
		{ID: "shell-1", Kind: "shell", Source: spec.JobSourceNative},
	}))
	st := &store.Store{Dir: t.TempDir()}
	if err := st.SaveJob(store.ManagedJob{ID: "job-a", Pane: pane}); err != nil {
		t.Fatal(err)
	}
	env := &Env{Tmux: s.Client, Store: st}

	for _, filter := range []string{"", pane} {
		views, err := env.ListJobs(t.Context(), filter)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, v := range views {
			ids = append(ids, v.ID)
		}
		if got, want := strings.Join(ids, " "), "cron-1 shell-1 job-a"; got != want {
			t.Errorf("ListJobs(%q) = %q, want %q", filter, got, want)
		}
	}
}

func TestListJobsManagedMissingPane(t *testing.T) {
	fakeProcs(t, map[int][]string{
		30: {"1", "S", "tmux-agent", "tmux-agent"},
	})
	setStarts(t, 1700000000, map[int]int64{30: 100})

	st := &store.Store{Dir: t.TempDir()}
	for _, j := range []store.ManagedJob{
		{ID: "j-live-pane", Pane: "%1", PID: 30, StartTicks: "100"},
		{ID: "j-live-gone", Pane: "%99", PID: 30, StartTicks: "100"},
		{ID: "j-dead-gone", Pane: "%99", PID: 31, StartTicks: "200"},
	} {
		if err := st.SaveJob(j); err != nil {
			t.Fatal(err)
		}
	}

	env := &Env{
		Tmux:  fakeBoxTmux{listPanesOut: "%1\x1fproj-a\x1fwin-a\x1fclaude\x1f"},
		Store: st,
	}
	views, err := env.ListJobs(t.Context(), "")
	if err != nil {
		t.Fatalf("ListJobs: %v", err)
	}
	if len(views) != 2 {
		t.Fatalf("ListJobs = %+v, want 2 live jobs", views)
	}
	if views[0].ID != "j-live-pane" || views[0].Window != "win-a" || views[0].Session != "proj-a" || views[0].Agent != "claude" {
		t.Errorf("views[0] = %+v, want j-live-pane with pane metadata", views[0])
	}
	if views[1].ID != "j-live-gone" || views[1].Pane != "%99" || views[1].Window != "" || views[1].Session != "" || views[1].Agent != "" {
		t.Errorf("views[1] = %+v, want j-live-gone with empty pane metadata", views[1])
	}
	if _, ok, err := st.LoadJob("j-dead-gone"); err != nil || ok {
		t.Errorf("dead job j-dead-gone still in store (ok=%v, err=%v)", ok, err)
	}
}
