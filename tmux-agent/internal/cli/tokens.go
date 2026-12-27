package cli

import (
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

// tokenReport brings the token tallies up to date and, unless it runs as
// `tokens scan`, prints what agents spent since a time, by a grouping.
// `tokens mark` only notes or lists marks.
func (a *app) tokenReport(args []string, now time.Time) int {
	fs := flag.NewFlagSet("tokens", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	sinceArg := fs.String("since", "7d", "")
	by := fs.String("by", "day", "")
	top := fs.Int("top", 20, "")
	sortBy := fs.String("sort", "total", "")
	flat := fs.Bool("flat", false, "")
	path := fs.String("path", "", "")
	model := fs.String("model", "", "")
	effort := fs.String("effort", "", "")
	asJSON := fs.Bool("json", false, "")
	if len(args) > 0 && args[0] == "mark" {
		return a.runCode("tokens mark", func() error { return a.mark(args[1:], now) })
	}
	if len(args) == 1 && args[0] == "scan" {
		_ = syscall.Setpriority(syscall.PRIO_PROCESS, 0, 10) // best effort
		return a.scanTokens(false)
	}
	if len(args) > 0 && args[0] == "moves" {
		return a.moveReport(args[1:], now)
	}
	if len(args) > 0 && (args[0] == "spenders" || args[0] == "idle") {
		return a.spendReport(args[0], args[1:], now)
	}
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 || *top < 0 || !slices.Contains(tally.Bys, *by) || tally.Sorts[*sortBy] == nil {
		fmt.Fprint(a.stderr, usage)
		return exitUsage
	}
	since, err := tally.Since(*sinceArg, now, time.Local)
	if err != nil {
		fmt.Fprintf(a.stderr, "tmux-agent tokens: %v\n", err)
		return exitUsage
	}
	code := a.scanTokens(true) // a failed read leaves the tallies as they were
	d, err := a.tokenData()
	if err == nil {
		var r tally.Report
		o := tally.Options{Since: since, By: *by, Sort: *sortBy, Loc: time.Local, Flat: *flat, Path: *path, Model: *model, Effort: *effort}
		if o.Path != "" {
			if o.Path, err = filepath.Abs(expandHome(o.Path, a.getenv("HOME"))); err != nil {
				fmt.Fprintf(a.stderr, "tmux-agent tokens: %v\n", err)
				return exitUsage
			}
		}
		if r, err = tally.Group(d.Entries, o); err == nil {
			if *asJSON {
				err = r.WriteJSON(a.stdout)
			} else {
				err = r.WriteTable(a.stdout, *top)
			}
		}
	}
	if err != nil {
		fmt.Fprintf(a.stderr, "tmux-agent tokens: %v\n", err)
		return 1
	}
	return code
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
	fs := flag.NewFlagSet("tokens "+name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	since := fs.String("since", "7d", "")
	top := fs.Int("top", 20, "")
	asJSON := fs.Bool("json", false, "")
	o := tally.Options{Loc: time.Local}
	if name == "idle" {
		fs.StringVar(&o.By, "by", "day", "")
	} else {
		fs.StringVar(&o.Path, "path", "", "")
	}
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 || *top < 0 || name == "idle" && !slices.Contains(tally.IdleBys, o.By) {
		fmt.Fprint(a.stderr, usage)
		return exitUsage
	}
	fail := func(code int, err error) int {
		fmt.Fprintf(a.stderr, "tmux-agent tokens %s: %v\n", name, err)
		return code
	}
	var err error
	if o.Since, err = tally.Since(*since, now, time.Local); err != nil {
		return fail(exitUsage, err)
	}
	if o.Path != "" {
		if o.Path, err = filepath.Abs(expandHome(o.Path, a.getenv("HOME"))); err != nil {
			return fail(exitUsage, err)
		}
	}
	code := a.scanTokens(true) // a failed read leaves the tallies as they were
	d, err := a.tokenData()
	if err != nil {
		return fail(1, err)
	}
	var r interface {
		WriteJSON(w io.Writer) error
		WriteTable(w io.Writer, top int) error
	}
	if name == "idle" {
		r = tally.IdleReturns(d, o, a.price)
	} else {
		r = tally.Spenders(d, o, a.price)
	}
	if *asJSON {
		err = r.WriteJSON(a.stdout)
	} else {
		err = r.WriteTable(a.stdout, *top)
	}
	if err != nil {
		return fail(1, err)
	}
	return code
}

// moveReport prints `tokens moves`: each move and skip of auto-handoff,
// and what it cost against no move.
func (a *app) moveReport(args []string, now time.Time) int {
	fs := flag.NewFlagSet("tokens moves", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	sinceArg := fs.String("since", "7d", "")
	top := fs.Int("top", 20, "")
	asJSON := fs.Bool("json", false, "")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 || *top < 0 {
		fmt.Fprint(a.stderr, usage)
		return exitUsage
	}
	fail := func(code int, err error) int {
		fmt.Fprintf(a.stderr, "tmux-agent tokens moves: %v\n", err)
		return code
	}
	since, err := tally.Since(*sinceArg, now, time.Local)
	if err != nil {
		return fail(exitUsage, err)
	}
	a.env.Log, a.env.Debug = a.logf, a.debugf
	d := tally.MoveData{Calls: map[string][]tally.MoveCall{}, Turns: map[string]tally.MoveTurn{}, Names: map[string]string{}}
	for _, ag := range a.reg.Agents() {
		one, err := a.env.MoveData(ag)
		if err != nil {
			return fail(1, err)
		}
		d.Log = append(d.Log, one.Log...)
		maps.Copy(d.Calls, one.Calls)
		maps.Copy(d.Turns, one.Turns)
		maps.Copy(d.Names, one.Names)
	}
	slices.SortStableFunc(d.Log, func(x, y store.Handoff) int { return x.At.Compare(y.At) })
	code := a.scanTokens(true) // the titles; a failed read leaves them as they were
	td, err := a.tokenData()
	if err != nil {
		return fail(1, err)
	}
	titles := map[string]string{}
	for _, c := range td.Calls {
		titles[c.Session.Session] = c.Session.Title
	}
	d.Title = func(session string) string { return titles[session] }
	r := tally.Moves(d, since, a.price)
	if *asJSON {
		err = r.WriteJSON(a.stdout)
	} else {
		err = r.WriteTable(a.stdout, *top)
	}
	if err != nil {
		return fail(1, err)
	}
	return code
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
// left; without, it leaves the work to that one.
func (a *app) scanTokens(wait bool) int {
	a.env.Log, a.env.Debug = a.logf, a.debugf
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
		fmt.Fprintf(a.stderr, "tmux-agent tokens scan: %v\n", err)
		return 1
	}
	defer unlock()
	code := 0
	if err := agent.PruneNotes(a.env.NotesDir); err != nil {
		a.logf("prune notes: %v", err)
	}
	for _, ag := range a.reg.Agents() {
		if wait { // tmux-init starts a subagents scan beside this one
			if _, err := a.env.ScanAllSubagents(ctx, ag, a.getenv); err != nil {
				fmt.Fprintf(a.stderr, "tmux-agent tokens: subagents of %s: %v\n", ag.Name(), err)
				code = 1
			}
		}
		n, err := a.env.ScanUsage(ctx, ag, a.getenv)
		if err != nil {
			fmt.Fprintf(a.stderr, "tmux-agent tokens scan %s: %v\n", ag.Name(), err)
			code = 1
		}
		a.logf("tokens scan %s: %d read", ag.Name(), n)
	}
	return code
}
