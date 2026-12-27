package agent

import (
	"slices"
	"strings"
	"testing"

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
