package image

import (
	"bytes"
	"fmt"
	stdimage "image"
	_ "image/gif" // register decoders for stdimage.Decode
	"image/jpeg"
	"image/png"
	"math"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// Prompt budget, matching what vision providers bill: past MaxSide on the long
// edge, or MaxPatches patches of PatchSide px, extra pixels are scaled away
// server-side and only cost upload bytes and context for nothing.
const (
	MaxSide    = 2048
	PatchSide  = 32
	MaxPatches = 2500

	// maxDecodePixels refuses an image whose decoded bitmap would not fit in
	// memory, so a tiny file declaring a huge canvas cannot exhaust it.
	maxDecodePixels = 128 << 20
	jpegQuality     = 85
)

// Fitted is an image prepared for the model and the sizes involved.
type Fitted struct {
	Ref        Ref
	SrcW, SrcH int // pixels as read
	W, H       int // pixels as sent
}

// Resized reports whether the pixel size changed.
func (f Fitted) Resized() bool { return f.SrcW != f.W || f.SrcH != f.H }

// FitBytes decodes an image file's bytes and returns it as a Ref no larger than
// the prompt budget. An image already within it keeps its original bytes (PNG,
// JPEG, WebP); a larger one is scaled down keeping its aspect ratio and
// re-encoded as JPEG (from JPEG) or PNG. GIFs are always sent as PNG, since
// providers take still images only. A JPEG's EXIF orientation is applied to
// the pixels and an RGB ICC profile is carried over. An image that does not
// decode is an error: sent as-is, the provider would reject it on every later
// request. Results are cached by content.
func FitBytes(data []byte, name string) (Fitted, error) {
	key := digest(data)
	if f, ok := prepared.get(key); ok {
		f.Ref.Name = name
		return f, nil
	}
	f, err := fitBytes(data, name)
	if err == nil {
		prepared.put(key, f)
	}
	return f, err
}

func fitBytes(data []byte, name string) (Fitted, error) {
	cfg, format, err := stdimage.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return Fitted{}, fmt.Errorf("image %s: %w", name, err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width*cfg.Height > maxDecodePixels {
		return Fitted{}, fmt.Errorf("image %s: %dx%d is too large to process", name, cfg.Width, cfg.Height)
	}
	o := 1
	if format == "jpeg" {
		o = jpegOrientation(data)
	}
	// Sizes are as displayed: a quarter turn swaps the sides.
	sw, sh := cfg.Width, cfg.Height
	if o >= 5 {
		sw, sh = sh, sw
	}
	w, h := fitSize(sw, sh)
	f := Fitted{SrcW: sw, SrcH: sh, W: w, H: h}
	if !f.Resized() && format != "gif" {
		// Untouched bytes keep their own orientation tag and profile.
		mime := map[string]string{"png": MIMEPNG, "jpeg": MIMEJPEG, "webp": MIMEWebP}[format]
		f.Ref, err = RefFromBytes(data, mime, name)
		return f, err
	}

	src, _, err := stdimage.Decode(bytes.NewReader(data))
	if err != nil {
		return Fitted{}, fmt.Errorf("image %s: %w", name, err)
	}
	out := orient(src, o)
	if f.Resized() {
		dst := stdimage.NewNRGBA(stdimage.Rect(0, 0, w, h))
		draw.CatmullRom.Scale(dst, dst.Bounds(), out, out.Bounds(), draw.Src, nil)
		out = dst
	}
	var buf bytes.Buffer
	mime := MIMEPNG
	if format == "jpeg" {
		mime = MIMEJPEG
		err = jpeg.Encode(&buf, out, &jpeg.Options{Quality: jpegQuality})
	} else {
		err = png.Encode(&buf, out)
	}
	if err != nil {
		return Fitted{}, fmt.Errorf("image %s: %w", name, err)
	}
	encoded := withICC(buf.Bytes(), format, iccProfile(data, format))
	f.Ref, err = RefFromBytes(encoded, mime, name)
	return f, err
}

// fitSize returns the size to send for a w x h image: unchanged when it fits
// the prompt budget, else scaled down by the long edge, then by area until the
// patch count fits.
func fitSize(w, h int) (int, int) {
	if fits(w, h) {
		return w, h
	}
	s := math.Min(1, float64(MaxSide)/float64(max(w, h)))
	fw, fh := float64(w)*s, float64(h)*s
	w, h = max(int(math.Round(fw)), 1), max(int(math.Round(fh)), 1)
	if fits(w, h) {
		return w, h
	}
	// Shrink by area, then round the patch grid down so the integer size stays
	// inside the budget.
	p := float64(PatchSide)
	scale := math.Sqrt(p * p * MaxPatches / float64(w) / float64(h))
	wide, high := float64(w)*scale/p, float64(h)*scale/p
	scale *= math.Min(math.Floor(wide)/wide, math.Floor(high)/high)
	return max(int(math.Floor(float64(w)*scale)), 1), max(int(math.Floor(float64(h)*scale)), 1)
}

func fits(w, h int) bool {
	patches := ceilDiv(w, PatchSide) * ceilDiv(h, PatchSide)
	return w <= MaxSide && h <= MaxSide && patches <= MaxPatches
}

func ceilDiv(n, d int) int { return (n + d - 1) / d }
