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
	s := &dashState{in: in, agents: agents, pi: pi, ai: ai}
	s.rebuild(time.Now())
	if *asJSON {
		if err := s.data.WriteJSON(a.stdout); err != nil {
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
	s.view = a.dashView(agents)
	a.dashLoop(s, t)
	return code
}

// dashState holds the interactive dashboard's selection, scroll, rendered
// layout and underlying data.
type dashState struct {
	in     tally.DashInput
	agents []string
	pi, ai int
	view   dashboard.View
	data   tally.Dashboard
	lines  []string
	hits   []dashboard.Hit
	scroll int
}

// rebuild recomputes the dashboard data for the current period, agent and time.
func (s *dashState) rebuild(now time.Time) {
	s.in.Now = now
	s.in.Period = dashPeriods[s.pi].d
	s.in.Agent = s.agents[s.ai]
	s.data = tally.BuildDashboard(s.in)
}

func (s *dashState) clampScroll() {
	s.scroll = max(0, min(s.scroll, len(s.lines)-s.view.Height))
}

// draw renders the dashboard for t's size and writes the visible slice.
func (s *dashState) draw(t *term) {
	s.view.Width, s.view.Height = t.size()
	s.lines, s.hits = dashboard.Render(s.data, s.view)
	s.clampScroll()
	t.draw(s.lines[s.scroll:min(len(s.lines), s.scroll+s.view.Height)])
}

// press takes the key k, and reports whether it ends the dashboard.
func (s *dashState) press(k string) bool {
	if b, x, y, isMouse := mouse(k); isMouse {
		switch b {
		case mouseWheelUp:
			s.scroll -= wheelLines
		case mouseWheelDown:
			s.scroll += wheelLines
		case mouseLeft:
			s.click(x, y)
		}
		return false
	}
	switch k {
	case "q", "\x1b", "\x03":
		return true
	case "a":
		s.ai = (s.ai + 1) % len(s.agents)
	case "j", "\x1b[B":
		s.scroll++
	case "k", "\x1b[A":
		s.scroll--
	case " ", "\x1b[6~":
		s.scroll += s.view.Height - 1
	case "\x1b[5~":
		s.scroll -= s.view.Height - 1
	default:
		for i, p := range dashPeriods {
			if k == string(p.key) {
				s.pi = i
			}
		}
	}
	return false
}

func (s *dashState) click(x, y int) {
	pick := ""
	for _, h := range s.hits {
		if h.Line == s.scroll+y && h.From <= x && x < h.To {
			pick = h.Pick
		}
	}
	if name, ok := strings.CutPrefix(pick, "period "); ok {
		if i := slices.IndexFunc(dashPeriods, func(p dashPeriod) bool { return p.name == name }); i >= 0 {
			s.pi = i
		}
	} else if name, ok := strings.CutPrefix(pick, "agent "); ok {
		if i := slices.Index(s.agents, name); i >= 0 {
			s.ai = i
		}
	}
}

// drainKeys takes the key that woke the loop and any keys waiting behind it
// before the next draw: a turn of the wheel is some 20 of them, and a draw
// for each lagged behind. A change of the period or the agent draws first:
// a click after it is on what that draws.
func (s *dashState) drainKeys(k string, ok bool, keys <-chan string) bool {
	was := [2]int{s.pi, s.ai}
	for {
		if !ok || s.press(k) {
			return true
		}
		s.clampScroll()
		if [2]int{s.pi, s.ai} != was {
			s.rebuild(time.Now())
			return false
		}
		select {
		case k, ok = <-keys:
		default:
			return false
		}
	}
}

type dashRead struct {
	in  tally.DashInput
	err error
}

func (a *app) dashView(agents []string) dashboard.View {
	view := dashboard.View{
		Palette: theme.Read(context.Background(), a.tmux),
		Marks:   map[string][2]string{},
		Agents:  agents,
		Loc:     time.Local,
	}
	for _, p := range dashPeriods {
		view.Periods = append(view.Periods, p.name)
	}
	for _, ag := range a.reg.Agents() {
		if m, ok := ag.(agent.Marker); ok {
			glyph, colour := m.Mark()
			view.Marks[ag.Name()] = [2]string{glyph, colour}
		}
	}
	return view
}

// dashLoop runs the interactive dashboard until the user quits or the
// terminal closes.
func (a *app) dashLoop(s *dashState, t *term) {
	// The dashboard shows the tallies as they are at once, and again once
	// the read of what the transcripts gained (seconds: every subagent's
	// files) ends; the keys never wait for a read.
	fresh := make(chan dashRead, 1)
	reading := false
	tick := time.NewTicker(dashRedraw)
	defer tick.Stop()
	first := true
	for {
		s.draw(t)
		if first {
			first = false
			reading = true
			go a.dashRereadAsync(fresh) // after the draw, whose processors it would take
		}
		select {
		case <-t.stop:
			return
		case <-t.resized:
		case <-tick.C:
			if !reading {
				reading = true
				go a.dashRereadAsync(fresh)
			}
		case r := <-fresh:
			reading = false
			if r.err != nil {
				a.logf("dashboard: %v", r.err)
				break
			}
			s.in = r.in
			s.rebuild(time.Now())
		case k, ok := <-t.keys:
			if s.drainKeys(k, ok, t.keys) {
				return
			}
		}
	}
}

func (a *app) dashRereadAsync(fresh chan<- dashRead) {
	in, err := a.dashReread()
	fresh <- dashRead{in: in, err: err}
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
