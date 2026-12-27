// Package cli is jobgate's command line: run a job when the machine has
// room for it, and show the jobs and their past runs.
package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/influento/tmux-plugins/internal/applog"
	"github.com/influento/tmux-plugins/jobgate/internal/gate"
)

const usage = `usage:
  jobgate run [--exclusive] [--max D] [--wait-max D] [--key KEY] -- CMD [ARGS...]
                                       run CMD once the machine has room: a heavy job
                                       (gate, build, tests) at nice 19, beside other
                                       heavy jobs. A short job (1 min or less by its
                                       last runs, or new) waits only while a sample
                                       runs, or memory is low (5 min at most); a long
                                       one also while the CPU is full, behind every
                                       short one, then the shortest goes first.
                                       --exclusive is one sample of a precise
                                       measurement: wrap each run, not the series. It
                                       starts at once, caps every other agent's box at
                                       5% of a core and holds new jobs while CMD runs
                                       at your priority, until it ends or --max (2m).
                                       Two never run at once; after one that held or
                                       slowed a job, the next waits as long again.
                                       Without the agents' boxes it waits for the
                                       running jobs first. After --wait-max (30m) a
                                       job runs anyway, past heavy jobs. A jobgate run inside CMD is part of
                                       the job and runs at once. Exits with CMD's code.
                                       Run it from a background shell: a waiting agent
                                       still takes messages
  jobgate status [--json]              the running and the waiting jobs, and why each waits
  jobgate stats [--json]               short and long jobs' waits beside the target,
                                       errors, and each job's runs: wait and run time,
                                       median, p90, worst
  jobgate log [--since D] [--json]     every event: each job's ask, waits, start and
                                       end, each sample's caps, and errors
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
	// Cgroup is the cgroup tree's root (/sys/fs/cgroup), where a sample
	// caps the agents' boxes.
	Cgroup string
	Limits gate.Limits
	// UserHome is the user's home folder when HOME is unset.
	UserHome func() (string, error)

	lastUncapErr string // last retry error logged by uncapNow
}

// logLimit, runsLimit and eventsLimit are where the logs move to .old.
const (
	logLimit    = 1 << 20
	runsLimit   = 4 << 20
	eventsLimit = 16 << 20
)

// Main runs one command and returns the exit code.
func (a *App) Main(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(a.Stderr, usage)
		return 2
	}
	switch args[0] {
	case "guard": // a sample's own: lifts its caps if it dies
		return a.guard(args[1:])
	case "run":
		return a.run(args[1:])
	case "status":
		return a.status(args[1:])
	case "stats":
		return a.stats(args[1:])
	case "log":
		return a.log(args[1:])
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

// stateDir is jobgate's folder for its logs. Without a home it is an
// error, never a path relative to the folder jobgate runs in.
func (a *App) stateDir() (string, error) {
	s := a.Getenv("XDG_STATE_HOME")
	if s == "" {
		home := a.Getenv("HOME")
		if home == "" {
			var err error
			if home, err = a.UserHome(); err != nil {
				return "", fmt.Errorf("find the state folder: %w", err)
			}
		}
		s = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(s, "jobgate"), nil
}

// The logs in the state folder.
const (
	logName    = "log"
	runsName   = "runs.jsonl"
	eventsName = "events.jsonl"
)

// appendState adds a line to a log in the state folder. As applog, it is
// best effort: with no state folder the line is lost.
func (a *App) appendState(name string, limit int64, line string) {
	if dir, err := a.stateDir(); err == nil {
		applog.Append(filepath.Join(dir, name), limit, line)
	}
}

// logf writes a line to jobgate's log: what no caller can show.
func (a *App) logf(format string, args ...any) {
	a.appendState(logName, logLimit, time.Now().Format(time.RFC3339)+" "+fmt.Sprintf(format, args...))
}

// emit writes an event to the events log, stamped now.
func (a *App) emit(e gate.Event) {
	e.TS = time.Now()
	if b, err := json.Marshal(e); err == nil {
		a.appendState(eventsName, eventsLimit, string(b))
	}
}

// fail records an error no caller can show: in the log, and as an error
// event of the job id (none for jobgate's own).
func (a *App) fail(id, where string, err error) {
	a.logf("%s: %v", where, err)
	a.emit(gate.Event{Event: gate.EventError, JobID: id, Where: where, Err: err.Error()})
}

func (a *App) flags(name string) *flag.FlagSet {
	return flag.NewFlagSet("jobgate "+name, flag.ContinueOnError)
}

// parse reads a command's flags. When ok is false the command ends with
// code: 0 for --help, 2 for a flag it cannot take.
func (a *App) parse(fs *flag.FlagSet, args []string) (code int, ok bool) {
	var out bytes.Buffer
	fs.SetOutput(&out)
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(a.Stdout, out.String())
		return 0, false
	} else if err != nil {
		fmt.Fprint(a.Stderr, out.String())
		return 2, false
	}
	ok = true
	fs.Visit(func(f *flag.Flag) {
		g, isGetter := f.Value.(flag.Getter)
		if !isGetter {
			return
		}
		if d, isDuration := g.Get().(time.Duration); isDuration && d <= 0 {
			fmt.Fprintf(a.Stderr, "%s: --%s must be more than 0, not %s\n", fs.Name(), f.Name, d)
			code, ok = 2, false
		}
	})
	return code, ok
}

// parseOnly is parse for a command that takes flags and nothing else.
func (a *App) parseOnly(fs *flag.FlagSet, args []string) (code int, ok bool) {
	if code, ok = a.parse(fs, args); ok && fs.NArg() > 0 {
		fmt.Fprintf(a.Stderr, "%s: unexpected argument %q\n", fs.Name(), fs.Arg(0))
		return 2, false
	}
	return code, ok
}

func (a *App) status(args []string) int {
	fs := a.flags("status")
	asJSON := fs.Bool("json", false, "print JSON")
	if code, ok := a.parseOnly(fs, args); !ok {
		return code
	}
	jobs, unread, err := a.dir().Jobs()
	if err != nil {
		fmt.Fprintf(a.Stderr, "jobgate: %v\n", err)
		return 1
	}
	for _, u := range unread {
		fmt.Fprintf(a.Stderr, "jobgate: %v\n", u.Err)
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
	if code, ok := a.parseOnly(fs, args); !ok {
		return code
	}
	runs, err := a.runs()
	if err != nil {
		fmt.Fprintf(a.Stderr, "jobgate: %v\n", err)
		return 1
	}
	events, err := a.events()
	if err != nil {
		fmt.Fprintf(a.Stderr, "jobgate: %v\n", err)
		return 1
	}
	sum := gate.Summarize(runs, events)
	if *asJSON {
		return a.printJSON(sum)
	}
	if err := writeStats(a.Stdout, sum); err != nil {
		return 1
	}
	return 0
}

func roundMS(ms int64) string {
	return (time.Duration(ms) * time.Millisecond).Round(time.Second).String()
}

// writeStats prints the text summary of runs, samples and errors.
func writeStats(out io.Writer, sum gate.Summary) error {
	class := func(name string, c gate.ClassStats, target string) {
		fmt.Fprintf(out, "%s: %d runs, wait p50 %s, p90 %s, worst %s%s\n",
			name, c.Runs, roundMS(c.Wait.P50), roundMS(c.Wait.P90), roundMS(c.Wait.Max), target)
	}
	class("SHORT JOBS (expected "+gate.ShortMax.String()+" or less, or new)", sum.Short,
		", target "+roundMS(sum.TargetMS))
	fmt.Fprintf(out, "RAN LONG: %d short %s and %d new %s ran over %s\n",
		sum.ShortRanLong, gate.Plural(sum.ShortRanLong, "job", "jobs"), sum.NewRanLong, gate.Plural(sum.NewRanLong, "job", "jobs"), gate.ShortMax)
	class("LONG JOBS", sum.Long, "")
	sm := sum.Samples
	fmt.Fprintf(out, "SAMPLES: %d, length p50 %s, worst %s; %d %s capped, throttled %s; %d held a job; %d %s waited; %d recovered\n",
		sm.Count, roundMS(sm.Length.P50), roundMS(sm.Length.Max), sm.Boxes, gate.Plural(sm.Boxes, "box", "boxes"), roundMS(sm.ThrottledMS),
		sm.Held, sm.Gaps, gate.Plural(sm.Gaps, "gap", "gaps"), sm.Recovered)
	errs := "none"
	if len(sum.Errors) > 0 {
		var parts []string
		for _, k := range slices.Sorted(maps.Keys(sum.Errors)) {
			parts = append(parts, fmt.Sprintf("%s %d", k, sum.Errors[k]))
		}
		errs = strings.Join(parts, ", ")
	}
	fmt.Fprintf(out, "ERRORS: %s\n\n", errs)
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "RUNS\tWAIT p50\tp90\tworst\tRUN p50\tp90\tworst\tKEY")
	for _, s := range sum.Keys {
		fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", s.Runs,
			roundMS(s.Wait.P50), roundMS(s.Wait.P90), roundMS(s.Wait.Max), roundMS(s.Run.P50), roundMS(s.Run.P90), roundMS(s.Run.Max), s.Key)
	}
	return w.Flush()
}

// readRotated reads a rotated log in the state folder, the moved-away
// .old part first.
func readRotated[T any](a *App, name string, read func(string) ([]T, error)) ([]T, error) {
	dir, err := a.stateDir()
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, name)
	var all []T
	for _, p := range []string{path + ".old", path} {
		items, err := read(p)
		if err != nil {
			return nil, err
		}
		all = append(all, items...)
	}
	return all, nil
}

// runs reads the runs log, the moved-away part first.
func (a *App) runs() ([]gate.Run, error) {
	return readRotated(a, runsName, gate.ReadRuns)
}

// events reads the events log, the moved-away part first.
func (a *App) events() ([]gate.Event, error) {
	return readRotated(a, eventsName, gate.ReadEvents)
}

func (a *App) log(args []string) int {
	fs := a.flags("log")
	asJSON := fs.Bool("json", false, "print JSON lines")
	since := fs.Duration("since", 0, "only the events of the last D")
	if code, ok := a.parseOnly(fs, args); !ok {
		return code
	}
	events, err := a.events()
	if err != nil {
		fmt.Fprintf(a.Stderr, "jobgate: %v\n", err)
		return 1
	}
	if *since > 0 {
		from := time.Now().Add(-*since)
		events = slices.DeleteFunc(events, func(e gate.Event) bool { return e.TS.Before(from) })
	}
	if *asJSON {
		enc := json.NewEncoder(a.Stdout)
		for _, e := range events {
			if err := enc.Encode(e); err != nil {
				return 1
			}
		}
		return 0
	}
	w := tabwriter.NewWriter(a.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "TIME\tEVENT\tJOB\tDETAIL")
	for _, e := range events {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", e.TS.Local().Format(time.DateTime), e.Event, e.JobID, detail(e))
	}
	if err := w.Flush(); err != nil {
		return 1
	}
	return 0
}

// detail is an event's line in words.
func detail(e gate.Event) string {
	switch e.Event {
	case gate.EventAsk:
		box := "no box"
		if e.Box != "" {
			box = e.Box
		}
		return fmt.Sprintf("%s %s, expected %s, %s (%s): %s", e.Kind, e.Class, roundMS(e.ExpectMS), e.Window, box, e.Key)
	case gate.EventWait:
		return fmt.Sprintf("%s: %s", e.Reason, e.Why)
	case gate.EventStart:
		s := "waited " + roundMS(e.WaitedMS)
		if e.Load != nil {
			s += fmt.Sprintf(", CPU stall %.0f%%, %d MiB free", e.Load.CPUStall, e.Load.MemAvailMB)
		}
		if e.Running != nil {
			s += fmt.Sprintf(", %d running", *e.Running)
		}
		if e.Forced {
			s += ", forced: " + e.Why
		}
		return s
	case gate.EventEnd:
		s := "ran " + roundMS(e.RunMS)
		if e.WaitedMS > 0 {
			s = "waited " + roundMS(e.WaitedMS)
		}
		if e.Exit != nil {
			s = fmt.Sprintf("exit %d, %s", *e.Exit, s)
		}
		if e.CPUMS > 0 {
			s += ", CPU " + roundMS(e.CPUMS)
		}
		if e.Released {
			s += ", released"
		}
		return s
	case gate.EventError:
		return e.Where + ": " + e.Err
	case gate.EventCapOn:
		return fmt.Sprintf("capped %d %s: %s", len(e.Boxes), gate.Plural(len(e.Boxes), "box", "boxes"), strings.Join(e.Boxes, ", "))
	case gate.EventCapOff:
		s := fmt.Sprintf("%s after %s, %d %s throttled %s", e.OffReason, roundMS(e.LengthMS),
			len(e.Boxes), gate.Plural(len(e.Boxes), "box", "boxes"), roundMS(e.ThrottledMS))
		if e.Held {
			s += ", held a job"
		}
		return s
	}
	return ""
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
