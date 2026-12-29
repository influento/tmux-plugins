package sidebar

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

// row is a line as tmux prints it for a format of fields.
func row(fields ...string) string { return strings.Join(fields, sep) }

func rows(lines ...string) string { return strings.Join(lines, "\n") }

func TestSplit(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		line string
		want []string
	}{
		{row("a", "b", "c"), []string{"a", "b", "c"}},
		{row("a"), []string{"a", "", ""}},
		{row("a", "b", "c", "d"), []string{"a", "b", row("c", "d")}},
	} {
		if got := split(tc.line, 3); !slices.Equal(got, tc.want) {
			t.Errorf("split(%q) = %q, want %q", tc.line, got, tc.want)
		}
	}
	if got := lines(""); got != nil {
		t.Errorf("no output is the lines %q", got)
	}
}

func TestParsePanels(t *testing.T) {
	t.Parallel()
	got := parsePanels(rows(
		row("%1", "", "@1", "proj-a", "1", ""),
		row("%8", "tty1", "@1", "proj-a", "0", "@1"),
		row("%8", "tty1", "@1", "proj-b", "0", "@1"), // the window is linked into proj-b
		row("%9", "tty2", "@2", "proj-b", "1", ""),
	))
	want := []panel{
		{pane: "%8", client: "tty1", window: "@1", session: "proj-a", went: "@1"},
		{pane: "%9", client: "tty2", window: "@2", session: "proj-b", active: true},
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
	if got := parsePanels(""); len(got) != 0 {
		t.Errorf("no output gives %+v", got)
	}
}

func TestParseClients(t *testing.T) {
	t.Parallel()
	got := parseClients(rows(
		row("tty1", "@1", "proj-a", "120", "31", "%1", "4"),
		row("tty2", "@2", "proj-b", "", "", "%2", "0"),
	))
	want := map[string]client{
		"tty1": {name: "tty1", window: "@1", session: "proj-a", width: 120, height: 31, pane: "%1", index: "4"},
		"tty2": {name: "tty2", window: "@2", session: "proj-b", pane: "%2", index: "0"},
	}
	if !maps.Equal(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestParseWindow(t *testing.T) {
	t.Parallel()
	got := parseWindow(row("@1", "proj-a", "{now}", "120", "30", "1", "{main}", "120 30", "marks", "%1", "%2"))
	want := window{
		id: "@1", session: "proj-a", layout: "{now}", width: 120, height: 30, zoomed: true,
		main: "{main}", size: "120 30", mark: "marks", active: "%1", last: "%2",
	}
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestParseWindowsBeside(t *testing.T) {
	t.Parallel()
	out := rows(row("@1", "1"), row("@5", "3"))
	for current, want := range map[string]int{"@1": 0, "@5": 1, "@9": 0} {
		ids, indexes, at := parseWindowsBeside(out, current)
		if !slices.Equal(ids, []string{"@1", "@5"}) || !slices.Equal(indexes, []string{"1", "3"}) || at != want {
			t.Errorf("on %s: %q %q at %d, want at %d", current, ids, indexes, at, want)
		}
	}
}

func TestParseWindowRows(t *testing.T) {
	t.Parallel()
	got := parseWindowRows(rows(row("@1", "proj-a", "1", "0"), row("@2", "proj-a", "0", "1")))
	want := []windowRow{{id: "@1", session: "proj-a", active: true}, {id: "@2", session: "proj-a", last: true}}
	if !slices.Equal(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestParseLivePanes(t *testing.T) {
	t.Parallel()
	got := parseLivePanes(rows(row("%1", "41", "", "/one", "10"), row("%2", "0", "top -d 1", "/two", "")))
	want := []livePane{{id: "%1", left: 41, cwd: "/one", pid: 10}, {id: "%2", start: "top -d 1", cwd: "/two"}}
	if !slices.Equal(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestParsePlace(t *testing.T) {
	t.Parallel()
	for out, want := range map[string]place{
		row("111", "40"): {inPlace: true, width: 40},
		row("110", "40"): {width: 40}, // a pane below it
		row("011", "55"): {width: 55},
	} {
		if got := parsePlace(out); got != want {
			t.Errorf("%q: %+v, want %+v", out, got, want)
		}
	}
}

func TestParseEvacPlace(t *testing.T) {
	t.Parallel()
	want := evacPlace{session: "proj-a", window: "@1", pane: "%1", panes: "2"}
	if got := parseEvacPlace(row("proj-a", "@1", "%1", "2")); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestParsePanelSockets(t *testing.T) {
	t.Parallel()
	got := parsePanelSockets(rows(
		row("", ""),
		row("tty1", "/run/one"),
		row("tty1", "/run/one"), // a linked window's panel
		row("tty2", ""),         // not listening yet
		row("tty3", "/run/three"),
	))
	if want := []panelSocket{{"tty1", "/run/one"}, {"tty3", "/run/three"}}; !slices.Equal(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestParseStatusLines(t *testing.T) {
	t.Parallel()
	for v, want := range map[string]int{"off": 0, "on": 1, "2": 2, "5": 5, "": 1, "other": 1} {
		if got := parseStatusLines(v); got != want {
			t.Errorf("%q: %d, want %d", v, got, want)
		}
	}
}
