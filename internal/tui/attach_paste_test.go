package tui

import (
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/axispx/zeta/internal/config"
)

func TestUpdatePasteMsgInsertsImage(t *testing.T) {
	isolateZetaHome(t)
	dir := t.TempDir()
	png := filepath.Join(dir, "x.png")
	writeTestPNG(t, png)

	m, err := New(config.Config{}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	m.term.ready = true
	m.term.width, m.term.height = 80, 24
	m.layout()

	model, _ := m.Update(tea.PasteMsg{Content: png})
	mm := model.(*Model)
	if !strings.Contains(mm.composer.textarea.Value(), "[Image 1]") {
		t.Fatalf("after paste input=%q pending=%d", mm.composer.textarea.Value(), len(mm.composer.pendingImages))
	}
}

func TestIsPasteKey(t *testing.T) {
	if !isPasteKey(tea.KeyPressMsg(tea.Key{Code: 'v', Mod: tea.ModSuper})) {
		t.Fatal("super+v")
	}
	if !isPasteKey(tea.KeyPressMsg(tea.Key{Code: 'v', Mod: tea.ModCtrl})) {
		t.Fatal("ctrl+v")
	}
	if isPasteKey(tea.KeyPressMsg(tea.Key{Code: 'v'})) {
		t.Fatal("bare v")
	}
}

func TestUpdateSuperVClipboard(t *testing.T) {
	// ensure super+v is consumed (no panic); may paste text or image
	isolateZetaHome(t)
	m, err := New(config.Config{}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	m.term.ready = true
	m.term.width, m.term.height = 80, 24
	_, _ = m.Update(tea.KeyPressMsg(tea.Key{Code: 'v', Mod: tea.ModSuper}))
}
