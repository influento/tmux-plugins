package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// expandHome reads a leading ~ as the home folder.
func expandHome(p, home string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		return home + p[1:]
	}
	return p
}

// writeFileAtomic replaces path with data: a reader sees the old file or
// the new one, never a part.
func writeFileAtomic(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}

// pane is the pane a command is about: the one given, else the caller's.
func (a *app) pane(given string) (string, error) {
	if given != "" {
		return given, nil
	}
	if p := a.getenv("TMUX_PANE"); p != "" {
		return p, nil
	}
	return "", errors.New("no pane: pass one, or run inside tmux")
}

// targetArg is pane for a command's optional TARGET argument. An empty one
// (a script's unset variable) is an error, as the caller's own session must
// not be cleared or compacted by mistake.
func (a *app) targetArg(args []string) (string, error) {
	if len(args) > 0 && args[0] == "" {
		return "", errors.New("the target is empty")
	}
	return a.pane(first(args))
}

func first(args []string) string {
	if len(args) == 0 {
		return ""
	}
	return args[0]
}
