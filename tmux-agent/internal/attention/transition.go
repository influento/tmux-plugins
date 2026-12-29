package attention

import (
	"slices"
	"strconv"
	"strings"
	"time"
)

// paneRead is a pane's flag as read reads it, with what a change of it
// needs besides.
type paneRead struct {
	st      State
	reason  string
	lk      look
	wait    string // its waiter
	closing bool   // OptClosing
	// The needs-you flag that waits for the turn's end (OptAfterTurn), and
	// its owner.
	afterTurn, afterTurnOwner string
	panels                    bool // Changed has someone to tell (ChangedGuard)
	col                       Colours
	info                      string // what EventFormat gave
}

// The fields of read's line of a pane, by their place in it.
// readInfo stays last: Core.EventFormat can hold sep.
const (
	readState = iota
	readReason
	readFailed
	readWait
	readGoesOn
	readClosing
	readAfterTurn
	readAfterTurnOwner
	readChangedGuard
	readTheme
	readInfo
	readFields // how many there are
)

// KeepUnreadArgs is the tmux command that keeps pane's done or needs-you
// flag in OptUnread; it keeps none for a pane with another flag or none.
func KeepUnreadArgs(pane string) []string {
	return []string{
		"set-option", "-pF", "-t", pane, OptUnread,
		"#{?#{==:#{@attention}," + string(Done) + "},#{" + OptAtMs + "} #{?@attention_failed,1,0} #{@attention_reason}," +
			"#{?#{==:#{@attention}," + string(NeedsYou) + "},#{" + OptAtMs + "} " + unreadNeedsYou + " #{@attention_reason},}}",
	}
}

// signalArgs wake the waiter of a pane whose flag changed to s, unless
// the turn goes on.
func signalArgs(pane, wait string, s State, goesOn bool) []string {
	if wait == "" || s == Working || goesOn {
		return nil
	}
	return []string{"set-option", "-pu", "-t", pane, OptWait, ";", "wait-for", "-S", wait, ";"}
}

// optArgs sets an option at scope (-p or -w), or unsets it when value is
// empty. Like every *Args helper it ends with a separator; runAll drops the
// last one.
func optArgs(scope, target, name, value string) []string {
	if value == "" {
		return []string{"set-option", scope + "u", "-t", target, name, ";"}
	}
	return []string{"set-option", scope, "-t", target, name, value, ";"}
}

func one(b bool) string {
	if b {
		return "1"
	}
	return ""
}

// markArgs sets a pane's failed and goes-on marks and its drawn mark for
// a flag.
func markArgs(pane string, s State, lk look, col Colours) []string {
	return slices.Concat(optArgs("-p", pane, "@attention_failed", one(lk.failed)),
		optArgs("-p", pane, OptGoesOn, one(lk.goesOn)),
		optArgs("-p", pane, "@attention_mark", Mark(s, lk.failed, col)))
}

// unflagArgs unsets a pane's flag options. The time the flag was set
// stays in @attention_idle_at: for a done flag, when the turn ended.
func unflagArgs(pane string) []string {
	args := []string{"set-option", "-pF", "-t", pane, OptIdleAt, "#{@attention_at}", ";"}
	for _, o := range []string{"@attention", "@attention_reason", "@attention_at", OptAtMs, "@attention_owner", "@attention_failed", OptGoesOn, "@attention_mark"} {
		args = append(args, "set-option", "-pu", "-t", pane, o, ";")
	}
	return args
}

// paneFlags is the format rollUpArgs reads, one line per pane.
const paneFlags = "#{@attention}" + sep + "#{@attention_failed}"

// rollUpArgs sets a window's flag to the highest-ranked flag of its panes
// (paneFlags lines), marks it failed when that flag is done and one of its
// done panes failed, and sets its drawn mark.
func rollUpArgs(window string, panes []string, col Colours) []string {
	best, failed := Idle, false
	for _, l := range panes {
		f := split(l, 2)
		st := State(f[0])
		if st != Idle && st.Rank() < best.Rank() {
			best = st
		}
		failed = failed || (st == Done && f[1] == "1")
	}
	failed = failed && best == Done
	return slices.Concat(
		optArgs("-w", window, "@attention_win", string(best)),
		optArgs("-w", window, "@attention_win_failed", one(failed)),
		optArgs("-w", window, "@attention_win_mark", Mark(best, failed, col)),
	)
}

// The fields of a scan's line of a pane, by their place in it: what the
// sweep needs, then its window and its flag's look, for a roll-up, the
// counts and the event log. scanInfo stays last: Core.EventFormat can
// hold sep.
const (
	scanPaneID = iota
	scanState
	scanOwner
	scanCommand
	scanWait
	scanPID
	scanClosing
	scanWindowID
	scanFailed
	scanGoesOn
	scanInfo
	scanFields // how many there are
)

// The kinds of a scan's lines, its first field.
const (
	scanPane   = "P"
	scanClient = "C"
)

// parseScan splits a scan's output into its panes' fields and its
// clients' names.
func parseScan(out string) (rows [][]string, clients []string) {
	for _, l := range lines(out) {
		kind, rest, _ := strings.Cut(l, sep)
		switch kind {
		case scanPane:
			rows = append(rows, split(rest, scanFields))
		case scanClient:
			clients = append(clients, rest)
		}
	}
	return rows, clients
}

// parsePaneRead reads the line of a pane that Core.read asks for, all but
// the colours, whose palette it gives as tmux printed it. guarded tells
// that the line holds a ChangedGuard; with none, every change is told.
func parsePaneRead(out string, guarded bool) (r paneRead, palette string) {
	f := split(out, readFields)
	return paneRead{
		st:             State(f[readState]),
		reason:         f[readReason],
		lk:             look{failed: f[readFailed] == "1", goesOn: f[readGoesOn] == "1"},
		wait:           f[readWait],
		closing:        f[readClosing] != "",
		afterTurn:      f[readAfterTurn],
		afterTurnOwner: f[readAfterTurnOwner],
		panels:         !guarded || f[readChangedGuard] != "",
		info:           f[readInfo],
	}, f[readTheme]
}

// parseUnread is the flag that kept, an OptUnread value, gives a pane whose
// flag is cur. ok is false when it gives none: kept is garbled, or the
// pane has a flag that kept does not replace.
func parseUnread(cur State, kept, owner string) (f Flag, ok bool) {
	at, rest, _ := strings.Cut(kept, " ")
	mark, reason, _ := strings.Cut(rest, " ")
	ms, err := strconv.ParseInt(at, 10, 64)
	if err != nil || cur != Idle && (mark != unreadNeedsYou || cur != Done) {
		return Flag{}, false
	}
	f = Flag{
		State:  Done,
		Reason: reason,
		Owner:  owner,
		Quiet:  true,
		Failed: mark == "1",
		At:     time.UnixMilli(ms),
		Unset:  []string{OptUnread},
	}
	if mark == unreadNeedsYou {
		f.State = NeedsYou
	}
	return f, true
}

// setPlan is what Core.Set does to a pane.
type setPlan struct {
	args     []string // the tmux command; nil when the flag is there already
	changed  bool     // the state changes
	settles  bool     // the state or the look changes, and with it the window's and the counts
	notifies bool
	closes   bool // a window marked OptClosing closes
}

// planSet plans the change of pane's flag, read as r, to f, set at now.
func planSet(pane string, r paneRead, f Flag, now time.Time) setPlan {
	want := look{failed: f.Failed, goesOn: f.GoesOn}
	if r.st == f.State {
		return planSameState(pane, r, f, want)
	}
	args := []string{
		"set-option", "-p", "-t", pane, "@attention", string(f.State), ";",
		"set-option", "-p", "-t", pane, "@attention_reason", f.Reason, ";",
		"set-option", "-p", "-t", pane, "@attention_at", strconv.FormatInt(now.Unix(), 10), ";",
		"set-option", "-p", "-t", pane, OptAtMs, strconv.FormatInt(now.UnixMilli(), 10), ";",
		"set-option", "-pu", "-t", pane, "@attention_gone", ";",
	}
	args = append(args, markArgs(pane, f.State, want, r.col)...)
	if f.State == Working && r.closing {
		// In the flag's own command, before the sweep that follows it.
		args = append(args, "set-option", "-p", "-t", pane, OptClosing, strconv.FormatInt(now.UnixMilli(), 10), ";")
	}
	for _, o := range f.Unset {
		args = append(args, "set-option", "-pu", "-t", pane, o, ";")
	}
	if f.Owner != "" {
		args = append(args, "set-option", "-p", "-t", pane, "@attention_owner", f.Owner)
	} else {
		args = append(args, "set-option", "-pu", "-t", pane, "@attention_owner")
	}
	if sig := signalArgs(pane, r.wait, f.State, f.GoesOn); sig != nil {
		args = append(append(args, ";"), sig[:len(sig)-1]...)
	}
	return setPlan{
		args:     args,
		changed:  true,
		settles:  true,
		notifies: !f.Quiet && (f.State == NeedsYou || f.State == Done),
		closes:   f.State == Done && r.closing && !f.GoesOn,
	}
}

// planSameState is planSet for a pane that is in f's state already: only
// the reason and the look can change.
func planSameState(pane string, r paneRead, f Flag, want look) setPlan {
	if r.reason == f.Reason && r.lk == want {
		return setPlan{}
	}
	args := []string{"set-option", "-p", "-t", pane, "@attention_reason", f.Reason}
	if r.lk == want {
		return setPlan{args: args}
	}
	ends := r.lk.goesOn && !want.goesOn // the turn the flag stood for ends here
	if sig := signalArgs(pane, r.wait, f.State, !ends); sig != nil {
		args = append(append(args, ";"), sig[:len(sig)-1]...)
	}
	return setPlan{
		args:    append(markArgs(pane, f.State, want, r.col), args...),
		settles: true,
		closes:  ends && f.State == Done && r.closing,
	}
}

// clearPlan is what Core.clear does to a pane.
type clearPlan struct {
	args   []string // the tmux command; nil when there is nothing to clear
	closes bool     // a window marked OptClosing closes
}

// planClear plans the change of pane's flag, read as r, to idle. ends is
// Core.clear's.
func planClear(pane string, r paneRead, ends bool) clearPlan {
	if r.st == Idle && !r.lk.goesOn {
		return clearPlan{}
	}
	goesOn := r.lk.goesOn && !ends
	args := append(unflagArgs(pane), signalArgs(pane, r.wait, Idle, goesOn)...)
	if goesOn {
		args = append(args, "set-option", "-p", "-t", pane, OptGoesOn, "1", ";")
	}
	return clearPlan{
		args:   append(args, "set-option", "-pu", "-t", pane, "@attention_gone"),
		closes: r.closing && (r.st != Done || r.lk.goesOn) && !goesOn,
	}
}

// sweepStep is one pane that a sweep acts on.
type sweepStep struct {
	pane string
	// overdue: the pane's window is marked OptClosing past its deadline and
	// closes. Nothing else of the step is set.
	overdue bool
	// The flag was's owner is not the pane's command: the flag goes, with
	// args and note, unless owner runs at or below pid.
	owner    string
	pid      int
	pidKnown bool
	args     []string
	note     string
	was      paneRead // the flag, its look, closing and info
}

// planSweep picks the panes of the scan's rows that a sweep at now acts on,
// in their order.
func planSweep(rows [][]string, now time.Time) []sweepStep {
	var steps []sweepStep
	// A window in two sessions, grouped or linked, is listed once in each.
	seen := map[string]bool{}
	for _, f := range rows {
		id, st, owner := f[scanPaneID], f[scanState], f[scanOwner]
		if seen[id] {
			continue
		}
		closing := f[scanClosing] != ""
		if closing && State(st) != NeedsYou && PastDeadline(f[scanClosing], now) {
			seen[id] = true
			steps = append(steps, sweepStep{pane: id, overdue: true})
			continue
		}
		if st == "" || owner == "" || owner == f[scanCommand] {
			continue
		}
		seen[id] = true
		note := goneNote(st, owner)
		args := append(unflagArgs(id), signalArgs(id, f[scanWait], Idle, false)...)
		pid, err := strconv.Atoi(f[scanPID])
		steps = append(steps, sweepStep{
			pane: id, owner: owner, pid: pid, pidKnown: err == nil,
			args: append(args, "set-option", "-p", "-t", id, "@attention_gone", note),
			note: note,
			was: paneRead{
				st:      State(st),
				lk:      look{failed: f[scanFailed] == "1", goesOn: f[scanGoesOn] == "1"},
				closing: closing,
				info:    f[scanInfo],
			},
		})
	}
	return steps
}

// countRows counts the flags of the scan's rows.
func countRows(rows [][]string) Counts {
	var n Counts
	// A window in two sessions, grouped or linked, is listed once in each.
	counted := map[string]bool{}
	for _, f := range rows {
		if counted[f[scanPaneID]] {
			continue
		}
		counted[f[scanPaneID]] = true
		switch State(f[scanState]) {
		case NeedsYou:
			n.NeedsYou++
		case Done:
			if f[scanFailed] == "1" {
				n.Failed++
			} else {
				n.Done++
			}
		case Working:
			n.Working++
		}
	}
	return n
}

// windowRollUp is rollUpArgs for the window that holds pane in the scan's
// rows; nil when none does.
func windowRollUp(rows [][]string, pane string, col Colours) []string {
	win := ""
	for _, f := range rows {
		if f[scanPaneID] == pane {
			win = f[scanWindowID]
		}
	}
	if win == "" {
		return nil
	}
	var panes []string
	for _, f := range rows {
		if f[scanWindowID] == win {
			panes = append(panes, f[scanState]+sep+f[scanFailed])
		}
	}
	return rollUpArgs(win, panes, col)
}
