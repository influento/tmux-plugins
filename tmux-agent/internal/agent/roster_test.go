package agent

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
)

// A prompt's names where a name goes: a live agent's (any case, separators
// or spaces) says nothing; one near a live agent's asks the user; the name
// after "agent" that none has starts a new one.
func TestNameLines(t *testing.T) {
	peers := []peer{{name: "relay"}, {name: "proj-tools"}, {name: "proj-split"}, {name: "builder"}}
	start := func(cmd string) string { return "`" + cmd + "` starts it" }
	near := func(w, n string) string { return "`" + w + "`; `" + n + "` is near it" }
	for _, tc := range []struct {
		prompt string
		want   []string // a part of each line, in order
	}{
		{"proj-split agent builds it", nil},
		{"proj split agent builds it", nil},
		{"ask Proj Tools what it found", nil},
		{"tell proj_tools to go on", nil},
		{"ask proj-a-me", nil}, // the caller
		{"delegate the changelog to agent docs, then stop", []string{start("tmux-agent send --start docs TEXT")}},
		{"create agent dotfiles/fonts", []string{start("tmux-agent send --start --repo dotfiles fonts TEXT")}},
		{"create agent proj.a/fonts", []string{start("tmux-agent send --start --repo proj.a fonts TEXT")}},
		{"create agent a;b$(id)/fonts", []string{start("tmux-agent send --start --repo 'a;b$(id)' fonts TEXT")}},
		{"ask rleay what it found", []string{near("rleay", "relay")}},
		{"rleay agent builds it", []string{near("rleay", "relay")}},
		{"message proj-tool", []string{near("proj-tool", "proj-tools")}},
		{"agent rleay, check it", []string{near("rleay", "relay")}},
		{"the delay part", nil},
		{"the docs agent builds it", nil},
		{"the agent is slow", nil},
		{"that agent cannot end his session", nil},
		{"ask the agent docs to update the changelog", []string{start("tmux-agent send --start docs TEXT")}},
		{"start an agent docs and give it the changelog", []string{start("tmux-agent send --start docs TEXT")}},
		{"the agent rleay", []string{near("rleay", "relay")}},
		{"agent cannot end his session", nil},
		{"agent must wait", nil},
		{"agent may fail", nil},
		{"agent might hang", nil},
		{"agent needs help", nil},
		{"agent runs tests", nil},
		{"agent ends its session", nil},
		{"agent can't stop", nil},
		{"agent won't stop", nil},
		{"agent doesn't respond", nil},
		{"ask agent about it", nil},
		{"go to it", nil},
		{"wait to delay the write", nil},
		{"add a step to build it", nil},
	} {
		t.Run(tc.prompt, func(t *testing.T) {
			got := nameLines(tc.prompt, "proj-a-me", peers)
			ok := len(got) == len(tc.want)
			for i := 0; ok && i < len(got); i++ {
				ok = strings.Contains(got[i], tc.want[i])
			}
			if !ok {
				t.Errorf("lines = %q, want %q", got, tc.want)
			}
		})
	}
}

// The list names each other agent once, with its repository; with none it
// says so.
func TestRosterText(t *testing.T) {
	got := rosterText([]peer{{name: "relay", repo: "proj-a"}, {name: "kid-b"}})
	if !strings.HasSuffix(got, "\n- `relay` (repo proj-a)\n- `kid-b`") {
		t.Errorf("list = %q", got)
	}
	if got := rosterText(nil); got != rosterNone {
		t.Errorf("no agents = %q", got)
	}
}

// Each field of a row holds what aroundFormat asks tmux for it.
func TestAroundRowMatchesFormat(t *testing.T) {
	opt := func(name string) string { return "#{" + name + "}" }
	line := strings.Replace(aroundFormat, opt(optOneShot), "1", 1)
	got, ok := parseAroundRow(line)
	if !ok {
		t.Fatalf("a line of every field of aroundFormat is not whole: %q", line)
	}
	want := aroundRow{
		pane: "#{pane_id}", window: "#{window_id}", windowName: "#{window_name}",
		session: opt(optSession), roster: opt(optRoster), oneShot: true,
		promptSent: opt(optPromptSent), promptFrom: opt(optPromptFrom),
		labels: opt(attention.OptLabels), run: opt(optRun), owner: opt(attention.OptOwner),
		flag: "#{@attention}", flagAt: "#{@attention_at}", flagReason: "#{@attention_reason}",
		idleAt: opt(attention.OptIdleAt), started: opt(optStarted), nudged: opt(optNudged),
		closing: opt(attention.OptClosing),
	}
	if got != want {
		t.Errorf("parseAroundRow:\n got %+v\nwant %+v", got, want)
	}
	if _, ok := parseAroundRow(line[:strings.LastIndex(line, "\x1f")]); ok {
		t.Error("a line with a field missing is read as whole")
	}
}

// The caller's owner is marked wherever tmux lists it: before the caller's
// own row or after it.
func TestAroundMarksOwnerInAnyOrder(t *testing.T) {
	row := func(pane, window, name, owner string) string {
		return strings.NewReplacer(
			"#{pane_id}", pane, "#{window_id}", window, "#{window_name}", name,
			"#{"+optSession+"}", "s-"+name, "#{"+attention.OptOwner+"}", owner,
			"#{"+attention.OptClosing+"}", "",
		).Replace(aroundFormat)
	}
	boss, own, kid := row("%1", "@1", "boss", ""), row("%2", "@2", "own", "%1"), row("%3", "@3", "kid", "%2")
	want := []peer{{name: "boss", mark: markOwner}, {name: "kid", mark: markOwned}}
	e := &Env{Pane: "%2"}
	for name, lines := range map[string][]string{
		"owner first": {boss, own, kid},
		"owner last":  {kid, own, boss},
	} {
		t.Run(name, func(t *testing.T) {
			if got := e.aroundOf(lines).peers; !slices.Equal(got, want) {
				t.Errorf("peers = %+v, want %+v", got, want)
			}
		})
	}
}

func TestRosterFit(t *testing.T) {
	peers := []peer{
		{name: "alpha", repo: "proj-a"},
		{name: "bravo", repo: "proj-b"},
		{name: "charlie", repo: "proj-c"},
		{name: "delta", repo: "proj-d"},
	}
	full := rosterText(peers)

	t.Run("fits whole", func(t *testing.T) {
		got, ok := rosterFit(peers, len(full))
		if !ok || got != full {
			t.Errorf("rosterFit = (%q, %v), want (%q, true)", got, ok, full)
		}
	})

	t.Run("shortens to budget", func(t *testing.T) {
		budget := len(rosterHead) + len(peerLine(peers[0])) + len(peerLine(peers[1])) + len(fmt.Sprintf(rosterMore, 2))
		got, ok := rosterFit(peers, budget)
		if !ok {
			t.Fatal("rosterFit returned ok = false, want true")
		}
		if len(got) > budget {
			t.Errorf("len(got) = %d, want <= %d", len(got), budget)
		}
		if !strings.Contains(got, "`alpha`") || !strings.Contains(got, "`bravo`") || strings.Contains(got, "`charlie`") {
			t.Errorf("unexpected peers in %q", got)
		}
		if !strings.HasSuffix(got, fmt.Sprintf(rosterMore, 2)) {
			t.Errorf("got = %q, want suffix %q", got, fmt.Sprintf(rosterMore, 2))
		}
	})

	t.Run("header and count only", func(t *testing.T) {
		budget := len(rosterHead) + len(fmt.Sprintf(rosterMore, len(peers)))
		got, ok := rosterFit(peers, budget)
		if !ok || got != rosterHead+fmt.Sprintf(rosterMore, len(peers)) {
			t.Errorf("rosterFit = (%q, %v)", got, ok)
		}
	})

	t.Run("prioritizes marked peers when shortening", func(t *testing.T) {
		mixed := []peer{
			{name: "alpha", repo: "proj-a"},
			{name: "bravo", repo: "proj-b"},
			{name: "mike", repo: "proj-m", mark: markOwned},
			{name: "zulu", repo: "proj-z", mark: markOwner},
		}
		budget := len(rosterHead) + len(peerLine(mixed[3])) + len(peerLine(mixed[2])) + len(fmt.Sprintf(rosterMore, 2))
		got, ok := rosterFit(mixed, budget)
		if !ok {
			t.Fatal("rosterFit returned ok = false, want true")
		}
		if len(got) > budget {
			t.Errorf("len(got) = %d, want <= %d", len(got), budget)
		}
		if !strings.Contains(got, "`zulu`") || !strings.Contains(got, "`mike`") {
			t.Errorf("got = %q, want marked peers kept", got)
		}
		if strings.Contains(got, "`alpha`") || strings.Contains(got, "`bravo`") {
			t.Errorf("got = %q, want unmarked peers dropped first", got)
		}
		if !strings.HasSuffix(got, fmt.Sprintf(rosterMore, 2)) {
			t.Errorf("got = %q, want suffix %q", got, fmt.Sprintf(rosterMore, 2))
		}
	})

	t.Run("budget too small", func(t *testing.T) {
		if got, ok := rosterFit(peers, len(rosterHead)); ok || got != "" {
			t.Errorf("rosterFit = (%q, %v), want (\"\", false)", got, ok)
		}
		if got, ok := rosterFit(nil, len(rosterNone)-1); ok || got != "" {
			t.Errorf("rosterFit(nil) = (%q, %v), want (\"\", false)", got, ok)
		}
	})
}

type fakeTeller struct {
	fakeAgent
	max int
}

func (fakeTeller) Tells(spec.Event) bool                            { return true }
func (fakeTeller) TellReply(_ spec.Event, s string) ([]byte, error) { return []byte(s), nil }
func (f fakeTeller) ContextMax() int                                { return f.max }

func TestTellAroundOversizedRoster(t *testing.T) {
	t.Parallel()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	ctx := context.Background()

	var peers []peer
	for i := range 20 {
		peers = append(peers, peer{name: fmt.Sprintf("agent-%02d", i), repo: "proj-a"})
	}
	wantKey := spec.PromptKey(rosterText(peers))

	newEnv := func(pane string, reply, logs *bytes.Buffer) *Env {
		return &Env{
			Tmux:  s.Client,
			Pane:  pane,
			Reply: func(b []byte) { reply.Write(b) },
			Log:   func(format string, args ...any) { fmt.Fprintf(logs, format+"\n", args...) },
		}
	}

	t.Run("shortens oversized list and records optRoster", func(t *testing.T) {
		pane := s.MustTmux(t, "new-window", "-d", "-P", "-F", "#{pane_id}")
		maxLen := len(rosterHead) + 3*len(peerLine(peers[0])) + len(fmt.Sprintf(rosterMore, len(peers)-3))
		teller := fakeTeller{max: maxLen}

		var reply, logs bytes.Buffer
		e := newEnv(pane, &reply, &logs)
		ar := around{ok: true, ownName: "own", peers: peers}
		if err := e.tellAround(ctx, teller, spec.Event{Submitted: true, Prompt: "hi"}, ar); err != nil {
			t.Fatalf("first tellAround: %v", err)
		}
		if reply.Len() == 0 || reply.Len() > maxLen {
			t.Fatalf("reply len = %d, want in (0, %d]", reply.Len(), maxLen)
		}
		if !strings.Contains(reply.String(), "`agent-00`") || !strings.Contains(reply.String(), "more") {
			t.Errorf("reply = %q, want shortened roster", reply.String())
		}
		if logs.Len() != 0 {
			t.Errorf("unexpected logs: %q", logs.String())
		}
		gotKey := s.Display(t, pane, "#{"+optRoster+"}")
		if gotKey != wantKey {
			t.Fatalf("optRoster = %q, want %q", gotKey, wantKey)
		}

		// Second eligible hook with the same peers sends and logs nothing.
		reply.Reset()
		logs.Reset()
		e2 := newEnv(pane, &reply, &logs)
		ar.roster = gotKey
		if err := e2.tellAround(ctx, teller, spec.Event{ToolEnd: true}, ar); err != nil {
			t.Fatalf("second tellAround: %v", err)
		}
		if reply.Len() != 0 || logs.Len() != 0 {
			t.Errorf("second hook reply=%q logs=%q, want both empty", reply.String(), logs.String())
		}
	})

	t.Run("records optRoster when even header exceeds ContextMax", func(t *testing.T) {
		pane := s.MustTmux(t, "new-window", "-d", "-P", "-F", "#{pane_id}")
		teller := fakeTeller{max: 50}

		var reply, logs bytes.Buffer
		e := newEnv(pane, &reply, &logs)
		ar := around{ok: true, ownName: "own", peers: peers}
		if err := e.tellAround(ctx, teller, spec.Event{Submitted: true, Prompt: "hi"}, ar); err != nil {
			t.Fatalf("first tellAround: %v", err)
		}
		if reply.Len() != 0 {
			t.Errorf("reply = %q, want empty", reply.String())
		}
		if !strings.Contains(logs.String(), "more than the agent takes from a hook") {
			t.Errorf("logs = %q, want oversized warning", logs.String())
		}
		gotKey := s.Display(t, pane, "#{"+optRoster+"}")
		if gotKey != wantKey {
			t.Fatalf("optRoster = %q, want %q", gotKey, wantKey)
		}

		// Second eligible hook does not retry or log again.
		reply.Reset()
		logs.Reset()
		e2 := newEnv(pane, &reply, &logs)
		ar.roster = gotKey
		if err := e2.tellAround(ctx, teller, spec.Event{ToolEnd: true}, ar); err != nil {
			t.Fatalf("second tellAround: %v", err)
		}
		if reply.Len() != 0 || logs.Len() != 0 {
			t.Errorf("second hook reply=%q logs=%q, want both empty", reply.String(), logs.String())
		}
	})

	t.Run("many idle entries send roster and only fitting idle lines", func(t *testing.T) {
		pane := s.MustTmux(t, "new-window", "-d", "-P", "-F", "#{pane_id}")
		shortPeers := peers[:3]
		shortKey := spec.PromptKey(rosterText(shortPeers))
		var idle []idleOwned
		for i := range 10 {
			idle = append(idle, idleOwned{
				name:  fmt.Sprintf("kid-%02d", i),
				pane:  fmt.Sprintf("%%%d", 10+i),
				since: 1000,
			})
		}
		now := int64(2000)
		// Fit the full 3-peer roster plus exactly 2 idle lines; all 10 idle
		// lines together far exceed maxLen and leave negative budget for roster.
		sampleIdle := idleLine(idle[0], now)
		maxLen := len(rosterText(shortPeers)) + 2 + len(sampleIdle) + 2 + len(sampleIdle)
		teller := fakeTeller{max: maxLen}

		var reply, logs bytes.Buffer
		e := newEnv(pane, &reply, &logs)
		ar := around{ok: true, ownName: "own", peers: shortPeers, idle: idle, now: now}
		if err := e.tellAround(ctx, teller, spec.Event{Submitted: true, Prompt: "hi"}, ar); err != nil {
			t.Fatalf("first tellAround: %v", err)
		}
		if reply.Len() == 0 || reply.Len() > maxLen {
			t.Fatalf("first reply len = %d, want in (0, %d]", reply.Len(), maxLen)
		}
		if logs.Len() != 0 {
			t.Errorf("first hook unexpected logs: %q", logs.String())
		}
		if !strings.Contains(reply.String(), "`agent-00`") {
			t.Errorf("first reply missing roster: %q", reply.String())
		}
		if !strings.Contains(reply.String(), "`kid-00`") || !strings.Contains(reply.String(), "`kid-01`") || strings.Contains(reply.String(), "`kid-02`") {
			t.Errorf("first reply idle lines mismatch: %q", reply.String())
		}
		gotKey := s.Display(t, pane, "#{"+optRoster+"}")
		if gotKey != shortKey {
			t.Fatalf("optRoster = %q, want %q", gotKey, shortKey)
		}
		gotNudged := strings.Fields(s.Display(t, pane, "#{"+optNudged+"}"))
		wantFirst := []string{idle[0].key(), idle[1].key()}
		if !slices.Equal(gotNudged, wantFirst) {
			t.Fatalf("optNudged = %v, want %v", gotNudged, wantFirst)
		}

		// Subsequent hooks deliver remaining idle lines in batches without logging.
		ar.roster = gotKey
		ar.nudged = strings.Join(gotNudged, " ")
		for step := 0; len(gotNudged) < len(idle) && step < len(idle); step++ {
			reply.Reset()
			logs.Reset()
			en := newEnv(pane, &reply, &logs)
			if err := en.tellAround(ctx, teller, spec.Event{ToolEnd: true}, ar); err != nil {
				t.Fatalf("hook %d tellAround: %v", step+2, err)
			}
			if reply.Len() == 0 || reply.Len() > maxLen {
				t.Fatalf("hook %d reply len = %d, want in (0, %d]", step+2, reply.Len(), maxLen)
			}
			if logs.Len() != 0 {
				t.Errorf("hook %d unexpected logs: %q", step+2, logs.String())
			}
			if strings.Contains(reply.String(), "`agent-00`") {
				t.Errorf("hook %d re-sent roster: %q", step+2, reply.String())
			}
			gotNudged = strings.Fields(s.Display(t, pane, "#{"+optNudged+"}"))
			ar.nudged = strings.Join(gotNudged, " ")
		}
		if len(gotNudged) != len(idle) {
			t.Fatalf("final optNudged count = %d, want %d", len(gotNudged), len(idle))
		}

		// Once all idle lines are sent, another hook sends and logs nothing.
		reply.Reset()
		logs.Reset()
		eLast := newEnv(pane, &reply, &logs)
		if err := eLast.tellAround(ctx, teller, spec.Event{ToolEnd: true}, ar); err != nil {
			t.Fatalf("final tellAround: %v", err)
		}
		if reply.Len() != 0 || logs.Len() != 0 {
			t.Errorf("final hook reply=%q logs=%q, want both empty", reply.String(), logs.String())
		}
	})

	t.Run("full roster is not shortened to squeeze in idle lines", func(t *testing.T) {
		pane := s.MustTmux(t, "new-window", "-d", "-P", "-F", "#{pane_id}")
		rosterPeers := append([]peer{{name: "boss", repo: "proj-a", mark: markOwner}}, peers[:9]...)
		fullRoster := rosterText(rosterPeers)
		fullKey := spec.PromptKey(fullRoster)
		now := int64(2000)
		idle := []idleOwned{
			{name: "kid-00", pane: "%10", since: 1000},
			{name: "kid-01", pane: "%11", since: 1000},
		}
		idle0 := idleLine(idle[0], now)
		idle1 := idleLine(idle[1], now)
		// Full roster fits alone (and with idle0), but not with both idle lines;
		// shortening the roster would have left enough room for both idle lines.
		maxLen := len(fullRoster) + 2 + len(idle0)
		if len(rosterHead)+len(fmt.Sprintf(rosterMore, len(rosterPeers)))+2+len(idle0)+2+len(idle1) > maxLen {
			t.Fatalf("test setup error: shortened roster + both idle lines should fit in %d", maxLen)
		}
		teller := fakeTeller{max: maxLen}

		var reply, logs bytes.Buffer
		e := newEnv(pane, &reply, &logs)
		ar := around{ok: true, ownName: "own", peers: rosterPeers, idle: idle, now: now}
		if err := e.tellAround(ctx, teller, spec.Event{Submitted: true, Prompt: "hi"}, ar); err != nil {
			t.Fatalf("first tellAround: %v", err)
		}
		if logs.Len() != 0 {
			t.Errorf("first hook unexpected logs: %q", logs.String())
		}
		wantFirstReply := fullRoster + "\n\n" + idle0
		if reply.String() != wantFirstReply {
			t.Fatalf("first reply =\n%s\nwant:\n%s", reply.String(), wantFirstReply)
		}
		if gotKey := s.Display(t, pane, "#{"+optRoster+"}"); gotKey != fullKey {
			t.Fatalf("optRoster = %q, want %q", gotKey, fullKey)
		}
		gotNudged := strings.Fields(s.Display(t, pane, "#{"+optNudged+"}"))
		if !slices.Equal(gotNudged, []string{idle[0].key()}) {
			t.Fatalf("first optNudged = %v, want [%s]", gotNudged, idle[0].key())
		}

		// Remaining idle line arrives at the next hook.
		reply.Reset()
		logs.Reset()
		ar.roster = fullKey
		ar.nudged = strings.Join(gotNudged, " ")
		e2 := newEnv(pane, &reply, &logs)
		if err := e2.tellAround(ctx, teller, spec.Event{ToolEnd: true}, ar); err != nil {
			t.Fatalf("second tellAround: %v", err)
		}
		if logs.Len() != 0 {
			t.Errorf("second hook unexpected logs: %q", logs.String())
		}
		if reply.String() != idle1 {
			t.Fatalf("second reply = %q, want %q", reply.String(), idle1)
		}
		gotNudged = strings.Fields(s.Display(t, pane, "#{"+optNudged+"}"))
		wantAllNudged := []string{idle[0].key(), idle[1].key()}
		if !slices.Equal(gotNudged, wantAllNudged) {
			t.Fatalf("second optNudged = %v, want %v", gotNudged, wantAllNudged)
		}
	})
}
