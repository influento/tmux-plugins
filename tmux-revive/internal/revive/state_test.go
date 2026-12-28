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
