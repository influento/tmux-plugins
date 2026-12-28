// Package tmuxtest runs a private tmux server for integration tests.
//
// Each Server lives in a Sandbox: its own HOME, XDG directories and a bin
// directory first on PATH, where stubs stand in for programs a test must not
// reach for real (notify-send, claude, swaymsg, systemctl, and logind's
// systemd-inhibit, busctl and loginctl). The rest of PATH leaves out the
// user's home, so installed copies in ~/.local/bin are out of reach. Nothing
// reads or writes the user's own tmux server, config or state.
//
// Tests that need a real tmux skip when tmux is not installed. Set
// TMUXTEST_REQUIRE=1 (CI does) to fail instead.
package tmuxtest

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/lockfile"
	"github.com/influento/tmux-plugins/internal/tmux"
)

// Require skips the test when a program it needs is missing, or fails it when
// TMUXTEST_REQUIRE is set.
func Require(tb testing.TB, programs ...string) {
	tb.Helper()
	for _, p := range programs {
		if _, err := exec.LookPath(p); err != nil {
			if os.Getenv("TMUXTEST_REQUIRE") != "" {
				tb.Fatalf("%s is required (TMUXTEST_REQUIRE is set): %v", p, err)
			}
			tb.Skipf("%s not installed", p)
		}
	}
}

// Sandbox is a private home for the programs under test.
type Sandbox struct {
	Dir        string // root of the sandbox
	Home       string
	ConfigHome string
	StateHome  string
	DataHome   string
	CacheHome  string
	RuntimeDir string // short path: sockets live here
	Bin        string // first on PATH; holds the stubs
	callsDir   string
	raceDir    string // set by InstallSelf
	env        map[string]string
}

// RecordCall is the shell code a stub starts with to record its call for
// Calls. It claims the next numbered folder (mkdir is atomic, so parallel
// calls never share one), writes the arguments NUL-separated and renames
// them into place, so a call Calls sees has all its arguments, then saves
// stdin. A stub whose sandbox is gone exits 1 and makes no folder: a
// number it cannot claim and that nobody holds means the folder is gone.
const RecordCall = `d="$TMUXTEST_CALLS/$(basename "$0")"
mkdir "$d" 2>/dev/null || [ -d "$d" ] || exit 1
n=0
while ! mkdir "$d/$(printf %06d "$n")" 2>/dev/null; do
  [ -e "$d/$(printf %06d "$n")" ] || exit 1
  n=$((n+1))
done
f="$d/$(printf %06d "$n")"
for a in "$@"; do printf '%s\0' "$a"; done > "$f/args.tmp"
mv "$f/args.tmp" "$f/args"
if [ ! -t 0 ]; then cat > "$f/stdin"; fi
`

// StubScript is the default body of a stub: it records its call and exits 0.
const StubScript = "#!/bin/sh\n" + RecordCall + "exit 0\n"

// systemctlStubScript records its call, prints "running" for
// is-system-running (system or --user), and exits 0.
const systemctlStubScript = "#!/bin/sh\n" + RecordCall +
	"case \"$1\" in\n" +
	"  is-system-running) echo running ;;\n" +
	"  --user) [ \"$2\" = \"is-system-running\" ] && echo running ;;\n" +
	"esac\n" +
	"exit 0\n"

// NewSandbox creates the directories and the default stubs: notify-send,
// claude, swaymsg, systemctl, systemd-inhibit, busctl and loginctl. The runtime directory is short because a unix socket path must fit
// in 108 bytes, and t.TempDir paths do not.
func NewSandbox(tb testing.TB) *Sandbox {
	tb.Helper()
	reapDeadOnce()
	dir := tb.TempDir()
	rt, err := os.MkdirTemp(shortTempBase(), "tt")
	if err != nil {
		tb.Fatalf("runtime dir: %v", err)
	}
	unlock, ok, err := lockfile.TryLock(filepath.Join(rt, ownerLock))
	if err != nil || !ok {
		_ = os.RemoveAll(rt)
		tb.Fatalf("lock the sandbox (taken: %v): %v", !ok, err)
	}
	calls := filepath.Join(dir, "calls")
	// Runs after the test's own cleanups and before dir goes.
	tb.Cleanup(func() {
		defer unlock()
		if left := endSandbox(rt, calls, stopWithin); len(left) > 0 {
			tb.Errorf("processes %v outlived the sandbox", left)
		}
	})
	if err := os.Chmod(rt, 0o700); err != nil {
		tb.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rt, sandboxDirFile), []byte(dir), 0o600); err != nil {
		tb.Fatal(err)
	}
	s := &Sandbox{
		Dir:        dir,
		Home:       filepath.Join(dir, "home"),
		ConfigHome: filepath.Join(dir, "home", ".config"),
		StateHome:  filepath.Join(dir, "home", ".local", "state"),
		DataHome:   filepath.Join(dir, "home", ".local", "share"),
		CacheHome:  filepath.Join(dir, "home", ".cache"),
		RuntimeDir: rt,
		Bin:        filepath.Join(dir, "bin"),
		callsDir:   calls,
	}
	for _, d := range []string{s.Home, s.ConfigHome, s.StateHome, s.DataHome, s.CacheHome, s.Bin, s.callsDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			tb.Fatal(err)
		}
	}
	s.env = map[string]string{
		"HOME":            s.Home,
		"XDG_CONFIG_HOME": s.ConfigHome,
		"XDG_STATE_HOME":  s.StateHome,
		"XDG_DATA_HOME":   s.DataHome,
		"XDG_CACHE_HOME":  s.CacheHome,
		"XDG_RUNTIME_DIR": s.RuntimeDir,
		"TMUX_TMPDIR":     s.RuntimeDir,
		"TMPDIR":          filepath.Join(dir, "tmp"),
		"PATH":            s.Bin + string(os.PathListSeparator) + systemPath(),
		"SHELL":           "/bin/sh",
		"TERM":            "xterm-256color",
		"LANG":            "C.UTF-8",
		"LC_ALL":          "C.UTF-8",
		"TMUXTEST_CALLS":  s.callsDir,
	}
	if err := os.MkdirAll(s.env["TMPDIR"], 0o700); err != nil {
		tb.Fatal(err)
	}
	for _, name := range []string{"notify-send", "claude", "swaymsg", "systemd-inhibit", "busctl", "loginctl"} {
		s.Stub(tb, name, StubScript)
	}
	s.Stub(tb, "systemctl", systemctlStubScript)
	return s
}

// stopWithin is how long a sandbox's processes get to be gone once killed.
const stopWithin = 5 * time.Second

// endSandbox kills every process still running with the sandbox's
// environment (its calls folder tells it), such as a notifier a hook
// left in the background, and waits until they are gone: one could write
// into the sandbox while it is removed. The tmux server goes the same way,
// never through kill-server: a server that exits on its own runs its
// session-closed hooks, whose jobs start as it goes. It then removes the
// runtime folder rt. If processes still run it returns them and keeps rt:
// reapDead finds the sandbox by it.
func endSandbox(rt, calls string, within time.Duration) []int {
	left := stopAll("TMUXTEST_CALLS="+calls, within)
	if len(left) == 0 {
		_ = os.RemoveAll(rt)
	}
	return left
}

// Files in a sandbox's runtime folder that tie it to the test process
// that made it: that process holds the lock while the sandbox lives, and
// the other file names the sandbox's folder.
const (
	ownerLock      = "tmuxtest.lock"
	sandboxDirFile = "tmuxtest.dir"
)

// reapDeadOnce reaps the dead tests' sandboxes once per test process.
var reapDeadOnce = sync.OnceFunc(func() { reapDead(shortTempBase()) })

// reapDead stops the processes of each sandbox under base whose test
// process let go of it, and removes its folders: a process that dies (a
// signal, the panic of -test.timeout) runs no cleanups, and endSandbox can
// run out of time. A sandbox whose processes
// do not stop stays for the next try.
func reapDead(base string) {
	rts, err := filepath.Glob(filepath.Join(base, "tt*"))
	if err != nil {
		return // the pattern is fixed: only a bad pattern errs
	}
	for _, rt := range rts {
		dirFile := filepath.Join(rt, sandboxDirFile)
		dir, err := os.ReadFile(dirFile)
		if err != nil {
			continue // not a sandbox, one still being made, or one from before the lock
		}
		unlock, ok, err := lockfile.TryLock(filepath.Join(rt, ownerLock))
		if err != nil || !ok {
			continue // its test runs
		}
		if _, err := os.Stat(dirFile); err != nil {
			// Its test ended meanwhile and removed the runtime folder
			// before it let go of the lock; TryLock made the folder again.
			_ = os.RemoveAll(rt)
			unlock()
			continue
		}
		if len(stopAll("TMUXTEST_CALLS="+filepath.Join(string(dir), "calls"), stopWithin)) == 0 {
			// The test's temporary folder holds the sandbox's (t.TempDir
			// makes ROOT/001): all of it was the dead test's.
			removeIn(filepath.Split(filepath.Dir(string(dir))))
			_ = os.RemoveAll(rt)
		}
		unlock()
	}
}

// removeIn removes the folder name directly under parent, and nothing
// outside parent. Best effort: a folder that stays is only litter.
func removeIn(parent, name string) {
	root, err := os.OpenRoot(parent)
	if err != nil {
		return // gone already
	}
	defer func() { _ = root.Close() }()
	_ = root.RemoveAll(name)
}

// stopAll kills every process with marker in its environment and waits
// until they are gone. It returns those that still run past within.
func stopAll(marker string, within time.Duration) []int {
	// A killed process lets go of its memory, environment included, before
	// it exits: it no longer shows the marker, so each one killed is
	// followed until it is a zombie or gone, and only a scan after that
	// counts. A scan lists /proc and then reads each process: one that
	// forks and exits in between hides itself and its child, which the
	// next scan finds.
	const cleanScans = 2
	killed := map[int]bool{}
	clean := 0
	deadline := time.Now().Add(within)
	for clean < cleanScans {
		var left []int
		for pid := range killed {
			if Alive(pid) {
				left = append(left, pid)
			}
		}
		if len(left) == 0 {
			if left = processesWith(marker); len(left) == 0 {
				clean++
				continue
			}
			clean = 0
		}
		// Before the deadline counts: on a throttled machine the first scan
		// alone can take longer.
		for _, pid := range left {
			_ = syscall.Kill(pid, syscall.SIGKILL) // gone already: nothing to stop
			killed[pid] = true
		}
		if time.Now().After(deadline) {
			return left
		}
		time.Sleep(10 * time.Millisecond)
	}
	return nil
}

// Alive reports whether process pid still runs: it exists and is no zombie.
func Alive(pid int) bool {
	b, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return false
	}
	i := bytes.LastIndexByte(b, ')')
	if i < 0 {
		return false
	}
	f := strings.Fields(string(b[i+1:]))
	return len(f) > 0 && f[0] != "Z" && f[0] != "X"
}

// processesWith lists the processes whose environment holds the variable
// marker (NAME=value). A zombie has no environment left, and runs nothing.
func processesWith(marker string) []int {
	des, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	want := []byte(marker + "\x00")
	var pids []int
	for _, de := range des {
		pid, err := strconv.Atoi(de.Name())
		if err != nil || pid == os.Getpid() {
			continue
		}
		env, err := os.ReadFile(filepath.Join("/proc", de.Name(), "environ"))
		if err != nil {
			continue
		}
		if bytes.HasPrefix(env, want) || bytes.Contains(env, append([]byte{0}, want...)) {
			pids = append(pids, pid)
		}
	}
	return pids
}

// systemPath is the test process's PATH without relative entries and
// without the user's home, where installed copies of the programs under test
// live (~/.local/bin).
func systemPath() string {
	home := os.Getenv("HOME")
	var keep []string
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		inHome := home != "" && (dir == home || strings.HasPrefix(dir, home+string(filepath.Separator)))
		if !filepath.IsAbs(dir) || inHome {
			continue
		}
		keep = append(keep, dir)
	}
	return strings.Join(keep, string(os.PathListSeparator))
}

// shortTempBase picks a base directory whose paths stay well under the
// socket limit.
func shortTempBase() string {
	if d := os.TempDir(); len(d) <= 40 {
		return d
	}
	return "/tmp"
}

// Stub installs an executable named name into the sandbox's bin directory.
func (s *Sandbox) Stub(tb testing.TB, name, script string) {
	tb.Helper()
	if err := os.WriteFile(filepath.Join(s.Bin, name), []byte(script), 0o755); err != nil {
		tb.Fatalf("stub %s: %v", name, err)
	}
}

// Link puts an existing program into the sandbox's bin directory under name.
func (s *Sandbox) Link(tb testing.TB, name, target string) {
	tb.Helper()
	if err := os.Symlink(target, filepath.Join(s.Bin, name)); err != nil {
		tb.Fatalf("link %s: %v", name, err)
	}
}

// Call is one recorded run of a stub.
type Call struct {
	Args  []string
	Stdin string
}

// Calls returns the recorded runs of the stub name, oldest first. A run
// still writing its arguments is left out.
func (s *Sandbox) Calls(name string) []Call {
	d := filepath.Join(s.callsDir, name)
	entries, _ := os.ReadDir(d) // none yet when the stub never ran
	var calls []Call
	for _, e := range entries {
		args, err := os.ReadFile(filepath.Join(d, e.Name(), "args"))
		if err != nil {
			continue
		}
		stdin, _ := os.ReadFile(filepath.Join(d, e.Name(), "stdin")) // none from a terminal
		var a []string
		if len(args) > 0 {
			a = strings.Split(strings.TrimSuffix(string(args), "\x00"), "\x00")
		}
		calls = append(calls, Call{Args: a, Stdin: string(stdin)})
	}
	return calls
}

// LookPath finds name on the sandbox's PATH. exec.Command searches the test
// process's own PATH, which would run an installed copy instead of the one
// under test, or miss a stub.
func (s *Sandbox) LookPath(name string) (string, error) {
	if strings.Contains(name, "/") {
		return name, nil
	}
	for _, dir := range filepath.SplitList(s.env["PATH"]) {
		p := filepath.Join(dir, name)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
			return p, nil
		}
	}
	return "", &exec.Error{Name: name, Err: exec.ErrNotFound}
}

// Cmd builds a command found on the sandbox's PATH, with the sandbox's
// environment and HOME as its folder.
func (s *Sandbox) Cmd(tb testing.TB, name string, args ...string) *exec.Cmd {
	tb.Helper()
	path, err := s.LookPath(name)
	if err != nil {
		tb.Fatal(err)
	}
	cmd := exec.CommandContext(context.Background(), path, args...)
	cmd.Args[0] = name
	cmd.Env = s.Environ()
	cmd.Dir = s.Home
	return cmd
}

// Setenv sets a variable in the environment every program in the sandbox
// gets. Set it before Start: the tmux server keeps the environment it
// started with.
func (s *Sandbox) Setenv(key, value string) { s.env[key] = value }

// inherited lists the only variables taken from the test process. Everything
// else is left out, so nothing under test can reach the user's desktop
// (SWAYSOCK, WAYLAND_DISPLAY, DBUS_SESSION_BUS_ADDRESS), tmux server (TMUX)
// or agent session (CLAUDECODE).
var inherited = []string{"USER", "LOGNAME", "TZ"}

// Environ returns the sandbox environment, plus extra KEY=value entries.
func (s *Sandbox) Environ(extra ...string) []string {
	var env []string
	for _, k := range inherited {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	for k, v := range s.env {
		env = append(env, k+"="+v)
	}
	return append(env, extra...)
}

// DefaultConfig is the tmux config a Server starts with unless the test
// passes its own.
const DefaultConfig = `set -g default-shell /bin/sh
set -g history-limit 5000
set -g base-index 0
set -g mode-keys vi
`

// Options configure Start.
type Options struct {
	Config  string // tmux config; DefaultConfig when empty
	Session string // first session's name; "main" when empty
	Command string // first pane's command; the default shell when empty
	Width   int    // first session's size; 120x40 when zero
	Height  int
}

// Server is a private tmux server in its own Sandbox.
type Server struct {
	*Sandbox
	Socket string
	Config string
	Client *tmux.Client
}

// Start starts a server in a new sandbox and kills it when the test ends.
func Start(tb testing.TB, opts Options) *Server {
	tb.Helper()
	Require(tb, "tmux")
	sb := NewSandbox(tb)
	return StartIn(tb, sb, opts)
}

// StartIn starts a server in an existing sandbox.
func StartIn(tb testing.TB, sb *Sandbox, opts Options) *Server {
	tb.Helper()
	Require(tb, "tmux")
	if opts.Config == "" {
		opts.Config = DefaultConfig
	}
	if opts.Session == "" {
		opts.Session = "main"
	}
	if opts.Width == 0 {
		opts.Width, opts.Height = 120, 40
	}
	conf := filepath.Join(sb.Dir, "tmux.conf")
	if err := os.WriteFile(conf, []byte(opts.Config), 0o600); err != nil {
		tb.Fatal(err)
	}
	s := &Server{
		Sandbox: sb,
		Socket:  filepath.Join(sb.RuntimeDir, "s"),
		Config:  conf,
	}
	s.Client = &tmux.Client{Socket: s.Socket, Config: conf, Env: sb.Environ()}
	args := []string{
		"new-session", "-d", "-s", opts.Session,
		"-x", fmt.Sprint(opts.Width), "-y", fmt.Sprint(opts.Height),
	}
	if opts.Command != "" {
		args = append(args, opts.Command)
	}
	if _, err := s.Client.Run(context.Background(), args...); err != nil {
		tb.Fatalf("start tmux: %v", err)
	}
	return s
}

// Tmux runs a tmux command on the server.
func (s *Server) Tmux(args ...string) (string, error) {
	return s.Client.Output(context.Background(), args...)
}

// MustTmux runs a tmux command and fails the test on error.
func (s *Server) MustTmux(tb testing.TB, args ...string) string {
	tb.Helper()
	out, err := s.Tmux(args...)
	if err != nil {
		tb.Fatal(err)
	}
	return out
}

// Display expands a format for a target.
func (s *Server) Display(tb testing.TB, target, format string) string {
	tb.Helper()
	return s.MustTmux(tb, "display-message", "-p", "-t", target, format)
}

// PaneEnv is the environment of a program that runs inside pane on this
// server: the sandbox's, plus TMUX and TMUX_PANE as tmux sets them.
func (s *Server) PaneEnv(tb testing.TB, pane string, extra ...string) []string {
	tb.Helper()
	pid := s.MustTmux(tb, "display-message", "-p", "#{pid}")
	return s.Environ(append([]string{
		"TMUX=" + s.Socket + "," + pid + ",0",
		"TMUX_PANE=" + pane,
	}, extra...)...)
}

// InPane sets TMUX and TMUX_PANE in the test process itself, so code under
// test that runs plain `tmux` reaches this server and sees pane as current,
// and the sandbox's HOME and XDG folders.
func (s *Server) InPane(t *testing.T, pane string) {
	t.Helper()
	pid := s.MustTmux(t, "display-message", "-p", "#{pid}")
	t.Setenv("TMUX", s.Socket+","+pid+",0")
	t.Setenv("TMUX_PANE", pane)
	// The code under test keeps its files in the sandbox, not the user's.
	for _, name := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_RUNTIME_DIR"} {
		t.Setenv(name, s.env[name])
	}
}

// Command builds a command, found on the sandbox's PATH, that runs as if
// started inside pane.
func (s *Server) Command(tb testing.TB, pane, name string, args ...string) *exec.Cmd {
	tb.Helper()
	cmd := s.Cmd(tb, name, args...)
	cmd.Env = s.PaneEnv(tb, pane)
	return cmd
}

// WaitFor polls cond until it returns true or timeout passes.
func WaitFor(tb testing.TB, timeout time.Duration, what string, cond func() bool) {
	tb.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			tb.Fatalf("timed out after %v waiting for %s", timeout, what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// WaitForContent waits until the pane shows text.
func (s *Server) WaitForContent(tb testing.TB, pane, text string) {
	tb.Helper()
	WaitFor(tb, 5*time.Second, fmt.Sprintf("%q in pane %s", text, pane), func() bool {
		out, err := s.Tmux("capture-pane", "-p", "-t", pane)
		return err == nil && strings.Contains(out, text)
	})
}

// AttachedClient is a program running in a pseudo-terminal, usually a tmux
// client, for tests that need one: command-prompt, popups, client focus, the
// terminal's entry point.
type AttachedClient struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser
	mu    sync.Mutex
	out   strings.Builder
	done  chan struct{}
	err   error
}

// Attach attaches a client to session through script(1), which supplies the
// PTY: the standard library has none. Width and height size the terminal.
func (s *Server) Attach(tb testing.TB, session string, width, height int) *AttachedClient {
	tb.Helper()
	before := s.clientNames()
	c := s.Sandbox.Terminal(tb, fmt.Sprintf("exec tmux -S %s attach-session -t %s",
		shellQuote(s.Socket), shellQuote("="+session)), width, height)
	WaitFor(tb, 5*time.Second, "client to attach", func() bool {
		return len(s.clientNames()) > len(before)
	})
	return c
}

// Terminal runs a shell command in a new pseudo-terminal of the given size,
// with the sandbox environment, as a terminal emulator would. The program
// is killed when the test ends.
func (s *Sandbox) Terminal(tb testing.TB, command string, width, height int) *AttachedClient {
	tb.Helper()
	Require(tb, "script")
	inner := fmt.Sprintf("stty rows %d cols %d; %s", height, width, command)
	cmd := exec.CommandContext(context.Background(), "script", "-qfec", inner, "/dev/null")
	cmd.Env = s.Environ()
	cmd.Dir = s.Home
	stdin, err := cmd.StdinPipe()
	if err != nil {
		tb.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		tb.Fatal(err)
	}
	cmd.Stderr = cmd.Stdout
	c := &AttachedClient{cmd: cmd, stdin: stdin, done: make(chan struct{})}
	if err := cmd.Start(); err != nil {
		tb.Fatalf("terminal: %v", err)
	}
	go func() {
		r := bufio.NewReader(stdout)
		buf := make([]byte, 4096)
		for {
			n, err := r.Read(buf)
			c.mu.Lock()
			c.out.Write(buf[:n])
			c.mu.Unlock()
			if err != nil {
				break
			}
		}
		c.err = cmd.Wait()
		close(c.done)
	}()
	tb.Cleanup(c.Close)
	return c
}

// Exited reports whether the program has ended, and its error if so.
func (c *AttachedClient) Exited() (bool, error) {
	select {
	case <-c.done:
		return true, c.err
	default:
		return false, nil
	}
}

func (s *Server) clientNames() []string {
	out, err := s.Tmux("list-clients", "-F", "#{client_name}")
	if err != nil || out == "" {
		return nil
	}
	return strings.Split(out, "\n")
}

// Type sends raw bytes to the client's terminal, as keys typed by a user.
// The prefix key is whatever the config sets; C-b is "\x02".
func (c *AttachedClient) Type(tb testing.TB, keys string) {
	tb.Helper()
	if _, err := io.WriteString(c.stdin, keys); err != nil {
		tb.Fatalf("type %q: %v", keys, err)
	}
}

// Focus reports focus-in from the client's terminal, as a terminal does when
// its window gains focus. The server needs focus-events on. A new client
// counts as focused until its terminal reports focus-out; tmux 3.8 shows it
// in #{client_flags} ("focused"), and has no client_focused format.
func (c *AttachedClient) Focus(tb testing.TB) {
	tb.Helper()
	c.Type(tb, "\x1b[I")
}

// Blur reports focus-out.
func (c *AttachedClient) Blur(tb testing.TB) {
	tb.Helper()
	c.Type(tb, "\x1b[O")
}

// Output returns everything the client's terminal has printed so far.
func (c *AttachedClient) Output() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.out.String()
}

// Close detaches the client.
func (c *AttachedClient) Close() {
	_ = c.stdin.Close() // closed already once the program ended
	if c.cmd.Process != nil {
		_ = c.cmd.Process.Kill() // it may have ended already
	}
	select {
	case <-c.done:
	case <-time.After(2 * time.Second):
	}
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// LockHolder is the process that holds the flock of the file at path, as
// /proc/locks tells it; 0 for none, or no file.
func LockHolder(tb testing.TB, path string) int {
	tb.Helper()
	var st syscall.Stat_t
	if err := syscall.Stat(path, &st); err != nil {
		return 0
	}
	b, err := os.ReadFile("/proc/locks")
	if err != nil {
		tb.Fatal(err)
	}
	for line := range strings.Lines(string(b)) {
		// 1: FLOCK  ADVISORY  WRITE 1234 00:2a:5678 0 EOF
		f := strings.Fields(line)
		if len(f) < 6 || f[1] != "FLOCK" || !strings.HasSuffix(f[5], ":"+strconv.FormatUint(st.Ino, 10)) {
			continue
		}
		pid, _ := strconv.Atoi(f[4])
		return pid
	}
	return 0
}
