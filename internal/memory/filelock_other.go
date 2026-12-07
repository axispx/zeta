//go:build !unix

package memory

import (
	"fmt"
	"os"
)

func withDirLock(dir string, fn func() error) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("memory dir: %w", err)
	}
	return fn()
}

func tryDreamLock(dir string) (unlock func(), ok bool) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, false
	}
	return func() {}, true
}
