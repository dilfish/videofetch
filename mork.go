package main

import (
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

// mork.ro renders each media as
//
//	<source src="https://r2.mork.ro/media/private/<date>/<uuid>.mov?verify=<ts>-<hmac>"
//	        data-media-fallback data-media-idx="0" data-media-ttl="14212">
//
// That verify URL is bound to the browser session that loaded the page: a
// plain HTTP client (no cookies, no JS) gets 403 Forbidden on it. The page's
// own JS therefore has a documented fallback — re-render the page with ?mf=1
// and it emits a 10-minute R2 presigned S3 URL that needs no cookie at all:
//
//	GET https://mork.ro/<id>?mf=1&mr=403&mw=<ms>   Cookie: mork_mf3=1
//	 → <source src="https://<acct>.r2.cloudflarestorage.com/...
//	                ?X-Amz-Algorithm=...&X-Amz-Signature=..." >
//
// Extraction prefers the presigned URL and falls back to the verify one.

// morkFallbackMW is the "played for this many ms" value the page's JS sends
// with the fallback render. Any plausible number works; the server only logs
// it.
const morkFallbackMW = "1000"

var (
	morkSourceTagRe = regexp.MustCompile(`(?is)<source\b([^>]*)>`)
	morkAttrRe      = regexp.MustCompile(`(?is)([a-z0-9-]+)\s*=\s*"([^"]*)"`)
)

// morkMedia is one <source> entry of a mork page.
type morkMedia struct {
	idx int // data-media-idx, -1 when absent
	url string
}

// isMorkURL reports whether u is a page on mork.ro (any subdomain).
func isMorkURL(u string) bool {
	pu, err := url.Parse(u)
	if err != nil {
		return false
	}
	h := strings.ToLower(pu.Hostname())
	return h == "mork.ro" || strings.HasSuffix(h, ".mork.ro")
}

// morkSources parses every <source> tag carrying a media URL, in document
// order. The tag is emitted for both video and image media.
func morkSources(body []byte) []morkMedia {
	var out []morkMedia
	for _, m := range morkSourceTagRe.FindAllStringSubmatch(string(body), -1) {
		attrs := map[string]string{}
		for _, a := range morkAttrRe.FindAllStringSubmatch(m[1], -1) {
			attrs[strings.ToLower(a[1])] = html.UnescapeString(a[2])
		}
		src := strings.TrimSpace(attrs["src"])
		if src == "" || !isMediaURL(src) {
			continue
		}
		idx := -1
		if v, ok := attrs["data-media-idx"]; ok {
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
				idx = n
			}
		}
		out = append(out, morkMedia{idx: idx, url: src})
	}
	return out
}

// morkFallback asks the page to render the cookie-free presigned URLs.
func (c *Client) morkFallback(pageURL string) ([]morkMedia, error) {
	u, err := url.Parse(pageURL)
	if err != nil {
		return nil, err
	}
	q := u.Query()
	q.Set("mf", "1")
	q.Set("mr", "403")
	q.Set("mw", morkFallbackMW)
	u.RawQuery = q.Encode()

	body, err := c.getWithCookie(u.String(), "mork_mf3=1")
	if err != nil {
		return nil, fmt.Errorf("mork fallback render: %w", err)
	}
	var out []morkMedia
	for _, m := range morkSources(body) {
		if strings.Contains(m.url, "X-Amz-Signature=") {
			out = append(out, m)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("mork fallback render returned no signed media")
	}
	return out, nil
}

// extractMork returns the downloadable media of a mork.ro page: the presigned
// URLs from the fallback render when available, otherwise whatever the page
// itself listed.
func extractMork(c *Client, pageURL string) ([]Stream, error) {
	body, err := c.GetBytes(pageURL)
	if err != nil {
		return nil, fmt.Errorf("fetch %s: %w", pageURL, err)
	}
	chosen := morkSources(body)

	if signed, ferr := c.morkFallback(pageURL); ferr == nil {
		// Match by data-media-idx so a page with several media keeps its
		// order; fall back to plain positional order when the fallback
		// render omits the index.
		byIdx := map[int]morkMedia{}
		for _, m := range signed {
			byIdx[m.idx] = m
		}
		var ordered []morkMedia
		for _, m := range chosen {
			if got, ok := byIdx[m.idx]; ok && m.idx >= 0 {
				ordered = append(ordered, got)
				delete(byIdx, m.idx)
				continue
			}
			if len(byIdx) == 0 {
				ordered = append(ordered, m) // fallback had no usable match
			}
		}
		if len(ordered) == 0 {
			ordered = signed
		}
		chosen = ordered
	}

	if len(chosen) == 0 {
		return nil, fmt.Errorf("mork: no media found on %s", pageURL)
	}
	streams := make([]Stream, 0, len(chosen))
	for _, m := range chosen {
		streams = append(streams, Stream{URL: m.url, Kind: kindOf(m.url), Label: "mork"})
	}
	return dedupe(streams), nil
}
