package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strings"
)

// TWGO (twgo.cc / twgocdn.cc) is a Taiwanese short-link host whose pages are
// password-locked by default:
//
//	GET  https://twgo.cc/<code>          (twgocdn.cc/t/<code> 302s here)
//	       → gate page: <form id="tw_pw_form"> with hidden code, pp_t, pp_n
//	         and a pp_a input carrying data-pp (the same FNV-style anti-bot
//	         hash as the ppt family, computed locally by computePpA), plus a
//	         plain name="password" text field.
//	POST https://twgo.cc/unlock.php  (code, pp_t, pp_n, pp_a, password)
//	       → JSON {"type":"SUCCESS","go":"https://twgocdn.cc/t/<code>?k=…"}
//	         or {"wrong":true,"text":"…"}.
//	GET  <go>
//	       → content page: <video><source src="https://i1.twgocdn.cc/…mov">
//	         (photo albums use <img src="https://iN.twgocdn.cc/…">).
//
// The go URL carries the unlock token in its k query parameter, so the media
// page cannot be reached from the original link; extractTwgo follows it and
// parses the returned HTML directly. The PHPSESSID the unlock sets is kept in
// a cookie jar in case the viewer page checks it.

var twgoTagSrcRe = regexp.MustCompile(`(?is)<(?:video|source|img)\b[^>]*?\bsrc\s*=\s*["']([^"']+)["']`)

// isTwgoURL reports whether raw is a TWGO page host. Media is served from
// i<N>.twgocdn.cc and the asset host is twgo.cc; only the exact page hosts
// (optionally www.) are unlock targets.
func isTwgoURL(raw string) bool {
	pu, err := url.Parse(raw)
	if err != nil || pu.Host == "" {
		return false
	}
	switch strings.ToLower(pu.Hostname()) {
	case "twgo.cc", "www.twgo.cc", "twgocdn.cc", "www.twgocdn.cc":
		return true
	}
	return false
}

// twgoGate is the set of hidden fields the unlock POST must echo back.
type twgoGate struct {
	code   string
	ppT    string
	ppN    string
	dataPP string
}

// parseTwgoGate reads the gate form's hidden inputs. It returns nil when the
// page is not password-locked (no pp_a seed or no code).
func parseTwgoGate(body []byte) *twgoGate {
	g := &twgoGate{}
	for _, tag := range inputTagRe.FindAllString(string(body), -1) {
		name, ok := inputAttr(tag, "name")
		if !ok || name == "" {
			continue
		}
		value, _ := inputAttr(tag, "value")
		switch name {
		case "code":
			if value != "" {
				g.code = value
			}
		case "pp_t":
			if value != "" {
				g.ppT = value
			}
		case "pp_n":
			if value != "" {
				g.ppN = value
			}
		case "pp_a":
			if v, ok := inputAttr(tag, "data-pp"); ok && v != "" {
				g.dataPP = v
			}
			if v, ok := inputAttr(tag, "data-pt"); ok && v != "" {
				g.ppT = v
			}
			if v, ok := inputAttr(tag, "data-pn"); ok && v != "" {
				g.ppN = v
			}
		}
	}
	if g.dataPP == "" || g.code == "" {
		return nil
	}
	return g
}

// twgoMedia collects video sources from an unlocked content page. Only media
// on the CDN subdomains (iN.twgocdn.cc) counts: twgo.cc itself carries news
// cover images and other assets that are not attachments.
func twgoMedia(pageURL string, body []byte) []Stream {
	base, err := url.Parse(pageURL)
	if err != nil {
		return nil
	}
	var streams []Stream
	seen := map[string]bool{}
	for _, m := range twgoTagSrcRe.FindAllSubmatch(body, -1) {
		abs := resolveURL(base, strings.TrimSpace(string(m[1])))
		if abs == "" || seen[abs] {
			continue
		}
		pu, err := url.Parse(abs)
		if err != nil {
			continue
		}
		host := strings.ToLower(pu.Hostname())
		if !strings.HasSuffix(host, ".twgocdn.cc") {
			continue
		}
		if !isMediaURL(abs) {
			continue
		}
		seen[abs] = true
		streams = append(streams, Stream{URL: abs, Kind: kindOf(abs), Label: "twgo"})
	}
	return streams
}

// twgoUnlockResponse is the JSON reply of POST /unlock.php.
type twgoUnlockResponse struct {
	Type  string `json:"type"`
	Go    string `json:"go"`
	Wrong bool   `json:"wrong"`
	Text  string `json:"text"`
}

// extractTwgo unlocks a twgo.cc / twgocdn.cc page and returns the video
// streams on the token-signed viewer page. A page that already exposes media
// (no gate form) is read directly without posting.
func extractTwgo(c *Client, pageURL, password string) ([]Stream, error) {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	c.http.Jar = jar

	body, final, err := c.GetBytesFinal(pageURL)
	if err != nil {
		return nil, fmt.Errorf("twgo page fetch: %w", err)
	}
	gate := parseTwgoGate(body)
	if gate == nil {
		streams := twgoMedia(final.String(), body)
		if len(streams) == 0 {
			return nil, fmt.Errorf("twgo: no media found on %s", pageURL)
		}
		return streams, nil
	}
	if password == "" {
		return nil, fmt.Errorf("password gate on %s: re-run with -pass <password>", pageURL)
	}

	form := url.Values{
		"code":     {gate.code},
		"pp_t":     {gate.ppT},
		"pp_n":     {gate.ppN},
		"pp_a":     {computePpA(gate.dataPP)},
		"password": {password},
	}
	origin := final.Scheme + "://" + final.Host
	req, err := http.NewRequest(http.MethodPost, origin+"/unlock.php", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	c.applyHeaders(req)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Referer", final.String())
	resp, err := c.do(req)
	if err != nil {
		return nil, fmt.Errorf("twgo unlock POST: %w", err)
	}
	defer func() { _ = resp.Body.Close() }() // body is read below
	data, err := readAllLimited(resp.Body, maxResponseBytes)
	if err != nil {
		return nil, fmt.Errorf("twgo unlock POST: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("twgo unlock POST: %s", resp.Status)
	}
	var out twgoUnlockResponse
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("twgo unlock: unexpected response (HTTP %s)", resp.Status)
	}
	if out.Wrong || out.Go == "" {
		msg := out.Text
		if msg == "" {
			msg = "wrong password?"
		}
		return nil, fmt.Errorf("twgo unlock: %s", msg)
	}

	// The viewer page is only reachable through the signed go URL; use it as
	// the Referer for any media host that checks it.
	c.referer = out.Go
	content, _, err := c.GetBytesFinal(out.Go)
	if err != nil {
		return nil, fmt.Errorf("twgo content fetch: %w", err)
	}
	if parseTwgoGate(content) != nil {
		return nil, fmt.Errorf("twgo: still password-gated after unlock on %s", pageURL)
	}
	streams := twgoMedia(out.Go, content)
	if len(streams) == 0 {
		return nil, fmt.Errorf("twgo: no media found after unlock on %s", pageURL)
	}
	return streams, nil
}
