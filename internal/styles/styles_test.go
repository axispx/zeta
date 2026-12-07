package styles

import (
	"image/color"
	"testing"
)

func TestPanelFromTerminalLightensDarkBg(t *testing.T) {
	bg := color.RGBA{R: 0x1a, G: 0x1b, B: 0x26, A: 0xff}
	panel := PanelFromTerminal(bg, true, promptPanelLift)
	pr, pg, pb, _ := panel.RGBA()
	br, bgc, bb, _ := bg.RGBA()
	if pr>>8 <= br>>8 || pg>>8 <= bgc>>8 || pb>>8 <= bb>>8 {
		t.Fatalf("expected lighter panel got bg=%v panel=%v", bg, panel)
	}
}

func TestPanelFromTerminalDarkensLightBg(t *testing.T) {
	bg := color.RGBA{R: 0xf5, G: 0xf5, B: 0xf5, A: 0xff}
	panel := PanelFromTerminal(bg, false, promptPanelLift)
	pr, pg, pb, _ := panel.RGBA()
	br, bgc, bb, _ := bg.RGBA()
	if pr>>8 >= br>>8 || pg>>8 >= bgc>>8 || pb>>8 >= bb>>8 {
		t.Fatalf("expected darker panel got bg=%v panel=%v", bg, panel)
	}
}

func TestChromeZeroValueSafe(_ *testing.T) {
	var c Chrome
	_ = c.InputBox()
	_ = c.UserMsg()
	_ = PlainOverlayInk()
}

func TestNewChromeDiffPalette(t *testing.T) {
	if c := NewChrome(nil, true); c.DiffAddBg != nil || c.DiffDelBg != nil ||
		c.DiffAddGutterBg != nil || c.DiffDelGutterBg != nil ||
		c.DiffAddEmphBg != nil || c.DiffDelEmphBg != nil {
		t.Fatalf("nil termBg should keep all diff backgrounds nil: %+v", c)
	}

	darkBg := color.RGBA{R: 0x18, G: 0x18, B: 0x18, A: 0xff}
	lightBg := color.RGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}

	dark := NewChrome(darkBg, true)
	light := NewChrome(lightBg, false)

	for name, c := range map[string]Chrome{"dark": dark, "light": light} {
		cols := []color.Color{
			c.DiffAddBg, c.DiffDelBg,
			c.DiffAddGutterBg, c.DiffDelGutterBg,
			c.DiffAddEmphBg, c.DiffDelEmphBg,
		}
		for i, col := range cols {
			if col == nil {
				t.Fatalf("%s: color %d is nil", name, i)
			}
		}
		if sameRGBA(c.DiffAddBg, c.DiffAddGutterBg) || sameRGBA(c.DiffAddGutterBg, c.DiffAddEmphBg) || sameRGBA(c.DiffAddBg, c.DiffAddEmphBg) {
			t.Errorf("%s: add diff tiers should be distinct: row=%v gutter=%v emph=%v", name, c.DiffAddBg, c.DiffAddGutterBg, c.DiffAddEmphBg)
		}
		if sameRGBA(c.DiffDelBg, c.DiffDelGutterBg) || sameRGBA(c.DiffDelGutterBg, c.DiffDelEmphBg) || sameRGBA(c.DiffDelBg, c.DiffDelEmphBg) {
			t.Errorf("%s: del diff tiers should be distinct: row=%v gutter=%v emph=%v", name, c.DiffDelBg, c.DiffDelGutterBg, c.DiffDelEmphBg)
		}
		if sameRGBA(c.DiffAddBg, c.DiffDelBg) {
			t.Errorf("%s: add and del row backgrounds must differ", name)
		}
	}

	// Dark and light terminal backgrounds must produce distinct diff tints.
	if sameRGBA(dark.DiffAddBg, light.DiffAddBg) || sameRGBA(dark.DiffDelBg, light.DiffDelBg) {
		t.Errorf("dark and light diff backgrounds should differ")
	}
}

func sameRGBA(a, b color.Color) bool {
	if a == nil || b == nil {
		return a == b
	}
	r1, g1, b1, a1 := a.RGBA()
	r2, g2, b2, a2 := b.RGBA()
	return r1 == r2 && g1 == g2 && b1 == b2 && a1 == a2
}
