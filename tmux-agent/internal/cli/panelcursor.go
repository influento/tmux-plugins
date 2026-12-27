package cli

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"time"

	"github.com/influento/tmux-plugins/internal/lockfile"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
)

// giveUpTimeout bounds a go's wait for the lock once its own time is over:
// the lock is held for a few file calls only.
const giveUpTimeout = time.Second

// panelCursor is the files a panel's keys, its go in the background and
// place agree through on the row the client is on its way to. A row in want
// that is not in gone is on its way.
//
// lock keeps want and gone a pair for all but the keys, which write want
// from fzf's shell without it (ui.noteAndGo). So whoever has the lock can
// still find another row in want at its next read.
type panelCursor struct {
	want  string // the key of the row noted last
	gone  string // the key of the row a go is done with: taken, or given up on
	going string // a folder, there while a go runs
	open  string // the key of the row a move or place asked open last
}

// panelCursor is the cursor's files of the panel in pane; the zero value
// outside tmux.
func (a *app) panelCursor(pane string) panelCursor {
	if a.panelSocket(pane, "") == "" {
		return panelCursor{}
	}
	return panelCursor{
		want:  a.panelSocket(pane, ".want"),
		gone:  a.panelSocket(pane, ".gone"),
		going: a.panelSocket(pane, ".going"),
		open:  a.panelSocket(pane, ".open"),
	}
}

func (c panelCursor) none() bool { return c == panelCursor{} }

// reset removes what an older panel in the pane left.
func (c panelCursor) reset() error {
	if c.none() {
		return nil
	}
	for _, f := range []string{c.want, c.going, c.open, c.gone} {
		if err := removeIfThere(f); err != nil {
			return err
		}
	}
	return nil
}

func (c panelCursor) lock(ctx context.Context) (unlock func(), err error) {
	return lockfile.Lock(ctx, c.want+".lock")
}

// wanted is the key in want; "" for none, or a key's write under way, which
// the next look sees.
func (c panelCursor) wanted() string { return readKey(c.want) }

// noted are the keys in want and gone. It takes no lock, so it reads want
// first: a go that ends in between has switched the client to the row then
// in gone.
func (c panelCursor) noted() (want, gone string) {
	if want = c.wanted(); want != "" {
		gone = readKey(c.gone)
	}
	return want, gone
}

// take is the row on its way, for a go to take the client to; "" for none.
// saw is what it read in want.
//
// A row in gone is done: place notes the client's own row in both files, and
// a client moved on since must stay where it went. take removes gone: a key
// back to the row in it, pressed during the go, is a move on its way, not
// one done.
func (c panelCursor) take(ctx context.Context) (key, saw string, err error) {
	unlock, err := c.lock(ctx)
	if err != nil {
		return "", "", err
	}
	defer unlock()
	done := readKey(c.gone)
	if saw = c.wanted(); saw == "" || saw == done {
		return "", saw, nil
	}
	if attention.NoPlace(saw) {
		// A detached box or a schedule has no live pane to switch to on
		// cursor move; mark it done so place keeps the cursor on it.
		return "", saw, writeFileAtomic(c.gone, []byte(saw))
	}
	_ = os.Remove(c.gone)
	if saw = c.wanted(); saw == "" || saw == done { // a key meanwhile, back to the row done
		return "", saw, writeFileAtomic(c.gone, []byte(done))
	}
	return saw, saw, nil
}

// giveUp notes the row in want as done, also once ctx has ended.
func (c panelCursor) giveUp(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), giveUpTimeout)
	defer cancel()
	unlock, err := c.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	return writeFileAtomic(c.gone, []byte(c.wanted()))
}

// arrived notes that the client is at the row key, unless want names another
// row by now: a key's is still on its way, and one place noted is in gone
// already.
func (c panelCursor) arrived(ctx context.Context, key string) (noted bool, err error) {
	unlock, err := c.lock(ctx)
	if err != nil {
		return false, err
	}
	defer unlock()
	if c.wanted() != key {
		return false, nil
	}
	return true, writeFileAtomic(c.gone, []byte(key))
}

// head notes that the client is on its way to the row key.
func (c panelCursor) head(ctx context.Context, key string) error {
	unlock, err := c.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	err = writeFileAtomic(c.want, []byte(key))
	_ = os.Remove(c.gone)
	return err
}

// placed notes key as the row place put the cursor on, where the client is,
// unless head noted another since place read was in want: that one stays, and
// is returned.
func (c panelCursor) placed(ctx context.Context, was, key string) (now string, err error) {
	unlock, err := c.lock(ctx)
	if err != nil {
		return key, err
	}
	defer unlock()
	if w := c.wanted(); w != "" && w != was {
		return w, nil
	}
	return key, errors.Join(writeFileAtomic(c.want, []byte(key)), writeFileAtomic(c.gone, []byte(key)))
}

// running reports whether a go runs. One about to end removes going a moment
// before it looks at want once more, so only noted tells that a row is done.
func (c panelCursor) running() bool {
	_, err := os.Stat(c.going)
	return err == nil
}

// start makes going, as a key does before it starts a go; false when another
// go has it.
func (c panelCursor) start() bool { return os.Mkdir(c.going, 0o700) == nil }

// stop removes going. A key that found it there noted its row before and
// started no go, so the go looks at want once more after it.
func (c panelCursor) stop() error { return removeIfThere(c.going) }

// askedOpen is the key in open; "" for none, or a move's write under way.
func (c panelCursor) askedOpen() string { return readKey(c.open) }

// askOpen notes key as the row to open, before the reload that opens it.
func (c panelCursor) askOpen(key string) error {
	if c.none() {
		return nil
	}
	return writeFileAtomic(c.open, []byte(key))
}

// readKey is the key in the file path; "" for no such file.
func readKey(path string) string {
	data, _ := os.ReadFile(path)
	return string(data)
}

func removeIfThere(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
