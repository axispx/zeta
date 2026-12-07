package tui

import (
	"fmt"
	"image/color"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	chromastyles "github.com/alecthomas/chroma/v2/styles"
	"github.com/charmbracelet/x/ansi"

	"github.com/axispx/zeta/internal/gitdiff"
	"github.com/axispx/zeta/internal/styles"
)

// maxDiffRows bounds how many diff rows are rendered for one file. A generated
// or vendored file can run to hundreds of thousands of lines; the panel is for
// reading, and the first screens are what matter.
const maxDiffRows = 5000

// diffTabWidth is how far a tab expands in diff rows.
const diffTabWidth = 4

// changesGeom is the vertical layout of the panel, in rows from its top:
//
//	0        summary ("7 files changed +27 -98")
//	1        blank
//	listY…   file list (listH rows)
//	         rule
//	         selected path
//	         rule
//	diffY…   diff viewport (diffH rows, to the bottom edge)
type changesGeom struct {
	listY, listH int
	diffY, diffH int
}

const (
	changesListMin    = 3 // rows the file list keeps on a short terminal
	changesListMax    = 8 // and the most it takes on a tall one
	changesHeaderRows = 2 // summary + blank
	changesChromeRows = 3 // rule, path, rule
)

// changesGeometry splits height between the file list and the diff. The list
// takes what it needs up to changesListMax rows (fewer on a short terminal), so
// a long file list scrolls instead of crowding the diff out.
func changesGeometry(height, files int) changesGeom {
	body := max(height-changesHeaderRows-changesChromeRows, 2)
	listH := min(max(files, 1), min(max(body/5, changesListMin), changesListMax))
	diffH := max(body-listH, 1)
	return changesGeom{
		listY: changesHeaderRows,
		listH: listH,
		diffY: changesHeaderRows + listH + 3,
		diffH: diffH,
	}
}

// renderChanges draws the panel into exactly width x height cells. With a
// border the left edge is a rule that separates it from the chat.
func (m *Model) renderChanges(width, height int, border bool) string {
	c := &m.changes
	cw := max(width-2, 1)
	g := changesGeometry(height, len(c.files))

	blank := strings.Repeat(" ", cw)
	lines := make([]string, 0, height)
	add := func(s string) { lines = append(lines, s) }

	add(m.changesSummary())
	add(blank)

	if len(c.files) == 0 {
		add(styles.SystemMsg.Render(c.emptyMessage()))
	} else {
		end := min(c.listTop+g.listH, len(c.files))
		for i := c.listTop; i < end; i++ {
			add(changesFileRow(c.files[i], i == c.sel, cw))
		}
	}
	for len(lines) < g.listY+g.listH {
		add(blank)
	}

	rule := lipgloss.NewStyle().Foreground(styles.Dim).Render(strings.Repeat("─", cw))
	add(rule)
	add(c.pathHeader(cw))
	add(rule)

	if c.vp.Height() > 0 && len(c.rows) > 0 {
		view := c.vp.View()
		if c.drag.has() {
			start, end := c.drag.normalized()
			view = highlightDiffSelection(view, c.vp.YOffset(), c.gutterW, start, end)
		}
		for _, row := range strings.Split(view, "\n") {
			add(row)
		}
	}
	for len(lines) < height {
		add(blank)
	}
	lines = lines[:height]

	// The left edge is the focus and resize cue: heavy while dragging the
	// border, normal weight while the panel has the keys, dim while the chat
	// (or a prompt) does.
	prefix := "  "
	if border {
		edge := "│"
		switch {
		case c.resizing:
			edge = lipgloss.NewStyle().Bold(true).Render("┃")
		case !m.changesActive():
			edge = lipgloss.NewStyle().Foreground(styles.Dim).Render(edge)
		}
		prefix = edge + " "
	}
	for i, l := range lines {
		l = ansi.Truncate(l, cw, "")
		if pad := cw - ansi.StringWidth(l); pad > 0 {
			l += strings.Repeat(" ", pad)
		}
		lines[i] = prefix + l
	}
	return strings.Join(lines, "\n")
}

func (m *Model) changesSummary() string {
	c := &m.changes
	if len(c.files) == 0 {
		return styles.OverlayHeader.Render("Changes")
	}
	var adds, dels int
	for _, f := range c.files {
		adds += f.Added
		dels += f.Deleted
	}
	noun := "files"
	if len(c.files) == 1 {
		noun = "file"
	}
	return styles.OverlayHeader.Render(strconv.Itoa(len(c.files))) + " " + noun + " changed " + countsText(adds, dels)
}

// countsText is "+A -D", leaving out a side that is zero.
func countsText(adds, dels int) string {
	var parts []string
	if adds > 0 {
		parts = append(parts, styles.DiffAdd.Render("+"+strconv.Itoa(adds)))
	}
	if dels > 0 {
		parts = append(parts, styles.DiffDel.Render("-"+strconv.Itoa(dels)))
	}
	return strings.Join(parts, " ")
}

// changesFileRow is one line of the file list: pointer, path, right-aligned
// counts.
func changesFileRow(f gitdiff.File, selected bool, width int) string {
	counts := countsText(f.Added, f.Deleted)
	switch {
	case f.Binary:
		counts = styles.OverlayHint.Render("binary")
	case counts == "":
		counts = styles.OverlayHint.Render(string(rune(f.Status)))
	}

	pointer := "  "
	if selected {
		pointer = lipgloss.NewStyle().Bold(true).Render("▸ ")
	}
	pathW := max(width-lipgloss.Width(pointer)-lipgloss.Width(counts)-1, 1)

	path := f.Path
	if w := ansi.StringWidth(path); w > pathW {
		path = "…" + ansi.TruncateLeft(path, w-pathW+1, "")
	}
	dir, base := "", path
	if i := strings.LastIndex(path, "/"); i >= 0 {
		dir, base = path[:i+1], path[i+1:]
	}
	baseStyle := lipgloss.NewStyle()
	if selected {
		baseStyle = baseStyle.Bold(true)
	}
	if f.Status == gitdiff.Deleted {
		baseStyle = baseStyle.Strikethrough(true)
	}
	text := styles.DiffFile.Render(dir) + baseStyle.Render(base)
	gap := max(width-lipgloss.Width(pointer)-lipgloss.Width(text)-lipgloss.Width(counts), 1)
	return pointer + text + strings.Repeat(" ", gap) + counts
}

// pathHeader names the file whose diff is below.
func (c *changesPanel) pathHeader(width int) string {
	f, ok := c.selected()
	if !ok {
		return ""
	}
	text := f.Path
	if f.OldPath != "" {
		text = f.OldPath + " → " + f.Path
	}
	if w := ansi.StringWidth(text); w > width {
		text = "…" + ansi.TruncateLeft(text, w-width+1, "")
	}
	return styles.OverlayHeader.Render(text)
}

func (c *changesPanel) emptyMessage() string {
	switch {
	case c.err != "":
		return c.err
	case !c.loaded:
		return "Loading…"
	default:
		return "No changes"
	}
}

// diffRows is a rendered diff plus what drag-select needs to copy from it.
type diffRows struct {
	lines   []string // display rows, exactly the render width wide
	text    []string // code rows: the line's full text, untruncated; "" otherwise
	code    []bool   // whether row i is a line of code (not a separator or note)
	old     []int    // row's line number in the old file, 0 if it has none
	new     []int    // and in the new file
	hunk    []int    // which hunk of the diff the row is from, -1 for notes
	gutterW int      // cells before the text: line number, marker
}

func (r *diffRows) note(line string) {
	r.lines = append(r.lines, line)
	r.text = append(r.text, "")
	r.code = append(r.code, false)
	r.old = append(r.old, 0)
	r.new = append(r.new, 0)
	r.hunk = append(r.hunk, -1)
}

func renderDiffError(msg string) []string {
	raw := strings.Split(strings.TrimRight(msg, "\n"), "\n")
	out := make([]string, 0, len(raw))
	for _, line := range raw {
		out = append(out, styles.SystemMsg.Render(sanitizeDiffText(line)))
	}
	return out
}

// highlightDiffSelection paints the active drag range over the diff viewport,
// keeping the line-number gutter unhighlighted on multi-line selections.
func highlightDiffSelection(frame string, yOffset, gutterW int, start, end selPos) string {
	if frame == "" {
		return frame
	}
	lines := strings.Split(frame, "\n")
	for i := range lines {
		li := yOffset + i
		if li < start.line || li > end.line {
			continue
		}
		from, to, ok := selCols(ansi.StringWidth(lines[i]), li, start, end)
		if !ok {
			continue
		}
		from = max(from, gutterW)
		if from >= to {
			continue
		}
		lines[i] = lipgloss.StyleRanges(lines[i], lipgloss.NewRange(from, to, styles.Selection))
	}
	return strings.Join(lines, "\n")
}

// buildDiffRows renders a diff as display rows exactly width cells wide: a
// line-number gutter, the +/- marker, then the syntax-highlighted text. Added
// and removed rows carry a tinted background across the full width.
func buildDiffRows(d gitdiff.Diff, path string, width int, chrome styles.Chrome) []string {
	return renderDiffRows(d, path, width, chrome).lines
}

func renderDiffRows(d gitdiff.Diff, path string, width int, chrome styles.Chrome) diffRows {
	var out diffRows
	if d.Binary {
		out.note(styles.SystemMsg.Render("Binary file"))
		return out
	}
	if len(d.Hunks) == 0 {
		out.note(styles.SystemMsg.Render("No textual changes"))
		return out
	}

	numW := 1
	total := 0
	for _, h := range d.Hunks {
		for _, l := range h.Lines {
			numW = max(numW, len(strconv.Itoa(max(l.Old, l.New))))
		}
		total += len(h.Lines)
	}
	// number, space, marker, space
	out.gutterW = numW + 3
	textW := max(width-out.gutterW, 1)

	hl := newLineHighlighter(path)
	dim := lipgloss.NewStyle().Foreground(styles.Dim)
	shown := 0

	for hi, h := range d.Hunks {
		if hi > 0 {
			out.note(padRow(strings.Repeat(" ", numW-1)+dim.Render("⋯"), width, nil))
		}
		limit := min(len(h.Lines), maxDiffRows-shown)
		sanitized := make([]string, limit)
		for i := 0; i < limit; i++ {
			if h.Lines[i].Kind != gitdiff.Meta {
				sanitized[i] = sanitizeDiffText(h.Lines[i].Text)
			}
		}
		var spans [][]byteSpan
		if chrome.DiffAddEmphBg != nil || chrome.DiffDelEmphBg != nil {
			spans = pairIntralineSpans(limit, func(i int) int {
				switch h.Lines[i].Kind {
				case gitdiff.Del:
					return -1
				case gitdiff.Add:
					return 1
				default:
					return 0
				}
			}, func(i int) string {
				return sanitized[i]
			})
		}
		for i, l := range h.Lines {
			if shown >= maxDiffRows {
				out.note(styles.SystemMsg.Render(fmt.Sprintf("… %d more lines not shown", total-shown)))
				return out
			}
			var lineSpans []byteSpan
			if i < len(spans) {
				lineSpans = spans[i]
			}
			out.lines = append(out.lines, diffRow(l, sanitized[i], numW, textW, width, hl, chrome, lineSpans))
			if l.Kind == gitdiff.Meta {
				out.text, out.code = append(out.text, ""), append(out.code, false)
			} else {
				out.text, out.code = append(out.text, sanitized[i]), append(out.code, true)
			}
			out.old, out.new = append(out.old, l.Old), append(out.new, l.New)
			out.hunk = append(out.hunk, hi)
			shown++
		}
	}
	return out
}

func diffRow(l gitdiff.Line, sanitized string, numW, textW, width int, hl *lineHighlighter, chrome styles.Chrome, spans []byteSpan) string {
	var (
		bg, gutterBg, emphBg color.Color
		sign                 = " "
		signFg               color.Color
		num                  = l.New
	)
	switch l.Kind {
	case gitdiff.Add:
		bg, gutterBg, emphBg = chrome.DiffAddBg, chrome.DiffAddGutterBg, chrome.DiffAddEmphBg
		sign, signFg = "+", styles.Green
	case gitdiff.Del:
		bg, gutterBg, emphBg = chrome.DiffDelBg, chrome.DiffDelGutterBg, chrome.DiffDelEmphBg
		sign, signFg, num = "-", styles.Red, l.Old
	case gitdiff.Meta:
		return padRow(" "+styles.DiffMeta.Render(truncatePlain(l.Text, width-1)), width, nil)
	}
	if gutterBg == nil {
		gutterBg = bg
	}

	withBg := func(s lipgloss.Style, c color.Color) lipgloss.Style {
		if c != nil {
			return s.Background(c)
		}
		return s
	}
	numCell := strings.Repeat(" ", numW)
	if num > 0 {
		numCell = fmt.Sprintf("%*d", numW, num)
	}
	gutter := withBg(lipgloss.NewStyle().Foreground(styles.Dim), gutterBg).Render(numCell + " ")
	marker := withBg(lipgloss.NewStyle().Foreground(signFg), gutterBg).Render(sign + " ")
	trunc, truncSpans := truncateSanitizedWithSpans(sanitized, textW, spans)
	return padRow(gutter+marker+hl.renderSpans(trunc, bg, emphBg, truncSpans), width, bg)
}

// padRow fills the rest of a row with spaces, in bg when the row is tinted so
// the color runs to the panel edge.
func padRow(row string, width int, bg color.Color) string {
	pad := width - ansi.StringWidth(row)
	if pad <= 0 {
		return row
	}
	s := lipgloss.NewStyle()
	if bg != nil {
		s = s.Background(bg)
	}
	return row + s.Render(strings.Repeat(" ", pad))
}

// truncatePlain makes file text safe and bounded for a row: tabs expand,
// control characters (an ESC in a source file must not reach the terminal)
// become a dot, and the result is cut to width cells.
func truncatePlain(s string, width int) string {
	return ansi.Truncate(sanitizeDiffText(s), max(width, 1), "…")
}

// truncateSanitizedWithSpans truncates already-sanitized text to width cells
// and clamps any intra-line emphasis spans to the retained prefix.
func truncateSanitizedWithSpans(sanitized string, width int, spans []byteSpan) (string, []byteSpan) {
	trunc := ansi.Truncate(sanitized, max(width, 1), "…")
	if len(spans) == 0 || trunc == sanitized {
		return trunc, spans
	}
	cut := len(strings.TrimSuffix(trunc, "…"))
	return trunc, clampSpans(spans, cut)
}

// sanitizeDiffText is file text made safe for display (and for copying out of
// the panel): tabs expand and control characters become a dot.
func sanitizeDiffText(s string) string {
	s = strings.ReplaceAll(s, "\t", strings.Repeat(" ", diffTabWidth))
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
			return '·'
		}
		return r
	}, s)
}

// lineHighlighter colors one line at a time. Lines are lexed on their own, so a
// token that spans lines (a block comment's middle) is colored as plain text;
// a diff shows fragments of a file and has no reliable surrounding state.
type lineHighlighter struct {
	lexer chroma.Lexer
	style *chroma.Style
	cache map[hlKey]lipgloss.Style
}

type hlKey struct {
	tok chroma.TokenType
	bg  [4]uint32 // zero when the row is untinted
}

type hlTok struct {
	start, end int
	typ        chroma.TokenType
}

func bgKey(bg color.Color) (k [4]uint32) {
	if bg != nil {
		k[0], k[1], k[2], k[3] = bg.RGBA()
	}
	return k
}

func newLineHighlighter(path string) *lineHighlighter {
	h := &lineHighlighter{cache: map[hlKey]lipgloss.Style{}}
	if lx := lexers.Match(path); lx != nil {
		h.lexer = chroma.Coalesce(lx)
		h.style = chromastyles.Get(zetaChromaTheme)
	}
	return h
}

// tokenize lexes text into contiguous byte spans covering text, or returns nil
// when no lexer is available or the lexer alters the input text.
func (h *lineHighlighter) tokenize(text string) []hlTok {
	if h == nil || h.lexer == nil || text == "" {
		return nil
	}
	it, err := h.lexer.Tokenise(nil, text)
	if err != nil {
		return nil
	}
	raw := it.Tokens()
	toks := make([]hlTok, 0, len(raw))
	pos := 0
	for _, tok := range raw {
		v := strings.TrimRight(tok.Value, "\r\n")
		if v == "" {
			continue
		}
		end := pos + len(v)
		if end > len(text) || text[pos:end] != v {
			return nil
		}
		toks = append(toks, hlTok{start: pos, end: end, typ: tok.Type})
		pos = end
	}
	if pos != len(text) {
		return nil
	}
	return toks
}

// renderSpans returns text colored by token on bg, switching to emphBg on spans.
func (h *lineHighlighter) renderSpans(text string, bg, emphBg color.Color, spans []byteSpan) string {
	if text == "" {
		return ""
	}
	return h.renderWindow(text, 0, len(text), h.tokenize(text), bg, emphBg, spans)
}

// renderWindow renders text[winStart:winEnd] using pre-lexed tokens from text,
// painting normal segments on bg and intra-line spans on emphBg.
func (h *lineHighlighter) renderWindow(text string, winStart, winEnd int, toks []hlTok, bg, emphBg color.Color, spans []byteSpan) string {
	if winStart >= winEnd {
		return ""
	}
	if len(toks) == 0 {
		return renderPlainWindow(text, winStart, winEnd, bg, emphBg, spans)
	}
	var b strings.Builder
	for _, tok := range toks {
		if tok.end <= winStart {
			continue
		}
		if tok.start >= winEnd {
			break
		}
		lo := max(tok.start, winStart)
		hi := min(tok.end, winEnd)
		tt := tok.typ
		writeSpanRange(&b, text, lo, hi, bg, emphBg, spans, func(c color.Color) lipgloss.Style {
			return h.tokenStyle(tt, c)
		})
	}
	return b.String()
}

func renderPlainWindow(text string, start, end int, bg, emphBg color.Color, spans []byteSpan) string {
	if start >= end {
		return ""
	}
	var b strings.Builder
	writeSpanRange(&b, text, start, end, bg, emphBg, spans, func(c color.Color) lipgloss.Style {
		s := lipgloss.NewStyle()
		if c != nil {
			s = s.Background(c)
		}
		return s
	})
	return b.String()
}

// writeSpanRange writes text[start:end] into b, switching background between
// bg and emphBg wherever spans overlap [start, end).
func writeSpanRange(b *strings.Builder, text string, start, end int, bg, emphBg color.Color, spans []byteSpan, styleFor func(color.Color) lipgloss.Style) {
	if start >= end {
		return
	}
	if emphBg == nil || len(spans) == 0 {
		b.WriteString(styleFor(bg).Render(text[start:end]))
		return
	}
	pos := start
	for _, sp := range spans {
		if sp.end <= pos {
			continue
		}
		if sp.start >= end {
			break
		}
		if sp.start > pos {
			b.WriteString(styleFor(bg).Render(text[pos:sp.start]))
			pos = sp.start
		}
		hi := min(sp.end, end)
		if hi > pos {
			b.WriteString(styleFor(emphBg).Render(text[pos:hi]))
			pos = hi
		}
	}
	if pos < end {
		b.WriteString(styleFor(bg).Render(text[pos:end]))
	}
}

func (h *lineHighlighter) tokenStyle(tt chroma.TokenType, bg color.Color) lipgloss.Style {
	key := hlKey{tok: tt, bg: bgKey(bg)}
	if s, ok := h.cache[key]; ok {
		return s
	}
	s := lipgloss.NewStyle()
	e := h.style.Get(tt)
	if e.Colour.IsSet() {
		s = s.Foreground(lipgloss.Color(e.Colour.String()))
	}
	if e.Bold == chroma.Yes {
		s = s.Bold(true)
	}
	if e.Italic == chroma.Yes {
		s = s.Italic(true)
	}
	if bg != nil {
		s = s.Background(bg)
	}
	h.cache[key] = s
	return s
}
