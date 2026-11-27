package image

import (
	"bytes"
	"encoding/binary"
	stdimage "image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"
)

// jpegWithOrientation encodes a w x h JPEG and inserts an EXIF APP1 segment
// carrying orientation o (little-endian TIFF, one IFD entry).
func jpegWithOrientation(t *testing.T, w, h, o int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, stdimage.NewRGBA(stdimage.Rect(0, 0, w, h)), nil); err != nil {
		t.Fatal(err)
	}
	tiff := []byte("II*\x00\x08\x00\x00\x00\x01\x00")
	tiff = binary.LittleEndian.AppendUint16(tiff, 0x0112)
	tiff = binary.LittleEndian.AppendUint16(tiff, 3)
	tiff = binary.LittleEndian.AppendUint32(tiff, 1)
	tiff = binary.LittleEndian.AppendUint16(tiff, uint16(o))
	tiff = append(tiff, 0, 0, 0, 0, 0, 0)
	payload := append([]byte("Exif\x00\x00"), tiff...)
	seg := []byte{0xFF, 0xE1}
	seg = binary.BigEndian.AppendUint16(seg, uint16(2+len(payload)))
	seg = append(seg, payload...)
	return splice(buf.Bytes(), 2, seg)
}

func TestJPEGOrientation(t *testing.T) {
	if got := jpegOrientation(jpegWithOrientation(t, 8, 4, 6)); got != 6 {
		t.Fatalf("orientation = %d", got)
	}
	var plain bytes.Buffer
	_ = jpeg.Encode(&plain, stdimage.NewRGBA(stdimage.Rect(0, 0, 8, 4)), nil)
	if got := jpegOrientation(plain.Bytes()); got != 1 {
		t.Fatalf("no EXIF should read as 1, got %d", got)
	}
	if got := jpegOrientation([]byte("junk")); got != 1 {
		t.Fatalf("junk should read as 1, got %d", got)
	}
}

func TestOrient(t *testing.T) {
	// 3x2 image with a marked top-left pixel.
	src := stdimage.NewNRGBA(stdimage.Rect(0, 0, 3, 2))
	mark := color.NRGBA{R: 255, A: 255}
	src.Set(0, 0, mark)
	tests := []struct {
		o, w, h, x, y int // size after, and where the top-left pixel lands
	}{
		{2, 3, 2, 2, 0}, // mirror
		{3, 3, 2, 2, 1}, // 180
		{4, 3, 2, 0, 1}, // flip vertical
		{5, 2, 3, 0, 0}, // transpose
		{6, 2, 3, 1, 0}, // 90 clockwise
		{7, 2, 3, 1, 2}, // transverse
		{8, 2, 3, 0, 2}, // 90 counterclockwise
	}
	for _, tt := range tests {
		got := orient(src, tt.o)
		b := got.Bounds()
		if b.Dx() != tt.w || b.Dy() != tt.h {
			t.Errorf("o=%d size %dx%d want %dx%d", tt.o, b.Dx(), b.Dy(), tt.w, tt.h)
			continue
		}
		if c := color.NRGBAModel.Convert(got.At(tt.x, tt.y)); c != mark {
			t.Errorf("o=%d marked pixel not at (%d,%d)", tt.o, tt.x, tt.y)
		}
	}
}

func TestFitBytesAppliesOrientation(t *testing.T) {
	// Stored 3000x100, displayed 100x3000 after the quarter turn.
	f, err := FitBytes(jpegWithOrientation(t, 3000, 100, 6), "photo.jpg")
	if err != nil {
		t.Fatal(err)
	}
	if f.SrcW != 100 || f.SrcH != 3000 || f.W != 68 || f.H != 2048 {
		t.Fatalf("size = %dx%d from %dx%d", f.W, f.H, f.SrcW, f.SrcH)
	}
	if w, h := Dimensions(f.Ref.URL); w != 68 || h != 2048 {
		t.Fatalf("encoded %dx%d", w, h)
	}
	if jpegOrientation(decodeRef(t, f.Ref)) != 1 {
		t.Fatal("re-encoded JPEG must not keep the tag the pixels already applied")
	}
}

// rgbProfile is a stand-in ICC profile: the color space signature at bytes
// 16..20 is all the code reads.
func rgbProfile(n int) []byte {
	p := make([]byte, n)
	copy(p[16:], "RGB ")
	for i := 20; i < n; i++ {
		p[i] = byte(i)
	}
	return p
}

func TestICCRoundTripPNG(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, stdimage.NewNRGBA(stdimage.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	profile := rgbProfile(3000)
	data := withICC(buf.Bytes(), "png", profile)
	if _, err := png.Decode(bytes.NewReader(data)); err != nil {
		t.Fatalf("png with profile must still decode: %v", err)
	}
	if got := iccProfile(data, "png"); !bytes.Equal(got, profile) {
		t.Fatalf("profile lost: %d bytes", len(got))
	}
}

func TestICCRoundTripJPEGMultiChunk(t *testing.T) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, stdimage.NewRGBA(stdimage.Rect(0, 0, 4, 4)), nil); err != nil {
		t.Fatal(err)
	}
	profile := rgbProfile(150000) // three APP2 segments
	data := withICC(buf.Bytes(), "jpeg", profile)
	if _, err := jpeg.Decode(bytes.NewReader(data)); err != nil {
		t.Fatalf("jpeg with profile must still decode: %v", err)
	}
	if got := iccProfile(data, "jpeg"); !bytes.Equal(got, profile) {
		t.Fatalf("profile lost: %d bytes", len(got))
	}
}

func TestICCSkipsNonRGB(t *testing.T) {
	var buf bytes.Buffer
	_ = png.Encode(&buf, stdimage.NewNRGBA(stdimage.Rect(0, 0, 2, 2)))
	p := rgbProfile(200)
	copy(p[16:], "CMYK")
	if got := iccProfile(withICC(buf.Bytes(), "png", p), "png"); got != nil {
		t.Fatal("a CMYK profile must not be copied onto RGB pixels")
	}
}

func TestFitBytesKeepsProfileWhenScaling(t *testing.T) {
	var buf bytes.Buffer
	_ = png.Encode(&buf, stdimage.NewNRGBA(stdimage.Rect(0, 0, 3000, 100)))
	profile := rgbProfile(1000)
	f, err := FitBytes(withICC(buf.Bytes(), "png", profile), "p3.png")
	if err != nil {
		t.Fatal(err)
	}
	if !f.Resized() {
		t.Fatal("expected resize")
	}
	if got := iccProfile(decodeRef(t, f.Ref), "png"); !bytes.Equal(got, profile) {
		t.Fatal("profile dropped by resize")
	}
}

func TestFitBytesCaches(t *testing.T) {
	data := encodePNG(t, 3000, 100)
	a, err := FitBytes(data, "one.png")
	if err != nil {
		t.Fatal(err)
	}
	b, err := FitBytes(data, "two.png")
	if err != nil {
		t.Fatal(err)
	}
	if a.Ref.URL != b.Ref.URL || b.Ref.Name != "two.png" {
		t.Fatalf("cache hit must reuse the bytes and take the new name: %q", b.Ref.Name)
	}
}

func TestFitCacheEvicts(t *testing.T) {
	c := newFitCache()
	for i := 0; i < cacheEntries+5; i++ {
		c.put([32]byte{byte(i)}, Fitted{Ref: Ref{URL: "data:x"}})
	}
	if c.order.Len() != cacheEntries {
		t.Fatalf("entries = %d", c.order.Len())
	}
	if _, ok := c.get([32]byte{0}); ok {
		t.Fatal("oldest entry should be evicted")
	}
	if _, ok := c.get([32]byte{byte(cacheEntries + 4)}); !ok {
		t.Fatal("newest entry should remain")
	}
}

// decodeRef returns the bytes behind a data: Ref.
func decodeRef(t *testing.T, r Ref) []byte {
	t.Helper()
	raw, truncated := decodePrefix(r.URL, MaxImageBytes+1)
	if truncated || len(raw) == 0 {
		t.Fatal("could not decode ref")
	}
	return raw
}
