package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestIsTwgoURL(t *testing.T) {
	cases := map[string]bool{
		"https://twgo.cc/iwCDXS":               true,
		"https://www.twgo.cc/iwCDXS":           true,
		"https://twgocdn.cc/t/CXbord":          true,
		"https://TWGO.CC/iwCDXS":               true,
		"https://i1.twgocdn.cc/20261226/a.mov": false,
		"https://evil.example/iwCDXS":          false,
		"https://twgo.cc.evil.com/iwCDXS":      false,
		"https://lurl.cc/iwCDXS":               false,
		"twgo.cc/iwCDXS":                       false,
	}
	for u, want := range cases {
		if got := isTwgoURL(u); got != want {
			t.Errorf("isTwgoURL(%q) = %v, want %v", u, got, want)
		}
	}
}

func TestParseTwgoGate(t *testing.T) {
	gate := `<form class="tw-form" id="tw_pw_form"><input type="hidden" name="code" value="iwCDXS">` +
		`<input type="hidden" name="pp_t" value="1798271793">` +
		`<input type="hidden" name="pp_n" value="d97cbf890edaf8ce">` +
		`<input type="hidden" name="pp_a" value="" data-pp="4d044cff58810eb6" data-pt="1798271793" data-pn="d97cbf890edaf8ce">` +
		`<input type="text" name="password" id="tw_pw" placeholder="輸入密碼"></form>`
	g := parseTwgoGate([]byte(gate))
	if g == nil {
		t.Fatal("parseTwgoGate returned nil for a gate form")
	}
	if g.code != "iwCDXS" || g.ppT != "1798271793" || g.ppN != "d97cbf890edaf8ce" || g.dataPP != "4d044cff58810eb6" {
		t.Errorf("parsed gate = %+v", g)
	}
	if g := parseTwgoGate([]byte(`<html><video src="https://i1.twgocdn.cc/a.mov"></video></html>`)); g != nil {
		t.Errorf("parseTwgoGate on an open page = %+v, want nil", g)
	}
}

// twgoTestServer mimics the TWGO flow: a gate page at /<code>, a JSON
// /unlock.php that hands back the token-signed viewer URL, and the content
// page only served when the token matches.
func twgoTestServer(t *testing.T, password string, wrong bool) (*httptest.Server, *[]string) {
	t.Helper()
	var calls []string
	var s *httptest.Server
	mux := http.NewServeMux()
	const seed = "b4d9700f49a6a958"
	gate := `<html><body><form id="tw_pw_form"><input type="hidden" name="code" value="CXbord">` +
		`<input type="hidden" name="pp_t" value="1798271793"><input type="hidden" name="pp_n" value="d97cbf890edaf8ce">` +
		`<input type="hidden" name="pp_a" value="" data-pp="` + seed + `" data-pt="1798271793" data-pn="d97cbf890edaf8ce">` +
		`<input type="text" name="password" id="tw_pw" value="" placeholder="輸入密碼"></form></body></html>`
	content := `<html><body><video class="video-js"><source src="https://i1.twgocdn.cc/20261226/abc.mov"></video></body></html>`
	s = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		mux.ServeHTTP(w, r)
	}))
	mux.HandleFunc("/CXbord", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, gate)
	})
	mux.HandleFunc("/unlock.php", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("unlock method = %s, want POST", r.Method)
		}
		if err := r.ParseForm(); err != nil {
			t.Errorf("parse form: %v", err)
		}
		for k, want := range map[string]string{
			"code":     "CXbord",
			"pp_t":     "1798271793",
			"pp_n":     "d97cbf890edaf8ce",
			"pp_a":     computePpA(seed),
			"password": password,
		} {
			if got := r.Form.Get(k); got != want {
				t.Errorf("form %s = %q, want %q", k, got, want)
			}
		}
		if !strings.Contains(r.Header.Get("Referer"), "/CXbord") {
			t.Errorf("Referer = %q, want the gate page URL", r.Header.Get("Referer"))
		}
		if r.Header.Get("Accept") != "application/json" {
			t.Errorf("Accept = %q, want application/json", r.Header.Get("Accept"))
		}
		w.Header().Set("Content-Type", "application/json")
		if wrong {
			fmt.Fprint(w, `{"wrong":true,"text":"密碼錯誤"}`)
			return
		}
		fmt.Fprintf(w, `{"type":"SUCCESS","go":%q}`, s.URL+"/t/CXbord?k=tok")
	})
	mux.HandleFunc("/t/CXbord", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("k") != "tok" {
			fmt.Fprint(w, gate)
			return
		}
		fmt.Fprint(w, content)
	})
	return s, &calls
}

func TestExtractTwgoFlow(t *testing.T) {
	s, calls := twgoTestServer(t, "1226", false)
	defer s.Close()

	c, err := NewClient("", "", defaultUA, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	streams, err := extractTwgo(c, s.URL+"/CXbord", "1226")
	if err != nil {
		t.Fatalf("extractTwgo: %v", err)
	}
	if len(streams) != 1 {
		t.Fatalf("got %d streams, want 1: %+v", len(streams), streams)
	}
	if streams[0].URL != "https://i1.twgocdn.cc/20261226/abc.mov" {
		t.Errorf("stream URL = %q", streams[0].URL)
	}
	if streams[0].Kind != "direct" || streams[0].Label != "twgo" {
		t.Errorf("Kind/Label = %q/%q, want direct/twgo", streams[0].Kind, streams[0].Label)
	}
	joined := strings.Join(*calls, ", ")
	for _, want := range []string{"GET /CXbord", "POST /unlock.php", "GET /t/CXbord"} {
		if !strings.Contains(joined, want) {
			t.Errorf("expected %q in call log: %s", want, joined)
		}
	}
}

func TestExtractTwgoWrongPassword(t *testing.T) {
	s, _ := twgoTestServer(t, "0000", true)
	defer s.Close()

	c, err := NewClient("", "", defaultUA, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_, err = extractTwgo(c, s.URL+"/CXbord", "0000")
	if err == nil || !strings.Contains(err.Error(), "密碼錯誤") {
		t.Errorf("err = %v, want the site's wrong-password text", err)
	}
}

func TestExtractTwgoNeedsPassword(t *testing.T) {
	s, _ := twgoTestServer(t, "1226", false)
	defer s.Close()

	c, err := NewClient("", "", defaultUA, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_, err = extractTwgo(c, s.URL+"/CXbord", "")
	if err == nil || !strings.Contains(err.Error(), "-pass") {
		t.Errorf("err = %v, want a re-run with -pass message", err)
	}
}

// A page that already renders media (no gate form) is read without a POST.
func TestExtractTwgoAlreadyOpen(t *testing.T) {
	var posts int
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			posts++
		}
		fmt.Fprint(w, `<video><source src="https://i1.twgocdn.cc/20261226/open.mp4"></video>`)
	}))
	defer s.Close()

	c, err := NewClient("", "", defaultUA, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	streams, err := extractTwgo(c, s.URL+"/open", "")
	if err != nil {
		t.Fatalf("extractTwgo: %v", err)
	}
	if len(streams) != 1 || streams[0].URL != "https://i1.twgocdn.cc/20261226/open.mp4" {
		t.Fatalf("streams = %+v, want the open page's video", streams)
	}
	if posts != 0 {
		t.Errorf("posted the gate %d times on an already-open page", posts)
	}
}
