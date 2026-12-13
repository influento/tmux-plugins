package cli

import (
	"cmp"
	"flag"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/events"
	"github.com/influento/tmux-plugins/tmux-agent/internal/tally"
)

// shortSession is how much of a session's id a line of log shows: enough
// to tell sessions apart, and to give --session.
const shortSession = 8

// logCommand prints the event log's lines, oldest first, from .old and the
// current file: aligned, or as written with --json.
func (a *app) logCommand(args []string, now time.Time) int {
	fs := flag.NewFlagSet("log", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	window := fs.String("window", "", "")
	session := fs.String("session", "", "")
	sinceArg := fs.String("since", "all", "")
	tail := fs.Int("tail", 0, "")
	asJSON := fs.Bool("json", false, "")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 || *tail < 0 {
		fmt.Fprint(a.stderr, usage)
		return 2
	}
	since, err := tally.Since(*sinceArg, now, time.Local)
	if err != nil {
		fmt.Fprintf(a.stderr, "tmux-agent log: %v\n", err)
		return 2
	}
	lines, err := a.events.Read()
	if err != nil {
		fmt.Fprintf(a.stderr, "tmux-agent log: %v\n", err)
		return 1
	}
	events.Fill(lines)
	var out []events.Line
	for _, l := range lines {
		if (*window != "" && l.Window != *window) ||
			(*session != "" && !strings.HasPrefix(l.Session, *session)) ||
			l.At.Before(since) {
			continue
		}
		out = append(out, l)
	}
	if *tail > 0 && len(out) > *tail {
		out = out[len(out)-*tail:]
	}
	if *asJSON {
		for _, l := range out {
			fmt.Fprintln(a.stdout, l.Raw)
		}
		return 0
	}
	tw := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
	for _, l := range out {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", l.At.Local().Format("2006-01-02 15:04:05"),
			cmp.Or(l.Window, l.Pane), l.Agent, l.Session[:min(len(l.Session), shortSession)], l.Kind, l.By, eventDetail(l.Event))
	}
	if err := tw.Flush(); err != nil {
		fmt.Fprintf(a.stderr, "tmux-agent log: %v\n", err)
		return 1
	}
	return 0
}

// eventDetail is what an event says besides its time, where and who.
func eventDetail(e events.Event) string {
	var parts []string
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
