package ui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/influento/tmux-plugins/internal/shell"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
)

// fillFields puts the fields of a row's line in cmd, as fzf does.
func fillFields(cmd, line string) string {
	for i, f := range strings.Split(line, "\t") {
		n := strconv.Itoa(i + 1)
		cmd = strings.NewReplacer("{"+n+"}", shell.Quote(f), "{s"+n+"}", shell.Quote(f)).Replace(cmd)
	}
	return cmd
}

func TestFieldsNameTheirColumns(t *testing.T) {
	line := PickLines([]attention.PickRow{
		{Target: "=proj-a:1", Key: "%1"},
		{Target: "=proj-a:2", Key: "%2", Kill: "kill-2", Give: "give-2"},
		{Label: "proj-b", Target: "=proj-b:"},
		{Target: "=proj-b:3", Key: "%3"},
	}, "a query")[1]
	for _, c := range []struct{ field, want string }{
		{fieldLabel, ""},
		{fieldTarget, "=proj-a:2"},
		{fieldKill, "kill-2"},
		{fieldGive, "give-2"},
		{fieldUp, "up"},
		{fieldUpKey, "%1"},
		{fieldDown, "down+down"},
		{fieldDownKey, "%3"},
		{fieldKey, "%2"},
		{fieldQuery, "a query"},
	} {
		if got := fillFields(c.field, line); got != shell.Quote(c.want) {
			t.Errorf("%s: %s, want %q", c.field, got, c.want)
		}
	}
}

// An arrow prints its step past the labels, and notes the row it lands on
// for the go that is under way.
func TestArrowNotesTheRowItLandsOn(t *testing.T) {
	dir := t.TempDir()
	want, going := filepath.Join(dir, "it's want"), filepath.Join(dir, "going")
	if err := os.Mkdir(going, 0o700); err != nil {
		t.Fatal(err)
	}
	nav := newNavigation(PickOptions{Self: "/nonexistent", Client: "client-a", Want: want, Going: going})
	line := PickLines([]attention.PickRow{
		{Target: "=proj-a:1", Key: "%1"},
		{Target: "=proj-a:2", Key: "%2"},
		{Label: "proj-b", Target: "=proj-b:"},
		{Target: "=proj-b:3", Key: "%3"},
	}, "")[1]
	for _, c := range []struct{ name, action, step, key string }{
		{"up", nav.up, "up", "%1"},
		{"down", nav.down, "down+down", "%3"},
	} {
		cmd, ok := strings.CutPrefix(c.action, "transform(")
		if !ok {
			t.Fatalf("%s: no transform: %s", c.name, c.action)
		}
		out, err := exec.CommandContext(t.Context(), "sh", "-c", fillFields(strings.TrimSuffix(cmd, ")"), line)).Output()
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := strings.TrimSpace(string(out)); got != c.step {
			t.Errorf("%s: action %q, want %q", c.name, got, c.step)
		}
		noted, err := os.ReadFile(want)
		if err != nil {
			t.Fatal(err)
		}
		if string(noted) != c.key {
			t.Errorf("%s: noted %q, want %q", c.name, noted, c.key)
		}
	}
}
