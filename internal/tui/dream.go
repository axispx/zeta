package tui

import (
	"context"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/axispx/zeta/internal/harness"
	"github.com/axispx/zeta/internal/memory"
)

const dreamTimeout = 45 * time.Second

type dreamDoneMsg struct {
	result memory.DreamResult
	err    error
}

// dreamCmd schedules an automatic background memory consolidation check when
// project memory is enabled and a model is configured. It works on a cloned
// config and workspace snapshot so Update never shares live state with a
// goroutine. Gates (24h + 5 sessions + flock) short-circuit locally without
// touching the network; errors are silent.
func (m *Model) dreamCmd() tea.Cmd {
	if !m.session.Cfg.Memory.Enabled() || m.session.WS.MemoryDir == "" || m.session.Client == nil {
		return nil
	}
	var sid string
	if m.session.Log != nil {
		sid = m.session.Log.ID
	}
	dc := harness.DreamConfig{
		Cfg:              m.session.Cfg.Clone(),
		WS:               m.session.WS,
		CurrentSessionID: sid,
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), dreamTimeout)
		defer cancel()
		res, err := harness.RunAutoDream(ctx, dc, time.Now().UTC())
		return dreamDoneMsg{result: res, err: err}
	}
}

// handleDreamDone adopts consolidated memories only while the session is still
// empty so an in-progress conversation keeps its cached prompt prefix intact.
// Otherwise the updated files sit on disk for the next session boundary.
func (m *Model) handleDreamDone(msg dreamDoneMsg) {
	if msg.err != nil || !msg.result.Changed() {
		return
	}
	if len(m.session.History) == 0 && m.turn.current == nil {
		m.session.ReloadMemory()
	}
}
