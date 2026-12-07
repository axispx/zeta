package workspace

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/axispx/zeta/internal/memory"
)

func TestReloadMemoryTrustAndGitRoot(t *testing.T) {
	t.Setenv("ZETA_HOME", t.TempDir())

	root := t.TempDir()
	mustMkdir(t, filepath.Join(root, ".git"))
	sub := filepath.Join(root, "pkg", "api")
	mustMkdir(t, sub)

	// Untrusted: memory stays empty.
	c := Context{Abs: sub, Cwd: sub}
	c.ReloadMemory(true)
	if c.MemoryDir != "" || c.MemoryIndex != "" {
		t.Fatalf("untrusted ReloadMemory = (%q, %q), want empty", c.MemoryDir, c.MemoryIndex)
	}

	if err := Trust(root); err != nil {
		t.Fatal(err)
	}

	// Save via root's trust target; subdirectory shares the same project memory.
	store := memory.ForProject(TrustTarget(root))
	if _, err := store.Save(memory.Entry{
		File:        "feedback_tests.md",
		Name:        "Use make test",
		Description: "Run make test instead of go test",
		Type:        memory.KindFeedback,
		Content:     "Run make test.",
	}); err != nil {
		t.Fatal(err)
	}

	c.ReloadMemory(true)
	if c.MemoryDir != store.Dir() {
		t.Fatalf("sub MemoryDir = %q, want %q", c.MemoryDir, store.Dir())
	}
	if !strings.Contains(c.MemoryIndex, "[Use make test](feedback_tests.md)") {
		t.Fatalf("MemoryIndex = %q", c.MemoryIndex)
	}

	// RefreshBranch does not reload memory mid-session.
	if _, err := store.Save(memory.Entry{
		File:        "user_style.md",
		Name:        "Style",
		Description: "Keep diffs small",
		Type:        memory.KindUser,
		Content:     "Keep diffs small.",
	}); err != nil {
		t.Fatal(err)
	}
	c.RefreshBranch()
	if strings.Contains(c.MemoryIndex, "user_style.md") {
		t.Fatalf("RefreshBranch reloaded memory: %q", c.MemoryIndex)
	}

	// ReloadMemory picks up the new entry at a session boundary.
	c.ReloadMemory(true)
	if !strings.Contains(c.MemoryIndex, "user_style.md") {
		t.Fatalf("ReloadMemory missed new entry: %q", c.MemoryIndex)
	}

	// Disabled clears both.
	c.ReloadMemory(false)
	if c.MemoryDir != "" || c.MemoryIndex != "" {
		t.Fatalf("disabled ReloadMemory = (%q, %q), want empty", c.MemoryDir, c.MemoryIndex)
	}
}
