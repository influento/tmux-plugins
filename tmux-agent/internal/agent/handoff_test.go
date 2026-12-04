package agent

import (
	"context"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// lateCall is an agent that writes its turn's last call right after the
// first read of its transcript; the call before it is of two hours ago.
type lateCall struct {
	Generic
	Handoffer
	reads  *int
	called time.Time // when the turn's last call was
}

const (
	lateBefore = 200_000 // the context of the call before
	lateAfter  = 30_000
)

func (a lateCall) written() bool { *a.reads++; return *a.reads > 1 }

func (a lateCall) CacheExpiry(string) (last, expiry time.Time, short, ok bool) {
	last = a.called
	if !a.written() {
		last = last.Add(-2 * time.Hour)
	}
	return last, last.Add(time.Hour), false, true
}

func (a lateCall) LastCallWritten(string, time.Time) bool { return a.written() }

func (a lateCall) Context(string, string, string, int64, func(string) string) (used, limit int64, ok bool) {
	if !a.written() {
		return lateBefore, 400_000, true
	}
	return lateAfter, 400_000, true
}

// A turn's last call can be written while a look reads the transcript: what
// the look does comes from that call, or waits for the next look.
func TestCallWrittenDuringALook(t *testing.T) {
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	pane := s.Display(t, "proj-a:0.0", "#{pane_id}")
	called := time.Now().Truncate(time.Second)
	newEnv := func(t *testing.T) (*Env, lateCall) {
		t.Helper()
		dir := t.TempDir()
		return &Env{
			Tmux: s.Client, Pane: pane, Store: &store.Store{Dir: filepath.Join(dir, "state")},
			Core:   &attention.Core{Tmux: s.Client},
			Now:    func() time.Time { return called },
			Getenv: func(k string) string { return map[string]string{"HOME": dir}[k] },
		}, lateCall{Generic: "fakeagent", reads: new(int), called: called}
	}
	logged := func(t *testing.T, e *Env) []store.Handoff {
		t.Helper()
		rows, err := store.ReadRows[store.Handoff](filepath.Join(e.Store.Dir, "handoffs.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}

	t.Run("the time a move fires", func(t *testing.T) {
		e, a := newEnv(t)
		s.MustTmux(t, "set-option", "-p", "-t", pane, OptHandoff, "on", ";", "set-option", "-p", "-t", pane, OptArmed, "1")
		want := strconv.FormatInt(called.Add(time.Hour-defaultLead).Unix(), 10)
		for range 2 { // the write of the call has the watcher look again
			l, err := e.readLive(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			l.session = "s-1"
			if err := e.armed(context.Background(), &watchState{a: a}, a, l); err != nil {
				t.Fatal(err)
			}
		}
		if got := s.Display(t, pane, "#{"+OptArmed+"} #{"+attention.OptHandoffAt+"}"); got != "1 "+want {
			t.Errorf("armed and fires at: %q, want %q", got, "1 "+want)
		}
		if got := logged(t, e); len(got) > 0 {
			t.Errorf("logged %+v, want no skip", got)
		}
	})

	t.Run("the context after a move", func(t *testing.T) {
		e, a := newEnv(t)
		m := move{Version: moveVersion, Step: moveOver, Pane: pane, Old: "s-1", New: "s-2"}
		for range 2 {
			if err := e.firstTurnOver(a, live{session: "s-2"}, m, false); err != nil {
				t.Fatal(err)
			}
			if len(logged(t, e)) > 0 {
				break
			}
		}
		if got := logged(t, e); len(got) != 1 || got[0].After != lateAfter {
			t.Errorf("logged %+v, want one line with the context %d", got, lateAfter)
		}
	})

	// A look acts on the options of the moment it read the pane: a lead
	// set after that read waits for the next look.
	t.Run("options set during a look", func(t *testing.T) {
		e, a := newEnv(t)
		s.MustTmux(t, "set-option", "-p", "-t", pane, OptHandoff, "on", ";", "set-option", "-p", "-t", pane, OptArmed, "1",
			";", "set-option", "-p", "-t", pane, optHandoffLead, "1m")
		l, err := e.readLive(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		l.session = "s-1"
		s.MustTmux(t, "set-option", "-p", "-t", pane, optHandoffLead, "1h") // a move fires at once
		for range 2 {
			if err := e.armed(context.Background(), &watchState{a: a}, a, l); err != nil {
				t.Fatal(err)
			}
		}
		want := strconv.FormatInt(called.Add(time.Hour-time.Minute).Unix(), 10)
		if got := s.Display(t, pane, "#{"+attention.OptHandoffAt+"}"); got != want {
			t.Errorf("fires at %q, want %q: the lead of the look's moment", got, want)
		}
		if got := logged(t, e); len(got) > 0 {
			t.Errorf("logged %+v, want nothing", got)
		}
	})
}
