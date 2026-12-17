package contract

import (
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// The fixture sessions: two of Claude Code's in proj-a and proj-b, and one
// of agy's in proj-a. A million tokens of opus cost $4 in, $0.20 read and
// $20 out; of gemini-4-neon $3 in, $0.15 read.
const (
	dashC1 = "c1c1c1c1-1111-4222-8333-444444444444"
	dashC2 = "c2c2c2c2-1111-4222-8333-444444444444"
	dashG1 = "a1a1a1a1-1111-4222-8333-444444444444"
)

// dashFixtures writes the sessions' tallies, two hours old, and a reading
// of each agent's limits.
func dashFixtures(t *testing.T, e *env) {
	t.Helper()
	st := &store.Store{Dir: filepath.Join(e.StateHome, "tmux-agent")}
	hour := time.Now().Add(-2 * time.Hour).UTC()
	key := hour.Format(store.HourLayout)
	tally := func(agent, session, repo, model string, tokens store.Tokens, context int64) {
		u := store.Usage{
			Agent: agent, Session: session, Cwd: "/work/" + repo, Title: "task of " + repo, Version: 99,
			Hours:    map[string]map[string]map[string]store.Tokens{key: {model: {"high": tokens}}},
			Contexts: map[string][]int64{key: {context}},
		}
		if err := st.SaveUsage(u); err != nil {
			t.Fatal(err)
		}
	}
	tally("claude", dashC1, "proj-a", "claude-opus-5-5", store.Tokens{Input: 1e6, CacheRead: 9e6, Output: 1e5}, 350_000)
	tally("claude", dashC2, "proj-b", "claude-opus-5-5", store.Tokens{Input: 5e5, Output: 1e5}, 150_000)
	tally("agy", dashG1, "proj-a", "gemini-4-neon", store.Tokens{Input: 2e6, CacheRead: 8e6}, 250_000)
	week := time.Now().Add(3 * 24 * time.Hour).UTC().Truncate(time.Second)
	for _, r := range []store.Reading{
		{At: hour, Agent: "claude", Session: dashC1, SevenDay: &store.Limit{Used: 40, Resets: &week}},
		{At: hour, Agent: "agy", Group: "gemini", SevenDay: &store.Limit{Used: 70, Resets: &week}},
	} {
		if err := st.AddReading(r); err != nil {
			t.Fatal(err)
		}
	}
}

// dashboard --json gives each block's values as the fixtures make them:
// the spend per repository per agent, the hit rates, the context buckets
// and the top sessions.
func TestDashboardJSON(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	dashFixtures(t, e)
	e.MustTmux(t, "rename-window", "-t", e.pane, "w-agy")
	e.MustTmux(t, "set-option", "-p", "-t", e.pane, "@agent", "agy")
	e.MustTmux(t, "set-option", "-p", "-t", e.pane, "@agent_model", "neon 4 medium")
	out, stderr, code := e.tmuxAgent(t, "dashboard", "--json")
	if code != 0 {
		t.Fatalf("dashboard --json: exit %d, %s", code, stderr)
	}
	var d struct {
		USD   float64 `json:"usd"`
		Plans []struct {
			Name string   `json:"name"`
			Live []string `json:"live"`
		}
		Repos []struct {
			Repo    string             `json:"repo"`
			USD     float64            `json:"usd"`
			ByAgent map[string]float64 `json:"by_agent"`
			Hit     *float64           `json:"cache_hit"`
		}
		Models []struct {
			Model   string   `json:"model"`
			MainHit *float64 `json:"main_cache_hit"`
		}
		Context []struct {
			Name string  `json:"name"`
			USD  float64 `json:"usd"`
		}
		Sessions []struct {
			Key   string  `json:"key"`
			Agent string  `json:"agent"`
			USD   float64 `json:"usd"`
			Share float64 `json:"share"`
		}
	}
	if err := json.Unmarshal([]byte(out), &d); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	near := func(what string, got, want float64) {
		t.Helper()
		if math.Abs(got-want) > 1e-6 {
			t.Errorf("%s = %v; want %v", what, got, want)
		}
	}
	near("usd", d.USD, 7.80+4+7.20)
	if len(d.Repos) != 2 || d.Repos[0].Repo != "proj-a" || d.Repos[1].Repo != "proj-b" {
		t.Fatalf("repos = %+v; want proj-a, proj-b", d.Repos)
	}
	near("proj-a's Claude spend", d.Repos[0].ByAgent["claude"], 7.80)
	near("proj-a's agy spend", d.Repos[0].ByAgent["agy"], 7.20)
	near("proj-b's spend", d.Repos[1].USD, 4)
	near("proj-a's hit", *d.Repos[0].Hit, 0.85)
	near("proj-b's hit", *d.Repos[1].Hit, 0)
	hits := map[string]float64{}
	for _, m := range d.Models {
		hits[m.Model] = *m.MainHit
	}
	near("opus's hit", hits["claude-opus-5-5"], 0.8571) // 9M read of 10.5M in, to four places
	near("neon's hit", hits["gemini-4-neon"], 0.8)
	buckets := map[string]float64{}
	for _, c := range d.Context {
		buckets[c.Name] = c.USD
	}
	near("<100k", buckets["<100k"], 0)
	near("100k–200k", buckets["100k–200k"], 4)
	near("200k–300k", buckets["200k–300k"], 7.20)
	near(">300k", buckets[">300k"], 7.80)
	var sessions []string
	for _, s := range d.Sessions {
		sessions = append(sessions, s.Agent+" "+s.Key)
	}
	if want := "[claude proj-a · task of proj-a agy proj-a · task of proj-a claude proj-b · task of proj-b]"; strings.Join(sessions, " ") != strings.Trim(want, "[]") {
		t.Errorf("sessions = %q; want %s", sessions, want)
	} else {
		near("c1's share of Claude", d.Sessions[0].Share, 7.80/11.80)
		near("g1's share of agy", d.Sessions[1].Share, 1)
	}
	if len(d.Plans) != 2 || d.Plans[0].Name != "Claude" || d.Plans[1].Name != "Gemini" || strings.Join(d.Plans[1].Live, " ") != "w-agy" {
		t.Errorf("plans = %+v; want Claude, then Gemini with w-agy", d.Plans)
	}
}

// The dashboard has three columns of blocks from 250 columns wide, and two
// below; at 300×60 it fits the screen. The dashboard writes a frame in one
// write, which tmux takes from the pty in parts: the screen is read once
// block 8's foot, the frame's last line, shows at the width under test.
func TestDashboardColumns(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	dashFixtures(t, e)
	pane := e.MustTmux(t, "new-window", "-d", "-n", "dash", "-P", "-F", "#{pane_id}")
	frame := func(width int) []string {
		t.Helper()
		foot := "╰" + strings.Repeat("─", width-2) + "╯"
		var lines []string
		tmuxtest.WaitFor(t, 10*time.Second, fmt.Sprintf("block 8's foot at %d columns", width), func() bool {
			lines = strings.Split(strings.TrimRight(e.MustTmux(t, "capture-pane", "-p", "-t", pane), "\n"), "\n")
			return lines[len(lines)-1] == foot
		})
		return lines
	}
	row := func(lines []string, text string) string {
		for _, l := range lines {
			if strings.Contains(l, text) {
				return l
			}
		}
		return ""
	}
	e.MustTmux(t, "resize-window", "-t", "dash", "-x", "300", "-y", "60")
	e.WaitForContent(t, pane, "$")
	e.MustTmux(t, "send-keys", "-t", pane, "tmux-agent dashboard", "Enter")
	if r := row(frame(300), "1 Runway"); !strings.Contains(r, "2 Spend") || !strings.Contains(r, "3 Models") {
		t.Errorf("at 300 columns the first row of blocks is %q; want blocks 1, 2 and 3", r)
	}
	e.MustTmux(t, "resize-window", "-t", "dash", "-x", "200", "-y", "60")
	lines := frame(200)
	if r := row(lines, "1 Runway"); !strings.Contains(r, "2 Spend") || strings.Contains(r, "3 Models") {
		t.Errorf("at 200 columns the first row of blocks is %q; want blocks 1 and 2", r)
	}
	if r := row(lines, "3 Models"); !strings.Contains(r, "4 Cache") {
		t.Errorf("at 200 columns the second row of blocks is %q; want blocks 3 and 4", r)
	}
	e.MustTmux(t, "send-keys", "-t", pane, "q")
	e.WaitForContent(t, pane, "$")
}

// A click on a period's chip in the header shows that period, and one on
// an agent's mark that agent alone.
func TestDashboardClick(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	dashFixtures(t, e)
	pane := e.MustTmux(t, "new-window", "-d", "-n", "dash", "-P", "-F", "#{pane_id}")
	e.MustTmux(t, "resize-window", "-t", "dash", "-x", "200", "-y", "60")
	e.WaitForContent(t, pane, "$")
	e.MustTmux(t, "send-keys", "-t", pane, "tmux-agent dashboard", "Enter")
	e.WaitForContent(t, pane, "last 7d")
	click := func(chip string) {
		t.Helper()
		head, _, _ := strings.Cut(e.MustTmux(t, "capture-pane", "-p", "-t", pane), "\n")
		col := strings.Index(head, chip)
		if col < 0 {
			t.Fatalf("the header %q has no %q", head, chip)
		}
		col = utf8.RuneCountInString(head[:col]) + 1 // the chip's second cell, from 1
		e.MustTmux(t, "send-keys", "-t", pane, "-l", fmt.Sprintf("\x1b[<0;%d;1M\x1b[<0;%d;1m", col+1, col+1))
	}
	click("[30d]")
	e.WaitForContent(t, pane, "last 30d")
	click("[✦]")
	tmuxtest.WaitFor(t, 10*time.Second, "agy's spend alone", func() bool {
		scr := e.MustTmux(t, "capture-pane", "-p", "-t", pane)
		return strings.Contains(scr, "GEMINI WEEK") && !strings.Contains(scr, "CLAUDE WEEK")
	})
	e.MustTmux(t, "send-keys", "-t", pane, "q")
	e.WaitForContent(t, pane, "$")
}

// The wheel scrolls: a burst of its turns scrolls down and back up, and
// the dashboard still takes its keys.
func TestDashboardWheel(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	dashFixtures(t, e)
	pane := e.MustTmux(t, "new-window", "-d", "-n", "dash", "-P", "-F", "#{pane_id}")
	e.MustTmux(t, "resize-window", "-t", "dash", "-x", "200", "-y", "40")
	e.WaitForContent(t, pane, "$")
	e.MustTmux(t, "send-keys", "-t", pane, "tmux-agent dashboard", "Enter")
	e.WaitForContent(t, pane, "last 7d")
	wheel := func(button int) {
		t.Helper()
		e.MustTmux(t, "send-keys", "-t", pane, "-l", strings.Repeat(fmt.Sprintf("\x1b[<%d;50;20M", button), 20))
	}
	wheel(65)
	tmuxtest.WaitFor(t, 10*time.Second, "the screen to scroll down", func() bool {
		return !strings.Contains(e.MustTmux(t, "capture-pane", "-p", "-t", pane), "Agent spend")
	})
	wheel(64)
	e.WaitForContent(t, pane, "last 7d")
	e.MustTmux(t, "send-keys", "-t", pane, "3")
	e.WaitForContent(t, pane, "last 30d")
	e.MustTmux(t, "send-keys", "-t", pane, "q")
	e.WaitForContent(t, pane, "$")
}
