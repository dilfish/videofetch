package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"path"
	"regexp"
	"strings"
)

// The ppt short-link family — lurl.cc, lurlcdn.cc (alias host, /d/<id>) and
// myppt.cc (/<id> and /s/<id>) — publishes the same password gate:
//
//   - A hidden `pp_a` input carries the anti-bot seed in `data-pp` (an
//     FNV-1a variant ported below as computePpA) plus its `data-pt`/`data-pn`
//     twins; `pp_t`/`pp_n` repeat them as ordinary hidden inputs.
//   - A hidden code input holds the short id; lurl.cc names it `GETdomin`,
//     myppt.cc obfuscates it (`GETdpcha2omin`, the junk varies per deploy).
//   - A hidden `encrypt_pass…` input holds a server-side token. lurl.cc ships
//     it in `value=`; myppt.cc leaves the input empty and assigns it from
//     inline JS (`var encrypt_pass_vokgj = "…"`), so both must be checked.
//   - The password field is `password` on lurl.cc but an obfuscated name
//     (`pasahaicsword`) on myppt.cc, and myppt adds a honeypot text input
//     (`myppt_fuck`) that a browser serializer submits empty. Detection is
//     therefore by placeholder/type, never by a fixed name.
//
// The unlock is always a plain POST to /session.php on the *page's* host
// (lurlcdn.cc/d/<id> first redirects to lurl.cc/<id>, so the POST must follow
// that redirect), answering JSON {type,text,wrong,unlocked,html}. lurl answers
// SUCCESS even for a wrong password: the real verdict is whether the
// re-fetched page exposes media.
//
// Media hosts (mpr*.myppt.cc, lurl*.lurl.cc) enforce a hotlink check that
// wants the *full page URL* as Referer — myppt rejects the bare origin with
// 403 — so a successful unlock also rewrites the client's Referer.

type lurlGate struct {
	codeField  string // hidden input name carrying the short id
	id         string // its value
	encryptKey string // hidden input name carrying the token
	encryptVal string // the token itself
	passField  string // the password input's name
	dataPP     string
	ppT        string
	ppN        string
	extra      map[string]string // honeypot/decoy fields, submitted as-is
}

var (
	inputTagRe  = regexp.MustCompile(`(?s)<input[^>]*>`)
	formBlockRe = regexp.MustCompile(`(?is)<form\b[^>]*>(.*?)</form>`)
)

// inputAttr extracts name="..." / value="..." (double- or single-quoted) from
// one <input> tag.
func inputAttr(tag, attr string) (string, bool) {
	m := regexp.MustCompile(regexp.QuoteMeta(attr) + `\s*=\s*"([^"]*)"`).FindStringSubmatch(tag)
	if m != nil {
		return m[1], true
	}
	if m := regexp.MustCompile(regexp.QuoteMeta(attr) + `\s*=\s*'([^']*)'`).FindStringSubmatch(tag); m != nil {
		return m[1], true
	}
	return "", false
}

// jsVarValue reads `var <name> = "…"` from inline JS (myppt assigns the
// encrypt_pass token that way instead of putting it in the input's value).
func jsVarValue(body, name string) string {
	re := regexp.MustCompile(`(?s)\bvar\s+` + regexp.QuoteMeta(name) + `\s*=\s*"([^"]*)"`)
	if m := re.FindStringSubmatch(body); m != nil {
		return m[1]
	}
	return ""
}

// parseLurlGate returns the gate parameters, or nil when the page is not
// password-locked (the template JS alone does not count).
func parseLurlGate(body []byte) *lurlGate {
	s := string(body)
	block := ""
	for _, m := range formBlockRe.FindAllStringSubmatch(s, -1) {
		if strings.Contains(m[1], `name="pp_a"`) {
			block = m[1] // keep the last one: pages may carry template forms
		}
	}
	if block == "" {
		return nil
	}
	g := lurlGate{extra: map[string]string{}}
	var honeypots []string
	for _, tag := range inputTagRe.FindAllString(block, -1) {
		name, hasName := inputAttr(tag, "name")
		if !hasName || name == "" {
			continue
		}
		value, _ := inputAttr(tag, "value")
		typ, _ := inputAttr(tag, "type")
		typ = strings.ToLower(typ)
		placeholder, _ := inputAttr(tag, "placeholder")
		switch {
		case name == "pp_a":
			if v, ok := inputAttr(tag, "data-pp"); ok && v != "" {
				g.dataPP = v
			}
			if v, ok := inputAttr(tag, "data-pt"); ok {
				g.ppT = v
			}
			if v, ok := inputAttr(tag, "data-pn"); ok {
				g.ppN = v
			}
		case name == "pp_t":
			if value != "" {
				g.ppT = value
			}
		case name == "pp_n":
			if value != "" {
				g.ppN = value
			}
		case strings.HasPrefix(strings.ToUpper(name), "GET") && value != "":
			g.codeField, g.id = name, value
		case strings.HasPrefix(name, "encrypt_pass"):
			g.encryptKey, g.encryptVal = name, value
		case typ == "text" || typ == "password" || typ == "":
			if g.passField == "" && isPasswordField(name, typ, placeholder) {
				g.passField = name
			} else {
				honeypots = append(honeypots, name, value)
			}
		}
	}
	if g.encryptKey == "" {
		return nil
	}
	if g.encryptVal == "" {
		g.encryptVal = jsVarValue(s, g.encryptKey)
	}
	if g.encryptVal == "" || g.dataPP == "" {
		return nil
	}
	if g.codeField == "" {
		// Older lurl pages only expose the id in the path.
		g.codeField = "GETdomin"
	}
	for i := 0; i+1 < len(honeypots); i += 2 {
		g.extra[honeypots[i]] = honeypots[i+1]
	}
	return &g
}

// isPasswordField identifies the password input without relying on a fixed
// name: the family labels it with the placeholder 輸入密碼.
func isPasswordField(name, typ, placeholder string) bool {
	if strings.Contains(placeholder, "密碼") {
		return true
	}
	if typ == "password" {
		return true
	}
	return name == "password"
}

// computePpA ports the page's inline anti-bot JS: FNV-1a over data-pp where
// every character is re-read for 7*len iterations and mixed with the loop
// index; the multiply is Math.imul's 32-bit wrap (native uint32 in Go).
func computePpA(dataPP string) string {
	h := uint32(0x811c9dc5)
	n := len(dataPP)
	for i := 0; i < n*7; i++ {
		h ^= uint32(dataPP[i%n]) + uint32(i&0xff)
		h *= 16777619
		h ^= h >> 13
	}
	return fmt.Sprintf("%08x", h)
}

// lurlHostSuffix stays the override hook the tests use to point the flow at
// an httptest server; pptHostSuffixes are the real hosts served in production.
var (
	lurlHostSuffix  = "lurl.cc"
	pptHostSuffixes = []string{"lurl.cc", "lurlcdn.cc", "myppt.cc"}
)

func isPptHost(host string) bool {
	host = strings.ToLower(host)
	if lurlHostSuffix != "" && strings.HasSuffix(host, lurlHostSuffix) {
		return true
	}
	for _, s := range pptHostSuffixes {
		if strings.HasSuffix(host, s) {
			return true
		}
	}
	return false
}

// unlockLurl attempts the ppt-family password flow. It reports whether the
// page was actually gated; a nil error with gated=false simply means "not a
// password page" and the caller keeps its original extraction result.
// On success the client's cookie jar carries the session, so the re-fetch
// (and any media download) is authenticated.
func (c *Client) unlockLurl(pageURL, password string) (gated bool, err error) {
	u, err := url.Parse(pageURL)
	if err != nil {
		return false, err
	}
	if !isPptHost(u.Host) {
		return false, nil
	}

	jar, err := cookiejar.New(nil)
	if err != nil {
		return false, err
	}
	c.http.Jar = jar

	body, finalURL, err := c.GetBytesFinal(pageURL)
	if err != nil {
		return false, fmt.Errorf("ppt page fetch: %w", err)
	}
	gate := parseLurlGate(body)
	if gate == nil {
		// Not gated: restore a jar-free client so nothing else changes.
		c.http.Jar = nil
		return false, nil
	}
	if password == "" {
		return true, fmt.Errorf("password gate on %s: re-run with -pass <password>", pageURL)
	}
	if gate.id == "" {
		gate.id = path.Base(u.Path)
	}
	gate.id = strings.TrimPrefix(gate.id, "/")

	form := url.Values{
		gate.codeField:  {gate.id},
		gate.passField:  {password},
		gate.encryptKey: {gate.encryptVal},
		"pp_t":          {gate.ppT},
		"pp_n":          {gate.ppN},
		"pp_a":          {computePpA(gate.dataPP)},
		"ajax_unlock":   {"1"},
	}
	for k, v := range gate.extra {
		form.Set(k, v)
	}

	origin := finalURL.Scheme + "://" + finalURL.Host
	sessionURL := origin + "/session.php"
	req, err := http.NewRequest(http.MethodPost, sessionURL, strings.NewReader(form.Encode()))
	if err != nil {
		return true, err
	}
	c.applyHeaders(req)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	req.Header.Set("Referer", finalURL.String())
	resp, err := c.do(req)
	if err != nil {
		return true, fmt.Errorf("unlock POST: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		Wrong    int    `json:"wrong"`
		Unlocked int    `json:"unlocked"`
		HTML     string `json:"html"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return true, fmt.Errorf("unlock: unexpected response (HTTP %s)", resp.Status)
	}
	if out.Type != "SUCCESS" || out.Wrong == 1 {
		if out.Text == "" {
			out.Text = "wrong password?"
		}
		return true, fmt.Errorf("unlock: %s", out.Text)
	}
	// Media hosts want the exact page URL as Referer (myppt.cc 403s on the
	// bare origin); the browsers that work send the full URL too.
	c.referer = pageURL
	return true, nil
}
