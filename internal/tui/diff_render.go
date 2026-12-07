package tui

import (
	"image/color"
	"strings"
	"unicode"
	"unicode/utf8"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/axispx/zeta/internal/styles"
)

type diffLineKind int

const (
	diffSkip diffLineKind = iota // --- / +++ / @@
	diffAdd
	diffDel
	diffCtx
	diffMeta // \ No newline at end of file
	diffOther
)

type diffLine struct {
	kind diffLineKind
	text string // content without the leading +/-/space marker when applicable
	raw  string
}

// byteSpan is a half-open [start, end) byte interval within a diff line's
// sanitized text.
type byteSpan struct {
	start, end int
}

// parseUnifiedDiff classifies unified-diff lines once for counting and rendering.
func parseUnifiedDiff(diff string) []diffLine {
	diff = strings.TrimRight(diff, "\n")
	if diff == "" {
		return nil
	}
	rawLines := strings.Split(diff, "\n")
	out := make([]diffLine, 0, len(rawLines))
	for _, line := range rawLines {
		switch {
		case strings.HasPrefix(line, "---"), strings.HasPrefix(line, "+++"), strings.HasPrefix(line, "@@"):
			out = append(out, diffLine{kind: diffSkip, raw: line})
		case strings.HasPrefix(line, `\ No newline`):
			out = append(out, diffLine{kind: diffMeta, raw: line})
		case strings.HasPrefix(line, "+"):
			out = append(out, diffLine{kind: diffAdd, text: line[1:], raw: line})
		case strings.HasPrefix(line, "-"):
			out = append(out, diffLine{kind: diffDel, text: line[1:], raw: line})
		case strings.HasPrefix(line, " "):
			out = append(out, diffLine{kind: diffCtx, text: line[1:], raw: line})
		default:
			out = append(out, diffLine{kind: diffOther, raw: line})
		}
	}
	return out
}

// formatUnifiedDiff colors a unified diff and counts +/- lines in one pass.
// File headers (---/+++) and hunk headers (@@) are omitted from the body.
// Gutter signs (+/−/space) are separated from content with a space so markdown
// list markers (and similar) don't glue into "+-" / "--".
//
// When chrome carries terminal-derived diff backgrounds, added and removed rows
// get full-width tinted fills, syntax highlighting (when path matches a lexer),
// and stronger intra-line emphasis on changed spans. Before BackgroundColorMsg
// it falls back to 16-color foreground styling.
func formatUnifiedDiff(diff, path string, width int, chrome styles.Chrome) (adds, dels int, body string) {
	lines := parseUnifiedDiff(diff)
	if len(lines) == 0 {
		return 0, 0, ""
	}

	sanitized := make([]string, len(lines))
	for i, l := range lines {
		if l.kind == diffAdd || l.kind == diffDel || l.kind == diffCtx {
			sanitized[i] = sanitizeDiffText(l.text)
		}
	}

	var spans [][]byteSpan
	if chrome.DiffAddEmphBg != nil || chrome.DiffDelEmphBg != nil {
		spans = pairIntralineSpans(len(lines), func(i int) int {
			switch lines[i].kind {
			case diffDel:
				return -1
			case diffAdd:
				return 1
			default:
				return 0
			}
		}, func(i int) string {
			return sanitized[i]
		})
	}

	var hl *lineHighlighter
	if chrome.DiffAddBg != nil || chrome.DiffDelBg != nil {
		hl = newLineHighlighter(path)
	}

	var b strings.Builder
	first := true
	seenHunk := false
	writeRow := func(row string) {
		if !first {
			b.WriteByte('\n')
		}
		first = false
		b.WriteString(row)
	}

	for i, line := range lines {
		switch line.kind {
		case diffAdd:
			adds++
		case diffDel:
			dels++
		case diffSkip:
			if strings.HasPrefix(line.raw, "@@") {
				if seenHunk && !first {
					writeRow(styles.DiffMeta.Render("⋯"))
				}
				seenHunk = true
			}
			continue
		}

		var lineSpans []byteSpan
		if i < len(spans) {
			lineSpans = spans[i]
		}

		switch line.kind {
		case diffAdd:
			writeRow(renderInlineDiffLine(hl, sanitized[i], "+", styles.Green, chrome.DiffAddBg, chrome.DiffAddGutterBg, chrome.DiffAddEmphBg, lineSpans, styles.DiffAdd, width))
		case diffDel:
			writeRow(renderInlineDiffLine(hl, sanitized[i], "-", styles.Red, chrome.DiffDelBg, chrome.DiffDelGutterBg, chrome.DiffDelEmphBg, lineSpans, styles.DiffDel, width))
		case diffCtx:
			writeRow(renderInlineCtxLine(hl, sanitized[i], width))
		case diffMeta:
			writeRow(renderInlinePlainLine(styles.DiffMeta.Render(sanitizeDiffText(line.raw)), width))
		default:
			writeRow(renderInlinePlainLine(sanitizeDiffText(line.raw), width))
		}
	}
	return adds, dels, b.String()
}

// formatMarkdownDiff renders a ```diff / ```patch fenced code block from an
// agent message with the same background tints, intra-line emphasis and
// syntax highlighting used for edit tool diffs, while preserving git/file/hunk
// headers in DiffMeta.
func formatMarkdownDiff(diff string, width int, chrome styles.Chrome) string {
	diff = strings.TrimRight(diff, "\n")
	if diff == "" {
		return ""
	}
	rawLines := strings.Split(diff, "\n")
	lines := make([]diffLine, 0, len(rawLines))
	paths := make([]string, len(rawLines))
	curPath := ""
	for i, raw := range rawLines {
		raw = strings.TrimSuffix(raw, "\r")
		if p := extractDiffHeaderPath(raw); p != "" {
			curPath = p
		}
		paths[i] = curPath
		switch {
		case isGitDiffHeader(raw), strings.HasPrefix(raw, "---"), strings.HasPrefix(raw, "+++"), strings.HasPrefix(raw, "@@"), strings.HasPrefix(raw, `\ No newline`):
			lines = append(lines, diffLine{kind: diffMeta, raw: raw})
		case strings.HasPrefix(raw, "+"):
			lines = append(lines, diffLine{kind: diffAdd, text: raw[1:], raw: raw})
		case strings.HasPrefix(raw, "-"):
			lines = append(lines, diffLine{kind: diffDel, text: raw[1:], raw: raw})
		case strings.HasPrefix(raw, " "):
			lines = append(lines, diffLine{kind: diffCtx, text: raw[1:], raw: raw})
		default:
			lines = append(lines, diffLine{kind: diffOther, raw: raw})
		}
	}

	sanitized := make([]string, len(lines))
	for i, l := range lines {
		if l.kind == diffAdd || l.kind == diffDel || l.kind == diffCtx {
			sanitized[i] = sanitizeDiffText(l.text)
		}
	}

	var spans [][]byteSpan
	if chrome.DiffAddEmphBg != nil || chrome.DiffDelEmphBg != nil {
		spans = pairIntralineSpans(len(lines), func(i int) int {
			switch lines[i].kind {
			case diffDel:
				return -1
			case diffAdd:
				return 1
			default:
				return 0
			}
		}, func(i int) string {
			return sanitized[i]
		})
	}

	tinted := chrome.DiffAddBg != nil || chrome.DiffDelBg != nil
	var hl *lineHighlighter
	hlPath := ""
	highlighterFor := func(path string) *lineHighlighter {
		if !tinted || path == "" {
			return nil
		}
		if hl == nil || hlPath != path {
			hl = newLineHighlighter(path)
			hlPath = path
		}
		return hl
	}

	var b strings.Builder
	for i, line := range lines {
		if i > 0 {
			b.WriteByte('\n')
		}
		var lineSpans []byteSpan
		if i < len(spans) {
			lineSpans = spans[i]
		}
		switch line.kind {
		case diffAdd:
			b.WriteString(renderInlineDiffLine(highlighterFor(paths[i]), sanitized[i], "+", styles.Green, chrome.DiffAddBg, chrome.DiffAddGutterBg, chrome.DiffAddEmphBg, lineSpans, styles.DiffAdd, width))
		case diffDel:
			b.WriteString(renderInlineDiffLine(highlighterFor(paths[i]), sanitized[i], "-", styles.Red, chrome.DiffDelBg, chrome.DiffDelGutterBg, chrome.DiffDelEmphBg, lineSpans, styles.DiffDel, width))
		case diffCtx:
			b.WriteString(renderInlineCtxLine(highlighterFor(paths[i]), sanitized[i], width))
		case diffMeta:
			b.WriteString(renderInlinePlainLine(styles.DiffMeta.Render(sanitizeDiffText(line.raw)), width))
		default:
			b.WriteString(renderInlinePlainLine(sanitizeDiffText(line.raw), width))
		}
	}
	return b.String()
}

func isGitDiffHeader(line string) bool {
	for _, prefix := range []string{
		"diff --git ",
		"index ",
		"new file mode ",
		"deleted file mode ",
		"old mode ",
		"new mode ",
		"rename from ",
		"rename to ",
		"similarity index ",
		"Binary files ",
		"GIT binary patch",
	} {
		if strings.HasPrefix(line, prefix) {
			return true
		}
	}
	return false
}

func extractDiffHeaderPath(line string) string {
	if strings.HasPrefix(line, "diff --git ") {
		if _, after, ok := strings.Cut(line, " b/"); ok {
			return strings.TrimSpace(after)
		}
		return ""
	}
	if rest, ok := strings.CutPrefix(line, "+++ "); ok {
		path, _, _ := strings.Cut(rest, "\t")
		path = strings.TrimSpace(path)
		if path == "" || path == "/dev/null" {
			return ""
		}
		return strings.TrimPrefix(path, "b/")
	}
	return ""
}

func renderInlineDiffLine(hl *lineHighlighter, text, sign string, signFg, bg, gutterBg, emphBg color.Color, spans []byteSpan, fallback lipgloss.Style, width int) string {
	const gutterW = 2 // sign + space
	var chunks []byteSpan
	if width > 0 {
		chunks = splitPlainChunks(text, max(width-gutterW, 1))
	} else {
		chunks = []byteSpan{{0, len(text)}}
	}
	if gutterBg == nil {
		gutterBg = bg
	}

	var toks []hlTok
	if bg != nil && hl != nil {
		toks = hl.tokenize(text)
	}

	var b strings.Builder
	for i, c := range chunks {
		if i > 0 {
			b.WriteByte('\n')
		}
		prefix := "  "
		if i == 0 {
			prefix = sign + " "
		}
		var row string
		if bg == nil {
			row = fallback.Render(prefix + text[c.start:c.end])
		} else {
			markerStyle := lipgloss.NewStyle().Background(gutterBg)
			if i == 0 {
				markerStyle = markerStyle.Foreground(signFg)
			}
			marker := markerStyle.Render(prefix)
			code := ""
			if hl != nil {
				code = hl.renderWindow(text, c.start, c.end, toks, bg, emphBg, spans)
			} else {
				code = renderPlainWindow(text, c.start, c.end, bg, emphBg, spans)
			}
			row = marker + code
			if width > 0 {
				row = fitRow(row, width, bg)
			}
		}
		if bg == nil && width > 0 && ansi.StringWidth(row) > width {
			row = ansi.Truncate(row, width, "")
		}
		b.WriteString(row)
	}
	return b.String()
}

func renderInlineCtxLine(hl *lineHighlighter, text string, width int) string {
	const gutterW = 2
	var chunks []byteSpan
	if width > 0 {
		chunks = splitPlainChunks(text, max(width-gutterW, 1))
	} else {
		chunks = []byteSpan{{0, len(text)}}
	}

	var toks []hlTok
	if hl != nil {
		toks = hl.tokenize(text)
	}

	var b strings.Builder
	for i, c := range chunks {
		if i > 0 {
			b.WriteByte('\n')
		}
		var code string
		if hl != nil {
			code = hl.renderWindow(text, c.start, c.end, toks, nil, nil, nil)
		} else {
			code = text[c.start:c.end]
		}
		row := "  " + code
		if width > 0 && ansi.StringWidth(row) > width {
			row = ansi.Truncate(row, width, "")
		}
		b.WriteString(row)
	}
	return b.String()
}

func renderInlinePlainLine(rendered string, width int) string {
	if width <= 0 || ansi.StringWidth(rendered) <= width {
		return rendered
	}
	return strings.Join(wrapLine(rendered, width), "\n")
}

// fitRow ensures row is exactly width cells wide: truncating if narrower than
// the gutter, or padding to width with bg so tinted fills reach the edge.
func fitRow(row string, width int, bg color.Color) string {
	if ansi.StringWidth(row) > width {
		row = ansi.Truncate(row, width, "")
	}
	return padRow(row, width, bg)
}

// splitPlainChunks splits a sanitized plain string into chunks of at most maxW
// display cells, returning exact byte ranges [start, end) into s. Always
// returns at least one chunk.
func splitPlainChunks(s string, maxW int) []byteSpan {
	if s == "" || maxW <= 0 {
		return []byteSpan{{0, len(s)}}
	}
	var chunks []byteSpan
	start, col := 0, 0
	for pos := 0; pos < len(s); {
		cluster, w := ansi.FirstGraphemeCluster(s[pos:], ansi.GraphemeWidth)
		if len(cluster) == 0 {
			break
		}
		if col > 0 && col+w > maxW {
			chunks = append(chunks, byteSpan{start, pos})
			start, col = pos, 0
		}
		pos += len(cluster)
		col += w
	}
	chunks = append(chunks, byteSpan{start, len(s)})
	return chunks
}

// pairIntralineSpans finds contiguous deletion runs immediately followed by
// addition runs and pairs them up to compute word/token-level emphasis spans.
// kind returns -1 for deleted lines, +1 for added lines, and 0 for anything
// else (which breaks a pairing block).
func pairIntralineSpans(n int, kind func(int) int, text func(int) string) [][]byteSpan {
	out := make([][]byteSpan, n)
	for i := 0; i < n; {
		if kind(i) != -1 {
			i++
			continue
		}
		delStart := i
		for i < n && kind(i) == -1 {
			i++
		}
		delEnd := i
		addStart := i
		for i < n && kind(i) == 1 {
			i++
		}
		addEnd := i
		pairs := min(delEnd-delStart, addEnd-addStart)
		for p := 0; p < pairs; p++ {
			ds, as := intralineSpans(text(delStart+p), text(addStart+p))
			out[delStart+p] = ds
			out[addStart+p] = as
		}
	}
	return out
}

type diffToken struct {
	start, end int
	text       string
	space      bool
}

func tokenizeDiffLine(s string) []diffToken {
	var toks []diffToken
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		start := i
		switch {
		case isDiffWordRune(r):
			i += size
			for i < len(s) {
				nr, nsize := utf8.DecodeRuneInString(s[i:])
				if !isDiffWordRune(nr) {
					break
				}
				i += nsize
			}
			toks = append(toks, diffToken{start: start, end: i, text: s[start:i]})
		case unicode.IsSpace(r):
			i += size
			for i < len(s) {
				nr, nsize := utf8.DecodeRuneInString(s[i:])
				if !unicode.IsSpace(nr) {
					break
				}
				i += nsize
			}
			toks = append(toks, diffToken{start: start, end: i, text: s[start:i], space: true})
		default:
			i += size
			toks = append(toks, diffToken{start: start, end: i, text: s[start:i]})
		}
	}
	return toks
}

func isDiffWordRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

// intralineSpans computes changed byte ranges on paired old/new lines using
// token-level LCS. Returns nil, nil when lines are identical, empty, share no
// non-whitespace tokens, or differ too heavily (>75% on both sides) for
// intra-line emphasis to help readability.
func intralineSpans(oldText, newText string) (delSpans, addSpans []byteSpan) {
	if oldText == newText || oldText == "" || newText == "" {
		return nil, nil
	}
	a := tokenizeDiffLine(oldText)
	b := tokenizeDiffLine(newText)

	pre := 0
	for pre < len(a) && pre < len(b) && a[pre].text == b[pre].text {
		pre++
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf].text == b[len(b)-1-suf].text {
		suf++
	}

	matchA := make([]bool, len(a))
	matchB := make([]bool, len(b))
	for i := 0; i < pre; i++ {
		matchA[i], matchB[i] = true, true
	}
	for i := 0; i < suf; i++ {
		matchA[len(a)-1-i], matchB[len(b)-1-i] = true, true
	}

	ma := a[pre : len(a)-suf]
	mb := b[pre : len(b)-suf]
	const maxLCSCells = 4096
	if len(ma) > 0 && len(mb) > 0 && len(ma)*len(mb) <= maxLCSCells {
		cols := len(mb) + 1
		dp := make([]int, (len(ma)+1)*cols)
		for i := len(ma) - 1; i >= 0; i-- {
			row := i * cols
			next := (i + 1) * cols
			for j := len(mb) - 1; j >= 0; j-- {
				if ma[i].text == mb[j].text {
					dp[row+j] = dp[next+j+1] + 1
				} else {
					dp[row+j] = max(dp[next+j], dp[row+j+1])
				}
			}
		}
		for i, j := 0, 0; i < len(ma) && j < len(mb); {
			if ma[i].text == mb[j].text {
				matchA[pre+i], matchB[pre+j] = true, true
				i++
				j++
			} else if dp[(i+1)*cols+j] >= dp[i*cols+j+1] {
				i++
			} else {
				j++
			}
		}
	}

	unchangedNonWS := 0
	for i, tok := range a {
		if matchA[i] && !tok.space {
			unchangedNonWS += len(tok.text)
		}
	}
	if unchangedNonWS == 0 {
		return nil, nil
	}

	delSpans = collectUnmatchedSpans(a, matchA)
	addSpans = collectUnmatchedSpans(b, matchB)
	if spanBytes(delSpans)*4 > len(oldText)*3 && spanBytes(addSpans)*4 > len(newText)*3 {
		return nil, nil
	}
	return delSpans, addSpans
}

func collectUnmatchedSpans(toks []diffToken, matched []bool) []byteSpan {
	var out []byteSpan
	for i, tok := range toks {
		if matched[i] {
			continue
		}
		if n := len(out); n > 0 && out[n-1].end == tok.start {
			out[n-1].end = tok.end
		} else {
			out = append(out, byteSpan{tok.start, tok.end})
		}
	}
	return out
}

func spanBytes(spans []byteSpan) int {
	n := 0
	for _, s := range spans {
		n += s.end - s.start
	}
	return n
}

func clampSpans(spans []byteSpan, limit int) []byteSpan {
	if len(spans) == 0 || limit <= 0 {
		return nil
	}
	var out []byteSpan
	for _, s := range spans {
		if s.start >= limit {
			break
		}
		end := min(s.end, limit)
		if end > s.start {
			out = append(out, byteSpan{s.start, end})
		}
	}
	return out
}
