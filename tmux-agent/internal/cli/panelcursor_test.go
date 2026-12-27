package cli

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// What each step of a go, a wheel's move and place leaves in .want and .gone.
// A row in .want that is not in .gone is on its way; no step may lose one, or
// take the client back to a row that is done.
func TestPanelCursorSteps(t *testing.T) {
	t.Parallel()
	take := func(ctx context.Context, c panelCursor) (string, error) {
		key, _, err := c.take(ctx)
		return key, err
	}
	arrived := func(ctx context.Context, c panelCursor) (string, error) {
		noted, err := c.arrived(ctx, "@1")
		if noted {
			return "noted", err
		}
		return "", err
	}
	placed := func(ctx context.Context, c panelCursor) (string, error) { return c.placed(ctx, "@1", "@3") }
	head := func(ctx context.Context, c panelCursor) (string, error) { return "", c.head(ctx, "@1") }
	giveUp := func(ctx context.Context, c panelCursor) (string, error) {
		ctx, cancel := context.WithCancel(ctx)
		cancel()
		return "", c.giveUp(ctx)
	}
	for _, tc := range []struct {
		name                 string
		step                 func(context.Context, panelCursor) (string, error)
		want, gone           string
		result               string
		wantAfter, goneAfter string
	}{
		{name: "take with no row noted", step: take},
		{name: "take a row on its way", step: take, want: "@1", gone: "@2", result: "@1", wantAfter: "@1"},
		{name: "take a row that is done", step: take, want: "@1", gone: "@1", wantAfter: "@1", goneAfter: "@1"},
		{name: "arrive at the row", step: arrived, want: "@1", result: "noted", wantAfter: "@1", goneAfter: "@1"},
		{name: "arrive once place noted another", step: arrived, want: "@2", gone: "@2", wantAfter: "@2", goneAfter: "@2"},
		{name: "arrive once a key noted another", step: arrived, want: "@2", wantAfter: "@2"},
		{name: "place on the client's row", step: placed, want: "@1", gone: "@1", result: "@3", wantAfter: "@3", goneAfter: "@3"},
		{name: "place with no row noted", step: placed, result: "@3", wantAfter: "@3", goneAfter: "@3"},
		{name: "place once the wheel noted another", step: placed, want: "@2", result: "@2", wantAfter: "@2"},
		{name: "head back to the row done", step: head, want: "@2", gone: "@1", wantAfter: "@1"},
		{name: "give up after the go's time", step: giveUp, want: "@1", gone: "@2", wantAfter: "@1", goneAfter: "@1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			c := panelCursor{want: filepath.Join(dir, "want"), gone: filepath.Join(dir, "gone")}
			for path, key := range map[string]string{c.want: tc.want, c.gone: tc.gone} {
				if key == "" {
					continue
				}
				if err := os.WriteFile(path, []byte(key), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if got, err := tc.step(t.Context(), c); err != nil || got != tc.result {
				t.Errorf("result %q, %v, want %q", got, err, tc.result)
			}
			if want, gone := readKey(c.want), readKey(c.gone); want != tc.wantAfter || gone != tc.goneAfter {
				t.Errorf("after: want %q, gone %q; expected %q, %q", want, gone, tc.wantAfter, tc.goneAfter)
			}
		})
	}
}
