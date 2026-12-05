package tools

import (
	"os"
	"path/filepath"
	"strings"

	udiff "github.com/aymanbagabas/go-udiff"
)

// changeReasonDescription is the schema text for the reason edit and write must
// carry. The diff already shows what changed, so the reason is about why.
const changeReasonDescription = "One sentence on why this change is needed. The user sees it in the approval prompt, " +
	"so explain the purpose; do not restate what the diff shows."

// fileChange is a planned workspace mutation (shared by edit/write Run and Preview).
type fileChange struct {
	abs, rel, before, after string
}

func applyFileChange(c fileChange) error {
	if err := os.MkdirAll(filepath.Dir(c.abs), 0o755); err != nil {
		return err
	}
	return os.WriteFile(c.abs, []byte(c.after), 0o644)
}

// diffPreview returns a unified diff for a planned change, or fallback on error.
func diffPreview(chg fileChange, err error, fallback string) string {
	if err != nil {
		return fallback
	}
	return unifiedDiff(chg.rel, chg.before, chg.after)
}

// unifiedDiff returns a unified diff for before→after, or "" if identical.
// path is used in ---/+++ headers. Edit/write results skip limitToolOutput so
// the full patch reaches the UI and model.
func unifiedDiff(path, before, after string) string {
	return strings.TrimSuffix(udiff.Unified(path, path, before, after), "\n")
}
