package attention

import (
	"maps"
	"strings"
	"testing"
)

func TestParseKillTarget(t *testing.T) {
	t.Parallel()
	for target, want := range map[string]killTarget{
		"=proj-a:":       {session: "proj-a", isSession: true},
		"$1:":            {session: "$1", isSession: true},
		"@1":             {wantWindow: "@1"},
		"$1:@2":          {wantWindow: "@2"},
		"=proj-a:3":      {},
		"%1":             {isPane: true, wantPane: "%1"},
		"$1:@2.%3":       {isPane: true, wantWindow: "@2", wantPane: "%3"},
		"=proj-a:%3":     {isPane: true, wantPane: "%3"},
		"=proj-a:3.1":    {isPane: true},
		"=proj-a:@2.%31": {isPane: true, wantWindow: "@2", wantPane: "%31"},
	} {
		if got, ok := parseKillTarget(target); !ok || got != want {
			t.Errorf("%q = %+v %v, want %+v", target, got, ok, want)
		}
	}
	for _, target := range []string{"", "%", "@", "proj-a", "=:1"} {
		if got, ok := parseKillTarget(target); ok {
			t.Errorf("%q = %+v, want refused", target, got)
		}
	}
}

func TestDecideKill(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name           string
		target         string
		windows, panes string // of the session and of the window
		want           killAct
	}{
		{"a window beside others", "$1:@2", "2", "1", killWindow},
		{"the last window, split", "$1:@2", "1", "2", killSession},
		{"a pane beside others", "$1:@2.%3", "1", "2", killPane},
		{"a window's last pane", "$1:@2.%3", "2", "1", killWindow},
		{"a session's last pane", "%3", "1", "1", killSession},
		{"a pane by index", "=proj-a:0.0", "2", "2", killPane},
		{"another window came back", "$1:@9", "2", "1", killNothing},
		{"another pane came back", "$1:@2.%9", "2", "2", killNothing},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			kt, ok := parseKillTarget(c.target)
			if !ok {
				t.Fatalf("target %q refused", c.target)
			}
			act, session := decideKill(kt, strings.Join([]string{"proj-a", "@2", "%3", c.windows, c.panes}, sep))
			if act != c.want || session != "proj-a" {
				t.Errorf("decideKill = %v %q, want %v proj-a", act, session, c.want)
			}
		})
	}
}

func TestNextJumpTarget(t *testing.T) {
	t.Parallel()
	rows := []Row{
		{Pane: "%1", Rank: NeedsYou.Rank()},
		{Pane: "%2", Rank: Done.Rank()},
		{Pane: "%3", Rank: Working.Rank()},
		{Pane: "%4", Rank: rankIdleAgent},
	}
	for _, c := range []struct {
		name string
		rows []Row
		here string
		want string
	}{
		{"from elsewhere", rows, "%3", "%1"},
		{"from outside a client", rows, "", "%1"},
		{"walks on", rows, "%1", "%2"},
		{"wraps", rows, "%2", "%1"},
		{"the only one is here", rows[1:], "%2", "%2"},
		{"none", rows[2:], "%3", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if got := nextJumpTarget(c.rows, c.here); got != c.want {
				t.Errorf("nextJumpTarget = %q, want %q", got, c.want)
			}
		})
	}
}

func TestParseFocusedSessions(t *testing.T) {
	t.Parallel()
	got := parseFocusedSessions(strings.Join([]string{
		"$1" + sep + "attached,focused,UTF-8", "$2" + sep + "attached,UTF-8", "$3" + sep + "unfocused", "$4" + sep,
	}, "\n"))
	if want := map[string]bool{"$1": true}; !maps.Equal(got, want) {
		t.Errorf("focused = %v, want %v", got, want)
	}
}

func TestFormatNotification(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name        string
		state       State
		failed      bool
		reason      string
		title, body string // "": none
	}{
		{"needs you", NeedsYou, false, "Bash(make)", "w-a needs you", "Bash(make)"},
		{"needs you, no reason", NeedsYou, false, "", "w-a needs you", "waiting for a decision"},
		{"done", Done, false, "3 files", "w-a is done", "3 files"},
		{"done, no reason", Done, false, "", "w-a is done", "turn ended"},
		{"failed", Done, true, FailedPrefix + "exit 3", "w-a failed", "exit 3"},
		{"failed, no reason", Done, true, "", "w-a failed", "no reason given"},
		{"working", Working, false, "r", "", ""},
		{"idle", Idle, false, "r", "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			title, body, ok := formatNotification("w-a", c.state, c.failed, c.reason)
			if title != c.title || body != c.body || ok != (c.title != "") {
				t.Errorf("formatNotification = %q %q %v, want %q %q", title, body, ok, c.title, c.body)
			}
		})
	}
}
