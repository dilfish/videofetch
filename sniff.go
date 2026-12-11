package main

import (
	"io"
	"os"
	"path/filepath"
)

// sniffExt returns the extension implied by the first bytes of path for the
// image formats a media host may hand out behind an extension-less URL, or
// "" when the content is none of them (mp4/hevc/mov all start with a box
// header and are left alone).
func sniffExt(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }() // read-only: only the first 12 bytes matter
	var h [12]byte
	if _, err := io.ReadFull(f, h[:]); err != nil {
		return ""
	}
	switch {
	case h[0] == 0xFF && h[1] == 0xD8 && h[2] == 0xFF:
		return ".jpg"
	case h[0] == 0x89 && h[1] == 'P' && h[2] == 'N' && h[3] == 'G':
		return ".png"
	case h[0] == 'G' && h[1] == 'I' && h[2] == 'F' && h[3] == '8':
		return ".gif"
	case h[0] == 'R' && h[1] == 'I' && h[2] == 'F' && h[3] == 'F' &&
		h[8] == 'W' && h[9] == 'E' && h[10] == 'B' && h[11] == 'P':
		return ".webp"
	}
	return ""
}

// retuneExt fixes the output name of a direct stream whose URL carried no
// extension: such URLs are named ".mp4" up front, but hosts like drrop.cc
// serve still photos from the same /api/stream endpoint, so an image would
// otherwise land with a video extension. Returns the (possibly renamed) path.
func retuneExt(out string, s Stream) string {
	if urlExt(s.URL) != "" || (s.Kind != "direct" && s.Kind != "image") {
		return out
	}
	ext := sniffExt(out)
	if ext == "" || filepath.Ext(out) == ext {
		return out
	}
	base := out[:len(out)-len(filepath.Ext(out))]
	if err := os.Rename(out, base+ext); err != nil {
		return out
	}
	return base + ext
}
