package contract

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

// rosterLine is the line of the roster in context that lists name; "" for
// none.
func rosterLine(context, name string) string {
	for l := range strings.SplitSeq(context, "\n") {
		if strings.HasPrefix(l, "- `"+name+"`") {
			return l
		}
	}
	return ""
}

// The roster tells an agent which agents it started, and the agent that
// started it; a third agent sees neither.
func TestRosterOwners(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	boss := e.startChat(t, "boss", sessionA)
	e.startChat(t, "other", sessionB)
	kid := e.startFrom(t, boss, "kid", sessionC)
	in := func(pane, session string) *rosterPane {
		return &rosterPane{env: &env{Server: e.Server, pane: pane, dir: e.dir}, session: session}
	}
	got := in(boss, sessionA).prompt(t, "hi")
	if l := rosterLine(got, "kid"); !strings.HasSuffix(l, ", started by you") {
		t.Errorf("the owner's line of kid = %q; want it marked started by you, in\n%s", l, got)
	}
	if l := rosterLine(got, "other"); l == "" || strings.Contains(l, "started by you") || strings.Contains(l, "your owner") {
		t.Errorf("the owner's line of other = %q; want no mark", l)
	}
	got = in(kid, sessionC).prompt(t, "hi")
	if l := rosterLine(got, "boss"); !strings.HasSuffix(l, ", your owner") {
		t.Errorf("kid's line of boss = %q; want it marked your owner, in\n%s", l, got)
	}
	got = in(e.pane, sessionD).prompt(t, "hi")
	if strings.Contains(got, "started by you") || strings.Contains(got, "your owner") {
		t.Errorf("a third agent's roster marks owners:\n%s", got)
	}
}

// An owner is told, beside its next prompt, of an agent it started that
// has not worked for 10 minutes or more: once for each time it stops
// working. The time counts from its last flag, else from its start.
func TestOwnerToldOfIdleAgent(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	boss := e.startChat(t, "boss", sessionA)
	kid := e.startFrom(t, boss, "kid", sessionC)
	owner := &rosterPane{env: &env{Server: e.Server, pane: boss, dir: e.dir}, session: sessionA}
	owner.prompt(t, "hi") // the roster
	ago := func(m int) string { return strconv.FormatInt(time.Now().Add(-time.Duration(m)*time.Minute).Unix(), 10) }
	set := func(opts ...string) {
		t.Helper()
		for i := 0; i < len(opts); i += 2 {
			if opts[i+1] == "" {
				e.MustTmux(t, "set-option", "-pu", "-t", kid, opts[i])
			} else {
				e.MustTmux(t, "set-option", "-p", "-t", kid, opts[i], opts[i+1])
			}
		}
	}
	const told = "`kid`, which you started"

	set("@attention", "", "@attention_at", "", "@attention_idle_at", "", "@agent_started", ago(9))
	if got := owner.prompt(t, "a"); strings.Contains(got, told) {
		t.Errorf("idle 9m: told %q", got)
	}
	set("@agent_started", ago(11))
	got := owner.prompt(t, "b")
	if !strings.Contains(got, told) || !strings.Contains(got, "idles (11m)") || !strings.Contains(got, "tmux-agent close kid") {
		t.Errorf("never prompted, started 11m ago: context = %q; want it idles (11m), and how to close it", got)
	}
	if got := owner.prompt(t, "c"); strings.Contains(got, told) {
		t.Errorf("the same idle time again: told %q", got)
	}
	set("@attention", "working", "@attention_at", ago(0))
	if got := owner.prompt(t, "d"); strings.Contains(got, told) {
		t.Errorf("working: told %q", got)
	}
	set("@attention", "done", "@attention_at", ago(11))
	if got := owner.prompt(t, "e"); !strings.Contains(got, told) || !strings.Contains(got, "idles (11m)") {
		t.Errorf("done again, 11m ago: context = %q; want it told once more", got)
	}
	set("@attention", "needs-you", "@attention_at", ago(12), "@attention_reason", "permission")
	if got := owner.prompt(t, "f"); !strings.Contains(got, told) || !strings.Contains(got, "waits on the user (12m: permission)") {
		t.Errorf("waits on the user: context = %q; want it waits on the user (12m: permission)", got)
	}
}
