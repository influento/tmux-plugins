package cli

import (
	"cmp"
	"context"
	"flag"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/influento/tmux-plugins/internal/lockfile"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
	"github.com/influento/tmux-plugins/tmux-agent/internal/tally"
)

type reportWriter interface {
	WriteJSON(w io.Writer) error
	WriteTable(w io.Writer, top int) error
}

type reportSpec struct {
	cmd      string
	withPath bool
	addFlags func(fs *flag.FlagSet)
	valid    func() bool
	build    func(d tally.Data, since time.Time, path string) (reportWriter, error)
}

// runTokenReport runs `tokens` or one of its report subcommands. A report
// that printed exits with its scan's code.
func (a *app) runTokenReport(spec reportSpec, args []string, now time.Time) int {
	var scanned int
	failed := a.runCode(spec.cmd, func() (err error) {
		scanned, err = a.printTokenReport(spec, args, now)
		return err
	})
	return cmp.Or(failed, scanned)
}

// printTokenReport handles the flags, tally refresh, and JSON/table output
// shared by the reports, and returns the code of the scan, which prints its
// own errors.
func (a *app) printTokenReport(spec reportSpec, args []string, now time.Time) (int, error) {
	fs := flag.NewFlagSet(spec.cmd, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	sinceArg := fs.String("since", "7d", "")
	top := fs.Int("top", 20, "")
	asJSON := fs.Bool("json", false, "")
	var pathArg string
	if spec.withPath {
		fs.StringVar(&pathArg, "path", "", "")
	}
	if spec.addFlags != nil {
		spec.addFlags(fs)
	}
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 || *top < 0 || (spec.valid != nil && !spec.valid()) {
		return 0, errUsage
	}
	since, err := tally.Since(*sinceArg, now, time.Local)
	if err != nil {
		return 0, exitWith(exitUsage, "%v", err)
	}
	if pathArg != "" {
		if pathArg, err = filepath.Abs(expandHome(pathArg, a.getenv("HOME"))); err != nil {
			return 0, exitWith(exitUsage, "%v", err)
		}
	}
	code := a.scanTokens(true, a.printErr) // a failed read leaves the tallies as they were
	d, err := a.tokenData()
	if err != nil {
		return 0, err
	}
	r, err := spec.build(d, since, pathArg)
	if err != nil {
		return 0, err
	}
	if *asJSON {
		err = r.WriteJSON(a.stdout)
	} else {
		err = r.WriteTable(a.stdout, *top)
	}
	return code, err
}

// tokenReport brings the token tallies up to date and, unless it runs as
// `tokens scan`, prints what agents spent since a time, by a grouping.
// `tokens mark` only notes or lists marks.
func (a *app) tokenReport(args []string, now time.Time) int {
	if len(args) > 0 && args[0] == "mark" {
		return a.runCode("tokens mark", func() error { return a.mark(args[1:], now) })
	}
	if len(args) == 1 && args[0] == "scan" {
		_ = syscall.Setpriority(syscall.PRIO_PROCESS, 0, 10) // best effort
		return a.scanTokens(false, a.printErr)
	}
	if len(args) > 0 && args[0] == "moves" {
		return a.moveReport(args[1:], now)
	}
	if len(args) > 0 && (args[0] == "spenders" || args[0] == "idle") {
		return a.spendReport(args[0], args[1:], now)
	}
	o := tally.Options{Loc: time.Local}
	return a.runTokenReport(reportSpec{
		cmd:      "tokens",
		withPath: true,
		addFlags: func(fs *flag.FlagSet) {
			fs.StringVar(&o.By, "by", "day", "")
			fs.StringVar(&o.Sort, "sort", "total", "")
			fs.BoolVar(&o.Flat, "flat", false, "")
			fs.StringVar(&o.Model, "model", "", "")
			fs.StringVar(&o.Effort, "effort", "", "")
		},
		valid: func() bool {
			return slices.Contains(tally.Bys, o.By) && tally.Sorts[o.Sort] != nil
		},
		build: func(d tally.Data, since time.Time, path string) (reportWriter, error) {
			o.Since, o.Path = since, path
			return tally.Group(d.Entries, o)
		},
	}, args, now)
}

// tokenData reads what the store knows of what the agents spent.
func (a *app) tokenData() (tally.Data, error) {
	var names []string
	for _, ag := range a.reg.Agents() {
		names = append(names, ag.Name())
	}
	return tally.Load(a.env.Store, names, tally.Attribution{Owner: a.runOwner, Home: a.getenv("HOME")})
}

// spendReport prints `tokens spenders` or `tokens idle`: what sessions cost
// at list price, and the returns to a cold cache.
func (a *app) spendReport(name string, args []string, now time.Time) int {
	o := tally.Options{Loc: time.Local}
	spec := reportSpec{
		cmd:      "tokens " + name,
		withPath: name != "idle",
		build: func(d tally.Data, since time.Time, path string) (reportWriter, error) {
			o.Since, o.Path = since, path
			if name == "idle" {
				return tally.IdleReturns(d, o, a.price), nil
			}
			return tally.Spenders(d, o, a.price), nil
		},
	}
	if name == "idle" {
		spec.addFlags = func(fs *flag.FlagSet) { fs.StringVar(&o.By, "by", "day", "") }
		spec.valid = func() bool { return slices.Contains(tally.IdleBys, o.By) }
	}
	return a.runTokenReport(spec, args, now)
}

// moveReport prints `tokens moves`: each move and skip of auto-handoff,
// and what it cost against no move.
func (a *app) moveReport(args []string, now time.Time) int {
	return a.runTokenReport(reportSpec{
		cmd: "tokens moves",
		build: func(td tally.Data, since time.Time, _ string) (reportWriter, error) {
			d := tally.MoveData{Calls: map[string][]tally.MoveCall{}, Turns: map[string]tally.MoveTurn{}, Names: map[string]string{}}
			for _, ag := range a.reg.Agents() {
				one, err := a.env.MoveData(ag)
				if err != nil {
					return nil, err
				}
				d.Log = append(d.Log, one.Log...)
				maps.Copy(d.Calls, one.Calls)
				maps.Copy(d.Turns, one.Turns)
				maps.Copy(d.Names, one.Names)
			}
			slices.SortStableFunc(d.Log, func(x, y store.Handoff) int { return x.At.Compare(y.At) })
			titles := map[string]string{}
			for _, c := range td.Calls {
				titles[c.Session.Session] = c.Session.Title
			}
			d.Title = func(session string) string { return titles[session] }
			return tally.Moves(d, since, a.price), nil
		},
	}, args, now)
}

// price tells the list price of an agent's model, for the agents that tell.
func (a *app) price(name, model string) (tally.Price, bool) {
	if p, ok := a.reg.Get(name).(agent.Pricer); ok {
		return p.Price(model)
	}
	return tally.Price{}, false
}

// runOwner names the session whose folder holds a run's, for the agents
// that tell.
func (a *app) runOwner(name, cwd string) string {
	if ro, ok := a.reg.Get(name).(agent.RunOwner); ok {
		return ro.RunOwner(cwd)
	}
	return ""
}

// scanTokens brings every agent's token tallies up to date. One pass runs
// at a time: a first one reads every transcript, and each tmux-init starts
// one. With wait, a pass waits for the one that runs, then reads what is
// left; without, it leaves the work to that one. fail takes each error:
// printErr for a caller with a terminal to print on, logErr for one that
// draws on it.
func (a *app) scanTokens(wait bool, fail func(error)) int {
	ctx, cancel := context.WithTimeout(context.Background(), scanTimeout)
	defer cancel()
	lock := filepath.Join(store.RuntimeDir(a.getenv), "tokens.lock")
	var unlock func()
	var err error
	if wait {
		unlock, err = lockfile.Lock(ctx, lock)
	} else {
		var ok bool
		if unlock, ok, err = lockfile.TryLock(lock); err == nil && !ok {
			a.logf("tokens scan: another pass runs")
			return 0
		}
	}
	if err != nil {
		fail(fmt.Errorf("tokens scan: %w", err))
		return 1
	}
	defer unlock()
	code := 0
	if err := agent.PruneNotes(a.env.NotesDir); err != nil {
		a.logf("prune notes: %v", err)
	}
	if err := a.env.Store.RemoveStaleTemps(); err != nil {
		a.logf("remove stale temp files: %v", err)
	}
	for _, ag := range a.reg.Agents() {
		if wait { // tmux-init starts a subagents scan beside this one
			if _, err := a.env.ScanAllSubagents(ctx, ag, a.getenv); err != nil {
				fail(fmt.Errorf("tokens: subagents of %s: %w", ag.Name(), err))
				code = 1
			}
		}
		n, err := a.env.ScanUsage(ctx, ag, a.getenv)
		if err != nil {
			fail(fmt.Errorf("tokens scan %s: %w", ag.Name(), err))
			code = 1
		}
		a.logf("tokens scan %s: %d read", ag.Name(), n)
	}
	return code
}
