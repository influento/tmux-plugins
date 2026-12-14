// Package cli is jobgate's command line: run a job when the machine has
// room for it, and show the jobs and their past runs.
package cli

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"text/tabwriter"
	"time"

	"github.com/influento/tmux-plugins/internal/applog"
	"github.com/influento/tmux-plugins/jobgate/internal/gate"
)

const usage = `usage:
  jobgate run [--exclusive] [--max D] [--wait-max D] [--key KEY] -- CMD [ARGS...]
                                       run CMD once the machine has room: a heavy job
                                       (gate, build, tests) at nice 19, beside other
                                       heavy jobs; it waits only while an exclusive
                                       job runs or waits, or CPU stall or memory says
                                       the machine is full (then the shortest job goes
                                       first). --exclusive is for a precise
                                       measurement: no new job starts, the running
                                       ones end first, CMD runs at your priority, and
                                       the others go on when it ends or after --max
                                       (20m); two exclusive commands never run at once.
                                       After --wait-max (30m) a job runs anyway, past
                                       heavy jobs. A jobgate run inside CMD is part of
                                       the job and runs at once. Exits with CMD's code.
                                       Run it from a background shell: a waiting agent
                                       still takes messages
  jobgate status [--json]              the running and the waiting jobs, and why each waits
  jobgate stats [--json]               each job's runs: wait and run time, median, p90, worst
  jobgate --version`

// App is jobgate with the machine it reads.
type App struct {
	Version        string
	Stdout, Stderr io.Writer
	Getenv         func(string) string
	Proc           string // /proc
	// RuntimeBase holds each user's runtime folder (/run/user), the
	// shared one when XDG_RUNTIME_DIR is unset.
	RuntimeBase string
	Limits      gate.Limits
}

// logLimit and runsLimit are where the logs move to .old.
const (
	logLimit  = 1 << 20
	runsLimit = 4 << 20
)

// Main runs one command and returns the exit code.
func (a *App) Main(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(a.Stderr, usage)
		return 2
	}
	switch args[0] {
	case "run":
		return a.run(args[1:])
	case "status":
		return a.status(args[1:])
	case "stats":
		return a.stats(args[1:])
	case "--version", "version":
		fmt.Fprintln(a.Stdout, a.Version)
		return 0
	case "--help", "-h", "help":
		fmt.Fprintln(a.Stdout, usage)
		return 0
	}
	fmt.Fprintf(a.Stderr, "jobgate: unknown command %q\n%s\n", args[0], usage)
	return 2
}

func (a *App) dir() gate.Dir {
	rt := a.Getenv("XDG_RUNTIME_DIR")
	if rt == "" {
		// Where every other job on the machine is: a folder of its own
		// would see none of them.
		rt = filepath.Join(a.RuntimeBase, strconv.Itoa(os.Getuid()))
	}
	return gate.Dir{Path: filepath.Join(rt, "jobgate")}
}

func (a *App) stateDir() string {
	s := a.Getenv("XDG_STATE_HOME")
	if s == "" {
		s = filepath.Join(a.Getenv("HOME"), ".local", "state")
	}
	return filepath.Join(s, "jobgate")
}

func (a *App) runsPath() string { return filepath.Join(a.stateDir(), "runs.jsonl") }

// logf writes a line to jobgate's log: what no caller can show.
func (a *App) logf(format string, args ...any) {
	applog.Append(filepath.Join(a.stateDir(), "log"), logLimit,
		time.Now().Format(time.RFC3339)+" "+fmt.Sprintf(format, args...))
}

func (a *App) flags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	return fs
}

func (a *App) status(args []string) int {
	fs := a.flags("status")
	asJSON := fs.Bool("json", false, "print JSON")
	if fs.Parse(args) != nil {
		return 2
	}
	jobs, err := a.dir().Jobs()
	if err != nil {
		fmt.Fprintf(a.Stderr, "jobgate: %v\n", err)
		return 1
	}
	if *asJSON {
		if jobs == nil {
			jobs = []gate.Job{}
		}
		return a.printJSON(jobs)
	}
	now := time.Now()
	w := tabwriter.NewWriter(a.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "STATE\tKIND\tNAME\tFOR\tCMD\tWHY")
	for _, j := range jobs {
		since := j.Asked
		if !j.Started.IsZero() {
			since = j.Started
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%q\t%s\n", j.State, j.Kind, j.Name,
			now.Sub(since).Round(time.Second), j.Cmd, j.Why)
	}
	if err := w.Flush(); err != nil {
		return 1
	}
	return 0
}

func (a *App) stats(args []string) int {
	fs := a.flags("stats")
	asJSON := fs.Bool("json", false, "print JSON")
	if fs.Parse(args) != nil {
		return 2
	}
	runs, err := gate.ReadRuns(a.runsPath())
	if err != nil {
		fmt.Fprintf(a.Stderr, "jobgate: %v\n", err)
		return 1
	}
	st := gate.Stats(runs)
	if *asJSON {
		return a.printJSON(st)
	}
	ms := func(v int64) string { return (time.Duration(v) * time.Millisecond).Round(time.Second).String() }
	w := tabwriter.NewWriter(a.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "RUNS\tWAIT p50\tp90\tworst\tRUN p50\tp90\tworst\tKEY")
	for _, s := range st {
		fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", s.Runs,
			ms(s.Wait.P50), ms(s.Wait.P90), ms(s.Wait.Max), ms(s.Run.P50), ms(s.Run.P90), ms(s.Run.Max), s.Key)
	}
	if err := w.Flush(); err != nil {
		return 1
	}
	return 0
}

func (a *App) printJSON(v any) int {
	enc := json.NewEncoder(a.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		fmt.Fprintf(a.Stderr, "jobgate: %v\n", err)
		return 1
	}
	return 0
}
