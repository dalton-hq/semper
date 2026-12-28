package siteicon

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/usage"
)

// A 1x1 PNG, an ICO header and an SVG: enough for the type checks.
var (
	pngBytes = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00\x1f\x15\xc4\x89\x00\x00\x00\rIDATx\x9cc\xf8\x0f\x00\x00\x01\x01\x00\x05\x18\xd8N\x00\x00\x00\x00IEND\xaeB`\x82")
	icoBytes = append([]byte("\x00\x00\x01\x00\x01\x00\x10\x10\x00\x00\x01\x00\x20\x00"), bytes.Repeat([]byte{0}, 64)...)
	svgBytes = []byte(`<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><circle cx="8" cy="8" r="6"/></svg>`)
)

// site is a fake web site on loopback, over TLS, that every host name
// resolves to in these tests. It records each request.
type site struct {
	*httptest.Server
	mu   sync.Mutex
	reqs []*http.Request
}

func (s *site) seen() []*http.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]*http.Request(nil), s.reqs...)
}

func (s *site) paths() []string {
	var out []string
	for _, r := range s.seen() {
		out = append(out, r.Host+r.URL.Path)
	}
	return out
}

func newSite(t *testing.T, h http.HandlerFunc) *site {
	t.Helper()
	s := &site{}
	s.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.reqs = append(s.reqs, r.Clone(context.Background()))
		s.mu.Unlock()
		h(w, r)
	}))
	t.Cleanup(s.Close)
	return s
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// service is a Service whose every host resolves to the fake site, and whose
// address guard lets loopback through, unless the test says otherwise.
func service(t *testing.T, s *site, mod func(*Options)) (*Service, *clock) {
	t.Helper()
	c := &clock{t: time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)}
	_, port, _ := net.SplitHostPort(s.Listener.Addr().String())
	tr := s.Client().Transport.(*http.Transport)
	o := Options{
		Dir:       t.TempDir(),
		Enabled:   true,
		UserAgent: "Semper/test",
		Now:       c.now,
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Meter:     usage.NewMeter(c.now),
		hooks: &hooks{
			resolve: func(context.Context, string) ([]netip.Addr, error) {
				return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
			},
			allow:   func(netip.Addr) bool { return true },
			port:    port,
			rootCAs: tr.TLSClientConfig.RootCAs,
		},
	}
	if mod != nil {
		mod(&o)
	}
	return New(o), c
}

func page(head string) string {
	return "<!doctype html><html><head><title>A site</title>" + head + "</head><body><p>Hello</p></body></html>"
}

func serve(w http.ResponseWriter, typ string, body []byte) {
	w.Header().Set("Content-Type", typ)
	w.Write(body)
}

func TestCleanHost(t *testing.T) {
	cases := []struct {
		in, want string
		ok       bool
	}{
		{"talks.example.com", "talks.example.com", true},
		{"Docs.Example.COM", "docs.example.com", true},
		{"example.com.", "example.com", true},
		{"xn--bcher-kva.example", "xn--bcher-kva.example", true},
		{"", "", false},
		{"localhost", "", false},
		{"app.localhost", "", false},
		{"printer.local", "", false},
		{"db.internal", "", false},
		{"1.0.0.127.in-addr.arpa", "", false},
		{"127.0.0.1", "", false},
		{"10.0.0.8", "", false},
		{"[::1]", "", false},
		{"::1", "", false},
		{"example.com:8443", "", false},
		{"user@example.com", "", false},
		{"example.com/path", "", false},
		{"exa mple.com", "", false},
		{"-bad.example.com", "", false},
		{"..", "", false},
		{"com", "", false},
		{"co.uk", "", false},
		{strings.Repeat("a", 64) + ".com", "", false},
		{"example.123", "", false},
	}
	for _, c := range cases {
		got, ok := CleanHost(c.in)
		if ok != c.ok || got != c.want {
			t.Errorf("CleanHost(%q) = %q, %v; want %q, %v", c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestRegistrable(t *testing.T) {
	cases := []struct {
		in, want string
		ok       bool
	}{
		{"stranger.example", "stranger.example", true},
		{"c2VjcmV0.stranger.example", "stranger.example", true},
		{"a.b.c.Stranger.Example.", "stranger.example", true},
		{"www.example.com", "example.com", true},
		{"secret.shop.co.uk", "shop.co.uk", true},
		{"secret.user.github.io", "user.github.io", true},
		// A public suffix is nobody's site.
		{"com", "", false},
		{"co.uk", "", false},
		{"github.io", "", false},
		// Under these a customer has the suffix itself, so the name in front of it
		// is one a stranger reads: *.compute.estate and *.platformsh.site.
		{"secret.stranger.compute.estate", "", false},
		{"secret.stranger.platformsh.site", "", false},
		{"localhost", "", false},
		{"10.0.0.8", "", false},
		{"example.com:8443", "", false},
		{"", "", false},
	}
	for _, c := range cases {
		got, ok := Registrable(c.in)
		if ok != c.ok || got != c.want {
			t.Errorf("Registrable(%q) = %q, %v; want %q, %v", c.in, got, ok, c.want, c.ok)
		}
	}
}

// TestALinksNameCarriesNothingOut: a link's host may be words an agent put
// there for whoever runs the domain. Only the domain is asked, looked up and
// kept, whatever the site answers, and every link to it shares the answer.
func TestALinksNameCarriesNothingOut(t *testing.T) {
	const secret = "c2vjcmv0"
	for name, page1 := range map[string]http.HandlerFunc{
		"an icon in the page": func(w http.ResponseWriter, _ *http.Request) {
			serve(w, "text/html", []byte(page(`<link rel="icon" href="/i.png">`)))
		},
		"a redirect": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://www.example.com/home", http.StatusFound)
		},
		"no page": http.NotFound,
	} {
		t.Run(name, func(t *testing.T) {
			s := newSite(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/":
					page1(w, r)
				case "/home":
					serve(w, "text/html", []byte(page(`<link rel="icon" href="i.png">`)))
				default:
					serve(w, "image/png", pngBytes)
				}
			})
			var mu sync.Mutex
			var asked []string
			dir := t.TempDir()
			svc, _ := service(t, s, func(o *Options) {
				o.Dir = dir
				o.hooks.resolve = func(_ context.Context, host string) ([]netip.Addr, error) {
					mu.Lock()
					asked = append(asked, host)
					mu.Unlock()
					return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
				}
			})
			if _, err := svc.Icon(context.Background(), secret+".example.com"); err != nil {
				t.Fatal(err)
			}
			n := len(s.seen())
			if n == 0 {
				t.Fatal("the site was not asked")
			}
			// A dial the client no longer needs may still be looking its name up.
			mu.Lock()
			out := slices.Clone(asked)
			mu.Unlock()
			for _, r := range s.seen() {
				out = append(out, r.Host, r.TLS.ServerName, r.URL.String(), fmt.Sprint(r.Header))
			}
			files, _ := os.ReadDir(dir)
			for _, f := range files {
				out = append(out, f.Name())
			}
			for _, a := range out {
				if strings.Contains(a, secret) {
					t.Errorf("the link's name went out or was kept: %s", a)
				}
			}
			if s.seen()[0].Host != "example.com" {
				t.Errorf("asked %s first", s.seen()[0].Host)
			}
			// Another link to the same domain asks nothing more.
			for _, h := range []string{"other.example.com", "example.com", secret + ".www.example.com"} {
				if _, err := svc.Icon(context.Background(), h); err != nil {
					t.Errorf("%s: %v", h, err)
				}
			}
			if got := len(s.seen()); got != n {
				t.Errorf("%d requests for more links to one domain, want none", got-n)
			}
		})
	}
	t.Run("a host with no domain to ask", func(t *testing.T) {
		s := newSite(t, func(w http.ResponseWriter, _ *http.Request) { serve(w, "image/png", pngBytes) })
		svc, _ := service(t, s, nil)
		for _, h := range []string{"github.io", "co.uk", "secret.stranger.compute.estate"} {
			if _, err := svc.Icon(context.Background(), h); !errors.Is(err, ErrNoIcon) {
				t.Errorf("%s: %v, want ErrNoIcon", h, err)
			}
		}
		if got := s.paths(); len(got) != 0 {
			t.Errorf("asked %v", got)
		}
	})
}

func TestPublicAddr(t *testing.T) {
	cases := map[string]bool{
		"93.184.216.34":       true,
		"2606:2800:220:1::1":  true,
		"127.0.0.1":           false,
		"127.8.9.10":          false,
		"::1":                 false,
		"10.1.2.3":            false,
		"172.16.0.1":          false,
		"192.168.1.1":         false,
		"169.254.169.254":     false, // cloud metadata
		"fe80::1":             false,
		"fc00::1":             false,
		"100.64.0.1":          false, // carrier-grade NAT
		"0.0.0.0":             false,
		"::":                  false,
		"224.0.0.1":           false,
		"255.255.255.255":     false,
		"198.18.0.1":          false,
		"192.0.2.1":           false,
		"240.0.0.1":           false,
		"::ffff:127.0.0.1":    false,
		"::ffff:10.0.0.1":     false,
		"64:ff9b::a00:1":      false, // NAT64 of 10.0.0.1
		"2002:a00:1::1":       false, // 6to4 of 10.0.0.1
		"2001:db8::1":         false,
		"::ffff:93.184.216.3": true,
	}
	for in, want := range cases {
		if got := publicAddr(netip.MustParseAddr(in)); got != want {
			t.Errorf("publicAddr(%s) = %v, want %v", in, got, want)
		}
	}
}

func TestIconFromTheLinkInThePageHead(t *testing.T) {
	s := newSite(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			serve(w, "text/html; charset=utf-8", []byte(page(`<link rel="stylesheet" href="/s.css"><link rel="icon" type="image/png" href="/static/icon-32.png" sizes="32x32">`)))
		case "/static/icon-32.png":
			serve(w, "image/png", pngBytes)
		default:
			http.NotFound(w, r)
		}
	})
	svc, _ := service(t, s, nil)
	icon, err := svc.Icon(context.Background(), "example.com")
	if err != nil {
		t.Fatal(err)
	}
	if icon.Type != "image/png" || !bytes.Equal(icon.Data, pngBytes) {
		t.Fatalf("icon = %s, %d bytes", icon.Type, len(icon.Data))
	}
	if got := strings.Join(s.paths(), " "); got != "example.com/ example.com/static/icon-32.png" {
		t.Fatalf("requests = %s", got)
	}
}

func TestIconPrefersAnSVGThenAppleTouchIcon(t *testing.T) {
	s := newSite(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			serve(w, "text/html", []byte(page(`<link rel="apple-touch-icon" href="/apple.png"><link rel="shortcut icon" href="/f.ico"><link rel="icon" type="image/svg+xml" href="/f.svg">`)))
		case "/f.svg":
			http.NotFound(w, r)
		case "/f.ico":
			serve(w, "image/x-icon", icoBytes)
		case "/apple.png":
			serve(w, "image/png", pngBytes)
		}
	})
	svc, _ := service(t, s, nil)
	icon, err := svc.Icon(context.Background(), "example.com")
	if err != nil {
		t.Fatal(err)
	}
	// The SVG first (gone here), then the page's other icon, before apple-touch-icon.
	if icon.Type != "image/x-icon" {
		t.Fatalf("type = %s", icon.Type)
	}
	if got := strings.Join(s.paths(), " "); got != "example.com/ example.com/f.svg example.com/f.ico" {
		t.Fatalf("requests = %s", got)
	}
}

func TestAppleTouchIconWhenThePageHasNoOtherIcon(t *testing.T) {
	s := newSite(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			serve(w, "text/html", []byte(page(`<link rel="apple-touch-icon" href="https://www.example.com/apple.png">`)))
		case "/apple.png":
			serve(w, "image/png", pngBytes)
		}
	})
	svc, _ := service(t, s, nil)
	if _, err := svc.Icon(context.Background(), "example.com"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(s.paths(), " "); got != "example.com/ www.example.com/apple.png" {
		t.Fatalf("requests = %s", got)
	}
}

func TestFaviconWhenThePageNamesNone(t *testing.T) {
	s := newSite(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			serve(w, "text/html", []byte(page("")))
		case "/favicon.ico":
			serve(w, "image/vnd.microsoft.icon", icoBytes)
		}
	})
	svc, _ := service(t, s, nil)
	icon, err := svc.Icon(context.Background(), "example.com")
	if err != nil {
		t.Fatal(err)
	}
	if icon.Type != "image/x-icon" {
		t.Fatalf("type = %s", icon.Type)
	}
	if got := strings.Join(s.paths(), " "); got != "example.com/ example.com/favicon.ico" {
		t.Fatalf("requests = %s", got)
	}
}

func TestSVGIsKeptAsSVG(t *testing.T) {
	s := newSite(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			serve(w, "text/html", []byte(page(`<link rel="icon" href="/i.svg">`)))
		case "/i.svg":
			serve(w, "image/svg+xml", svgBytes)
		}
	})
	svc, _ := service(t, s, nil)
	icon, err := svc.Icon(context.Background(), "example.com")
	if err != nil {
		t.Fatal(err)
	}
	if icon.Type != "image/svg+xml" {
		t.Fatalf("type = %s", icon.Type)
	}
}

func TestOnlyImagesAreKept(t *testing.T) {
	cases := map[string]struct {
		typ  string
		body []byte
	}{
		"an HTML page as the icon":      {"text/html", []byte(page(""))},
		"HTML that says it is an image": {"image/png", []byte(page(""))},
		"an SVG that is an HTML page":   {"image/svg+xml", []byte("<!doctype html><html><body><svg></svg></body></html>")},
		"a script":                      {"application/javascript", []byte("alert(1)")},
		"no type":                       {"", pngBytes},
		"an empty image":                {"image/png", nil},
		"a PNG said to be JSON":         {"application/json", pngBytes},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			s := newSite(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/" {
					serve(w, "text/html", []byte(page("")))
					return
				}
				if c.typ == "" {
					w.Header()["Content-Type"] = nil
				} else {
					w.Header().Set("Content-Type", c.typ)
				}
				w.Write(c.body)
			})
			svc, _ := service(t, s, nil)
			if _, err := svc.Icon(context.Background(), "example.com"); !errors.Is(err, ErrNoIcon) {
				t.Fatalf("err = %v, want ErrNoIcon", err)
			}
		})
	}
}

func TestIconsLargerThanTheCapAreRefused(t *testing.T) {
	big := append(append([]byte(nil), pngBytes...), bytes.Repeat([]byte{0}, MaxBytes)...)
	s := newSite(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			serve(w, "text/html", []byte(page("")))
		case "/favicon.ico":
			// No Content-Length: the cap holds while reading too.
			w.Header().Set("Content-Type", "image/png")
			w.(http.Flusher).Flush()
			w.Write(big)
		}
	})
	svc, _ := service(t, s, nil)
	if _, err := svc.Icon(context.Background(), "example.com"); !errors.Is(err, ErrNoIcon) {
		t.Fatalf("err = %v, want ErrNoIcon", err)
	}
}

func TestPrivateAddressesAreRefusedAfterResolving(t *testing.T) {
	for _, addr := range []string{"127.0.0.1", "10.0.0.5", "169.254.169.254", "::1", "fe80::1"} {
		t.Run(addr, func(t *testing.T) {
			s := newSite(t, func(w http.ResponseWriter, r *http.Request) { serve(w, "image/png", pngBytes) })
			svc, _ := service(t, s, func(o *Options) {
				// A public-looking name that resolves to a private address: the default guard.
				o.hooks.resolve = func(context.Context, string) ([]netip.Addr, error) {
					return []netip.Addr{netip.MustParseAddr(addr)}, nil
				}
				o.hooks.allow = nil
			})
			if _, err := svc.Icon(context.Background(), "example.com"); !errors.Is(err, ErrNoIcon) {
				t.Fatalf("err = %v, want ErrNoIcon", err)
			}
			if n := len(s.seen()); n != 0 {
				t.Fatalf("%d requests reached the site", n)
			}
		})
	}
}

func TestAMixOfAddressesUsesOnlyPublicOnes(t *testing.T) {
	var dialed []string
	s := newSite(t, func(w http.ResponseWriter, r *http.Request) {})
	svc, _ := service(t, s, func(o *Options) {
		o.hooks.resolve = func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("10.0.0.1"), netip.MustParseAddr("192.168.0.1")}, nil
		}
		o.hooks.allow = nil
		o.hooks.dialed = func(a string) { dialed = append(dialed, a) }
	})
	svc.Icon(context.Background(), "example.com")
	if len(dialed) != 0 {
		t.Fatalf("dialed %v", dialed)
	}
}

func TestRedirectsStayOnTheSameSite(t *testing.T) {
	s := newSite(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Host + r.URL.Path {
		case "example.com/":
			http.Redirect(w, r, "https://www.example.com/", http.StatusMovedPermanently)
		case "www.example.com/":
			serve(w, "text/html", []byte(page(`<link rel="icon" href="/i.png">`)))
		case "www.example.com/i.png":
			http.Redirect(w, r, "https://cdn.example.com/i.png", http.StatusFound)
		case "cdn.example.com/i.png":
			serve(w, "image/png", pngBytes)
		}
	})
	svc, _ := service(t, s, nil)
	if _, err := svc.Icon(context.Background(), "example.com"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(s.paths(), " "); got != "example.com/ www.example.com/ www.example.com/i.png cdn.example.com/i.png" {
		t.Fatalf("requests = %s", got)
	}
}

func TestRedirectsToAnotherSiteOrToHTTPAreRefused(t *testing.T) {
	for name, to := range map[string]string{
		"another site":    "https://tracker.example.net/i.png",
		"plain http":      "http://www.example.com/i.png",
		"a credential":    "https://user:pw@www.example.com/i.png",
		"another port":    "https://www.example.com:8443/i.png",
		"an address":      "https://127.0.0.1/i.png",
		"a lookalike":     "https://example.com.evil.example.org/i.png",
		"a public suffix": "https://co.uk/i.png",
	} {
		t.Run(name, func(t *testing.T) {
			s := newSite(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.Host + r.URL.Path {
				case "example.com/":
					serve(w, "text/html", []byte(page("")))
				case "example.com/favicon.ico":
					http.Redirect(w, r, to, http.StatusFound)
				default:
					serve(w, "image/png", pngBytes)
				}
			})
			svc, _ := service(t, s, nil)
			if _, err := svc.Icon(context.Background(), "example.com"); !errors.Is(err, ErrNoIcon) {
				t.Fatalf("err = %v, want ErrNoIcon", err)
			}
			if got := strings.Join(s.paths(), " "); got != "example.com/ example.com/favicon.ico" {
				t.Fatalf("requests = %s", got)
			}
		})
	}
}

func TestIconLinksOffTheSiteAreSkipped(t *testing.T) {
	s := newSite(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Host + r.URL.Path {
		case "example.com/":
			serve(w, "text/html", []byte(page(`<link rel="icon" href="https://cdn.example.net/i.png"><link rel="icon" href="http://example.com/i.png"><link rel="icon" href="data:image/png;base64,AAAA">`)))
		case "example.com/favicon.ico":
			serve(w, "image/x-icon", icoBytes)
		default:
			serve(w, "image/png", pngBytes)
		}
	})
	svc, _ := service(t, s, nil)
	if _, err := svc.Icon(context.Background(), "example.com"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(s.paths(), " "); got != "example.com/ example.com/favicon.ico" {
		t.Fatalf("requests = %s", got)
	}
}

func TestRequestsCarryNoCookieAndNoCredential(t *testing.T) {
	s := newSite(t, func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "track", Value: "me", Path: "/"})
		switch r.URL.Path {
		case "/":
			serve(w, "text/html", []byte(page(`<link rel="icon" href="/i.png">`)))
		case "/i.png":
			serve(w, "image/png", pngBytes)
		}
	})
	svc, _ := service(t, s, nil)
	if _, err := svc.Icon(context.Background(), "example.com"); err != nil {
		t.Fatal(err)
	}
	for _, r := range s.seen() {
		if r.Method != http.MethodGet {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		for _, h := range []string{"Cookie", "Authorization", "Proxy-Authorization", "Referer"} {
			if v := r.Header.Get(h); v != "" {
				t.Errorf("%s carried %s: %q", r.URL.Path, h, v)
			}
		}
		if ua := r.Header.Get("User-Agent"); ua != "Semper/test" {
			t.Errorf("User-Agent = %q", ua)
		}
	}
}

func TestASlowSiteTimesOut(t *testing.T) {
	release := make(chan struct{})
	s := newSite(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	defer close(release)
	svc, _ := service(t, s, func(o *Options) { o.Timeout = 100 * time.Millisecond })
	start := time.Now()
	if _, err := svc.Icon(context.Background(), "example.com"); !errors.Is(err, ErrNoIcon) {
		t.Fatalf("err = %v, want ErrNoIcon", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("took %s", d)
	}
}

func TestIconsAreCachedOnDiskWithATTL(t *testing.T) {
	s := newSite(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			serve(w, "text/html", []byte(page("")))
		case "/favicon.ico":
			serve(w, "image/png", pngBytes)
		}
	})
	dir := t.TempDir()
	svc, c := service(t, s, func(o *Options) { o.Dir = dir })
	for range 3 {
		if _, err := svc.Icon(context.Background(), "example.com"); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(s.seen()); n != 2 {
		t.Fatalf("%d requests, want 2", n)
	}
	// A new daemon reads the same folder.
	again, _ := service(t, s, func(o *Options) { o.Dir = dir; o.Now = c.now })
	if _, err := again.Icon(context.Background(), "example.com"); err != nil {
		t.Fatal(err)
	}
	if n := len(s.seen()); n != 2 {
		t.Fatalf("%d requests after a restart, want 2", n)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*"))
	if len(files) != 2 {
		t.Fatalf("files = %v", files)
	}
	c.add(TTL + time.Minute)
	if _, err := svc.Icon(context.Background(), "example.com"); err != nil {
		t.Fatal(err)
	}
	if n := len(s.seen()); n != 4 {
		t.Fatalf("%d requests after the TTL, want 4", n)
	}
}

func TestNoIconIsCachedToo(t *testing.T) {
	s := newSite(t, func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	svc, c := service(t, s, nil)
	for range 3 {
		if _, err := svc.Icon(context.Background(), "example.com"); !errors.Is(err, ErrNoIcon) {
			t.Fatalf("err = %v", err)
		}
	}
	if n := len(s.seen()); n != 2 {
		t.Fatalf("%d requests, want 2", n)
	}
	c.add(NegativeTTL + time.Minute)
	svc.Icon(context.Background(), "example.com")
	if n := len(s.seen()); n != 4 {
		t.Fatalf("%d requests after the negative TTL, want 4", n)
	}
}

func TestOneFetchPerHostAtATime(t *testing.T) {
	var hits atomic.Int32
	s := newSite(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		time.Sleep(50 * time.Millisecond)
		if r.URL.Path == "/favicon.ico" {
			serve(w, "image/png", pngBytes)
			return
		}
		serve(w, "text/html", []byte(page("")))
	})
	svc, _ := service(t, s, nil)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := svc.Icon(context.Background(), "example.com"); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if n := hits.Load(); n != 2 {
		t.Fatalf("%d requests, want 2", n)
	}
}

func TestOffFetchesNothing(t *testing.T) {
	s := newSite(t, func(w http.ResponseWriter, r *http.Request) { serve(w, "image/png", pngBytes) })
	var saved []bool
	svc, _ := service(t, s, func(o *Options) {
		o.Save = func(on bool) error { saved = append(saved, on); return nil }
	})
	st, err := svc.SetEnabled(false)
	if err != nil || st.Enabled {
		t.Fatalf("SetEnabled(false) = %+v, %v", st, err)
	}
	if _, err := svc.Icon(context.Background(), "example.com"); !errors.Is(err, ErrOff) {
		t.Fatalf("err = %v, want ErrOff", err)
	}
	if n := len(s.seen()); n != 0 {
		t.Fatalf("%d requests while off", n)
	}
	if st, _ := svc.SetEnabled(true); !st.Enabled {
		t.Fatal("not on again")
	}
	if fmt.Sprint(saved) != "[false true]" {
		t.Fatalf("saved %v", saved)
	}
}

func TestTheDemoFetchesNothing(t *testing.T) {
	s := newSite(t, func(w http.ResponseWriter, r *http.Request) { serve(w, "image/png", pngBytes) })
	svc, _ := service(t, s, func(o *Options) { o.NoFetch = "The demo shows no site icons." })
	if st := svc.Status(); !st.Enabled || st.WhyNot == "" {
		t.Fatalf("status = %+v", st)
	}
	if _, err := svc.Icon(context.Background(), "example.com"); !errors.Is(err, ErrOff) {
		t.Fatalf("err = %v, want ErrOff", err)
	}
	if n := len(s.seen()); n != 0 {
		t.Fatalf("%d requests in the demo", n)
	}
}

func TestCallsAreCounted(t *testing.T) {
	s := newSite(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			serve(w, "text/html", []byte(page(`<link rel="icon" href="/a/b.png">`)))
		case "/a/b.png":
			http.NotFound(w, r)
		case "/favicon.ico":
			serve(w, "image/png", pngBytes)
		}
	})
	m := usage.NewMeter(time.Now)
	svc, _ := service(t, s, func(o *Options) { o.Meter = m })
	if _, err := svc.Icon(context.Background(), "example.com"); err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for _, c := range m.Snapshot() {
		if c.Tool != UsageTool {
			t.Errorf("counted under %q", c.Tool)
		}
		got[c.Key] = c.N
	}
	want := map[string]int64{routePage: 1, routeIcon: 1, routeFavicon: 1}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("counts = %v, want %v", got, want)
	}
	keys := map[string]bool{}
	for _, c := range Usage("dev").Reads {
		keys[c.Key] = true
	}
	for k := range want {
		if !keys[k] {
			t.Errorf("%q is not declared", k)
		}
	}
}

func TestHandlerServesAnIconInert(t *testing.T) {
	s := newSite(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			serve(w, "text/html", []byte(page(`<link rel="icon" href="/i.svg">`)))
		case "/i.svg":
			serve(w, "image/svg+xml", svgBytes)
		}
	})
	svc, _ := service(t, s, nil)
	h := svc.Handler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, Path+"Example.com", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	hd := rec.Header()
	if hd.Get("Content-Type") != "image/svg+xml" || hd.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("headers %v", hd)
	}
	csp := hd.Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'none'", "sandbox"} {
		if !strings.Contains(csp, want) {
			t.Errorf("CSP %q lacks %q", csp, want)
		}
	}
	if strings.Contains(csp, "script-src") {
		t.Errorf("CSP %q lets scripts run", csp)
	}
	if !bytes.Equal(rec.Body.Bytes(), svgBytes) {
		t.Fatal("body differs")
	}
	if hd.Get("Cross-Origin-Resource-Policy") != "same-origin" {
		t.Errorf("CORP = %q", hd.Get("Cross-Origin-Resource-Policy"))
	}
}

func TestHandlerRefuses(t *testing.T) {
	s := newSite(t, func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	svc, _ := service(t, s, nil)
	h := svc.Handler()
	for _, c := range []struct {
		method, path string
		code         int
	}{
		{http.MethodGet, Path + "example.com", http.StatusNotFound},
		{http.MethodGet, Path + "127.0.0.1", http.StatusNotFound},
		{http.MethodGet, Path + "localhost", http.StatusNotFound},
		{http.MethodGet, Path + "a/b", http.StatusNotFound},
		{http.MethodGet, Path, http.StatusNotFound},
		{http.MethodPost, Path + "example.com", http.StatusMethodNotAllowed},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(c.method, c.path, nil))
		if rec.Code != c.code {
			t.Errorf("%s %s = %d, want %d", c.method, c.path, rec.Code, c.code)
		}
	}
	// Only example.com was asked, and only once (the miss is cached).
	if got := strings.Join(s.paths(), " "); got != "example.com/ example.com/favicon.ico" {
		t.Fatalf("requests = %s", got)
	}
}

func TestCacheFilesAreOnlyTheHosts(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "siteicons")
	s := newSite(t, func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	svc, _ := service(t, s, func(o *Options) { o.Dir = dir })
	svc.Icon(context.Background(), "../../etc/passwd")
	svc.Icon(context.Background(), "example.com")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if strings.Join(names, " ") != "example.com.json" {
		t.Fatalf("files = %v", names)
	}
	if fi, _ := os.Stat(dir); fi.Mode().Perm()&0o077 != 0 {
		t.Fatalf("folder mode %v", fi.Mode())
	}
}
