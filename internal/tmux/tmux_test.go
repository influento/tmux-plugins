package tmux_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/influento/tmux-plugins/internal/tmux"
	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
)

func TestOption(t *testing.T) {
	srv := tmuxtest.Start(t, tmuxtest.Options{})
	ctx := context.Background()
	c := srv.Client

	if _, ok, err := c.Option(ctx, "-g", "", "@unset_option"); err != nil || ok {
		t.Fatalf("unset option: ok=%v err=%v, want ok=false err=nil", ok, err)
	}
	srv.MustTmux(t, "set-option", "-g", "@x", "a b; $c")
	v, ok, err := c.Option(ctx, "-g", "", "@x")
	if err != nil || !ok || v != "a b; $c" {
		t.Fatalf("Option = %q, %v, %v; want %q, true, nil", v, ok, err, "a b; $c")
	}
	pane := srv.Display(t, "main", "#{pane_id}")
	srv.MustTmux(t, "set-option", "-p", "-t", pane, "@p", "pv")
	if v, ok, _ := c.Option(ctx, "-p", pane, "@p"); !ok || v != "pv" {
		t.Fatalf("pane option = %q, %v", v, ok)
	}
}

// Values keep a trailing semicolon, which tmux would otherwise read as a
// command separator; a lone ";" still separates commands.
func TestTrailingSemicolonIsLiteral(t *testing.T) {
	srv := tmuxtest.Start(t, tmuxtest.Options{})
	ctx := context.Background()
	c := srv.Client
	for _, v := range []string{"a;", `a\;`, "a;;", "question: why;"} {
		if _, err := c.Run(ctx, "set-option", "-g", "@x", v); err != nil {
			t.Fatal(err)
		}
		if got, _, err := c.Option(ctx, "-g", "", "@x"); err != nil || got != v {
			t.Errorf("stored %q, read back %q (%v)", v, got, err)
		}
	}
	if _, err := c.Run(ctx, "set-option", "-g", "@a", "1", ";", "set-option", "-g", "@b", "2"); err != nil {
		t.Fatal(err)
	}
	if got, err := c.Display(ctx, "", "#{@a}#{@b}"); err != nil || got != "12" {
		t.Errorf("two commands: %q (%v), want 12", got, err)
	}
}

func TestDisplay(t *testing.T) {
	srv := tmuxtest.Start(t, tmuxtest.Options{Session: "s1"})
	got, err := srv.Client.Display(context.Background(), "s1", "#{session_name}:#{window_index}")
	if err != nil || got != "s1:0" {
		t.Fatalf("Display = %q, %v", got, err)
	}
}

func TestErrorCarriesStderr(t *testing.T) {
	srv := tmuxtest.Start(t, tmuxtest.Options{})
	_, err := srv.Client.Run(context.Background(), "select-window", "-t", "no-such-session:9")
	if _, ok := errors.AsType[*tmux.Error](err); !ok {
		t.Fatalf("err = %v, want *tmux.Error", err)
	}
	if !strings.Contains(err.Error(), "no-such-session") {
		t.Errorf("error %q does not name the target", err)
	}
}

func TestErrorTruncatesArgs(t *testing.T) {
	short := &tmux.Error{
		Args:   []string{"select-window", "-t", "s1:0"},
		Stderr: "can't find session: s1\n",
	}
	if got, want := short.Error(), "tmux select-window -t s1:0: can't find session: s1"; got != want {
		t.Errorf("short = %q, want %q", got, want)
	}

	empty := &tmux.Error{Stderr: "no server running\n"}
	if got, want := empty.Error(), "tmux: no server running"; got != want {
		t.Errorf("empty = %q, want %q", got, want)
	}

	var batch []string
	for i := range 200 {
		if i > 0 {
			batch = append(batch, ";")
		}
		batch = append(batch, "set-option", "-p", "-t", "%1", "@k"+strconv.Itoa(i), strings.Repeat("v", 20))
	}
	batchErr := &tmux.Error{Args: batch, Stderr: "can't find pane: %1\n"}
	got := batchErr.Error()
	if !strings.HasPrefix(got, "tmux set-option ") {
		t.Errorf("batch error %q does not start with command name", got)
	}
	if !strings.HasSuffix(got, "...: can't find pane: %1") {
		t.Errorf("batch error %q does not end with ellipsis and stderr", got)
	}
	if len(got) > 200 {
		t.Errorf("batch error length = %d, want <= 200", len(got))
	}
	if len(batchErr.Args) != len(batch) {
		t.Errorf("Args mutated: got %d, want %d", len(batchErr.Args), len(batch))
	}

	// Truncating a multi-byte UTF-8 argument must stay valid UTF-8.
	huge := strings.Repeat("日", 200)
	utf8Err := &tmux.Error{
		Args:   []string{"send-keys", "-l", "-t", "%1", huge},
		Stderr: "can't find pane: %1\n",
	}
	gotUTF8 := utf8Err.Error()
	if !utf8.ValidString(gotUTF8) {
		t.Errorf("utf8 error is not valid UTF-8: %q", gotUTF8)
	}
	if !strings.HasSuffix(gotUTF8, "...: can't find pane: %1") {
		t.Errorf("utf8 error %q does not end with ellipsis and stderr", gotUTF8)
	}
	if utf8Err.Args[4] != huge {
		t.Errorf("Args[4] was modified")
	}
}

func TestErrorPreservesContextCause(t *testing.T) {
	tests := []struct {
		name string
		err  *tmux.Error
		want string
	}{
		{
			name: "stderr with deadline exceeded",
			err: &tmux.Error{
				Args:   []string{"wait-for", "ch"},
				Stderr: "server exited unexpectedly\n",
				Err:    context.DeadlineExceeded,
			},
			want: "tmux wait-for ch: server exited unexpectedly: context deadline exceeded",
		},
		{
			name: "stderr with wrapped canceled",
			err: &tmux.Error{
				Args:   []string{"run-shell", "sleep 5"},
				Stderr: "some warning\n",
				Err:    errors.Join(errors.New("signal: killed"), context.Canceled),
			},
			want: "tmux run-shell sleep 5: some warning: context canceled",
		},
		{
			name: "stderr with regular exit error",
			err: &tmux.Error{
				Args:   []string{"select-window", "-t", "s1:0"},
				Stderr: "can't find session: s1\n",
				Err:    errors.New("exit status 1"),
			},
			want: "tmux select-window -t s1:0: can't find session: s1",
		},
		{
			name: "empty stderr with err",
			err: &tmux.Error{
				Args: []string{"list-sessions"},
				Err:  context.DeadlineExceeded,
			},
			want: "tmux list-sessions: context deadline exceeded",
		},
		{
			name: "empty stderr and nil err with args",
			err: &tmux.Error{
				Args: []string{"list-sessions"},
			},
			want: "tmux list-sessions",
		},
		{
			name: "empty stderr and nil err without args",
			err:  &tmux.Error{},
			want: "tmux",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.err.Error(); got != tc.want {
				t.Errorf("Error() = %q, want %q", got, tc.want)
			}
		})
	}
}

// A socket folder tmux finds unsafe, as a sandbox shows /tmp, gives an
// error that says to run outside the sandbox.
func TestUnsafeSocketDirSaysSandbox(t *testing.T) {
	tmuxtest.Require(t, "tmux")
	sb := tmuxtest.NewSandbox(t)
	dir := t.TempDir()
	sock := filepath.Join(dir, "tmux-"+strconv.Itoa(os.Getuid()))
	if err := os.Mkdir(sock, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(sock, 0o777); err != nil {
		t.Fatal(err)
	}
	c := &tmux.Client{Env: sb.Environ("TMUX_TMPDIR=" + dir)}
	_, err := c.Run(context.Background(), "list-sessions")
	if err == nil || !strings.Contains(err.Error(), "unsafe permissions") || !strings.Contains(err.Error(), "outside the sandbox") {
		t.Fatalf("err = %v; want tmux's unsafe permissions and to run outside the sandbox", err)
	}
}

func TestNoServerIsAnError(t *testing.T) {
	tmuxtest.Require(t, "tmux")
	sb := tmuxtest.NewSandbox(t)
	c := &tmux.Client{Socket: sb.RuntimeDir + "/none", Env: sb.Environ()}
	if _, _, err := c.Option(context.Background(), "-g", "", "@x"); err == nil {
		t.Fatal("Option on a missing server: want an error, not an unset option")
	}
}

// A hung server is an error, not an unset option. The fake tmux never
// answers.
func TestOptionTimeoutIsAnError(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte("#!/bin/sh\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("TMUX", "") // else the client finds the server the tests run in
	c := &tmux.Client{Timeout: 200 * time.Millisecond}
	_, ok, err := c.Option(context.Background(), "-g", "", "@x")
	if ok || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Option on a hung server: ok=%v err=%v; want ok=false and a deadline error", ok, err)
	}
}

func TestOptionWithoutTmuxIsAnError(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("TMUX", "") // else the client finds the server the tests run in
	if _, ok, err := (&tmux.Client{}).Option(context.Background(), "-g", "", "@x"); ok || err == nil {
		t.Fatalf("Option without tmux: ok=%v err=%v; want an error", ok, err)
	}
}

// Built-in options always have a value, so an unknown one is a mistake.
func TestOptionUnknownBuiltinIsAnError(t *testing.T) {
	srv := tmuxtest.Start(t, tmuxtest.Options{})
	if _, ok, err := srv.Client.Option(context.Background(), "-g", "", "no-such-option"); ok || err == nil {
		t.Fatalf("Option for an unknown built-in: ok=%v err=%v; want an error", ok, err)
	}
}

func TestTimeout(t *testing.T) {
	srv := tmuxtest.Start(t, tmuxtest.Options{})
	c := *srv.Client
	c.Timeout = 200 * time.Millisecond
	start := time.Now()
	_, err := c.Run(context.Background(), "run-shell", "sleep 5")
	if err == nil {
		t.Fatal("want a timeout error")
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("Run returned after %v, want about 200ms", d)
	}
}

func TestNegativeTimeoutUsesDefault(t *testing.T) {
	srv := tmuxtest.Start(t, tmuxtest.Options{})
	c := *srv.Client
	c.Timeout = -time.Second
	ctx := context.Background()

	if got, err := c.Output(ctx, "display-message", "-p", "ok"); err != nil || got != "ok" {
		t.Fatalf("Output with negative timeout = %q, %v; want %q, nil", got, err, "ok")
	}
	if err := c.LoadBuffer(ctx, "b", []byte("hello")); err != nil {
		t.Fatalf("LoadBuffer with negative timeout: %v", err)
	}
	if got, err := c.Output(ctx, "show-buffer", "-b", "b"); err != nil || got != "hello" {
		t.Fatalf("show-buffer = %q, %v; want %q, nil", got, err, "hello")
	}
}

func TestSandboxStubsRecordCalls(t *testing.T) {
	srv := tmuxtest.Start(t, tmuxtest.Options{})
	pane := srv.Display(t, "main", "#{pane_id}")
	cmd := srv.Command(t, pane, "sh", "-c", `printf 'in' | notify-send -a tmux "a title" body`)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	calls := srv.Calls("notify-send")
	if len(calls) != 1 || strings.Join(calls[0].Args, "|") != "-a|tmux|a title|body" || calls[0].Stdin != "in" {
		t.Fatalf("calls = %+v", calls)
	}
}

// Hooks run in parallel, so stubs do too: no call may be lost.
func TestSandboxStubsRecordConcurrentCalls(t *testing.T) {
	sb := tmuxtest.NewSandbox(t)
	const n = 50
	cmds := make([]*exec.Cmd, n)
	for i := range cmds {
		cmds[i] = sb.Cmd(t, "notify-send", strconv.Itoa(i))
		if err := cmds[i].Start(); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range cmds {
		if err := c.Wait(); err != nil {
			t.Fatal(err)
		}
	}
	seen := map[string]bool{}
	for _, c := range sb.Calls("notify-send") {
		seen[strings.Join(c.Args, " ")] = true
	}
	if len(seen) != n {
		t.Fatalf("%d distinct calls recorded, want %d", len(seen), n)
	}
}

// Arguments come back exactly: a newline or an empty argument stays one
// argument, and no arguments are none.
func TestSandboxStubsKeepArguments(t *testing.T) {
	sb := tmuxtest.NewSandbox(t)
	want := []string{"two\nlines", "", "body"}
	for _, args := range [][]string{want, nil} {
		if out, err := sb.Cmd(t, "notify-send", args...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	calls := sb.Calls("notify-send")
	if len(calls) != 2 || !slices.Equal(calls[0].Args, want) || len(calls[1].Args) != 0 {
		t.Fatalf("calls = %q, want %q then no arguments", calls, want)
	}
}

func TestSandboxHidesDesktop(t *testing.T) {
	t.Setenv("SWAYSOCK", "/run/user/0/sway.sock")
	sb := tmuxtest.NewSandbox(t)
	for _, kv := range sb.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch k {
		case "SWAYSOCK", "TMUX", "TMUX_PANE", "DBUS_SESSION_BUS_ADDRESS", "WAYLAND_DISPLAY":
			t.Errorf("%s leaks into the sandbox", k)
		}
		if k == "HOME" && strings.TrimPrefix(kv, "HOME=") == os.Getenv("HOME") {
			t.Error("HOME is the real home")
		}
	}
}

func TestAttachedClient(t *testing.T) {
	srv := tmuxtest.Start(t, tmuxtest.Options{Command: "cat"})
	c := srv.Attach(t, "main", 100, 30)
	size := srv.MustTmux(t, "list-clients", "-F", "#{client_width}x#{client_height}")
	if size != "100x30" {
		t.Errorf("client size = %q, want 100x30", size)
	}
	c.Type(t, "hello\r")
	srv.WaitForContent(t, "main", "hello")
}

func TestAttachedClientFocus(t *testing.T) {
	srv := tmuxtest.Start(t, tmuxtest.Options{
		Config:  tmuxtest.DefaultConfig + "set -g focus-events on\n",
		Command: "cat",
	})
	c := srv.Attach(t, "main", 80, 24)
	// tmux 3.8 has no client_focused format; the flag is in client_flags.
	focused := func() bool {
		flags := srv.MustTmux(t, "list-clients", "-F", "#{client_flags}")
		return slices.Contains(strings.Split(flags, ","), "focused")
	}
	if !focused() {
		t.Fatal("a new client is not focused")
	}
	c.Blur(t)
	tmuxtest.WaitFor(t, 2*time.Second, "blur", func() bool { return !focused() })
	c.Focus(t)
	tmuxtest.WaitFor(t, 2*time.Second, "focus", focused)
}

// Programs installed in the user's home (~/.local/bin) are out of the
// sandbox's reach: there they would be the user's copies, not the ones under
// test.
func TestSandboxPathLeavesOutHome(t *testing.T) {
	home := t.TempDir()
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "tmuxtest-home-only"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	sb := tmuxtest.NewSandbox(t)
	if p, err := sb.LookPath("tmuxtest-home-only"); err == nil {
		t.Fatalf("the sandbox found %s", p)
	}
	if _, err := sb.LookPath("sh"); err != nil {
		t.Fatalf("the sandbox lost the system programs: %v", err)
	}
}

// Commands resolve on the sandbox's PATH: a stub wins over an installed
// program, and a program only the sandbox has is found.
func TestCommandUsesSandboxPath(t *testing.T) {
	srv := tmuxtest.Start(t, tmuxtest.Options{})
	srv.Stub(t, "tmuxtest-only-here", "#!/bin/sh\necho sandbox\n")
	pane := srv.Display(t, "main", "#{pane_id}")
	out, err := srv.Command(t, pane, "tmuxtest-only-here").Output()
	if err != nil || strings.TrimSpace(string(out)) != "sandbox" {
		t.Fatalf("output %q, error %v", out, err)
	}
	if _, err := exec.LookPath("tmuxtest-only-here"); err == nil {
		t.Fatal("the test process found the stub on its own PATH")
	}
}

// A wait outlives the client's timeout, takes a signal sent before it, and
// ends with its context.
func TestWaitFor(t *testing.T) {
	srv := tmuxtest.Start(t, tmuxtest.Options{})
	c := *srv.Client
	c.Timeout = 50 * time.Millisecond
	ctx := context.Background()

	go func() {
		time.Sleep(200 * time.Millisecond)
		_, _ = srv.Tmux("wait-for", "-S", "ch-a")
	}()
	if err := c.WaitFor(ctx, "ch-a"); err != nil {
		t.Fatalf("signalled later: %v", err)
	}

	srv.MustTmux(t, "wait-for", "-S", "ch-b")
	if err := c.WaitFor(ctx, "ch-b"); err != nil {
		t.Fatalf("signalled before: %v", err)
	}

	short, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	if err := c.WaitFor(short, "ch-c"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("never signalled: %v, want the context's deadline", err)
	}
}
