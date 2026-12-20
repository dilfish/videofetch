package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// isLoadtwURL matches load.tw and its page subdomains only; the media hosts
// serve bare files and must not be treated as a page to unlock.
func TestIsLoadtwURL(t *testing.T) {
	cases := map[string]bool{
		"https://load.tw/kcz9IR":                    true,
		"https://www.load.tw/kcz9IR":                true,
		"https://LOAD.TW/kcz9IR":                    true,
		"https://storep.load.tw/u/2026/12/19/a.mp4": false,
		"https://store.load.tw/u/a.jpg":             false,
		"https://evil.example/kcz9IR":               false,
		"https://load.tw.evil.com/x":                false,
		"load.tw/kcz9IR":                            false,
		"https://urlo.cc/kcz9IR":                    false,
	}
	for u, want := range cases {
		if got := isLoadtwURL(u); got != want {
			t.Errorf("isLoadtwURL(%q) = %v, want %v", u, got, want)
		}
	}
}

// loadtwMedia reads only the media-stack container: content image + video,
// never the house-ad banner or site chrome elsewhere on the page.
func TestLoadtwMediaOnlyStack(t *testing.T) {
	page := `<!DOCTYPE html><html><body>
<header><img src="https://storep.load.tw/assets/logo.png"></header>
<div class="media-stack no-download" oncontextmenu="return false;">
  <div class="m"><img src="https://storep.load.tw/u/2026/12/19/abc.jpg" width="4096" height="2304"></div>
  <div class="m"><video src="https://storep.load.tw/u/2026/12/19/vid.mp4"
       poster="https://storep.load.tw/u/2026/12/19/p.webp" controls></video></div>
</div>
<p class="no-download-notice">🔒 本頁媒體已停用右鍵與拖曳下載</p>
<aside class="house-ad"><img src="https://storep.load.tw/ads/2026/12/ad.webp"></aside>
</body></html>`
	base := "https://load.tw/kcz9IR"
	withImgs := loadtwMedia(base, []byte(page), true)
	if len(withImgs) != 2 {
		t.Fatalf("got %d streams, want 2: %+v", len(withImgs), withImgs)
	}
	if withImgs[0].URL != "https://storep.load.tw/u/2026/12/19/abc.jpg" || withImgs[0].Kind != "image" || withImgs[0].Label != "loadtw-image" {
		t.Errorf("image stream = %+v", withImgs[0])
	}
	if withImgs[1].URL != "https://storep.load.tw/u/2026/12/19/vid.mp4" || withImgs[1].Kind != "direct" || withImgs[1].Label != "loadtw" {
		t.Errorf("video stream = %+v", withImgs[1])
	}
	for _, s := range withImgs {
		if strings.Contains(s.URL, "/ads/") || strings.Contains(s.URL, "logo") {
			t.Errorf("picked up chrome/ad image: %s", s.URL)
		}
	}
	noImgs := loadtwMedia(base, []byte(page), false)
	if len(noImgs) != 1 || noImgs[0].Kind != "direct" {
		t.Fatalf("without images got %+v, want only the video", noImgs)
	}
}

// loadtwTestServer mimics the gate chain: age confirmation form first, then
// the password form when needPassword is set, then the content page. The
// POSTs must carry the session cookie set by the previous step and the
// page's _csrf token.
func loadtwTestServer(t *testing.T, content string, needPassword bool) (*httptest.Server, *[]string) {
	t.Helper()
	const csrf = "csrf-token-1"
	var calls []string
	gate := func(body string) string {
		return `<!DOCTYPE html><html><body>` + body + `</body></html>`
	}
	ageForm := gate(`<form method="post"><input type="hidden" name="_csrf" value="` + csrf + `">` +
		`<input type="hidden" name="_confirm_adult" value="1"><button type="submit">我已年滿 18 歲</button></form>`)
	pwForm := gate(`<div class="form-card pw-card"><form method="post"><input type="hidden" name="_csrf" value="` + csrf + `">` +
		`<input type="text" name="password" id="viewPwInput"><button type="submit">解鎖</button></form></div>`)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		adult, errAdult := r.Cookie("lt_adult")
		ok, errOK := r.Cookie("lt_ok")
		unlocked := errAdult == nil && adult.Value == "1" && (!needPassword || (errOK == nil && ok.Value == "1"))
		switch r.Method {
		case http.MethodGet:
			if unlocked {
				fmt.Fprint(w, content)
				return
			}
			if errAdult != nil || adult.Value != "1" {
				fmt.Fprint(w, ageForm)
				return
			}
			fmt.Fprint(w, pwForm)
		case http.MethodPost:
			if err := r.ParseForm(); err != nil {
				t.Errorf("parse form: %v", err)
			}
			if got := r.Form.Get("_csrf"); got != csrf {
				t.Errorf("_csrf = %q, want %q", got, csrf)
			}
			if got := r.Form.Get("_confirm_adult"); got == "1" {
				http.SetCookie(w, &http.Cookie{Name: "lt_adult", Value: "1", Path: "/", HttpOnly: true})
				http.Redirect(w, r, r.URL.Path, http.StatusFound)
				return
			}
			if pw := r.Form.Get("password"); pw != "" {
				if pw != "1219" {
					// rejected: answer with the password form again
					fmt.Fprint(w, pwForm)
					return
				}
				http.SetCookie(w, &http.Cookie{Name: "lt_ok", Value: "1", Path: "/", HttpOnly: true})
				http.Redirect(w, r, r.URL.Path, http.StatusFound)
				return
			}
			t.Errorf("unexpected POST form: %v", r.Form)
		default:
			t.Errorf("unexpected method %s", r.Method)
		}
	}))
	return s, &calls
}

const loadtwTestContent = `<!DOCTYPE html><html><body>
<main><section class="file-view">
<div class="media-stack no-download" oncontextmenu="return false;">
  <div class="m"><img src="https://storep.load.tw/u/2026/12/19/abc.jpg" width="4096" height="2304"></div>
  <div class="m"><video src="https://storep.load.tw/u/2026/12/19/vid.mp4" poster="https://storep.load.tw/u/2026/12/19/p.webp" controls></video></div>
</div>
<p class="no-download-notice">🔒 本頁媒體已停用右鍵與拖曳下載</p>
</section></main>
<aside class="house-ad"><img src="https://storep.load.tw/ads/2026/12/ad.webp"></aside>
</body></html>`

// Happy path: age form → POST → password form → POST → content page with
// the content image and video, no ad banner.
func TestExtractLoadtwFlow(t *testing.T) {
	s, calls := loadtwTestServer(t, loadtwTestContent, true)
	defer s.Close()

	c, err := NewClient("", "", defaultUA, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	streams, err := extractLoadtw(c, s.URL+"/kcz9IR", "1219", true)
	if err != nil {
		t.Fatalf("extractLoadtw: %v", err)
	}
	if len(streams) != 2 {
		t.Fatalf("got %d streams, want 2: %+v", len(streams), streams)
	}
	if streams[0].URL != "https://storep.load.tw/u/2026/12/19/abc.jpg" || streams[0].Kind != "image" {
		t.Errorf("first stream = %+v, want the content image", streams[0])
	}
	if streams[1].URL != "https://storep.load.tw/u/2026/12/19/vid.mp4" || streams[1].Kind != "direct" {
		t.Errorf("second stream = %+v, want the content video", streams[1])
	}
	joined := strings.Join(*calls, ", ")
	if got := strings.Count(joined, "POST /kcz9IR"); got != 2 {
		t.Errorf("expected 2 gate POSTs, got %d: %s", got, joined)
	}
	if !strings.Contains(joined, "GET /kcz9IR") {
		t.Errorf("expected page GETs in call log: %s", joined)
	}
}

// A share with no password: the age form is posted, the password form is
// never shown, and the content page is read with an empty password.
func TestExtractLoadtwAgeOnly(t *testing.T) {
	s, _ := loadtwTestServer(t, loadtwTestContent, false)
	defer s.Close()

	c, err := NewClient("", "", defaultUA, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	streams, err := extractLoadtw(c, s.URL+"/kcz9IR", "", true)
	if err != nil {
		t.Fatalf("extractLoadtw: %v", err)
	}
	if len(streams) != 2 {
		t.Fatalf("got %d streams, want 2: %+v", len(streams), streams)
	}
}

// A protected share with no -pass given fails with a clear hint instead of
// posting an empty password.
func TestExtractLoadtwNeedsPassword(t *testing.T) {
	s, calls := loadtwTestServer(t, loadtwTestContent, true)
	defer s.Close()

	c, err := NewClient("", "", defaultUA, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_, err = extractLoadtw(c, s.URL+"/kcz9IR", "", true)
	if err == nil || !strings.Contains(err.Error(), "-pass") {
		t.Errorf("err = %v, want a -pass hint", err)
	}
	joined := strings.Join(*calls, ", ")
	if got := strings.Count(joined, "POST /kcz9IR"); got != 1 {
		t.Errorf("expected only the age POST, got %d: %s", got, joined)
	}
}

// A wrong password leaves the password form in place: report it as wrong
// password rather than an empty result.
func TestExtractLoadtwWrongPassword(t *testing.T) {
	s, _ := loadtwTestServer(t, loadtwTestContent, true)
	defer s.Close()

	c, err := NewClient("", "", defaultUA, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_, err = extractLoadtw(c, s.URL+"/kcz9IR", "0000", true)
	if err == nil || !strings.Contains(err.Error(), "wrong password") {
		t.Errorf("err = %v, want a wrong-password error", err)
	}
}

// An already-open content page is read without any POST.
func TestExtractLoadtwAlreadyOpen(t *testing.T) {
	var posts int
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			posts++
		}
		fmt.Fprint(w, loadtwTestContent)
	}))
	defer s.Close()

	c, err := NewClient("", "", defaultUA, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	streams, err := extractLoadtw(c, s.URL+"/open", "", true)
	if err != nil {
		t.Fatalf("extractLoadtw: %v", err)
	}
	if len(streams) != 2 {
		t.Fatalf("got %d streams, want 2: %+v", len(streams), streams)
	}
	if posts != 0 {
		t.Errorf("posted %d times on an already-open page", posts)
	}
}

// A content page without a media-stack is an error, not an empty success.
func TestExtractLoadtwNoMedia(t *testing.T) {
	s, _ := loadtwTestServer(t, `<html><body><p>empty</p></body></html>`, false)
	defer s.Close()

	c, err := NewClient("", "", defaultUA, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_, err = extractLoadtw(c, s.URL+"/kcz9IR", "", true)
	if err == nil || !strings.Contains(err.Error(), "no media found") {
		t.Errorf("err = %v, want no-media error", err)
	}
}
