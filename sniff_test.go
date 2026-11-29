package main

import (
	"os"
	"path/filepath"
	"testing"
)

func writeBytes(t *testing.T, dir, name string, b []byte) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSniffExt(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name string
		head []byte
		want string
	}{
		{"a.jpg", []byte{0xFF, 0xD8, 0xFF, 0xE0, 0, 0, 0, 0, 0, 0, 0, 0}, ".jpg"},
		{"b.png", []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1A, '\n', 0, 0, 0, 0}, ".png"},
		{"c.gif", []byte("GIF89a\x00\x00\x00\x00\x00\x00"), ".gif"},
		{"d.webp", []byte("RIFF\x00\x00\x00\x00WEBPVP8 "), ".webp"},
		{"e.mp4", []byte{0, 0, 0, 0x18, 'f', 't', 'y', 'p', 'h', 'e', 'i', 'c'}, ""},
	}
	for _, tc := range cases {
		p := writeBytes(t, dir, tc.name, tc.head)
		if got := sniffExt(p); got != tc.want {
			t.Errorf("sniffExt(%s) = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestRetuneExt(t *testing.T) {
	dir := t.TempDir()
	jpg := writeBytes(t, dir, "abcde.1.mp4", []byte{0xFF, 0xD8, 0xFF, 0xE0, 0, 0, 0, 0, 0, 0, 0, 0})
	s := Stream{Kind: "direct", URL: "https://api.drrop.cc/api/stream/6885415719?t=abc"}
	if got := retuneExt(jpg, s); got != filepath.Join(dir, "abcde.1.jpg") {
		t.Fatalf("retuneExt = %q, want abcde.1.jpg", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "abcde.1.jpg")); err != nil {
		t.Fatalf("renamed file missing: %v", err)
	}
	// A real mp4 keeps its name.
	mp4 := writeBytes(t, dir, "fghij.1.mp4", []byte{0, 0, 0, 0x18, 'f', 't', 'y', 'p', 'h', 'e', 'i', 'c'})
	if got := retuneExt(mp4, s); got != mp4 {
		t.Fatalf("retuneExt(mp4) = %q, want %q", got, mp4)
	}
	// A URL that already carries an extension is never second-guessed.
	named := writeBytes(t, dir, "klmno.1.mov", []byte{0xFF, 0xD8, 0xFF, 0xE0, 0, 0, 0, 0, 0, 0, 0, 0})
	s2 := Stream{Kind: "direct", URL: "https://mpr4.myppt.cc/20261128/x.mov"}
	if got := retuneExt(named, s2); got != named {
		t.Fatalf("retuneExt(named) = %q, want %q", got, named)
	}
}
