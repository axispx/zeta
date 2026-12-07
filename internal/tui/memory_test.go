package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/axispx/zeta/internal/ai"
	"github.com/axispx/zeta/internal/memory"
	"github.com/axispx/zeta/internal/tools"
	"github.com/axispx/zeta/internal/workspace"
)

func TestMemoryCommandOutput(t *testing.T) {
	t.Setenv("ZETA_HOME", t.TempDir())
	proj := t.TempDir()
	if err := workspace.Trust(proj); err != nil {
		t.Fatal(err)
	}

	m := testModel()
	m.session.WS = workspace.Context{Abs: proj, Cwd: proj}
	m.session.ReloadMemory()

	// Empty state prints a styled transcript block.
	m.runCommand("/memory")
	last := m.transcript.messages[len(m.transcript.messages)-1]
	if !last.Styled {
		t.Fatal("expected /memory to emit a styled transcript message")
	}
	emptyText := stripANSI(last.Text)
	if !strings.Contains(emptyText, "Memory  none") || !strings.Contains(emptyText, "No project memories yet") {
		t.Fatalf("empty /memory =\n%s", emptyText)
	}

	// Save two entries of different types and run /memory again.
	store := m.session.MemoryStore()
	if store == nil {
		t.Fatal("expected memory store for trusted project")
	}
	ts := time.Date(2026, 12, 7, 3, 7, 19, 0, time.UTC)
	if _, err := store.Save(memory.Entry{
		File:        "no-coauthor-trailer.md",
		Name:        "No co-author trailer",
		Description: "never add Co-Authored-By to commits",
		Type:        memory.KindFeedback,
		Modified:    ts,
		Content:     "Never add Co-Authored-By trailers to commits or PRs.",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Save(memory.Entry{
		File:        "workbook-engine-utc.md",
		Name:        "Workbook engine calculates in UTC",
		Description: "TODAY()/NOW() in UTC",
		Type:        memory.KindProject,
		Modified:    ts,
		Content:     "Timezone handling deferred by decision.",
	}); err != nil {
		t.Fatal(err)
	}

	m.runCommand("/memory")
	report := stripANSI(m.transcript.messages[len(m.transcript.messages)-1].Text)
	for _, want := range []string{
		"Memory  2 memories",
		"Feedback",
		"No co-author trailer  no-coauthor-trailer.md · 2026-12-07",
		"never add Co-Authored-By to commits",
		"Project",
		"Workbook engine calculates in UTC  workbook-engine-utc.md · 2026-12-07",
		"TODAY()/NOW() in UTC",
	} {
		if !strings.Contains(report, want) {
			t.Fatalf("/memory report missing %q:\n%s", want, report)
		}
	}

	// Disabled state shows off header + hint.
	m.session.Cfg.SetMemoryEnabled(false)
	m.session.ReloadMemory()
	m.runCommand("/memory")
	off := stripANSI(m.transcript.messages[len(m.transcript.messages)-1].Text)
	if !strings.Contains(off, "Memory  off") || !strings.Contains(off, "Enable in /config → Settings") {
		t.Fatalf("disabled /memory =\n%s", off)
	}
}

func TestRenderMemoryRun(t *testing.T) {
	running := stripANSI(renderMemoryRun([]Message{
		{Role: RoleTool, Tool: tools.Memory, Text: "memory save feedback_tests.md — Use make test", Status: ToolRunning},
	}))
	if !strings.Contains(running, "Memory") || !strings.Contains(running, "saving feedback_tests.md — Use make test") {
		t.Fatalf("running = %q", running)
	}

	done := stripANSI(renderMemoryRun([]Message{
		{Role: RoleTool, Tool: tools.Memory, Text: "memory save feedback_tests.md — Use make test", Status: ToolOK},
		{Role: RoleTool, Tool: tools.Memory, Text: "memory delete old_note.md", Status: ToolOK},
		{Role: RoleTool, Tool: tools.Memory, Text: "memory read user_role.md", Status: ToolDenied},
	}))
	for _, want := range []string{
		"saved feedback_tests.md — Use make test",
		"deleted old_note.md",
		"read user_role.md",
		"denied",
	} {
		if !strings.Contains(done, want) {
			t.Fatalf("done missing %q:\n%s", want, done)
		}
	}
}

func TestConfigDialogToggleMemoryUpdatesLiveSession(t *testing.T) {
	t.Setenv("ZETA_HOME", t.TempDir())
	proj := t.TempDir()
	if err := workspace.Trust(proj); err != nil {
		t.Fatal(err)
	}

	m := testModel()
	m.session.WS = workspace.Context{Abs: proj, Cwd: proj}
	m.session.ReloadMemory()
	if _, ok := tools.ByName(m.session.Tools(), tools.Memory); !ok {
		t.Fatal("memory tool should be enabled by default")
	}

	// Open /config, switch to Settings, move to Project memory, toggle off.
	m.composer.textarea.SetValue("/config")
	m = stepModel(t, m, keyEnter)
	m = stepModel(t, m, tea.KeyPressMsg{Code: tea.KeyTab})
	m = stepModel(t, m, tea.KeyPressMsg{Code: tea.KeyDown})
	m = stepModel(t, m, keyEnter)

	if m.session.Cfg.Memory.Enabled() {
		t.Fatal("Project memory should be disabled after toggle")
	}
	if m.session.WS.MemoryDir != "" {
		t.Fatalf("WS.MemoryDir = %q, want empty when disabled", m.session.WS.MemoryDir)
	}
	if _, ok := tools.ByName(m.session.Tools(), tools.Memory); ok {
		t.Fatal("memory tool should be omitted when disabled")
	}

	// Toggle back on.
	m = stepModel(t, m, keyEnter)
	if !m.session.Cfg.Memory.Enabled() {
		t.Fatal("Project memory should be enabled again")
	}
	if m.session.WS.MemoryDir == "" {
		t.Fatal("WS.MemoryDir should reload when re-enabled")
	}
	if _, ok := tools.ByName(m.session.Tools(), tools.Memory); !ok {
		t.Fatal("memory tool should return when re-enabled")
	}
}

func TestClearReloadsProjectMemory(t *testing.T) {
	t.Setenv("ZETA_HOME", t.TempDir())
	proj := t.TempDir()
	if err := workspace.Trust(proj); err != nil {
		t.Fatal(err)
	}

	m := testModel()
	m.session.WS = workspace.Context{Abs: proj, Cwd: proj}
	m.session.ReloadMemory()
	if m.session.WS.MemoryIndex != "" {
		t.Fatalf("initial MemoryIndex = %q, want empty", m.session.WS.MemoryIndex)
	}

	// Saving mid-session does not mutate WS.MemoryIndex (keeps cached prefix).
	if _, err := m.session.MemoryStore().Save(memory.Entry{
		File:        "project_goal.md",
		Name:        "Ship v0.5",
		Description: "Targeting Friday cut",
		Type:        memory.KindProject,
		Content:     "Cut v0.5 on Friday.",
	}); err != nil {
		t.Fatal(err)
	}
	if m.session.WS.MemoryIndex != "" {
		t.Fatalf("mid-session save mutated WS.MemoryIndex: %q", m.session.WS.MemoryIndex)
	}

	// /clear picks up the saved memory for the next session.
	m.runCommand("/clear")
	if !strings.Contains(m.session.WS.MemoryIndex, "project_goal.md") {
		t.Fatalf("/clear did not reload memory index: %q", m.session.WS.MemoryIndex)
	}
}

func TestHandleDreamDoneRespectsPromptCache(t *testing.T) {
	t.Setenv("ZETA_HOME", t.TempDir())
	proj := t.TempDir()
	if err := workspace.Trust(proj); err != nil {
		t.Fatal(err)
	}

	m := testModel()
	m.session.WS = workspace.Context{Abs: proj, Cwd: proj}
	m.session.ReloadMemory()

	if _, err := m.session.MemoryStore().Save(memory.Entry{
		File:        "dreamed_rule.md",
		Name:        "Dreamed rule",
		Description: "Consolidated rule",
		Type:        memory.KindFeedback,
		Content:     "Keep it simple.",
	}); err != nil {
		t.Fatal(err)
	}

	// Active conversation already started: do not mutate WS.MemoryIndex (keeps cached prefix).
	m.session.History = []ai.Message{{Role: ai.RoleUser, Text: "hi"}}
	m.handleDreamDone(dreamDoneMsg{result: memory.DreamResult{Ran: true, Saved: []string{"dreamed_rule.md"}}})
	if m.session.WS.MemoryIndex != "" {
		t.Fatalf("dreamDone mutated live session prefix: %q", m.session.WS.MemoryIndex)
	}

	// Empty session (no messages yet): safe to adopt consolidated memories immediately.
	m.session.History = nil
	m.handleDreamDone(dreamDoneMsg{result: memory.DreamResult{Ran: true, Saved: []string{"dreamed_rule.md"}}})
	if !strings.Contains(m.session.WS.MemoryIndex, "dreamed_rule.md") {
		t.Fatalf("dreamDone did not reload empty session memory: %q", m.session.WS.MemoryIndex)
	}
}
