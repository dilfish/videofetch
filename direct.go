package main

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"time"
)

// DownloadDirect streams a plain file (mp4/webm/...) to outPath. When the
// server supports ranges, a transfer that dies mid-flight resumes from the
// offset written so far, but only within this call: outPath is created (and
// truncated) up front, so a second run starts from zero rather than continuing
// an earlier partial file.
func DownloadDirect(c *Client, u, outPath string) (err error) {
	f, err := os.Create(outPath)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := f.Close(); err == nil && cerr != nil {
			err = fmt.Errorf("close %s: %w", outPath, cerr)
		}
	}()

	var offset, total int64 = 0, -1
	canResume := false
	var lastErr error
	for attempt := 1; attempt <= 5; attempt++ {
		req, err := http.NewRequest(http.MethodGet, u, nil)
		if err != nil {
			return err
		}
		c.applyHeaders(req)
		if offset > 0 {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
		}
		resp, err := c.do(req)
		if err != nil {
			lastErr = err
			if attempt < 5 { // no point sleeping after the last attempt
				time.Sleep(time.Duration(attempt) * 500 * time.Millisecond)
			}
			continue
		}
		if resp.StatusCode == http.StatusPartialContent {
			canResume = true
		}
		if resp.StatusCode == http.StatusOK && offset > 0 {
			// Server ignored the Range header: restart from the beginning.
			offset = 0
			if err := f.Truncate(0); err != nil {
				_ = resp.Body.Close()
				return fmt.Errorf("truncate %s: %w", outPath, err)
			}
			if _, err := f.Seek(0, io.SeekStart); err != nil {
				_ = resp.Body.Close()
				return fmt.Errorf("seek %s: %w", outPath, err)
			}
		}
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
			_ = resp.Body.Close()
			return fmt.Errorf("GET %s: %s", u, resp.Status)
		}
		if total < 0 && resp.ContentLength > 0 {
			total = resp.ContentLength + offset
			fmt.Printf("downloading %s (%.1f MB)\n", u, float64(total)/1e6)
		}
		n, err := copyProgress(f, resp.Body, offset, total)
		_ = resp.Body.Close()
		offset += n
		if err == nil {
			fmt.Println()
			return nil
		}
		lastErr = err
		if !canResume {
			return fmt.Errorf("download interrupted and the server does not support resume: %w", err)
		}
		if attempt < 5 { // no point sleeping after the last attempt
			time.Sleep(time.Duration(attempt) * 500 * time.Millisecond)
		}
	}
	return fmt.Errorf("download failed after retries: %v", lastErr)
}

// directSize returns the file size in bytes via HEAD, or -1 when unknown.
func directSize(c *Client, u string) int64 {
	resp, err := c.Head(u)
	if err != nil {
		return -1
	}
	_ = resp.Body.Close()
	return resp.ContentLength
}

func copyProgress(dst io.Writer, src io.Reader, offset, total int64) (int64, error) {
	buf := make([]byte, 256*1024)
	var n int64
	for {
		m, err := src.Read(buf)
		if m > 0 {
			nw, werr := dst.Write(buf[:m])
			n += int64(nw)
			if werr != nil {
				return n, fmt.Errorf("write output: %w", werr)
			}
			if nw != m {
				return n, fmt.Errorf("write output: %w", io.ErrShortWrite)
			}
			done := offset + n
			if total > 0 {
				pct := float64(done) / float64(total) * 100
				fmt.Printf("\r%.1f%% (%d/%d MB)", pct, done/1e6, total/1e6)
			} else {
				fmt.Printf("\r%d MB", done/1e6)
			}
		}
		if err == io.EOF {
			return n, nil
		}
		if err != nil {
			return n, err
		}
	}
}
