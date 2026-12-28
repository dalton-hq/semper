// Package loopback is the network policy for providers that run on the same
// computer as Semper, such as Hermes Agent (DECISIONS 059). A local provider's
// key goes only to the one endpoint the person configured: a loopback address
// (127.0.0.0/8, ::1) or "localhost", that scheme, that port and that path.
// Never a public host, never through a proxy, never after a redirect.
package loopback

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ErrNotAllowed means a URL is not the configured loopback endpoint. Nothing
// was sent.
var ErrNotAllowed = errors.New("not the local endpoint Semper was given")

// Endpoint is a checked local base URL.
type Endpoint struct {
	scheme, host, port string
	path               string // "" or a prefix such as "/p/alice", no trailing slash
}

// Parse checks a base URL. It accepts http or https, a loopback IP literal or
// "localhost", a port (the scheme's default when missing) and an optional path
// prefix. It refuses user info, a query, a fragment and every other host.
func Parse(raw string) (Endpoint, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Opaque != "" {
		return Endpoint{}, deny(raw, "not an absolute URL such as http://127.0.0.1:8642")
	}
	e := Endpoint{scheme: strings.ToLower(u.Scheme), host: strings.ToLower(u.Hostname()), port: u.Port()}
	switch {
	case e.scheme != "http" && e.scheme != "https":
		return Endpoint{}, deny(raw, "use http or https")
	case u.User != nil:
		return Endpoint{}, deny(raw, "user names and passwords in the URL are not allowed")
	case u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(raw, "#"):
		return Endpoint{}, deny(raw, "no query or fragment")
	case !isLoopback(e.host):
		return Endpoint{}, deny(raw, "only this computer (127.0.0.1, ::1 or localhost)")
	}
	if e.port == "" {
		e.port = map[string]string{"http": "80", "https": "443"}[e.scheme]
	}
	if n, err := strconv.Atoi(e.port); err != nil || n < 1 || n > 65535 {
		return Endpoint{}, deny(raw, "the port must be 1 to 65535")
	}
	p := strings.TrimRight(u.EscapedPath(), "/")
	if strings.Contains(p, "/..") || strings.Contains(p, "/./") || strings.HasSuffix(p, "/.") {
		return Endpoint{}, deny(raw, "the path must not contain . or ..")
	}
	e.path = p
	return e, nil
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func deny(raw, why string) error {
	if raw == "" {
		return fmt.Errorf("%w: %s", ErrNotAllowed, why)
	}
	return fmt.Errorf("%w: %q: %s", ErrNotAllowed, raw, why)
}

// String is the base URL, normalized.
func (e Endpoint) String() string {
	return e.scheme + "://" + net.JoinHostPort(e.host, e.port) + e.path
}

// IsZero reports whether e was never parsed.
func (e Endpoint) IsZero() bool { return e.host == "" }

// URL joins an API path ("/v1/runs") to the base URL.
func (e Endpoint) URL(path string) string {
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return e.String() + path
}

// Without is the endpoint above the last segment of the path, on the same
// port: http://127.0.0.1:11434 for http://127.0.0.1:11434/v1 without "v1".
// False when the path does not end with it.
func (e Endpoint) Without(segment string) (Endpoint, bool) {
	path, ok := strings.CutSuffix(e.path, "/"+segment)
	if !ok {
		return Endpoint{}, false
	}
	e.path = path
	return e, true
}

// Check returns nil when target is on this endpoint: the same scheme, host,
// port and path prefix, with no user info.
func (e Endpoint) Check(target string) error {
	u, err := url.Parse(target)
	if err != nil || u.Host == "" {
		return deny(target, "not an absolute URL")
	}
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[strings.ToLower(u.Scheme)]
	}
	p := u.EscapedPath()
	switch {
	case u.User != nil:
		return deny(target, "user info")
	case strings.ToLower(u.Scheme) != e.scheme || strings.ToLower(u.Hostname()) != e.host || port != e.port:
		return deny(target, "not "+e.String())
	case e.path != "" && p != e.path && !strings.HasPrefix(p, e.path+"/"):
		return deny(target, "outside "+e.String())
	}
	return nil
}

// dialAddr is the address to connect to: the loopback literal, never a name
// looked up in DNS or /etc/hosts.
func (e Endpoint) dialAddr() string {
	host := e.host
	if host == "localhost" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, e.port)
}

// Client returns an HTTP client for this endpoint only. It refuses requests to
// any other URL before connecting, dials the loopback address itself, never
// uses a proxy, and hands a redirect back instead of following it.
func (e Endpoint) Client(timeout time.Duration) *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	tr := &http.Transport{
		Proxy: nil, // never HTTP_PROXY or HTTPS_PROXY: a proxy would see the key
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, e.dialAddr())
		},
		ForceAttemptHTTP2:     false,
		MaxIdleConns:          4,
		IdleConnTimeout:       90 * time.Second,
		ResponseHeaderTimeout: timeout,
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: checked{e: e, next: tr},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// checked refuses any request that is not for the endpoint. It also lets
// tests see the transport underneath.
type checked struct {
	e    Endpoint
	next *http.Transport
}

func (c checked) RoundTrip(r *http.Request) (*http.Response, error) {
	if err := c.e.Check(r.URL.String()); err != nil {
		return nil, err
	}
	return c.next.RoundTrip(r)
}
