package tui

import (
	"fmt"
	"image/color"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/axispx/zeta/internal/styles"
)

func bgSGR(c color.Color) string {
	r, g, b, _ := c.RGBA()
	return fmt.Sprintf("48;2;%d;%d;%d", r>>8, g>>8, b>>8)
}

func TestIntralineSpans(t *testing.T) {
	t.Run("single word change", func(t *testing.T) {
		oldLine := "return foo(bar, 1)"
		newLine := "return foo(baz, 2)"
		ds, as := intralineSpans(oldLine, newLine)
		gotDel := extractSpanTexts(oldLine, ds)
		gotAdd := extractSpanTexts(newLine, as)
		if strings.Join(gotDel, "|") != "bar|1" {
			t.Fatalf("del spans = %q, want [bar 1]", gotDel)
		}
		if strings.Join(gotAdd, "|") != "baz|2" {
			t.Fatalf("add spans = %q, want [baz 2]", gotAdd)
		}
	})

	t.Run("indentation-only match suppressed", func(t *testing.T) {
		ds, as := intralineSpans("    alpha := 1", "    return nil")
		if len(ds) != 0 || len(as) != 0 {
			t.Fatalf("expected no spans for unrelated lines, got del=%v add=%v", ds, as)
		}
	})

	t.Run("heavily rewritten lines suppressed", func(t *testing.T) {
		ds, as := intralineSpans("completely_different_old_identifier()", "another_unrelated_replacement_call()")
		if len(ds) != 0 || len(as) != 0 {
			t.Fatalf("expected no spans when >75%% changed, got del=%v add=%v", ds, as)
		}
	})

	t.Run("utf8 preserved on byte boundaries", func(t *testing.T) {
		oldLine := `msg := "hello 世界"`
		newLine := `msg := "hello 日本"`
		ds, as := intralineSpans(oldLine, newLine)
		if got := strings.Join(extractSpanTexts(oldLine, ds), "|"); got != "世界" {
			t.Fatalf("del = %q, want 世界", got)
		}
		if got := strings.Join(extractSpanTexts(newLine, as), "|"); got != "日本" {
			t.Fatalf("add = %q, want 日本", got)
		}
	})

	t.Run("huge line falls back without panic", func(t *testing.T) {
		oldLine := "prefix " + strings.Repeat("a ", 100) + "suffix"
		newLine := "prefix " + strings.Repeat("b ", 100) + "suffix"
		ds, as := intralineSpans(oldLine, newLine)
		if len(ds) != 0 || len(as) != 0 {
			// >75% changed after prefix/suffix trim, so noise suppression clears it;
			// the point is clean O(N) termination with valid spans if kept.
			for _, s := range ds {
				if s.start < 0 || s.end > len(oldLine) || s.start >= s.end {
					t.Fatalf("invalid del span %+v", s)
				}
			}
			for _, s := range as {
				if s.start < 0 || s.end > len(newLine) || s.start >= s.end {
					t.Fatalf("invalid add span %+v", s)
				}
			}
		}
	})
}

func extractSpanTexts(s string, spans []byteSpan) []string {
	out := make([]string, 0, len(spans))
	for _, sp := range spans {
		out = append(out, s[sp.start:sp.end])
	}
	return out
}

func TestFormatUnifiedDiffTintedBackgrounds(t *testing.T) {
	chrome := styles.NewChrome(color.RGBA{R: 0x18, G: 0x18, B: 0x18, A: 0xff}, true)
	diff := strings.Join([]string{
		"--- a/main.go",
		"+++ b/main.go",
		"@@ -1,4 +1,5 @@",
		" func greet() {",
		"-    return fmt.Sprintf(\"hello %s\", oldName)",
		"+    return fmt.Sprintf(\"hello %s\", newName)",
		"+",
		" }",
	}, "\n")

	adds, dels, body := formatUnifiedDiff(diff, "main.go", 60, chrome)
	if adds != 2 || dels != 1 {
		t.Fatalf("counts adds=%d dels=%d, want 2, 1", adds, dels)
	}
	rows := strings.Split(body, "\n")
	if len(rows) != 5 {
		t.Fatalf("rows = %d, want 5:\n%s", len(rows), stripANSI(body))
	}

	// Removed row carries DelGutterBg, DelBg and DelEmphBg (for "oldName"), padded to full width.
	delRow := rows[1]
	if w := ansi.StringWidth(delRow); w != 60 {
		t.Errorf("del row width = %d, want 60", w)
	}
	for _, want := range []string{bgSGR(chrome.DiffDelGutterBg), bgSGR(chrome.DiffDelBg), bgSGR(chrome.DiffDelEmphBg)} {
		if !strings.Contains(delRow, want) {
			t.Errorf("del row missing %s: %q", want, delRow)
		}
	}

	// Added row carries AddGutterBg, AddBg and AddEmphBg (for "newName"), padded to full width.
	addRow := rows[2]
	if w := ansi.StringWidth(addRow); w != 60 {
		t.Errorf("add row width = %d, want 60", w)
	}
	for _, want := range []string{bgSGR(chrome.DiffAddGutterBg), bgSGR(chrome.DiffAddBg), bgSGR(chrome.DiffAddEmphBg)} {
		if !strings.Contains(addRow, want) {
			t.Errorf("add row missing %s: %q", want, addRow)
		}
	}

	// Empty added line still paints a full-width tinted row.
	emptyAdd := rows[3]
	if w := ansi.StringWidth(emptyAdd); w != 60 {
		t.Errorf("empty add row width = %d, want 60", w)
	}
	if !strings.Contains(emptyAdd, bgSGR(chrome.DiffAddBg)) {
		t.Errorf("empty add row missing DiffAddBg: %q", emptyAdd)
	}

	// Context rows have no diff background tint.
	if strings.Contains(rows[0], bgSGR(chrome.DiffAddBg)) || strings.Contains(rows[0], bgSGR(chrome.DiffDelBg)) {
		t.Errorf("context row should not carry diff bg: %q", rows[0])
	}
}

func TestFormatUnifiedDiffWrapsAndSanitizes(t *testing.T) {
	chrome := styles.NewChrome(color.RGBA{R: 0x18, G: 0x18, B: 0x18, A: 0xff}, true)
	diff := "@@ -1 +1 @@\n-old " + strings.Repeat("x", 40) + "\x1b[31m\n+new " + strings.Repeat("x", 40) + "\n"
	_, _, body := formatUnifiedDiff(diff, "notes.txt", 24, chrome)
	rows := strings.Split(body, "\n")
	if len(rows) < 4 {
		t.Fatalf("expected wrapped rows, got %d:\n%s", len(rows), stripANSI(body))
	}
	for i, r := range rows {
		if w := ansi.StringWidth(r); w != 24 {
			t.Errorf("row %d width = %d, want 24: %q", i, w, stripANSI(r))
		}
		if strings.Contains(strings.ReplaceAll(r, "\x1b[", ""), "\x1b") {
			t.Errorf("row %d leaked raw ESC: %q", i, r)
		}
	}
	// Continuation row of the deleted line keeps the red background and two-space gutter.
	if !strings.HasPrefix(stripANSI(rows[1]), "  ") {
		t.Errorf("continuation row missing indent: %q", stripANSI(rows[1]))
	}
	if !strings.Contains(rows[1], bgSGR(chrome.DiffDelBg)) {
		t.Errorf("continuation row missing DiffDelBg: %q", rows[1])
	}
}

func TestFormatUnifiedDiffUntintedFallback(t *testing.T) {
	_, _, body := formatUnifiedDiff("@@ -1 +1 @@\n-old\n+new\n", "main.go", 40, styles.Chrome{})
	if strings.Contains(body, "48;2;") {
		t.Fatalf("untinted chrome should not emit truecolor bg: %q", body)
	}
	plain := stripANSI(body)
	if !strings.Contains(plain, "- old") || !strings.Contains(plain, "+ new") {
		t.Fatalf("plain diff text lost: %q", plain)
	}
}

func TestFormatUnifiedDiffMultiHunkSeparator(t *testing.T) {
	diff := "--- a.go\n+++ a.go\n@@ -1 +1 @@\n-a\n+b\n@@ -20 +20 @@\n-c\n+d\n"
	adds, dels, body := formatUnifiedDiff(diff, "a.go", 40, styles.Chrome{})
	if adds != 2 || dels != 2 {
		t.Fatalf("counts adds=%d dels=%d, want 2, 2", adds, dels)
	}
	lines := strings.Split(stripANSI(body), "\n")
	if len(lines) != 5 || lines[2] != "⋯" {
		t.Fatalf("expected ⋯ separator between hunks, got %q", lines)
	}
}
