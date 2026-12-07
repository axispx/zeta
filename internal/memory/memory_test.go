package memory

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStoreSaveReadListDelete(t *testing.T) {
	t.Setenv("ZETA_HOME", t.TempDir())
	s := NewStore(filepath.Join(t.TempDir(), "proj"))

	// Empty store returns empty list and index without error.
	if entries, err := s.List(); err != nil || len(entries) != 0 {
		t.Fatalf("empty List = %v, %v", entries, err)
	}
	if idx, err := s.Index(); err != nil || idx != "" {
		t.Fatalf("empty Index = %q, %v", idx, err)
	}

	saved, err := s.Save(Entry{
		File:        "Feedback_Tests",
		Name:        "Integration test DB rule",
		Description: "Run make test; don't mock Postgres: use the real container",
		Type:        KindFeedback,
		Content:     "Always run `make test` instead of bare `go test`.",
	})
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	if saved.File != "feedback_tests.md" {
		t.Fatalf("normalized file = %q", saved.File)
	}

	got, err := s.Read("feedback_tests")
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if got.Name != saved.Name || got.Description != saved.Description || got.Type != KindFeedback || got.Content != saved.Content {
		t.Fatalf("Read mismatch: got=%+v want=%+v", got, saved)
	}

	// MEMORY.md is generated automatically with clean markdown links.
	indexBytes, err := os.ReadFile(filepath.Join(s.Dir(), indexFileName))
	if err != nil {
		t.Fatalf("read MEMORY.md: %v", err)
	}
	wantIndex := "- [Integration test DB rule](feedback_tests.md) — Run make test; don't mock Postgres: use the real container\n"
	if string(indexBytes) != wantIndex {
		t.Fatalf("MEMORY.md =\n%q\nwant:\n%q", string(indexBytes), wantIndex)
	}
	if saved.Modified.IsZero() {
		t.Fatal("expected Save to auto-stamp Modified")
	}

	// Save a second entry of type user — should sort ahead of feedback.
	if _, err := s.Save(Entry{
		File:        "user_role.md",
		Name:        "User role",
		Description: "Go systems engineer, prefers terse answers",
		Type:        KindUser,
		Content:     "Keep explanations concise.",
	}); err != nil {
		t.Fatalf("Save user: %v", err)
	}

	entries, err := s.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(entries) != 2 || entries[0].Type != KindUser || entries[1].Type != KindFeedback {
		t.Fatalf("List order = %+v", entries)
	}

	// Delete both removes MEMORY.md cleanly.
	if _, err := s.Delete("feedback_tests.md"); err != nil {
		t.Fatalf("Delete feedback: %v", err)
	}
	if _, err := s.Delete("user_role"); err != nil {
		t.Fatalf("Delete user: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.Dir(), indexFileName)); !os.IsNotExist(err) {
		t.Fatalf("expected MEMORY.md removed when empty, err=%v", err)
	}
}

func TestNormalizeFileValidation(t *testing.T) {
	okCases := map[string]string{
		"foo":         "foo.md",
		"FOO_Bar-1":   "foo_bar-1.md",
		"user_bio.md": "user_bio.md",
	}
	for in, want := range okCases {
		got, err := NormalizeFile(in)
		if err != nil || got != want {
			t.Errorf("NormalizeFile(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	badCases := []string{
		"",
		"   ",
		"MEMORY.md",
		"memory",
		"../secret.md",
		"sub/file.md",
		"a\\b.md",
		"_leading.md",
		"has space.md",
		"bad.name.md",
		strings.Repeat("a", maxFileNameLen) + ".md",
	}
	for _, in := range badCases {
		if got, err := NormalizeFile(in); err == nil {
			t.Errorf("NormalizeFile(%q) = %q, want error", in, got)
		}
	}
}

func TestHandWrittenMarkdownPickedUp(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	if err := os.WriteFile(filepath.Join(dir, "manual_notes.md"), []byte("# Deploy checklist\nRun migrations first.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	entries, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name != "manual_notes" || entries[0].Description != "Deploy checklist" {
		t.Fatalf("entries = %+v", entries)
	}
	idx, err := s.Index()
	if err != nil {
		t.Fatal(err)
	}
	if idx != "- [manual_notes](manual_notes.md) — Deploy checklist" {
		t.Fatalf("idx = %q", idx)
	}
}

func TestSaveRespectsMaxFilesAllowsUpdate(t *testing.T) {
	t.Setenv("ZETA_HOME", t.TempDir())
	s := NewStore(filepath.Join(t.TempDir(), "proj"))

	for i := range maxFiles {
		if _, err := s.Save(Entry{
			File:        fmt.Sprintf("item_%02d.md", i),
			Name:        fmt.Sprintf("Item %d", i),
			Description: "desc",
			Type:        KindProject,
			Content:     "body",
		}); err != nil {
			t.Fatalf("Save %d: %v", i, err)
		}
	}
	// New file beyond maxFiles fails.
	if _, err := s.Save(Entry{
		File:        "overflow.md",
		Name:        "Overflow",
		Description: "desc",
		Type:        KindProject,
		Content:     "body",
	}); err == nil {
		t.Fatal("expected max files error")
	}
	// Updating an existing file still succeeds.
	if _, err := s.Save(Entry{
		File:        "item_00.md",
		Name:        "Item 0 updated",
		Description: "desc",
		Type:        KindProject,
		Content:     "updated",
	}); err != nil {
		t.Fatalf("updating existing file at limit failed: %v", err)
	}
}

func TestFormatIndexTruncates(t *testing.T) {
	var entries []Entry
	for i := range maxIndexLines + 5 {
		entries = append(entries, Entry{
			File:        fmt.Sprintf("f_%03d.md", i),
			Name:        fmt.Sprintf("Entry %d", i),
			Description: "short hook",
			Type:        KindProject,
		})
	}
	got := FormatIndex(entries)
	if !strings.HasSuffix(got, indexTruncNotice) {
		t.Fatalf("expected truncation notice, got tail %q", got[max(0, len(got)-60):])
	}
}

func TestProjectDirUsesZetaHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ZETA_HOME", home)
	proj := t.TempDir()
	got := ProjectDir(proj)
	if !strings.HasPrefix(got, filepath.Join(home, "memory")+string(os.PathSeparator)) {
		t.Fatalf("ProjectDir = %q, want under %q", got, filepath.Join(home, "memory"))
	}
}

func TestSaveStampsAndPreservesOriginSession(t *testing.T) {
	t.Setenv("ZETA_HOME", t.TempDir())
	s := NewStore(filepath.Join(t.TempDir(), "proj"))

	t1 := time.Date(2026, 12, 7, 3, 7, 19, 0, time.UTC)
	t2 := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)

	first, err := s.Save(Entry{
		File:        "project_auth.md",
		Name:        "Admin impersonation",
		Description: "Deferred until v2",
		Type:        KindProject,
		SessionID:   "20261207-030719000",
		Modified:    t1,
		Content:     "Initial notes.",
	})
	if err != nil {
		t.Fatalf("first Save: %v", err)
	}
	if first.SessionID != "20261207-030719000" || !first.Modified.Equal(t1) {
		t.Fatalf("first = %+v", first)
	}

	// Updating from a later session preserves the origin session_id and updates modified.
	updated, err := s.Save(Entry{
		File:        "project_auth.md",
		Name:        "Admin impersonation",
		Description: "Started on branch feat/impersonate",
		Type:        KindProject,
		SessionID:   "20261208-090000000",
		Modified:    t2,
		Content:     "Updated notes.",
	})
	if err != nil {
		t.Fatalf("second Save: %v", err)
	}
	if updated.SessionID != "20261207-030719000" {
		t.Fatalf("SessionID = %q, want preserved origin", updated.SessionID)
	}
	if !updated.Modified.Equal(t2) {
		t.Fatalf("Modified = %v, want %v", updated.Modified, t2)
	}

	readBack, err := s.Read("project_auth.md")
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if readBack.SessionID != "20261207-030719000" || !readBack.Modified.Equal(t2) {
		t.Fatalf("readBack = %+v", readBack)
	}
}
