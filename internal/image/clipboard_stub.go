//go:build !darwin && !linux

package image

func readClipboardImageBytes() ([]byte, error) {
	return nil, ErrNoImage
}
