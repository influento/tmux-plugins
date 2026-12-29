package attention

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// command is args as one line, for a look at what it holds.
func command(args []string) string { return strings.Join(args, " ") }

func TestPlanSet(t *testing.T) {
	t.Parallel()
	now := time.UnixMilli(1_000_500)
	for _, c := range []struct {
		name  string
		was   paneRead
		flag  Flag
		want  setPlan  // but its args
		holds []string // parts of the command; none: no command
		lacks []string
	}{
		{
			name: "the same flag again changes nothing",
			was:  paneRead{st: Done, reason: "r", lk: look{failed: true}},
			flag: Flag{State: Done, Reason: "r", Failed: true},
		},
		{
			name:  "another reason alone",
			was:   paneRead{st: Working, reason: "old", wait: "chan-a", closing: true},
			flag:  Flag{State: Working, Reason: "new"},
			holds: []string{"-t %1 @attention_reason new"},
			lacks: []string{"@attention_mark", OptClosing, "wait-for"},
		},
		{
			name:  "a done that goes on ends",
			was:   paneRead{st: Done, reason: "r", lk: look{goesOn: true}, wait: "chan-a", closing: true},
			flag:  Flag{State: Done, Reason: "r"},
			want:  setPlan{settles: true, closes: true},
			holds: []string{"-pu -t %1 " + OptGoesOn, "wait-for -S chan-a"},
			lacks: []string{"@attention_at"},
		},
		{
			name:  "a done turns failed: no turn ends",
			was:   paneRead{st: Done, reason: "r", wait: "chan-a", closing: true},
			flag:  Flag{State: Done, Reason: "r", Failed: true},
			want:  setPlan{settles: true},
			holds: []string{"@attention_failed 1"},
			lacks: []string{"wait-for"},
		},
		{
			name: "working to done",
			was:  paneRead{st: Working, wait: "chan-a", closing: true},
			flag: Flag{State: Done, Reason: "turn ended", Owner: "cmd-a", Unset: []string{"@opt-a"}},
			want: setPlan{changed: true, settles: true, notifies: true, closes: true},
			holds: []string{
				"@attention done ;", "@attention_reason turn ended ;", "@attention_at 1000 ;", OptAtMs + " 1000500 ;",
				"-pu -t %1 @attention_gone", "-pu -t %1 @opt-a ;", "@attention_owner cmd-a", "wait-for -S chan-a",
			},
			lacks: []string{OptClosing},
		},
		{
			name:  "a done that goes on keeps its waiter and its window",
			was:   paneRead{st: Working, wait: "chan-a", closing: true},
			flag:  Flag{State: Done, GoesOn: true},
			want:  setPlan{changed: true, settles: true, notifies: true},
			holds: []string{OptGoesOn + " 1", "-pu -t %1 @attention_owner"},
			lacks: []string{"wait-for"},
		},
		{
			name:  "a needs-you wakes the waiter and keeps the window",
			was:   paneRead{st: Working, wait: "chan-a", closing: true},
			flag:  Flag{State: NeedsYou},
			want:  setPlan{changed: true, settles: true, notifies: true},
			holds: []string{"wait-for -S chan-a"},
			lacks: []string{OptClosing},
		},
		{
			name:  "a new turn moves the closing mark",
			was:   paneRead{st: Done, wait: "chan-a", closing: true},
			flag:  Flag{State: Working},
			want:  setPlan{changed: true, settles: true},
			holds: []string{OptClosing + " 1000500 ;"},
			lacks: []string{"wait-for"},
		},
		{
			name:  "a quiet flag notifies of nothing",
			flag:  Flag{State: Done, Quiet: true},
			want:  setPlan{changed: true, settles: true},
			holds: []string{"@attention done ;"},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got := planSet("%1", c.was, c.flag, now)
			cmd := command(got.args)
			if (got.args != nil) != (len(c.holds) > 0) {
				t.Errorf("command = %q", cmd)
			}
			got.args = nil
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("plan = %+v, want %+v", got, c.want)
			}
			checkCommand(t, cmd, c.holds, c.lacks)
		})
	}
}

// checkCommand checks which parts a tmux command line holds, and that it
// ends in no separator: what runs it adds its own.
func checkCommand(t *testing.T, cmd string, holds, lacks []string) {
	t.Helper()
	for _, w := range holds {
		if !strings.Contains(cmd, w) {
			t.Errorf("command lacks %q:\n%s", w, cmd)
		}
	}
	for _, w := range lacks {
		if strings.Contains(cmd, w) {
			t.Errorf("command holds %q:\n%s", w, cmd)
		}
	}
	if strings.HasSuffix(cmd, ";") {
		t.Errorf("command ends in a separator:\n%s", cmd)
	}
}

func TestPlanClear(t *testing.T) {
	t.Parallel()
	const setsGoesOn = "-p -t %1 " + OptGoesOn + " 1"
	for _, c := range []struct {
		name   string
		was    paneRead
		ends   bool
		closes bool
		holds  []string // none: nothing to clear
		lacks  []string
	}{
		{name: "no flag", was: paneRead{wait: "chan-a", closing: true}, ends: true},
		{
			name: "a turn cut short", was: paneRead{st: Working, wait: "chan-a", closing: true}, ends: true, closes: true,
			holds: []string{"-pu -t %1 @attention ;", OptIdleAt + " #{@attention_at}", "wait-for -S chan-a", "-pu -t %1 @attention_gone"},
			lacks: []string{setsGoesOn},
		},
		{
			name: "a done seen", was: paneRead{st: Done, wait: "chan-a", closing: true},
			holds: []string{"-pu -t %1 @attention ;", "wait-for -S chan-a"},
			lacks: []string{setsGoesOn},
		},
		{
			name: "a done that goes on seen", was: paneRead{st: Done, lk: look{goesOn: true}, wait: "chan-a", closing: true},
			holds: []string{"-pu -t %1 @attention ;", setsGoesOn},
			lacks: []string{"wait-for"},
		},
		{
			name: "a turn that goes on ends after its flag was seen",
			was:  paneRead{lk: look{goesOn: true}, wait: "chan-a", closing: true}, ends: true, closes: true,
			holds: []string{"wait-for -S chan-a"},
			lacks: []string{setsGoesOn},
		},
		{
			name: "a window not marked stays open", was: paneRead{st: Working}, ends: true,
			holds: []string{"-pu -t %1 @attention ;"},
			lacks: []string{"wait-for"},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got := planClear("%1", c.was, c.ends)
			if (got.args != nil) != (len(c.holds) > 0) || got.closes != c.closes {
				t.Errorf("plan = %q closes %v, want closes %v", command(got.args), got.closes, c.closes)
			}
			checkCommand(t, command(got.args), c.holds, c.lacks)
		})
	}
}

func TestParseUnread(t *testing.T) {
	t.Parallel()
	kept := func(s State, reason string, failed bool) Flag {
		return Flag{
			State: s, Reason: reason, Owner: "cmd-a", Quiet: true, Failed: failed,
			At: time.UnixMilli(1234), Unset: []string{OptUnread},
		}
	}
	for _, c := range []struct {
		name string
		cur  State
		kept string
		want Flag // none: not ok
	}{
		{"a done", Idle, "1234 0 turn ended", kept(Done, "turn ended", false)},
		{"a failed done", Idle, "1234 1 failed: exit 3", kept(Done, "failed: exit 3", true)},
		{"a needs-you", Idle, "1234 n 2 asks: a b", kept(NeedsYou, "2 asks: a b", false)},
		{"no reason", Idle, "1234 0 ", kept(Done, "", false)},
		{"a needs-you replaces a done", Done, "1234 n ask", kept(NeedsYou, "ask", false)},
		{"a done replaces no done", Done, "1234 0 turn ended", Flag{}},
		{"a needs-you replaces no working", Working, "1234 n ask", Flag{}},
		{"garbled", Idle, "soon 0 turn ended", Flag{}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got, ok := parseUnread(c.cur, c.kept, "cmd-a")
			if !reflect.DeepEqual(got, c.want) || ok != (c.want.State != Idle) {
				t.Errorf("parseUnread = %+v %v, want %+v", got, ok, c.want)
			}
		})
	}
}

func TestParsePaneRead(t *testing.T) {
	t.Parallel()
	var f [readFields]string
	f[readState], f[readReason], f[readFailed], f[readWait], f[readClosing] = "done", "r", "1", "chan-a", "5"
	f[readAfterTurn], f[readAfterTurnOwner], f[readTheme], f[readInfo] = "ask", "cmd-a", "#111111|", "w"+sep+"s"
	want := paneRead{
		st: Done, reason: "r", lk: look{failed: true}, wait: "chan-a", closing: true,
		afterTurn: "ask", afterTurnOwner: "cmd-a", info: "w" + sep + "s",
	}
	line := strings.Join(f[:], sep)
	got, palette := parsePaneRead(line, true)
	if got != want || palette != "#111111|" {
		t.Errorf("guarded = %+v %q, want %+v", got, palette, want)
	}
	want.panels = true
	if got, _ := parsePaneRead(line, false); got != want {
		t.Errorf("with no guard = %+v, want %+v", got, want)
	}
}

// scanned is a scan's row of a pane in window @1.
func scanned(pane, state string, set map[int]string) []string {
	f := make([]string, scanFields)
	f[scanPaneID], f[scanState], f[scanWindowID], f[scanPID] = pane, state, "@1", "42"
	for i, v := range set {
		f[i] = v
	}
	return f
}

func TestPlanSweep(t *testing.T) {
	t.Parallel()
	now := time.UnixMilli(10_000_000)
	const overdue, young = "9400000", "9400001" // CloseDeadline before now, and 1 ms short of it
	gone := map[int]string{scanOwner: "cmd-a", scanCommand: "zsh"}
	for _, c := range []struct {
		name string
		rows [][]string
		want []string // "pane overdue" or "pane note" of each step
	}{
		{"its owner's flag stays", [][]string{scanned("%1", "done", map[int]string{scanOwner: "cmd-a", scanCommand: "cmd-a"})}, nil},
		{"a flag with no owner stays", [][]string{scanned("%1", "done", map[int]string{scanCommand: "zsh"})}, nil},
		{"no flag", [][]string{scanned("%1", "", gone)}, nil},
		{
			"a pane listed in two sessions goes once",
			[][]string{scanned("%1", "working", gone), scanned("%2", "done", gone), scanned("%1", "working", gone)},
			[]string{"%1 working · cmd-a exited", "%2 done · cmd-a exited"},
		},
		{
			"a window past its deadline closes, once",
			[][]string{
				scanned("%1", "working", map[int]string{scanClosing: overdue, scanOwner: "cmd-a"}),
				scanned("%1", "working", map[int]string{scanClosing: overdue, scanOwner: "cmd-a"}),
			},
			[]string{"%1 overdue"},
		},
		{"one short of it stays", [][]string{scanned("%1", "working", map[int]string{scanClosing: young})}, nil},
		{"one that waits on the user stays", [][]string{scanned("%1", "needs-you", map[int]string{scanClosing: overdue})}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			var got []string
			for _, s := range planSweep(c.rows, now) {
				if s.overdue {
					got = append(got, s.pane+" overdue")
				} else {
					got = append(got, s.pane+" "+s.note)
				}
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("steps = %q, want %q", got, c.want)
			}
		})
	}
}

// A step holds what the sweep needs to drop the flag and tell of it.
func TestPlanSweepStep(t *testing.T) {
	t.Parallel()
	row := scanned("%1", "done", map[int]string{
		scanOwner: "cmd-a", scanCommand: "zsh", scanWait: "chan-a", scanClosing: "1000",
		scanFailed: "1", scanGoesOn: "1", scanInfo: "info-a",
	})
	steps := planSweep([][]string{row}, time.UnixMilli(1000))
	if len(steps) != 1 {
		t.Fatalf("steps = %+v, want one", steps)
	}
	s := steps[0]
	want := paneRead{st: Done, lk: look{failed: true, goesOn: true}, closing: true, info: "info-a"}
	if s.owner != "cmd-a" || s.pid != 42 || !s.pidKnown || s.was != want {
		t.Errorf("step = %+v, want cmd-a below 42 and %+v", s, want)
	}
	checkCommand(t, command(s.args), []string{"-pu -t %1 @attention ;", "wait-for -S chan-a", "@attention_gone done · cmd-a exited"}, nil)

	row[scanPID] = ""
	if s := planSweep([][]string{row}, time.UnixMilli(1000))[0]; s.pidKnown {
		t.Errorf("a pane with no pid: %+v", s)
	}
}

func TestCountRows(t *testing.T) {
	t.Parallel()
	failed := map[int]string{scanFailed: "1"}
	got := countRows([][]string{
		scanned("%1", "needs-you", nil), scanned("%2", "done", nil), scanned("%3", "done", failed),
		scanned("%4", "working", nil), scanned("%5", "", nil), scanned("%4", "working", nil),
	})
	if want := (Counts{NeedsYou: 1, Done: 1, Failed: 1, Working: 1}); got != want {
		t.Errorf("counts = %+v, want %+v", got, want)
	}
}

func TestWindowRollUp(t *testing.T) {
	t.Parallel()
	rows := [][]string{
		scanned("%1", "working", nil),
		scanned("%2", "done", map[int]string{scanFailed: "1"}),
		scanned("%3", "needs-you", map[int]string{scanWindowID: "@2"}),
	}
	cmd := command(windowRollUp(rows, "%1", Colours{Failed: "red"}))
	for _, want := range []string{"-t @1 @attention_win done ;", "-t @1 @attention_win_failed 1 ;", "#[fg=red]" + FailedGlyph} {
		if !strings.Contains(cmd, want) {
			t.Errorf("command lacks %q:\n%s", want, cmd)
		}
	}
	if got := windowRollUp(rows, "%9", Colours{}); got != nil {
		t.Errorf("a pane that is gone: %q, want none", got)
	}
}
