// Package endpoint is the network policy for a provider the person points
// Semper at with one address, such as Hermes Agent (DECISIONS 059, 109). The
// provider's key goes to that address and nowhere else.
//
// An address on this computer (127.0.0.0/8, ::1 or localhost) keeps the
// loopback policy exactly as package loopback has it: http or https, dialed
// to the loopback address itself. An address on another machine must be
// https, its certificate checked against the system's roots with no way to
// skip the check, its name dialed as the system resolves it, never through a
// proxy. Either way: exactly the scheme, host, port and path prefix the
// person entered, no user info, no query, and a redirect is handed back,
// never followed.
package endpoint

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/dalton-hq/semper/internal/provider/loopback"
)

// Network limits for an endpoint on another machine. A local endpoint keeps
// package loopback's.
const (
	// DialTimeout bounds finding the host and opening the connection: DNS and
	// a TCP handshake across the internet or a Tailscale relay.
	DialTimeout = 10 * time.Second
	// HandshakeTimeout bounds the TLS handshake, a few more round trips.
	HandshakeTimeout = 10 * time.Second
	// KeepAlive probes an idle connection, so one that a sleeping laptop or a
	// changed network broke is noticed instead of waited on.
	KeepAlive = 30 * time.Second
)

var (
	// ErrNotAllowed means an address or a URL is not the endpoint Semper was
	// given. Nothing was sent.
	ErrNotAllowed = loopback.ErrNotAllowed
	// ErrNeedsHTTPS means a plain http address names another machine. It is
	// also ErrNotAllowed.
	ErrNeedsHTTPS = errors.New("an address on another machine must use https")
)

// RefusedError says why an address was refused, in words for the person. Its
// text never repeats the address, which may carry a password.
type RefusedError struct {
	Why   string
	https bool // https on the same address would be allowed
}

func (e *RefusedError) Error() string { return "not an address Semper sends a key to: " + e.Why }

// Is makes a refusal ErrNotAllowed, and ErrNeedsHTTPS when https would do.
func (e *RefusedError) Is(target error) bool {
	return target == ErrNotAllowed || (e.https && target == ErrNeedsHTTPS)
}

func refuse(why string) error { return &RefusedError{Why: why} }

// Trust is how an endpoint on another machine checks its certificate and
// reaches its host. The zero value is the only one Semper itself uses: the
// system's roots and the system's resolver. Tests add their own authority and
// dial a server on loopback (package endpointtest). There is no way to skip
// the check: a root only adds what may sign.
type Trust struct {
	Roots *x509.CertPool                                                    // nil: the system's roots
	Dial  func(ctx context.Context, network, addr string) (net.Conn, error) // nil: the system's resolver
}

// Endpoint is a checked base URL: on this computer, or on another machine
// over https.
type Endpoint struct {
	local  loopback.Endpoint
	remote remote
}

// remote is an endpoint on another machine. host is a lower-case DNS name or
// an IP literal without brackets.
type remote struct {
	host, port string
	path       string // "" or a prefix such as "/p/alice", no trailing slash
	trust      Trust
}

// dnsName is a host name of letters, digits and hyphens in dot-separated
// labels, none starting or ending with a hyphen.
var dnsName = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)*[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// Parse checks a base URL. An address on this computer is checked by package
// loopback, unchanged. Any other host must be https: a DNS name or a public or
// private IP literal, a port (443 when missing) and an optional path prefix.
// User info, a query, a fragment, dot segments, and hosts that cannot be
// reached (0.0.0.0, ::, multicast, zones) are refused.
func Parse(raw string) (Endpoint, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Opaque != "" {
		return Endpoint{}, refuse("it is not a full address, such as https://hermes.example.com")
	}
	scheme, host := strings.ToLower(u.Scheme), strings.ToLower(u.Hostname())
	switch {
	case scheme != "http" && scheme != "https":
		return Endpoint{}, refuse("use http or https")
	case u.User != nil:
		return Endpoint{}, refuse("user names and passwords do not belong in the address")
	case u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(raw, "#"):
		return Endpoint{}, refuse("an address takes no query or fragment")
	}
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[scheme]
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return Endpoint{}, refuse("the port must be 1 to 65535")
	}
	path := strings.TrimRight(u.EscapedPath(), "/")
	if strings.Contains(path, "/..") || strings.Contains(path, "/./") || strings.HasSuffix(path, "/.") {
		return Endpoint{}, refuse("the path must not contain . or ..")
	}
	if isLoopback(host) {
		ep, err := loopback.Parse(raw)
		if err != nil {
			return Endpoint{}, refuse("it is not an address on this computer Semper can use")
		}
		return Endpoint{local: ep}, nil
	}
	if !reachable(host) {
		return Endpoint{}, refuse("Semper cannot reach that host")
	}
	if scheme != "https" {
		return Endpoint{}, &RefusedError{Why: "an address on another machine must use https", https: true}
	}
	return Endpoint{remote: remote{host: host, port: port, path: path}}, nil
}

// isLoopback is package loopback's own test: localhost or a loopback literal.
func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// reachable reports whether host can be a machine Semper talks to.
func reachable(host string) bool {
	if ip := net.ParseIP(host); ip != nil {
		return !ip.IsUnspecified() && !ip.IsMulticast()
	}
	return len(host) <= 253 && dnsName.MatchString(host)
}

// Remote reports whether the endpoint is on another machine.
func (e Endpoint) Remote() bool { return e.remote.host != "" }

// IsZero reports whether e was never parsed.
func (e Endpoint) IsZero() bool { return !e.Remote() && e.local.IsZero() }

// String is the base URL, normalized. An endpoint on another machine leaves
// out the port when it is 443.
func (e Endpoint) String() string {
	if !e.Remote() {
		return e.local.String()
	}
	hostport := net.JoinHostPort(e.remote.host, e.remote.port)
	if e.remote.port == "443" {
		hostport = e.remote.host
		if strings.Contains(hostport, ":") {
			hostport = "[" + hostport + "]"
		}
	}
	return "https://" + hostport + e.remote.path
}

// URL joins an API path ("/v1/runs") to the base URL.
func (e Endpoint) URL(path string) string {
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return e.String() + path
}

// WithTrust is e with another way to check certificates and reach the host,
// for tests (package endpointtest). It changes nothing for an endpoint on
// this computer.
func (e Endpoint) WithTrust(t Trust) Endpoint {
	if e.Remote() {
		e.remote.trust = t
	}
	return e
}

// Check returns nil when target is on this endpoint: the same scheme, host,
// port and path prefix, with no user info.
func (e Endpoint) Check(target string) error {
	if !e.Remote() {
		return e.local.Check(target)
	}
	u, err := url.Parse(target)
	if err != nil || u.Host == "" {
		return refuse("not an absolute URL")
	}
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[strings.ToLower(u.Scheme)]
	}
	p := u.EscapedPath()
	r := e.remote
	switch {
	case u.User != nil:
		return refuse("user info")
	case strings.ToLower(u.Scheme) != "https" || strings.ToLower(u.Hostname()) != r.host || port != r.port:
		return refuse("not " + e.String())
	case r.path != "" && p != r.path && !strings.HasPrefix(p, r.path+"/"):
		return refuse("outside " + e.String())
	}
	return nil
}

// Client returns an HTTP client for this endpoint only. It refuses requests to
// any other URL before connecting and hands a redirect back instead of
// following it. On this computer it is package loopback's client. On another
// machine it never uses a proxy, dials only the endpoint's host and port,
// speaks TLS 1.2 or later and checks the certificate for the host's name.
// timeout bounds one call (0: no limit, for streams that watch for silence
// themselves).
func (e Endpoint) Client(timeout time.Duration) *http.Client {
	if !e.Remote() {
		return e.local.Client(timeout)
	}
	r := e.remote
	dial := (&net.Dialer{Timeout: DialTimeout, KeepAlive: KeepAlive}).DialContext
	if r.trust.Dial != nil {
		dial = r.trust.Dial
	}
	addr := net.JoinHostPort(r.host, r.port)
	tr := &http.Transport{
		Proxy: nil, // never HTTP_PROXY or HTTPS_PROXY: the key goes to the endpoint only
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return dial(ctx, network, addr)
		},
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
			ServerName: r.host,
			RootCAs:    r.trust.Roots,
		},
		TLSHandshakeTimeout:   HandshakeTimeout,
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

// checked refuses any request that is not for the endpoint.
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

// CertProblem names what was wrong with a server's certificate, in words for
// the person, or "" when err is not a certificate problem. The connection
// stopped at the handshake, so nothing was sent.
func CertProblem(err error) string {
	if err == nil {
		return ""
	}
	var (
		unknown  x509.UnknownAuthorityError
		hostname x509.HostnameError
		invalid  x509.CertificateInvalidError
		verify   *tls.CertificateVerificationError
	)
	switch {
	case errors.As(err, &unknown):
		return "its certificate is not signed by an authority this computer trusts"
	case errors.As(err, &hostname):
		return "its certificate is for another name, not " + hostname.Host
	case errors.As(err, &invalid) && invalid.Reason == x509.Expired:
		return "its certificate has expired or is not valid yet"
	case errors.As(err, &invalid), errors.As(err, &verify):
		return "its certificate did not pass the check"
	}
	return ""
}
