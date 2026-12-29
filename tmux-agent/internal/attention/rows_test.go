package attention

import (
	"strings"
	"testing"
)

// listed is list's line of the pane in window @1 of session proj-a.
func listed(pane, index string, set map[int]string) string {
	var f [listFields]string
	f[listSession], f[listSessionID], f[listWindowID] = "proj-a", "$1", "@1"
	f[listPane], f[listIndex], f[listWindow], f[listCommand] = pane, index, "w"+pane, "zsh"
	for i, v := range set {
		f[i] = v
	}
	return strings.Join(f[:], sep)
}

func TestParseListRows(t *testing.T) {
	t.Parallel()
	const now = 100_000
	agent := func(set map[int]string) map[int]string {
		set[listAgent], set[listCommand] = "cmd-a", "cmd-a"
		return set
	}
	for _, c := range []struct {
		name  string
		lines []string
		check func(rows []Row) bool
	}{
		{"no panes", nil, func(rows []Row) bool { return rows == nil }},
		{
			"a skipped session and the panel are no rows",
			[]string{
				listed("%1", "0.0", map[int]string{listPanel: "client-a"}),
				listed("%2", "0.1", nil),
				listed("%3", "1.0", map[int]string{listSession: "ov-a"}),
			},
			func(rows []Row) bool {
				return len(rows) == 1 && rows[0].Pane == "%2" && rows[0].Target == "proj-a:0.1" && rows[0].PanelBefore
			},
		},
		{
			"a panel after the pane",
			[]string{listed("%1", "0.0", nil), listed("%2", "0.1", map[int]string{listPanel: "client-a"})},
			func(rows []Row) bool { return len(rows) == 1 && !rows[0].PanelBefore },
		},
		{
			"an owner by its window's name now, one that is gone by the kept one",
			[]string{
				listed("%1", "0.0", nil),
				listed("%2", "0.1", agent(map[int]string{listOwner: "%1", listOwnerName: "old"})),
				listed("%3", "0.2", agent(map[int]string{listOwner: "%9", listOwnerName: "old"})),
				listed("%4", "0.3", map[int]string{listOwner: "%1", listOwnerName: "old"}),
			},
			func(rows []Row) bool {
				return rows[1].Owner == "w%1" && rows[2].Owner == "old" && rows[3].Owner == "" && rows[3].OwnerPane == ""
			},
		},
		{
			"a cache still warm, and one gone cold",
			[]string{
				listed("%1", "0.0", agent(map[int]string{listWarm: "99940 100001 draft"})),
				listed("%2", "0.1", agent(map[int]string{listWarm: "99940 100000 draft"})),
			},
			func(rows []Row) bool {
				return rows[0].WarmAge == 60 && !rows[0].Cold && rows[0].ColdWhy == "" && rows[1].Cold && rows[1].ColdWhy == "draft"
			},
		},
		{
			"a handoff ahead, and one whose time came",
			[]string{
				listed("%1", "0.0", agent(map[int]string{listHandoffAt: "100120"})),
				listed("%2", "0.1", agent(map[int]string{listHandoffAt: "100000"})),
			},
			func(rows []Row) bool { return rows[0].HandoffIn == "2m" && rows[1].HandoffAt == 0 },
		},
		{
			"on screen only in a focused session",
			[]string{
				listed("%1", "0.0", map[int]string{listOnScreen: onScreen}),
				listed("%2", "0.1", map[int]string{listOnScreen: "10"}),
				listed("%3", "0.0", map[int]string{listOnScreen: onScreen, listSessionID: "$2"}),
			},
			func(rows []Row) bool { return rows[0].Visible && !rows[1].Visible && !rows[2].Visible },
		},
		{
			"an idle agent's age, and garbled numbers",
			[]string{
				listed("%1", "0.0", agent(map[int]string{listIdleAt: "99400", listContext: "x", listAt: "x"})),
				listed("%2", "0.1", map[int]string{listIdleAt: "99400"}),
			},
			func(rows []Row) bool {
				return rows[0].IdleAge == "10m" && rows[0].Context == 0 && rows[0].At == 0 && rows[1].IdleAge == ""
			},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			rows := parseListRows(strings.Join(c.lines, "\n"), listEnv{
				now:     now,
				skip:    func(s string) bool { return s == "ov-a" },
				focused: map[string]bool{"$1": true},
				isAgent: func(cmd, launched string) bool { return cmd == launched },
			})
			if !c.check(rows) {
				t.Errorf("rows = %+v", rows)
			}
		})
	}
}

func TestMatchAnyPattern(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		patterns string
		want     bool
	}{{"", false}, {"ov-*", true}, {"x-* ov-a", true}, {"ov-", false}, {"[ ov-?", true}} {
		if got := matchAnyPattern(strings.Fields(c.patterns), "ov-a"); got != c.want {
			t.Errorf("ov-a in %q = %v, want %v", c.patterns, got, c.want)
		}
	}
}

func TestNextPickChange(t *testing.T) {
	t.Parallel()
	const now = 100_000
	flagged := []Row{{State: "done", At: now - 7200}} // its age moves on in 1 h
	for _, c := range []struct {
		name string
		rows []Row
		p    Panel
		want int64
	}{
		{"nothing", nil, Panel{}, 0},
		{"a row's age", flagged, Panel{}, now + 3600},
		{"a detached box's age", flagged, Panel{Detached: []DetachedBox{{Started: now - 90}}}, now + 30},
		{"its process's age", flagged, Panel{Detached: []DetachedBox{{Procs: []BoxProc{{Started: now - 100}}}}}, now + 20},
		{"a schedule's time left", flagged, Panel{Schedules: []PanelSchedule{{Due: now + 130}}}, now + 10},
		{"a schedule whose time came", nil, Panel{Schedules: []PanelSchedule{{Due: now}}}, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			c.p.Now = now
			if got := NextPickChange(c.rows, c.p); got != c.want {
				t.Errorf("NextPickChange = %d, want %d", got, c.want)
			}
		})
	}
}
