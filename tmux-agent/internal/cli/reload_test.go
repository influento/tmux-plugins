package cli

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

// Changes that come faster than a read of the rows do not stop it: each
// reload runs to its end, and one more shows what changed meanwhile.
func TestReloadLoop(t *testing.T) {
	const read = 25 * time.Millisecond // from a reload to the end of its read
	ms := func(ns ...int) (ds []time.Duration) {
		for _, n := range ns {
			ds = append(ds, time.Duration(n)*time.Millisecond)
		}
		return ds
	}
	for _, tc := range []struct {
		name string
		asks []time.Duration
		lost bool // the reads tell no end
		want []time.Duration
	}{
		{name: "one", asks: ms(0), want: ms(0)},
		{name: "a burst", asks: ms(0, 10, 20, 30, 38), want: ms(0, 40)},
		{name: "one more after a reload", asks: ms(0, 41), want: ms(0, 41)},
		{name: "a stopped read", asks: ms(0, 10), lost: true, want: ms(0, 150)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				asks, ticks := make(chan string, 1), make(chan string, 1)
				begin := time.Now()
				var got []time.Duration
				go reloadLoop(ctx, asks, ticks, 0, func() {
					got = append(got, time.Since(begin))
					if !tc.lost {
						time.AfterFunc(read, func() { ticks <- "0" })
					}
				})
				for _, at := range tc.asks {
					time.Sleep(time.Until(begin.Add(at)))
					asks <- ""
					synctest.Wait()
				}
				time.Sleep(time.Second)
				synctest.Wait()
				if !slices.Equal(got, tc.want) {
					t.Errorf("reloads at %v, want %v", got, tc.want)
				}
			})
		})
	}
}

// A time that a read told reloads by itself, a moment past the second.
func TestReloadLoopDue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var got []time.Time
		due := time.Now().Add(3 * time.Second).Truncate(time.Second)
		go reloadLoop(ctx, nil, nil, due.Unix(), func() { got = append(got, time.Now()) })
		time.Sleep(10 * time.Second)
		synctest.Wait()
		if len(got) != 1 || got[0].Before(due) || got[0].After(due.Add(time.Second)) {
			t.Errorf("reloads at %v, want one at %v", got, due)
		}
	})
}

// A reloader that cannot listen on its second socket leaves no first one.
func TestReloaderPartialStart(t *testing.T) {
	t.Parallel()
	dir, err := os.MkdirTemp("", "ta") // t.TempDir can be too long for a socket's path
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	env := map[string]string{"XDG_RUNTIME_DIR": dir, "TMUX": "/none,1,0"}
	a := newApp(io.Discard, io.Discard, func(k string) string { return env[k] })
	// A folder that is not empty cannot make way for the socket.
	if err := os.MkdirAll(filepath.Join(a.panelSocket("%1", tickKind), "in-the-way"), 0o700); err != nil {
		t.Fatal(err)
	}
	stop, err := a.reloader(t.Context(), "%1", a.panelSocket("%1", ".sock"), 0)
	if err == nil {
		stop()
		t.Fatal("the reloader started with no tick socket")
	}
	ask := a.panelSocket("%1", askKind)
	if _, err := os.Lstat(ask); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%s is left behind (lstat: %v)", ask, err)
	}
}
