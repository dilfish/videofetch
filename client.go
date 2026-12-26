package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/net/proxy"
)

// Client is an HTTP client with proxy / Referer / UA support.
// All requests made through it (page, playlists, keys, segments) carry the
// same headers, which is what most anti-hotlink CDNs check.
type Client struct {
	http    *http.Client
	referer string
	ua      string
	idle    time.Duration // response-body idle read timeout; <=0 disables it
}

func NewClient(proxyURL, referer, ua string, headerTimeout time.Duration) (*Client, error) {
	tr := &http.Transport{
		DialContext: (&net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: headerTimeout,
		// A custom DialContext silently disables Go's automatic HTTP/2,
		// leaving requests on HTTP/1.1. CDNs that fingerprint "browser UA +
		// HTTP/1.1" as a bot pattern (hsex.men behind Cloudflare 403s it)
		// must see the h2 upgrade a real browser would send.
		ForceAttemptHTTP2: true,
	}
	if proxyURL != "" {
		u, err := url.Parse(proxyURL)
		if err != nil {
			return nil, fmt.Errorf("parse proxy %q: %w", proxyURL, err)
		}
		switch u.Scheme {
		case "http", "https":
			tr.Proxy = http.ProxyURL(u)
		case "socks5", "socks5h":
			// x/net/proxy sends the hostname to the proxy as-is, so DNS is
			// resolved on the proxy side (socks5h behavior) — local DNS
			// pollution (GFW) cannot poison the lookup.
			var auth *proxy.Auth
			if u.User != nil {
				pw, _ := u.User.Password()
				auth = &proxy.Auth{User: u.User.Username(), Password: pw}
			}
			d, err := proxy.SOCKS5("tcp", u.Host, auth, proxy.Direct)
			if err != nil {
				return nil, fmt.Errorf("socks5 dialer %q: %w", u.Host, err)
			}
			tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
				return d.Dial(network, addr)
			}
		default:
			return nil, fmt.Errorf("unsupported proxy scheme %q (use http://, socks5:// or socks5h://)", u.Scheme)
		}
	}
	return &Client{
		http:    &http.Client{Transport: tr}, // no overall timeout: downloads can be long
		referer: referer,
		ua:      ua,
		idle:    headerTimeout,
	}, nil
}

// GetBytes performs a GET and returns the full body, failing on non-200.
func (c *Client) GetBytes(u string) ([]byte, error) {
	body, _, err := c.GetBytesFinal(u)
	return body, err
}

// GetBytesContext is GetBytes with a caller context: cancelling ctx aborts the
// request in flight, which is how a failed playlist stops the segments that
// are still downloading instead of waiting for every remaining one.
func (c *Client) GetBytesContext(ctx context.Context, u string) ([]byte, error) {
	body, _, err := c.getBytesFinal(ctx, u)
	return body, err
}

// GetBytesFinal is GetBytes plus the URL the request actually landed on after
// redirects (lurlcdn.cc/d/<id> bounces to lurl.cc/<id>, and the unlock POST
// must go to the host that served the gate page).
func (c *Client) GetBytesFinal(u string) ([]byte, *url.URL, error) {
	return c.getBytesFinal(context.Background(), u)
}

func (c *Client) getBytesFinal(ctx context.Context, u string) ([]byte, *url.URL, error) {
	resp, err := c.get(ctx, u)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("GET %s: %s", u, resp.Status)
	}
	body, err := readAllLimited(resp.Body, maxResponseBytes)
	if err != nil {
		return nil, nil, fmt.Errorf("GET %s: %w", u, err)
	}
	final := resp.Request.URL
	if final == nil {
		final, err = url.Parse(u)
		if err != nil {
			return nil, nil, err
		}
	}
	return body, final, nil
}

// Get performs a GET with the client's default headers.
func (c *Client) Get(u string) (*http.Response, error) {
	return c.get(context.Background(), u)
}

// get is Get with a caller context, so a cancelled batch download aborts its
// in-flight requests instead of letting each idle timeout expire.
func (c *Client) get(ctx context.Context, u string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	c.applyHeaders(req)
	return c.do(req)
}

// Head performs a HEAD request with the client's default headers.
func (c *Client) Head(u string) (*http.Response, error) {
	req, err := http.NewRequest(http.MethodHead, u, nil)
	if err != nil {
		return nil, err
	}
	c.applyHeaders(req)
	return c.do(req)
}

// PostJSON sends a JSON body and decodes the 200 reply into into. Non-200
// replies are still decoded (API error shapes live in the body); any
// non-JSON reply becomes an error.
func (c *Client) PostJSON(u string, body []byte, into interface{}) error {
	req, err := http.NewRequest(http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return err
	}
	c.applyHeaders(req)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := readAllLimited(resp.Body, maxResponseBytes)
	if err != nil {
		return fmt.Errorf("POST %s: %w", u, err)
	}
	if err := json.Unmarshal(data, into); err != nil {
		return fmt.Errorf("POST %s: %s: %w", u, resp.Status, err)
	}
	return nil
}

// postForm sends an application/x-www-form-urlencoded POST with the client's
// default headers plus extras (Referer, Origin, X-Requested-With, Accept).
// It returns the HTTP status and full (bounded) body; non-2xx bodies are
// returned too because these gates put their error text in the JSON body.
func (c *Client) postForm(u string, form url.Values, headers map[string]string) (int, []byte, error) {
	req, err := http.NewRequest(http.MethodPost, u, strings.NewReader(form.Encode()))
	if err != nil {
		return 0, nil, err
	}
	c.applyHeaders(req)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := readAllLimited(resp.Body, maxResponseBytes)
	if err != nil {
		return resp.StatusCode, nil, fmt.Errorf("POST %s: %w", u, err)
	}
	return resp.StatusCode, data, nil
}

// newSession attaches a fresh cookie jar to the client. A site's unlock POST
// writes its session cookies there, and the follow-up page fetch and media
// download reuse them.
func (c *Client) newSession() error {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return err
	}
	c.http.Jar = jar
	return nil
}

// do runs req and gives its body an idle read timeout. Every request goes
// through here so a stalled CDN cannot hang the program forever; the timeout
// is per read, not an overall deadline, so long downloads still work as long
// as bytes keep arriving.
func (c *Client) do(req *http.Request) (*http.Response, error) {
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if c.idle > 0 && resp.Body != nil && resp.Body != http.NoBody {
		resp.Body = newIdleTimeoutBody(resp.Body, c.idle)
	}
	return resp, nil
}

// maxResponseBytes caps bodies read through GetBytesFinal/PostJSON so a
// broken or hostile server cannot make the process buffer an unbounded
// response. HLS segments are the largest bodies fetched this way; 256 MiB
// leaves room for high-bitrate segments while still failing runaway replies.
const maxResponseBytes int64 = 256 << 20

// readAllLimited reads r fully, returning an error once more than limit bytes
// are available instead of growing the buffer without bound.
func readAllLimited(r io.Reader, limit int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("response body exceeds %d-byte limit", limit)
	}
	return b, nil
}

// idleTimeoutBody aborts a response body read when no data arrives for the
// configured duration. It is not an overall deadline: a slow but progressing
// download keeps resetting the timer.
type idleTimeoutBody struct {
	rc       io.ReadCloser
	timeout  time.Duration
	timer    *time.Timer
	timedOut atomic.Bool
	closed   atomic.Bool
	closeOne sync.Once
}

func newIdleTimeoutBody(rc io.ReadCloser, timeout time.Duration) *idleTimeoutBody {
	b := &idleTimeoutBody{rc: rc, timeout: timeout}
	b.timer = time.AfterFunc(timeout, func() {
		b.timedOut.Store(true)
		_ = b.closeUnderlying() // nothing to report: the reader gets the error
	})
	return b
}

func (b *idleTimeoutBody) Read(p []byte) (int, error) {
	n, err := b.rc.Read(p)
	if n > 0 && !b.timedOut.Load() && !b.closed.Load() {
		b.timer.Reset(b.timeout)
	}
	if err != nil && b.timedOut.Load() {
		return n, fmt.Errorf("read timed out after %s without data", b.timeout)
	}
	return n, err
}

func (b *idleTimeoutBody) Close() error {
	b.timer.Stop()
	return b.closeUnderlying()
}

func (b *idleTimeoutBody) closeUnderlying() error {
	var err error
	b.closeOne.Do(func() {
		b.closed.Store(true)
		err = b.rc.Close()
	})
	return err
}

func (c *Client) applyHeaders(req *http.Request) {
	req.Header.Set("User-Agent", c.ua)
	if c.referer != "" {
		req.Header.Set("Referer", c.referer)
	}
}

// getWithCookie is Get with an explicit Cookie header, for site flows that
// gate a fallback rendering behind a cookie a real browser would carry
// (mork.ro's ?mf=1 render). Nothing is persisted between calls.
func (c *Client) getWithCookie(u, cookie string) ([]byte, error) {
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	c.applyHeaders(req)
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	resp, err := c.do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: %s", u, resp.Status)
	}
	body, err := readAllLimited(resp.Body, maxResponseBytes)
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", u, err)
	}
	return body, nil
}
