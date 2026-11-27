package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func esc() tea.KeyPressMsg { return tea.KeyPressMsg{Code: tea.KeyEscape} }

func draftModel(draft string) *Model {
	m := testModel()
	m.composer.textarea.Focus()
	m.composer.textarea.SetValue(draft)
	return m
}

func TestDoubleEscClearsTheDraft(t *testing.T) {
	m := draftModel("half-written thought")

	_, cmd := m.Update(esc())
	if !m.escClear.armed {
		t.Fatal("first Esc did not arm")
	}
	if cmd == nil {
		t.Fatal("arming must start the timeout")
	}
	if m.composer.textarea.Value() == "" {
		t.Fatal("first Esc already cleared the draft")
	}
	if g := ansi.Strip(m.gapContent()); !strings.Contains(g, "Esc again to clear") {
		t.Fatalf("no hint while armed: %q", g)
	}

	m.Update(esc())
	if got := m.composer.textarea.Value(); got != "" {
		t.Fatalf("draft = %q after the second Esc", got)
	}
	if m.escClear.armed {
		t.Error("still armed after clearing")
	}
	if strings.Contains(ansi.Strip(m.gapContent()), "Esc again") {
		t.Error("hint outlived the clear")
	}
}

func TestDoubleEscTimesOut(t *testing.T) {
	m := draftModel("draft")
	m.Update(esc())
	gen := m.escClear.gen

	// A stale timer from an earlier arming must not disarm this one.
	m.Update(escClearExpiredMsg{gen: gen - 1})
	if !m.escClear.armed {
		t.Fatal("a stale timeout disarmed the current window")
	}

	m.Update(escClearExpiredMsg{gen: gen})
	if m.escClear.armed {
		t.Fatal("timeout did not disarm")
	}
	if strings.Contains(ansi.Strip(m.gapContent()), "Esc again") {
		t.Error("hint stayed after the timeout")
	}

	// The next Esc starts over instead of clearing.
	m.Update(esc())
	if m.composer.textarea.Value() != "draft" || !m.escClear.armed {
		t.Fatalf("after the window closed Esc should re-arm, not clear: %q armed=%v", m.composer.textarea.Value(), m.escClear.armed)
	}
}

func TestAnyOtherKeyAbandonsDoubleEsc(t *testing.T) {
	m := draftModel("draft")
	m.Update(esc())
	m.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})
	if m.escClear.armed {
		t.Fatal("typing did not disarm")
	}
	m.Update(esc())
	if m.composer.textarea.Value() != "draftx" {
		t.Fatalf("Esc after typing cleared the draft: %q", m.composer.textarea.Value())
	}
}

func TestEscWithNothingToClearDoesNotArm(t *testing.T) {
	m := draftModel("")
	if _, cmd := m.Update(esc()); cmd != nil || m.escClear.armed {
		t.Error("an empty composer armed the clear")
	}
	m = draftModel("   \n  ")
	m.Update(esc())
	if m.escClear.armed {
		t.Error("a whitespace-only draft armed the clear")
	}
}

func TestEscThatDismissesSomethingDoesNotArm(t *testing.T) {
	// An open @ picker takes the Esc; the draft stays and nothing arms.
	m := draftModel("see @ma")
	m.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})
	if m.overlay.mode != overlayFiles {
		t.Fatal("setup: picker not open")
	}
	m.Update(esc())
	if m.escClear.armed || m.overlay.mode != overlayOff {
		t.Fatalf("armed=%v overlay=%v", m.escClear.armed, m.overlay.mode)
	}
	if m.composer.textarea.Value() != "see @max" {
		t.Fatalf("draft = %q", m.composer.textarea.Value())
	}

	// A running turn is interrupted by Esc; it never arms the clear.
	m = draftModel("next message")
	cancelled := false
	busyTurn(m, &cancelled)
	m.Update(esc())
	if !cancelled || m.escClear.armed {
		t.Fatalf("cancelled=%v armed=%v", cancelled, m.escClear.armed)
	}
}

func TestDoubleEscShrinksTheComposerBack(t *testing.T) {
	m := draftModel("one\ntwo\nthree\nfour")
	m.layout()
	m.Update(esc())
	m.Update(esc())
	if m.composer.textarea.Value() != "" {
		t.Fatalf("draft = %q", m.composer.textarea.Value())
	}
	if h := m.composer.textarea.Height(); h != inputMinHeight {
		t.Errorf("composer still %d rows tall after clearing", h)
	}
}
