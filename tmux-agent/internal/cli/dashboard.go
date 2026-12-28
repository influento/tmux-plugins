package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
	"unsafe"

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
		code = a.scanTokens(true) // a failed read leaves the tallies as they were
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
	keys := make(chan string, keysHeld)
	go t.keys(keys)
	resized := make(chan os.Signal, 1)
	signal.Notify(resized, syscall.SIGWINCH)
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGINT)
	defer signal.Stop(resized)
	defer signal.Stop(stop)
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
			a.scanTokens(true) // a failed read leaves the tallies as they were
			in, err := a.dashInput()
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
		case <-stop:
			return code
		case <-resized:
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
		case k, ok := <-keys:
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
				case k, ok = <-keys:
				default:
					more = false
				}
			}
		}
	}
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

// term is the terminal the dashboard draws on, in raw mode on the
// alternate screen until close.
type term struct {
	in, out *os.File
	saved   syscall.Termios
}

func openTerm(stdin io.Reader, stdout io.Writer) (*term, error) {
	f, ok := stdout.(*os.File)
	if !ok {
		return nil, fmt.Errorf("stdout is no terminal")
	}
	in, ok := stdin.(*os.File)
	if !ok {
		return nil, fmt.Errorf("stdin is no terminal")
	}
	t := &term{in: in, out: f}
	if err := ioctl(in.Fd(), syscall.TCGETS, unsafe.Pointer(&t.saved)); err != nil {
		return nil, fmt.Errorf("stdin is no terminal: %w", err)
	}
	raw := t.saved
	raw.Lflag &^= syscall.ICANON | syscall.ECHO | syscall.ISIG
	raw.Iflag &^= syscall.IXON | syscall.ICRNL
	raw.Cc[syscall.VMIN], raw.Cc[syscall.VTIME] = 1, 0
	if err := ioctl(in.Fd(), syscall.TCSETS, unsafe.Pointer(&raw)); err != nil {
		return nil, err
	}
	fmt.Fprint(f, "\x1b[?1049h\x1b[?25l"+mouseOn)
	return t, nil
}

func (t *term) close() {
	fmt.Fprint(t.out, mouseOff+"\x1b[?25h\x1b[?1049l")
	_ = ioctl(t.in.Fd(), syscall.TCSETS, unsafe.Pointer(&t.saved)) // best effort: the terminal goes on
}

func ioctl(fd uintptr, req uint, arg unsafe.Pointer) error {
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, uintptr(req), uintptr(arg)); errno != 0 {
		return errno
	}
	return nil
}

// size is the terminal's columns and rows.
func (t *term) size() (cols, rows int) {
	var ws struct{ Row, Col, X, Y uint16 }
	if ioctl(t.out.Fd(), syscall.TIOCGWINSZ, unsafe.Pointer(&ws)) != nil || ws.Col == 0 {
		return 80, 24
	}
	return int(ws.Col), int(ws.Row)
}

// draw writes the lines from the screen's top, in one write.
func (t *term) draw(lines []string) {
	_, _ = io.WriteString(t.out, "\x1b[H"+strings.Join(lines, "\r\n")+"\x1b[J") // a terminal that is gone ends the keys
}

// keys sends each key the terminal reads (an escape sequence is one) until
// it fails.
func (t *term) keys(out chan<- string) {
	defer close(out)
	buf := make([]byte, 64)
	rest := ""
	for {
		n, err := t.in.Read(buf)
		if err != nil {
			return
		}
		var keys []string
		keys, rest = splitKeys(rest+string(buf[:n]), n == len(buf))
		for _, k := range keys {
			out <- k
		}
	}
}

// keysHeld is how many keys can wait for a draw: more than a turn of the
// wheel gives.
const keysHeld = 64

// The terminal's mouse: the presses and the wheel, as SGR sequences
// (ESC [ < BUTTON ; COLUMN ; ROW M, a release ending in m).
const (
	mouseOn        = "\x1b[?1000h\x1b[?1006h"
	mouseOff       = "\x1b[?1006l\x1b[?1000l"
	mouseLeft      = 0
	mouseWheelUp   = 64
	mouseWheelDown = 65
	wheelLines     = 3
)

// mouse reads a press from the key k: its button, and its column and row
// from 0.
func mouse(k string) (button, x, y int, ok bool) {
	rest, isPress := strings.CutPrefix(k, "\x1b[<")
	if !isPress || !strings.HasSuffix(rest, "M") {
		return 0, 0, 0, false
	}
	f := strings.Split(strings.TrimSuffix(rest, "M"), ";")
	if len(f) != 3 {
		return 0, 0, 0, false
	}
	var n [3]int
	for i, v := range f {
		var err error
		if n[i], err = strconv.Atoi(v); err != nil {
			return 0, 0, 0, false
		}
	}
	return n[0], n[1] - 1, n[2] - 1, true
}

// splitKeys splits what reads gave into keys, and the start of an escape
// sequence or of a character the next read ends: a held key, a turn of the
// wheel or keys typed meanwhile come in one read, and a read can end in a
// sequence. An escape sequence (ESC [ up to its final byte) is one key, and
// so is a character of several bytes; a lone ESC is one too, unless it ends
// a read that filled the buffer (full).
func splitKeys(in string, full bool) (keys []string, rest string) {
	for in != "" {
		var n int
		switch {
		case strings.HasPrefix(in, csi):
			if n = csiLen(in); n == 0 {
				return keys, in
			}
		case in == "\x1b" && full, !utf8.FullRuneInString(in):
			return keys, in
		default:
			_, n = utf8.DecodeRuneInString(in)
		}
		keys = append(keys, in[:n])
		in = in[n:]
	}
	return keys, ""
}

const csi = "\x1b["

// csiLen is the length of the CSI sequence in starts with, 0 when its end
// is still to come. After ESC [ come parameter and intermediate bytes
// (space to ?), then one final byte (@ to ~), whichever key it is: a
// sequence that waits for a final byte the code knows holds every later
// key back. Any other byte (a control character, the next ESC) is no part
// of a sequence, which ends before it.
func csiLen(in string) int {
	for i := len(csi); i < len(in); i++ {
		switch c := in[i]; {
		case c >= '@' && c <= '~':
			return i + 1
		case c < ' ' || c > '~':
			return i
		}
	}
	return 0
}
