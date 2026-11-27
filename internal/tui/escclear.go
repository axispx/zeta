package tui

import (
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/axispx/zeta/internal/styles"
)

// escClearWindow is how long a first Esc waits for its second.
const escClearWindow = time.Second

// escClear is the double-Esc that clears the composer. An Esc nothing else
// claimed arms it and says so in the gap above the input; a second Esc inside
// the window clears the draft. The window closing, or any other key, disarms.
type escClear struct {
	armed bool
	gen   int // invalidates the timer of an earlier arming
}

// escClearExpiredMsg ends the window opened by the arming that has this gen.
type escClearExpiredMsg struct{ gen int }

func isEscKey(msg tea.KeyPressMsg) bool {
	return msg.String() == "esc" || msg.Code == tea.KeyEscape
}

// escWhenIdle handles an Esc that dismissed nothing: it arms the clear, or, when
// already armed, clears the draft. Without a draft there is nothing to clear and
// Esc stays a no-op.
func (m *Model) escWhenIdle() tea.Cmd {
	if m.busy() || m.composerIsEmpty() {
		m.escClear.armed = false
		return nil
	}
	if m.escClear.armed {
		m.escClear.armed = false
		m.resetInput()
		m.afterComposerChange()
		return nil
	}
	m.escClear.armed = true
	m.escClear.gen++
	gen := m.escClear.gen
	return tea.Tick(escClearWindow, func(time.Time) tea.Msg {
		return escClearExpiredMsg{gen: gen}
	})
}

func (m *Model) handleEscClearExpired(msg escClearExpiredMsg) {
	if msg.gen == m.escClear.gen {
		m.escClear.armed = false
	}
}

// escClearHint fills the idle gap row while the second Esc is awaited.
func escClearHint() string {
	return lipgloss.NewStyle().
		Margin(0, styles.InputMarginH).
		Render(styles.SystemMsg.Render("Esc again to clear"))
}
