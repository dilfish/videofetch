package main

import (
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strings"
)

// load.tw is a short-link host for images and videos. A share link can sit
// behind two server-side forms, each a plain POST back to the same URL with
// the session cookie and a hidden _csrf token:
//
//	GET  https://load.tw/<code>
//	       → 18+ confirmation page (<input name="_confirm_adult">), or the
//	         password page (<input name="password">), or the content page
//	POST https://load.tw/<code>  _csrf=…&_confirm_adult=1
//	       → 302 back to /<code> with the age cookie set
//	POST https://load.tw/<code>  _csrf=…&password=<pw>
//	       → 302 back to /<code> with the unlock cookie set
//	GET  https://load.tw/<code>  (with those cookies)
//	       → content page: <div class="media-stack"> holding <img> and
//	         <video src="https://storep.load.tw/u/…"> elements
//
// The rest of the page carries the site's own chrome (logo, house-ad banner,
// blog covers) as off-host images too, so the extractor reads only the
// media-stack container instead of running the generic image pass.

// loadtwHostSuffix is a var so tests can reason about the host check without
// hitting the network.
var loadtwHostSuffix = "load.tw"

var (
	loadtwMediaStackRe = regexp.MustCompile(`(?is)class\s*=\s*"[^"]*\bmedia-stack\b[^"]*"[^>]*>(.*)`)
	loadtwTagRe        = regexp.MustCompile(`(?is)<(img|video|source)\b[^>]*>`)
)

// isLoadtwURL reports whether raw is a load.tw share page. The media hosts
// (storep.load.tw, store.load.tw) serve bare files and are not pages to
// unlock.
func isLoadtwURL(raw string) bool {
	if loadtwHostSuffix == "" {
		return false
	}
	pu, err := url.Parse(raw)
	if err != nil || pu.Host == "" {
		return false
	}
	host := strings.ToLower(pu.Hostname())
	if host == "storep."+loadtwHostSuffix || host == "store."+loadtwHostSuffix {
		return false
	}
	return host == loadtwHostSuffix || strings.HasSuffix(host, "."+loadtwHostSuffix)
}

// loadtwInputValue returns the value of the first <input> with the given
// name, or "" when the page has no such input.
func loadtwInputValue(body []byte, name string) string {
	for _, tag := range inputTagRe.FindAllString(string(body), -1) {
		if n, ok := inputAttr(tag, "name"); ok && n == name {
			if v, ok := inputAttr(tag, "value"); ok {
				return v
			}
			return ""
		}
	}
	return ""
}

// loadtwHasInput reports whether the page carries an <input> with that name.
func loadtwHasInput(body []byte, name string) bool {
	for _, tag := range inputTagRe.FindAllString(string(body), -1) {
		if n, ok := inputAttr(tag, "name"); ok && n == name {
			return true
		}
	}
	return false
}

// loadtwAgeGate reports whether the page is the 18+ confirmation form.
func loadtwAgeGate(body []byte) bool {
	return loadtwHasInput(body, "_confirm_adult")
}

// loadtwPasswordGate reports whether the page is the password form. The
// content page never carries one, so its presence after a POST means the
// password was rejected.
func loadtwPasswordGate(body []byte) bool {
	for _, m := range formBlockRe.FindAllSubmatch(body, -1) {
		for _, tag := range inputTagRe.FindAllString(string(m[1]), -1) {
			if n, ok := inputAttr(tag, "name"); ok && n == "password" {
				return true
			}
		}
	}
	return false
}

// loadtwTagAttr extracts one attribute from an HTML tag. The leading
// whitespace guard keeps "src" from matching inside "data-src" or "poster".
func loadtwTagAttr(tag, attr string) string {
	re := regexp.MustCompile(`(?i)(?:^|\s)` + regexp.QuoteMeta(attr) + `\s*=\s*(?:"([^"]*)"|'([^']*)')`)
	m := re.FindStringSubmatch(tag)
	if m == nil {
		return ""
	}
	if m[1] != "" {
		return m[1]
	}
	return m[2]
}

// loadtwMedia collects the files exposed inside the content page's
// media-stack container. Images come back as kind=image rows; videos/sources
// as direct/hls rows. Anything outside the container (house ad, logos, blog
// covers) is ignored.
func loadtwMedia(pageURL string, body []byte, includeImages bool) []Stream {
	base, err := url.Parse(pageURL)
	if err != nil {
		return nil
	}
	m := loadtwMediaStackRe.FindSubmatch(body)
	if m == nil {
		return nil
	}
	section := string(m[1])
	if i := strings.Index(section, "no-download-notice"); i >= 0 {
		section = section[:i]
	}
	var streams []Stream
	seen := map[string]bool{}
	for _, tag := range loadtwTagRe.FindAllString(section, -1) {
		tagName := strings.ToLower(strings.TrimSpace(tag[1:strings.IndexAny(tag, " \t\r\n>/")]))
		raw := loadtwTagAttr(tag, "src")
		if raw == "" {
			raw = loadtwTagAttr(tag, "data-src")
		}
		abs := resolveURL(base, strings.TrimSpace(raw))
		if abs == "" || seen[abs] {
			continue
		}
		if tagName == "img" {
			if !includeImages || !isImageURL(abs) {
				continue
			}
			seen[abs] = true
			streams = append(streams, Stream{URL: abs, Kind: "image", Label: "loadtw-image"})
			continue
		}
		if !isMediaURL(abs) {
			continue
		}
		seen[abs] = true
		streams = append(streams, Stream{URL: abs, Kind: kindOf(abs), Label: "loadtw"})
	}
	return dedupe(streams)
}

// loadtwPostForm posts one gate form back to the page URL the way the
// browser's own form submit does. The client's cookie jar stores the session
// cookie from the reply and the redirect to the content page is followed
// automatically; the body is drained and discarded because the caller
// re-fetches the page to see which gate (if any) is left.
func (c *Client) loadtwPostForm(pageURL string, form url.Values) error {
	req, err := http.NewRequest(http.MethodPost, pageURL, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	c.applyHeaders(req)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Referer", pageURL)
	resp, err := c.do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }() // body is read below; close error cannot be acted on
	if _, err := readAllLimited(resp.Body, maxResponseBytes); err != nil {
		return fmt.Errorf("read reply: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("POST %s: %s", pageURL, resp.Status)
	}
	return nil
}

// extractLoadtw unlocks a load.tw share link (18+ confirmation first, then
// the password form when the share is protected) and returns the media in
// the content page's media-stack. An empty password on a protected share is
// a clear error; a rejected password leaves the password form in place and
// is reported as such.
func extractLoadtw(c *Client, pageURL, password string, includeImages bool) ([]Stream, error) {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	c.http.Jar = jar

	body, final, err := c.GetBytesFinal(pageURL)
	if err != nil {
		return nil, fmt.Errorf("loadtw page fetch: %w", err)
	}
	for attempt := 0; attempt < 3; attempt++ {
		if loadtwAgeGate(body) {
			csrf := loadtwInputValue(body, "_csrf")
			if csrf == "" {
				return nil, fmt.Errorf("loadtw: age gate on %s has no _csrf token", pageURL)
			}
			form := url.Values{"_csrf": {csrf}, "_confirm_adult": {"1"}}
			if err := c.loadtwPostForm(final.String(), form); err != nil {
				return nil, fmt.Errorf("loadtw age gate: %w", err)
			}
			body, final, err = c.GetBytesFinal(pageURL)
			if err != nil {
				return nil, fmt.Errorf("loadtw page fetch after age gate: %w", err)
			}
			continue
		}
		if loadtwPasswordGate(body) {
			if password == "" {
				return nil, fmt.Errorf("loadtw password gate on %s: re-run with -pass <password>", pageURL)
			}
			csrf := loadtwInputValue(body, "_csrf")
			if csrf == "" {
				return nil, fmt.Errorf("loadtw: password gate on %s has no _csrf token", pageURL)
			}
			form := url.Values{"_csrf": {csrf}, "password": {password}}
			if err := c.loadtwPostForm(final.String(), form); err != nil {
				return nil, fmt.Errorf("loadtw unlock: %w", err)
			}
			body, final, err = c.GetBytesFinal(pageURL)
			if err != nil {
				return nil, fmt.Errorf("loadtw page fetch after unlock: %w", err)
			}
			if loadtwPasswordGate(body) {
				return nil, fmt.Errorf("loadtw: wrong password for %s (page still asks for one)", pageURL)
			}
			continue
		}
		break
	}
	if loadtwAgeGate(body) || loadtwPasswordGate(body) {
		return nil, fmt.Errorf("loadtw: still gated after unlock on %s", pageURL)
	}
	streams := loadtwMedia(final.String(), body, includeImages)
	if len(streams) == 0 {
		return nil, fmt.Errorf("loadtw: no media found on %s", pageURL)
	}
	return streams, nil
}
