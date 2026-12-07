package tui

import (
	"strconv"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/axispx/zeta/internal/memory"
	"github.com/axispx/zeta/internal/styles"
	"github.com/axispx/zeta/internal/workspace"
)

// reportMemory handles /memory: prints a styled summary of the project's saved
// memories and their directory into the transcript.
func (m *Model) reportMemory() {
	store := m.session.MemoryStore()
	if store == nil && m.session.WS.Abs != "" {
		if target := workspace.TrustTarget(m.session.WS.Abs); target != "" {
			store = memory.ForProject(target)
		}
	}
	if store == nil {
		m.noteSystem("Project memory unavailable")
		return
	}
	entries, err := store.List()
	if err != nil {
		m.noteError("memory: " + err.Error())
		return
	}
	body := renderMemoryReport(m.session.Cfg.Memory.Enabled(), workspace.DisplayPath(store.Dir()), store.LastDream(), entries)
	m.transcript.messages = append(m.transcript.messages, Message{
		Role:   RoleSystem,
		Text:   body,
		Styled: true,
	})
	m.refreshTranscript()
}

func renderMemoryReport(enabled bool, dir string, lastDream time.Time, entries []memory.Entry) string {
	var b strings.Builder

	header := styles.Prompt.Render("Memory")
	switch {
	case !enabled:
		header += "  " + styles.SystemMsg.Render("off")
	case len(entries) == 0:
		header += "  " + styles.SystemMsg.Render("none")
	case len(entries) == 1:
		header += "  " + styles.SystemMsg.Render("1 memory")
	default:
		header += "  " + styles.SystemMsg.Render(strconv.Itoa(len(entries))+" memories")
	}
	b.WriteString(header)

	if dir != "" {
		meta := dir
		if !lastDream.IsZero() {
			meta += " · consolidated " + lastDream.UTC().Format("2006-01-02")
		}
		b.WriteByte('\n')
		b.WriteString(styles.ToolMsg.Render(meta))
	}
	if !enabled {
		b.WriteByte('\n')
		b.WriteString(styles.SystemMsg.Render("Enable in /config → Settings"))
	}
	if len(entries) == 0 {
		if enabled {
			b.WriteByte('\n')
			b.WriteString(styles.SystemMsg.Render("No project memories yet"))
		}
		return b.String()
	}

	sectionStyle := lipgloss.NewStyle().Bold(true).Foreground(styles.Blue)
	nameStyle := styles.OverlayRow
	metaStyle := styles.ToolMsg
	descStyle := styles.DiffFile

	for i, e := range entries {
		if i == 0 || e.Type != entries[i-1].Type {
			b.WriteString("\n\n")
			b.WriteString(sectionStyle.Render(memoryKindHeader(e.Type)))
		}
		b.WriteByte('\n')
		meta := e.File
		if !e.Modified.IsZero() {
			meta += " · " + e.Modified.UTC().Format("2006-01-02")
		}
		b.WriteString("  ")
		b.WriteString(nameStyle.Render(e.Name))
		b.WriteString("  ")
		b.WriteString(metaStyle.Render(meta))
		if e.Description != "" {
			b.WriteByte('\n')
			b.WriteString("  ")
			b.WriteString(descStyle.Render(e.Description))
		}
	}
	return b.String()
}

func memoryKindHeader(k memory.Kind) string {
	switch k {
	case memory.KindUser:
		return "User"
	case memory.KindFeedback:
		return "Feedback"
	case memory.KindProject:
		return "Project"
	case memory.KindReference:
		return "Reference"
	default:
		return "Other"
	}
}
