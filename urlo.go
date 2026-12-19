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

// urlo.cc (Urlo 縮網址) is an adult short-link host with a server-side
// age gate in front of every media page:
//
//	GET  https://urlo.cc/<code>
//	       → age-gate page: no media markup at all, just
//	         <form method="post" action="/api/age-gate"><input name="next" value="/<code>">
//	         and a small script that shows an ad modal and then does
//	         fetch("/api/age-gate", {method:"POST", body: FormData(form) + opened=1 + ajax=1})
//	POST https://urlo.cc/api/age-gate   next=/<code>&opened=1&ajax=1
//	       → {"ok":true} + Set-Cookie: urlo_age_ok=1 and
//         urlo_ad_seq=1.<ts>.<hex> (both HttpOnly)
//	GET  https://urlo.cc/<code>  (with those cookies)
//	       → content page: <video src="https://media.urlo.cc/...mov"> or
//	         <img src="https://media.urlo.cc/...jpg"> gallery
//
// The ad-sequence cookie is only issued when the POST looks like the page's
// own fetch (Origin / X-Requested-With: XMLHttpRequest / page Referer): a
// bare form POST still answers {"ok":true} and sets urlo_age_ok, but without
// urlo_ad_seq the page stays gated. Media on media.urlo.cc is served without
// cookies or Referer checks, so the saved URL downloads as-is.

// urloHostSuffix is a var so tests can reason about the host check without
// hitting the network.
var urloHostSuffix = "urlo.cc"

var (
	urloGateFormRe = regexp.MustCompile(`(?is)<form\b[^>]*action\s*=\s*"[^"]*api/age-gate[^"]*"[^>]*>(.*?)</form>`)
	urloTagSrcRe   = regexp.MustCompile(`(?is)<(video|source|img)\b[^>]*?\bsrc\s*=\s*"([^"]+)"`)
	urloTagSrcAlt  = regexp.MustCompile(`(?is)<(video|source|img)\b[^>]*?\bsrc\s*=\s*'([^']+)'`)
)

// isUrloURL reports whether raw is a urlo.cc page. The media host
// (media.urlo.cc) serves bare files and is not a page to unlock.
func isUrloURL(raw string) bool {
	if urloHostSuffix == "" {
		return false
	}
	pu, err := url.Parse(raw)
	if err != nil || pu.Host == "" {
		return false
	}
	host := strings.ToLower(pu.Hostname())
	if host == "media."+urloHostSuffix {
		return false
	}
	return host == urloHostSuffix || strings.HasSuffix(host, "."+urloHostSuffix)
}

// urloCode returns the short code from the gate page: the hidden `next`
// input's value ("/<code>") when present, otherwise the first path segment.
// Static assets (favicon.ico, og.jpg) are never codes; the gate check runs
// before this is used, so a dotted asset path only shows up on non-gate pages.
func urloCode(body []byte, path string) string {
	if m := urloGateFormRe.FindSubmatch(body); m != nil {
		for _, tag := range inputTagRe.FindAllString(string(m[1]), -1) {
			if name, ok := inputAttr(tag, "name"); ok && name == "next" {
				if v, ok := inputAttr(tag, "value"); ok {
					if c := strings.Trim(strings.TrimSpace(v), "/"); c != "" && !strings.Contains(c, "/") {
						return c
					}
				}
			}
		}
	}
	for _, seg := range strings.Split(path, "/") {
		if seg == "" {
			continue
		}
		if strings.Contains(seg, ".") {
			return ""
		}
		return seg
	}
	return ""
}

// urloMedia collects the media exposed by an unlocked content page. Unlike
// the generic extractor it keeps both the video and the image gallery in
// document order; the caller decides whether image-only pages count as a
// successful unlock.
func urloMedia(pageURL string, body []byte) []Stream {
	base, err := url.Parse(pageURL)
	if err != nil {
		return nil
	}
	var streams []Stream
	seen := map[string]bool{}
	add := func(tag, raw string) {
		abs := resolveURL(base, strings.TrimSpace(raw))
		if abs == "" || seen[abs] {
			return
		}
		if strings.EqualFold(tag, "img") {
			if !isImageURL(abs) {
				return
			}
			seen[abs] = true
			streams = append(streams, Stream{URL: abs, Kind: "image", Label: "urlo-image"})
			return
		}
		if !isMediaURL(abs) {
			return
		}
		seen[abs] = true
		streams = append(streams, Stream{URL: abs, Kind: kindOf(abs), Label: "urlo"})
	}
	for _, re := range []*regexp.Regexp{urloTagSrcRe, urloTagSrcAlt} {
		for _, m := range re.FindAllSubmatch(body, -1) {
			add(string(m[1]), string(m[2]))
		}
	}
	return streams
}

// urloPassGate posts the age-gate + ad-unlock form the way the page's own
// script does. The jar already attached to the client stores the cookies.
func (c *Client) urloPassGate(final *url.URL, code string) error {
	origin := final.Scheme + "://" + final.Host
	form := url.Values{
		"next":   {"/" + code},
		"opened": {"1"},
		"ajax":   {"1"},
	}
	req, err := http.NewRequest(http.MethodPost, origin+"/api/age-gate", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	c.applyHeaders(req)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", origin)
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Referer", final.String())
	resp, err := c.do(req)
	if err != nil {
		return fmt.Errorf("urlo age-gate POST: %w", err)
	}
	defer func() { _ = resp.Body.Close() }() // body is read below; close error cannot be acted on
	data, err := readAllLimited(resp.Body, maxResponseBytes)
	if err != nil {
		return fmt.Errorf("urlo age-gate POST: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("urlo age-gate POST: %s", resp.Status)
	}
	var out struct {
		OK bool `json:"ok"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return fmt.Errorf("urlo age-gate: unexpected reply (HTTP %s)", resp.Status)
	}
	if !out.OK {
		return fmt.Errorf("urlo age-gate rejected the unlock")
	}
	return nil
}

// extractUrlo unlocks a urlo.cc age-gate page and returns the video streams
// on the content page. An image-only gallery legitimately has no videos, so
// that case succeeds with an empty result and lets the -images pass read the
// pictures through the cookie jar this unlock left on the client. A page that
// already serves media is read directly without posting the gate.
func extractUrlo(c *Client, pageURL string) ([]Stream, error) {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	c.http.Jar = jar

	body, final, err := c.GetBytesFinal(pageURL)
	if err != nil {
		return nil, fmt.Errorf("urlo page fetch: %w", err)
	}
	if strings.Contains(string(body), "api/age-gate") {
		code := urloCode(body, final.Path)
		if code == "" {
			return nil, fmt.Errorf("urlo: no short code in %s", pageURL)
		}
		if err := c.urloPassGate(final, code); err != nil {
			return nil, err
		}
		body, final, err = c.GetBytesFinal(pageURL)
		if err != nil {
			return nil, fmt.Errorf("urlo content fetch: %w", err)
		}
		if strings.Contains(string(body), "api/age-gate") {
			return nil, fmt.Errorf("urlo: still age-gated after unlock on %s", pageURL)
		}
	}
	all := urloMedia(final.String(), body)
	if len(all) == 0 {
		return nil, fmt.Errorf("urlo: no media found on %s", pageURL)
	}
	var videos []Stream
	for _, s := range all {
		if s.Kind != "image" {
			videos = append(videos, s)
		}
	}
	return videos, nil
}
