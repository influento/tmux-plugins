package handoff

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/internal/files"
)

// What a handoff may copy from the session's own folder.
const (
	copyFileMax  = 1 << 20
	copyTotalMax = 8 << 20
)

// copyDraft copies the draft src to dst, a regular file or a folder, and
// returns the size copied. A folder is kept whole or not at all: one that
// holds anything but folders and regular files, or does not fit, leaves no
// copy, and its error names the path inside it.
func copyDraft(src, dst string, room int64) (int64, error) {
	st, err := os.Lstat(src)
	if err != nil {
		return 0, err
	}
	if !st.IsDir() {
		return copyRegular(src, dst, room)
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dst), ".copy-")
	if err != nil {
		return 0, err
	}
	size, err := copyTree(src, tmp, room)
	if err == nil {
		err = os.RemoveAll(dst) // an earlier try's copy
	}
	if err == nil {
		err = os.Rename(tmp, dst)
	}
	if err != nil {
		_ = os.RemoveAll(tmp) // the error to tell is err
		return 0, err
	}
	return size, nil
}

// copyTree copies the folder src into the folder dst, a regular file at a
// time, up to room in all.
func copyTree(src, dst string, room int64) (int64, error) {
	var size int64
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		rel, _ := filepath.Rel(src, path) // path is below src
		if err == nil {
			to := filepath.Join(dst, rel)
			switch {
			case rel == ".": // dst is made
			case d.IsDir():
				err = os.Mkdir(to, 0o700)
			default:
				var n int64
				n, err = copyRegular(path, to, room-size)
				size += n
			}
		}
		if err != nil {
			return fmt.Errorf("%s: %w", rel, withoutPath(err))
		}
		return nil
	})
	return size, err
}

// withoutPath is err without the path a *fs.PathError adds, for a reason
// told after the path.
func withoutPath(err error) error {
	if pe, ok := errors.AsType[*fs.PathError](err); ok {
		return pe.Err
	}
	return err
}

// copyRegular copies the regular file src (no link) to dst, up to
// copyFileMax and room, and returns its size.
func copyRegular(src, dst string, room int64) (int64, error) {
	in, err := os.OpenFile(src, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return 0, err
	}
	defer func() { _ = in.Close() }() // read only
	st, err := in.Stat()
	switch {
	case err != nil:
		return 0, err
	case !st.Mode().IsRegular():
		return 0, errors.New("not a regular file")
	case st.Size() > copyFileMax:
		return 0, fmt.Errorf("%d bytes, over %d", st.Size(), copyFileMax)
	case st.Size() > room:
		return 0, errors.New("over the total")
	}
	// A file that grows after Stat gives more than Stat told.
	limit := min(copyFileMax, room)
	data, err := io.ReadAll(io.LimitReader(in, limit+1))
	switch {
	case err != nil:
		return 0, err
	case int64(len(data)) > limit:
		return 0, errors.New("grew while it was copied")
	}
	return int64(len(data)), files.Write(dst, data)
}
