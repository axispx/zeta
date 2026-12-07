package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/axispx/zeta/internal/memory"
)

func TestMemoryToolOmittedWhenNil(t *testing.T) {
	if _, ok := ByName(For(Env{}), Memory); ok {
		t.Fatal("memory tool should be omitted when Env.Memory is nil")
	}
	store := memory.NewStore(t.TempDir())
	if _, ok := ByName(For(Env{Memory: store}), Memory); !ok {
		t.Fatal("memory tool missing when Env.Memory is set")
	}
}

func TestMemoryToolLifecycle(t *testing.T) {
	t.Setenv("ZETA_HOME", t.TempDir())
	store := memory.NewStore(t.TempDir())
	ts := For(Env{Memory: store, SessionID: "20261207-091500000"})
	ctx := context.Background()

	// List empty.
	out := Run(ctx, ts, "", Memory, mustRaw(t, map[string]any{"action": "list"}))
	if !strings.Contains(out, "No project memories") {
		t.Fatalf("empty list = %q", out)
	}

	// Save.
	saveRaw := mustRaw(t, map[string]any{
		"action":      "save",
		"file":        "feedback_tests",
		"type":        "feedback",
		"name":        "Use make test",
		"description": "Always run make test instead of go test",
		"content":     "Integration tests expect the Makefile env vars.",
	})
	out = Run(ctx, ts, "", Memory, saveRaw)
	if !strings.Contains(out, "Saved feedback_tests.md (feedback): Use make test") {
		t.Fatalf("save out = %q", out)
	}

	tool, _ := ByName(ts, Memory)
	if got := tool.Summary(saveRaw); got != "memory save feedback_tests.md — Use make test" {
		t.Fatalf("Summary = %q", got)
	}

	// List shows the saved entry.
	out = Run(ctx, ts, "", Memory, mustRaw(t, map[string]any{"action": "list"}))
	wantList := "- [Use make test](feedback_tests.md) — Always run make test instead of go test"
	if out != wantList {
		t.Fatalf("list out = %q, want %q", out, wantList)
	}

	// Read returns frontmatter (including session_id and modified) + body.
	out = Run(ctx, ts, "", Memory, mustRaw(t, map[string]any{"action": "read", "file": "feedback_tests.md"}))
	if !strings.Contains(out, "session_id: 20261207-091500000") || !strings.Contains(out, "modified: ") || !strings.Contains(out, "Integration tests expect the Makefile env vars.") {
		t.Fatalf("read out = %q", out)
	}

	// Delete removes it.
	delRaw := mustRaw(t, map[string]any{"action": "delete", "file": "feedback_tests"})
	if got := tool.Summary(delRaw); got != "memory delete feedback_tests.md" {
		t.Fatalf("delete Summary = %q", got)
	}
	out = Run(ctx, ts, "", Memory, delRaw)
	if !strings.Contains(out, "Deleted feedback_tests.md") {
		t.Fatalf("delete out = %q", out)
	}

	// Reading after delete returns an error string.
	out = Run(ctx, ts, "", Memory, mustRaw(t, map[string]any{"action": "read", "file": "feedback_tests.md"}))
	if !strings.HasPrefix(out, "error:") {
		t.Fatalf("read missing = %q, want error:", out)
	}
}

func TestMemoryToolBadAction(t *testing.T) {
	store := memory.NewStore(t.TempDir())
	ts := For(Env{Memory: store})
	out := Run(context.Background(), ts, "", Memory, json.RawMessage(`{"action":"bogus"}`))
	if !strings.HasPrefix(out, "error:") {
		t.Fatalf("bogus action = %q, want error:", out)
	}
}
