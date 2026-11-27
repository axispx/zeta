package image

import (
	"bytes"
	stdimage "image"
	"image/color"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"
)

func encodePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := stdimage.NewNRGBA(stdimage.Rect(0, 0, w, h))
	img.Set(0, 0, color.NRGBA{R: 255, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestFitSize(t *testing.T) {
	tests := []struct{ w, h, wantW, wantH int }{
		{800, 600, 800, 600},     // fits: untouched
		{2048, 1024, 2048, 1024}, // at the edge, 64x32 patches
		{4096, 1024, 2048, 512},  // long edge
		{1024, 4096, 512, 2048},
		{2048, 2048, 1600, 1600}, // within 2048 per side but over the budget: 50x50 patches
	}
	for _, tt := range tests {
		w, h := fitSize(tt.w, tt.h)
		if w != tt.wantW || h != tt.wantH {
			t.Errorf("fitSize(%d,%d) = %dx%d want %dx%d", tt.w, tt.h, w, h, tt.wantW, tt.wantH)
		}
		if !fits(w, h) {
			t.Errorf("fitSize(%d,%d) = %dx%d is over budget", tt.w, tt.h, w, h)
		}
	}
}

func TestFitBytesKeepsSmallImage(t *testing.T) {
	data := encodePNG(t, 64, 32)
	f, err := FitBytes(data, "a.png")
	if err != nil {
		t.Fatal(err)
	}
	if f.Resized() || f.W != 64 || f.H != 32 || !strings.HasPrefix(f.Ref.URL, "data:"+MIMEPNG+";base64,") {
		t.Fatalf("%+v", f)
	}
	if want := dataURL(MIMEPNG, data); f.Ref.URL != want {
		t.Fatal("small image bytes must pass through unchanged")
	}
}

func TestFitBytesScalesDown(t *testing.T) {
	f, err := FitBytes(encodePNG(t, 4096, 1024), "wide.png")
	if err != nil {
		t.Fatal(err)
	}
	if !f.Resized() || f.SrcW != 4096 || f.SrcH != 1024 || f.W != 2048 || f.H != 512 {
		t.Fatalf("%+v", f)
	}
	if w, h := Dimensions(f.Ref.URL); w != 2048 || h != 512 {
		t.Fatalf("encoded size = %dx%d", w, h)
	}
	if f.Ref.Name != "wide.png" {
		t.Fatalf("name = %q", f.Ref.Name)
	}
}

func TestFitBytesJPEGStaysJPEG(t *testing.T) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, stdimage.NewRGBA(stdimage.Rect(0, 0, 3000, 100)), nil); err != nil {
		t.Fatal(err)
	}
	f, err := FitBytes(buf.Bytes(), "p.jpg")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(f.Ref.URL, "data:"+MIMEJPEG+";base64,") || f.W != 2048 {
		t.Fatalf("%+v", f)
	}
}

func TestFitBytesRejectsGarbage(t *testing.T) {
	if _, err := FitBytes([]byte("not an image"), "x.png"); err == nil {
		t.Fatal("expected decode error")
	}
	// A header declaring a canvas far past what can be decoded.
	if _, err := FitBytes(pngHeader(60000, 60000), "huge.png"); err == nil {
		t.Fatal("expected too-large error")
	}
}
