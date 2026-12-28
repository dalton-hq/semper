package endpoint_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/provider/endpoint"
	"github.com/dalton-hq/semper/internal/provider/endpoint/endpointtest"
	"github.com/dalton-hq/semper/internal/provider/loopback"
)

const testKey = "hk-remote-test-key-0123456789"

// The policy table (DECISIONS 109): what an address may be.
func TestParse(t *testing.T) {
	for _, tt := range []struct {
		in, want string
		remote   bool
	}{
		// This computer: the loopback policy, unchanged.
		{"http://127.0.0.1:8642", "http://127.0.0.1:8642", false},
		{"http://localhost:8642/", "http://localhost:8642", false},
		{"http://[::1]:8642", "http://[::1]:8642", false},
		{"https://127.0.0.1:8443", "https://127.0.0.1:8443", false},
		{"http://127.0.0.1:8642/p/alice", "http://127.0.0.1:8642/p/alice", false},
		// Another machine: https only.
		{"https://hermes.example.com", "https://hermes.example.com", true},
		{"https://hermes.example.com:443/", "https://hermes.example.com", true},
		{"  HTTPS://Hermes.Example.COM:8443/p/alice/  ", "https://hermes.example.com:8443/p/alice", true},
		{"https://vps.tail1234.ts.net", "https://vps.tail1234.ts.net", true},
		{"https://100.101.102.103:8443", "https://100.101.102.103:8443", true},
		{"https://[2001:db8::1]:8443", "https://[2001:db8::1]:8443", true},
		{"https://127.0.0.1.nip.io", "https://127.0.0.1.nip.io", true}, // a name: its certificate decides
	} {
		e, err := endpoint.Parse(tt.in)
		if err != nil {
			t.Errorf("Parse(%q): %v", tt.in, err)
			continue
		}
		if e.String() != tt.want || e.Remote() != tt.remote {
			t.Errorf("Parse(%q) = %s (remote %v), want %s (remote %v)", tt.in, e, e.Remote(), tt.want, tt.remote)
		}
	}
}

func TestParseRefusesPlainHTTPToAnotherMachine(t *testing.T) {
	for _, in := range []string{
		"http://hermes.example.com:8642",
		"http://hermes.example.com",
		"http://10.0.0.5:8642",
		"http://192.168.1.2:8642",
		"http://100.101.102.103:8642",
		"http://vps.tail1234.ts.net",
		"http://localhost.evil.net:8642",
		"http://127.0.0.1.nip.io:8642",
		"HTTP://Hermes.Example.com",
	} {
		e, err := endpoint.Parse(in)
		if err == nil {
			t.Errorf("Parse(%q) = %s, want a refusal", in, e)
			continue
		}
		if !errors.Is(err, endpoint.ErrNeedsHTTPS) || !errors.Is(err, endpoint.ErrNotAllowed) {
			t.Errorf("Parse(%q) err = %v, want ErrNeedsHTTPS and ErrNotAllowed", in, err)
		}
	}
}

func TestParseRefusesEverythingElse(t *testing.T) {
	for _, in := range []string{
		"",
		"hermes.example.com",
		"hermes.example.com:8642",
		"https://user:hunter2@hermes.example.com",
		"https://user@hermes.example.com",
		"http://user:hunter2@127.0.0.1:8642",
		"https://hermes.example.com/?x=1",
		"https://hermes.example.com/?",
		"https://hermes.example.com/#frag",
		"ftp://hermes.example.com",
		"wss://hermes.example.com",
		"https://hermes.example.com:0",
		"https://hermes.example.com:99999",
		"https://hermes.example.com:port",
		"https://hermes.example.com/../etc",
		"https://hermes.example.com/a/./b",
		"https://0.0.0.0:8443",
		"https://[::]:8443",
		"https://[fe80::1%25en0]:8443",
		"https://224.0.0.1",
		"https://hermes_example.com",
		"https://-hermes.example.com",
		"https://hermes..example.com",
		"https://héros.example.com",
		"http://0.0.0.0:8642",
	} {
		e, err := endpoint.Parse(in)
		if err == nil {
			t.Errorf("Parse(%q) = %s, want a refusal", in, e)
			continue
		}
		if !errors.Is(err, endpoint.ErrNotAllowed) {
			t.Errorf("Parse(%q) err = %v, want ErrNotAllowed", in, err)
		}
		if errors.Is(err, endpoint.ErrNeedsHTTPS) {
			t.Errorf("Parse(%q) says https would do: %v", in, err)
		}
		if strings.Contains(err.Error(), "hunter2") {
			t.Errorf("Parse(%q) repeats the password: %v", in, err)
		}
	}
}

// TestParseKeepsTheLoopbackPolicy: an address on this computer is exactly
// what package loopback makes of it.
func TestParseKeepsTheLoopbackPolicy(t *testing.T) {
	for _, in := range []string{"http://127.0.0.1:8642", "http://localhost:8642/p/x", "https://[::1]:9", "http://127.0.0.1"} {
		want, err := loopback.Parse(in)
		if err != nil {
			t.Fatal(err)
		}
		got, err := endpoint.Parse(in)
		if err != nil || got.String() != want.String() || got.Remote() {
			t.Errorf("Parse(%q) = %s, %v; want %s on this computer", in, got, err, want)
		}
	}
}

func TestCheckAllowsOnlyTheConfiguredRemoteEndpoint(t *testing.T) {
	e, err := endpoint.Parse("https://hermes.example.com:8443/p/alice")
	if err != nil {
		t.Fatal(err)
	}
	for _, ok := range []string{
		"https://hermes.example.com:8443/p/alice/v1/runs",
		"https://hermes.example.com:8443/p/alice",
		"https://HERMES.example.com:8443/p/alice/v1/runs?limit=5",
		e.URL("/api/sessions"),
	} {
		if err := e.Check(ok); err != nil {
			t.Errorf("Check(%q): %v", ok, err)
		}
	}
	for _, bad := range []string{
		"https://hermes.example.com:8444/p/alice/v1/runs",
		"https://hermes.example.com/p/alice/v1/runs",
		"http://hermes.example.com:8443/p/alice/v1/runs",
		"https://hermes.example.com:8443/p/bob/v1/runs",
		"https://hermes.example.com:8443/p/alicex/v1/runs",
		"https://hermes.example.com:8443/v1/runs",
		"https://evil.example.com:8443/p/alice/v1/runs",
		"https://hermes.example.com.evil.net:8443/p/alice/v1/runs",
		"https://u:p@hermes.example.com:8443/p/alice/v1/runs",
		"/p/alice/v1/runs",
	} {
		if err := e.Check(bad); !errors.Is(err, endpoint.ErrNotAllowed) {
			t.Errorf("Check(%q) = %v, want ErrNotAllowed", bad, err)
		}
	}
	if got := e.URL("/v1/runs/run_1/approval"); got != "https://hermes.example.com:8443/p/alice/v1/runs/run_1/approval" {
		t.Errorf("URL = %s", got)
	}

	def, _ := endpoint.Parse("https://hermes.example.com")
	for _, ok := range []string{"https://hermes.example.com/v1/runs", "https://hermes.example.com:443/v1/runs"} {
		if err := def.Check(ok); err != nil {
			t.Errorf("default port: Check(%q): %v", ok, err)
		}
	}
	if got := def.URL("v1/models"); got != "https://hermes.example.com/v1/models" {
		t.Errorf("URL = %s", got)
	}
}

// tlsServer is a Hermes stand-in on loopback, serving https with cert. It
// counts every request that reached it.
type tlsServer struct {
	srv  *httptest.Server
	hits atomic.Int32
	mu   sync.Mutex
	auth []string
	tls  []bool
}

func newTLSServer(t *testing.T, cert tls.Certificate, h http.HandlerFunc) *tlsServer {
	t.Helper()
	s := &tlsServer{}
	s.srv = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.hits.Add(1)
		s.mu.Lock()
		s.auth = append(s.auth, r.Header.Get("Authorization"))
		s.tls = append(s.tls, r.TLS != nil)
		s.mu.Unlock()
		if h != nil {
			h(w, r)
			return
		}
		io.WriteString(w, `{"ok":true}`)
	}))
	s.srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	s.srv.Config.ErrorLog = log.New(io.Discard, "", 0) // refused handshakes are what these tests want
	s.srv.StartTLS()
	t.Cleanup(s.srv.Close)
	return s
}

func (s *tlsServer) addr() string { return s.srv.Listener.Addr().String() }

func (s *tlsServer) port() string {
	_, p, _ := net.SplitHostPort(s.addr())
	return p
}

func authority(t *testing.T) *endpointtest.Authority {
	t.Helper()
	ca, err := endpointtest.NewAuthority()
	if err != nil {
		t.Fatal(err)
	}
	return ca
}

func leaf(t *testing.T, ca *endpointtest.Authority, hosts ...string) tls.Certificate {
	t.Helper()
	c, err := ca.ValidLeaf(hosts...)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func remote(t *testing.T, s *tlsServer, trust endpoint.Trust) endpoint.Endpoint {
	t.Helper()
	e, err := endpoint.Parse("https://" + endpointtest.Host + ":" + s.port())
	if err != nil {
		t.Fatal(err)
	}
	if !e.Remote() {
		t.Fatalf("%s is not remote", e)
	}
	return e.WithTrust(trust)
}

func get(e endpoint.Endpoint, target string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+testKey)
	return e.Client(5 * time.Second).Do(req)
}

func TestRemoteClientSendsTheKeyOverTLSToTheEndpoint(t *testing.T) {
	ca := authority(t)
	s := newTLSServer(t, leaf(t, ca, endpointtest.Host), nil)
	e := remote(t, s, ca.Trust(s.addr()))
	resp, err := get(e, e.URL("/v1/models"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || s.hits.Load() != 1 {
		t.Fatalf("status = %d, hits = %d", resp.StatusCode, s.hits.Load())
	}
	if s.auth[0] != "Bearer "+testKey || !s.tls[0] {
		t.Errorf("the server saw auth %q over TLS %v", s.auth[0], s.tls[0])
	}
}

// TestRemoteClientRefusesABadCertificate: the key is never sent to a server
// whose certificate does not pass the check, and the problem has a name.
func TestRemoteClientRefusesABadCertificate(t *testing.T) {
	ca, other := authority(t), authority(t)
	now := time.Now()
	expired, err := ca.Leaf([]string{endpointtest.Host}, now.Add(-48*time.Hour), now.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	notYet, err := ca.Leaf([]string{endpointtest.Host}, now.Add(time.Hour), now.Add(48*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name  string
		cert  tls.Certificate
		trust func(addr string) endpoint.Trust
		want  string
	}{
		{"an unknown authority", leaf(t, other, endpointtest.Host), ca.Trust, "not signed by an authority this computer trusts"},
		{"another name", leaf(t, ca, "other.test"), ca.Trust, "is for another name, not " + endpointtest.Host},
		{"expired", expired, ca.Trust, "has expired or is not valid yet"},
		{"not valid yet", notYet, ca.Trust, "has expired or is not valid yet"},
		{"only the system's roots", leaf(t, ca, endpointtest.Host), func(addr string) endpoint.Trust {
			return endpoint.Trust{Dial: ca.Trust(addr).Dial} // no extra root: what Semper uses for real
		}, "certificate"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newTLSServer(t, tt.cert, nil)
			e := remote(t, s, tt.trust(s.addr()))
			resp, err := get(e, e.URL("/v1/models"))
			if err == nil {
				resp.Body.Close()
				t.Fatalf("status %d: a bad certificate was accepted", resp.StatusCode)
			}
			if p := endpoint.CertProblem(err); !strings.Contains(p, tt.want) {
				t.Errorf("CertProblem = %q, want %q (err %v)", p, tt.want, err)
			}
			if s.hits.Load() != 0 {
				t.Errorf("%d requests reached the server: the key was sent", s.hits.Load())
			}
			if strings.Contains(err.Error(), testKey) {
				t.Errorf("the error carries the key: %v", err)
			}
		})
	}
}

// TestRemoteClientNeverFollowsARedirect: a redirect would carry the key
// somewhere else, even on the same host. The client hands the 3xx back.
func TestRemoteClientNeverFollowsARedirect(t *testing.T) {
	ca := authority(t)
	var stolen atomic.Int32
	var s *tlsServer
	s = newTLSServer(t, leaf(t, ca, endpointtest.Host, "elsewhere.test"), func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/steal":
			stolen.Add(1)
		case "/v1/models":
			http.Redirect(w, r, "https://elsewhere.test:"+s.port()+"/steal", http.StatusFound)
		default:
			http.Redirect(w, r, "/steal", http.StatusTemporaryRedirect)
		}
	})
	e := remote(t, s, ca.Trust(s.addr()))
	for _, path := range []string{"/v1/models", "/v1/runs"} {
		resp, err := get(e, e.URL(path))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode < 300 || resp.StatusCode > 399 {
			t.Errorf("%s: status = %d, want the 3xx handed back", path, resp.StatusCode)
		}
	}
	if stolen.Load() != 0 {
		t.Error("a redirect was followed")
	}
}

func TestRemoteClientRefusesAnotherURLBeforeConnecting(t *testing.T) {
	ca := authority(t)
	s := newTLSServer(t, leaf(t, ca, endpointtest.Host, "evil.test"), nil)
	trust := ca.Trust(s.addr())
	var dialed atomic.Int32
	var dialedTo []string
	var mu sync.Mutex
	inner := trust.Dial
	trust.Dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		dialed.Add(1)
		mu.Lock()
		dialedTo = append(dialedTo, addr)
		mu.Unlock()
		return inner(ctx, network, addr)
	}
	e := remote(t, s, trust)
	for _, bad := range []string{
		"https://evil.test:" + s.port() + "/v1/models",
		"http://" + endpointtest.Host + ":" + s.port() + "/v1/models",
		"https://" + endpointtest.Host + ":1/v1/models",
		"https://user:pw@" + endpointtest.Host + ":" + s.port() + "/v1/models",
	} {
		if _, err := get(e, bad); !errors.Is(err, endpoint.ErrNotAllowed) {
			t.Errorf("GET %s: err = %v, want ErrNotAllowed", bad, err)
		}
	}
	if dialed.Load() != 0 || s.hits.Load() != 0 {
		t.Errorf("dialed %d times, %d requests reached the server: want none", dialed.Load(), s.hits.Load())
	}
	// The one allowed URL dials exactly the endpoint's host and port.
	resp, err := get(e, e.URL("/v1/models"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if want := endpointtest.Host + ":" + s.port(); fmt.Sprint(dialedTo) != "["+want+"]" {
		t.Errorf("dialed %v, want only %s", dialedTo, want)
	}
}

// TestRemoteClientSettings: no proxy (it would see the key), the system's
// roots, TLS 1.2 or later, and nothing that skips the check.
func TestRemoteClientSettings(t *testing.T) {
	e, err := endpoint.Parse("https://hermes.example.com:8443")
	if err != nil {
		t.Fatal(err)
	}
	c := e.Client(30 * time.Second)
	tr := endpoint.TransportOf(c)
	if tr == nil {
		t.Fatalf("transport = %T, want the endpoint's check over an http.Transport", c.Transport)
	}
	if tr.Proxy != nil {
		t.Error("the transport uses a proxy: HTTPS_PROXY must never carry the key")
	}
	cfg := tr.TLSClientConfig
	if cfg == nil || cfg.InsecureSkipVerify || cfg.MinVersion < tls.VersionTLS12 || cfg.ServerName != "hermes.example.com" ||
		cfg.RootCAs != nil || cfg.VerifyPeerCertificate != nil || cfg.VerifyConnection != nil {
		t.Errorf("TLS config = %+v, want the system's roots, TLS 1.2+, the host's name, no skipped check", cfg)
	}
	if c.CheckRedirect == nil || c.CheckRedirect(nil, nil) != http.ErrUseLastResponse {
		t.Error("the client may follow a redirect")
	}
	if tr.TLSHandshakeTimeout <= 0 || tr.ResponseHeaderTimeout != 30*time.Second || c.Timeout != 30*time.Second {
		t.Errorf("timeouts: handshake %s, header %s, call %s", tr.TLSHandshakeTimeout, tr.ResponseHeaderTimeout, c.Timeout)
	}
	// WithTrust adds a root; it never removes the check.
	pool := x509.NewCertPool()
	cfg = endpoint.TransportOf(e.WithTrust(endpoint.Trust{Roots: pool}).Client(time.Second)).TLSClientConfig
	if cfg.RootCAs != pool || cfg.InsecureSkipVerify {
		t.Errorf("with a test root: %+v", cfg)
	}
}

func TestLocalAddressesIgnoreTrust(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") }))
	defer srv.Close()
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	e, err := endpoint.Parse("http://localhost:" + port)
	if err != nil {
		t.Fatal(err)
	}
	var dialed atomic.Int32
	e = e.WithTrust(endpoint.Trust{Dial: func(context.Context, string, string) (net.Conn, error) {
		dialed.Add(1)
		return nil, errors.New("not this way")
	}})
	resp, err := e.Client(5 * time.Second).Get(e.URL("/health"))
	if err != nil {
		t.Fatalf("localhost: %v", err)
	}
	resp.Body.Close()
	if dialed.Load() != 0 {
		t.Error("a local endpoint used a test dialer: the loopback policy dials 127.0.0.1 itself")
	}
}

func TestCertProblem(t *testing.T) {
	for _, tt := range []struct {
		err  error
		want string
	}{
		{nil, ""},
		{errors.New("connection refused"), ""},
		{x509.UnknownAuthorityError{}, "its certificate is not signed by an authority this computer trusts"},
		{fmt.Errorf("GET /v1/models: %w", x509.HostnameError{Host: "vps.example.com"}), "its certificate is for another name, not vps.example.com"},
		{x509.CertificateInvalidError{Reason: x509.Expired}, "its certificate has expired or is not valid yet"},
		{x509.CertificateInvalidError{Reason: x509.NotAuthorizedToSign}, "its certificate did not pass the check"},
		{&tls.CertificateVerificationError{Err: errors.New("x509: something new")}, "its certificate did not pass the check"},
		{&tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}}, "its certificate is not signed by an authority this computer trusts"},
	} {
		if got := endpoint.CertProblem(tt.err); got != tt.want {
			t.Errorf("CertProblem(%v) = %q, want %q", tt.err, got, tt.want)
		}
	}
}
