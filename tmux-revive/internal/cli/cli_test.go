package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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
	"github.com/influento/tmux-plugins/tmux-revive/internal/snapshot"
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

func TestPickByFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	a := newApp("dev", io.Discard, io.Discard, func(k string) string {
		if k == "XDG_STATE_HOME" {
			return dir
		}
		return ""
	})
	ts := time.Date(2026, 11, 3, 14, 0, 0, 0, time.UTC)
	stored, err := a.store.Write(&snapshot.Snapshot{
		Version:  snapshot.Version,
		Time:     ts,
		Sessions: []snapshot.Session{{Name: "proj-a"}},
	}, "", 0)
	if err != nil {
		t.Fatal(err)
	}

	snap, entry, err := a.pick(filepath.Base(stored.Path))
	if err != nil {
		t.Fatalf("pick(bare name): %v", err)
	}
	if entry.Path != stored.Path || !entry.Time.Equal(ts) || len(snap.Sessions) != 1 || snap.Sessions[0].Name != "proj-a" {
		t.Errorf("pick(bare name) = (%+v, %+v); want path %q, session proj-a", snap, entry, stored.Path)
	}

	extPath := filepath.Join(t.TempDir(), "custom.json")
	raw, err := os.ReadFile(stored.Path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(extPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	snap, entry, err = a.pick(extPath)
	if err != nil {
		t.Fatalf("pick(explicit path): %v", err)
	}
	if entry.Path != extPath || !entry.Time.Equal(ts) || len(snap.Sessions) != 1 || snap.Sessions[0].Name != "proj-a" {
		t.Errorf("pick(explicit path) = (%+v, %+v); want path %q, session proj-a", snap, entry, extPath)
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

// sandboxApp is an app whose folders are the test's own and whose tmux
// server does not exist.
func sandboxApp(t *testing.T, stdout io.Writer) *app {
	t.Helper()
	dir := t.TempDir()
	env := map[string]string{
		"XDG_STATE_HOME":  filepath.Join(dir, "state"),
		"XDG_RUNTIME_DIR": filepath.Join(dir, "run"),
	}
	a := newApp("dev", stdout, io.Discard, func(name string) string { return env[name] })
	a.tmux.Socket = filepath.Join(dir, "no-server")
	return a
}

// A subcommand with the wrong number of arguments, or an unknown one, runs
// nothing: it is a usage error.
func TestCommandArgumentCount(t *testing.T) {
	t.Parallel()
	a := sandboxApp(t, io.Discard)
	a.exec = func(_ string, argv []string) error {
		t.Errorf("exec %q", argv)
		return nil
	}
	for _, args := range [][]string{
		{"nope"},
		{"attach", "extra"},
		{"restore", "extra"},
		{"save", "extra"},
		{"list", "extra"},
		{"stop", "extra"},
		{"capture", "extra"},
		{"tmux-init", "extra"},
		{"scrollback-loop", "extra"},
		{"shutdown-guard", "extra"},
		{"shutdown-wait", "extra"},
		{"finish-restore", "extra"},
		{"forget-session"},
		{"forget-session", ""},
		{"forget-session", "proj-a", "extra"},
		{"shell-init"},
		{"shell-init", "zsh", "extra"},
		{"paint"},
		{"paint", "file", "extra"},
	} {
		if err := a.command(args[0], args[1:]); !errors.Is(err, errUsage) {
			t.Errorf("%q: %v; want the usage error", args, err)
		}
	}
}

// A subcommand with its number of arguments runs.
func TestCommandRuns(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	a := sandboxApp(t, &out)
	if err := a.command("list", nil); err != nil || out.String() != "no snapshots\n" {
		t.Errorf("list: %v, stdout %q; want no snapshots", err, out.String())
	}
	if err := a.command("shell-init", []string{"bash"}); err == nil || errors.Is(err, errUsage) {
		t.Errorf("shell-init bash: %v; want its own error", err)
	}
}

// The usage names every subcommand, and nothing that is none.
func TestUsageListsTheCommands(t *testing.T) {
	t.Parallel()
	var listed []string
	for _, m := range regexp.MustCompile(`(?m)^  tmux-revive ([a-z][a-z-]*)`).FindAllStringSubmatch(usage, -1) {
		listed = append(listed, m[1])
	}
	slices.Sort(listed)
	if got := slices.Sorted(maps.Keys(commands)); !slices.Equal(got, listed) {
		t.Errorf("commands %q; the usage lists %q", got, listed)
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
	if b, err := exec.CommandContext(t.Context(), zsh, "-n", f).CombinedOutput(); err != nil {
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
	got, err := exec.CommandContext(t.Context(), zsh, "-f", "-c", `source "$1" && print -rl -- "${_tmux_revive_programs[@]}"`, "zsh", f).CombinedOutput()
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
	defer func() {
		if err := f.Close(); err != nil {
			t.Error(err)
		}
	}()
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

func TestPaintUsesAppAbstractions(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	file := filepath.Join(dir, "scrollback.txt")
	if err := os.WriteFile(file, []byte("saved-line\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	type execCall struct {
		name string
		argv []string
	}

	t.Run("login shell from SHELL", func(t *testing.T) {
		t.Parallel()
		var out, errOut bytes.Buffer
		a := newApp("dev", &out, &errOut, func(k string) string {
			if k == "SHELL" {
				return "/bin/zsh"
			}
			return ""
		})
		a.tmux.Socket = filepath.Join(dir, "no-server")
		var calls []execCall
		a.exec = func(name string, argv []string) error {
			calls = append(calls, execCall{name: name, argv: slices.Clone(argv)})
			return nil
		}
		if err := a.paint(file); err != nil {
			t.Fatalf("paint: %v", err)
		}
		if out.String() != "saved-line\n\x1b[0m" {
			t.Errorf("stdout = %q; want %q", out.String(), "saved-line\n\x1b[0m")
		}
		if len(calls) != 1 || calls[0].name != "/bin/zsh" || !slices.Equal(calls[0].argv, []string{"-zsh"}) {
			t.Errorf("exec calls = %+v; want [{/bin/zsh [-zsh]}]", calls)
		}
	})

	t.Run("fallback to /bin/sh on exec error", func(t *testing.T) {
		t.Parallel()
		var out, errOut bytes.Buffer
		a := newApp("dev", &out, &errOut, func(k string) string {
			if k == "SHELL" {
				return "/nonexistent/shell"
			}
			return ""
		})
		a.tmux.Socket = filepath.Join(dir, "no-server")
		errFirst := errors.New("primary failed")
		errFallback := errors.New("fallback failed")
		var calls []execCall
		a.exec = func(name string, argv []string) error {
			calls = append(calls, execCall{name: name, argv: slices.Clone(argv)})
			if len(calls) == 1 {
				return errFirst
			}
			return errFallback
		}
		err := a.paint(file)
		if !errors.Is(err, errFirst) || !errors.Is(err, errFallback) {
			t.Errorf("paint err = %v; want both %v and %v", err, errFirst, errFallback)
		}
		if len(calls) != 2 ||
			calls[0].name != "/nonexistent/shell" || !slices.Equal(calls[0].argv, []string{"-shell"}) ||
			calls[1].name != "/bin/sh" || !slices.Equal(calls[1].argv, []string{"-sh"}) {
			t.Errorf("exec calls = %+v; want primary then /bin/sh -sh", calls)
		}
	})

	t.Run("tmux default-shell and default-command with non-file stdout", func(t *testing.T) {
		t.Parallel()
		s := tmuxtest.Start(t, tmuxtest.Options{})
		pane := s.MustTmux(t, "display-message", "-p", "#{pane_id}")
		s.MustTmux(t, "set-option", "-p", "-t", pane, revive.OptPaneID, "0123456789ab")
		s.MustTmux(t, "set-option", "-g", "default-shell", "/usr/bin/zsh")
		s.MustTmux(t, "set-option", "-g", "default-command", "echo hi")

		var out, errOut bytes.Buffer
		a := newApp("dev", &out, &errOut, func(k string) string {
			if k == "TMUX_PANE" {
				return pane
			}
			return ""
		})
		a.tmux = &tmux.Client{Socket: s.Socket, Env: s.Environ(), Timeout: 5 * time.Second}
		var calls []execCall
		a.exec = func(name string, argv []string) error {
			calls = append(calls, execCall{name: name, argv: slices.Clone(argv)})
			return nil
		}
		if err := a.paint(file); err != nil {
			t.Fatalf("paint: %v", err)
		}
		if out.String() != "saved-line\n\x1b[0m" {
			t.Errorf("stdout = %q; want %q", out.String(), "saved-line\n\x1b[0m")
		}
		if len(calls) != 1 || calls[0].name != "/usr/bin/zsh" || !slices.Equal(calls[0].argv, []string{"zsh", "-c", "echo hi"}) {
			t.Errorf("exec calls = %+v; want [{/usr/bin/zsh [zsh -c echo hi]}]", calls)
		}
	})
}

func TestTmuxInitMarksReadyAndClearsStopMark(t *testing.T) {
	t.Parallel()
	s := tmuxtest.Start(t, tmuxtest.Options{})
	dir := t.TempDir()
	env := map[string]string{
		"XDG_STATE_HOME":  filepath.Join(dir, "state"),
		"XDG_RUNTIME_DIR": filepath.Join(dir, "run"),
	}
	a := newApp("dev", io.Discard, io.Discard, func(name string) string { return env[name] })
	a.tmux = &tmux.Client{Socket: s.Socket, Env: s.Environ(), Timeout: 5 * time.Second}
	a.r.Tmux = a.tmux

	if err := os.MkdirAll(a.r.LockDir, 0o700); err != nil {
		t.Fatal(err)
	}
	stopMark := filepath.Join(a.r.LockDir, "stopped")
	if err := os.WriteFile(stopMark, []byte("12345\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := a.tmuxInit(context.Background()); err != nil {
		t.Fatalf("tmuxInit: %v", err)
	}
	if v, ok, err := a.tmux.Option(context.Background(), "-g", "", revive.OptReady); err != nil || !ok || v != "1" {
		t.Errorf("%s = (%q, %v, %v), want (\"1\", true, nil)", revive.OptReady, v, ok, err)
	}
	if _, err := os.Stat(stopMark); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stop mark after tmuxInit: stat err = %v, want ErrNotExist", err)
	}
}
