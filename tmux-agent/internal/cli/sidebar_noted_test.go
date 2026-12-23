package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/influento/tmux-plugins/tmux-agent/internal/sidebar"
)

// A move shows the rows of the last read, with its own row open, and the
// place at their result reads them again, once: a change whose reload the
// move's stopped shows then. Another width or view, a search and a key with
// no row read the rows at once. The commands run in the pane the panel opened
// from: its files are not those the panel's own reads write.
func TestMoveShowsNotedRows(t *testing.T) {
	t.Parallel()
	s, origin, panel := openPanel(t)
	width := s.Display(t, panel, "#{pane_width}")
	client := s.Display(t, panel, "#{"+sidebar.OptClient+"}")
	run := func(cols, view, query string, args ...string) string {
		t.Helper()
		cmd := s.Command(t, origin, "tmux-agent", args...)
		cmd.Env = append(cmd.Env, "FZF_COLUMNS="+cols, "FZF_HEADER_LABEL="+view, "FZF_QUERY="+query)
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("tmux-agent %v: %v", args, err)
		}
		return string(out)
	}
	read := func() { t.Helper(); run(width, "tree", "", "pick-rows", "--fzf") }
	// The noted rows get a name no read gives.
	listen := s.Display(t, panel, "#{"+sidebar.OptListen+"}")
	path := filepath.Join(filepath.Dir(listen), strings.Replace(filepath.Base(listen),
		"-"+strings.TrimPrefix(panel, "%")+".sock", "-"+strings.TrimPrefix(origin, "%")+".place", 1))
	mark := func() (key string) {
		t.Helper()
		read()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var n struct{ Rows []struct{ Key, Label string } }
		if err := json.Unmarshal(data, &n); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(strings.ReplaceAll(string(data), "w-one", "w-old")), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, r := range n.Rows {
			if r.Label == "" {
				return r.Key
			}
		}
		t.Fatal("no row to go to")
		return ""
	}
	w, err := strconv.Atoi(width)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, cols, view, query, key string
		noted                        bool
	}{
		{"a move", width, "tree", "", "", true},
		{"another width", strconv.Itoa(2 * w), "tree", "", "", false},
		{"another view", width, "state", "", "", false},
		{"a search", width, "tree", "w", "", false},
		{"no such row", width, "tree", "", "%999", false},
	} {
		k := mark()
		if tc.key != "" {
			k = tc.key
		}
		if got := strings.Contains(run(tc.cols, tc.view, tc.query, "pick-rows", "--fzf", "--open="+k), "w-old"); got != tc.noted {
			t.Errorf("%s: the noted rows %v, want %v", tc.name, got, tc.noted)
		}
	}

	again := func() bool {
		t.Helper()
		return strings.HasSuffix(strings.TrimSpace(run(width, "tree", "", "pick-key", "place", client)), "pick-rows --fzf)")
	}
	run(width, "tree", "", "pick-rows", "--fzf", "--open="+mark())
	if !again() {
		t.Error("place after noted rows reads no rows again")
	}
	read()
	if again() {
		t.Error("place after a read reads the rows again")
	}
}
