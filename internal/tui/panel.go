package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/axispx/zeta/internal/styles"
)

// panelGutter aligns panel body text with the input prompt column.
const panelGutter = inputPromptWidth

// panel is the exclusive occupant of the input row: at most one of the
// permission / ask widgets is open at a time. Open through set*
// and close through clear — never assign a field ad-hoc.
type panel struct {
	perm *permissionPrompt
	ask  *askPrompt
}

func (p *panel) blocked() bool {
	return p.perm != nil || p.ask != nil
}

func (p *panel) clear() {
	p.perm = nil
	p.ask = nil
}

func (p *panel) setPerm(perm *permissionPrompt) {
	p.clear()
	p.perm = perm
}

func (p *panel) setAsk(ask *askPrompt) {
	p.clear()
	p.ask = ask
}

// inputBlocked reports whether a panel owns the input slot.
func (m *Model) inputBlocked() bool {
	return m.panel.blocked()
}

// clearPanel drops any panel without side effects (no deny reply).
func (m *Model) clearPanel() {
	m.panel.clear()
}

// abandonPanel cancels open harness panels so the agent unblocks (deny),
// then clears the slot. Used when the turn ends.
func (m *Model) abandonPanel() {
	if m.panel.perm != nil {
		m.abandonPermission()
	}
	if m.panel.ask != nil {
		m.abandonAsk()
	}
}

// handlePanelKey routes keys to the exclusive panel.
// handled=false for esc (and when no panel) so Update's interrupt path runs.
func (m *Model) handlePanelKey(msg tea.KeyPressMsg) (tea.Cmd, bool) {
	switch {
	case m.panel.perm != nil:
		return m.handlePermissionKey(msg)
	case m.panel.ask != nil:
		return m.handleAskKey(msg)
	default:
		return nil, false
	}
}

// handlePanelClick routes mouse to the active panel.
func (m *Model) handlePanelClick(msg tea.MouseClickMsg) (tea.Cmd, bool) {
	switch {
	case m.panel.perm != nil:
		return m.handlePermissionClick(msg)
	case m.panel.ask != nil:
		return m.handleAskClick(msg)
	default:
		return nil, false
	}
}

func (m *Model) handlePanelMotion(msg tea.MouseMotionMsg) bool {
	switch {
	case m.panel.perm != nil:
		return m.handlePermissionMotion(msg)
	case m.panel.ask != nil:
		return m.handleAskMotion(msg)
	default:
		return false
	}
}

// renderPanel returns the exclusive panel view, or "".
func (m *Model) renderPanel(width int) string {
	switch {
	case m.panel.perm != nil:
		return m.renderPermission(width)
	case m.panel.ask != nil:
		return m.renderAsk(width)
	default:
		return ""
	}
}

// renderPanelFrame wraps option-list body in the shared panel chrome
// (top rule + overlay panel). Used by permission/ask.
func renderPanelFrame(width int, body string) string {
	innerW, _ := overlayWidths(width)
	panel := styles.OverlayPanel.
		Padding(0, styles.OverlayPadRight, 0, 0).
		Width(innerW).
		Render(body)
	rule := lipgloss.NewStyle().Foreground(styles.Dim).Render(strings.Repeat("─", max(width, 1)))
	return lipgloss.JoinVertical(lipgloss.Left, rule, panel)
}

// padPanel indents multi-line body text so it aligns with the prompt column.
func padPanel(s string, pad int) string {
	if pad <= 0 || s == "" {
		return s
	}
	prefix := strings.Repeat(" ", pad)
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		lines[i] = prefix + line
	}
	return strings.Join(lines, "\n")
}

// optionLineAt maps terminal (x,y) to a 0-based line below a title block,
// or -1 when the point is outside the option column.
func optionLineAt(x, y, viewportH, termW int) int {
	if termW < 1 {
		return -1
	}
	if x < 0 || x >= termW {
		return -1
	}
	// top rule; gap starts right after the transcript.
	return y - viewportH - 1
}
