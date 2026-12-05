package tools

import (
	"fmt"
	"os"
	"strings"
)

// resolveSearchPath resolves an optional tool path arg under root, returning
// the absolute path and the relative target arg for rg ("" means search from root).
func resolveSearchPath(root, path string) (abs, target string, err error) {
	if strings.TrimSpace(path) == "" {
		return root, "", nil
	}
	abs, rel, err := resolveConfinedPath(root, path)
	if err != nil {
		return "", "", err
	}
	if rel == "." {
		return abs, "", nil
	}
	return abs, rel, nil
}

// resolveSearchDir is resolveSearchPath plus a directory check when path is set
// (glob scopes to directories only; grep may target a single file).
func resolveSearchDir(root, path string) (string, error) {
	abs, target, err := resolveSearchPath(root, path)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(path) == "" {
		return target, nil
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%q is not a directory", path)
	}
	return target, nil
}
