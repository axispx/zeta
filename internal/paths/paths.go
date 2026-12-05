// Package paths resolves where zeta keeps its data (ZETA_HOME, default ~/.zeta).
package paths

import (
	"os"
	"path/filepath"
)

// Home returns the zeta data directory: $ZETA_HOME, or ~/.zeta.
func Home() string {
	if env := os.Getenv("ZETA_HOME"); env != "" {
		return env
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".zeta")
}

// EnsureHome creates the zeta home directory if needed.
func EnsureHome() error {
	dir := Home()
	if dir == "" {
		return os.ErrNotExist
	}
	return os.MkdirAll(dir, 0o700)
}

// WriteFileAtomic writes data to path via a sibling .tmp file and rename,
// cleaning up the temp file on rename failure.
func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
