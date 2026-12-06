package tui

import (
	"context"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/charmbracelet/x/ansi"

	"github.com/axispx/zeta/internal/gitdiff"
	"github.com/axispx/zeta/internal/tools"
)

// The changes panel is a read-only view of the working tree against HEAD, on
// the right of the chat: a file list over a diff. Git does the work off the UI
// goroutine; this file owns the panel's state, its keys and mouse, and how it
// takes width from the chat. changes_render.go draws it.

const (
	// changesMinTermW is the narrowest terminal that still fits the chat beside
	// the panel. Below it the panel replaces the chat while open.
	changesMinTermW = 110
	// The panel's share of a wide terminal, with resize bounds and keyboard step.
	changesDefaultShare = 0.40
	changesMinShare     = 0.25
	changesMaxShare     = 0.50
	changesResizeStep   = 0.05
	changesGitFor       = 10 * time.Second
	changesWheel        = 3 // rows per wheel notch over the diff
)

type changesPanel struct {
	open    bool
	focused bool // keys go to the panel instead of the composer
	loaded  bool // a file listing has arrived
	err     string

	widthShare       float64 // share of terminal width (0 = default), clamped to [25%, 50%]
	resizing         bool    // dragging the left border to resize
	resizeGrabOffset int     // pointer offset from the border column at drag start

	repo         *gitdiff.Repo
	files        []gitdiff.File
	sel, listTop int

	diff      gitdiff.Diff
	diffPath  string   // file the loaded diff belongs to; "" while loading
	diffErr   string   // non-empty when loading diffPath failed
	rows      []string // diff rendered at rowsW
	rowText   []string // per row: the code line's full text (see diffRows)
	rowCode   []bool
	rowOld    []int
	rowNew    []int
	rowHunk   []int
	gutterW   int
	drag      transcriptSel // drag-select over rows; cols are cells within a row
	rowsW     int
	rowsStale bool // rows predate the diff or the theme and must be rebuilt
	vp        viewport.Model

	listGen    int // newest listing request; older replies are dropped
	diffGen    int
	listCancel context.CancelFunc
	diffCancel context.CancelFunc
}

func (c *changesPanel) selected() (gitdiff.File, bool) {
	if c.sel < 0 || c.sel >= len(c.files) {
		return gitdiff.File{}, false
	}
	return c.files[c.sel], true
}

type changesListMsg struct {
	gen   int
	repo  *gitdiff.Repo
	files []gitdiff.File
	err   error
}

type changesDiffMsg struct {
	gen  int
	path string
	diff gitdiff.Diff
	err  error
}

func clampChangesShare(share float64) float64 {
	return max(min(share, changesMaxShare), changesMinShare)
}

func (c *changesPanel) share() float64 {
	if c.widthShare == 0 {
		return changesDefaultShare
	}
	return clampChangesShare(c.widthShare)
}

// changesWidthBounds returns the panel's [min, max] column count for a
// side-by-side terminal of width termW: at least 25% and at most 50%.
func changesWidthBounds(termW int) (minW, maxW int) {
	return (termW + 3) / 4, termW / 2
}

// changesFullscreen reports the narrow-terminal mode, where the open panel
// replaces the chat.
func (m *Model) changesFullscreen() bool {
	return m.changes.open && m.term.width < changesMinTermW
}

// changesWidth is the panel's column count: the whole terminal when it is
// fullscreen, otherwise its share of it (25%–50%), 0 when closed.
func (m *Model) changesWidth() int {
	switch {
	case !m.changes.open:
		return 0
	case m.changesFullscreen():
		return m.term.width
	}
	minW, maxW := changesWidthBounds(m.term.width)
	w := int(math.Round(float64(m.term.width) * m.changes.share()))
	return max(min(w, maxW), minW)
}

// setChangesShare updates the panel's width share (clamped to 25%–50%) and
// re-lays out when the rendered column count changes.
func (m *Model) setChangesShare(share float64) {
	prev := m.changesWidth()
	m.changes.widthShare = clampChangesShare(share)
	if m.changesWidth() != prev {
		m.relayoutForChanges()
	}
}

// resizeChangesBy adjusts the panel's share by delta. No-op in fullscreen mode.
func (m *Model) resizeChangesBy(delta float64) {
	if !m.changes.open || m.changesFullscreen() {
		return
	}
	m.setChangesShare(m.changes.share() + delta)
}

// resizeChangesTo resizes the panel to targetW columns (clamped to 25%–50%).
func (m *Model) resizeChangesTo(targetW int) {
	if !m.changes.open || m.changesFullscreen() || m.term.width <= 0 {
		return
	}
	m.setChangesShare(float64(targetW) / float64(m.term.width))
}

// mainW is the width left for the chat: transcript, input and footer.
func (m *Model) mainW() int {
	if m.changesFullscreen() {
		return m.term.width
	}
	return m.term.width - m.changesWidth()
}

// changesActive reports that keys belong to the panel. A permission or ask
// prompt always wins: the user has to be able to answer it.
func (m *Model) changesActive() bool {
	c := &m.changes
	return c.open && (c.focused || m.changesFullscreen()) && !m.inputBlocked()
}

func (m *Model) openChanges() tea.Cmd {
	c := &m.changes
	c.open, c.focused = true, true
	c.vp = viewport.New()
	c.vp.KeyMap = viewport.KeyMap{}
	m.relayoutForChanges()
	return tea.Batch(m.refreshChanges(), m.syncComposerFocus())
}

// toggleChanges is the ctrl+l action: open and focus the panel; from
// open-but-unfocused, focus it; from focused, close it.
func (m *Model) toggleChanges() tea.Cmd {
	c := &m.changes
	switch {
	case !c.open:
		return m.openChanges()
	case !c.focused && !m.changesFullscreen():
		return m.setChangesFocus(true)
	default:
		return m.closeChanges()
	}
}

// toggleChangesCommand is the "/diff" action: pure open/close toggle (typing
// "/diff" happens in the composer, so the panel is always unfocused when open).
func (m *Model) toggleChangesCommand() tea.Cmd {
	if m.changes.open {
		return m.closeChanges()
	}
	return m.openChanges()
}

func (m *Model) closeChanges() tea.Cmd {
	c := &m.changes
	if c.listCancel != nil {
		c.listCancel()
		c.listCancel = nil
	}
	if c.diffCancel != nil {
		c.diffCancel()
		c.diffCancel = nil
	}
	c.open, c.focused, c.resizing = false, false, false
	c.drag.clear()
	m.relayoutForChanges()
	return m.syncComposerFocus()
}

// setChangesFocus moves the keys between the panel and the composer.
func (m *Model) setChangesFocus(focused bool) tea.Cmd {
	m.changes.focused = focused
	return m.syncComposerFocus()
}

// syncComposerFocus keeps exactly one side looking live: the composer's cursor
// is blurred while the panel has the keys, and comes back when they return.
func (m *Model) syncComposerFocus() tea.Cmd {
	if m.changesActive() {
		m.composer.textarea.Blur()
		return nil
	}
	if !m.composer.textarea.Focused() {
		return m.composer.textarea.Focus()
	}
	return nil
}

// relayoutForChanges re-fits everything that depends on the chat's width. The
// transcript wraps to it, so it is repainted, not just resized.
func (m *Model) relayoutForChanges() {
	if !m.term.ready {
		return
	}
	m.syncChanges()
	m.refreshTranscript()
}

// syncChanges fits the diff viewport to the panel and rebuilds the rendered
// rows when the diff, theme or width changed.
func (m *Model) syncChanges() {
	c := &m.changes
	if !c.open {
		return
	}
	cw := max(m.changesWidth()-2, 1)
	g := changesGeometry(m.term.height, len(c.files))
	if c.diffPath != "" && (c.rowsStale || c.rowsW != cw) {
		if c.diffErr != "" {
			c.rows = renderDiffError(c.diffErr)
			c.rowText, c.rowCode, c.rowOld, c.rowNew, c.rowHunk, c.gutterW = nil, nil, nil, nil, nil, 0
		} else {
			r := renderDiffRows(c.diff, c.diffPath, cw, m.term.chrome)
			c.rows, c.rowText, c.rowCode, c.gutterW = r.lines, r.text, r.code, r.gutterW
			c.rowOld, c.rowNew, c.rowHunk = r.old, r.new, r.hunk
		}
		c.rowsW, c.rowsStale = cw, false
		c.drag.clear() // its rows are gone
	}
	c.vp.SetWidth(cw)
	c.vp.SetHeight(g.diffH)
	c.vp.SetContentLines(c.rows)
}

// refreshChanges re-reads the file list from git. Replies carry a generation so
// an older, slower read cannot overwrite a newer one.
func (m *Model) refreshChanges() tea.Cmd {
	c := &m.changes
	if !c.open {
		return nil
	}
	if c.listCancel != nil {
		c.listCancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), changesGitFor)
	c.listCancel = cancel
	c.listGen++
	gen, dir := c.listGen, m.session.WS.Abs
	return func() tea.Msg {
		defer cancel()
		repo, err := gitdiff.Open(ctx, dir)
		if err != nil {
			return changesListMsg{gen: gen, err: err}
		}
		files, err := repo.Files(ctx)
		return changesListMsg{gen: gen, repo: repo, files: files, err: err}
	}
}

func (m *Model) handleChangesList(msg changesListMsg) tea.Cmd {
	c := &m.changes
	if !c.open || msg.gen != c.listGen {
		return nil
	}
	c.loaded = true
	c.repo = msg.repo
	c.err = ""
	if msg.err != nil {
		c.err = "Not a git repository"
		if msg.err != gitdiff.ErrNotRepo {
			c.err = msg.err.Error()
		}
		msg.files = nil
	}

	// Keep the cursor on the same file when it is still changed.
	prev, hadPrev := c.selected()
	c.files = msg.files
	c.sel = 0
	if hadPrev {
		for i, f := range c.files {
			if f.Path == prev.Path {
				c.sel = i
				break
			}
		}
	}
	m.keepSelectionVisible()
	if len(c.files) == 0 {
		c.diffPath, c.diffErr, c.rows, c.rowText, c.rowCode = "", "", nil, nil, nil
		c.rowOld, c.rowNew, c.rowHunk = nil, nil, nil
		c.drag.clear()
		m.syncChanges()
		return nil
	}
	m.syncChanges()
	return m.loadChangesDiff()
}

// loadChangesDiff reads the selected file's diff. The old rows stay until it
// lands when it is the same file (a refresh), so the view does not flicker.
func (m *Model) loadChangesDiff() tea.Cmd {
	c := &m.changes
	f, ok := c.selected()
	if !ok || c.repo == nil {
		return nil
	}
	if c.diffPath != f.Path {
		c.diffPath, c.diffErr, c.rows, c.rowText, c.rowCode = "", "", nil, nil, nil
		c.rowOld, c.rowNew, c.rowHunk = nil, nil, nil
		c.drag.clear()
		c.vp.GotoTop()
	}
	if c.diffCancel != nil {
		c.diffCancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), changesGitFor)
	c.diffCancel = cancel
	c.diffGen++
	gen, repo := c.diffGen, c.repo
	return func() tea.Msg {
		defer cancel()
		d, err := repo.Diff(ctx, f)
		return changesDiffMsg{gen: gen, path: f.Path, diff: d, err: err}
	}
}

func (m *Model) handleChangesDiff(msg changesDiffMsg) {
	c := &m.changes
	if !c.open || msg.gen != c.diffGen {
		return
	}
	if msg.err != nil {
		c.diff = gitdiff.Diff{}
		c.diffPath, c.diffErr, c.rowsStale = msg.path, msg.err.Error(), true
		c.drag.clear()
		m.syncChanges()
		return
	}
	offset := c.vp.YOffset()
	c.diff, c.diffPath, c.diffErr, c.rowsStale = msg.diff, msg.path, "", true
	m.syncChanges()
	c.vp.SetYOffset(offset) // a refresh of the same file keeps its place
}

// keepSelectionVisible scrolls the file list so the selected row shows.
func (m *Model) keepSelectionVisible() {
	c := &m.changes
	listH := changesGeometry(m.term.height, len(c.files)).listH
	switch {
	case c.sel < c.listTop:
		c.listTop = c.sel
	case c.sel >= c.listTop+listH:
		c.listTop = c.sel - listH + 1
	}
	c.listTop = max(min(c.listTop, len(c.files)-listH), 0)
}

// selectChangesFile moves the cursor and loads that file's diff.
func (m *Model) selectChangesFile(i int) tea.Cmd {
	c := &m.changes
	i = max(min(i, len(c.files)-1), 0)
	if len(c.files) == 0 || i == c.sel {
		return nil
	}
	c.sel = i
	m.keepSelectionVisible()
	cmd := m.loadChangesDiff()
	m.syncChanges()
	return cmd
}

// handleChangesRoute claims a key press for the panel: every key while it has
// focus, and ctrl+l to bring it up.
func (m *Model) handleChangesRoute(msg tea.KeyPressMsg) (tea.Cmd, bool) {
	if m.inputBlocked() {
		return nil, false
	}
	if m.changesActive() {
		return m.handleChangesKey(msg), true
	}
	switch msg.String() {
	case "ctrl+l":
		return m.toggleChanges(), true
	case "tab":
		// Tab with nothing typed has no other job, so it mirrors the Tab that
		// leaves the panel. With text in the composer it keeps its own meanings
		// (queue a follow-up, complete a picker).
		if m.changes.open && !m.filterOverlayOpen() && !m.exclusiveJob() && m.composerIsEmpty() {
			return m.setChangesFocus(true), true
		}
	}
	return nil, false
}

func (m *Model) handleChangesKey(msg tea.KeyPressMsg) tea.Cmd {
	c := &m.changes
	switch msg.String() {
	case "up", "k", "ctrl+p":
		return m.selectChangesFile(c.sel - 1)
	case "down", "j", "ctrl+n":
		return m.selectChangesFile(c.sel + 1)
	case "left", "h", "+", "=":
		m.resizeChangesBy(changesResizeStep)
	case "right", "l", "-":
		m.resizeChangesBy(-changesResizeStep)
	case "pgup", "b":
		c.vp.PageUp()
	case "pgdown", "space", "f":
		c.vp.PageDown()
	case "ctrl+u":
		c.vp.HalfPageUp()
	case "ctrl+d":
		c.vp.HalfPageDown()
	case "home", "g":
		c.vp.GotoTop()
	case "end", "G":
		c.vp.GotoBottom()
	case "r":
		return m.refreshChanges()
	case "tab", "shift+tab":
		if !m.changesFullscreen() {
			if m.changesFullscreen() {
		return m.closeChanges()
	}
	return m.setChangesFocus(false)
		}
	case "esc", "ctrl+l", "q":
		return m.closeChanges()
	}
	return nil
}

// overChanges reports whether a terminal column lies in the panel.
func (m *Model) overChanges(x int) bool {
	return m.changes.open && (m.changesFullscreen() || x >= m.mainW())
}

// overChangesDivider reports whether x is on the panel's resizable left border
// (with one cell of slack on each side, both blank margins).
func (m *Model) overChangesDivider(x int) bool {
	if !m.changes.open || m.changesFullscreen() {
		return false
	}
	edge := m.mainW()
	return x >= edge-1 && x <= edge+1
}

// changesMouseBlocked reports whether a modal dialog or prompt owns the screen,
// so mouse events must not pass through to the changes panel underneath.
func (m *Model) changesMouseBlocked() bool {
	return m.picker.active || m.config.active || m.inputBlocked()
}

// handleChangesClick starts a border resize drag on the divider, focuses the
// panel on a click inside it and selects the file row under the pointer. A
// click on the chat takes focus back (and still reaches the chat).
func (m *Model) handleChangesClick(msg tea.MouseClickMsg) (tea.Cmd, bool) {
	c := &m.changes
	if !c.open || msg.Button != tea.MouseLeft || m.changesMouseBlocked() {
		return nil, false
	}
	if m.overChangesDivider(msg.X) {
		c.resizing = true
		c.resizeGrabOffset = msg.X - m.mainW()
		m.selection.sel.clear()
		c.drag.clear()
		return nil, true
	}
	if !m.overChanges(msg.X) {
		if c.focused {
			// The click still reaches the chat; only the blink command is
			// dropped, which leaves the cursor steady until the next key.
			m.setChangesFocus(false)
		}
		return nil, false
	}
	focusCmd := m.setChangesFocus(true)
	m.selection.sel.clear()
	g := changesGeometry(m.term.height, len(c.files))
	if row := msg.Y - g.listY; row >= 0 && row < g.listH && c.listTop+row < len(c.files) {
		return tea.Batch(focusCmd, m.selectChangesFile(c.listTop+row)), true
	}
	if p, ok := m.changesDiffPos(msg.X, msg.Y, false); ok {
		c.drag.start(p)
	}
	return focusCmd, true
}

// changesDiffPos maps a terminal point to a cell of the diff rows. Without
// clamp it misses anything outside the rendered rows; with clamp (a drag that
// has left them) it projects onto the nearest cell. Columns never fall in the
// gutter, so a selection starts at the text.
func (m *Model) changesDiffPos(x, y int, clamp bool) (selPos, bool) {
	c := &m.changes
	g := changesGeometry(m.term.height, len(c.files))
	visible := min(g.diffH, len(c.rows)-c.vp.YOffset())
	if visible < 1 {
		return selPos{}, false
	}
	// Rows start two cells in: the edge and a space.
	x0 := 0
	if !m.changesFullscreen() {
		x0 = m.mainW()
	}
	cw := max(m.changesWidth()-2, 1)
	row, col := y-g.diffY, x-x0-2
	if clamp {
		row = max(min(row, visible-1), 0)
		col = max(min(col, cw-1), 0)
	} else if row < 0 || row >= visible || col < 0 || col >= cw {
		return selPos{}, false
	}
	return selPos{line: c.vp.YOffset() + row, col: max(col, c.gutterW)}, true
}

// handleChangesMotion continues a border resize drag or extends a drag in the
// diff, scrolling when the pointer leaves it above or below.
func (m *Model) handleChangesMotion(msg tea.MouseMotionMsg) bool {
	c := &m.changes
	if c.resizing {
		if m.changesMouseBlocked() || m.changesFullscreen() {
			c.resizing = false
			return false
		}
		m.resizeChangesTo(m.term.width - (msg.X - c.resizeGrabOffset))
		return true
	}
	if !c.drag.dragging {
		return false
	}
	g := changesGeometry(m.term.height, len(c.files))
	switch {
	case msg.Y < g.diffY:
		c.vp.ScrollUp(1)
	case msg.Y >= g.diffY+g.diffH:
		c.vp.ScrollDown(1)
	}
	if p, ok := m.changesDiffPos(msg.X, msg.Y, true); ok {
		c.drag.dragTo(p)
	}
	return true
}

// handleChangesRelease ends a drag; the release position is authoritative
// because motion events can be sparse.
func (m *Model) handleChangesRelease(msg tea.MouseReleaseMsg) (tea.Cmd, bool) {
	c := &m.changes
	if msg.Button != tea.MouseLeft {
		return nil, false
	}
	if c.resizing {
		if !m.changesMouseBlocked() && !m.changesFullscreen() && !m.outsideTerminal(msg.X, msg.Y) {
			m.resizeChangesTo(m.term.width - (msg.X - c.resizeGrabOffset))
		}
		c.resizing = false
		return nil, true
	}
	if !c.drag.dragging {
		return nil, false
	}
	if !m.outsideTerminal(msg.X, msg.Y) {
		if p, ok := m.changesDiffPos(msg.X, msg.Y, true); ok {
			c.drag.dragTo(p)
		}
	}
	return m.finishChangesDrag(), true
}

// finishChangesDrag turns a finished drag into a snippet in the composer. A
// click that never moved selects nothing.
func (m *Model) finishChangesDrag() tea.Cmd {
	c := &m.changes
	c.resizing = false
	if !c.drag.dragging {
		return nil
	}
	moved := c.drag.moved()
	sel := c.selection()
	c.drag.clear()
	if !moved || sel.text == "" {
		return nil
	}
	return m.insertDiffSnippet(sel)
}

// diffSelection is code picked out of the diff, with where it came from.
type diffSelection struct {
	text        string
	first, last int  // line range, in the new file unless removed is set
	removed     bool // only removed lines were selected, so the numbers are the old file's
	diff        bool // text is the lines with +/- markers, not bare code
}

// selection is what the drag picked up. Selecting any added or removed line
// quotes it as a unified diff of whole lines, so what changed stays clear;
// selecting only unchanged lines quotes the code, cut at the cells, with a row
// that is cut short on screen taken whole.
func (c *changesPanel) selection() diffSelection {
	if !c.drag.has() {
		return diffSelection{}
	}
	start, end := c.drag.normalized()
	var rows []int // the code rows in the range
	changed := false
	for li := max(start.line, 0); li <= end.line && li < len(c.rows); li++ {
		if li >= len(c.rowCode) || !c.rowCode[li] {
			continue
		}
		rows = append(rows, li)
		if (c.rowOld[li] == 0) != (c.rowNew[li] == 0) {
			changed = true
		}
	}
	if changed {
		sel := diffSelection{text: c.markedText(rows), diff: true}
		sel.first, sel.last, sel.removed = c.lineRange(rows)
		return sel
	}
	sel := c.codeSelection(rows, start, end)
	sel.first, sel.last, _ = c.lineRange(rows)
	return sel
}

// lineRange is the span of line numbers the rows cover: in the new file, or in
// the old one (removed set) when every row was removed and has no new number.
func (c *changesPanel) lineRange(rows []int) (first, last int, removed bool) {
	span := func(nums []int) (lo, hi int) {
		for _, n := range nums {
			if n == 0 {
				continue
			}
			if lo == 0 || n < lo {
				lo = n
			}
			hi = max(hi, n)
		}
		return lo, hi
	}
	var olds, news []int
	for _, r := range rows {
		olds, news = append(olds, c.rowOld[r]), append(news, c.rowNew[r])
	}
	if lo, hi := span(news); lo > 0 {
		return lo, hi, false
	}
	lo, hi := span(olds)
	return lo, hi, true
}

// codeSelection quotes unchanged lines as plain code.
func (c *changesPanel) codeSelection(rows []int, start, end selPos) diffSelection {
	visibleW := max(c.rowsW-c.gutterW, 1) // text cells a row shows
	var parts []string
	for _, li := range rows {
		text := c.rowText[li]
		from, to := 0, ansi.StringWidth(text)
		if li == start.line {
			from = max(start.col-c.gutterW, 0)
		}
		if li == end.line {
			if e := end.col + 1 - c.gutterW; e < visibleW {
				to = min(e, to)
			}
		}
		if from >= to {
			if text == "" && li > start.line && li < end.line {
				parts = append(parts, "") // a blank line inside the selection
			}
			continue
		}
		parts = append(parts, strings.TrimRight(ansi.Cut(text, from, to), " "))
	}
	return diffSelection{text: strings.Trim(strings.Join(parts, "\n"), "\n")}
}

// markedText writes whole rows with their diff marker, ' ', '+' or '-'. Where
// the rows jump from one hunk to another a "..." line says lines are missing.
func (c *changesPanel) markedText(rows []int) string {
	var b strings.Builder
	for i, r := range rows {
		if i > 0 && c.rowHunk[r] != c.rowHunk[rows[i-1]] {
			b.WriteString("...\n")
		}
		marker := " "
		switch {
		case c.rowOld[r] == 0:
			marker = "+"
		case c.rowNew[r] == 0:
			marker = "-"
		}
		b.WriteString(marker + c.rowText[r] + "\n")
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// diffSnippetPath names the selected file the way the agent will find it: from
// the working directory when the file is under it, else from the repo root.
func (m *Model) diffSnippetPath() string {
	c := &m.changes
	f, ok := c.selected()
	if !ok {
		return ""
	}
	if c.repo == nil || c.repo.Root == "" || m.session.WS.Abs == "" {
		return f.Path
	}
	abs := filepath.Join(c.repo.Root, filepath.FromSlash(f.Path))
	rel, err := filepath.Rel(m.session.WS.Abs, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return filepath.ToSlash(abs)
	}
	return filepath.ToSlash(rel)
}

// diffSnippetHeader says where a selection is, in the form the agent already
// reads from file mentions and IDE references: "@path#L12-18". A path with
// spaces cannot be a mention token, so it is quoted instead. Lines that were
// only removed are numbered in the old file, and say so: the file on disk no
// longer has them.
func diffSnippetHeader(path string, sel diffSelection) string {
	if sel.first > 0 {
		path += "#L" + strconv.Itoa(sel.first)
		if sel.last > sel.first {
			path += "-" + strconv.Itoa(sel.last)
		}
	}
	header := "@" + path
	if strings.ContainsAny(path, " \t") {
		header = backtickWrap(path, "")
	}
	if sel.removed && sel.first > 0 {
		header += " (removed)"
	}
	return header
}

// insertDiffSnippet quotes a selection into the composer under a header that
// says where it is, and leaves the cursor on a fresh line below it. It always
// goes at the end of the draft, wherever the cursor was. Selected
// changes go in as a diff block, with +/- markers, so what changed stays clear.
// One unchanged line stays inline after the header; more become a fenced block
// in the file's language.
func (m *Model) insertDiffSnippet(sel diffSelection) tea.Cmd {
	header := diffSnippetHeader(m.diffSnippetPath(), sel)
	// The composer is not where the user's attention was, so its cursor could be
	// anywhere in the draft. A quote belongs at the end, with the cursor after it.
	m.composer.textarea.MoveToEnd()

	var snippet string
	switch {
	case sel.diff:
		snippet = header + "\n" + codeFence(sel.text, "diff") + "\n"
	case strings.Contains(sel.text, "\n"):
		snippet = header + "\n" + backtickWrap(sel.text, fenceLanguage(m.changes.diffPath)) + "\n"
	default:
		snippet = header + " " + backtickWrap(sel.text, "") + "\n"
	}
	if m.needsSpaceBeforeInsert() { // the cursor sits after text: start a fresh line
		snippet = "\n" + snippet
	}
	before := m.composer.textarea.Value()
	m.composer.textarea.InsertString(snippet)
	m.notePromptEdit(before)
	var cmd tea.Cmd
	if m.changesFullscreen() {
		cmd = m.closeChanges()
	} else {
		cmd = m.setChangesFocus(false)
	}
	m.afterComposerChange()
	return cmd
}

// fenceLanguage is the info string for a code fence around a file's lines.
func fenceLanguage(path string) string {
	if lx := lexers.Match(path); lx != nil {
		if aliases := lx.Config().Aliases; len(aliases) > 0 {
			return aliases[0]
		}
	}
	return ""
}

// backtickWrap quotes code for markdown: one line becomes an inline span, more
// become a fenced block tagged lang.
func backtickWrap(text, lang string) string {
	if strings.Contains(text, "\n") {
		return codeFence(text, lang)
	}
	fence := strings.Repeat("`", longestBacktickRun(text)+1)
	if strings.HasPrefix(text, "`") || strings.HasSuffix(text, "`") {
		text = " " + text + " " // a span may not touch the delimiter's own character
	}
	return fence + text + fence
}

// codeFence is a fenced block, even for one line. The fence is longer than any
// run of backticks in the text, so code that contains them still round-trips.
func codeFence(text, lang string) string {
	fence := strings.Repeat("`", max(longestBacktickRun(text)+1, 3))
	return fence + lang + "\n" + text + "\n" + fence
}

func longestBacktickRun(text string) int {
	run, longest := 0, 0
	for _, r := range text {
		if r == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	return longest
}

// handleChangesWheel scrolls the file list when the pointer is over it (and it
// overflows), otherwise scrolls the diff viewport.
func (m *Model) handleChangesWheel(msg tea.MouseWheelMsg) bool {
	if !m.overChanges(msg.X) || m.changesMouseBlocked() {
		return false
	}
	c := &m.changes
	g := changesGeometry(m.term.height, len(c.files))
	if msg.Y >= g.listY && msg.Y < g.listY+g.listH && len(c.files) > g.listH {
		maxTop := len(c.files) - g.listH
		switch msg.Button {
		case tea.MouseWheelUp:
			c.listTop = max(c.listTop-1, 0)
		case tea.MouseWheelDown:
			c.listTop = min(c.listTop+1, maxTop)
		}
		return true
	}
	switch msg.Button {
	case tea.MouseWheelUp:
		c.vp.ScrollUp(changesWheel)
	case tea.MouseWheelDown:
		c.vp.ScrollDown(changesWheel)
	}
	return true
}

// refreshChangesAfter re-reads the tree after a tool that can modify it.
func (m *Model) refreshChangesAfter(tool string) tea.Cmd {
	switch tool {
	case tools.Edit, tools.Write, tools.Bash:
		return m.refreshChanges()
	}
	return nil
}

// withChanges lays the panel beside the chat. The chat is cut or padded to its
// column so a short or ragged block cannot pull the panel out of place.
func (m *Model) withChanges(chat string) string {
	if !m.changes.open || m.changesFullscreen() {
		return chat
	}
	h := m.term.height
	left := fitBlock(chat, m.mainW(), h)
	right := m.renderChanges(m.changesWidth(), h, true)
	rows := make([]string, h)
	lrows, rrows := strings.Split(left, "\n"), strings.Split(right, "\n")
	for i := range rows {
		rows[i] = lrows[i] + rrows[i]
	}
	return strings.Join(rows, "\n")
}

// fitBlock forces s to exactly w columns by h rows.
func fitBlock(s string, w, h int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > h {
		lines = lines[len(lines)-h:] // the input and footer sit at the bottom
	}
	for len(lines) < h {
		lines = append(lines, "")
	}
	for i, l := range lines {
		l = ansi.Truncate(l, w, "")
		if pad := w - ansi.StringWidth(l); pad > 0 {
			l += strings.Repeat(" ", pad)
		}
		lines[i] = l
	}
	return strings.Join(lines, "\n")
}
