package tui

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/axispx/zeta/internal/gitdiff"
	"github.com/axispx/zeta/internal/styles"
)

func keyPress(s string) tea.KeyPressMsg {
	switch s {
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}
	case "tab":
		return tea.KeyPressMsg{Code: tea.KeyTab}
	case "ctrl+l":
		return tea.KeyPressMsg{Code: 'l', Mod: tea.ModCtrl}
	case "left":
		return tea.KeyPressMsg{Code: tea.KeyLeft}
	case "right":
		return tea.KeyPressMsg{Code: tea.KeyRight}
	}
	r := []rune(s)[0]
	return tea.KeyPressMsg{Code: r, Text: s}
}

func changesModel(w, h int) *Model {
	m := testModel()
	m.term.width, m.term.height = w, h
	return m
}

func sampleFiles() []gitdiff.File {
	return []gitdiff.File{
		{Path: "a/one.go", Status: gitdiff.Modified, Added: 3, Deleted: 1},
		{Path: "b/two.go", Status: gitdiff.Deleted, Deleted: 9},
		{Path: "c/three.go", Status: gitdiff.Untracked, Added: 20},
	}
}

func openChanges(m *Model) {
	m.toggleChanges()
	m.changes.files = sampleFiles()
	m.changes.loaded = true
	m.syncChanges()
}

func TestChangesWidths(t *testing.T) {
	for _, tc := range []struct {
		termW          int
		wantPanel      int
		wantMain       int
		wantFullscreen bool
	}{
		{400, 160, 240, false},
		{200, 80, 120, false},
		{160, 64, 96, false},
		{120, 48, 72, false},
		{110, 44, 66, false},
		{109, 109, 109, true},
		{80, 80, 80, true},
	} {
		m := changesModel(tc.termW, 30)
		m.changes.open = true
		if got := m.changesWidth(); got != tc.wantPanel {
			t.Errorf("term %d: panel = %d, want %d", tc.termW, got, tc.wantPanel)
		}
		if got := m.mainW(); got != tc.wantMain {
			t.Errorf("term %d: main = %d, want %d", tc.termW, got, tc.wantMain)
		}
		if got := m.changesFullscreen(); got != tc.wantFullscreen {
			t.Errorf("term %d: fullscreen = %v", tc.termW, got)
		}
		m.changes.open = false
		if m.mainW() != tc.termW || m.changesWidth() != 0 {
			t.Errorf("term %d: closed panel still takes width", tc.termW)
		}
	}

	// Minimum (25%) and maximum (50%) bounds hold across odd and wide widths.
	for _, tc := range []struct {
		termW   int
		wantMin int
		wantMax int
	}{
		{110, 28, 55},
		{111, 28, 55},
		{120, 30, 60},
		{160, 40, 80},
		{200, 50, 100},
		{400, 100, 200},
	} {
		m := changesModel(tc.termW, 30)
		m.changes.open = true
		m.changes.widthShare = 0.01 // below 25%
		if got := m.changesWidth(); got != tc.wantMin {
			t.Errorf("term %d min: panel = %d, want %d", tc.termW, got, tc.wantMin)
		}
		if float64(m.changesWidth())/float64(tc.termW) < 0.25 {
			t.Errorf("term %d min: %d is below 25%%", tc.termW, m.changesWidth())
		}
		m.changes.widthShare = 0.99 // above 50%
		if got := m.changesWidth(); got != tc.wantMax {
			t.Errorf("term %d max: panel = %d, want %d", tc.termW, got, tc.wantMax)
		}
		if float64(m.changesWidth())/float64(tc.termW) > 0.50 {
			t.Errorf("term %d max: %d exceeds 50%%", tc.termW, m.changesWidth())
		}
	}
}

func TestChangesNarrowsTranscript(t *testing.T) {
	m := changesModel(160, 40)
	m.layout()
	full := m.transcript.contentW
	if full != 160 {
		t.Fatalf("contentW = %d, want 160", full)
	}
	m.toggleChanges()
	if got, want := m.transcript.contentW, 160-m.changesWidth(); got != want {
		t.Fatalf("contentW with panel = %d, want %d", got, want)
	}
	m.closeChanges()
	if m.transcript.contentW != full {
		t.Fatalf("contentW after close = %d, want %d", m.transcript.contentW, full)
	}
}

func TestChangesViewFitsTerminal(t *testing.T) {
	for _, size := range [][2]int{{160, 40}, {110, 30}, {90, 30}} {
		m := changesModel(size[0], size[1])
		m.layout()
		openChanges(m)
		out := ansi.Strip(m.View().Content)
		lines := strings.Split(out, "\n")
		if len(lines) != size[1] {
			t.Errorf("%dx%d: %d rows", size[0], size[1], len(lines))
		}
		for i, l := range lines {
			if w := ansi.StringWidth(l); w != size[0] {
				t.Fatalf("%dx%d: row %d is %d cols: %q", size[0], size[1], i, w, l)
			}
		}
		if !strings.Contains(out, "3 files changed") {
			t.Errorf("%dx%d: summary missing:\n%s", size[0], size[1], out)
		}
	}
}

func TestChangesKeys(t *testing.T) {
	m := changesModel(160, 40)
	m.layout()

	if _, ok := m.handleChangesRoute(keyPress("j")); ok {
		t.Fatal("closed panel claimed a key")
	}
	if _, ok := m.handleChangesRoute(keyPress("ctrl+l")); !ok || !m.changes.open || !m.changes.focused {
		t.Fatal("ctrl+l should open and focus")
	}
	m.changes.files = sampleFiles()

	m.handleChangesRoute(keyPress("j"))
	m.handleChangesRoute(keyPress("j"))
	m.handleChangesRoute(keyPress("j")) // past the end stays on the last file
	if m.changes.sel != 2 {
		t.Errorf("sel = %d after j j j, want 2", m.changes.sel)
	}
	m.handleChangesRoute(keyPress("k"))
	if m.changes.sel != 1 {
		t.Errorf("sel = %d after k, want 1", m.changes.sel)
	}

	// Focused: ordinary typing is swallowed, never reaching the composer.
	if _, ok := m.handleChangesRoute(keyPress("x")); !ok {
		t.Error("focused panel let a key through")
	}

	m.handleChangesRoute(keyPress("tab"))
	if m.changes.focused || !m.changes.open {
		t.Fatal("tab should hand focus back to the chat and keep the panel open")
	}
	if _, ok := m.handleChangesRoute(keyPress("j")); ok {
		t.Fatal("unfocused panel claimed a key")
	}
	m.handleChangesRoute(keyPress("ctrl+l"))
	if !m.changes.focused {
		t.Fatal("ctrl+l should refocus an open panel")
	}
	m.handleChangesRoute(keyPress("esc"))
	if m.changes.open {
		t.Fatal("esc should close")
	}
	if m.transcript.contentW != 160 {
		t.Errorf("chat did not get its width back: %d", m.transcript.contentW)
	}
}

func TestChangesYieldsToPrompts(t *testing.T) {
	m := changesModel(160, 40)
	m.layout()
	openChanges(m)
	m.panel.ask = &askPrompt{}
	if m.changesActive() {
		t.Error("panel kept the keys while a prompt is open")
	}
	if _, ok := m.handleChangesRoute(keyPress("ctrl+l")); ok {
		t.Error("ctrl+l handled while a prompt is open")
	}
}

func TestChangesFullscreenNeverLosesKeys(t *testing.T) {
	m := changesModel(90, 30)
	m.layout()
	openChanges(m)
	m.handleChangesRoute(keyPress("tab")) // no chat to return to
	if !m.changesActive() {
		t.Error("fullscreen panel lost focus")
	}
	m.handleChangesRoute(keyPress("q"))
	if m.changes.open {
		t.Error("q should close")
	}
}

func TestChangesMouse(t *testing.T) {
	m := changesModel(160, 40)
	m.layout()
	openChanges(m)
	m.changes.focused = false
	g := changesGeometry(m.term.height, len(m.changes.files))

	// A click on the chat is left for the chat.
	if _, ok := m.handleChangesClick(tea.MouseClickMsg{X: 5, Y: 5, Button: tea.MouseLeft}); ok {
		t.Error("click on the chat claimed")
	}
	if m.changes.focused {
		t.Error("chat click focused the panel")
	}

	x := m.mainW() + 4
	if _, ok := m.handleChangesClick(tea.MouseClickMsg{X: x, Y: g.listY + 2, Button: tea.MouseLeft}); !ok {
		t.Fatal("click in the panel not claimed")
	}
	if !m.changes.focused || m.changes.sel != 2 {
		t.Errorf("focused=%v sel=%d, want focused on file 2", m.changes.focused, m.changes.sel)
	}

	// Clicking below the list focuses without moving the cursor.
	m.handleChangesClick(tea.MouseClickMsg{X: x, Y: g.diffY, Button: tea.MouseLeft})
	if m.changes.sel != 2 {
		t.Errorf("sel moved to %d", m.changes.sel)
	}

	// Wheel over the panel is the panel's; over the chat it is not.
	m.changes.rows = make([]string, 200)
	m.syncChanges()
	if !m.handleChangesWheel(tea.MouseWheelMsg{X: x, Y: g.diffY, Button: tea.MouseWheelDown}) {
		t.Fatal("wheel over the panel not claimed")
	}
	if m.changes.vp.YOffset() != changesWheel {
		t.Errorf("offset = %d, want %d", m.changes.vp.YOffset(), changesWheel)
	}
	if m.handleChangesWheel(tea.MouseWheelMsg{X: 3, Y: 3, Button: tea.MouseWheelDown}) {
		t.Error("wheel over the chat claimed")
	}
}

func TestChangesListReplyHandling(t *testing.T) {
	m := changesModel(160, 40)
	m.layout()
	m.toggleChanges()
	m.changes.listGen = 5

	if cmd := m.handleChangesList(changesListMsg{gen: 4, files: sampleFiles()}); cmd != nil || m.changes.loaded {
		t.Fatal("stale listing applied")
	}

	m.handleChangesList(changesListMsg{gen: 5, files: sampleFiles()})
	m.changes.sel = 1
	// A refresh that reorders keeps the cursor on the same path.
	files := sampleFiles()
	files = append([]gitdiff.File{{Path: "0/new.go", Status: gitdiff.Untracked, Added: 1}}, files...)
	m.changes.listGen = 6
	m.handleChangesList(changesListMsg{gen: 6, files: files})
	if f, _ := m.changes.selected(); f.Path != "b/two.go" {
		t.Errorf("cursor on %q after refresh, want b/two.go", f.Path)
	}

	// The file vanished: fall back to the first row rather than out of range.
	m.changes.listGen = 7
	m.handleChangesList(changesListMsg{gen: 7, files: files[:1]})
	if m.changes.sel != 0 {
		t.Errorf("sel = %d", m.changes.sel)
	}

	m.changes.listGen = 8
	m.handleChangesList(changesListMsg{gen: 8, err: gitdiff.ErrNotRepo})
	if m.changes.err == "" || len(m.changes.files) != 0 {
		t.Errorf("err=%q files=%d", m.changes.err, len(m.changes.files))
	}
	if !strings.Contains(ansi.Strip(m.renderChanges(80, 20, true)), "Not a git repository") {
		t.Error("error not shown")
	}
}

func TestChangesDiffReplyHandling(t *testing.T) {
	m := changesModel(160, 40)
	m.layout()
	openChanges(m)
	m.changes.repo = &gitdiff.Repo{}
	m.changes.diffGen = 3
	d := gitdiff.Parse("@@ -1 +1 @@\n-old\n+new\n")

	m.handleChangesDiff(changesDiffMsg{gen: 2, path: "a/one.go", diff: d})
	if m.changes.diffPath != "" {
		t.Fatal("stale diff applied")
	}
	m.handleChangesDiff(changesDiffMsg{gen: 3, path: "a/one.go", diff: d})
	if m.changes.diffPath != "a/one.go" || len(m.changes.rows) != 2 {
		t.Fatalf("path=%q rows=%d", m.changes.diffPath, len(m.changes.rows))
	}
	out := ansi.Strip(m.renderChanges(m.changesWidth(), 40, true))
	for _, want := range []string{"a/one.go", "old", "new"} {
		if !strings.Contains(out, want) {
			t.Errorf("panel missing %q:\n%s", want, out)
		}
	}
}

func TestBuildDiffRows(t *testing.T) {
	d := gitdiff.Parse(strings.Join([]string{
		"@@ -8,3 +8,3 @@",
		" keep",
		"-removed()",
		"+added()",
		"@@ -120 +120 @@",
		" tail\x1b[31m",
	}, "\n"))
	chrome := styles.NewChrome(nil, true)
	rows := buildDiffRows(d, "x.go", 40, chrome)
	if len(rows) != 5 { // context, del, add, hunk separator, context
		t.Fatalf("rows = %d: %q", len(rows), rows)
	}
	plain := make([]string, len(rows))
	for i, r := range rows {
		plain[i] = ansi.Strip(r)
		if w := ansi.StringWidth(r); w != 40 {
			t.Errorf("row %d is %d wide, want 40: %q", i, w, plain[i])
		}
	}
	want := []string{
		"  8   keep",
		"  9 - removed()",
		"  9 + added()",
		"  ⋯",
		"120   tail·[31m",
	}
	for i, w := range want {
		if i >= len(plain) || strings.TrimRight(plain[i], " ") != strings.TrimRight(w, " ") {
			t.Errorf("row %d = %q, want %q", i, plain[min(i, len(plain)-1)], w)
		}
	}
	for _, r := range rows {
		if strings.Contains(strings.ReplaceAll(r, "\x1b[", ""), "\x1b") {
			t.Errorf("raw ESC from file text leaked: %q", r)
		}
	}
}

func TestBuildDiffRowsTintsAndTruncates(t *testing.T) {
	d := gitdiff.Parse("@@ -1 +1 @@\n-" + strings.Repeat("x", 100) + "\n+y\n")
	chrome := styles.NewChrome(testBg{}, true)
	rows := buildDiffRows(d, "notes.txt", 30, chrome)
	if len(rows) != 2 {
		t.Fatalf("rows = %d", len(rows))
	}
	if !strings.Contains(ansi.Strip(rows[0]), "…") {
		t.Error("long line not truncated")
	}
	if rows[0] == rows[1] || !strings.Contains(rows[0], "\x1b[") {
		t.Error("tinted rows should be styled")
	}
	for i, r := range rows {
		if ansi.StringWidth(r) != 30 {
			t.Errorf("row %d width %d", i, ansi.StringWidth(r))
		}
	}
}

func TestBuildDiffRowsGutterAndIntralineTints(t *testing.T) {
	d := gitdiff.Parse(strings.Join([]string{
		"@@ -1,3 +1,3 @@",
		" func run() {",
		"-    return compute(oldVal, 1)",
		"+    return compute(newVal, 2)",
		" }",
	}, "\n"))
	chrome := styles.NewChrome(testBg{}, true)
	rows := buildDiffRows(d, "app.go", 50, chrome)
	if len(rows) != 4 {
		t.Fatalf("rows = %d, want 4", len(rows))
	}

	delRow, addRow := rows[1], rows[2]
	for _, want := range []string{bgSGR(chrome.DiffDelGutterBg), bgSGR(chrome.DiffDelBg), bgSGR(chrome.DiffDelEmphBg)} {
		if !strings.Contains(delRow, want) {
			t.Errorf("del row missing %s: %q", want, delRow)
		}
	}
	for _, want := range []string{bgSGR(chrome.DiffAddGutterBg), bgSGR(chrome.DiffAddBg), bgSGR(chrome.DiffAddEmphBg)} {
		if !strings.Contains(addRow, want) {
			t.Errorf("add row missing %s: %q", want, addRow)
		}
	}
	// Truncating a line with intra-line spans beyond the cut point must not panic
	// and must still fit width exactly.
	longDiff := gitdiff.Parse("@@ -1 +1 @@\n-keep " + strings.Repeat("a", 80) + " oldEnd\n+keep " + strings.Repeat("a", 80) + " newEnd\n")
	for i, r := range buildDiffRows(longDiff, "app.go", 30, chrome) {
		if w := ansi.StringWidth(r); w != 30 {
			t.Errorf("truncated row %d width = %d, want 30", i, w)
		}
	}
}

func TestBuildDiffRowsSpecialCases(t *testing.T) {
	chrome := styles.NewChrome(nil, true)
	if r := buildDiffRows(gitdiff.Diff{Binary: true}, "a.png", 30, chrome); !strings.Contains(ansi.Strip(r[0]), "Binary") {
		t.Errorf("binary = %q", r)
	}
	if r := buildDiffRows(gitdiff.Diff{}, "a.go", 30, chrome); !strings.Contains(ansi.Strip(r[0]), "No textual changes") {
		t.Errorf("empty = %q", r)
	}

	var lines []string
	lines = append(lines, "@@ -0,0 +1,6000 @@")
	for i := 0; i < 6000; i++ {
		lines = append(lines, "+x")
	}
	rows := buildDiffRows(gitdiff.Parse(strings.Join(lines, "\n")), "a.txt", 30, chrome)
	if len(rows) != maxDiffRows+1 || !strings.Contains(ansi.Strip(rows[len(rows)-1]), "1000 more lines") {
		t.Errorf("rows = %d, last = %q", len(rows), ansi.Strip(rows[len(rows)-1]))
	}
}

// testBg is an opaque terminal background.
type testBg struct{}

func (testBg) RGBA() (r, g, b, a uint32) { return 0x1000, 0x1000, 0x1000, 0xffff }

func TestChangesGeometry(t *testing.T) {
	for _, tc := range []struct{ h, files int }{{40, 3}, {40, 100}, {12, 5}, {8, 1}, {3, 0}} {
		g := changesGeometry(tc.h, tc.files)
		if g.listH < 1 || g.diffH < 1 {
			t.Errorf("h=%d files=%d: %+v", tc.h, tc.files, g)
		}
		if tc.h >= 12 && g.diffY+g.diffH > tc.h {
			t.Errorf("h=%d files=%d: overflows: %+v", tc.h, tc.files, g)
		}
	}
	if g := changesGeometry(60, 100); g.listH != changesListMax {
		t.Errorf("list takes %d rows of 60, want the cap %d", g.listH, changesListMax)
	}
	if g := changesGeometry(40, 2); g.listH != 2 {
		t.Errorf("two files take %d rows", g.listH)
	}
}

func TestChangesFileRowFits(t *testing.T) {
	long := gitdiff.File{Path: strings.Repeat("dir/", 20) + "file.go", Added: 1234, Deleted: 5678}
	for _, sel := range []bool{false, true} {
		row := changesFileRow(long, sel, 40)
		if w := ansi.StringWidth(row); w != 40 {
			t.Errorf("selected=%v: width %d: %q", sel, w, ansi.Strip(row))
		}
		if !strings.HasSuffix(ansi.Strip(row), "+1234 -5678") {
			t.Errorf("counts not right-aligned: %q", ansi.Strip(row))
		}
		if !strings.Contains(ansi.Strip(row), "file.go") {
			t.Errorf("file name cut: %q", ansi.Strip(row))
		}
	}
	bin := changesFileRow(gitdiff.File{Path: "i.png", Binary: true}, false, 30)
	if !strings.HasSuffix(ansi.Strip(bin), "binary") {
		t.Errorf("binary row = %q", ansi.Strip(bin))
	}
}

func TestChangesSlashCommandRegistered(t *testing.T) {
	if c, ok := lookupCommand("/diff"); !ok || c.skill {
		t.Fatalf("lookup = %+v, %v", c, ok)
	}
	m := changesModel(160, 40)
	m.layout()
	m.runCommand("/diff")
	if !m.changes.open || !m.changes.focused {
		t.Fatalf("/diff did not open and focus the panel: open=%v focused=%v", m.changes.open, m.changes.focused)
	}
	// Typing /diff again happens from the composer, where the panel is unfocused.
	m.setChangesFocus(false)
	m.runCommand("/diff")
	if m.changes.open {
		t.Fatal("second /diff did not close the open panel")
	}
}

func TestChangesAgainstRealRepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q")
	write("main.go", "package main\n\nfunc main() {}\n")
	git("add", ".")
	git("commit", "-qm", "init")
	write("main.go", "package main\n\nfunc main() {\n\tprintln(1)\n}\n")
	write("notes.md", "# hi\n")

	m := changesModel(160, 40)
	m.session.WS.Abs = dir
	m.layout()
	cmd := m.toggleChanges()
	if cmd == nil {
		t.Fatal("opening should read git")
	}
	next := m.handleChangesList(cmd().(changesListMsg))
	if len(m.changes.files) != 2 {
		t.Fatalf("files = %+v", m.changes.files)
	}
	if next == nil {
		t.Fatal("a listing should trigger the first diff load")
	}
	m.handleChangesDiff(next().(changesDiffMsg))

	out := ansi.Strip(m.View().Content)
	for _, want := range []string{"2 files changed", "main.go", "notes.md", "println(1)"} {
		if !strings.Contains(out, want) {
			t.Errorf("view missing %q:\n%s", want, out)
		}
	}

	// A tool that edits files refreshes; one that cannot does not.
	if m.refreshChangesAfter("read") != nil || m.refreshChangesAfter("edit") == nil {
		t.Error("refresh-after-tool policy wrong")
	}
}

func TestChangesFocusIsVisible(t *testing.T) {
	m := changesModel(160, 40)
	m.layout()
	m.composer.textarea.Focus()
	openChanges(m)
	m.changes.rows = []string{"first diff row", "second diff row"}
	m.syncChanges()

	if m.composer.textarea.Focused() {
		t.Error("composer cursor stays live while the panel has the keys")
	}
	focused := m.renderChanges(m.changesWidth(), 40, true)

	m.handleChangesRoute(keyPress("tab"))
	if !m.composer.textarea.Focused() {
		t.Error("composer not refocused when the keys return to it")
	}
	unfocused := m.renderChanges(m.changesWidth(), 40, true)
	if focused == unfocused {
		t.Error("focus is not visible")
	}
	if ansi.Strip(focused) != ansi.Strip(unfocused) {
		t.Error("focus cue must not change the text")
	}
	// Only the edge differs: every other cell is styled the same either way.
	fl, ul := strings.Split(focused, "\n"), strings.Split(unfocused, "\n")
	for i := range fl {
		_, frest, _ := strings.Cut(fl[i], "│")
		_, urest, _ := strings.Cut(ul[i], "│")
		urest = strings.TrimPrefix(urest, "\x1b[m") // closes the dim edge's style
		if frest != urest {
			t.Fatalf("row %d differs beyond the edge:\n%q\n%q", i, fl[i], ul[i])
		}
	}

	m.handleChangesRoute(keyPress("ctrl+l"))
	if m.composer.textarea.Focused() {
		t.Error("refocusing the panel left the composer live")
	}
	m.handleChangesRoute(keyPress("esc"))
	if !m.composer.textarea.Focused() {
		t.Error("closing the panel did not return the cursor to the composer")
	}

	// A click on the chat hands the keys back.
	openChanges(m)
	m.handleChangesClick(tea.MouseClickMsg{X: 3, Y: 3, Button: tea.MouseLeft})
	if m.changes.focused || !m.composer.textarea.Focused() {
		t.Error("click on the chat did not move focus")
	}
}

func TestChangesTabFocusesPanelOnlyWhenIdle(t *testing.T) {
	m := changesModel(160, 40)
	m.layout()
	m.composer.textarea.Focus()
	openChanges(m)
	m.handleChangesRoute(keyPress("tab")) // panel -> chat
	if m.changes.focused {
		t.Fatal("tab did not leave the panel")
	}

	// Text in the composer: Tab keeps its own meaning.
	m.composer.textarea.SetValue("draft")
	if _, ok := m.handleChangesRoute(keyPress("tab")); ok || m.changes.focused {
		t.Fatal("tab stole a keystroke from a draft")
	}

	// Empty composer: Tab goes back into the panel and the cursor follows.
	m.composer.textarea.SetValue("")
	if _, ok := m.handleChangesRoute(keyPress("tab")); !ok || !m.changes.focused {
		t.Fatal("tab did not focus the panel")
	}
	if m.composer.textarea.Focused() {
		t.Error("composer stayed live")
	}

	// Closed panel: Tab is not ours.
	m.closeChanges()
	if _, ok := m.handleChangesRoute(keyPress("tab")); ok {
		t.Error("tab claimed with the panel closed")
	}
}

func TestBacktickWrap(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"foo()", "`foo()`"},
		{"a `b` c", "``a `b` c``"},
		{"`x`", "`` `x` ``"},
		{"one\ntwo", "```\none\ntwo\n```"},
		{"```go\nx\n```", "````\n```go\nx\n```\n````"},
	} {
		if got := backtickWrap(tc.in, ""); got != tc.want {
			t.Errorf("backtickWrap(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// dragModel is a wide model with the panel open on a loaded diff for a/one.go.
func dragModel(t *testing.T, diff string) *Model {
	t.Helper()
	m := changesModel(160, 40)
	m.layout()
	m.composer.textarea.Focus()
	openChanges(m)
	m.changes.diffGen = 1
	m.handleChangesDiff(changesDiffMsg{gen: 1, path: "a/one.go", diff: gitdiff.Parse(diff)})
	if len(m.changes.rows) == 0 {
		t.Fatal("diff did not render")
	}
	return m
}

// at is the terminal cell of text column col on diff row row.
func at(m *Model, row, col int) (x, y int) {
	g := changesGeometry(m.term.height, len(m.changes.files))
	x0 := m.mainW()
	if m.changesFullscreen() {
		x0 = 0
	}
	return x0 + 2 + m.changes.gutterW + col, g.diffY + row
}

func drag(m *Model, r0, c0, r1, c1 int) tea.Cmd {
	x0, y0 := at(m, r0, c0)
	x1, y1 := at(m, r1, c1)
	m.handleChangesClick(tea.MouseClickMsg{X: x0, Y: y0, Button: tea.MouseLeft})
	m.handleChangesMotion(tea.MouseMotionMsg{X: x1, Y: y1, Button: tea.MouseLeft})
	cmd, _ := m.handleChangesRelease(tea.MouseReleaseMsg{X: x1, Y: y1, Button: tea.MouseLeft})
	return cmd
}

const dragDiff = "@@ -1,5 +1,5 @@\n line0\n-old1\n+line1\n\n line4"

func TestCodeFenceIsABlockEvenForOneLine(t *testing.T) {
	if got := codeFence("-x", "diff"); got != "```diff\n-x\n```" {
		t.Errorf("got %q", got)
	}
	if got := codeFence("a ``` b", "diff"); got != "````diff\na ``` b\n````" {
		t.Errorf("a fence inside the text must be outgrown: %q", got)
	}
}

func TestBacktickWrapTagsBlocksWithLanguage(t *testing.T) {
	if got := backtickWrap("a\nb", "go"); got != "```go\na\nb\n```" {
		t.Errorf("got %q", got)
	}
	if got := backtickWrap("a", "go"); got != "`a`" {
		t.Errorf("inline spans take no language: %q", got)
	}
	if fenceLanguage("x/y.go") != "go" || fenceLanguage("README.md") != "md" || fenceLanguage("notes.zzzunknown") != "" {
		t.Errorf("languages: %q %q", fenceLanguage("x/y.go"), fenceLanguage("README.md"))
	}
}

func TestDiffSnippetHeader(t *testing.T) {
	for _, tc := range []struct {
		path string
		sel  diffSelection
		want string
	}{
		{"a/b.go", diffSelection{first: 12, last: 12}, "@a/b.go#L12"},
		{"a/b.go", diffSelection{first: 12, last: 18}, "@a/b.go#L12-18"},
		{"a/b.go", diffSelection{diff: true, first: 12, last: 18}, "@a/b.go#L12-18"},
		{"a/b.go", diffSelection{first: 2, last: 3, removed: true}, "@a/b.go#L2-3 (removed)"},
		{"a/b.go", diffSelection{}, "@a/b.go"},
		{"my dir/b.go", diffSelection{first: 4, last: 4}, "`my dir/b.go#L4`"},
	} {
		if got := diffSnippetHeader(tc.path, tc.sel); got != tc.want {
			t.Errorf("%+v = %q, want %q", tc.sel, got, tc.want)
		}
	}
}

func TestDragSelectInsertsInlineSnippet(t *testing.T) {
	m := dragModel(t, "@@ -1 +1 @@\n foo := bar(1, 2)\n")
	drag(m, 0, 4, 0, 9) // ":= bar"
	if got := m.composer.textarea.Value(); got != "@a/one.go#L1 `:= bar`\n" {
		t.Fatalf("composer = %q", got)
	}
	if m.changes.drag.has() {
		t.Error("selection outlived the release")
	}
	if m.changes.focused || !m.composer.textarea.Focused() {
		t.Error("keys should move to the composer after a snippet is inserted")
	}
}

func TestDragSelectSpansRowsAndSkipsGutters(t *testing.T) {
	m := dragModel(t, dragDiff)
	drag(m, 0, 0, 4, 40)
	want := "@a/one.go#L1-4\n```diff\n line0\n-old1\n+line1\n \n line4\n```\n"
	if got := m.composer.textarea.Value(); got != want {
		t.Fatalf("composer = %q, want %q", got, want)
	}
}

func TestDragSelectBackwardsAndPartialRows(t *testing.T) {
	m := dragModel(t, dragDiff)
	drag(m, 2, 2, 0, 1) // upward drag: row 0 from col 1, row 2 through col 2
	if got := m.composer.textarea.Value(); got != "@a/one.go#L1-2\n```diff\n line0\n-old1\n+line1\n```\n" {
		t.Fatalf("composer = %q", got)
	}
}

func TestDragSelectChangedLinesAreMarkedAndNumbered(t *testing.T) {
	for _, tc := range []struct {
		name   string
		diff   string
		r0, r1 int
		want   string
	}{
		{
			"middle of a hunk keeps real line numbers",
			"@@ -10,4 +10,4 @@\n a\n-b\n+B\n c\n",
			2, 3, // "+B", " c"
			"@a/one.go#L11-12\n```diff\n+B\n c\n```\n",
		},
		{
			"new file",
			"@@ -0,0 +1,3 @@\n+x\n+y\n+z\n",
			1, 2,
			"@a/one.go#L2-3\n```diff\n+y\n+z\n```\n",
		},
		{
			"only removed lines are numbered in the old file",
			"@@ -5,3 +5 @@\n a\n-b\n-c\n",
			1, 2,
			"@a/one.go#L6-7 (removed)\n```diff\n-b\n-c\n```\n",
		},
		{
			"two hunks are told apart by a gap marker",
			"@@ -1 +1 @@\n-a\n+A\n@@ -9 +9 @@\n-b\n+B\n",
			0, 4,
			"@a/one.go#L1-9\n```diff\n-a\n+A\n...\n-b\n+B\n```\n",
		},
		{
			"a no-newline note does not read as a gap",
			"@@ -1 +1 @@\n-x\n\\ No newline at end of file\n+x\n",
			0, 2,
			"@a/one.go#L1\n```diff\n-x\n+x\n```\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := dragModel(t, tc.diff)
			drag(m, tc.r0, 0, tc.r1, 40)
			if got := m.composer.textarea.Value(); got != tc.want {
				t.Fatalf("composer = %q\nwant       %q", got, tc.want)
			}
		})
	}
}

func TestDragSelectOfChangedLineTakesTheWholeLine(t *testing.T) {
	m := dragModel(t, "@@ -1 +1 @@\n-old line\n+new line\n")
	drag(m, 1, 4, 1, 6) // a few cells of "+new line"
	want := "@a/one.go#L1\n```diff\n+new line\n```\n"
	if got := m.composer.textarea.Value(); got != want {
		t.Fatalf("composer = %q, want %q", got, want)
	}
}

func TestDragSelectSkipsHunkSeparators(t *testing.T) {
	m := dragModel(t, "@@ -1 +1 @@\n a\n@@ -9 +9 @@\n b\n")
	drag(m, 0, 0, 2, 30)
	got := m.composer.textarea.Value()
	if strings.Contains(got, "⋯") || got != "@a/one.go#L1-9\n```go\na\nb\n```\n" {
		t.Fatalf("composer = %q", got)
	}
}

func TestDragSelectSpacingAroundExistingText(t *testing.T) {
	m := dragModel(t, "@@ -1 +1 @@\n foo\n")
	m.composer.textarea.SetValue("look at")
	m.composer.textarea.MoveToEnd()
	drag(m, 0, 0, 0, 2)
	if got := m.composer.textarea.Value(); got != "look at\n@a/one.go#L1 `foo`\n" {
		t.Fatalf("inline after text = %q", got)
	}

	m = dragModel(t, dragDiff)
	m.composer.textarea.SetValue("look at")
	m.composer.textarea.MoveToEnd()
	drag(m, 0, 0, 1, 30)
	if got := m.composer.textarea.Value(); got != "look at\n@a/one.go#L1\n```diff\n line0\n-old1\n```\n" {
		t.Fatalf("block after text = %q", got)
	}
}

func TestDragSelectTakesWholeOfTruncatedRow(t *testing.T) {
	long := strings.Repeat("x", 120)
	m := dragModel(t, "@@ -1 +1 @@\n "+long+"\n")
	drag(m, 0, 0, 0, 200) // far past the visible edge
	if got := m.composer.textarea.Value(); got != "@a/one.go#L1 `"+long+"`\n" {
		t.Fatalf("did not copy the full %d chars: %q", len(long), got)
	}
}

func TestDragSelectNeedsADrag(t *testing.T) {
	m := dragModel(t, dragDiff)
	x, y := at(m, 0, 2)
	m.handleChangesClick(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	m.handleChangesRelease(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
	if got := m.composer.textarea.Value(); got != "" {
		t.Fatalf("a click inserted %q", got)
	}
	if !m.changes.focused {
		t.Error("the click should still focus the panel")
	}
}

func TestDragSelectIsHighlightedWhileDragging(t *testing.T) {
	m := dragModel(t, dragDiff)
	before := m.renderChanges(m.changesWidth(), 40, true)
	x0, y0 := at(m, 0, 0)
	x1, y1 := at(m, 1, 3)
	m.handleChangesClick(tea.MouseClickMsg{X: x0, Y: y0, Button: tea.MouseLeft})
	m.handleChangesMotion(tea.MouseMotionMsg{X: x1, Y: y1, Button: tea.MouseLeft})
	during := m.renderChanges(m.changesWidth(), 40, true)
	if during == before || !strings.Contains(during, "\x1b[7m") {
		t.Error("the dragged range is not highlighted")
	}
	if ansi.Strip(during) != ansi.Strip(before) {
		t.Error("highlighting changed the text")
	}
}

func TestDragSelectClearedWhenDiffReloads(t *testing.T) {
	m := dragModel(t, dragDiff)
	x, y := at(m, 0, 0)
	m.handleChangesClick(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	if !m.changes.drag.has() {
		t.Fatal("drag did not start")
	}
	m.changes.diffGen = 2
	m.handleChangesDiff(changesDiffMsg{gen: 2, path: "a/one.go", diff: gitdiff.Parse("@@ -1 +1 @@\n z\n")})
	if m.changes.drag.has() {
		t.Error("a drag over rows that no longer exist survived the reload")
	}
}

func TestDiffLoadErrorIsShown(t *testing.T) {
	m := dragModel(t, dragDiff)
	m.changes.diffGen = 2
	m.handleChangesDiff(changesDiffMsg{gen: 2, path: "a/one.go", err: errors.New("git exploded")})
	if out := ansi.Strip(m.renderChanges(m.changesWidth(), 40, true)); !strings.Contains(out, "git exploded") {
		t.Errorf("error replaced by a rebuild:\n%s", out)
	}
}

func TestDragSelectOfRemovedLinesIsNumberedInTheOldFile(t *testing.T) {
	m := dragModel(t, dragDiff)
	drag(m, 1, 0, 1, 30) // only the removed row
	if got := m.composer.textarea.Value(); got != "@a/one.go#L2 (removed)\n```diff\n-old1\n```\n" {
		t.Fatalf("composer = %q", got)
	}
}

func TestDragSelectLeavesTheCursorBelowTheSnippet(t *testing.T) {
	m := dragModel(t, dragDiff)
	drag(m, 0, 0, 0, 4)
	if m.composer.textarea.Line() != 1 || m.composer.textarea.Column() != 0 {
		t.Fatalf("cursor at line %d col %d, want the empty line below",
			m.composer.textarea.Line(), m.composer.textarea.Column())
	}
	m.composer.textarea.InsertString("why?")
	if got := m.composer.textarea.Value(); got != "@a/one.go#L1 `line0`\nwhy?" {
		t.Fatalf("typing after the snippet = %q", got)
	}
}

func TestDiffSnippetPathIsRelativeToTheWorkingDirectory(t *testing.T) {
	m := dragModel(t, dragDiff)
	m.changes.repo = &gitdiff.Repo{Root: "/repo"}
	m.session.WS.Abs = "/repo/a"
	if got := m.diffSnippetPath(); got != "one.go" {
		t.Errorf("under the cwd: %q", got)
	}
	m.session.WS.Abs = "/repo"
	if got := m.diffSnippetPath(); got != "a/one.go" {
		t.Errorf("at the root: %q", got)
	}
	m.session.WS.Abs = "/repo/other"
	if got := m.diffSnippetPath(); got != "/repo/a/one.go" {
		t.Errorf("outside the cwd should be absolute: %q", got)
	}
}

func TestDragSelectAppendsAtTheEndWhateverTheCursor(t *testing.T) {
	m := dragModel(t, "@@ -1 +1 @@\n foo\n")
	m.composer.textarea.SetValue("first line\nsecond line")
	m.composer.textarea.MoveToBegin() // cursor at the very start of the draft
	drag(m, 0, 0, 0, 2)
	want := "first line\nsecond line\n@a/one.go#L1 `foo`\n"
	if got := m.composer.textarea.Value(); got != want {
		t.Fatalf("composer = %q, want %q", got, want)
	}
	if m.composer.textarea.Line() != 3 || m.composer.textarea.Column() != 0 {
		t.Fatalf("cursor at line %d col %d, want the empty last line", m.composer.textarea.Line(), m.composer.textarea.Column())
	}

	// A second selection stacks below the first.
	m.composer.textarea.MoveToBegin()
	drag(m, 0, 0, 0, 2)
	if got := m.composer.textarea.Value(); got != want+"@a/one.go#L1 `foo`\n" {
		t.Fatalf("second snippet = %q", got)
	}
}

// cursorVisible reports whether the composer's cursor row is inside the rows
// the textarea is showing. Test text is short enough that nothing wraps, so the
// logical line is the visual row.
func cursorVisible(m *Model) bool {
	ta := &m.composer.textarea
	return ta.Line() >= ta.ScrollYOffset() && ta.Line() < ta.ScrollYOffset()+ta.Height()
}

func TestDragSelectOfAScreenfulKeepsTheComposerCursorInView(t *testing.T) {
	var rows []string
	rows = append(rows, "@@ -1,40 +1,40 @@")
	for i := 0; i < 40; i++ {
		rows = append(rows, " row")
	}
	m := dragModel(t, strings.Join(rows, "\n")+"\n")
	m.layout()
	drag(m, 0, 0, 39, 30)

	ta := &m.composer.textarea
	if ta.Line() < inputMaxHeight {
		t.Fatalf("setup: only %d lines, the composer never overflowed", ta.Line())
	}
	if !cursorVisible(m) {
		t.Fatalf("cursor on line %d but the composer shows rows %d-%d",
			ta.Line(), ta.ScrollYOffset(), ta.ScrollYOffset()+ta.Height()-1)
	}
	if !strings.HasSuffix(ansi.Strip(ta.View()), "\n") && !strings.Contains(ansi.Strip(ta.View()), "```") {
		t.Errorf("the bottom of the snippet is not what the composer shows:\n%s", ansi.Strip(ta.View()))
	}
}

func TestComposerCursorStaysInViewAfterFileDrop(t *testing.T) {
	m := draftModel("")
	m.layout()
	m.composer.textarea.SetValue(strings.Repeat("line\n", 30))
	m.composer.textarea.MoveToBegin()
	m.insertDropPaths([]string{"a.txt"})
	m.composer.textarea.MoveToEnd()
	if !cursorVisible(m) {
		t.Fatal("cursor out of view after a drop into a tall draft")
	}
}

func TestChangesMouseBlockedByModals(t *testing.T) {
	m := changesModel(160, 40)
	m.toggleChanges()
	m.changes.files = []gitdiff.File{{Path: "a.go"}, {Path: "b.go"}}
	m.changes.diffPath = "a.go"
	m.changes.rows = make([]string, 80)
	m.syncChanges()

	x := m.mainW() + 4
	g := changesGeometry(40, len(m.changes.files))

	for _, name := range []string{"picker", "config"} {
		m.picker.active = name == "picker"
		m.config.active = name == "config"
		if _, ok := m.handleChangesClick(tea.MouseClickMsg{X: x, Y: g.listY + 1, Button: tea.MouseLeft}); ok {
			t.Errorf("%s: click leaked to changes panel", name)
		}
		if m.handleChangesWheel(tea.MouseWheelMsg{X: x, Y: g.diffY, Button: tea.MouseWheelDown}) {
			t.Errorf("%s: wheel leaked to changes panel", name)
		}
	}
	if m.changes.sel != 0 || m.changes.vp.YOffset() != 0 {
		t.Fatalf("modal mouse events mutated changes panel: sel=%d y=%d", m.changes.sel, m.changes.vp.YOffset())
	}
}

func TestChangesFullscreenBlocksJumpClick(t *testing.T) {
	m := changesModel(90, 24)
	m.transcript.messages = []Message{{Role: RoleAgent, Text: strings.Repeat("line\n\n", 50)}}
	m.refreshTranscript()
	m.transcript.viewport.GotoTop()
	if !m.jumpVisible() {
		t.Fatal("setup: expected jump button visible")
	}
	m.toggleChanges()
	row, x0, _ := m.jumpBounds()
	m.Update(tea.MouseClickMsg{X: x0 + 1, Y: row, Button: tea.MouseLeft})
	if m.transcript.viewport.AtBottom() {
		t.Fatal("hidden jump button intercepted click in fullscreen changes mode")
	}
}

func TestDragSelectClosesFullscreenPanel(t *testing.T) {
	m := dragModel(t, dragDiff)
	m.term.width = 90 // fullscreen
	m.syncChanges()
	drag(m, 0, 0, 0, 4)
	if m.changes.open {
		t.Fatal("fullscreen panel stayed open after drag-select")
	}
	if !m.composer.textarea.Focused() {
		t.Fatal("composer not focused after fullscreen drag-select")
	}
	if got := m.composer.textarea.Value(); got != "@a/one.go#L1 `line0`\n" {
		t.Fatalf("composer = %q", got)
	}
}

func TestDiffLoadErrorSurvivesResize(t *testing.T) {
	m := dragModel(t, dragDiff)
	m.changes.diffGen = 2
	m.handleChangesDiff(changesDiffMsg{gen: 2, path: "a/one.go", err: errors.New("git exploded")})
	m.Update(tea.WindowSizeMsg{Width: 180, Height: 40})
	if out := ansi.Strip(m.renderChanges(m.changesWidth(), 40, true)); !strings.Contains(out, "git exploded") {
		t.Errorf("error lost after resize:\n%s", out)
	}
}

func TestChangesResizeSyncsFocusAndListScroll(t *testing.T) {
	m := changesModel(140, 40)
	m.toggleChanges()
	m.setChangesFocus(false) // open + unfocused, composer has focus
	for i := 0; i < 10; i++ {
		m.changes.files = append(m.changes.files, gitdiff.File{Path: fmt.Sprintf("f%d.go", i)})
	}
	m.changes.sel = 7
	m.keepSelectionVisible()

	// Shrink into fullscreen and shorter height.
	m.Update(tea.WindowSizeMsg{Width: 90, Height: 16})
	if m.composer.textarea.Focused() {
		t.Error("composer stayed focused after shrinking into fullscreen changes mode")
	}
	g := changesGeometry(16, len(m.changes.files))
	if m.changes.sel < m.changes.listTop || m.changes.sel >= m.changes.listTop+g.listH {
		t.Errorf("sel=%d outside visible list [%d,%d)", m.changes.sel, m.changes.listTop, m.changes.listTop+g.listH)
	}

	// Widen back out of fullscreen: panel was unfocused, so composer should regain focus.
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	if !m.composer.textarea.Focused() {
		t.Error("composer did not regain focus after widening out of fullscreen")
	}
}

func TestDragSelectHighlightSkipsGutter(t *testing.T) {
	m := dragModel(t, dragDiff)
	x0, y0 := at(m, 0, 0)
	x1, y1 := at(m, 2, 3)
	m.handleChangesClick(tea.MouseClickMsg{X: x0, Y: y0, Button: tea.MouseLeft})
	m.handleChangesMotion(tea.MouseMotionMsg{X: x1, Y: y1, Button: tea.MouseLeft})
	view := m.changes.vp.View()
	start, end := m.changes.drag.normalized()
	hl := highlightDiffSelection(view, m.changes.vp.YOffset(), m.changes.gutterW, start, end)
	row1 := strings.Split(hl, "\n")[1]
	before, _, found := strings.Cut(row1, "\x1b[7m")
	if !found {
		t.Fatalf("code on continuation line was not highlighted: %q", row1)
	}
	if w := ansi.StringWidth(before); w < m.changes.gutterW {
		t.Errorf("highlight started at col %d, inside gutter (gutterW=%d): %q", w, m.changes.gutterW, row1)
	}
}

func TestChangesWheelOverFileListScrollsFiles(t *testing.T) {
	m := changesModel(160, 30)
	m.toggleChanges()
	for i := 0; i < 15; i++ {
		m.changes.files = append(m.changes.files, gitdiff.File{Path: fmt.Sprintf("f%02d.go", i)})
	}
	m.changes.rows = make([]string, 80)
	m.syncChanges()

	x := m.mainW() + 4
	g := changesGeometry(30, len(m.changes.files))
	m.handleChangesWheel(tea.MouseWheelMsg{X: x, Y: g.listY, Button: tea.MouseWheelDown})
	if m.changes.listTop != 1 {
		t.Fatalf("listTop = %d, want 1", m.changes.listTop)
	}
	if m.changes.vp.YOffset() != 0 {
		t.Fatalf("diff scrolled to %d when wheeling over file list", m.changes.vp.YOffset())
	}
}

func TestChangesKeyboardResizeBounds(t *testing.T) {
	m := dragModel(t, "@@ -1 +1 @@\n "+strings.Repeat("x", 100)+"\n")
	if got := m.changesWidth(); got != 64 { // 40% of 160
		t.Fatalf("initial width = %d, want 64", got)
	}

	// Widen with left, h, +, = up to 50% (80 cols), then stay clamped.
	m.handleChangesRoute(keyPress("left"))
	if got := m.changesWidth(); got != 72 { // 45%
		t.Fatalf("after left: width = %d, want 72", got)
	}
	if m.transcript.contentW != 160-72 {
		t.Errorf("transcript contentW = %d, want %d", m.transcript.contentW, 160-72)
	}
	if m.changes.rowsW != 70 {
		t.Errorf("diff rowsW = %d, want 70", m.changes.rowsW)
	}
	m.handleChangesRoute(keyPress("h"))
	if got := m.changesWidth(); got != 80 { // 50%
		t.Fatalf("after h: width = %d, want 80", got)
	}
	m.handleChangesRoute(keyPress("+"))
	m.handleChangesRoute(keyPress("="))
	if got := m.changesWidth(); got != 80 { // clamped at 50%
		t.Fatalf("past 50%%: width = %d, want 80", got)
	}

	// Narrow with right, l, - down to 25% (40 cols), then stay clamped.
	for _, k := range []string{"right", "l", "-", "right", "l"} {
		m.handleChangesRoute(keyPress(k))
	}
	if got := m.changesWidth(); got != 40 { // 25%
		t.Fatalf("at min: width = %d, want 40", got)
	}
	m.handleChangesRoute(keyPress("-"))
	m.handleChangesRoute(keyPress("right"))
	if got := m.changesWidth(); got != 40 { // clamped at 25%
		t.Fatalf("past 25%%: width = %d, want 40", got)
	}
	if m.transcript.contentW != 160-40 {
		t.Errorf("transcript contentW = %d, want %d", m.transcript.contentW, 120)
	}

	// The chosen share persists across terminal resize and close/reopen.
	m.Update(tea.WindowSizeMsg{Width: 200, Height: 40})
	if got := m.changesWidth(); got != 50 { // 25% of 200
		t.Fatalf("after window resize to 200: width = %d, want 50", got)
	}
	m.closeChanges()
	m.openChanges()
	if got := m.changesWidth(); got != 50 {
		t.Fatalf("after reopen: width = %d, want 50", got)
	}
}

func TestChangesKeyboardResizeNoopInFullscreen(t *testing.T) {
	m := changesModel(160, 40)
	m.layout()
	openChanges(m)
	m.handleChangesRoute(keyPress("left")) // 45%

	m.Update(tea.WindowSizeMsg{Width: 90, Height: 40}) // fullscreen
	m.handleChangesRoute(keyPress("right"))
	m.handleChangesRoute(keyPress("right"))
	m.Update(tea.WindowSizeMsg{Width: 200, Height: 40}) // back to split
	if got := m.changesWidth(); got != 90 {             // still 45% of 200
		t.Fatalf("width after fullscreen keys = %d, want 90 (45%%)", got)
	}
}

func TestChangesMouseDragResize(t *testing.T) {
	m := dragModel(t, dragDiff)
	m.setChangesFocus(false) // unfocused: dragging divider must not steal composer focus
	edge := m.mainW()        // 96 on 160-col terminal

	// Grab the divider on the exact border cell and drag left past 50%.
	if _, ok := m.handleChangesClick(tea.MouseClickMsg{X: edge, Y: 10, Button: tea.MouseLeft}); !ok {
		t.Fatal("divider click not claimed")
	}
	if !m.changes.resizing {
		t.Fatal("expected resizing state")
	}
	if m.changes.focused {
		t.Error("divider drag stole focus from composer")
	}

	// Active resize renders the heavy border without changing row widths.
	panel := ansi.Strip(m.renderChanges(m.changesWidth(), 40, true))
	if !strings.Contains(panel, "┃") {
		t.Error("heavy resize border not shown while dragging")
	}
	out := ansi.Strip(m.View().Content)
	for i, line := range strings.Split(out, "\n") {
		if w := ansi.StringWidth(line); w != 160 {
			t.Fatalf("row %d width = %d while resizing, want 160", i, w)
		}
	}

	// Drag left to X=60 (100 cols -> clamped to 50% = 80 cols).
	if !m.handleChangesMotion(tea.MouseMotionMsg{X: 60, Y: 10, Button: tea.MouseLeft}) {
		t.Fatal("resize motion not claimed")
	}
	if got := m.changesWidth(); got != 80 {
		t.Fatalf("width dragged past 50%% = %d, want 80", got)
	}

	// Drag right to X=140 (20 cols -> clamped to 25% = 40 cols).
	m.handleChangesMotion(tea.MouseMotionMsg{X: 140, Y: 10, Button: tea.MouseLeft})
	if got := m.changesWidth(); got != 40 {
		t.Fatalf("width dragged below 25%% = %d, want 40", got)
	}

	// Drag to an intermediate column X=105 (55 cols, ~34.4%).
	m.handleChangesMotion(tea.MouseMotionMsg{X: 105, Y: 10, Button: tea.MouseLeft})
	if got := m.changesWidth(); got != 55 {
		t.Fatalf("intermediate width = %d, want 55", got)
	}

	// Release ends resize and clears the heavy border.
	if _, ok := m.handleChangesRelease(tea.MouseReleaseMsg{X: 105, Y: 10, Button: tea.MouseLeft}); !ok {
		t.Fatal("resize release not claimed")
	}
	if m.changes.resizing {
		t.Fatal("resizing did not clear on release")
	}
	if strings.Contains(ansi.Strip(m.renderChanges(m.changesWidth(), 40, true)), "┃") {
		t.Error("heavy resize border lingered after release")
	}
}

func TestChangesMouseDragResizeAdjacentGrabNoJump(t *testing.T) {
	for _, offset := range []int{-1, 1} {
		m := changesModel(160, 40)
		m.layout()
		openChanges(m)
		startW := m.changesWidth()
		x := m.mainW() + offset

		if _, ok := m.handleChangesClick(tea.MouseClickMsg{X: x, Y: 5, Button: tea.MouseLeft}); !ok {
			t.Fatalf("offset %d: divider click not claimed", offset)
		}
		// Plain click and release without moving must not jump by 1 column.
		m.handleChangesRelease(tea.MouseReleaseMsg{X: x, Y: 5, Button: tea.MouseLeft})
		if got := m.changesWidth(); got != startW {
			t.Errorf("offset %d: click without drag jumped width from %d to %d", offset, startW, got)
		}

		// Dragging 4 columns left widens by exactly 4 columns.
		m.handleChangesClick(tea.MouseClickMsg{X: x, Y: 5, Button: tea.MouseLeft})
		m.handleChangesMotion(tea.MouseMotionMsg{X: x - 4, Y: 5, Button: tea.MouseLeft})
		m.handleChangesRelease(tea.MouseReleaseMsg{X: x - 4, Y: 5, Button: tea.MouseLeft})
		if got := m.changesWidth(); got != startW+4 {
			t.Errorf("offset %d: drag -4 gave width %d, want %d", offset, got, startW+4)
		}
	}
}

func TestChangesMouseDragResizeBlurAndFullscreenCancel(t *testing.T) {
	m := changesModel(160, 40)
	m.layout()
	openChanges(m)

	m.handleChangesClick(tea.MouseClickMsg{X: m.mainW(), Y: 5, Button: tea.MouseLeft})
	if !m.changes.resizing {
		t.Fatal("expected resizing")
	}
	m.Update(tea.BlurMsg{})
	if m.changes.resizing {
		t.Error("blur did not cancel resize")
	}

	m.handleChangesClick(tea.MouseClickMsg{X: m.mainW(), Y: 5, Button: tea.MouseLeft})
	m.Update(tea.WindowSizeMsg{Width: 90, Height: 40})
	if m.changes.resizing {
		t.Error("shrinking to fullscreen did not cancel resize")
	}
}
