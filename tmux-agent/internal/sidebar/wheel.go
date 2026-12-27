package sidebar

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
)

// Wheel takes the client past the windows that the ticks of WheelBinding
// counted, to the one they end on, panel and all. It starts at a burst's
// second tick, and wait returns at its end (the channel WheelEnd): the
// client then waits for no process to start. toward, when not nil, gets the
// panel's pane and the window just before the client goes there, and
// returns what to call once it is there.
func (s *Sidebar) Wheel(ctx context.Context, clientName string, wait func(context.Context) error, toward func(pane, window string) (there func())) error {
	for {
		err := wait(ctx)
		if err == nil {
			err = s.wheelTo(ctx, clientName, toward)
		}
		if err != nil { // the next tick starts afresh
			_, end := s.Tmux.Run(context.WithoutCancel(ctx), "set-environment", "-gu", envWheeling)
			return errors.Join(err, end)
		}
		// Ticks since then are this run's too.
		more, err := s.Tmux.Output(ctx, "if-shell", "-F", "#{==:#{"+envWheel+"},0}", "set-environment -gu "+envWheeling, ";",
			"display-message", "-p", "#{"+envWheeling+"}")
		if err != nil || more == "" {
			return err
		}
	}
}

// wheelTo takes the ticks counted and moves the client by them.
func (s *Sidebar) wheelTo(ctx context.Context, clientName string, toward func(pane, window string) (there func())) error {
	unlock, err := s.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	out, err := s.Tmux.Output(ctx, "display-message", "-p", "#{"+envWheel+"}", ";", "set-environment", "-gh", envWheel, "0")
	if err != nil {
		return err
	}
	n, _ := strconv.Atoi(out)
	cs, err := s.clients(ctx)
	if err != nil {
		return err
	}
	c, ok := cs[clientName]
	if !ok {
		return fmt.Errorf("sidebar: no client %q", clientName)
	}
	ids, _, at, err := s.windowsBeside(ctx, c)
	if err != nil || len(ids) == 0 || n%len(ids) == 0 {
		return err
	}
	to := ids[((at+n)%len(ids)+len(ids))%len(ids)]
	ps, err := s.panels(ctx)
	if err != nil {
		return err
	}
	if at := slices.IndexFunc(ps, func(p panel) bool { return p.client == clientName }); at >= 0 && toward != nil {
		defer toward(ps[at].pane, to)()
	}
	_, err = s.goFrom(ctx, clientName, to, false, ps, cs, fmt.Sprintf("wheel %+d", n), nil)
	return err
}

// What WheelBinding keeps in tmux's global environment, hidden from the
// programs tmux starts: a change of an option draws every client's screen
// again, and these change with each tick.
const (
	envWheel    = "SIDEBAR_WHEEL"    // the ticks counted, down less up
	envWheeling = "SIDEBAR_WHEELING" // set in a burst: 1, or 2 once Wheel was started
	envTick     = "SIDEBAR_TICK"     // counts every tick: it tells which was the last
)

// WheelEnd is the wait-for channel that the end of a burst signals.
const WheelEnd = "sidebar-wheel"

// wheelQuiet is how long after a tick the burst is over, in seconds: fast
// ticks come about 20 ms apart, and a shorter wait shows windows on the way.
const wheelQuiet = "0.025"

// WheelBinding is what a tick of the wheel over the status line does, by
// (1 or -1) windows on: plain, tmux's own command, with no panel open. With
// one, the first tick runs plain too. Those that come within wheelQuiet of
// the one before are only counted, by tmux itself, and once they stop, the
// client goes to the window they end on (Wheel, which the shell command
// wheel runs): a fast turn drew every window on its way, and the panel then
// ran after them.
func WheelBinding(by int, plain, wheel string) string {
	const set, unset = "set-environment -gh ", "set-environment -gu "
	add := func(name string, n int) string {
		return "set-environment -ghF " + name + ` "#{e|+:#{?#{` + name + `},#{` + name + `},0},` + strconv.Itoa(n) + `}"`
	}
	return `if-shell -F "#{` + OptOpen + `}" { ` +
		`if-shell -F "#{` + envWheeling + `}" { ` + add(envWheel, by) + ` ; ` +
		`if-shell -F "#{==:#{` + envWheeling + `},1}" { ` + set + envWheeling + ` 2 ; ` +
		// A run that died took no ticks since: the next one starts afresh.
		`run-shell -b "` + wheel + ` || tmux ` + unset + envWheeling + `" } } ` +
		`{ ` + set + envWheeling + ` 1 ; ` + set + envWheel + ` 0 ; ` + plain + ` } ; ` +
		add(envTick, 1) + ` ; ` +
		// tmux expands the string at once, and what has ## when it runs.
		`run-shell -b -d ` + wheelQuiet + ` -C "if-shell -F '##{==:##{` + envTick + `},#{` + envTick + `}}' { ` +
		`if-shell -F '##{==:##{` + envWheeling + `},2}' { wait-for -S ` + WheelEnd + ` } { ` + unset + envWheeling + ` } }" } { ` + plain + ` }`
}
