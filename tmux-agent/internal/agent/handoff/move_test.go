package handoff

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/internal/files"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/proc"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/proc/proctest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
)

func TestJobsToMove(t *testing.T) {
	now := time.Date(2026, 12, 31, 23, 50, 0, 0, time.UTC)
	job := func(id, schedule string) spec.Job { return spec.Job{ID: id, Schedule: schedule} }
	for _, tc := range []struct {
		name string
		job  spec.Job
		stay bool
		wait time.Duration
	}{
		{"recurring", spec.Job{ID: "a", Schedule: "50 23 31 12 *", Recurring: true}, true, 0},
		{"in an hour, next year", job("a", "50 0 1 1 *"), true, 0},
		{"in a minute", job("a", "51 23 31 12 *"), false, 3 * time.Minute},
		{"a minute ago", job("a", "49 23 31 12 *"), false, time.Minute},
		{"an hour ago", job("a", "50 22 31 12 *"), false, 0},
		{"in eleven months", job("a", "50 23 30 11 *"), true, 0},
		{"no one time", job("a", "*/5 * * * *"), true, 0},
		// Claude Code lists a wakeup as a one-shot that names no day.
		{"a wakeup in a minute", job("a", "51 23 * * *"), false, 3 * time.Minute},
		{"a wakeup in ten minutes", job("a", "0 0 * * *"), true, 0},
		{"a wakeup after midnight", job("a", "5 0 * * *"), true, 0},
		{"no day, in 13 hours", job("a", "50 12 * * *"), true, 0},
	} {
		stay, wait := jobsToMove([]spec.Job{tc.job}, now, now)
		if (len(stay) == 1) != tc.stay || wait != tc.wait {
			t.Errorf("%s: stay %v, wait %v; want %v, %v", tc.name, len(stay) == 1, wait, tc.stay, tc.wait)
		}
	}
}

func TestJobsMissing(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	want := []spec.Job{
		{ID: "kept", Schedule: "0 9 * * *", Recurring: true},
		{ID: "lost", Schedule: "0 9 * * *", Recurring: true},
		{ID: "came", Schedule: "59 11 1 6 *"},
		{ID: "due", Schedule: "0 15 1 6 *"},
	}
	if got := jobsMissing(want, want[:1], now, now); got != "lost, due" {
		t.Errorf("jobsMissing = %q, want lost and due", got)
	}
}

// A wakeup, which Claude Code lists as a one-shot that names no day, is
// not missing once its time came: it fired. One that names no day and comes
// tomorrow is missing.
func TestJobsMissingWakeup(t *testing.T) {
	listed := time.Date(2026, 12, 4, 4, 41, 55, 0, time.UTC)
	now := time.Date(2026, 12, 4, 4, 46, 1, 0, time.UTC)
	want := []spec.Job{
		{ID: "fired", Schedule: "46 4 * * *"},
		{ID: "due", Schedule: "56 4 * * *"},
		{ID: "tomorrow", Schedule: "2 4 * * *"},
	}
	if got := jobsMissing(want, nil, listed, now); got != "due, tomorrow" {
		t.Errorf("jobsMissing = %q, want due and tomorrow", got)
	}
}

func TestJobDueMalformed(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name     string
		schedule string
	}{
		{"negative minute", "-1 12 1 6 *"},
		{"minute over 59", "60 12 1 6 *"},
		{"negative hour", "0 -1 1 6 *"},
		{"hour over 23", "0 24 1 6 *"},
		{"negative minute noDay", "-1 12 * * *"},
		{"hour over 23 noDay", "0 24 * * *"},
		{"day zero", "0 12 0 6 *"},
		{"day over 31", "0 12 32 6 *"},
		{"negative day", "0 12 -5 6 *"},
		{"month zero", "0 12 1 0 *"},
		{"month over 12", "0 12 1 13 *"},
		{"negative month", "0 12 1 -100000 *"},
	} {
		if at, ok := jobDue(spec.Job{ID: "bad", Schedule: tc.schedule}, now, now); ok {
			t.Errorf("%s (%q): due = %v, true; want false", tc.name, tc.schedule, at)
		}
	}
}

// A move of another version, one past its time, and one whose process is
// gone or another by now hold nothing.
func TestUnderWay(t *testing.T) {
	self, err := proc.ReadProc(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	good := move{Version: moveVersion, Step: moveTyped, Deadline: now.Add(time.Minute).UnixMilli(), Pid: os.Getpid(), Start: self.Start, Old: "s"}
	path := filepath.Join(t.TempDir(), moveFile)
	for _, tc := range []struct {
		name   string
		change func(*move)
		want   bool
		step   string // what the panel says
	}{
		{"typed", func(*move) {}, true, "writing"},
		{"answered", func(m *move) { m.Answered = 1 }, true, "checking"},
		{"preparing", func(m *move) { m.Step = movePreparing }, true, "checking"},
		{"switching", func(m *move) { m.Step = moveSwitching }, true, "switching"},
		{"moved", func(m *move) { m.Step = moveMoved }, false, ""},
		{"stopped", func(m *move) { m.Step = moveStopped }, false, ""},
		{"lost", func(m *move) { m.Step = moveLost }, false, ""},
		{"an unknown step", func(m *move) { m.Step = "clearing" }, false, ""},
		{"another version", func(m *move) { m.Version = 2 }, false, ""},
		{"past its time", func(m *move) { m.Deadline = now.UnixMilli() }, false, ""},
		{"its process gone", func(m *move) { m.Pid = 1 << 30 }, false, ""},
		{"another process", func(m *move) { m.Start = "1" }, false, ""},
	} {
		m := good
		tc.change(&m)
		data, err := json.Marshal(m)
		if err == nil {
			err = files.Write(path, data)
		}
		if err != nil {
			t.Fatal(err)
		}
		if got := MovingAt(path, now); got != tc.want {
			t.Errorf("%s: under way %v, want %v", tc.name, got, tc.want)
		}
		if got := (&Env{Now: func() time.Time { return now }}).MoveStep(path); got != tc.step {
			t.Errorf("%s: step %q, want %q", tc.name, got, tc.step)
		}
	}
	if MovingAt(filepath.Join(t.TempDir(), "gone"), now) || MovingAt("", now) {
		t.Error("a record that is gone is under way")
	}
}

// Prompts held survive a line cut short, in order.
func TestHeld(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "s")
	for _, p := range []string{"one", "two\nlines"} {
		if err := appendHeld(dir, held{At: 1, From: FromUser, Prompt: p}); err != nil {
			t.Fatal(err)
		}
	}
	f, err := os.OpenFile(filepath.Join(dir, heldFile), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"at":2,"pro`); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := appendHeld(dir, held{At: 3, From: FromUser, Prompt: "three"}); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, h := range readHeld(dir) {
		got = append(got, h.Prompt)
	}
	if !slices.Equal(got, []string{"one", "two\nlines", "three"}) {
		t.Errorf("held = %q", got)
	}
	if st, err := os.Stat(filepath.Join(dir, heldFile)); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("held file: %v, %v", st.Mode(), err)
	}
	note := missed(readHeld(dir))
	if !strings.HasPrefix(note, missedHead) || !strings.Contains(note, "### 2: from the user, ") || !strings.HasSuffix(note, "\n\nthree") {
		t.Errorf("note = %q", note)
	}
}

// A keep's or move's process lives while it runs under the start time the
// record holds, and a zombie has ended. Serial: it changes proc.Root.
func TestRecordProcessLives(t *testing.T) {
	old := proc.Root
	proc.Root = proctest.Table(t, map[int][]string{
		7: {"1", "S", "node", "node"},
		8: {"1", "Z", "node", "node"},
	})
	t.Cleanup(func() { proc.Root = old })
	proctest.SetStarts(t, proc.Root, 1700000000, map[int]int64{7: 250, 8: 260})
	k := keep{Pid: 7, Start: "250"}
	m := move{Pid: 7, Start: "250"}
	if !k.processLives() || !m.processLives() {
		t.Errorf("a live process: keep %v, move %v, want both true", k.processLives(), m.processLives())
	}
	k.Pid, m.Pid = 8, 8
	k.Start, m.Start = "260", "260"
	if k.processLives() || m.processLives() {
		t.Errorf("a zombie: keep %v, move %v, want both false", k.processLives(), m.processLives())
	}
}
