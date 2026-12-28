package cli

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/hookjob"
	"github.com/influento/tmux-plugins/internal/lockfile"
	"github.com/influento/tmux-plugins/internal/tmux"
	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-revive/internal/revive"
)

func TestParseWhen(t *testing.T) {
	loc := time.FixedZone("test", 3600)
	now := time.Date(2026, 11, 3, 18, 30, 0, 0, loc)
	for _, c := range []struct {
		in   string
		want time.Time
	}{
		{"14:02:37", time.Date(2026, 11, 3, 14, 2, 37, 0, loc)},
		{"14:02", time.Date(2026, 11, 3, 14, 2, 0, 0, loc)},
		{"2026-11-01 09:05", time.Date(2026, 11, 1, 9, 5, 0, 0, loc)},
		{"2026-11-01 09:05:07", time.Date(2026, 11, 1, 9, 5, 7, 0, loc)},
		{"2026-11-01T09:05:07", time.Date(2026, 11, 1, 9, 5, 7, 0, loc)},
		{"2026-11-01T09:05:07Z", time.Date(2026, 11, 1, 9, 5, 7, 0, time.UTC)},
	} {
		got, err := parseWhen(c.in, now)
		if err != nil || !got.Equal(c.want) {
			t.Errorf("parseWhen(%q) = %v, %v; want %v", c.in, got, err, c.want)
		}
	}
	if _, err := parseWhen("yesterday", now); err == nil {
		t.Error("parseWhen(yesterday) did not fail")
	}
}

func TestUsageAndVersion(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := Main("v1.2.3", []string{"--version"}, &out, &errOut); code != 0 || out.String() != "v1.2.3\n" {
		t.Errorf("--version: code %d, %q", code, out.String())
	}
	for _, args := range [][]string{nil, {"nope"}, {"forget-session"}, {"shell-init"}, {"save", "extra"}} {
		out.Reset()
		errOut.Reset()
		if code := Main("dev", args, &out, &errOut); code != 2 || !strings.Contains(errOut.String(), "usage:") {
			t.Errorf("%q: code %d, stderr %q; want 2 and the usage", args, code, errOut.String())
		}
	}
}

// A hook's job prints nothing and exits 0; what its command printed, and
// its exit code, are a line of the log in the state folder.
func TestHookJobLogsToStateDir(t *testing.T) {
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	t.Cleanup(func() { _ = debug.SetCrashOutput(nil, debug.CrashOptions{}) })

	var out, errOut bytes.Buffer
	if code := Main("dev", []string{hookjob.Arg, "nope"}, &out, &errOut); code != 0 || out.Len() != 0 || errOut.Len() != 0 {
		t.Errorf("code %d, stdout %q, stderr %q; want 0 and no output", code, out.String(), errOut.String())
	}
	log, err := os.ReadFile(filepath.Join(state, "tmux-revive", "log"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"tmux hook nope: usage:", "exit 2"} {
		if !strings.Contains(string(log), want) {
			t.Errorf("log %q; want it to contain %q", log, want)
		}
	}
}

func TestShellInitZsh(t *testing.T) {
	a := newApp("dev", nil, nil, func(string) string { return "" })
	var out bytes.Buffer
	a.stdout = &out
	if err := a.shellInit("zsh"); err != nil {
		t.Fatal(err)
	}
	script := out.String()
	programs := "_tmux_revive_programs=(vi vim nvim emacs man less more tail top htop irssi weechat mutt ssh)\n"
	for _, want := range []string{"add-zsh-hook chpwd", "ZSH_SUBSHELL", programs, "&!"} {
		if !strings.Contains(script, want) {
			t.Errorf("script lacks %q:\n%s", want, script)
		}
	}
	if err := a.shellInit("bash"); err == nil {
		t.Error("shell-init bash did not fail")
	}
	zsh, err := exec.LookPath("zsh")
	if err != nil {
		t.Skip("zsh not installed")
	}
	f := filepath.Join(t.TempDir(), "init.zsh")
	if err := os.WriteFile(f, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, err := exec.Command(zsh, "-n", f).CombinedOutput(); err != nil {
		t.Errorf("zsh -n: %v\n%s", err, b)
	}
}

// A program name from @revive_programs that zsh would expand or split
// reaches the hooks as the one word it is.
func TestShellInitQuotesPrograms(t *testing.T) {
	t.Parallel()
	s := tmuxtest.Start(t, tmuxtest.Options{})
	s.MustTmux(t, "set-option", "-g", revive.OptPrograms, "nvim it's =notes $HOME;x *.go")

	var out bytes.Buffer
	a := newApp("dev", &out, io.Discard, func(k string) string {
		if k == "TMUX" {
			return s.Socket + ",0,0"
		}
		return ""
	})
	a.tmux = &tmux.Client{Socket: s.Socket, Env: s.Environ(), Timeout: 5 * time.Second}
	if err := a.shellInit("zsh"); err != nil {
		t.Fatal(err)
	}
	script := out.String()
	if want := `_tmux_revive_programs=(nvim 'it'\''s' '=notes' '$HOME;x' '*.go')` + "\n"; !strings.Contains(script, want) {
		t.Errorf("script lacks %q:\n%s", want, script)
	}
	zsh, err := exec.LookPath("zsh")
	if err != nil {
		t.Skip("zsh not installed")
	}
	f := filepath.Join(t.TempDir(), "init.zsh")
	if err := os.WriteFile(f, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := exec.Command(zsh, "-f", "-c", `source "$1" && print -rl -- "${_tmux_revive_programs[@]}"`, "zsh", f).CombinedOutput()
	if want := "nvim\nit's\n=notes\n$HOME;x\n*.go\n"; err != nil || string(got) != want {
		t.Errorf("zsh holds the programs %q (%v), want %q", got, err, want)
	}
}

func TestHookEvents(t *testing.T) {
	if !slices.Contains(saveHooks, "session-closed") || len(saveHooks) == 0 {
		t.Errorf("saveHooks = %v", saveHooks)
	}
	if !strings.Contains(optionHook, "#{hook_argument_0}") || !strings.Contains(optionHook, "@revive_cmd") {
		t.Errorf("optionHook = %q", optionHook)
	}
}

func TestPerServerLock(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	sock := filepath.Join(dir, "tmux.sock")
	if err := os.WriteFile(sock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	a := newApp("dev", nil, nil, func(k string) string {
		if k == "TMUX" {
			return sock + ",1234,0"
		}
		return ""
	})
	a.r.LockDir = dir

	unlock, alive, ok, err := a.perServer("scrollback")
	if err != nil || !ok {
		t.Fatalf("first perServer: ok=%v, err=%v", ok, err)
	}
	if !alive() {
		t.Error("alive() = false while socket exists")
	}
	if _, _, ok2, err2 := a.perServer("scrollback"); err2 != nil || ok2 {
		t.Errorf("second perServer while held: ok=%v, err=%v; want false, nil", ok2, err2)
	}
	unlock()

	unlock2, _, ok3, err3 := a.perServer("scrollback")
	if err3 != nil || !ok3 {
		t.Fatalf("perServer after unlock: ok=%v, err=%v", ok3, err3)
	}
	unlock2()

	if err := os.Remove(sock); err != nil {
		t.Fatal(err)
	}
	if alive() {
		t.Error("alive() = true after socket removed")
	}
}

func TestTermSizeNonTTY(t *testing.T) {
	t.Parallel()
	f, err := os.CreateTemp(t.TempDir(), "not-a-tty")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, _, err := termSize(int(f.Fd())); err == nil || !strings.Contains(err.Error(), "terminal size:") {
		t.Errorf("termSize(regular file) err = %v; want terminal size error", err)
	}
}

// A save lock that never goes free (a restore that hangs) holds a save and
// capture for its limit, not without end: the logout watch and the
// shutdown's lock wait behind it.
func TestSaveAndCaptureGivesUpAStuckLock(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	env := map[string]string{
		"XDG_STATE_HOME":  filepath.Join(dir, "state"),
		"XDG_RUNTIME_DIR": filepath.Join(dir, "run"),
	}
	a := newApp("dev", io.Discard, io.Discard, func(name string) string { return env[name] })
	a.tmux.Socket = filepath.Join(dir, "no-server")
	unlock, err := lockfile.Lock(context.Background(), filepath.Join(a.r.LockDir, "save.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.saveAndCapture(context.Background(), 50*time.Millisecond, "logout")
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the save still waits for the lock")
	}
	log, err := os.ReadFile(filepath.Join(a.store.Dir, "log"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "logout save: "; !strings.Contains(string(log), want) || !strings.Contains(string(log), context.DeadlineExceeded.Error()) {
		t.Errorf("log = %q; want %q with the deadline", log, want)
	}
}
