package loopback

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseAcceptsLoopbackOnly(t *testing.T) {
	for _, tt := range []struct{ in, want string }{
		{"http://127.0.0.1:8642", "http://127.0.0.1:8642"},
		{"http://127.0.0.1:8642/", "http://127.0.0.1:8642"},
		{"http://localhost:8642", "http://localhost:8642"},
		{"HTTP://LocalHost:8642", "http://localhost:8642"},
		{"http://[::1]:8642", "http://[::1]:8642"},
		{"https://127.0.0.1:8443", "https://127.0.0.1:8443"},
		{"http://127.0.0.1", "http://127.0.0.1:80"},
		{"http://127.0.0.1:8642/p/alice", "http://127.0.0.1:8642/p/alice"},
		{"  http://127.0.0.1:8642  ", "http://127.0.0.1:8642"},
	} {
		e, err := Parse(tt.in)
		if err != nil {
			t.Errorf("Parse(%q): %v", tt.in, err)
			continue
		}
		if e.String() != tt.want {
			t.Errorf("Parse(%q) = %s, want %s", tt.in, e, tt.want)
		}
	}
}

func TestParseRefusesEverythingElse(t *testing.T) {
	for _, in := range []string{
		"",
		"127.0.0.1:8642",
		"http://example.com:8642",
		"http://hermes.local:8642",
		"http://10.0.0.5:8642",
		"http://192.168.1.2:8642",
		"http://0.0.0.0:8642",
		"http://[::]:8642",
		"http://localhost.evil.net:8642",
		"http://127.0.0.1.nip.io:8642",
		"http://user:pass@127.0.0.1:8642",
		"http://127.0.0.1:8642/?x=1",
		"http://127.0.0.1:8642/#frag",
		"ftp://127.0.0.1:8642",
		"ws://127.0.0.1:8642",
		"http://127.0.0.1:0",
		"http://127.0.0.1:99999",
		"http://127.0.0.1:8642/../etc",
	} {
		if e, err := Parse(in); err == nil {
			t.Errorf("Parse(%q) = %s, want a refusal", in, e)
		} else if !errors.Is(err, ErrNotAllowed) {
			t.Errorf("Parse(%q) err = %v, want ErrNotAllowed", in, err)
		}
	}
}

func TestWithoutGoesUpOneSegment(t *testing.T) {
	for _, tt := range []struct {
		in, want string
		ok       bool
	}{
		{"http://127.0.0.1:11434/v1", "http://127.0.0.1:11434", true},
		{"http://127.0.0.1:11434/v1/", "http://127.0.0.1:11434", true},
		{"http://127.0.0.1:8642/p/v1", "http://127.0.0.1:8642/p", true},
		{"http://127.0.0.1:11434", "", false},
		{"http://127.0.0.1:11434/dev1", "", false},
	} {
		e, err := Parse(tt.in)
		if err != nil {
			t.Fatal(err)
		}
		up, ok := e.Without("v1")
		if ok != tt.ok || ok && up.String() != tt.want {
			t.Errorf("%s without v1 = %s, %v; want %s", tt.in, up, ok, tt.want)
		}
	}
}

func TestCheckAllowsOnlyTheConfiguredEndpoint(t *testing.T) {
	e, err := Parse("http://127.0.0.1:8642/p/alice")
	if err != nil {
		t.Fatal(err)
	}
	for _, ok := range []string{
		"http://127.0.0.1:8642/p/alice/v1/runs",
		"http://127.0.0.1:8642/p/alice",
		e.URL("/api/sessions"),
	} {
		if err := e.Check(ok); err != nil {
			t.Errorf("Check(%q): %v", ok, err)
		}
	}
	for _, bad := range []string{
		"http://127.0.0.1:8643/p/alice/v1/runs",
		"http://localhost:8642/p/alice/v1/runs",
		"https://127.0.0.1:8642/p/alice/v1/runs",
		"http://127.0.0.1:8642/p/bob/v1/runs",
		"http://127.0.0.1:8642/p/alicex/v1/runs",
		"http://127.0.0.1:8642/v1/runs",
		"http://example.com:8642/p/alice/v1/runs",
		"http://u@127.0.0.1:8642/p/alice/v1/runs",
	} {
		if err := e.Check(bad); !errors.Is(err, ErrNotAllowed) {
			t.Errorf("Check(%q) = %v, want ErrNotAllowed", bad, err)
		}
	}
	if got := e.URL("/v1/runs/run_1/approval"); got != "http://127.0.0.1:8642/p/alice/v1/runs/run_1/approval" {
		t.Errorf("URL = %s", got)
	}
}

// TestClientNeverFollowsARedirect: a redirect would carry the API key
// somewhere else. The client hands the 3xx back instead.
func TestClientNeverFollowsARedirect(t *testing.T) {
	var hits atomic.Int32
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
	}))
	defer elsewhere.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL+"/steal", http.StatusFound)
	}))
	defer srv.Close()

	e, err := Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, e.URL("/v1/models"), nil)
	req.Header.Set("Authorization", "Bearer secret-key-123")
	resp, err := e.Client(5 * time.Second).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Errorf("status = %d, want the 302 handed back", resp.StatusCode)
	}
	if hits.Load() != 0 {
		t.Error("the redirect was followed")
	}
}

func TestClientNeverUsesAProxy(t *testing.T) {
	e, _ := Parse("http://127.0.0.1:8642")
	c, ok := e.Client(time.Second).Transport.(checked)
	if !ok || c.next.Proxy != nil {
		t.Errorf("transport = %#v, want no proxy: HTTP_PROXY must never see the key", e.Client(time.Second).Transport)
	}
}

// TestClientDialsOnlyTheLoopbackAddress: "localhost" is dialed as 127.0.0.1,
// whatever DNS or /etc/hosts say, and a request for another host is refused
// before any connection.
func TestClientDialsOnlyTheLoopbackAddress(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "ok")
	}))
	defer srv.Close()
	port := srv.URL[strings.LastIndex(srv.URL, ":")+1:]

	e, err := Parse("http://localhost:" + port)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := e.Client(5 * time.Second).Get(e.URL("/health"))
	if err != nil {
		t.Fatalf("localhost: %v", err)
	}
	resp.Body.Close()

	if _, err := e.Client(5 * time.Second).Get("http://example.com:" + port + "/health"); !errors.Is(err, ErrNotAllowed) {
		t.Errorf("another host: err = %v, want ErrNotAllowed", err)
	}
}
