package tui

import (
	"sort"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/axispx/zeta/internal/styles"
	"github.com/axispx/zeta/internal/todo"
	"github.com/axispx/zeta/internal/tools"
)

const (
	maxGroupTools   = 3 // visible tool lines; earlier ones collapse under the header
	maxBashOutLines = 3 // live/final bash stdout lines shown under "$ cmd"
)

// toolView describes how a tool appears in the transcript and busy chrome.
// Tools that share the same segment key stack together; empty key = generic cluster.
type toolView struct {
	keepOut    bool                                       // persist Message.Out from the tool result
	segment    string                                     // non-empty → own segment kind (bash/edit/…)
	busy       string                                     // chrome label while the tool runs; empty → statusWorking
	preWrapped bool                                       // renderRun already fits every row to width
	renderRun  func([]Message, int, styles.Chrome) string // nil → renderToolCluster
}

func viewFor(name string) toolView {
	switch name {
	case tools.Bash:
		return toolView{keepOut: true, segment: tools.Bash, busy: statusRunning, renderRun: wrapPlainRun(renderShellRun)}
	case tools.Edit, tools.Write:
		return toolView{keepOut: true, segment: tools.Edit, busy: statusEditing, preWrapped: true, renderRun: renderEditRun}
	case tools.Todo:
		// keepOut so resume paints the model-facing Format body as the row.
		return toolView{keepOut: true, segment: tools.Todo, busy: statusWorking, renderRun: wrapPlainRun(renderTodoRun)}
	case tools.Memory:
		return toolView{segment: tools.Memory, busy: statusRemembering, renderRun: wrapPlainRun(renderMemoryRun)}
	case tools.Read, tools.Skill:
		return toolView{busy: statusReading}
	case tools.Grep, tools.Glob, tools.WebSearch:
		return toolView{busy: statusSearching}
	case tools.WebFetch:
		return toolView{busy: statusFetching}
	case tools.AskUser:
		return toolView{busy: statusWaiting}
	default:
		return toolView{}
	}
}

func wrapPlainRun(fn func([]Message) string) func([]Message, int, styles.Chrome) string {
	return func(msgs []Message, _ int, _ styles.Chrome) string { return fn(msgs) }
}

// toolHasOut is true when the tool row keeps Message.Out for the transcript UI.
func toolHasOut(name string) bool { return viewFor(name).keepOut }

// toolStatus is the busy chrome label for a tool name.
func toolStatus(name string) string {
	if s := viewFor(name).busy; s != "" {
		return s
	}
	return statusWorking
}

// toolRunAt returns consecutive tool messages starting at i, or nil.
func toolRunAt(msgs []Message, i int) []Message {
	if i >= len(msgs) || msgs[i].Role != RoleTool {
		return nil
	}
	end := i + 1
	for end < len(msgs) && msgs[end].Role == RoleTool {
		end++
	}
	return msgs[i:end]
}

// renderToolGroup collapses a consecutive tool run into compact blocks.
// Shell calls render as "$ cmd". Edits render as "Editing/Creating …" while
// open, then "Edited/Created/Wrote" once done, plus a colored diff.
// A blank line separates segment kinds; consecutive shell lines stack tightly.
func renderToolGroup(msgs []Message, width, topMargin int, chrome styles.Chrome) string {
	var b strings.Builder
	for i, seg := range splitToolSegments(msgs) {
		if i > 0 {
			b.WriteString("\n\n")
		}
		v := viewFor(seg.msgs[0].Tool)
		var chunk string
		if v.renderRun != nil {
			chunk = v.renderRun(seg.msgs, width, chrome)
		} else {
			chunk = renderToolCluster(seg.msgs)
		}
		if !v.preWrapped {
			chunk = widthBody(chunk, width)
		}
		b.WriteString(chunk)
	}
	body := b.String()
	if topMargin > 0 {
		return lipgloss.NewStyle().MarginTop(topMargin).Render(body)
	}
	return body
}

type toolSegment struct {
	msgs []Message
}

// splitToolSegments splits a tool run into maximal runs of the same view segment.
func splitToolSegments(msgs []Message) []toolSegment {
	var out []toolSegment
	for i := 0; i < len(msgs); {
		key := viewFor(msgs[i].Tool).segment
		j := i + 1
		for j < len(msgs) && viewFor(msgs[j].Tool).segment == key {
			j++
		}
		out = append(out, toolSegment{msgs: msgs[i:j]})
		i = j
	}
	return out
}

func renderShellRun(msgs []Message) string {
	var b strings.Builder
	for i, m := range msgs {
		if i > 0 {
			if m.Intent != "" || msgs[i-1].Intent != "" {
				b.WriteString("\n\n")
			} else {
				b.WriteByte('\n')
			}
		}
		b.WriteString(renderShellCall(m))
	}
	return b.String()
}

func renderEditRun(msgs []Message, width int, chrome styles.Chrome) string {
	var b strings.Builder
	for i, m := range msgs {
		if i > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(renderEditCall(m, width, chrome))
	}
	return b.String()
}

func renderTodoRun(msgs []Message) string {
	// Last snapshot in a consecutive run is enough (full replace each call).
	if len(msgs) == 0 {
		return ""
	}
	return renderTodoCall(msgs[len(msgs)-1])
}

func renderMemoryRun(msgs []Message) string {
	var b strings.Builder
	for i, m := range msgs {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(renderMemoryCall(m))
	}
	return b.String()
}

// renderMemoryCall renders a memory tool call as a quiet single-line row.
// Message.Text holds the tool Summary ("memory save file.md — title").
func renderMemoryCall(m Message) string {
	verb, detail := memoryLabel(m.Text, m.Status != ToolRunning)
	var b strings.Builder
	b.WriteString(styles.Prompt.Render("Memory"))
	b.WriteString("  ")
	if detail != "" {
		b.WriteString(styles.ToolMsg.Render(verb + " " + detail))
	} else {
		b.WriteString(styles.ToolMsg.Render(verb))
	}
	if m.Status == ToolDenied {
		b.WriteString("  ")
		b.WriteString(styles.SystemMsg.Render("denied"))
	}
	return b.String()
}

func memoryLabel(text string, done bool) (verb, detail string) {
	rest := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(text), tools.Memory))
	action, detail, _ := strings.Cut(rest, " ")
	detail = strings.TrimSpace(detail)
	switch action {
	case "save":
		if done {
			return "saved", detail
		}
		return "saving", detail
	case "delete":
		if done {
			return "deleted", detail
		}
		return "deleting", detail
	case "read":
		if done {
			return "read", detail
		}
		return "reading", detail
	case "list":
		if done {
			return "listed", detail
		}
		return "listing", detail
	default:
		if done {
			return "updated", rest
		}
		return "updating", rest
	}
}

// renderTodoCall draws the checklist from the model-facing Format body in
// Message.Out (resume stores the same text), so the UI never diverges from it.
func renderTodoCall(m Message) string {
	var b strings.Builder
	b.WriteString(styles.Todo.Render("Todos"))
	if m.Status == ToolDenied {
		b.WriteString("  ")
		b.WriteString(styles.SystemMsg.Render("denied"))
		return b.String()
	}
	body := strings.TrimSpace(m.Out)
	if body == "" {
		return b.String()
	}
	items, warning, ok := todo.ParseFormat(body)
	if !ok {
		// Unexpected shape: show the raw body rather than drop the row.
		b.WriteByte('\n')
		b.WriteString(body)
		return b.String()
	}
	for _, it := range items {
		b.WriteByte('\n')
		b.WriteString(styles.Todo.Render(todo.Glyph(it.Status)))
		b.WriteString(" ")
		b.WriteString(it.Subject)
		if d := strings.TrimSpace(it.Description); d != "" {
			b.WriteString(" — ")
			b.WriteString(d)
		}
	}
	if warning != "" {
		b.WriteByte('\n')
		b.WriteString(styles.SystemMsg.Render(warning))
	}
	return b.String()
}

// renderEditCall formats an edit as "Editing|Creating|…" while open, then
// "Edited|Created|Wrote" once done, plus a colored unified diff.
// Message.Out is the unified diff body (preview or tool result). Verb/path come from Message.Text.
func renderEditCall(m Message, width int, chrome styles.Chrome) string {
	verb, name := editLabel(m.Text, m.Status != ToolRunning)
	adds, dels, colored := formatUnifiedDiff(m.Out, name, width, chrome)

	var h strings.Builder
	h.WriteString(styles.Prompt.Render(verb))
	if name != "" && name != "." {
		h.WriteString("  ")
		h.WriteString(styles.DiffFile.Render(name))
	}
	if m.Status == ToolDenied {
		h.WriteString("  ")
		h.WriteString(styles.SystemMsg.Render("denied"))
		return widthBody(h.String(), width)
	}
	if adds > 0 {
		h.WriteString("  ")
		h.WriteString(styles.DiffAdd.Render("+" + strconv.Itoa(adds)))
	}
	if dels > 0 {
		h.WriteString("  ")
		h.WriteString(styles.DiffDel.Render("-" + strconv.Itoa(dels)))
	}
	header := widthBody(h.String(), width)
	if m.Intent != "" {
		header = widthBody(styles.ToolIntent.Render(m.Intent), width) + "\n" + header
	}
	if colored == "" {
		return header
	}
	return header + "\n" + colored
}

// editLabel derives the UI verb and path from the tool Summary label. The
// harness already made the path workspace-relative (see tools.DisplayTarget).
// Progressive while the call is open; past tense after it finishes.
func editLabel(text string, done bool) (verb, name string) {
	head, path, _ := strings.Cut(strings.TrimSpace(text), " ")
	switch head {
	case "create":
		if done {
			return "Created", path
		}
		return "Creating", path
	case tools.Write:
		if done {
			return "Wrote", path
		}
		return "Writing", path
	default:
		if done {
			return "Edited", path
		}
		return "Editing", path
	}
}

// renderShellCall formats a shell Summary as an optional dim description line,
// "$ cmd", plus the last few output lines. Successful exit status is omitted
// from the UI; errors/timeouts are kept.
func renderShellCall(m Message) string {
	cmd := strings.TrimSpace(strings.TrimPrefix(m.Text, m.Tool))
	line := "$"
	if cmd != "" {
		line = "$ " + cmd
	}
	if m.Status == ToolDenied {
		line += "  " + styles.SystemMsg.Render("denied")
		if m.Intent != "" {
			return styles.ToolIntent.Render(m.Intent) + "\n" + line
		}
		return line
	}
	var b strings.Builder
	if m.Intent != "" {
		b.WriteString(styles.ToolIntent.Render(m.Intent))
		b.WriteByte('\n')
	}
	b.WriteString(line)
	tail := lastNonEmptyLines(stripOKExit(m.Out), maxBashOutLines)
	if tail == "" {
		return b.String()
	}
	for _, l := range strings.Split(tail, "\n") {
		b.WriteByte('\n')
		b.WriteString(styles.ToolMsg.Render(l))
	}
	return b.String()
}

// stripOKExit removes a trailing successful exit status from bash tool output.
// Errors and timeouts are left intact for the UI.
func stripOKExit(s string) string {
	if s == "exit: 0" {
		return ""
	}
	if before, ok := strings.CutSuffix(s, "\nexit: 0"); ok {
		return before
	}
	return s
}

// lastNonEmptyLines returns the last n non-empty lines of s.
func lastNonEmptyLines(s string, n int) string {
	s = strings.TrimRight(s, "\n")
	if s == "" || n <= 0 {
		return ""
	}
	var lines []string
	for _, l := range strings.Split(s, "\n") {
		if l != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) == 0 {
		return ""
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// renderToolCluster renders one non-rich tool group: verb header, hidden
// earlier lines, then the visible tail. The verb header is always shown,
// including for a single tool call.
func renderToolCluster(msgs []Message) string {
	n := len(msgs)
	var b strings.Builder
	names := make([]string, n)
	for i, m := range msgs {
		names[i] = m.Tool
	}
	verbs, counts := toolGroupHeader(names)
	b.WriteString(styles.Prompt.Render(verbs))
	b.WriteString("  ")
	b.WriteString(styles.SystemMsg.Render(counts))
	start := 0
	if n > maxGroupTools {
		start = n - maxGroupTools
		b.WriteByte('\n')
		b.WriteString(styles.ToolMsg.Render("... " + strconv.Itoa(start) + " earlier items hidden"))
	}
	for i := start; i < n; i++ {
		b.WriteByte('\n')
		b.WriteString(styles.ToolMsg.Render(msgs[i].Text))
	}
	return b.String()
}

type toolGroupMeta struct {
	verb string // title case, e.g. "Grepped"
	one  string // singular count noun
	many string // plural count noun
}

func metaForTool(name string) toolGroupMeta {
	switch name {
	case tools.Grep:
		return toolGroupMeta{verb: "Grepped", one: tools.Grep, many: "greps"}
	case tools.Glob:
		return toolGroupMeta{verb: "Globbed", one: tools.Glob, many: "globs"}
	case tools.Read:
		return toolGroupMeta{verb: "Read", one: "file", many: "files"}
	case tools.Skill:
		return toolGroupMeta{verb: "Skill", one: tools.Skill, many: "skills"}
	case "":
		return toolGroupMeta{verb: "Used", one: "tool", many: "tools"}
	default:
		// Use the bare tool name for both counts — auto-plural "bashs" is worse
		// than invariant "2 bash". Known tools above have proper plurals.
		verb := strings.ToUpper(name[:1]) + name[1:]
		return toolGroupMeta{verb: verb, one: name, many: name}
	}
}

// toolGroupHeader builds "Grepped, read" and "2 greps, 1 file" from tool names.
// Order is descending frequency, then name.
func toolGroupHeader(names []string) (verbs, counts string) {
	freq := map[string]int{}
	for _, n := range names {
		freq[n]++
	}
	keys := make([]string, 0, len(freq))
	for k := range freq {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if freq[keys[i]] != freq[keys[j]] {
			return freq[keys[i]] > freq[keys[j]]
		}
		return keys[i] < keys[j]
	})

	verbParts := make([]string, 0, len(keys))
	countParts := make([]string, 0, len(keys))
	for i, k := range keys {
		m := metaForTool(k)
		verb := m.verb
		if i > 0 {
			verb = strings.ToLower(verb)
		}
		verbParts = append(verbParts, verb)
		n := freq[k]
		noun := m.many
		if n == 1 {
			noun = m.one
		}
		countParts = append(countParts, strconv.Itoa(n)+" "+noun)
	}
	return strings.Join(verbParts, ", "), strings.Join(countParts, ", ")
}
