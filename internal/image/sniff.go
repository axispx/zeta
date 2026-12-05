package image

import (
	"os"
	"path/filepath"
	"strings"
)

// Allowed image MIME types.
const (
	MIMEPNG  = "image/png"
	MIMEJPEG = "image/jpeg"
	MIMEGIF  = "image/gif"
	MIMEWebP = "image/webp"
)

var extMIME = map[string]string{
	".png":  MIMEPNG,
	".jpg":  MIMEJPEG,
	".jpeg": MIMEJPEG,
	".gif":  MIMEGIF,
	".webp": MIMEWebP,
}

var mimeExt = map[string]string{
	MIMEPNG:  ".png",
	MIMEJPEG: ".jpg",
	MIMEGIF:  ".gif",
	MIMEWebP: ".webp",
}

// Sniff reports whether path looks like a supported local image and its MIME type.
// Uses extension allowlist plus magic bytes when the file is readable.
// Rejects files larger than MaxImageBytes so paste/attach fail closed early.
func Sniff(path string) (mime string, ok bool) {
	ext := strings.ToLower(filepath.Ext(path))
	byExt, extOK := extMIME[ext]
	if !extOK {
		return "", false
	}
	if CheckSize(path) != nil {
		return "", false
	}

	f, err := os.Open(path)
	if err != nil {
		// Extension matches but unreadable — fail closed so paste doesn't steal.
		return "", false
	}
	defer f.Close()

	var hdr [16]byte
	n, _ := f.Read(hdr[:])
	if n == 0 {
		return "", false
	}
	if m, magicOK := mimeFromMagic(hdr[:n]); magicOK {
		return m, true
	}
	// Magic unknown but extension allowed and file non-empty.
	return byExt, true
}

func mimeFromMagic(b []byte) (string, bool) {
	switch {
	case isPNG(b):
		return MIMEPNG, true
	case isJPEG(b):
		return MIMEJPEG, true
	case isGIF(b):
		return MIMEGIF, true
	case isWebP(b):
		return MIMEWebP, true
	default:
		return "", false
	}
}
