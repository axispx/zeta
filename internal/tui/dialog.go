package tui

import (
	"image/color"

	"charm.land/lipgloss/v2"

	"github.com/axispx/zeta/internal/styles"
)

// Dialog is a centered modal panel.
type Dialog struct {
	MaxWidth int
	MinWidth int
	// BorderFG defaults to styles.Dim.
	BorderFG color.Color
}

const (
	dialogPadH        = 4 // Padding(1, 2, 0, 2) horizontal
	dialogBorderH     = 2 // rounded border L+R
	dialogDefaultMaxW = 64
	dialogDefaultMinW = 36
)

// NewDialog builds a dialog with default dimensions and border styling.
func NewDialog() Dialog {
	return Dialog{
		MaxWidth: dialogDefaultMaxW,
		MinWidth: dialogDefaultMinW,
		BorderFG: styles.Dim,
	}
}

// FitWidth returns panel total width and inner content width for the terminal.
func (d Dialog) FitWidth(termW int) (panelW, contentW int) {
	maxW := d.MaxWidth
	if maxW < 1 {
		maxW = dialogDefaultMaxW
	}
	minW := d.MinWidth
	if minW < 1 {
		minW = dialogDefaultMinW
	}

	panelW = termW - 6
	if panelW > maxW {
		panelW = maxW
	}
	if panelW < minW {
		panelW = minW
	}
	if termW > 0 && panelW > termW {
		panelW = termW
		if panelW < 24 {
			panelW = 24
		}
	}
	contentW = panelW - dialogPadH - dialogBorderH
	if contentW < 16 {
		contentW = 16
		panelW = contentW + dialogPadH + dialogBorderH
	}
	return panelW, contentW
}

// Panel renders content inside the bordered dialog box.
func (d Dialog) Panel(content string, panelW int) string {
	border := d.BorderFG
	if border == nil {
		border = styles.Dim
	}
	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(border).
		Padding(1, 2, 0, 2).
		Width(panelW).
		Render(content)
}

// PanelWithFooter renders body + optional footer inside the bordered dialog box.
func (d Dialog) PanelWithFooter(body, footer string, panelW int) string {
	content := body
	if footer != "" {
		if content != "" {
			content += "\n\n"
		}
		content += footer
	}
	return d.Panel(content, panelW)
}

// Place centers the panel in areaW×areaH.
func (d Dialog) Place(areaW, areaH int, panel string) string {
	if areaW < 1 {
		areaW = 1
	}
	if areaH < 1 {
		areaH = 1
	}
	return lipgloss.Place(areaW, areaH, lipgloss.Center, lipgloss.Center, panel)
}
