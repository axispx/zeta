package image

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"hash/crc32"
	stdimage "image"
	"io"
	"sort"
)

// Re-encoding drops what the decoder does not carry, so the two pieces of
// metadata that change how pixels look are handled by hand: EXIF orientation
// is applied to the pixels (the re-encoded file carries no tag), and an RGB ICC
// profile is copied across, so a Display P3 screenshot keeps its colors.

const maxICCBytes = 16 << 20

// eachJPEGSegment calls fn for every marker segment ahead of the scan data,
// until fn returns false.
func eachJPEGSegment(data []byte, fn func(marker byte, payload []byte) bool) {
	if len(data) < 4 || data[0] != 0xFF || data[1] != 0xD8 {
		return
	}
	for i := 2; i+4 <= len(data); {
		if data[i] != 0xFF {
			return
		}
		m := data[i+1]
		switch {
		case m == 0xFF:
			i++
			continue
		case m == 0xDA || m == 0xD9:
			return
		case m == 0x01 || (m >= 0xD0 && m <= 0xD7):
			i += 2
			continue
		}
		n := int(data[i+2])<<8 | int(data[i+3])
		if n < 2 || i+2+n > len(data) {
			return
		}
		if !fn(m, data[i+4:i+2+n]) {
			return
		}
		i += 2 + n
	}
}

// jpegOrientation returns the EXIF orientation (1-8) of a JPEG, or 1.
func jpegOrientation(data []byte) int {
	o := 1
	eachJPEGSegment(data, func(m byte, p []byte) bool {
		if m != 0xE1 || !bytes.HasPrefix(p, []byte("Exif\x00\x00")) {
			return true
		}
		o = tiffOrientation(p[6:])
		return false
	})
	return o
}

func tiffOrientation(t []byte) int {
	if len(t) < 8 {
		return 1
	}
	var bo binary.ByteOrder
	switch string(t[:2]) {
	case "II":
		bo = binary.LittleEndian
	case "MM":
		bo = binary.BigEndian
	default:
		return 1
	}
	if bo.Uint16(t[2:]) != 42 {
		return 1
	}
	ifd := int(bo.Uint32(t[4:]))
	if ifd < 0 || ifd+2 > len(t) {
		return 1
	}
	for i, n := 0, int(bo.Uint16(t[ifd:])); i < n; i++ {
		e := ifd + 2 + 12*i
		if e+12 > len(t) {
			break
		}
		if bo.Uint16(t[e:]) == 0x0112 {
			if v := int(bo.Uint16(t[e+8:])); v >= 1 && v <= 8 {
				return v
			}
			return 1
		}
	}
	return 1
}

// orient returns src with EXIF orientation o (2-8) applied to its pixels.
func orient(src stdimage.Image, o int) stdimage.Image {
	if o <= 1 || o > 8 {
		return src
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	dw, dh := w, h
	if o >= 5 {
		dw, dh = h, w
	}
	dst := stdimage.NewNRGBA(stdimage.Rect(0, 0, dw, dh))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var nx, ny int
			switch o {
			case 2:
				nx, ny = w-1-x, y
			case 3:
				nx, ny = w-1-x, h-1-y
			case 4:
				nx, ny = x, h-1-y
			case 5:
				nx, ny = y, x
			case 6:
				nx, ny = h-1-y, x
			case 7:
				nx, ny = h-1-y, w-1-x
			case 8:
				nx, ny = y, w-1-x
			}
			dst.Set(nx, ny, src.At(b.Min.X+x, b.Min.Y+y))
		}
	}
	return dst
}

// iccProfile returns the embedded RGB ICC profile of a PNG or JPEG, or nil. A
// profile for another color space is not copied: the re-encoded pixels are RGB.
func iccProfile(data []byte, format string) []byte {
	var p []byte
	switch format {
	case "png":
		p = pngICC(data)
	case "jpeg":
		p = jpegICC(data)
	}
	if len(p) < 20 || string(p[16:20]) != "RGB " {
		return nil
	}
	return p
}

func pngICC(data []byte) []byte {
	for i := 8; i+12 <= len(data); {
		n := int(binary.BigEndian.Uint32(data[i:]))
		if n < 0 || i+12+n > len(data) {
			return nil
		}
		typ, body := string(data[i+4:i+8]), data[i+8:i+8+n]
		switch typ {
		case "iCCP":
			// profile name, NUL, compression method, then the zlib stream.
			nul := bytes.IndexByte(body, 0)
			if nul < 0 || nul+2 > len(body) || body[nul+1] != 0 {
				return nil
			}
			zr, err := zlib.NewReader(bytes.NewReader(body[nul+2:]))
			if err != nil {
				return nil
			}
			defer zr.Close()
			p, err := io.ReadAll(io.LimitReader(zr, maxICCBytes))
			if err != nil {
				return nil
			}
			return p
		case "IDAT", "IEND":
			return nil
		}
		i += 12 + n
	}
	return nil
}

const iccTag = "ICC_PROFILE\x00"

func jpegICC(data []byte) []byte {
	parts := map[int][]byte{}
	total := 0
	eachJPEGSegment(data, func(m byte, p []byte) bool {
		if m == 0xE2 && len(p) > len(iccTag)+2 && string(p[:len(iccTag)]) == iccTag {
			parts[int(p[len(iccTag)])] = p[len(iccTag)+2:]
			total = int(p[len(iccTag)+1])
		}
		return true
	})
	if total == 0 || len(parts) != total {
		return nil
	}
	seqs := make([]int, 0, total)
	for s := range parts {
		seqs = append(seqs, s)
	}
	sort.Ints(seqs)
	var out []byte
	for i, s := range seqs {
		if s != i+1 {
			return nil
		}
		out = append(out, parts[s]...)
	}
	return out
}

// withICC embeds profile in an encoded PNG or JPEG.
func withICC(encoded []byte, format string, profile []byte) []byte {
	if len(profile) == 0 {
		return encoded
	}
	switch format {
	case "png":
		const afterIHDR = 8 + 12 + 13
		if len(encoded) < afterIHDR {
			return encoded
		}
		var body bytes.Buffer
		body.WriteString("ICC\x00\x00")
		zw := zlib.NewWriter(&body)
		_, _ = zw.Write(profile)
		_ = zw.Close()
		chunk := make([]byte, 0, 12+body.Len())
		chunk = binary.BigEndian.AppendUint32(chunk, uint32(body.Len()))
		chunk = append(chunk, "iCCP"...)
		chunk = append(chunk, body.Bytes()...)
		chunk = binary.BigEndian.AppendUint32(chunk, crc32.ChecksumIEEE(chunk[4:]))
		return splice(encoded, afterIHDR, chunk)
	case "jpeg":
		const room = 0xFFFF - 2 - len(iccTag) - 2
		count := (len(profile) + room - 1) / room
		if len(encoded) < 2 || count > 255 {
			return encoded
		}
		var segs []byte
		for i := 0; i < count; i++ {
			part := profile[i*room : min((i+1)*room, len(profile))]
			segs = append(segs, 0xFF, 0xE2)
			segs = binary.BigEndian.AppendUint16(segs, uint16(2+len(iccTag)+2+len(part)))
			segs = append(segs, iccTag...)
			segs = append(segs, byte(i+1), byte(count))
			segs = append(segs, part...)
		}
		return splice(encoded, 2, segs)
	}
	return encoded
}

func splice(b []byte, at int, ins []byte) []byte {
	out := make([]byte, 0, len(b)+len(ins))
	out = append(out, b[:at]...)
	out = append(out, ins...)
	return append(out, b[at:]...)
}
