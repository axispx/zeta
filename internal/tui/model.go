// Package tui is the terminal UI for zeta.
//
// Model is the root Bubble Tea model: it routes messages, composes the frame,
// and owns the interaction surfaces around the transcript — the composer, the
// follow-up queue, the input-row panels that gate tool calls (permission, ask),
// and the picker, config, and overlay views. The session and every
// decision a turn needs live in internal/harness; this package renders that
// state and reports the user's answer back.
package tui

import (
	"image/color"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"

	"github.com/axispx/zeta/internal/config"
	"github.com/axispx/zeta/internal/harness"
	"github.com/axispx/zeta/internal/permission"
	"github.com/axispx/zeta/internal/policy"
	"github.com/axispx/zeta/internal/session"
	"github.com/axispx/zeta/internal/styles"
	"github.com/axispx/zeta/internal/todo"
	"github.com/axispx/zeta/internal/workspace"
)

const (
	inputMinHeight   = 1
	inputMaxHeight   = 8    // visible rows; grows then scrolls
	inputMaxContent  = 500  // total visual lines before input is blocked
	inputPrompt      = "→ " // list selection pointer
	composerPrompt   = "❯ " // composer glyph; same width as inputPrompt
	inputPromptWidth = 2    // lipgloss width of inputPrompt
	minTermW         = 20
	minTranscriptH   = 3
	minInputInnerW   = 10
)

// Model is the root Bubble Tea model for zeta
type Model struct {
	session harness.Session

	// Screen regions, top to bottom.
	transcript transcript
	queue      queue
	panel      panel
	composer   composer

	// Live interaction state.
	turn      turn
	spinner   spinner.Model
	selection selection
	escClear  escClear
	overlay   filterOverlay
	picker    pickerState
	config    configDialog

	// changes is the working-tree diff panel beside the chat.
	changes changesPanel

	// Terminal environment and process lifecycle.
	term term
	exit exit
}

// term is what the terminal told us about itself: geometry from
// tea.WindowSizeMsg and chrome from tea.BackgroundColorMsg. Those messages are
// the only writers, so every layout and render sees the same ambient snapshot.
type term struct {
	width  int
	height int
	ready  bool          // first WindowSizeMsg seen; layout is meaningless before
	chrome styles.Chrome // panels/ink derived from the terminal background
	status termStatus    // OSC 7501 program status tracking
}

// exit is why the process is winding down, if it is. quitting gates rendering
// and message handling; updateOnExit tells main to apply the release and
// relaunch instead of just leaving.
type exit struct {
	quitting     bool
	updateOnExit bool // /update: quit so main updates in the CLI and relaunches
}

// Options controls how the TUI starts a session.
type Options struct {
	ResumeID string        // non-empty → open that session
	Picker   bool          // true → open session list on start
	Rules    policy.Policy // persisted permission rules (loaded by main)
}

// newTranscriptViewport builds the transcript's viewport. New and the test
// model both come through here: a test viewport configured differently would
// silently exercise a viewport the program never shows.
func newTranscriptViewport() viewport.Model {
	vp := viewport.New()
	vp.MouseWheelEnabled = true
	vp.MouseWheelDelta = 5 // bubbles default is 3
	// SoftWrap stays off: setContent pre-wraps rows with wrapContentLines, the same
	// helper drag selection extracts with, so viewport display rows, TotalLineCount,
	// and selection lines are one list. Leaving SoftWrap on made the viewport
	// recompute ansi.StringWidth for every line on every paint (calculateLine, which
	// every SetContent/AtBottom/GotoBottom/View/TotalLineCount call walks), and that
	// walk — not our rendering — dominated streaming repaints on long sessions.
	vp.SoftWrap = false
	// Keep only pgup/pgdn — default keymap also binds j/k/f/space/b/u/d/h/l,
	// which steals those chars from the input and scrolls the transcript.
	vp.KeyMap = viewport.KeyMap{
		PageDown: key.NewBinding(key.WithKeys("pgdown")),
		PageUp:   key.NewBinding(key.WithKeys("pgup")),
	}
	return vp
}

// New creates the initial TUI model.
func New(cfg config.Config, opts Options) (*Model, error) {
	ta := textarea.New()
	ta.Placeholder = ""
	ta.CharLimit = 0
	ta.ShowLineNumbers = false
	ta.DynamicHeight = true
	ta.MinHeight = inputMinHeight
	ta.MaxHeight = inputMaxHeight
	// Without MaxContentHeight, MaxHeight also caps content (no scroll). Set it
	// so MaxHeight is only the visible viewport and overflow scrolls.
	ta.MaxContentHeight = inputMaxContent
	ta.SetHeight(inputMinHeight)
	// Prompt only on the first visual line; continuation lines stay blank but
	// keep the same gutter width so text stays aligned.
	ta.SetPromptFunc(inputPromptWidth, func(info textarea.PromptInfo) string {
		if info.LineNumber == 0 {
			return composerPrompt
		}
		return ""
	})
	// shift+enter needs Kitty keyboard protocol (or CSI-u / modifyOtherKeys).
	// ctrl+j is the universal fallback: LF (0x0A) is distinct from Enter's CR (0x0D).
	// alt+enter is common on macOS when Option-as-Meta is on.
	ta.KeyMap.InsertNewline = key.NewBinding(
		key.WithKeys("shift+enter", "ctrl+j", "alt+enter"),
		key.WithHelp("shift+enter", "newline"),
	)

	ta.Focus()

	vp := newTranscriptViewport()

	ws := workspace.Load()
	opts.Rules.Root = ws.Abs
	m := &Model{
		transcript: transcript{viewport: vp, mainCache: &mainViewCache{}},
		composer:   composer{textarea: ta},
		session: harness.Session{
			WS:     ws,
			Cfg:    cfg,
			Grants: &permission.Session{},
			Rules:  permission.NewRules(opts.Rules),
			Todos:  todo.NewStore(),
		},
		spinner: spinner.New(spinner.WithSpinner(spinner.MiniDot)),
	}
	m.composer.promptHist.reset()
	applyTextareaStyles(&m.composer.textarea)
	m.session.ReloadMemory()
	m.session.ApplyClient()

	if opts.ResumeID != "" {
		sess, recs, err := session.OpenID(ws.Abs, opts.ResumeID)
		if err != nil {
			return nil, err
		}
		m.applySession(sess, recs, nil)
		return m, nil
	}

	if sess, err := session.New(ws.Abs); err != nil {
		m.transcript.messages = []Message{{Role: RoleError, Text: "session: " + err.Error()}}
		m.session.SeedTodos(nil)
	} else {
		m.session.SetLog(sess)
		m.session.SeedTodos(nil)
	}
	if opts.Picker {
		m.openPicker()
	}
	return m, nil
}

func (m *Model) applyPanels(termBg color.Color, dark bool) {
	m.term.chrome = styles.NewChrome(termBg, dark)
	applyTextareaStyles(&m.composer.textarea)
	// User bubbles bake chrome into the prefix; rebuild on theme change.
	m.transcript.invalidate()
	m.changes.rowsStale = true // diff tints come from the terminal background
	m.syncChanges()
}

// Init implements tea.Model.
func (m *Model) Init() tea.Cmd {
	return tea.Batch(
		textarea.Blink,
		tea.RequestBackgroundColor,
		m.initTerminalStatus(),
		checkUpdateCmd(),
		refreshModelsCmd(m.session.Cfg.Clone()),
		m.dreamCmd(),
	)
}

// Update implements tea.Model.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if _, ok := msg.(tea.RawMsg); ok {
		return m, nil
	}
	m.prepareTerminalStatus(msg)
	cmd := m.update(msg)
	return m, m.finishTerminalStatus(cmd)
}

func (m *Model) update(msg tea.Msg) tea.Cmd {
	var (
		taCmd tea.Cmd
		vpCmd tea.Cmd
	)

	switch msg := msg.(type) {
	case tea.BackgroundColorMsg:
		m.applyPanels(msg, msg.IsDark())
		m.refreshTranscript()
		return nil

	case tea.FocusMsg:
		m.session.RefreshWorkspace()
		if m.config.active {
			return nil
		}
		// Files may have changed while the terminal was in the background.
		focus := m.composer.textarea.Focus()
		if m.changesActive() {
			m.composer.textarea.Blur() // the panel has the keys
			focus = nil
		}
		return tea.Batch(focus, m.refreshChanges())

	case tea.BlurMsg:
		// Pointer/focus left the terminal mid-drag → finish like mouse-up.
		cmd := tea.Batch(m.finishSelectionDrag(), m.finishChangesDrag())
		m.composer.textarea.Blur()
		return cmd

	case escClearExpiredMsg:
		m.handleEscClearExpired(msg)
		return nil

	case copyFlashMsg:
		if msg.gen == m.selection.copyFlashGen {
			m.selection.copyFlash = false
		}
		return nil

	case tea.WindowSizeMsg:
		m.term.width = msg.Width
		m.term.height = msg.Height
		m.term.ready = true
		var focusCmd tea.Cmd
		if m.changes.open {
			if m.changesFullscreen() {
				m.changes.resizing = false
			}
			m.keepSelectionVisible()
			m.syncChanges()
			if !m.config.active && !m.picker.active {
				focusCmd = m.syncComposerFocus()
			}
		}
		m.refreshTranscript()
		return focusCmd

	case changesListMsg:
		return m.handleChangesList(msg)

	case changesDiffMsg:
		m.handleChangesDiff(msg)
		return nil

	case sessionTitleMsg:
		m.session.TitlePending = false
		if msg.err == nil {
			_ = m.session.ApplyTitle(msg.name)
		}
		return nil

	case compactDoneMsg:
		return m.handleCompactDone(msg)

	case updateAvailableMsg:
		m.handleUpdateAvailable(msg)
		return nil

	case modelsRefreshedMsg:
		m.handleModelsRefreshed(msg)
		return nil

	case dreamDoneMsg:
		m.handleDreamDone(msg)
		return nil

	case authRetryResultMsg:
		return m.handleAuthRetryResult(msg)

	case planUsageMsg:
		m.handlePlanUsage(msg)
		return nil

	case fileListMsg:
		m.applyFileListMsg(msg)
		return nil

	case spinner.TickMsg:
		if !m.busy() {
			return nil
		}
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return cmd

	case streamPaintMsg:
		m.handleStreamPaint(msg)
		return nil

	default:
		if cmd, ok := m.dispatchTurnMsg(msg); ok {
			return cmd
		}
	}

	switch msg := msg.(type) {
	case tea.MouseClickMsg:
		if cmd, ok := m.handleChangesClick(msg); ok {
			return cmd
		}
		if m.handleJumpClick(msg) {
			return nil
		}
		if cmd, ok := m.handlePanelClick(msg); ok {
			m.selection.sel.clear()
			return cmd
		}
		if cmd, ok := m.handleSelectionMouse(msg); ok {
			return cmd
		}

	case tea.MouseMotionMsg:
		if m.handleChangesMotion(msg) {
			return nil
		}
		if cmd, ok := m.handleSelectionMouse(msg); ok {
			return cmd
		}
		if m.handlePanelMotion(msg) {
			return nil
		}

	case tea.MouseReleaseMsg:
		if cmd, ok := m.handleChangesRelease(msg); ok {
			return cmd
		}
		if cmd, ok := m.handleSelectionMouse(msg); ok {
			return cmd
		}

	case tea.MouseWheelMsg:
		if m.handleChangesWheel(msg) {
			return nil
		}
		if m.transcript.rejectEdgeScroll(msg) { // trackpad momentum past top/bottom
			m.handleSelectionMouse(msg) // still cancel drag
			return nil
		}
		m.handleSelectionMouse(msg) // cancel drag; fall through to viewport scroll

	case tea.PasteMsg:
		if m.config.active || m.picker.active || m.inputBlocked() || m.exclusiveJob() {
			break
		}
		// Path attach only; plain text falls through to the textarea.
		if m.handleBracketPaste(msg.Content) {
			return nil
		}

	case tea.KeyPressMsg:
		if m.escClear.armed && !isEscKey(msg) {
			m.escClear.armed = false // any other key abandons the double-Esc
		}
		switch {
		case msg.String() == "ctrl+c":
			return m.handleCtrlC()
		case m.config.active:
			cmd, _ := m.updateConfigDialog(msg)
			return cmd
		case m.picker.active:
			return m.handlePickerKey(msg)
		default:
			if cmd, ok := m.handleChangesRoute(msg); ok {
				return cmd
			}
			if cmd, ok := m.handlePanelKey(msg); ok {
				return cmd
			}
			if cmd, ok := m.handleOverlayKey(msg); ok {
				return cmd
			}
		}
		// Priority: esc → compact block → queue/recall →
		// paste → prompt history → plain Enter.
		// Overlay nav/commit already handled above via handleOverlayKey.
		switch {
		case msg.String() == "esc" || msg.Code == tea.KeyEscape:
			if m.selection.sel.has() {
				m.selection.sel.clear()
				return nil
			}
			if m.jumpVisible() {
				m.jumpToBottom()
				return nil
			}
			// Pending steers interrupt the turn and go out now; otherwise
			// Esc cancels and anything waiting returns to the composer.
			if m.turn.current != nil && m.turn.current.steers.len() > 0 {
				return m.interruptWithSteers()
			}
			if m.tryInterrupt() {
				m.escClear.armed = false
				return nil
			}
			return m.escWhenIdle()
		case m.exclusiveJob():
			// Block input while compaction runs.
			return nil
		case msg.String() == "shift+tab":
			m.toggleAcceptEdits()
			return nil
		case msg.String() == "tab" && m.turn.current != nil && !m.composerIsEmpty():
			return m.queueInput()
		case msg.String() == "alt+up" && m.queue.hasState():
			m.recallQueued()
			return nil
		case msg.String() == "alt+down" && m.queue.recalled != nil:
			m.recallNewerQueued()
			return nil
		case isPasteKey(msg):
			if !m.inputBlocked() {
				m.handleClipboardPaste()
				return nil
			}
		}
		if m.handlePromptHistoryKey(msg) {
			return nil
		}
		// Plain Enter only. Never steal shift/alt/ctrl+enter (newlines).
		if msg.Code == tea.KeyEnter && msg.Mod == 0 {
			return m.submitInput()
		}
	}

	if m.config.active {
		if cmd, handled := m.updateConfigDialog(msg); handled {
			return cmd
		}
		// Unhandled (e.g. already consumed above): keep modal closed to outer chrome.
		return nil
	}

	prevH := m.composer.textarea.Height()
	typed := false
	if !m.picker.active && !m.inputBlocked() {
		before := m.composer.textarea.Value()
		m.composer.textarea, taCmd = m.composer.textarea.Update(msg)
		m.notePromptEdit(before)
		if m.composer.textarea.Value() != before {
			typed = true
			m.syncPendingImages()
		}
		m.syncTextareaStyles()
		if m.composer.textarea.Height() != prevH {
			m.refreshTranscript()
		}
	}
	ovCmd := m.syncOverlayFor(typed)
	m.transcript.viewport, vpCmd = m.transcript.viewport.Update(msg)
	return tea.Batch(taCmd, vpCmd, ovCmd)
}
