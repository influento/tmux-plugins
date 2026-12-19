package contract

import (
	"fmt"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
)

// closedNotes are the notifications that an agent closed with schedules.
func (e *env) closedNotes() []string {
	var out []string
	for _, n := range e.notifications() {
		if s := fmt.Sprint(n); strings.Contains(s, " closed with ") {
			out = append(out, s)
		}
	}
	return out
}

// An agent that closes with a schedule tells the user, and keeps it: the
// prompt goes to the agent resumed by hand.
func TestScheduleToldAtClose(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]func(*testing.T, *heldPane){
		"the window": func(t *testing.T, h *heldPane) {
			t.Helper()
			h.closeAgent(t)
		},
		"its exit": func(t *testing.T, h *heldPane) {
			t.Helper()
			h.MustTmux(t, "send-keys", "-t", h.pane, "C-d")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newStarts(t)
			h := startBoxed(t, e, "proj-b")
			h.typeLine(t, "first words")
			id := scheduleID.FindString(e.schedule(t, "add", "--at", "+29h", "--to", "proj-b", "Check it"))
			end(t, h)
			tmuxtest.WaitFor(t, 10*time.Second, "the notification", func() bool { return len(e.closedNotes()) > 0 })
			if list := e.schedule(t, "list"); !strings.Contains(list, id) || !strings.Contains(list, "closed") {
				t.Errorf("the list after the close:\n%s", list)
			}
			notes := e.closedNotes()
			for _, want := range []string{"proj-b closed with a schedule", "in 1d 5h", "Check it"} {
				if len(notes) != 1 || !strings.Contains(notes[0], want) {
					t.Errorf("the notifications %q, want one with %q", notes, want)
				}
			}

			e.MustTmux(t, "kill-window", "-a", "-t", e.pane)
			h = startBoxed(t, e, "proj-b")
			e.schedule(t, "run", id)
			if n, w := h.times("Check it"), e.windowsOf(t, "proj-b"); n != 1 || w != 1 {
				t.Errorf("resumed by hand, the agent got the prompt %d times, in %d windows", n, w)
			}
			launcher, err := strconv.Atoi(e.paneOpt(t, h.pane, "@agent_run"))
			if err != nil {
				t.Fatal(err)
			}
			h.closeAgent(t)
			tmuxtest.WaitFor(t, 10*time.Second, "the run's end", func() bool { return syscall.Kill(launcher, 0) != nil })
			if notes := e.closedNotes(); len(notes) != 1 {
				t.Errorf("with no schedule left the close told %q", notes)
			}
		})
	}
}
