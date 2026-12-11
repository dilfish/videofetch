package main

import (
	"errors"
	"io"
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
