package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
	"github.com/influento/tmux-plugins/tmux-agent/internal/dashboard"
	"github.com/influento/tmux-plugins/tmux-agent/internal/tally"
	"github.com/influento/tmux-plugins/tmux-agent/internal/theme"
)

// dashPeriod is a period the dashboard shows, and its key.
type dashPeriod struct {
	name string
	key  byte
	d    time.Duration
}

// dashPeriods are the dashboard's periods, in the order of their keys.
var dashPeriods = []dashPeriod{{"24h", '1', 24 * time.Hour}, {"7d", '7', 7 * 24 * time.Hour}, {"30d", '3', 30 * 24 * time.Hour}}

// dashRedraw is how often the dashboard reads the agents' files again.
const dashRedraw = time.Minute

// wheelLines is how many lines one turn of the mouse wheel scrolls.
const wheelLines = 3

// dashboard shows where the agents' spend goes, and when each plan runs
// out: on the terminal until q, or once as JSON.
func (a *app) dashboard(args []string, stdin io.Reader) int {
	fs := flag.NewFlagSet("dashboard", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	period := fs.String("period", "7d", "")
	only := fs.String("agent", "all", "")
	asJSON := fs.Bool("json", false, "")
	agents := []string{""}
	for _, ag := range a.reg.Agents() {
		agents = append(agents, ag.Name())
	}
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 {
		fmt.Fprint(a.stderr, usage)
		return exitUsage
	}
	pi := slices.IndexFunc(dashPeriods, func(p dashPeriod) bool { return p.name == *period })
	ai := slices.Index(agents, strings.TrimPrefix(*only, "all"))
	if pi < 0 || ai < 0 {
		fmt.Fprint(a.stderr, usage)
		return exitUsage
	}
	code := 0
	if *asJSON {
		code = a.scanTokens(true, a.printErr) // a failed read leaves the tallies as they were
	}
	in, err := a.dashInput()
	if err != nil {
		fmt.Fprintf(a.stderr, "tmux-agent dashboard: %v\n", err)
		return 1
	}
	build := func() tally.Dashboard {
		in.Now, in.Period, in.Agent = time.Now(), dashPeriods[pi].d, agents[ai]
		return tally.BuildDashboard(in)
	}
	if *asJSON {
		d := build()
		if err := d.WriteJSON(a.stdout); err != nil {
			fmt.Fprintf(a.stderr, "tmux-agent dashboard: %v\n", err)
			return 1
		}
		return code
	}
	t, err := openTerm(stdin, a.stdout)
	if err != nil {
		fmt.Fprintf(a.stderr, "tmux-agent dashboard: %v\n", err)
		return 1
	}
	defer t.close()
	view := dashboard.View{Palette: theme.Read(context.Background(), a.tmux), Marks: map[string][2]string{}, Agents: agents, Loc: time.Local}
	for _, p := range dashPeriods {
		view.Periods = append(view.Periods, p.name)
	}
	for _, ag := range a.reg.Agents() {
		if m, ok := ag.(agent.Marker); ok {
			glyph, colour := m.Mark()
			view.Marks[ag.Name()] = [2]string{glyph, colour}
		}
	}
	// The dashboard shows the tallies as they are at once, and again once
	// the read of what the transcripts gained (seconds: every subagent's
	// files) ends; the keys never wait for a read.
	type read struct {
		in  tally.DashInput
		err error
	}
	fresh, reading := make(chan read, 1), false
	reread := func() {
		reading = true
		go func() {
			in, err := a.dashReread()
			fresh <- read{in, err}
		}()
	}
	tick := time.NewTicker(dashRedraw)
	defer tick.Stop()
	d, scroll, first := build(), 0, true
	var hits []dashboard.Hit
	// press takes the key k, and reports whether it ends the dashboard.
	press := func(k string) bool {
		if b, x, y, isMouse := mouse(k); isMouse {
			switch b {
			case mouseWheelUp:
				scroll -= wheelLines
			case mouseWheelDown:
				scroll += wheelLines
			case mouseLeft:
				pick := ""
				for _, h := range hits {
					if h.Line == scroll+y && h.From <= x && x < h.To {
						pick = h.Pick
					}
				}
				if name, ok := strings.CutPrefix(pick, "period "); ok {
					pi = slices.IndexFunc(dashPeriods, func(p dashPeriod) bool { return p.name == name })
				} else if name, ok := strings.CutPrefix(pick, "agent "); ok {
					ai = slices.Index(agents, name)
				}
			}
		} else {
			switch {
			case k == "q" || k == "\x1b" || k == "\x03":
				return true
			case k == "a":
				ai = (ai + 1) % len(agents)
			case k == "j" || k == "\x1b[B":
				scroll++
			case k == "k" || k == "\x1b[A":
				scroll--
			case k == " " || k == "\x1b[6~":
				scroll += view.Height - 1
			case k == "\x1b[5~":
				scroll -= view.Height - 1
			default:
				for i, p := range dashPeriods {
					if k == string(p.key) {
						pi = i
					}
				}
			}
		}
		return false
	}
	for {
		view.Width, view.Height = t.size()
		var lines []string
		lines, hits = dashboard.Render(d, view)
		scroll = max(0, min(scroll, len(lines)-view.Height))
		t.draw(lines[scroll:min(len(lines), scroll+view.Height)])
		if first {
			first = false
			reread() // after the draw, whose processors it would take
		}
		select {
		case <-t.stop:
			return code
		case <-t.resized:
		case <-tick.C:
			if !reading {
				reread()
			}
		case r := <-fresh:
			reading = false
			if r.err != nil {
				a.logf("dashboard: %v", r.err)
				break
			}
			in = r.in
			d = build()
		case k, ok := <-t.keys:
			// The keys that wait are taken before the next draw: a turn of
			// the wheel is some 20 of them, and a draw for each lagged
			// behind. A change of the period or the agent draws first: a
			// click after it is on what that draws.
			was := [2]int{pi, ai}
			for more := true; more; {
				if !ok || press(k) {
					return code
				}
				scroll = max(0, min(scroll, len(lines)-view.Height))
				if [2]int{pi, ai} != was {
					d = build()
					break
				}
				select {
				case k, ok = <-t.keys:
				default:
					more = false
				}
			}
		}
	}
}

// dashReread reads what the transcripts gained, then what the dashboard is
// made of. It runs behind the drawn dashboard, whose terminal is raw and on
// the alternate screen: its errors go to the log.
func (a *app) dashReread() (tally.DashInput, error) {
	a.scanTokens(true, a.logErr) // a failed read leaves the tallies as they were
	return a.dashInput()
}

// dashInput reads what the dashboard is made of, but the time and the
// choices.
func (a *app) dashInput() (tally.DashInput, error) {
	d, err := a.tokenData()
	if err != nil {
		return tally.DashInput{}, err
	}
	readings, err := a.env.Store.Readings()
	if err != nil {
		return tally.DashInput{}, err
	}
	handoffs, err := a.env.Store.Handoffs()
	if err != nil {
		return tally.DashInput{}, err
	}
	in := tally.DashInput{
		Data: d, Readings: readings, Handoffs: handoffs, Prices: a.price, Loc: time.Local, Home: a.getenv("HOME"),
		Group: a.limitGroup, PlanName: a.planName, Advice: map[string]string{},
	}
	for _, ag := range a.reg.Agents() {
		if c, ok := ag.(agent.ContextAdviser); ok {
			in.Advice[ag.Name()] = c.ContextAdvice()
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	out, err := a.tmux.Output(ctx, "list-panes", "-a", "-F", "#{@agent}\t#{window_name}\t#{@agent_model}")
	if err != nil {
		a.logf("dashboard: live agents: %v", err) // outside tmux: none
		return in, nil
	}
	for row := range strings.SplitSeq(out, "\n") {
		f := strings.Split(row, "\t")
		if len(f) == 3 && f[0] != "" {
			in.Live = append(in.Live, tally.Live{Agent: f[0], Window: f[1], Model: f[2]})
		}
	}
	return in, nil
}

// limitGroup names the set of limits an agent's model uses.
func (a *app) limitGroup(name, model string) string {
	if lr, ok := a.reg.Get(name).(agent.LimitReader); ok {
		return lr.LimitGroup(model)
	}
	return ""
}

// planName names a set of limits: the agent's name, or its group's.
func (a *app) planName(name, group string) string {
	if lr, ok := a.reg.Get(name).(agent.LimitReader); ok {
		return lr.LimitName(group)
	}
	if name == "" {
		return ""
	}
	return strings.ToUpper(name[:1]) + name[1:]
}
