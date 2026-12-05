package tui

import (
	"fmt"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"

	"github.com/axispx/zeta/internal/permission"
	zterm "github.com/axispx/zeta/internal/term"
	"github.com/axispx/zeta/internal/tools"
)

const (
	// statusApp is the stable OSC 7501 app identifier for zeta.
	statusApp = "zeta"
	// statusMsgMaxRunes keeps terminal status summaries concise for tab headers
	// and agentic inboxes while staying well under the 2048-byte protocol cap.
	statusMsgMaxRunes = 160
)

// termStatus tracks OSC 7501 program status emission on Model.term.
//
// Most states (quitting, permission/ask/auth blocked, busy/working) are derived
// directly from Model so they cannot drift. Only sticky idle-time outcomes
// (done, error) are recorded here until the user acknowledges them or new work
// starts.
type termStatus struct {
	inited  bool         // true after Init or the first Update establishes a baseline
	last    zterm.Status // last report emitted (for deduplication)
	outcome zterm.State  // sticky idle-time outcome: "", StateDone, or StateError
	msg     string       // optional message paired with outcome
}

// initTerminalStatus records and emits the initial status report during Init.
func (m *Model) initTerminalStatus() tea.Cmd {
	st := m.terminalStatus()
	m.term.status.inited = true
	m.term.status.last = st
	return emitTerminalStatus(st)
}

// prepareTerminalStatus establishes a baseline for models constructed without
// Init (unit tests) and clears sticky done/error outcomes once the user returns
// to the terminal or interacts again.
func (m *Model) prepareTerminalStatus(msg tea.Msg) {
	if !m.term.status.inited {
		m.term.status.last = m.terminalStatus()
		m.term.status.inited = true
	}
	if m.term.status.outcome != "" && isStatusAckMsg(msg) {
		m.clearStatusOutcome()
	}
}

// finishTerminalStatus emits an OSC 7501 update whenever the derived status
// changed during Update. When quitting, the status sequence is sequenced ahead
// of cmd so Bubble Tea flushes it before exiting the event loop.
func (m *Model) finishTerminalStatus(cmd tea.Cmd) tea.Cmd {
	if m.busy() || m.panel.blocked() || (m.config.active && m.config.oauth != nil) {
		m.clearStatusOutcome()
	}
	next := m.terminalStatus()
	if next == m.term.status.last {
		return cmd
	}
	m.term.status.last = next
	statusCmd := emitTerminalStatus(next)
	if statusCmd == nil {
		return cmd
	}
	if cmd == nil {
		return statusCmd
	}
	if m.exit.quitting {
		return tea.Sequence(statusCmd, cmd)
	}
	return tea.Batch(cmd, statusCmd)
}

func (m *Model) markStatusDone(msg string) {
	m.term.status.outcome = zterm.StateDone
	m.term.status.msg = clipStatusMsg(msg)
}

func (m *Model) markStatusError(msg string) {
	m.term.status.outcome = zterm.StateError
	m.term.status.msg = clipStatusMsg(msg)
}

func (m *Model) statusIsError() bool {
	return m.term.status.outcome == zterm.StateError
}

func (m *Model) clearStatusOutcome() {
	m.term.status.outcome = ""
	m.term.status.msg = ""
}

// isStatusAckMsg reports messages indicating the user returned to or interacted
// with the terminal, acknowledging a finished (done/error) turn.
func isStatusAckMsg(msg tea.Msg) bool {
	switch msg.(type) {
	case tea.FocusMsg, tea.KeyPressMsg, tea.PasteMsg, tea.MouseClickMsg, tea.MouseWheelMsg:
		return true
	default:
		return false
	}
}

func emitTerminalStatus(s zterm.Status) tea.Cmd {
	seq := s.Encode()
	if seq == "" {
		return nil
	}
	return tea.Raw(seq)
}

// terminalStatus derives the current OSC 7501 report from model state.
func (m *Model) terminalStatus() zterm.Status {
	if m.exit.quitting {
		if m.exit.updateOnExit {
			return zterm.Status{
				State: zterm.StateWorking,
				App:   statusApp,
				Msg:   "Updating zeta",
			}
		}
		return zterm.ClearStatus("")
	}
	if m.panel.perm != nil {
		return zterm.Status{
			State: zterm.StateBlocked,
			Kind:  zterm.KindPermission,
			App:   statusApp,
			Msg:   permStatusMsg(m.panel.perm),
		}
	}
	if m.panel.ask != nil {
		return zterm.Status{
			State: zterm.StateBlocked,
			Kind:  zterm.KindQuestion,
			App:   statusApp,
			Msg:   askStatusMsg(m.panel.ask),
		}
	}
	if m.config.active && m.config.oauth != nil {
		if m.config.oauth.flow != nil {
			return zterm.Status{
				State: zterm.StateBlocked,
				Kind:  zterm.KindAuth,
				App:   statusApp,
				Msg:   oauthStatusMsg(&m.config),
			}
		}
		return zterm.Status{
			State: zterm.StateWorking,
			App:   statusApp,
			Msg:   "Starting sign-in",
		}
	}
	if m.busy() {
		return zterm.Status{
			State: zterm.StateWorking,
			App:   statusApp,
			Msg:   m.busyLabel(),
		}
	}
	if m.term.status.outcome == zterm.StateDone || m.term.status.outcome == zterm.StateError {
		return zterm.Status{
			State: m.term.status.outcome,
			App:   statusApp,
			Msg:   m.term.status.msg,
		}
	}
	return zterm.Status{
		State: zterm.StateIdle,
		App:   statusApp,
	}
}

func permStatusMsg(p *permissionPrompt) string {
	if p == nil {
		return ""
	}
	if c, ok := permission.ClassOf(p.name); ok {
		switch c {
		case permission.ClassBash:
			if cmd := clipStatusMsg(p.command); cmd != "" {
				return clipStatusMsg("Run " + cmd)
			}
			return "Run command?"
		case permission.ClassEdit:
			verb := "Edit"
			if p.name == tools.Write {
				verb = "Write"
			}
			if p.path != "" {
				return clipStatusMsg(verb + " " + p.path)
			}
			return verb + " file?"
		}
	}
	if p.name == tools.Read {
		if p.appr.Env {
			if p.path != "" {
				return clipStatusMsg("Read " + p.path)
			}
			return "Read file?"
		}
		dir := p.appr.Call.Dir
		if dir == "" {
			dir = p.path
		}
		if dir != "" {
			return clipStatusMsg("Access " + dir)
		}
		return "Access external directory?"
	}
	if label := clipStatusMsg(p.label); label != "" {
		return label
	}
	if p.name != "" {
		return clipStatusMsg("Allow " + p.name + "?")
	}
	return "Permission required"
}

func askStatusMsg(p *askPrompt) string {
	if p == nil {
		return ""
	}
	q, ok := p.current()
	if !ok {
		return "Waiting for answer"
	}
	text := clipStatusMsg(q.Question)
	if text == "" {
		text = clipStatusMsg(q.Header)
	}
	if text == "" {
		text = "Waiting for answer"
	}
	if n := len(p.questions); n > 1 {
		text = clipStatusMsg(fmt.Sprintf("(%d/%d) %s", p.qi+1, n, text))
	}
	return text
}

func oauthStatusMsg(d *configDialog) string {
	if d == nil || d.oauth == nil {
		return ""
	}
	name := d.focusID
	if pre, ok := d.findPreset(d.focusID); ok && pre.Name != "" {
		name = pre.Name
	}
	msg := "Sign in required"
	if name != "" {
		msg = "Sign in to " + name
	}
	if d.oauth.userCode != "" {
		msg += " (code " + d.oauth.userCode + ")"
	}
	return clipStatusMsg(msg)
}

// lastTurnDoneMsg extracts a concise single-line summary from the last agent
// reply in the just-finished turn, or "" when the turn produced no agent text.
func lastTurnDoneMsg(msgs []Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == RoleUser {
			break
		}
		if msgs[i].Role != RoleAgent {
			continue
		}
		if line := firstSummaryLine(msgs[i].Text); line != "" {
			return clipStatusMsg(line)
		}
	}
	return ""
}

func firstSummaryLine(s string) string {
	for _, raw := range strings.Split(s, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "```") {
			continue
		}
		// Trim leading markdown heading hashes ("## Done" -> "Done").
		if strings.HasPrefix(line, "#") {
			trimmed := strings.TrimLeft(line, "#")
			if strings.HasPrefix(trimmed, " ") {
				line = strings.TrimSpace(trimmed)
			}
		}
		if line != "" {
			return line
		}
	}
	return ""
}

// clipStatusMsg collapses whitespace into single spaces and trims to
// statusMsgMaxRunes runes with a trailing ellipsis.
func clipStatusMsg(s string) string {
	var b strings.Builder
	b.Grow(min(len(s), statusMsgMaxRunes))
	runes := 0
	pendingSpace := false
	truncated := false

	for _, r := range s {
		if unicode.IsSpace(r) {
			if b.Len() > 0 {
				pendingSpace = true
			}
			continue
		}
		if unicode.IsControl(r) {
			continue
		}
		need := 1
		if pendingSpace {
			need++
		}
		if runes+need > statusMsgMaxRunes {
			truncated = true
			break
		}
		if pendingSpace {
			b.WriteByte(' ')
			runes++
			pendingSpace = false
		}
		b.WriteRune(r)
		runes++
	}
	if !truncated {
		return b.String()
	}
	out := []rune(b.String())
	for len(out) >= statusMsgMaxRunes {
		out = out[:len(out)-1]
	}
	return strings.TrimRightFunc(string(out), unicode.IsSpace) + "…"
}
