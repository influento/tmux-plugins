package revive

import (
	"testing"

	"github.com/influento/tmux-plugins/internal/layout"
)

func TestWithoutSkipped(t *testing.T) {
	t.Parallel()

	twoPaneLayout := `{"V":1,"L":{"t":"h","w":80,"h":24,"x":0,"y":0,"c":[{"t":"p","w":20,"h":24,"x":0,"y":0,"i":0,"I":"%1"},{"t":"p","w":59,"h":24,"x":21,"y":0,"i":1,"I":"%2"}]}}`

	t.Run("strips skipped pane and scales layout", func(t *testing.T) {
		t.Parallel()
		panes := []livePane{
			{window: "@1", pane: "%1", layout: twoPaneLayout, width: 80, height: 24, skip: true},
			{window: "@1", pane: "%2", layout: twoPaneLayout, width: 80, height: 24},
		}
		got := withoutSkipped(panes)
		if len(got) != 1 || got[0].pane != "%2" {
			t.Fatalf("kept = %+v, want only %%2", got)
		}
		l, err := layout.Parse(got[0].layout)
		if err != nil {
			t.Fatalf("layout.Parse(%q): %v", got[0].layout, err)
		}
		if ids := l.Panes(); len(ids) != 1 || ids[0] != "%2" {
			t.Errorf("layout panes = %v, want [%%2]", ids)
		}
		if l.Root.W != 80 || l.Root.H != 24 {
			t.Errorf("layout size = %dx%d, want 80x24", l.Root.W, l.Root.H)
		}
	})

	t.Run("drops unparseable layout", func(t *testing.T) {
		t.Parallel()
		panes := []livePane{
			{window: "@1", pane: "%1", layout: "not-json", width: 80, height: 24, skip: true},
			{window: "@1", pane: "%2", layout: "not-json", width: 80, height: 24},
		}
		got := withoutSkipped(panes)
		if len(got) != 1 || got[0].pane != "%2" {
			t.Fatalf("kept = %+v, want only %%2", got)
		}
		if got[0].layout != "" {
			t.Errorf("layout = %q, want empty string", got[0].layout)
		}
	})

	t.Run("no skipped panes leaves input untouched", func(t *testing.T) {
		t.Parallel()
		panes := []livePane{
			{window: "@1", pane: "%2", layout: "not-json", width: 80, height: 24},
		}
		got := withoutSkipped(panes)
		if len(got) != 1 || got[0].layout != "not-json" {
			t.Fatalf("kept = %+v, want unchanged", got)
		}
	})
}

func TestBuildOmitsLinkOnlySession(t *testing.T) {
	t.Parallel()
	panes := []livePane{
		{session: "proj-a", lastAttached: 10, window: "@1", winIndex: 0, windowID: "w1", pane: "%1", paneID: "p1"},
		{session: "proj-a", lastAttached: 10, window: "@2", winIndex: 1, windowID: "w2", pane: "%2", paneID: "p2"},
		// Grouped session sharing all windows with proj-a: must not be stored empty.
		{session: "proj-g", lastAttached: 20, window: "@1", winIndex: 0, windowID: "w1", pane: "%1", paneID: "p1"},
		{session: "proj-g", lastAttached: 20, window: "@2", winIndex: 1, windowID: "w2", pane: "%2", paneID: "p2"},
	}
	snap := build(panes, nil)
	if len(snap.Sessions) != 1 || snap.Sessions[0].Name != "proj-a" {
		t.Fatalf("sessions = %+v, want only proj-a", snap.Sessions)
	}
	if got := snap.LastUsed(func(string) bool { return true }); got != "proj-a" {
		t.Errorf("LastUsed = %q, want proj-a", got)
	}
}

func TestBuildSkipsLinkedWindowInLaterSession(t *testing.T) {
	t.Parallel()
	panes := []livePane{
		{session: "proj-a", lastAttached: 10, window: "@1", winIndex: 0, windowID: "w1", pane: "%1", paneID: "p1"},
		// proj-b has its own window first, then a window already saved under proj-a.
		{session: "proj-b", lastAttached: 20, window: "@2", winIndex: 0, windowID: "w2", pane: "%2", paneID: "p2"},
		{session: "proj-b", lastAttached: 20, window: "@1", winIndex: 1, windowID: "w1", pane: "%1", paneID: "p1"},
	}
	snap := build(panes, nil)
	if len(snap.Sessions) != 2 || snap.Sessions[0].Name != "proj-a" || snap.Sessions[1].Name != "proj-b" {
		t.Fatalf("sessions = %+v, want [proj-a proj-b]", snap.Sessions)
	}
	s0, s1 := snap.Sessions[0], snap.Sessions[1]
	if len(s0.Windows) != 1 || s0.Windows[0].ID != "w1" || len(s0.Windows[0].Panes) != 1 || s0.Windows[0].Panes[0].ID != "p1" {
		t.Errorf("proj-a windows = %+v, want single window w1 with 1 pane (p1)", s0.Windows)
	}
	if len(s1.Windows) != 1 || s1.Windows[0].ID != "w2" || len(s1.Windows[0].Panes) != 1 || s1.Windows[0].Panes[0].ID != "p2" {
		t.Errorf("proj-b windows = %+v, want single window w2 with 1 pane (p2)", s1.Windows)
	}
}
