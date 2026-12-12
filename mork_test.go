package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// morkServer emulates a mork.ro page: the plain render exposes a session-bound
// verify URL that 403s for a cookie-less client, and the ?mf=1 render (only
// when the mork_mf3 cookie is present) exposes a presigned URL that serves the
// file. body is what the signed URL returns.
func morkServer(t *testing.T, body string, wantSigned bool) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/l9foa":
			cookie, _ := r.Cookie("mork_mf3")
			if r.URL.Query().Get("mf") == "1" && cookie != nil && cookie.Value == "1" {
				if !wantSigned {
					w.Write([]byte(`<video><source src="` + srv.URL + `/media/x.mov?verify=1-abc" data-media-fallback data-media-idx="0"></video>`))
					return
				}
				// exactly what the real fallback render emits
				w.Write([]byte(`<video><source src="` + srv.URL + `/media/x.mov?X-Amz-Algorithm=AWS4-HMAC-SHA256&amp;X-Amz-Expires=600&amp;X-Amz-Signature=deadbeef" data-media-fallback data-media-idx="0" data-media-ttl="14212"></video>`))
				return
			}
			w.Write([]byte(`<video><source src="` + srv.URL + `/media/x.mov?verify=1-abc" data-media-fallback data-media-idx="0" data-media-ttl="14212"></video>`))
		case strings.Contains(r.URL.RawQuery, "X-Amz-Signature="):
			w.Write([]byte(body))
		default: // the verify URL the plain render handed out
			http.Error(w, "forbidden", http.StatusForbidden)
		}
	}))
	return srv
}

// mork pages must resolve to the presigned fallback URL, because the verify
// URL on the plain render 403s for a cookie-less client.
func TestExtractMorkPrefersSignedFallback(t *testing.T) {
	srv := morkServer(t, "MOVDATA", true)
	defer srv.Close()
	c, err := NewClient("", srv.URL+"/", "ua", 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}

	streams, err := extractMork(c, srv.URL+"/l9foa")
	if err != nil {
		t.Fatalf("extractMork: %v", err)
	}
	if len(streams) != 1 {
		t.Fatalf("got %d streams, want 1: %+v", len(streams), streams)
	}
	if s := streams[0]; !strings.Contains(s.URL, "X-Amz-Signature=") || s.Kind != "direct" || s.Label != "mork" {
		t.Errorf("stream = %+v, want the signed direct URL labelled mork", s)
	}

	// and the stream must actually download
	out := filepath.Join(t.TempDir(), "x.mov")
	if err := DownloadDirect(c, streams[0].URL, out); err != nil {
		t.Fatalf("DownloadDirect: %v", err)
	}
	got, err := os.ReadFile(out)
	if err != nil || string(got) != "MOVDATA" {
		t.Errorf("downloaded %q (err %v), want MOVDATA", got, err)
	}
}

// When the fallback render yields no signed URL (server change, rate limit),
// extraction must fall back to the URL the page itself listed instead of
// failing outright.
func TestExtractMorkFallsBackToPageURL(t *testing.T) {
	srv := morkServer(t, "MOVDATA", false)
	defer srv.Close()
	c, err := NewClient("", srv.URL+"/", "ua", 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}

	streams, err := extractMork(c, srv.URL+"/l9foa")
	if err != nil {
		t.Fatalf("extractMork: %v", err)
	}
	if len(streams) != 1 || !strings.Contains(streams[0].URL, "verify=") {
		t.Fatalf("streams = %+v, want the verify URL from the page", streams)
	}
}

// The fallback request must carry the mork_mf3 cookie and the mf/mr/mw query
// the site's JS sends, otherwise the server renders the verify URL again.
func TestMorkFallbackRequestShape(t *testing.T) {
	var gotQuery, gotCookie, gotUA, gotReferer string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		gotCookie = r.Header.Get("Cookie")
		gotUA = r.Header.Get("User-Agent")
		gotReferer = r.Header.Get("Referer")
		w.Write([]byte(`<video><source src="http://signed.invalid/m/x.mov?X-Amz-Signature=s" data-media-idx="0"></video>`))
	}))
	defer srv.Close()
	c, err := NewClient("", "https://mork.ro/", "test-ua", 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.morkFallback(srv.URL + "/l9foa"); err != nil {
		t.Fatalf("morkFallback: %v", err)
	}
	for _, want := range []string{"mf=1", "mr=403", "mw="} {
		if !strings.Contains(gotQuery, want) {
			t.Errorf("query %q missing %q", gotQuery, want)
		}
	}
	if !strings.Contains(gotCookie, "mork_mf3=1") {
		t.Errorf("Cookie = %q, want mork_mf3=1", gotCookie)
	}
	if gotUA != "test-ua" || gotReferer != "https://mork.ro/" {
		t.Errorf("UA/Referer = %q/%q, want the client's defaults", gotUA, gotReferer)
	}
}

func TestIsMorkURL(t *testing.T) {
	yes := []string{"https://mork.ro/l9foa", "https://www.mork.ro/x", "https://cdn.mork.ro/x"}
	no := []string{"https://mork.ro.evil.com/x", "https://notmork.ro/x", "https://lurl.cc/x"}
	for _, u := range yes {
		if !isMorkURL(u) {
			t.Errorf("isMorkURL(%q) = false, want true", u)
		}
	}
	for _, u := range no {
		if isMorkURL(u) {
			t.Errorf("isMorkURL(%q) = true, want false", u)
		}
	}
}
