package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/influento/tmux-plugins/internal/lockfile"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/events"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
	"github.com/influento/tmux-plugins/tmux-agent/internal/ui"
)

// scheduleTries is how often a schedule's prompt may fail to arrive before
// it counts as failed.
const scheduleTries = 3

// openWait is how long a look waits for the agent it opens: after a login
// the machine is busy.
const openWait = time.Minute

// lookTimeout bounds one look: a few windows, one after the other.
const lookTimeout = 10 * time.Minute

// notifyTimeout bounds the notification of a failed schedule.
const notifyTimeout = 10 * time.Second

// The states of a schedule, as list shows them.
const (
	scheduleWaits  = "waiting" // its time is ahead
	scheduleDue    = "due"     // the next look gives it, or tries again
	scheduleHeld   = "held"    // in its agent's pane, until the agent idles at an empty box
	scheduleFailed = "failed"
)

type scheduleJSON struct {
	store.Schedule
	State string `json:"state"`
	// Now is the window its agent runs in now; "" for a closed one.
	Now string `json:"window_now,omitempty"`
	at  string // that window's switch-client target
}

type schedulesJSON struct {
	Version   int            `json:"version"`
	Schedules []scheduleJSON `json:"schedules"`
}

// scheduleCommand implements `tmux-agent schedule ...`.
func (a *app) scheduleCommand(args []string, stdin io.Reader, now time.Time) error {
	if len(args) == 0 {
		return errUsage
	}
	a.env.Log, a.env.Debug = a.logf, a.debugf
	cmd, rest := args[0], args[1:]
	if cmd == "look" { // the clock's
		ctx, cancel := context.WithTimeout(context.Background(), lookTimeout)
		defer cancel()
		return a.scheduleLook(ctx, now)
	}
	if cmd == "_notify" && len(rest) == 2 {
		ctx, cancel := context.WithTimeout(context.Background(), notifyTimeout)
		defer cancel()
		_, err := ui.Notify(ctx, rest[0], rest[1])
		return err
	}
	if cmd == "run" {
		ctx, cancel := context.WithTimeout(context.Background(), lookTimeout)
		defer cancel()
		return a.scheduleRun(ctx, rest, now)
	}
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	switch cmd {
	case "add":
		return a.scheduleAdd(ctx, rest, stdin, now)
	case "list":
		return a.scheduleList(ctx, rest, now)
	case "rm":
		return a.scheduleRemove(ctx, rest)
	}
	return errUsage
}

func (a *app) scheduleAdd(ctx context.Context, args []string, stdin io.Reader, now time.Time) error {
	fs := flag.NewFlagSet("schedule add", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	at := fs.String("at", "", "")
	to := fs.String("to", "", "")
	every := fs.String("every", "", "")
	var n newAgent
	fs.StringVar(&n.agent, "start", "", "")
	fs.StringVar(&n.name, "name", "", "")
	fs.StringVar(&n.cwd, "cwd", "", "")
	fs.StringVar(&n.repo, "repo", "", "")
	asJSON := fs.Bool("json", false, "")
	if err := fs.Parse(args); err != nil || fs.NArg() > 1 || *at == "" || !n.valid(*to) {
		return errUsage
	}
	due, err := parseAt(*at, now)
	if err != nil {
		return exitWith(exitUsage, "%v", err)
	}
	if *every != "" {
		if !agent.ValidEvery(*every) {
			return exitWith(exitUsage, "--every: 30m, 2h, 1d, 2w or weekdays, not %q", *every)
		}
		due = agent.NextRun(*every, due, due.Add(-time.Second)) // due, but no weekend with weekdays
	}
	text := fs.Arg(0)
	if fs.NArg() == 0 {
		b, err := io.ReadAll(stdin)
		if err != nil {
			return err
		}
		text = string(b)
	}
	text = strings.TrimRight(text, "\n")
	if strings.TrimSpace(text) == "" {
		return exitWith(exitUsage, "no text to schedule")
	}
	own := a.getenv("TMUX_PANE")
	var sc store.Schedule
	if n.agent != "" {
		sc, err = a.scheduleNew(ctx, n, own)
	} else {
		sc, err = a.scheduleTo(ctx, cmp.Or(*to, own))
	}
	if err != nil {
		return err
	}
	if sc.By, err = a.scheduledBy(ctx, own); err != nil {
		return err
	}
	sc.ID, sc.Due, sc.Text, sc.Created = agent.NewScheduleID(), due.Unix(), text, now.Unix()
	if *every != "" {
		sc.Every, sc.First = *every, sc.Due
	}
	if err := a.env.Store.SaveSchedule(sc); err != nil {
		return err
	}
	if err := a.syncClock(ctx); err != nil {
		// With no clock it would never run: better none than one kept.
		_, _, rerr := a.env.RemoveSchedule(ctx, sc.ID)
		return errors.Join(err, rerr)
	}
	a.scheduleEvent(ctx, events.ScheduleAdded, sc, due.Format(agent.ScheduleTime))
	if *asJSON {
		return json.NewEncoder(a.stdout).Encode(schedulesJSON{contractVersion, []scheduleJSON{{Schedule: sc, State: scheduleWaits}}})
	}
	when := due.Format(agent.ScheduleTime)
	if sc.Every != "" {
		when += ", " + agent.Repeats(sc) + ","
	}
	_, err = fmt.Fprintf(a.stdout, "%s: %s to %s\n", sc.ID, when, a.scheduleTarget(sc))
	return err
}

// newAgent is the agent that a schedule starts: start's flags.
type newAgent struct{ agent, name, cwd, repo string }

// valid reports whether the flags go together, beside --to.
func (n newAgent) valid(to string) bool {
	if n.agent == "" {
		return n == newAgent{}
	}
	return to == "" && (n.repo == "" || n.cwd == "" && validRepoName(n.repo))
}

// scheduleNew is a schedule that starts the agent n, whose folder must be
// there now. Without one it is the folder of the agent in the caller's
// pane own, else the caller's.
func (a *app) scheduleNew(ctx context.Context, n newAgent, own string) (sc store.Schedule, err error) {
	if _, ok := a.reg.Lookup(n.agent); !ok {
		return sc, exitWith(exitUsage, "no agent %s is known", n.agent)
	}
	sc = store.Schedule{Agent: n.agent, Window: n.name}
	switch {
	case n.repo != "":
		sc.Dir, err = a.repoDir(ctx, n.repo)
	case n.cwd != "":
		sc.Dir, err = a.startDir(n.cwd)
	default:
		sc.Dir, err = a.env.AgentDir(ctx, own)
	}
	if err != nil {
		return sc, exitWith(exitNoRepo, "%v", err)
	}
	if own != "" {
		sc.TmuxSession, err = a.tmux.Display(ctx, own, "#{session_name}")
	}
	return sc, err
}

// scheduleTo is a schedule for the conversation of the agent in target.
func (a *app) scheduleTo(ctx context.Context, target string) (store.Schedule, error) {
	if target == "" {
		return store.Schedule{}, exitWith(exitNoAgent, "no target (pass --to or --start)")
	}
	p, err := a.agentTarget(ctx, target)
	if err != nil {
		return store.Schedule{}, err
	}
	if p.Session == "" {
		return store.Schedule{}, exitWith(exitNoAgent, "the agent in %s has no session before its first prompt", target)
	}
	if _, ok := agent.ReviveCommand(a.reg.Get(p.Agent), p.Session); !ok || p.OneShot {
		return store.Schedule{}, exitWith(exitNoAgent, "the session of the agent in %s cannot go on once it is closed", target)
	}
	return store.Schedule{Agent: p.Agent, Session: p.Session, Window: p.WindowName, TmuxSession: p.TmuxSession}, nil
}

// scheduleWindow names the window that sc's agent has or gets.
func scheduleWindow(sc store.Schedule) string { return cmp.Or(sc.Window, "new "+sc.Agent) }

// scheduleTarget says which agent sc goes to.
func (a *app) scheduleTarget(sc store.Schedule) string {
	if sc.Session != "" {
		return sc.Window
	}
	dir := sc.Dir
	if rest, ok := strings.CutPrefix(dir, a.getenv("HOME")); ok && (rest == "" || rest[0] == '/') {
		dir = "~" + rest
	}
	what := "new " + sc.Agent + " in " + dir
	if sc.Window == "" {
		return what
	}
	return sc.Window + " (" + what + ")"
}

// scheduledBy is the window of the agent that runs this command from pane
// own; "" for the user.
func (a *app) scheduledBy(ctx context.Context, own string) (string, error) {
	pid := 0
	if own != "" {
		out, err := a.tmux.Display(ctx, own, "#{pane_pid}")
		if err != nil {
			return "", err
		}
		pid, _ = strconv.Atoi(out) // 0 for a pane that is gone
	}
	if !a.env.ByAgent(pid) {
		return "", nil
	}
	return a.callerName(ctx), nil
}

// scheduleEvent writes a line about sc to the event log, and has the
// panels show it.
func (a *app) scheduleEvent(ctx context.Context, kind string, sc store.Schedule, more string) {
	a.emit(events.Event{Kind: kind, Agent: sc.Agent, Session: sc.Session, From: cmp.Or(sc.By, "the user"), To: scheduleWindow(sc), Reason: strings.TrimSpace(sc.ID + " " + more)})
	if a.core.Changed != nil {
		ctx, cancel := context.WithTimeout(ctx, readTimeout)
		defer cancel()
		a.core.Changed(ctx)
	}
}

// relativeAt is --at's +N with its unit: minutes, hours or days.
var relativeAt = regexp.MustCompile(`^\+(\d{1,5})([mhd])$`)

// parseAt reads --at in local time: the next HH:MM, tomorrow's, a day's, or
// a time from now on.
func parseAt(s string, now time.Time) (time.Time, error) {
	if m := relativeAt.FindStringSubmatch(s); m != nil {
		n, err := strconv.Atoi(m[1])
		if err != nil {
			return time.Time{}, err
		}
		switch m[2] {
		case "m":
			return now.Add(time.Duration(n) * time.Minute), nil
		case "h":
			return now.Add(time.Duration(n) * time.Hour), nil
		}
		return now.AddDate(0, 0, n), nil
	}
	day, clock, tomorrow := now, s, false
	if rest, ok := strings.CutPrefix(s, "tomorrow "); ok {
		day, clock, tomorrow = now.AddDate(0, 0, 1), rest, true
	}
	if t, err := time.Parse("15:04", clock); err == nil {
		on := func(d time.Time) time.Time {
			return time.Date(d.Year(), d.Month(), d.Day(), t.Hour(), t.Minute(), 0, 0, now.Location())
		}
		at := on(day)
		if !tomorrow && !at.After(now) {
			at = on(now.AddDate(0, 0, 1))
		}
		return at, nil
	}
	at, err := time.ParseInLocation(agent.ScheduleTime, s, now.Location())
	if err != nil {
		return time.Time{}, fmt.Errorf("--at: HH:MM, tomorrow HH:MM, YYYY-MM-DD HH:MM, +30m, +24h or +3d, not %q", s)
	}
	if !at.After(now) {
		return time.Time{}, fmt.Errorf("--at: %s is past", s)
	}
	return at, nil
}

// schedules are the schedules as they stand now, the one due first first.
// A record it cannot read goes to the log.
func (a *app) schedules(ctx context.Context, now time.Time) ([]scheduleJSON, error) {
	scs, err := a.env.Store.Schedules()
	if err != nil {
		a.logf("schedules: %v", err)
		if len(scs) == 0 {
			return nil, err
		}
	}
	if len(scs) == 0 {
		return nil, nil
	}
	panes, err := a.env.RunningPanes(ctx)
	if err != nil {
		a.debugf("schedules: %v", err) // no server: every agent is closed
	}
	out := make([]scheduleJSON, 0, len(scs))
	for _, sc := range scs {
		row := scheduleJSON{Schedule: sc, State: scheduleWaits}
		if i := slices.IndexFunc(panes, func(p agent.AgentPane) bool { return p.IsFor(sc) }); i >= 0 {
			row.Now, row.at = panes[i].WindowName, panes[i].Window
		}
		switch {
		case sc.Failed != "":
			row.State = scheduleFailed
		case sc.Due <= now.Unix():
			row.State = scheduleDue
			if waits, _, err := a.env.ScheduleHeld(ctx, sc); err != nil {
				a.debugf("schedule %s: %v", sc.ID, err)
			} else if waits {
				row.State = scheduleHeld
			}
		}
		out = append(out, row)
	}
	return out, nil
}

func (a *app) scheduleList(ctx context.Context, args []string, now time.Time) error {
	fs := flag.NewFlagSet("schedule list", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	asJSON := fs.Bool("json", false, "")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 {
		return errUsage
	}
	rows, err := a.schedules(ctx, now)
	if err != nil {
		return err
	}
	if *asJSON {
		if rows == nil {
			rows = []scheduleJSON{} // [] in JSON, not null
		}
		return json.NewEncoder(a.stdout).Encode(schedulesJSON{contractVersion, rows})
	}
	if len(rows) == 0 {
		return nil
	}
	tw := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tAT\tLEFT\tREPEATS\tTO\tSTATE\tSET BY\tPROMPT")
	for _, r := range rows {
		to := r.Now
		if to == "" {
			to = a.scheduleTarget(r.Schedule)
			if r.Session != "" {
				to += " (closed)"
			}
		}
		state := r.State
		if r.Failed != "" {
			state += ": " + r.Failed
		}
		line, more, _ := strings.Cut(r.Text, "\n")
		if more != "" {
			line += " …"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", r.ID, time.Unix(r.Due, 0).Format(agent.ScheduleTime),
			cmp.Or(attention.TimeLeft(r.Due-now.Unix()), "-"), cmp.Or(agent.Repeats(r.Schedule), "-"), to, state, cmp.Or(r.By, "the user"), line)
	}
	return tw.Flush()
}

func (a *app) scheduleRemove(ctx context.Context, args []string) error {
	if len(args) != 1 {
		return errUsage
	}
	if !store.ValidName(args[0]) {
		return exitWith(exitNoAgent, "no schedule %s", args[0])
	}
	sc, ok, err := a.env.RemoveSchedule(ctx, args[0])
	if err != nil {
		return err
	}
	if !ok {
		return exitWith(exitNoAgent, "no schedule %s", args[0])
	}
	a.scheduleEvent(ctx, events.ScheduleGone, sc, "")
	return a.syncClock(ctx)
}

// lookLock is the lock of the one look that runs.
func (a *app) lookLock() string { return filepath.Join(store.RuntimeDir(a.getenv), "look.lock") }

// scheduleRun gives one schedule now, also one whose time is ahead or that
// failed.
func (a *app) scheduleRun(ctx context.Context, args []string, now time.Time) error {
	if len(args) != 1 {
		return errUsage
	}
	if !store.ValidName(args[0]) {
		return exitWith(exitNoAgent, "no schedule %s", args[0])
	}
	unlock, err := lockfile.Lock(ctx, a.lookLock())
	if err != nil {
		return err
	}
	defer unlock()
	sc, ok, err := a.env.UpdateSchedule(ctx, args[0], func(sc *store.Schedule) {
		sc.Due, sc.Tries, sc.Failed = min(sc.Due, now.Unix()), 0, ""
	})
	if err != nil {
		return err
	}
	if !ok {
		return exitWith(exitNoAgent, "no schedule %s", args[0])
	}
	if err := a.syncClock(ctx); err != nil { // when it is held, or fails once
		return err
	}
	gerr := a.giveSchedule(ctx, sc, true)
	sc, ok, err = a.env.Store.LoadSchedule(sc.ID)
	switch {
	case err != nil:
		return errors.Join(gerr, err)
	case scheduleGiven(sc, ok):
		return a.syncClock(ctx)
	case sc.Failed != "":
		return errors.New(sc.Failed)
	case gerr != nil:
		return fmt.Errorf("%w; it stays, and the next look tries again", gerr)
	}
	when := "is held; it goes in once the agent idles and its input box is empty"
	if sc.Given == 0 {
		when = "waits for the next look: its agent is about to end"
	}
	fmt.Fprintf(a.stderr, "tmux-agent schedule: %s %s\n", sc.ID, when)
	return nil
}

// scheduleGiven reports whether a schedule read after its prompt was typed
// tells that the agent took it: it is gone, or at its next time.
func scheduleGiven(sc store.Schedule, ok bool) bool {
	return !ok || sc.Every != "" && sc.Due > time.Now().Unix()
}

// scheduleLook gives each due schedule to its agent. One look runs at a
// time: one that finds another leaves the work to it, and to the clock's
// next.
func (a *app) scheduleLook(ctx context.Context, now time.Time) error {
	unlock, ok, err := lockfile.TryLock(a.lookLock())
	if err != nil || !ok {
		return err
	}
	defer unlock()
	scs, err := a.env.Store.Schedules()
	errs := []error{err}
	for _, sc := range scs {
		if sc.Failed != "" || sc.Due > now.Unix() {
			continue
		}
		if err := a.giveSchedule(ctx, sc, false); err != nil {
			errs = append(errs, fmt.Errorf("schedule %s: %w", sc.ID, err))
		}
	}
	scs, err = a.env.Store.Schedules()
	if err == nil && !slices.ContainsFunc(scs, func(sc store.Schedule) bool { return sc.Failed == "" }) {
		errs = append(errs, a.syncClock(ctx))
	}
	return errors.Join(errs...)
}

// giveSchedule gives the prompt of a due schedule to the pane of its
// agent, and opens that first when there is none; with force also on a
// server that just started. It notes the pane and the time in
// the record before it touches the pane: a look that dies after that
// leaves a prompt that got no receipt, which the next look gives again. The
// caller holds the look's lock.
func (a *app) giveSchedule(ctx context.Context, sc store.Schedule, force bool) error {
	p, running, err := a.env.RunningFor(ctx, sc)
	if err != nil {
		return err
	}
	if sc.Given != 0 {
		waits, typed, err := a.env.ScheduleHeld(ctx, sc)
		if err != nil || waits {
			return err
		}
		if typed.IsZero() {
			typed = time.UnixMilli(sc.Given)
		}
		if time.Since(typed) < receiptWait {
			return nil // its receipt may still come
		}
		if running && p.Pane == sc.Pane {
			// The claim of a look that died, or of a watcher, keeps the pane
			// working on a prompt its agent never got.
			if _, err := a.env.ReleasePrompt(ctx, p.Pane, typed, promptLabel("⚠ prompt not submitted")); err != nil {
				return err
			}
		}
		var ok bool
		if sc, ok, err = a.scheduleMissed(ctx, sc, "its agent did not take the prompt"); err != nil || !ok {
			return err
		}
	}
	if !running && sc.Before != "" {
		if sc, err = a.scheduleBack(ctx, sc); err != nil {
			return err
		}
		if p, running, err = a.env.RunningFor(ctx, sc); err != nil {
			return err
		}
	}
	if !running {
		if !force {
			if left, err := a.env.ScheduleGrace(ctx); err != nil || left > 0 {
				return err
			}
		}
		if p, err = a.openFor(ctx, sc); err != nil {
			why := fmt.Sprintf("its session could not be resumed: %v", err)
			if sc.Session == "" {
				why = fmt.Sprintf("its agent could not be started: %v", err)
			}
			if errors.Is(err, errCannotResume) || errors.Is(err, errNoFolder) {
				return a.failSchedule(ctx, sc, why)
			}
			_, _, merr := a.scheduleMissed(ctx, sc, why)
			return errors.Join(err, merr)
		}
	}
	claimed := time.Now()
	sc, ok, err := a.env.UpdateSchedule(ctx, sc.ID, func(sc *store.Schedule) { sc.Pane, sc.Given = p.Pane, claimed.UnixMilli() })
	if err != nil || !ok {
		return err
	}
	pr := agent.SchedulePrompt(sc)
	claim, _, err := a.env.ClaimForPrompt(ctx, p.Pane, pr)
	if err != nil {
		// Nothing was typed: no try of its agent's. One whose window closes
		// at its turn's end is resumed by the look after that.
		_, _, uerr := a.env.UpdateSchedule(ctx, sc.ID, func(sc *store.Schedule) { sc.Pane, sc.Given = "", 0 })
		if errors.Is(err, agent.ErrNoAgentRuns) || errors.Is(err, agent.ErrClosing) {
			err = nil
		}
		return errors.Join(err, uerr)
	}
	what := events.SendTyped
	if claim == agent.PromptHeld {
		what = events.SendHeld
	}
	a.emit(events.Event{Kind: what, Pane: p.Pane, Window: p.WindowName, Agent: p.Agent, Session: p.Session, From: pr.From, To: p.WindowName})
	if claim == agent.PromptHeld {
		return nil
	}
	if err := a.typePrompt(ctx, a.reg.Get(p.Agent), p.Pane, pr.Text, ""); err != nil {
		return err
	}
	if _, _, err := a.receipt(ctx, p, pr.Text, claimed, ""); err != nil {
		if now, ok, lerr := a.env.Store.LoadSchedule(sc.ID); lerr == nil && scheduleGiven(now, ok) {
			return nil // it went in with a draft before it
		}
		return err
	}
	return nil
}

// scheduleBack takes sc, whose agent is closed, back to the session from
// before an empty chat: a /clear with no prompt after it left nothing that
// can be resumed.
func (a *app) scheduleBack(ctx context.Context, sc store.Schedule) (store.Schedule, error) {
	_, ok, err := a.env.PastSession(ctx, a.reg.Get(sc.Agent), sc.Session, a.events)
	if err != nil || ok {
		return sc, err
	}
	back, ok, err := a.env.UpdateSchedule(ctx, sc.ID, func(sc *store.Schedule) { sc.Session, sc.Before = sc.Before, "" })
	if err != nil || !ok {
		return sc, err
	}
	return back, nil
}

// scheduleMissed counts a try that did not arrive, and fails the schedule
// at the last one, or moves one that repeats to its next time; ok is false when no try is left, or it is gone.
func (a *app) scheduleMissed(ctx context.Context, sc store.Schedule, why string) (store.Schedule, bool, error) {
	sc, ok, err := a.env.UpdateSchedule(ctx, sc.ID, func(sc *store.Schedule) {
		sc.Pane, sc.Given = "", 0
		sc.Tries++
	})
	if err != nil || !ok {
		return sc, false, err
	}
	if sc.Tries >= scheduleTries {
		if sc.Every == "" {
			return sc, false, a.failSchedule(ctx, sc, why)
		}
		sc, ok, err = a.env.UpdateSchedule(ctx, sc.ID, func(sc *store.Schedule) { agent.NextTime(sc, time.Now()) })
		if err == nil && ok {
			a.tellFailed(ctx, sc, why+"; it runs next at "+time.Unix(sc.Due, 0).Format(agent.ScheduleTime))
		}
		return sc, false, err
	}
	return sc, true, nil
}

// failSchedule marks a schedule no look tries again, and tells the user.
func (a *app) failSchedule(ctx context.Context, sc store.Schedule, why string) error {
	sc, ok, err := a.env.UpdateSchedule(ctx, sc.ID, func(sc *store.Schedule) {
		sc.Pane, sc.Given, sc.Failed = "", 0, why
	})
	if err != nil || !ok {
		return err
	}
	a.tellFailed(ctx, sc, why)
	return nil
}

// tellFailed tells the user that sc did not run.
func (a *app) tellFailed(ctx context.Context, sc store.Schedule, why string) {
	a.scheduleEvent(ctx, events.ScheduleFail, sc, why)
	a.spawn("schedule", "_notify", fmt.Sprintf("schedule for %s did not run", scheduleWindow(sc)), why+"\n"+sc.Text)
}

// tellClosed tells the user that an agent ended that has schedules: they
// stay, and reopen it.
func (a *app) tellClosed(scs []store.Schedule) {
	what := "a schedule"
	if len(scs) > 1 {
		what = fmt.Sprintf("%d schedules", len(scs))
	}
	var body strings.Builder
	for _, sc := range scs {
		when := "now"
		if left := attention.TimeLeft(sc.Due - time.Now().Unix()); left != "" {
			when = "in " + left
		}
		if sc.Every != "" {
			when += ", " + agent.Repeats(sc)
		}
		line, _, _ := strings.Cut(sc.Text, "\n")
		fmt.Fprintf(&body, "%s (%s): %s\n", time.Unix(sc.Due, 0).Format(scheduleDay), when, line)
	}
	body.WriteString("Its conversation reopens then. ctrl-x on its row in the panel removes it.")
	a.spawn("schedule", "_notify", scs[0].Window+" closed with "+what, body.String())
}

// What no later try can open: a session, or a new agent's folder.
var (
	errCannotResume = errors.New("its transcript or its folder is gone")
	errNoFolder     = errors.New("its folder is gone")
)

// openFor opens a window with the agent that sc goes to, and returns its
// pane once the agent is ready: a new agent, or one that resumes the
// session, as the resume popup does.
func (a *app) openFor(ctx context.Context, sc store.Schedule) (agent.AgentPane, error) {
	in, err := a.sessionFor(ctx, sc.TmuxSession)
	if err != nil {
		return agent.AgentPane{}, err
	}
	o := startOpts{agent: sc.Agent, name: sc.Window, cwd: sc.Dir, schedule: sc.ID}
	if sc.Session != "" {
		if o, err = a.resumeOpts(ctx, sc); err != nil {
			return agent.AgentPane{}, err
		}
	} else if _, err := a.startDir(sc.Dir); err != nil {
		return agent.AgentPane{}, errNoFolder
	}
	o.session, o.noOwner, o.numbered = in, true, true
	o.name = strings.ReplaceAll(o.name, "#", "##") // a format
	startCtx, cancel := context.WithTimeout(ctx, openWait)
	defer cancel()
	if _, err := a.startAgent(startCtx, o, openWait); err != nil {
		return agent.AgentPane{}, err
	}
	p, ok, err := a.env.RunningFor(ctx, sc)
	if err == nil && !ok {
		err = errors.New("the agent started another session")
	}
	return p, err
}

// resumeOpts starts the agent that resumes the session of sc, in the
// session's folder and under its window's old name.
func (a *app) resumeOpts(ctx context.Context, sc store.Schedule) (startOpts, error) {
	ag := a.reg.Get(sc.Agent)
	past, ok, err := a.env.PastSession(ctx, ag, sc.Session, a.events)
	if err != nil {
		return startOpts{}, err
	}
	r, can := ag.(agent.Resumer)
	if !ok || !can {
		return startOpts{}, errCannotResume
	}
	o := startOpts{agent: sc.Agent, args: r.ResumeArgs(sc.Session), cwd: past.Dir}
	if past.OwnName {
		o.name = past.Window
	}
	return o, nil
}

// sessionFor is the tmux session an agent's window opens in: name
// while it is there, else the first one the lists show.
func (a *app) sessionFor(ctx context.Context, name string) (string, error) {
	out, err := a.tmux.Output(ctx, "list-sessions", "-F", "#{session_name}")
	if err != nil {
		return "", err
	}
	names := strings.Split(out, "\n")
	if slices.Contains(names, name) {
		return name, nil
	}
	skip, err := a.core.Skipper(ctx)
	if err != nil {
		return "", err
	}
	for _, n := range names {
		if !skip(n) {
			return n, nil
		}
	}
	return "", errors.New("no tmux session to open a window in")
}

// How the panel writes a schedule's time: one that repeats has no date, as
// the time left tells it and the row has no room.
const (
	scheduleDay     = "Mon 2 Jan 15:04"
	scheduleWeekday = "Mon 15:04"
)

// panelSchedules are the schedules for the panel.
func (a *app) panelSchedules(ctx context.Context, now int64) []attention.PanelSchedule {
	rows, err := a.schedules(ctx, time.Unix(now, 0))
	if err != nil {
		return nil // logged
	}
	var out []attention.PanelSchedule
	for _, r := range rows {
		s := attention.PanelSchedule{
			ID: r.ID, Window: cmp.Or(r.Now, scheduleWindow(r.Schedule)), WindowID: r.at, Dir: r.Dir, Agent: r.Agent,
			Due: r.Due, At: time.Unix(r.Due, 0).Format(scheduleDay), Repeats: agent.Repeats(r.Schedule), By: cmp.Or(r.By, "you"), Text: r.Text, Failed: r.Failed,
		}
		if r.Every != "" {
			s.At = time.Unix(r.Due, 0).Format(scheduleWeekday)
		}
		switch r.State {
		case scheduleDue, scheduleHeld:
			s.State = r.State
		}
		out = append(out, s)
	}
	return out
}
