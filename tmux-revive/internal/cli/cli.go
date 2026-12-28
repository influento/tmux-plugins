// Package cli is tmux-revive's command line: it wires the tmux client and
// the snapshot store to the reviver, and runs a subcommand.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/influento/tmux-plugins/internal/hookjob"
	"github.com/influento/tmux-plugins/internal/tmux"
	"github.com/influento/tmux-plugins/tmux-revive/internal/revive"
	"github.com/influento/tmux-plugins/tmux-revive/internal/snapshot"
)

const usage = `usage:
  tmux-revive attach [--reattach]    the terminal's entry point: restore once
                                     per server, then attach. --reattach, run
                                     after a client exited with its server:
                                     land on the session this terminal's tty
                                     had. Exit 3: tmux does not answer
  tmux-revive restore [--from TIME]  add back what the running server lacks,
                                     from the newest snapshot or the newest
                                     one at or before TIME
  tmux-revive save [--settle DUR] [-v]
                                     save now; tmux hooks and the shell run it
  tmux-revive list                   the kept snapshots, newest last
  tmux-revive stop                   save, capture the scrollback and stop
                                     tmux; the windows that were open close
                                     and stay closed, a new terminal
                                     restores. Refused in an agent's pane,
                                     or when the state could not be saved
                                     (server not ready or stopping)
  tmux-revive forget-session NAME    leave NAME out of every later snapshot;
                                     prefix X runs it before kill-session
  tmux-revive capture                save every pane's scrollback now
  tmux-revive shell-init zsh         zsh hooks: save on cd, and when a
                                     restorable program starts or ends
  tmux-revive tmux-init              set tmux-revive's hooks at index [20],
                                     and start the scrollback timer and the
                                     shutdown guard
  tmux-revive --version
internal:
  tmux-revive paint FILE             print saved scrollback, then become the shell
  tmux-revive finish-restore         type the commands of the restore that
                                     attach made, while attach is the client
  tmux-revive scrollback-loop        capture scrollback every
                                     @revive_scrollback_interval seconds
  tmux-revive shutdown-guard         save and capture as a shutdown starts
                                     (a logind delay lock) or the last login
                                     session ends
  tmux-revive shutdown-wait          the guard's run under the lock
`

var errUsage = errors.New("usage")

// errNoAnswer is a server that takes connections but does not answer:
// attaching again would only wait again.
var errNoAnswer = errors.New("tmux does not answer")

// exitNoAnswer is the exit code of errNoAnswer.
const exitNoAnswer = 3

// app is one run of the command.
type app struct {
	version string
	stdout  io.Writer
	stderr  io.Writer
	getenv  func(string) string
	argv    []string // the command line this process was started with
	tmux    *tmux.Client
	store   *snapshot.Store
	r       *revive.Reviver
	// exec replaces the process with name and argv; syscall.Exec outside tests.
	exec func(name string, argv []string) error
}

func newApp(version string, stdout, stderr io.Writer, getenv func(string) string) *app {
	a := &app{version: version, stdout: stdout, stderr: stderr, getenv: getenv, argv: os.Args, exec: execve}
	a.tmux = &tmux.Client{Timeout: 5 * time.Second}
	a.store = &snapshot.Store{Dir: revive.StateDir(getenv)}
	self, _ := os.Executable() // unknown: restored panes start without their scrollback
	a.r = &revive.Reviver{Tmux: a.tmux, Store: a.store, LockDir: revive.RuntimeDir(getenv), Self: self}
	if self != "" {
		a.r.TypeLater = a.typeLater
	}
	return a
}

// Main runs tmux-revive with args (without the program name) and returns
// the exit code.
func Main(version string, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	if args[0] == hookjob.Arg {
		store := &snapshot.Store{Dir: revive.StateDir(os.Getenv)}
		return hookjob.Run(args[1:], filepath.Join(store.Dir, "log"), func(out io.Writer) int {
			return Main(version, args[1:], out, out)
		}, func(line string) { store.Logf(time.Now(), "%s", line) })
	}
	a := newApp(version, stdout, stderr, os.Getenv)
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "--version", "version":
		fmt.Fprintln(stdout, version)
		return 0
	case "-h", "--help", "help":
		fmt.Fprint(stdout, usage)
		return 0
	}
	err := a.command(cmd, rest)
	if errors.Is(err, errReplaced) {
		a.store.Logf(time.Now(), "%s: the program was replaced on disk; running the new one", cmd)
		err = a.runReplacement()
	}
	if errors.Is(err, errUsage) {
		fmt.Fprint(stderr, usage)
		return 2
	}
	if err != nil {
		fmt.Fprintf(stderr, "tmux-revive %s: %v\n", cmd, err)
		if errors.Is(err, errNoAnswer) {
			return exitNoAnswer
		}
		return 1
	}
	return 0
}

// command is a subcommand.
type command struct {
	// args is how many arguments it takes: anyArgs for one that parses its
	// own.
	args int
	run  func(a *app, args []string) error
}

const anyArgs = -1

var commands = map[string]command{
	"attach":  {args: anyArgs, run: (*app).attach},
	"restore": {args: anyArgs, run: (*app).restore},
	"save":    {args: anyArgs, run: (*app).save},
	"list":    {run: func(a *app, _ []string) error { return a.list() }},
	"stop": {run: func(a *app, _ []string) error {
		return a.withTimeout(2*time.Minute, func(ctx context.Context) error { return a.r.Stop(ctx, a.getenv("TMUX_PANE")) })
	}},
	"forget-session": {args: 1, run: func(a *app, args []string) error {
		if args[0] == "" {
			return errUsage
		}
		return a.withTimeout(70*time.Second, func(ctx context.Context) error { return a.r.Forget(ctx, args[0]) })
	}},
	"capture":         {run: func(a *app, _ []string) error { return a.withTimeout(2*time.Minute, a.r.Capture) }},
	"shell-init":      {args: 1, run: func(a *app, args []string) error { return a.shellInit(args[0]) }},
	"tmux-init":       {run: func(a *app, _ []string) error { return a.withTimeout(70*time.Second, a.tmuxInit) }},
	"paint":           {args: 1, run: func(a *app, args []string) error { return a.paint(args[0]) }},
	"finish-restore":  {run: func(a *app, _ []string) error { return a.finishRestore() }},
	"scrollback-loop": {run: func(a *app, _ []string) error { return a.scrollbackLoop() }},
	"shutdown-guard":  {run: func(a *app, _ []string) error { return a.shutdownGuard() }},
	"shutdown-wait":   {run: func(a *app, _ []string) error { return a.shutdownWait() }},
}

func (a *app) command(name string, args []string) error {
	c, ok := commands[name]
	if !ok || (c.args != anyArgs && len(args) != c.args) {
		return errUsage
	}
	return c.run(a, args)
}

func (a *app) withTimeout(d time.Duration, fn func(ctx context.Context) error) error {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	return fn(ctx)
}

// attach restores, then becomes the tmux client. Whatever fails, the
// terminal still gets a tmux session, unless the server does not answer:
// then a tmux client would hang too, so attach exits with the reason, and
// the terminal's script can give the user a shell.
func (a *app) attach(args []string) error {
	fs := flag.NewFlagSet("attach", flag.ContinueOnError)
	fs.SetOutput(a.stderr)
	reattach := fs.Bool("reattach", false, "land on the session this terminal's tty had")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return errUsage
	}
	tty := ""
	if *reattach {
		tty = stdinTTY()
	}
	var target string
	err := a.withTimeout(3*time.Minute, func(ctx context.Context) error {
		var err error
		target, err = a.r.Attach(ctx, tty)
		return err
	})
	if errors.Is(err, revive.ErrStopped) {
		return nil // exit 0: tmux-attach closes the window
	}
	if target == "" && errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%w: %w", errNoAnswer, err)
	}
	if err != nil {
		fmt.Fprintf(a.stderr, "tmux-revive attach: %v\n", err)
	}
	argv := a.tmuxArgv("new-session", "-A", "-s", "main")
	if target != "" {
		argv = a.tmuxArgv("attach-session", "-t", "="+target)
	}
	return a.exec(argv[0], argv)
}

// saveLockFD is where finish-restore finds the file that holds the save
// lock: the first of its exec.Cmd.ExtraFiles.
const saveLockFD = 3

// typeLater starts tmux-revive finish-restore, which types a restore's
// commands while this process becomes the tmux client: with the save lock,
// rest on its stdin, and a session of its own, so that what ends the
// terminal does not end it.
func (a *app) typeLater(save *os.File, rest []byte) error {
	in, out, err := os.Pipe()
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(context.Background(), a.r.Self, "finish-restore")
	cmd.Stdin = in
	cmd.ExtraFiles = []*os.File{save}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	err = cmd.Start()
	_ = in.Close()
	if err != nil {
		return errors.Join(err, out.Close())
	}
	// All of rest, before this process is replaced: the pipe is no
	// goroutine's to fill.
	_, err = out.Write(rest)
	if err = errors.Join(err, out.Close()); err != nil {
		// It read a part at most, and types nothing; attach types.
		return errors.Join(err, cmd.Process.Kill(), cmd.Wait())
	}
	return cmd.Process.Release()
}

// finishRestore is the process typeLater starts. Nobody reads what it
// prints, so its failure goes to the log.
func (a *app) finishRestore() error {
	err := a.withTimeout(3*time.Minute, func(ctx context.Context) error {
		rest, err := io.ReadAll(os.Stdin)
		if err != nil {
			return err
		}
		return a.r.FinishRestore(ctx, saveLockFD, rest)
	})
	if err != nil {
		a.store.Logf(time.Now(), "finish-restore: %v", err)
	}
	return err
}

// stdinTTY is the terminal on stdin, as tmux names a client's tty; "" when
// stdin is no terminal.
func stdinTTY() string {
	tty, err := os.Readlink("/proc/self/fd/0")
	if err != nil || !strings.HasPrefix(tty, "/dev/") {
		return ""
	}
	return tty
}

// tmuxArgv is a tmux command line on the reviver's server.
func (a *app) tmuxArgv(args ...string) []string {
	argv := []string{"tmux"}
	if a.tmux.Socket != "" {
		argv = append(argv, "-S", a.tmux.Socket)
	}
	return append(argv, args...)
}

func execve(name string, argv []string) error {
	path, err := exec.LookPath(name)
	if err != nil {
		return err
	}
	return syscall.Exec(path, argv, os.Environ())
}

func (a *app) restore(args []string) error {
	fs := flag.NewFlagSet("restore", flag.ContinueOnError)
	fs.SetOutput(a.stderr)
	from := fs.String("from", "", "the newest snapshot at or before this time, or a snapshot file")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return errUsage
	}
	snap, e, err := a.pick(*from)
	if err != nil {
		return err
	}
	return a.withTimeout(3*time.Minute, func(ctx context.Context) error {
		rep, err := a.r.Restore(ctx, snap, e)
		fmt.Fprint(a.stdout, rep.Summary())
		return err
	})
}

// pick finds the snapshot restore uses: the newest, the newest at or
// before a time, or a file.
func (a *app) pick(from string) (*snapshot.Snapshot, snapshot.Entry, error) {
	if strings.HasSuffix(from, ".json") {
		path := a.store.SnapshotPath(from)
		snap, err := a.store.Load(path)
		return snap, snapshot.Entry{Path: path, Time: timeOf(snap)}, err
	}
	var (
		snap *snapshot.Snapshot
		e    snapshot.Entry
		ok   bool
		err  error
	)
	if from == "" {
		snap, e, ok, err = a.store.Latest()
	} else {
		t, perr := parseWhen(from, time.Now())
		if perr != nil {
			return nil, e, perr
		}
		snap, e, ok, err = a.store.At(t)
	}
	if err != nil {
		return nil, e, err
	}
	if !ok {
		return nil, e, errors.New("no snapshot to restore")
	}
	return snap, e, nil
}

func timeOf(s *snapshot.Snapshot) time.Time {
	if s == nil {
		return time.Time{}
	}
	return s.Time
}

// parseWhen reads a local time: a date and time, or a time of day today.
func parseWhen(s string, now time.Time) (time.Time, error) {
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02 15:04"} {
		if t, err := time.ParseInLocation(layout, s, now.Location()); err == nil {
			return t, nil
		}
	}
	for _, layout := range []string{"15:04:05", "15:04"} {
		if t, err := time.ParseInLocation(layout, s, now.Location()); err == nil {
			y, m, d := now.Date()
			return time.Date(y, m, d, t.Hour(), t.Minute(), t.Second(), 0, now.Location()), nil
		}
	}
	return time.Time{}, fmt.Errorf("unknown time %q: use 15:04[:05] or 2006-01-02 15:04[:05]", s)
}

func (a *app) save(args []string) error {
	fs := flag.NewFlagSet("save", flag.ContinueOnError)
	fs.SetOutput(a.stderr)
	settle := fs.Duration("settle", 100*time.Millisecond, "wait before reading tmux, so a burst of changes saves once")
	verbose := fs.Bool("v", false, "print what the save did")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return errUsage
	}
	return a.withTimeout(70*time.Second, func(ctx context.Context) error {
		res, err := a.r.Save(ctx, *settle)
		if err == nil && *verbose {
			fmt.Fprintln(a.stdout, res)
		}
		return err
	})
}

func (a *app) list() error {
	es, err := a.store.Entries()
	if err != nil {
		return err
	}
	if len(es) == 0 {
		fmt.Fprintln(a.stdout, "no snapshots")
		return nil
	}
	for _, e := range es {
		snap, err := a.store.Load(e.Path)
		if err != nil {
			fmt.Fprintf(a.stdout, "%s  unreadable: %v\n", e.Time.Local().Format("2006-01-02 15:04:05"), err)
			continue
		}
		fmt.Fprintf(a.stdout, "%s  %d sessions  %d windows  %d panes  %s\n",
			e.Time.Local().Format("2006-01-02 15:04:05"), len(snap.Sessions), snap.Windows(), snap.Panes(), filepath.Base(e.Path))
	}
	return nil
}

// errReplaced ends a helper (scrollback-loop, shutdown-guard) whose
// program was replaced on disk, by an upgrade or a rebuild: once the
// helper let its lock go, Main runs the new program in its place, with the
// same arguments. tmux-init starts new helpers, but they find the old
// ones' locks taken and end.
var errReplaced = errors.New("replaced on disk")

// replacedCheck reports whether the program this process was started as
// is no longer the file it runs.
func (a *app) replacedCheck() func() bool {
	path, err := exec.LookPath(a.argv[0])
	if err != nil {
		return func() bool { return false }
	}
	return func() bool {
		running, err := os.Stat("/proc/self/exe")
		if err != nil {
			return false
		}
		now, err := os.Stat(path)
		return err == nil && !os.SameFile(running, now)
	}
}

// runReplacement runs the program this process was started as in its
// place. A new file still being written (go build writes in place) does
// not run: then the process runs its own program again, which takes its
// lock back and looks again. It returns only when both fail.
func (a *app) runReplacement() error {
	return errors.Join(a.exec(a.argv[0], a.argv), a.exec("/proc/self/exe", a.argv))
}
