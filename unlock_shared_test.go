package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// mediaTags returns <video>/<source>/<img> src values in document order and
// ignores any other tag or attribute.
func TestMediaTags(t *testing.T) {
	body := []byte(`<html><body>` +
		`<a href="/x.mp4">link</a>` +
		`<video controls src="/a.mp4"></video>` +
		`<source src='https://cdn.example/b.mov'>` +
		`<img alt="pic" src="c.jpg">` +
		`<div data-src="ignored.jpg"></div>` +
		`</body></html>`)
	got := mediaTags(body)
	want := []mediaTag{
		{tag: "video", src: "/a.mp4"},
		{tag: "source", src: "https://cdn.example/b.mov"},
		{tag: "img", src: "c.jpg"},
	}
	if len(got) != len(want) {
		t.Fatalf("mediaTags = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("mediaTags[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// postForm sends the encoded form with the client's headers plus per-call
// headers and returns non-2xx bodies for the caller's JSON error handling.
func TestPostForm(t *testing.T) {
	var seen http.Header
	var form url.Values
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.Header.Clone()
		if err := r.ParseForm(); err != nil {
			t.Errorf("parse form: %v", err)
		}
		form = r.PostForm
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, `{"wrong":true}`)
	}))
	defer s.Close()

	c, err := NewClient("", "https://ref.example/", "test-ua", 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	status, body, err := c.postForm(s.URL, url.Values{"code": {"abc"}, "password": {"1226"}}, map[string]string{
		"Accept":           "application/json",
		"X-Requested-With": "XMLHttpRequest",
	})
	if err != nil {
		t.Fatalf("postForm: %v", err)
	}
	if status != http.StatusForbidden {
		t.Errorf("status = %d, want 403", status)
	}
	if string(body) != `{"wrong":true}` {
		t.Errorf("body = %q, want the non-2xx JSON body", body)
	}
	if seen.Get("Content-Type") != "application/x-www-form-urlencoded" {
		t.Errorf("Content-Type = %q", seen.Get("Content-Type"))
	}
	if seen.Get("Accept") != "application/json" || seen.Get("X-Requested-With") != "XMLHttpRequest" {
		t.Errorf("extra headers missing: %v", seen)
	}
	if seen.Get("User-Agent") != "test-ua" || seen.Get("Referer") != "https://ref.example/" {
		t.Errorf("client headers missing: UA=%q Referer=%q", seen.Get("User-Agent"), seen.Get("Referer"))
	}
	if form.Get("code") != "abc" || form.Get("password") != "1226" {
		t.Errorf("form = %v", form)
	}
}

// newSession installs a cookie jar so cookies set by an unlock POST are sent
// on the following page fetch.
func TestNewSessionKeepsCookies(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/unlock":
			http.SetCookie(w, &http.Cookie{Name: "sid", Value: "ok", Path: "/"})
			fmt.Fprint(w, `{}`)
		case "/page":
			ck, err := r.Cookie("sid")
			if err != nil || ck.Value != "ok" {
				t.Errorf("page request missing session cookie: %v", err)
			}
			fmt.Fprint(w, "content")
		}
	}))
	defer s.Close()

	c, err := NewClient("", "", defaultUA, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if c.http.Jar != nil {
		t.Fatal("fresh client already has a cookie jar")
	}
	if err := c.newSession(); err != nil {
		t.Fatalf("newSession: %v", err)
	}
	if c.http.Jar == nil {
		t.Fatal("newSession did not install a jar")
	}
	if _, _, err := c.postForm(s.URL+"/unlock", url.Values{}, nil); err != nil {
		t.Fatalf("postForm: %v", err)
	}
	body, err := c.GetBytes(s.URL + "/page")
	if err != nil {
		t.Fatalf("GetBytes: %v", err)
	}
	if !strings.Contains(string(body), "content") {
		t.Errorf("body = %q, want content", body)
	}
}
