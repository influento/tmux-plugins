package agent

import (
	"context"
	"testing"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/git"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

type hookOnlyAgent struct{ Generic }

func (hookOnlyAgent) ReadHook(context.Context, []byte, func(string) string) (spec.Event, bool, error) {
	return spec.Event{}, false, nil
}

// A start waits for the session of an agent with hooks; one without hooks
// is ready at its launch.
func TestRegisterHoldsStartForHooks(t *testing.T) {
	t.Parallel()
	s := tmuxtest.Start(t, tmuxtest.Options{})
	channel := NewStartChannel()
	for _, c := range []struct {
		name string
		a    Agent
		want string
	}{
		{"no hooks", Generic("fakeagent"), ""},
		{"HookReader", hookOnlyAgent{"fakeagent"}, channel},
	} {
		t.Run(c.name, func(t *testing.T) {
			pane := s.MustTmux(t, "new-window", "-d", "-P", "-F", "#{pane_id}", "sleep 600")
			e := &Env{
				Tmux: s.Client, Registry: NewRegistry(), Pane: pane,
				Core: &attention.Core{Tmux: s.Client, Changed: func(context.Context) {}},
				Git:  func(context.Context, string) (git.Head, error) { return git.Head{}, git.ErrNotARepo },
				Getenv: func(k string) string {
					if k == StartEnv {
						return channel
					}
					return ""
				},
			}
			starting := func() string { return s.Display(t, pane, "#{"+OptStarting+"}") }
			e.register(c.a, nil, false)
			if got := starting(); got != c.want {
				t.Fatalf("after the launch the pane holds the start %q, want %q", got, c.want)
			}
			if err := e.Apply(context.Background(), c.a, spec.Event{Kind: spec.SessionStart, SessionID: "s-1"}); err != nil {
				t.Fatal(err)
			}
			if got := starting(); got != "" {
				t.Errorf("after the session's start the pane still holds the start %q", got)
			}
		})
	}
}

// Only the session that a restore resumes gets its record back, and not
// one that had exited.
func TestRestoredRecord(t *testing.T) {
	a := Generic("fakeagent")
	st := &store.Store{Dir: t.TempDir()}
	for id, end := range map[string]string{"s-1": "", "s-exited": string(spec.EndExited)} {
		if err := st.Update(a.Name(), id, func(s *store.Session) { s.Owner, s.End = "s-owner", end }); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name, session, launched string
		resume                  bool
		want                    string // the record's owner
	}{
		{"restored", "s-1", "s-1", true, "s-owner"},
		{"resumed by the user", "s-1", "", true, ""},
		{"another session resumed", "s-1", "s-2", true, ""},
		{"not a resume", "s-1", "s-1", false, ""},
		{"exited before", "s-exited", "s-exited", true, ""},
		{"no record", "s-none", "s-none", true, ""},
		{"no session", "", "", true, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := &Env{Store: st}
			rec := e.restoredRecord(a, spec.Event{Kind: spec.SessionStart, SessionID: c.session, Resume: c.resume}, live{resume: c.launched})
			if rec.Owner != c.want {
				t.Errorf("owner %q, want %q", rec.Owner, c.want)
			}
		})
	}
}

// The pane's live owner comes before the one of a restored record, which
// the pane waits for.
func TestStartOwner(t *testing.T) {
	all := map[string]ownedPane{
		"%1": {id: "%1", session: "s-live"},
		"%2": {id: "%2", owner: "%1"},
		"%3": {id: "%3"},
	}
	for _, c := range []struct {
		name, pane, recorded string
		owner, waiting       string
	}{
		{"live owner", "%2", "", "s-live", ""},
		{"live owner before the record's", "%2", "s-old", "s-live", ""},
		{"the record's", "%3", "s-old", "s-old", "s-old"},
		{"none", "%3", "", "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			owner, waiting := startOwner(all, c.pane, store.Session{Owner: c.recorded})
			if owner != c.owner || waiting != c.waiting {
				t.Errorf("owner %q waiting %q, want %q and %q", owner, waiting, c.owner, c.waiting)
			}
		})
	}
}
