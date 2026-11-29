package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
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
	}, nil
}

// GetBytes performs a GET and returns the full body, failing on non-200.
func (c *Client) GetBytes(u string) ([]byte, error) {
	body, _, err := c.GetBytesFinal(u)
	return body, err
}

// GetBytesFinal is GetBytes plus the URL the request actually landed on after
// redirects (lurlcdn.cc/d/<id> bounces to lurl.cc/<id>, and the unlock POST
// must go to the host that served the gate page).
func (c *Client) GetBytesFinal(u string) ([]byte, *url.URL, error) {
	resp, err := c.Get(u)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("GET %s: %s", u, resp.Status)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, nil, err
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
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	c.applyHeaders(req)
	return c.http.Do(req)
}

// Head performs a HEAD request with the client's default headers.
func (c *Client) Head(u string) (*http.Response, error) {
	req, err := http.NewRequest(http.MethodHead, u, nil)
	if err != nil {
		return nil, err
	}
	c.applyHeaders(req)
	return c.http.Do(req)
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
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, into); err != nil {
		return fmt.Errorf("POST %s: %s: %w", u, resp.Status, err)
	}
	return nil
}

func (c *Client) applyHeaders(req *http.Request) {
	req.Header.Set("User-Agent", c.ua)
	if c.referer != "" {
		req.Header.Set("Referer", c.referer)
	}
}
