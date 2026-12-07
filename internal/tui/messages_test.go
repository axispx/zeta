package tui

import (
	"github.com/axispx/zeta/internal/tools"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"

	"github.com/axispx/zeta/internal/styles"
)

func TestToolRunAtGroupsTools(t *testing.T) {
	msgs := []Message{
		{Role: RoleUser, Text: "hi"},
		{Role: RoleTool, Text: "read a.go", Tool: tools.Read},
		{Role: RoleTool, Text: "read b.go", Tool: tools.Read},
		{Role: RoleAgent, Text: "done"},
	}
	if toolRunAt(msgs, 0) != nil {
		t.Fatal("user is not a tool run")
	}
	run := toolRunAt(msgs, 1)
	if len(run) != 2 || run[0].Text != "read a.go" {
		t.Fatalf("tool run: %#v", run)
	}
	if toolRunAt(msgs, 3) != nil {
		t.Fatal("agent is not a tool run")
	}
}

func TestRenderToolGroupCollapses(t *testing.T) {
	msgs := []Message{
		{Role: RoleTool, Text: "read a.go", Tool: tools.Read},
		{Role: RoleTool, Text: "read b.go", Tool: tools.Read},
		{Role: RoleTool, Text: "read c.go", Tool: tools.Read},
		{Role: RoleTool, Text: "read d.go", Tool: tools.Read},
		{Role: RoleTool, Text: "grep x", Tool: tools.Grep},
	}
	out := renderToolGroup(msgs, 80, 0, styles.Chrome{})
	if !strings.Contains(out, "Read, grepped") {
		t.Fatalf("missing verb header: %q", out)
	}
	if !strings.Contains(out, "4 files") || !strings.Contains(out, "1 grep") {
		t.Fatalf("missing counts: %q", out)
	}
	if !strings.Contains(out, "2 earlier items hidden") {
		t.Fatalf("missing hidden line: %q", out)
	}
	if strings.Contains(out, "read a.go") {
		t.Fatalf("should hide earliest: %q", out)
	}
	if !strings.Contains(out, "read c.go") || !strings.Contains(out, "read d.go") || !strings.Contains(out, "grep x") {
		t.Fatalf("missing tail tools: %q", out)
	}
}

func TestRenderToolGroupBashSplits(t *testing.T) {
	msgs := []Message{
		{Role: RoleTool, Text: "read a.go", Tool: tools.Read},
		{Role: RoleTool, Text: "read b.go", Tool: tools.Read},
		{Role: RoleTool, Text: "bash go test ./...", Tool: tools.Bash},
		{Role: RoleTool, Text: "bash ls", Tool: tools.Bash},
		{Role: RoleTool, Text: `grep "x" .`, Tool: tools.Grep},
		{Role: RoleTool, Text: "edit c.go", Tool: tools.Edit, Status: ToolOK, Out: "--- c.go\n+++ c.go\n@@ -1 +1 @@\n-old\n+new\n"},
		{Role: RoleTool, Text: "bash pwd", Tool: tools.Bash},
		{Role: RoleTool, Text: "read d.go", Tool: tools.Read},
	}
	out := renderToolGroup(msgs, 0, 0, styles.Chrome{})
	if !strings.Contains(out, "Read") || !strings.Contains(out, "2 files") {
		t.Fatalf("missing first group: %q", out)
	}
	// Blank at cluster↔bash boundary; consecutive bash stack tightly.
	if !strings.Contains(out, "\n\n$ go test ./...\n$ ls\n\n") {
		t.Fatalf("expected stacked bash with blank borders: %q", out)
	}
	if !strings.Contains(out, "Grepped") || !strings.Contains(out, "grep \"x\"") {
		t.Fatalf("missing grep after bash: %q", out)
	}
	plain := stripANSI(out)
	if !strings.Contains(plain, "Edited") || !strings.Contains(plain, "c.go") {
		t.Fatalf("missing edit header: %q", plain)
	}
	if !strings.Contains(plain, "- old") || !strings.Contains(plain, "+ new") {
		t.Fatalf("missing guttered edit diff: %q", plain)
	}
	if !strings.Contains(out, "\n\n$ pwd\n\n") {
		t.Fatalf("expected blank lines around trailing bash: %q", out)
	}
	if !strings.Contains(plain, "Read  1 file") {
		t.Fatalf("missing single-tool verb for trailing read: %q", plain)
	}
}

func TestRenderToolClusterSingleShowsVerb(t *testing.T) {
	out := stripANSI(renderToolGroup([]Message{
		{Role: RoleTool, Text: "read a.go", Tool: tools.Read},
	}, 0, 0, styles.Chrome{}))
	if !strings.HasPrefix(out, "Read  1 file\nread a.go") {
		t.Fatalf("single tool: %q", out)
	}
}

func TestRenderEditCall(t *testing.T) {
	m := Message{
		Role:   RoleTool,
		Text:   "edit hello.txt",
		Tool:   tools.Edit,
		Status: ToolOK,
		Out:    "--- hello.txt\n+++ hello.txt\n@@ -1,3 +1,3 @@\n one\n-two\n+TWO\n three\n",
	}
	out := renderEditCall(m, 0, styles.Chrome{})
	plain := stripANSI(out)
	if !strings.HasPrefix(plain, "Edited  hello.txt  +1  -1\n") {
		t.Fatalf("header: %q", plain)
	}
	if strings.Contains(out, "---") || strings.Contains(out, "+++") || strings.Contains(plain, "@@") {
		t.Fatalf("should omit file/hunk headers: %q", plain)
	}
	if !strings.Contains(plain, "- two") || !strings.Contains(plain, "+ TWO") {
		t.Fatalf("missing guttered hunk lines: %q", plain)
	}
	if !strings.Contains(plain, "  one") || !strings.Contains(plain, "  three") {
		t.Fatalf("missing guttered context: %q", plain)
	}
	// Markdown-style list content must not glue into "+-" / "--".
	_, _, body := formatUnifiedDiff("@@ -1 +1 @@\n-- item\n+- item\n", "", 0, styles.Chrome{})
	list := stripANSI(body)
	if strings.Contains(list, "@@") {
		t.Fatalf("should omit hunk header: %q", list)
	}
	if strings.Contains(list, "+-") || strings.Contains(list, "-- item") {
		t.Fatalf("gutter glued to content: %q", list)
	}
	if !strings.Contains(list, "+ - item") || !strings.Contains(list, "- - item") {
		t.Fatalf("expected spaced gutter: %q", list)
	}
}

func TestRenderEditCallNoDiff(t *testing.T) {
	out := stripANSI(renderEditCall(Message{Role: RoleTool, Text: "edit x", Tool: tools.Edit, Status: ToolOK}, 0, styles.Chrome{}))
	if out != "Edited  x" {
		t.Fatalf("got %q", out)
	}
	// Empty-file create / no-op: tool returns "" — never prose in Out.
	out = stripANSI(renderEditCall(Message{Role: RoleTool, Text: "create empty.txt", Tool: tools.Edit, Status: ToolOK, Out: ""}, 0, styles.Chrome{}))
	if out != "Created  empty.txt" {
		t.Fatalf("empty create: %q", out)
	}
}

func TestRenderEditCallPendingVerbs(t *testing.T) {
	cases := []struct {
		text, want string
	}{
		{"edit a.go", "Editing  a.go"},
		{"create a.go", "Creating  a.go"},
		{"write a.go", "Writing  a.go"},
	}
	for _, tc := range cases {
		out := stripANSI(renderEditCall(Message{Role: RoleTool, Text: tc.text, Tool: tools.Edit}, 0, styles.Chrome{}))
		if !strings.HasPrefix(out, tc.want) {
			t.Fatalf("%q: got %q, want prefix %q", tc.text, out, tc.want)
		}
	}
}

func TestRenderEditCallCreated(t *testing.T) {
	out := stripANSI(renderEditCall(Message{
		Role:   RoleTool,
		Text:   "create hello.txt",
		Tool:   tools.Edit,
		Status: ToolOK,
		Out:    "--- hello.txt\n+++ hello.txt\n@@ -0,0 +1 @@\n+hi\n",
	}, 0, styles.Chrome{}))
	if !strings.HasPrefix(out, "Created  hello.txt  +1\n") {
		t.Fatalf("got %q", out)
	}
}

func TestRenderEditCallShowsPath(t *testing.T) {
	out := stripANSI(renderEditCall(Message{
		Role:   RoleTool,
		Text:   "edit internal/tui/tool_render.go",
		Tool:   tools.Edit,
		Status: ToolOK,
		Out:    "--- a\n+++ b\n@@ -1,2 +1,3 @@\n a\n-b\n+c\n+d\n",
	}, 0, styles.Chrome{}))
	first, _, _ := strings.Cut(out, "\n")
	if first != "Edited  internal/tui/tool_render.go  +2  -1" {
		t.Fatalf("got %q", first)
	}
}

func TestRenderEditCallWithIntent(t *testing.T) {
	raw := renderEditCall(Message{
		Role:   RoleTool,
		Text:   "edit internal/tui/tool_render.go",
		Tool:   tools.Edit,
		Intent: "Show tool intent in transcript rows",
		Status: ToolOK,
		Out:    "--- a\n+++ b\n@@ -1 +1 @@\n-old\n+new\n",
	}, 0, styles.Chrome{})
	if !strings.HasPrefix(raw, styles.ToolIntent.Render("Show tool intent in transcript rows")+"\n") {
		t.Fatalf("intent line should use ToolIntent flush above header: %q", raw)
	}
	out := stripANSI(raw)
	lines := strings.Split(out, "\n")
	if len(lines) < 3 {
		t.Fatalf("unexpected edit render: %q", out)
	}
	if lines[0] != "Show tool intent in transcript rows" {
		t.Fatalf("intent line = %q", lines[0])
	}
	if lines[1] != "Edited  internal/tui/tool_render.go  +1  -1" {
		t.Fatalf("header = %q", lines[1])
	}
	if !strings.Contains(out, "- old") || !strings.Contains(out, "+ new") {
		t.Fatalf("missing diff: %q", out)
	}
}

func TestCountDiffLines(t *testing.T) {
	adds, dels, _ := formatUnifiedDiff("--- a\n+++ b\n@@ -1 +1,2 @@\n-old\n+new\n+extra\n", "", 0, styles.Chrome{})
	if adds != 2 || dels != 1 {
		t.Fatalf("adds=%d dels=%d", adds, dels)
	}
}

func TestRenderBashLineEmptyCommand(t *testing.T) {
	out := renderShellCall(Message{Role: RoleTool, Text: "bash", Tool: tools.Bash})
	if out != "$" {
		t.Fatalf("empty bash: %q", out)
	}
}

func TestRenderShellCallFullCommand(t *testing.T) {
	cmd := "go test ./...\n-count=1"
	out := renderShellCall(Message{
		Role: RoleTool,
		Text: "bash " + cmd,
		Tool: tools.Bash,
	})
	if !strings.HasPrefix(out, "$ "+cmd) {
		t.Fatalf("want full command: %q", out)
	}
}

func TestRenderShellCallWithIntent(t *testing.T) {
	raw := renderShellCall(Message{
		Role:   RoleTool,
		Text:   "bash go test ./internal/tools",
		Tool:   tools.Bash,
		Intent: "Run tool unit tests",
		Out:    "ok  github.com/axispx/zeta/internal/tools\nexit: 0",
	})
	if !strings.HasPrefix(raw, styles.ToolIntent.Render("Run tool unit tests")+"\n$ go test ./internal/tools") {
		t.Fatalf("shell intent should use ToolIntent flush above command: %q", raw)
	}
	out := stripANSI(raw)
	want := "Run tool unit tests\n$ go test ./internal/tools\nok  github.com/axispx/zeta/internal/tools"
	if out != want {
		t.Fatalf("got %q, want %q", out, want)
	}

	denied := stripANSI(renderShellCall(Message{
		Role:   RoleTool,
		Text:   "bash git push",
		Tool:   tools.Bash,
		Intent: "Push branch to origin",
		Status: ToolDenied,
		Out:    "should hide",
	}))
	if denied != "Push branch to origin\n$ git push  denied" {
		t.Fatalf("denied = %q", denied)
	}

	run := stripANSI(renderShellRun([]Message{
		{Role: RoleTool, Text: "bash go test ./...", Tool: tools.Bash, Intent: "Run unit tests"},
		{Role: RoleTool, Text: "bash make build", Tool: tools.Bash, Intent: "Build zeta binary"},
	}))
	if !strings.Contains(run, "$ go test ./...\n\nBuild zeta binary\n$ make build") {
		t.Fatalf("described shell calls should separate with a blank line: %q", run)
	}
}

func TestRenderShellCallShowsLastLines(t *testing.T) {
	m := Message{
		Role: RoleTool,
		Text: "bash go test",
		Tool: tools.Bash,
		Out:  "a\nb\nc\nd\nexit: 0",
	}
	tail := lastNonEmptyLines(stripOKExit(m.Out), maxBashOutLines)
	if tail != "b\nc\nd" {
		t.Fatalf("tail=%q", tail)
	}
	out := renderShellCall(m)
	if !strings.HasPrefix(out, "$ go test\n") {
		t.Fatalf("cmd: %q", out)
	}
	if strings.Contains(out, "exit: 0") {
		t.Fatalf("should strip ok exit: %q", out)
	}
	for _, line := range strings.Split(tail, "\n") {
		if !strings.Contains(out, line) {
			t.Fatalf("missing %q: %q", line, out)
		}
	}
}

func TestRenderShellCallKeepsErrorExit(t *testing.T) {
	m := Message{
		Role: RoleTool,
		Text: "bash false",
		Tool: tools.Bash,
		Out:  "nope\nexit: 1",
	}
	out := renderShellCall(m)
	if !strings.Contains(out, "exit: 1") {
		t.Fatalf("expected error exit: %q", out)
	}
}

func TestRenderShellCallSkipsEmptyLines(t *testing.T) {
	m := Message{
		Role: RoleTool,
		Text: "bash echo",
		Tool: tools.Bash,
		Out:  "a\n\n\nb\n\nc",
	}
	out := renderShellCall(m)
	if strings.Contains(out, "\n\n") {
		t.Fatalf("empty lines in output: %q", out)
	}
	tail := lastNonEmptyLines(m.Out, maxBashOutLines)
	if tail != "a\nb\nc" {
		t.Fatalf("tail=%q", tail)
	}
}

func TestStripOKExit(t *testing.T) {
	if got := stripOKExit("hello\nexit: 0"); got != "hello" {
		t.Fatalf("got %q", got)
	}
	if got := stripOKExit("exit: 0"); got != "" {
		t.Fatalf("got %q", got)
	}
	if got := stripOKExit("nope\nexit: 1"); got != "nope\nexit: 1" {
		t.Fatalf("got %q", got)
	}
	if got := stripOKExit("x\nexit: 10"); got != "x\nexit: 10" {
		t.Fatalf("got %q", got)
	}
}

func TestLastNonEmptyLines(t *testing.T) {
	if got := lastNonEmptyLines("a\n\nb\n\n\nc\n", 2); got != "b\nc" {
		t.Fatalf("got %q", got)
	}
	if got := lastNonEmptyLines("\n\n", 3); got != "" {
		t.Fatalf("got %q", got)
	}
	if got := lastNonEmptyLines("only", 3); got != "only" {
		t.Fatalf("got %q", got)
	}
}

func TestToolGroupHeader(t *testing.T) {
	verbs, counts := toolGroupHeader([]string{"grep", "grep", "read"})
	if verbs != "Grepped, read" {
		t.Fatalf("verbs=%q", verbs)
	}
	if counts != "2 greps, 1 file" {
		t.Fatalf("counts=%q", counts)
	}
}

func TestWidthBody(t *testing.T) {
	out := widthBody("hi", 10)
	if lipgloss.Width(out) != 10 {
		t.Fatalf("width = %d", lipgloss.Width(out))
	}
}

func TestStackMainChromeKeepsInputStable(t *testing.T) {
	// layout() keeps mainH + gapH constant so the input row does not jump when
	// the gap grows from the reserved blank to busy status.
	const regionH = 20
	input, footer := "INPUT", "FOOTER"
	status := lipgloss.JoinVertical(lipgloss.Left, "", "⠋ working", "")

	stack := func(gap string) string {
		gh := styles.GapBeforeInput
		if gap != "" {
			gh = lipgloss.Height(gap)
		}
		mainH := regionH - gh
		if mainH < 1 {
			mainH = 1
		}
		main := strings.Repeat("m\n", mainH-1) + "m"
		// View folds main+gap before stackMainChrome.
		surface := lipgloss.JoinVertical(lipgloss.Left, main, gap)
		return stackMainChrome(surface, input, footer)
	}
	withGap := stack("")
	withStatus := stack(status)

	gapIdx := strings.Index(withGap, "INPUT")
	statusIdx := strings.Index(withStatus, "INPUT")
	if gapIdx < 0 || statusIdx < 0 {
		t.Fatal("missing INPUT")
	}
	gapH := lipgloss.Height(withGap[:gapIdx])
	if h := lipgloss.Height(withStatus[:statusIdx]); h != gapH {
		t.Fatalf("input jumped with status: gap-stack h=%d status-stack h=%d", gapH, h)
	}
}

func TestPinOverlayBottomStableMainHeight(t *testing.T) {
	main := "1\n2\n3\n4\n5"
	ov := "A\nB"
	got := pinOverlayBottom(main, ov)
	if lipgloss.Height(got) != 5 {
		t.Fatalf("height=%d want 5", lipgloss.Height(got))
	}
	if !strings.HasSuffix(strings.TrimRight(got, "\n"), "A\nB") {
		t.Fatalf("overlay not at panel:\n%s", got)
	}
}

func TestOverlayFloatKeepsStatusAndIdleGap(t *testing.T) {
	// Pin over main+status so total height is unchanged and list ends at INPUT.
	const mainH = 10
	main := strings.Repeat("m\n", mainH-1) + "m"
	status := lipgloss.JoinVertical(lipgloss.Left, "", "⠋ Waiting", "")
	ov := "A\nB\nC"
	above := lipgloss.JoinVertical(lipgloss.Left, main, status)
	beforeH := lipgloss.Height(above)
	pinned := pinOverlayBottom(above, ov)
	if lipgloss.Height(pinned) != beforeH {
		t.Fatalf("pinned height=%d want %d", lipgloss.Height(pinned), beforeH)
	}
	// Short overlay covers only the bottom of status; Waiting row can remain.
	busy := stackMainChrome(pinned, "INPUT", "FOOTER")
	if !strings.Contains(busy, "C") {
		t.Fatal("overlay missing")
	}
	idx := strings.Index(busy, "INPUT")
	if idx < 0 {
		t.Fatal("missing INPUT")
	}
	before := busy[:idx]
	lines := strings.Split(strings.TrimRight(before, "\n"), "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[len(lines)-1]) != "C" {
		t.Fatalf("want overlay flush on INPUT, last=%q", lines[len(lines)-1])
	}

	// Idle: pin over main + blank gap (empty string is still one JoinVertical row).
	idleSurface := lipgloss.JoinVertical(lipgloss.Left, main, "")
	if lipgloss.Height(idleSurface) != mainH+1 {
		t.Fatalf("idle surface height=%d want %d", lipgloss.Height(idleSurface), mainH+1)
	}
	idlePin := pinOverlayBottom(idleSurface, ov)
	if lipgloss.Height(idlePin) != mainH+1 {
		t.Fatalf("idle pin height=%d", lipgloss.Height(idlePin))
	}
	idle := stackMainChrome(idlePin, "INPUT", "FOOTER")
	if i := strings.Index(idle, "INPUT"); i < 0 {
		t.Fatal("missing INPUT idle")
	}
}
