package revive_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
)

// stubLogind stands in for logind's tools; each notes its pid, and the
// command systemd-inhibit runs its own, in $HOME/pids. systemd-inhibit runs its
// command, then copies the scrollback folder as it is when the lock goes
// to $HOME/released-<pid>. busctl's waits end when the test writes the
// signal's value to $HOME/shutdown or $HOME/session-removed, and each
// value ends one wait; PreparingForShutdown reads $HOME/preparing. While
// $HOME/silent is there, logind answers no question: the property's read
// and loginctl hang.
func stubLogind(t *testing.T, e *env) {
	t.Helper()
	e.Stub(t, "systemd-inhibit", "#!/bin/sh\necho $$ >> \"$HOME/pids\"\n"+tmuxtest.RecordCall+`
while [ $# -gt 0 ]; do case $1 in --*) shift ;; *) break ;; esac; done
"$@" & child=$!
echo $child >> "$HOME/pids"
wait $child; rc=$?
if cp -r "$XDG_STATE_HOME/tmux-revive/scrollback" "$HOME/release.tmp.$$" 2>/dev/null; then
  mv "$HOME/release.tmp.$$" "$HOME/released-$$"
fi
exit $rc
`)
	e.Stub(t, "busctl", "#!/bin/sh\necho $$ >> \"$HOME/pids\"\n"+tmuxtest.RecordCall+`
take() {
  while ! mv "$HOME/$1" "$HOME/$1.$$" 2>/dev/null; do
    [ -d "$TMUXTEST_CALLS" ] || exit 1
    sleep 0.05
  done
  cat "$HOME/$1.$$"; rm -f "$HOME/$1.$$"
}
case "$*" in
  *" wait "*PrepareForShutdown) take shutdown ;;
  *" wait "*SessionRemoved) take session-removed ;;
  *PreparingForShutdown)
    [ -e "$HOME/silent" ] && exec sleep 60
    cat "$HOME/preparing" 2>/dev/null || echo "b false" ;;
  *) exit 1 ;;
esac
`)
	e.Stub(t, "loginctl", "#!/bin/sh\n"+tmuxtest.RecordCall+`
[ -e "$HOME/silent" ] && exec sleep 60
exit 0
`)
}

// signal writes a stub's input file in one step.
func (e *env) signal(t *testing.T, name, value string) {
	t.Helper()
	tmp := filepath.Join(e.Home, name+".tmp")
	if err := os.WriteFile(tmp, []byte(value+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, filepath.Join(e.Home, name)); err != nil {
		t.Fatal(err)
	}
}

// waits counts busctl's waits for signal.
func (e *env) waits(signal string) int {
	n := 0
	for _, c := range e.Calls("busctl") {
		if slices.Contains(c.Args, "wait") && slices.Contains(c.Args, signal) {
			n++
		}
	}
	return n
}

func (e *env) waitWaits(t *testing.T, signal string, n int) {
	t.Helper()
	tmuxtest.WaitFor(t, 10*time.Second, "busctl wait "+signal, func() bool { return e.waits(signal) >= n })
}

// scrollbackHas reports whether a scrollback file in dir holds text.
func scrollbackHas(t *testing.T, dir, text string) bool {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*"))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err == nil && strings.Contains(string(b), text) {
			return true
		}
	}
	return false
}

// printAfterCapture prints a line in the session's pane, which no capture
// has seen: the scrollback timer is off.
func (e *env) printAfterCapture(t *testing.T, session string) string {
	t.Helper()
	pane := e.mustTmux(t, "display-message", "-p", "-t", session, "#{pane_id}")
	e.mustTmux(t, "send-keys", "-t", pane, "echo last-words-$((6*7))", "Enter")
	e.waitContent(t, pane, "last-words-42")
	return "last-words-42"
}

// A shutdown saves the scrollback under the delay lock, and the lock goes
// only after the files are written; a cancelled shutdown captures nothing.
// While a shutdown is under way no new lock is taken; once it is
// cancelled, one is.
func TestShutdownSavesTheScrollback(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	stubLogind(t, e)
	e.start(t, "proj-a", e.mkdir(t, "proj-a"))
	e.waitWaits(t, "PrepareForShutdown", 1)
	inhibit := e.Calls("systemd-inhibit")
	if len(inhibit) != 1 || !slices.Contains(inhibit[0].Args, "--what=shutdown") || !slices.Contains(inhibit[0].Args, "--mode=delay") {
		t.Fatalf("want one delay lock on shutdown, got %+v", inhibit)
	}
	text := e.printAfterCapture(t, "proj-a")
	scrollback := filepath.Join(e.StateHome, "tmux-revive", "scrollback")

	e.signal(t, "shutdown", "b false")
	e.waitWaits(t, "PrepareForShutdown", 2)
	if scrollbackHas(t, scrollback, text) {
		t.Fatal("a cancelled shutdown captured the scrollback")
	}

	e.signal(t, "preparing", "b true")
	e.signal(t, "shutdown", "b true")
	var released []string
	tmuxtest.WaitFor(t, 10*time.Second, "the lock to go after a capture", func() bool {
		released, _ = filepath.Glob(filepath.Join(e.Home, "released-*"))
		return slices.ContainsFunc(released, func(d string) bool { return scrollbackHas(t, d, text) })
	})
	if !scrollbackHas(t, scrollback, text) {
		t.Fatal("the scrollback file lacks the last output")
	}
	time.Sleep(1500 * time.Millisecond)
	if n := len(e.Calls("systemd-inhibit")); n != 2 {
		t.Fatalf("%d locks taken while a shutdown is under way; want 2 (none new)", n)
	}
	e.signal(t, "preparing", "b false")
	tmuxtest.WaitFor(t, 10*time.Second, "a new lock after the cancel", func() bool {
		return len(e.Calls("systemd-inhibit")) == 3
	})
}

// A shutdown that starts after the lock is taken and before shutdown-wait
// listens sends its signal to nobody: logind's property tells of it, and
// the save runs under the lock all the same.
func TestShutdownBeforeTheWaitListens(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	stubLogind(t, e)
	e.signal(t, "preparing", "b true")
	e.start(t, "proj-a", e.mkdir(t, "proj-a"))
	tmuxtest.WaitFor(t, 10*time.Second, "the save of a shutdown that no signal told of", func() bool {
		log, _ := os.ReadFile(filepath.Join(e.store.Dir, "log"))
		return strings.Contains(string(log), "shutdown: scrollback saved")
	})
}

// Two login sessions can end close together: the first ends busctl wait
// while the user is still active, and the second can end in the gap
// before the next wait subscribes. Rechecking the user's state once the
// next wait is listening catches the missed logout.
func TestLogoutSavesWhenSecondSessionEndsInGap(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	stubLogind(t, e)
	e.Stub(t, "loginctl", "#!/bin/sh\n"+tmuxtest.RecordCall+`
if rm "$HOME/still-active" 2>/dev/null; then
  echo active
else
  echo closing
fi
`)
	e.signal(t, "still-active", "")
	e.start(t, "proj-a", e.mkdir(t, "proj-a"))
	e.waitWaits(t, "SessionRemoved", 1)
	text := e.printAfterCapture(t, "proj-a")
	scrollback := filepath.Join(e.StateHome, "tmux-revive", "scrollback")

	e.signal(t, "session-removed", `us 1 "/org/freedesktop/login1/session/_31"`)
	e.waitWaits(t, "SessionRemoved", 2)
	tmuxtest.WaitFor(t, 10*time.Second, "the save of a logout whose signal fell in the gap", func() bool {
		log, _ := os.ReadFile(filepath.Join(e.store.Dir, "log"))
		return strings.Contains(string(log), "logout: scrollback saved")
	})
	if !scrollbackHas(t, scrollback, text) {
		t.Fatal("the scrollback file lacks the last output")
	}
}

// A read of the user's state that fails runs again after the backoff's
// delay, not only at the next session's end: the last session can have
// ended already, and then no other signal comes before tmux dies.
func TestLogoutSavesAfterAFailedStateRead(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	stubLogind(t, e)
	e.Stub(t, "loginctl", "#!/bin/sh\n"+tmuxtest.RecordCall+`
if rm "$HOME/still-active" 2>/dev/null; then
  echo active
elif rm "$HOME/no-answer" 2>/dev/null; then
  echo "Failed to connect to bus" >&2
  exit 1
else
  echo closing
fi
`)
	e.signal(t, "still-active", "")
	e.signal(t, "no-answer", "")
	e.start(t, "proj-a", e.mkdir(t, "proj-a"))
	e.waitWaits(t, "SessionRemoved", 1)
	text := e.printAfterCapture(t, "proj-a")
	scrollback := filepath.Join(e.StateHome, "tmux-revive", "scrollback")

	e.signal(t, "session-removed", `us 1 "/org/freedesktop/login1/session/_31"`)
	tmuxtest.WaitFor(t, 10*time.Second, "the save of a logout whose state read failed once", func() bool {
		log, _ := os.ReadFile(filepath.Join(e.store.Dir, "log"))
		return strings.Contains(string(log), "logout: scrollback saved")
	})
	if !scrollbackHas(t, scrollback, text) {
		t.Fatal("the scrollback file lacks the last output")
	}
}

// A logind that answers no question (a stuck bus) holds the guard for the
// question's time, not without end: the logout watch waits for the next
// session's end, and a new lock is taken once the old one went.
func TestShutdownGuardGoesOnPastASilentLogind(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	stubLogind(t, e)
	e.start(t, "proj-a", e.mkdir(t, "proj-a"))
	e.waitWaits(t, "PrepareForShutdown", 1)
	e.waitWaits(t, "SessionRemoved", 1)
	e.signal(t, "silent", "")
	e.signal(t, "session-removed", `us 1 "/org/freedesktop/login1/session/_31"`)
	e.signal(t, "shutdown", "b false")
	e.waitWaits(t, "SessionRemoved", 2)
	tmuxtest.WaitFor(t, 10*time.Second, "a new lock", func() bool {
		return len(e.Calls("systemd-inhibit")) == 2
	})
}

// The guard and everything it started end with the server: tmux sends its
// run-shell jobs SIGTERM as it exits. A guard that died of it left its
// lock, shutdown-wait and the waits running, the lock held for no server.
func TestShutdownGuardEndsWithItsServer(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	stubLogind(t, e)
	e.start(t, "proj-a", e.mkdir(t, "proj-a"))
	e.waitWaits(t, "PrepareForShutdown", 1)
	e.waitWaits(t, "SessionRemoved", 1)
	e.mustTmux(t, "kill-server")
	data, err := os.ReadFile(filepath.Join(e.Home, "pids"))
	if err != nil {
		t.Fatal(err)
	}
	pids := strings.Fields(string(data))
	var left []string
	defer func() {
		for _, pid := range left {
			stat, _ := os.ReadFile(filepath.Join("/proc", pid, "stat")) // gone since: empty
			t.Logf("left running: %s", stat)
		}
	}()
	tmuxtest.WaitFor(t, 5*time.Second, "the guard's processes to end", func() bool {
		left = slices.DeleteFunc(slices.Clone(pids), ended)
		return len(left) == 0
	})
}

// An upgrade that replaces tmux-revive under its running helpers makes
// each run the new program: tmux-init's new helpers find the old ones'
// locks taken and end, and the shutdown save ran the old code until the
// helpers were stopped by hand. The upgrade puts a new copy in place as an
// installer does, with a rename.
func TestHelpersFollowAnUpgrade(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "set -g @revive_scrollback_interval 300\n") // the loop runs, and captures nothing in the test's time
	stubLogind(t, e)
	e.start(t, "proj-a", e.mkdir(t, "proj-a"))
	e.waitWaits(t, "PrepareForShutdown", 1)
	holders := func() map[string]int {
		t.Helper()
		got := map[string]int{}
		for _, name := range []string{"scrollback", "shutdown"} {
			locks, err := filepath.Glob(filepath.Join(e.RuntimeDir, "tmux-revive", name+"-*.lock"))
			if err != nil {
				t.Fatal(err)
			}
			for _, l := range locks {
				if pid := tmuxtest.LockHolder(t, l); pid != 0 {
					got[name] = pid
				}
			}
		}
		return got
	}
	tmuxtest.WaitFor(t, 10*time.Second, "both helpers", func() bool { return len(holders()) == 2 })
	data, err := os.ReadFile(filepath.Join(e.Home, "pids"))
	if err != nil {
		t.Fatal(err)
	}
	guards := strings.Fields(string(data)) // the old guard's lock and its waits

	link := filepath.Join(e.Bin, "tmux-revive")
	upgraded := filepath.Join(e.Dir, "tmux-revive-upgraded")
	data, err = os.ReadFile(link)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(upgraded, data, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(upgraded, link+".new"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(link+".new", link); err != nil {
		t.Fatal(err)
	}
	want, err := os.Stat(upgraded)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]int
	tmuxtest.WaitFor(t, 10*time.Second, "both helpers on the upgraded program", func() bool {
		got = holders()
		for _, name := range []string{"scrollback", "shutdown"} {
			exe, err := os.Stat(fmt.Sprintf("/proc/%d/exe", got[name]))
			if got[name] == 0 || err != nil || !os.SameFile(exe, want) {
				return false
			}
		}
		return true
	})
	e.waitWaits(t, "PrepareForShutdown", 2) // the new guard's own lock
	tmuxtest.WaitFor(t, 5*time.Second, "the old guard's processes to end", func() bool {
		return len(slices.DeleteFunc(slices.Clone(guards), ended)) == 0
	})
}

// ended reports whether the process pid has exited: gone, or a zombie
// (a container's first process may never reap the orphans it adopts).
func ended(pid string) bool {
	stat, err := os.ReadFile(filepath.Join("/proc", pid, "stat"))
	if err != nil {
		return true
	}
	// The state follows the command, which is in parentheses.
	i := strings.LastIndex(string(stat), ") ")
	return i >= 0 && strings.HasPrefix(string(stat)[i+2:], "Z")
}
