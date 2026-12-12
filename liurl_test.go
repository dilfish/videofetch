package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// liurlCode accepts /<code>, /v/<code> and /i/<code> and rejects static assets
// and unrelated paths.
func TestLiurlCode(t *testing.T) {
	cases := map[string]string{
		"/jBC52P":            "jBC52P",
		"/v/jBC52P":          "jBC52P",
		"/v/jBC52P/":         "jBC52P",
		"/i/AbC12":           "AbC12",
		"/v/":                "",
		"/":                  "",
		"":                   "",
		"/favicon.ico":       "",
		"/og-image.png":      "",
		"/api/unlock/jBC52P": "",
	}
	for path, want := range cases {
		if got := liurlCode(path); got != want {
			t.Errorf("liurlCode(%q) = %q, want %q", path, got, want)
		}
	}
}

// isLiurlURL matches liurl.cc and its subdomains only — lurl.cc (a different
// site with its own gate) must not match.
func TestIsLiurlURL(t *testing.T) {
	cases := map[string]bool{
		"https://liurl.cc/jBC52P":     true,
		"https://www.liurl.cc/jBC52P": true,
		"https://LIURL.CC/jBC52P":     true,
		"https://lurl.cc/jBC52P":      false,
		"https://myppt.cc/s/AbCdE":    false,
		"https://evil.example/jBC52P": false,
		"https://liurl.cc.evil.com/x": false,
		"liurl.cc/jBC52P":             false,
		"https://drrop.cc/v/12345":    false,
	}
	for u, want := range cases {
		if got := isLiurlURL(u); got != want {
			t.Errorf("isLiurlURL(%q) = %v, want %v", u, got, want)
		}
	}
}

// The gate page's REQUIRE_PASSWORD flag decides whether an empty password is
// enough (liurl posts whatever is in the box, so "false" still unlocks).
func TestLiurlRequiresPassword(t *testing.T) {
	if !liurlRequiresPassword([]byte(`const REQUIRE_PASSWORD = true;`)) {
		t.Error("REQUIRE_PASSWORD = true should require a password")
	}
	if liurlRequiresPassword([]byte(`const REQUIRE_PASSWORD = false;`)) {
		t.Error("REQUIRE_PASSWORD = false should not require a password")
	}
	if !liurlRequiresPassword([]byte(`<html>no flag</html>`)) {
		t.Error("a missing flag should be treated as locked")
	}
}

// liurlTestServer mimics the whole flow: gate page → /api/unlock JSON →
// token-signed content page → /media/ 302 to the object store.
func liurlTestServer(t *testing.T, password string) (*httptest.Server, *[]string) {
	t.Helper()
	var calls []string
	const token = "tok123"
	mux := http.NewServeMux()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		mux.ServeHTTP(w, r)
	}))
	mux.HandleFunc("/jBC52P", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<!DOCTYPE html><html><body>
<form id="unlockForm"><input id="pwInput" type="password"></form>
<script>const CODE = "jBC52P"; const REQUIRE_PASSWORD = true;</script>
</body></html>`)
	})
	mux.HandleFunc("/api/unlock/jBC52P", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Password string }
		json.NewDecoder(r.Body).Decode(&body)
		if !strings.Contains(r.Header.Get("Content-Type"), "application/json") {
			t.Errorf("unlock POST content-type = %q, want application/json", r.Header.Get("Content-Type"))
		}
		if body.Password != password {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"error":"密碼錯誤，請再試一次"}`)
			return
		}
		fmt.Fprintf(w, `{"ok":true,"redirect_url":"/v/jBC52P?t=%s","ad_url":"https://s.example/x"}`, token)
	})
	mux.HandleFunc("/v/jBC52P", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("t") != token {
			http.Redirect(w, r, "/jBC52P", http.StatusFound)
			return
		}
		fmt.Fprintf(w, `<html><body><video id="mediaVideo" controls
src="/media/jBC52P?t=%s"></video></body></html>`, token)
	})
	mux.HandleFunc("/media/jBC52P", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, s.URL+"/r2/videos/abc.mov", http.StatusFound)
	})
	mux.HandleFunc("/r2/videos/abc.mov", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/quicktime")
		fmt.Fprint(w, "fake-mov-bytes")
	})
	return s, &calls
}

// The happy path: password accepted, content page read, /media/ hop resolved
// to the object URL so the extension in the saved name is the real one.
func TestExtractLiurlFlow(t *testing.T) {
	s, calls := liurlTestServer(t, "1211")
	defer s.Close()

	c, err := NewClient("", "", defaultUA, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	streams, err := extractLiurl(c, s.URL+"/jBC52P", "1211")
	if err != nil {
		t.Fatalf("extractLiurl: %v", err)
	}
	if len(streams) != 1 {
		t.Fatalf("got %d streams, want 1: %+v", len(streams), streams)
	}
	want := s.URL + "/r2/videos/abc.mov"
	if streams[0].URL != want {
		t.Errorf("stream URL = %q, want %q", streams[0].URL, want)
	}
	if streams[0].Kind != "direct" || streams[0].Label != "liurl" {
		t.Errorf("Kind/Label = %q/%q, want direct/liurl", streams[0].Kind, streams[0].Label)
	}
	if ext := urlExt(streams[0].URL); ext != ".mov" {
		t.Errorf("urlExt = %q, want .mov", ext)
	}
	// The size comes from the /media/ hop's final response, because a
	// presigned GET URL cannot be probed with HEAD.
	if want := int64(len("fake-mov-bytes")); streams[0].Size != want {
		t.Errorf("Size = %d, want %d", streams[0].Size, want)
	}
	joined := strings.Join(*calls, ", ")
	for _, want := range []string{
		"GET /jBC52P",
		"POST /api/unlock/jBC52P",
		"GET /v/jBC52P",
		"GET /media/jBC52P",
		"GET /r2/videos/abc.mov",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("expected %q in call log: %s", want, joined)
		}
	}
}

// A wrong password is a real 401 carrying the site's message, not an empty
// unlock that leaves the caller guessing.
func TestExtractLiurlWrongPassword(t *testing.T) {
	s, _ := liurlTestServer(t, "1211")
	defer s.Close()

	c, err := NewClient("", "", defaultUA, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_, err = extractLiurl(c, s.URL+"/jBC52P", "9999")
	if err == nil || !strings.Contains(err.Error(), "密碼錯誤") {
		t.Errorf("err = %v, want the site's wrong-password message", err)
	}
}

// No -pass on a locked page fails before touching the unlock endpoint.
func TestExtractLiurlNeedsPassword(t *testing.T) {
	s, calls := liurlTestServer(t, "1211")
	defer s.Close()

	c, err := NewClient("", "", defaultUA, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := extractLiurl(c, s.URL+"/jBC52P", ""); err == nil ||
		!strings.Contains(err.Error(), "-pass") {
		t.Errorf("err = %v, want a \\\"-pass\\\" hint", err)
	}
	for _, c := range *calls {
		if strings.HasPrefix(c, "POST ") {
			t.Errorf("unlocked without a password: %s", c)
		}
	}
}

// An already-unlocked /v/<code>?t=… URL is read directly, without another
// unlock POST.
func TestExtractLiurlTokenPage(t *testing.T) {
	s, calls := liurlTestServer(t, "1211")
	defer s.Close()

	c, err := NewClient("", "", defaultUA, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	streams, err := extractLiurl(c, s.URL+"/v/jBC52P?t=tok123", "1211")
	if err != nil {
		t.Fatalf("extractLiurl: %v", err)
	}
	if len(streams) != 1 {
		t.Fatalf("got %d streams, want 1", len(streams))
	}
	for _, c := range *calls {
		if strings.HasPrefix(c, "POST ") {
			t.Errorf("unlocked again on a token page: %s", c)
		}
	}
}

// A password-less page (REQUIRE_PASSWORD = false) unlocks with an empty
// password instead of failing.
func TestExtractLiurlNoPasswordPage(t *testing.T) {
	const token = "free-token"
	mux := http.NewServeMux()
	var gotPassword string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mux.ServeHTTP(w, r)
	}))
	mux.HandleFunc("/free1", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<script>const CODE = "free1"; const REQUIRE_PASSWORD = false;</script>`)
	})
	mux.HandleFunc("/api/unlock/free1", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Password string }
		json.NewDecoder(r.Body).Decode(&body)
		gotPassword = body.Password
		fmt.Fprintf(w, `{"ok":true,"redirect_url":"/v/free1?t=%s"}`, token)
	})
	mux.HandleFunc("/v/free1", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `<video src="/media/free1?t=%s"></video>`, token)
	})
	mux.HandleFunc("/media/free1", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "bytes")
	})
	defer s.Close()

	c, err := NewClient("", "", defaultUA, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	streams, err := extractLiurl(c, s.URL+"/free1", "")
	if err != nil {
		t.Fatalf("extractLiurl: %v", err)
	}
	if len(streams) != 1 {
		t.Fatalf("got %d streams, want 1", len(streams))
	}
	if gotPassword != "" {
		t.Errorf("unlock password = %q, want empty", gotPassword)
	}
}
