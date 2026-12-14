package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// liurl.cc (LiURL) is a short-link host for videos and photo albums — a
// *different* gate from the lurl.cc/myppt.cc ppt family, even though the
// domain names look alike:
//
//	GET  https://liurl.cc/<code>          password page: <form id="unlockForm">,
//	                                      inline JS `const CODE = "<code>"` and
//	                                      `const REQUIRE_PASSWORD = true`
//	POST https://liurl.cc/api/unlock/<code>
//	     {"password": "<pw>"}             → 200 {"ok":true,"redirect_url":"/v/<code>?t=<token>"}
//	                                      → 401 {"error":"密碼錯誤，請再試一次"}
//	GET  /v/<code>?t=<token>              content page: <video src="/media/<code>?t=<token>">
//	GET  /media/<code>?t=<token>          → 302 to a presigned Cloudflare R2 object
//	                                      (.mov/.mp4/.jpeg; the token is the only
//	                                      credential — no cookie, no Referer check,
//	                                      ~1h validity)
//
// The token is what authenticates both the content page and the media URL:
// /v/<code> without a valid `t` bounces back to the gate, and /media/ answers
// 403 for a stale one. A wrong password is answered with a real 401 error, so
// unlike lurl.cc there is no "SUCCESS but empty" ambiguity.

// liurlHostSuffix is the production host; a var so tests can reason about the
// host check without hitting the network.
var liurlHostSuffix = "liurl.cc"

var (
	liurlCodeRe        = regexp.MustCompile(`(?i)\bconst\s+CODE\s*=\s*"([^"]{1,64})"`)
	liurlRequirePwRe   = regexp.MustCompile(`(?i)\bREQUIRE_PASSWORD\s*=\s*(true|false)`)
	liurlTagSrcRe      = regexp.MustCompile(`(?is)<(video|source|img)\b[^>]*?\bsrc\s*=\s*"([^"]+)"`)
	liurlTagSrcAltRe   = regexp.MustCompile(`(?is)<(video|source|img)\b[^>]*?\bsrc\s*=\s*'([^']+)'`)
	liurlQuotedMediaRe = regexp.MustCompile(`["']((?:https?:)?/[^"'\s]+\.(?:m3u8|mp4|webm|mov)(?:\?[^"'\s]*)?)["']`)
)

// liurlUnlock is the reply of /api/unlock/<code>. ad_url is a sponsorship link
// the browser opens in a second tab; nothing to do with the media.
type liurlUnlock struct {
	OK          bool   `json:"ok"`
	RedirectURL string `json:"redirect_url"`
	AdURL       string `json:"ad_url"`
	Error       string `json:"error"`
}

// isLiurlURL reports whether raw is a liurl.cc page (host or a subdomain).
func isLiurlURL(raw string) bool {
	if liurlHostSuffix == "" {
		return false
	}
	pu, err := url.Parse(raw)
	if err != nil || pu.Host == "" {
		return false
	}
	host := strings.ToLower(pu.Hostname())
	return host == liurlHostSuffix || strings.HasSuffix(host, "."+liurlHostSuffix)
}

// liurlCode returns the short code from a liurl path: /<code>, /v/<code> or
// /i/<code>. Static assets (favicon.png, og-image.png) are not codes.
func liurlCode(path string) string {
	var segs []string
	for _, s := range strings.Split(path, "/") {
		if s != "" {
			segs = append(segs, s)
		}
	}
	switch {
	case len(segs) == 0:
		return ""
	case segs[0] == "v" || segs[0] == "i":
		if len(segs) >= 2 {
			return segs[1]
		}
		return ""
	case len(segs) == 1:
		if strings.Contains(segs[0], ".") {
			return ""
		}
		return segs[0]
	}
	return ""
}

// liurlRequiresPassword reports whether the gate page demands a password
// (REQUIRE_PASSWORD = false pages still post an empty password to unlock).
func liurlRequiresPassword(body []byte) bool {
	m := liurlRequirePwRe.FindSubmatch(body)
	if m == nil {
		return true
	}
	return !strings.EqualFold(string(m[1]), "false")
}

// liurlPageCode prefers the code embedded in the gate page's JS, falling back
// to the path segment.
func liurlPageCode(body []byte, path string) string {
	if m := liurlCodeRe.FindSubmatch(body); m != nil {
		return string(m[1])
	}
	return liurlCode(path)
}

// liurlMedia collects the media a content page exposes. Unlike the generic
// extractor it keeps extension-less URLs: liurl serves everything through
// /media/<code>?t=<token>, and the extension only shows up after the 302 to
// the object store.
func liurlMedia(c *Client, pageURL string, body []byte) []Stream {
	base, err := url.Parse(pageURL)
	if err != nil {
		return nil
	}
	var streams []Stream
	seen := map[string]bool{}
	add := func(raw string, s Stream) {
		abs := resolveURL(base, strings.TrimSpace(raw))
		if abs == "" || seen[abs] {
			return
		}
		if !strings.Contains(abs, "/media/") && !isMediaURL(abs) {
			return
		}
		s.URL = abs
		streams = append(streams, s)
	}

	for _, re := range []*regexp.Regexp{liurlTagSrcRe, liurlTagSrcAltRe} {
		for _, m := range re.FindAllSubmatch(body, -1) {
			tag := strings.ToLower(string(m[1]))
			src := string(m[2])
			switch tag {
			case "img":
				add(src, Stream{Kind: "image", Label: "liurl-image"})
			default:
				add(src, Stream{Kind: kindOf(src), Label: "liurl"})
			}
		}
	}
	// Quoted absolute/relative URLs that carry a media extension (a large
	// upload may publish a playlist instead of the /media/ hop).
	for _, m := range liurlQuotedMediaRe.FindAllSubmatch(body, -1) {
		src := string(m[1])
		add(src, Stream{Kind: kindOf(src), Label: "liurl"})
	}

	for i := range streams {
		if strings.HasPrefix(urlExt(streams[i].URL), ".m3u8") || streams[i].Kind == "hls" {
			streams[i].Kind = "hls"
		}
	}
	// The /media/ hop is a presigned R2 object with the real extension
	// (.mov, .mp4, .jpeg). Resolving it once up front keeps the saved file's
	// name honest — otherwise every liurl download would be a .mp4 by
	// default even when the container is QuickTime.
	for i := range streams {
		if strings.Contains(streams[i].URL, "/media/") {
			streams[i].URL, streams[i].Size = liurlResolveObject(c, streams[i].URL)
		}
	}
	return dedupe(streams)
}

// liurlResolveObject follows the /media/<code>?t= hop and returns the URL of
// the object-store object behind it plus its size. The body is closed unread:
// only the location is wanted, and the token stays fresh for the real
// download. A presigned GET URL cannot be probed with HEAD (SigV4 signs the
// method), which is why the size is captured here instead.
func liurlResolveObject(c *Client, mediaURL string) (string, int64) {
	resp, err := c.Get(mediaURL)
	if err != nil {
		return mediaURL, 0
	}
	defer func() { _ = resp.Body.Close() }() // body is intentionally unread; no close error can be acted on
	if resp.Request == nil || resp.Request.URL == nil {
		return mediaURL, 0
	}
	final := resp.Request.URL.String()
	if final == "" {
		return mediaURL, 0
	}
	return final, resp.ContentLength
}

// extractLiurl unlocks a liurl.cc link and returns the media behind it. When
// the URL already carries a valid token (/v/<code>?t=…) the page is read as
// is; otherwise the code is unlocked through /api/unlock.
func extractLiurl(c *Client, pageURL, password string) ([]Stream, error) {
	body, final, err := c.GetBytesFinal(pageURL)
	if err != nil {
		return nil, fmt.Errorf("liurl page fetch: %w", err)
	}
	if s := liurlMedia(c, final.String(), body); len(s) > 0 {
		return s, nil
	}
	if !strings.Contains(string(body), "api/unlock") && liurlCodeRe.FindSubmatch(body) == nil {
		return nil, fmt.Errorf("%s is neither a liurl password page nor a content page", pageURL)
	}

	code := liurlPageCode(body, final.Path)
	if code == "" {
		return nil, fmt.Errorf("liurl: no short code in %s", pageURL)
	}
	if password == "" && liurlRequiresPassword(body) {
		return nil, fmt.Errorf("liurl password gate on %s: re-run with -pass <password>", pageURL)
	}

	origin := final.Scheme + "://" + final.Host
	payload, _ := json.Marshal(map[string]string{"password": password})
	var out liurlUnlock
	if err := c.PostJSON(origin+"/api/unlock/"+url.PathEscape(code), payload, &out); err != nil {
		return nil, fmt.Errorf("liurl unlock: %w", err)
	}
	if !out.OK || out.RedirectURL == "" {
		msg := out.Error
		if msg == "" {
			msg = "wrong password?"
		}
		return nil, fmt.Errorf("liurl: %s", msg)
	}

	content := resolveURL(final, out.RedirectURL)
	page, _, err := c.GetBytesFinal(content)
	if err != nil {
		return nil, fmt.Errorf("liurl content fetch: %w", err)
	}
	streams := liurlMedia(c, content, page)
	if len(streams) == 0 {
		return nil, fmt.Errorf("liurl: password accepted but %s exposes no media", content)
	}
	return streams, nil
}
