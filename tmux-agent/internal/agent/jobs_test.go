package agent

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
