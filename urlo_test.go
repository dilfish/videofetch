package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// isUrloURL matches urlo.cc and its subdomains only; the media host serves
// bare files and must not be treated as a page to unlock.
func TestIsUrloURL(t *testing.T) {
	cases := map[string]bool{
		"https://urlo.cc/kQIFpKG":              true,
		"https://www.urlo.cc/kQIFpKG":          true,
		"https://URLO.CC/kQIFpKG":              true,
		"https://media.urlo.cc/m/202612/a.mov": false,
		"https://evil.example/kQIFpKG":         false,
		"https://urlo.cc.evil.com/x":           false,
		"urlo.cc/kQIFpKG":                      false,
		"https://lurl.cc/kQIFpKG":              false,
	}
	for u, want := range cases {
		if got := isUrloURL(u); got != want {
			t.Errorf("isUrloURL(%q) = %v, want %v", u, got, want)
		}
	}
}

// urloCode prefers the gate form's hidden next value ("/<code>") and falls
// back to the first path segment when the form is absent.
func TestUrloCode(t *testing.T) {
	gate := []byte(`<form method="post" action="/api/age-gate" id="ag"><input type="hidden" name="next" value="/kQIFpKG"></form>`)
	if got := urloCode(gate, "/something-else"); got != "kQIFpKG" {
		t.Errorf("urloCode(gate) = %q, want kQIFpKG", got)
	}
	if got := urloCode([]byte(`<html></html>`), "/oPf0OfH"); got != "oPf0OfH" {
		t.Errorf("urloCode(path) = %q, want oPf0OfH", got)
	}
	if got := urloCode([]byte(`<html></html>`), "/favicon.ico"); got != "" {
		t.Errorf("urloCode(asset) = %q, want empty", got)
	}
}

// urloTestServer mimics the two-step gate: an age page without media,
// POST /api/age-gate issuing the session cookies, and a content page that
// only renders media once both cookies are present. setCookies=false is the
// "server accepted the POST but kept us gated" case.
func urloTestServer(t *testing.T, content string, setCookies bool) (*httptest.Server, *[]string) {
	t.Helper()
	var calls []string
	mux := http.NewServeMux()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		mux.ServeHTTP(w, r)
	}))
	gate := `<!DOCTYPE html><html><body>
<p class="r18">限制級</p>
<form method="post" action="/api/age-gate" id="ag"><input type="hidden" name="next" value="/kQIFpKG"><button type="submit">我已年滿18歲</button></form>
<script>fetch("/api/age-gate",{method:"POST",body:new FormData(document.getElementById("ag")),credentials:"same-origin"})</script>
</body></html>`
	unlocked := func(r *http.Request) bool {
		age, err1 := r.Cookie("urlo_age_ok")
		ad, err2 := r.Cookie("urlo_ad_seq")
		return err1 == nil && err2 == nil && age.Value == "1" && ad.Value != ""
	}
	mux.HandleFunc("/kQIFpKG", func(w http.ResponseWriter, r *http.Request) {
		if unlocked(r) {
			fmt.Fprint(w, content)
			return
		}
		fmt.Fprint(w, gate)
	})
	mux.HandleFunc("/api/age-gate", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("age-gate method = %s, want POST", r.Method)
		}
		if err := r.ParseForm(); err != nil {
			t.Errorf("parse form: %v", err)
		}
		for k, want := range map[string]string{"next": "/kQIFpKG", "opened": "1", "ajax": "1"} {
			if got := r.Form.Get(k); got != want {
				t.Errorf("form %s = %q, want %q", k, got, want)
			}
		}
		// A real browser fetch sends these; a bare form POST does not, and
		// the site withholds urlo_ad_seq for it.
		if r.Header.Get("Origin") != "http://"+r.Host {
			t.Errorf("Origin = %q, want http://%s", r.Header.Get("Origin"), r.Host)
		}
		if r.Header.Get("X-Requested-With") != "XMLHttpRequest" {
			t.Errorf("X-Requested-With = %q, want XMLHttpRequest", r.Header.Get("X-Requested-With"))
		}
		if !strings.HasSuffix(r.Header.Get("Referer"), "/kQIFpKG") {
			t.Errorf("Referer = %q, want the page URL", r.Header.Get("Referer"))
		}
		if setCookies {
			http.SetCookie(w, &http.Cookie{Name: "urlo_age_ok", Value: "1", Path: "/", HttpOnly: true})
			http.SetCookie(w, &http.Cookie{Name: "urlo_ad_seq", Value: "1.1700000000.abc", Path: "/", HttpOnly: true})
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"ok":true}`)
	})
	return s, &calls
}

// The happy path: gate page → POST /api/age-gate → content page → video URL.
func TestExtractUrloFlow(t *testing.T) {
	content := `<html><body><video controls playsinline src="/m/202612/abc.mov"></video></body></html>`
	s, calls := urloTestServer(t, content, true)
	defer s.Close()

	c, err := NewClient("", "", defaultUA, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	streams, err := extractUrlo(c, s.URL+"/kQIFpKG")
	if err != nil {
		t.Fatalf("extractUrlo: %v", err)
	}
	if len(streams) != 1 {
		t.Fatalf("got %d streams, want 1: %+v", len(streams), streams)
	}
	want := s.URL + "/m/202612/abc.mov"
	if streams[0].URL != want {
		t.Errorf("stream URL = %q, want %q", streams[0].URL, want)
	}
	if streams[0].Kind != "direct" || streams[0].Label != "urlo" {
		t.Errorf("Kind/Label = %q/%q, want direct/urlo", streams[0].Kind, streams[0].Label)
	}
	joined := strings.Join(*calls, ", ")
	for _, want := range []string{"GET /kQIFpKG", "POST /api/age-gate", "GET /kQIFpKG"} {
		if !strings.Contains(joined, want) {
			t.Errorf("expected %q in call log: %s", want, joined)
		}
	}
}

// A page that already renders media (no age gate) is read without a POST.
func TestExtractUrloAlreadyUnlocked(t *testing.T) {
	mux := http.NewServeMux()
	var posts int
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			posts++
		}
		mux.ServeHTTP(w, r)
	}))
	defer s.Close()
	mux.HandleFunc("/open", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<video src="/m/202612/open.mp4"></video>`)
	})

	c, err := NewClient("", "", defaultUA, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	streams, err := extractUrlo(c, s.URL+"/open")
	if err != nil {
		t.Fatalf("extractUrlo: %v", err)
	}
	if len(streams) != 1 || streams[0].URL != s.URL+"/m/202612/open.mp4" {
		t.Fatalf("streams = %+v, want the open page's video", streams)
	}
	if posts != 0 {
		t.Errorf("posted the gate %d times on an already-unlocked page", posts)
	}
}

// The POST is answered {\"ok\":true} but the server withholds the ad cookie,
// so the re-fetch is still the gate page: that must be a clear error, not an
// empty result.
func TestExtractUrloStillGated(t *testing.T) {
	s, _ := urloTestServer(t, `<video src="/m/x.mp4"></video>`, false)
	defer s.Close()

	c, err := NewClient("", "", defaultUA, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_, err = extractUrlo(c, s.URL+"/kQIFpKG")
	if err == nil || !strings.Contains(err.Error(), "still age-gated") {
		t.Errorf("err = %v, want a still-age-gated error", err)
	}
}

// An image-only gallery has no videos: extractUrlo succeeds with an empty
// result and the cookie jar on the client lets the -images pass see the
// gallery pictures.
func TestExtractUrloImageGallery(t *testing.T) {
	content := `<html><body>` +
		`<figure><img src="https://media.urlo.cc/m/202612/a.jpg"></figure>` +
		`<figure><img src="https://media.urlo.cc/m/202612/b.jpg"></figure>` +
		`</body></html>`
	s, _ := urloTestServer(t, content, true)
	defer s.Close()

	c, err := NewClient("", "", defaultUA, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	streams, err := extractUrlo(c, s.URL+"/kQIFpKG")
	if err != nil {
		t.Fatalf("extractUrlo: %v", err)
	}
	if len(streams) != 0 {
		t.Fatalf("got %d video streams on an image gallery, want 0: %+v", len(streams), streams)
	}
	imgs, err := c.extractImages(s.URL + "/kQIFpKG")
	if err != nil {
		t.Fatalf("extractImages after unlock: %v", err)
	}
	if len(imgs) != 2 {
		t.Fatalf("got %d images after unlock, want 2", len(imgs))
	}
	if imgs[0].URL != "https://media.urlo.cc/m/202612/a.jpg" {
		t.Errorf("first image = %q", imgs[0].URL)
	}
}
