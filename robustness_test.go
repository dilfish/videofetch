package main

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestReadAllLimited(t *testing.T) {
	got, err := readAllLimited(strings.NewReader("01234"), 5)
	if err != nil || string(got) != "01234" {
		t.Fatalf("readAllLimited at limit = (%q, %v), want body and nil", got, err)
	}
	got, err = readAllLimited(strings.NewReader("012345"), 5)
	if err == nil || got != nil {
		t.Fatalf("readAllLimited over limit = (%q, %v), want nil and error", got, err)
	}
	if !strings.Contains(err.Error(), "exceeds") {
		t.Errorf("error = %v, want size-limit error", err)
	}
}

// stallReadCloser blocks in Read until Close is called, simulating a server
// that sent headers and then stopped sending body bytes.
type stallReadCloser struct {
	ch   chan struct{}
	once sync.Once
}

func (s *stallReadCloser) Read([]byte) (int, error) {
	<-s.ch
	return 0, io.ErrClosedPipe
}

func (s *stallReadCloser) Close() error {
	s.once.Do(func() { close(s.ch) })
	return nil
}

func TestIdleTimeoutBody(t *testing.T) {
	body := newIdleTimeoutBody(&stallReadCloser{ch: make(chan struct{})}, 30*time.Millisecond)
	defer body.Close()

	start := time.Now()
	_, err := io.ReadAll(body)
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("ReadAll = %v, want read-timeout error", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("timeout took %v, want close to 30ms", elapsed)
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

type shortWriter struct{}

func (shortWriter) Write(p []byte) (int, error) { return len(p) - 1, nil }

func TestCopyProgressWriteErrors(t *testing.T) {
	if _, err := copyProgress(failWriter{}, strings.NewReader("hello"), 0, 5); err == nil ||
		!strings.Contains(err.Error(), "disk full") {
		t.Fatalf("copyProgress write error = %v, want disk-full error", err)
	}
	if _, err := copyProgress(shortWriter{}, strings.NewReader("hello"), 0, 5); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("copyProgress short write = %v, want io.ErrShortWrite", err)
	}
}

// TestDownloadHLSCancelsAfterFirstFailure pins the fast-fail behaviour: once a
// segment fails, the rest of the playlist is abandoned instead of being
// downloaded in full before the error surfaces. With workers=1 the second
// segment is never requested at all.
func TestDownloadHLSCancelsAfterFirstFailure(t *testing.T) {
	var mu sync.Mutex
	secondHits, badHits := 0, 0
	mux := http.NewServeMux()
	mux.HandleFunc("/play.m3u8", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:10\n#EXT-X-MEDIA-SEQUENCE:1\n#EXTINF:4.0,\nbad.ts\n#EXTINF:4.0,\ngood.ts\n#EXT-X-ENDLIST\n")
	})
	mux.HandleFunc("/bad.ts", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		badHits++
		mu.Unlock()
		http.Error(w, "gone", http.StatusNotFound)
	})
	mux.HandleFunc("/good.ts", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		secondHits++
		mu.Unlock()
		fmt.Fprint(w, "ts-bytes")
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	c, err := NewClient("", "", "ua", 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "out.ts")
	if err := DownloadHLS(c, srv.URL+"/play.m3u8", "best", out, 1); err == nil {
		t.Fatal("DownloadHLS with a 404 segment: want an error, got nil")
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Errorf("output %s exists after a failed download: %v", out, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if badHits != 3 { // one retry sequence: 3 attempts, never more
		t.Errorf("first segment attempted %d times; want 3", badHits)
	}
	if secondHits != 0 {
		t.Errorf("second segment requested %d time(s) after the first failed; want 0", secondHits)
	}
}
