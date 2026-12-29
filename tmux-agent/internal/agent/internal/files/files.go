// Package files keeps small private-file helpers shared by the agent
// and handoff packages.
package files

import (
	"errors"
	"os"
)

// PrivateDir makes dir, for the user alone.
func PrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.Chmod(dir, 0o700)
}

// Remove removes path, which may be gone already.
func Remove(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
