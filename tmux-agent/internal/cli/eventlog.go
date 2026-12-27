package cli

import (
	"cmp"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
	"github.com/influento/tmux-plugins/tmux-agent/internal/events"
	"github.com/influento/tmux-plugins/tmux-agent/internal/tally"
)

// shortSession is how much of a session's id a line of log shows: enough
// to tell sessions apart, and to give --session.
const shortSession = 8

// logCommand prints the event log's lines, oldest first, from .old and the
// current file: aligned, or as written with --json. With --follow it then
// prints each line as it is written, until a signal.
func (a *app) logCommand(args []string, now time.Time) int {
	fs := flag.NewFlagSet("log", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	window := fs.String("window", "", "")
	session := fs.String("session", "", "")
	sinceArg := fs.String("since", "all", "")
	tail := fs.Int("tail", 0, "")
	asJSON := fs.Bool("json", false, "")
	follow := fs.Bool("follow", false, "")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 || *tail < 0 {
		fmt.Fprint(a.stderr, usage)
		return exitUsage
	}
	tailSet := false
	fs.Visit(func(f *flag.Flag) { tailSet = tailSet || f.Name == "tail" })
	since, err := tally.Since(*sinceArg, now, time.Local)
	if err != nil {
		fmt.Fprintf(a.stderr, "tmux-agent log: %v\n", err)
		return exitUsage
	}
	shown := func(l events.Line) bool {
		return (*window == "" || l.Window == *window) &&
			(*session == "" || strings.HasPrefix(l.Session, *session)) &&
			!l.At.Before(since)
	}

	var (
		lines   []events.Line
		changes <-chan string
		fl      *events.Follower
		ctx     = context.Background()
	)
	if *follow {
		var stop func()
		ctx, stop = signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
		defer stop()
		// The watch comes first: a line written before the first read is in
		// it, and one after wakes the loop.
		if err := os.MkdirAll(a.events.Dir, 0o700); err != nil {
			fmt.Fprintf(a.stderr, "tmux-agent log: %v\n", err)
			return 1
		}
		var stopWatch func()
		changes, stopWatch, err = agent.WatchFolder(a.events.Dir, func(name string) bool {
			return name == events.File || name == events.File+".old"
		})
		if err != nil {
			fmt.Fprintf(a.stderr, "tmux-agent log: %v\n", err)
			return 1
		}
		defer stopWatch()
		fl, lines, err = a.events.Follow()
		if err == nil {
			defer fl.Close()
		}
	} else {
		lines, err = a.events.Read()
	}
	if err != nil {
		fmt.Fprintf(a.stderr, "tmux-agent log: %v\n", err)
		return 1
	}
	var filler events.Filler
	pick := func(lines []events.Line) []events.Line {
		var out []events.Line
		for _, l := range lines {
			filler.Fill(&l)
			if shown(l) {
				out = append(out, l)
			}
		}
		return out
	}
	out := pick(lines)
	if tailSet && len(out) > *tail {
		out = out[len(out)-*tail:]
	}
	if err := a.printLog(out, *asJSON); err != nil {
		fmt.Fprintf(a.stderr, "tmux-agent log: %v\n", err)
		return 1
	}
	if !*follow {
		return 0
	}
	for {
		select {
		case <-ctx.Done():
			return 0
		case <-changes:
		}
		lines, err := fl.Next()
		if err == nil {
			err = a.printLog(pick(lines), *asJSON)
		}
		if err != nil {
			fmt.Fprintf(a.stderr, "tmux-agent log: %v\n", err)
			return 1
		}
	}
}

// printLog prints lines as written (asJSON), or aligned.
func (a *app) printLog(lines []events.Line, asJSON bool) error {
	if asJSON {
		for _, l := range lines {
			if _, err := fmt.Fprintln(a.stdout, l.Raw); err != nil {
				return err
			}
		}
		return nil
	}
	tw := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
	for _, l := range lines {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", l.At.Local().Format("2006-01-02 15:04:05"),
			cmp.Or(l.Window, l.Pane), l.Agent, l.Session[:min(len(l.Session), shortSession)], l.Kind, l.By, eventDetail(l.Event))
	}
	return tw.Flush()
}

// eventDetail is what an event says besides its time, where and who.
func eventDetail(e events.Event) string {
	var parts []string
	if e.Source != "" {
		parts = append(parts, e.Source)
	}
	if e.From != "" || e.To != "" {
		parts = append(parts, cmp.Or(e.From, "?")+" → "+cmp.Or(e.To, "?"))
	}
	for _, p := range []string{e.Step, e.Task, e.Reason, e.Transcript} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, " · ")
}
