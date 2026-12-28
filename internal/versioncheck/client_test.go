package versioncheck

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPolicyCheckURL(t *testing.T) {
	tests := []struct {
		name     string
		url      string
		loopback bool
		ok       bool
	}{
		{"the one URL", LatestURL, false, true},
		{"port 443 said out loud", "https://api.github.com:443" + LatestPath, false, true},
		{"plain http", "http://api.github.com" + LatestPath, false, false},
		{"another host", "https://github.com" + LatestPath, false, false},
		{"a look-alike host", "https://api.github.com.example.com" + LatestPath, false, false},
		{"another port", "https://api.github.com:8443" + LatestPath, false, false},
		{"user info", "https://me:secret@api.github.com" + LatestPath, false, false},
		{"a query", LatestURL + "?per_page=100", false, false},
		{"an empty query", LatestURL + "?", false, false},
		{"a fragment", LatestURL + "#x", false, false},
		{"another repository", "https://api.github.com/repos/someone/else/releases/latest", false, false},
		{"every release", "https://api.github.com/repos/dalton-hq/semper/releases", false, false},
		{"an escaped path", "https://api.github.com/repos/dalton-hq%2Fsemper/releases/latest", false, false},
		{"not a URL", "::", false, false},
		{"loopback, not allowed", "http://127.0.0.1:8080" + LatestPath, false, false},
		{"loopback in tests", "http://127.0.0.1:8080" + LatestPath, true, true},
		{"loopback, another path", "http://127.0.0.1:8080/x", true, false},
		{"another host in tests", "http://example.com" + LatestPath, true, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Policy{AllowLoopback: tt.loopback}.CheckURL(tt.url)
			if (err == nil) != tt.ok {
				t.Fatalf("CheckURL(%q) = %v, want ok %v", tt.url, err, tt.ok)
			}
			if err != nil && !errors.Is(err, ErrNotAllowed) {
				t.Errorf("err = %v, want ErrNotAllowed", err)
			}
		})
	}
}

func TestPolicyCheckRequest(t *testing.T) {
	get := func() *http.Request {
		r, _ := http.NewRequest(http.MethodGet, LatestURL, nil)
		r.Header.Set("User-Agent", "semper/0.1.0")
		return r
	}
	if err := (Policy{}).Check(get()); err != nil {
		t.Fatalf("the plain GET is refused: %v", err)
	}
	tests := map[string]func(*http.Request){
		"a POST":            func(r *http.Request) { r.Method = http.MethodPost },
		"a HEAD":            func(r *http.Request) { r.Method = http.MethodHead },
		"a token":           func(r *http.Request) { r.Header.Set("Authorization", "Bearer ghp_x") },
		"a cookie":          func(r *http.Request) { r.Header.Set("Cookie", "a=b") },
		"a proxy password":  func(r *http.Request) { r.Header.Set("Proxy-Authorization", "Basic x") },
		"a body":            func(r *http.Request) { r.Body = io.NopCloser(strings.NewReader("x")); r.ContentLength = 1 },
		"another host":      func(r *http.Request) { r.URL.Host = "evil.example.com" },
		"a query":           func(r *http.Request) { r.URL.RawQuery = "a=1" },
		"user info":         func(r *http.Request) { r.URL.User = url.UserPassword("me", "secret") },
		"a header of ours":  func(r *http.Request) { r.Header.Set("X-Semper-Agents", "7") },
		"a GitHub API flag": func(r *http.Request) { r.Header.Set("X-GitHub-Api-Version", "2022-11-28") },
	}
	for name, change := range tests {
		t.Run(name, func(t *testing.T) {
			r := get()
			change(r)
			if err := (Policy{}).Check(r); !errors.Is(err, ErrNotAllowed) {
				t.Errorf("Check = %v, want ErrNotAllowed", err)
			}
		})
	}
}

// fakeGitHub answers the one path like GitHub does, and records each request.
type fakeGitHub struct {
	srv  *httptest.Server
	hits atomic.Int32
	last atomic.Pointer[http.Request]
}

func newFakeGitHub(t *testing.T, h http.HandlerFunc) *fakeGitHub {
	t.Helper()
	f := &fakeGitHub{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.hits.Add(1)
		f.last.Store(r.Clone(context.Background()))
		h(w, r)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeGitHub) client(t *testing.T, timeout time.Duration) *Client {
	t.Helper()
	c, err := NewClient(ClientOptions{URL: f.srv.URL + LatestPath, Policy: Policy{AllowLoopback: true}, UserAgent: "semper/0.1.0", Timeout: timeout})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

const releaseJSON = `{
  "url": "https://api.github.com/repos/dalton-hq/semper/releases/1",
  "html_url": "https://github.com/dalton-hq/semper/releases/tag/v0.1.1",
  "tag_name": "v0.1.1",
  "name": "Semper 0.1.1: calmer Inbox",
  "draft": false,
  "prerelease": false,
  "published_at": "2026-12-14T09:00:00Z",
  "assets": [{"name": "Semper-mac-arm64.dmg"}],
  "body": "Notes"
}`

func TestLatestReadsTheRelease(t *testing.T) {
	f := newFakeGitHub(t, func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "logged_in", Value: "no"})
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, releaseJSON)
	})
	c := f.client(t, time.Second)
	for i := 0; i < 2; i++ { // twice: a cookie set by the first answer is never sent back
		rel, err := c.Latest(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		want := Release{Tag: "v0.1.1", Version: "0.1.1", Name: "Semper 0.1.1: calmer Inbox", PublishedAt: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)}
		if rel != want {
			t.Fatalf("Latest = %+v, want %+v", rel, want)
		}
	}
	r := f.last.Load()
	if r.Method != http.MethodGet || r.URL.Path != LatestPath || r.URL.RawQuery != "" {
		t.Errorf("request = %s %s?%s, want GET %s", r.Method, r.URL.Path, r.URL.RawQuery, LatestPath)
	}
	if r.ContentLength != 0 {
		t.Errorf("the GET carried a body of %d bytes", r.ContentLength)
	}
	// Nothing but the GET: the headers Semper sets, and Go's own.
	allowed := map[string]bool{"User-Agent": true, "Accept": true, "Accept-Encoding": true}
	for k := range r.Header {
		if !allowed[k] {
			t.Errorf("the GET carried %s: %q", k, r.Header.Get(k))
		}
	}
	if got := r.Header.Get("User-Agent"); got != "semper/0.1.0" {
		t.Errorf("User-Agent = %q, want semper/0.1.0", got)
	}
}

func TestLatestCarriesNoCredential(t *testing.T) {
	// A token in the environment, as a developer may have, never goes along.
	t.Setenv("GITHUB_TOKEN", "ghp_secret")
	t.Setenv("GH_TOKEN", "ghp_secret")
	f := newFakeGitHub(t, func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, releaseJSON) })
	if _, err := f.client(t, time.Second).Latest(context.Background()); err != nil {
		t.Fatal(err)
	}
	r := f.last.Load()
	for _, h := range []string{"Authorization", "Cookie", "Proxy-Authorization"} {
		if v := r.Header.Get(h); v != "" {
			t.Errorf("the GET carried %s: %q", h, v)
		}
	}
	if u, _, ok := r.BasicAuth(); ok {
		t.Errorf("the GET carried basic auth for %q", u)
	}
}

func TestLatestFollowsNoRedirect(t *testing.T) {
	other := newFakeGitHub(t, func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, releaseJSON) })
	for _, code := range []int{http.StatusMovedPermanently, http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			f := newFakeGitHub(t, func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, other.srv.URL+LatestPath, code)
			})
			_, err := f.client(t, time.Second).Latest(context.Background())
			if !errors.Is(err, ErrRedirect) {
				t.Errorf("Latest = %v, want ErrRedirect", err)
			}
		})
	}
	if n := other.hits.Load(); n != 0 {
		t.Errorf("the other host got %d requests, want 0", n)
	}
}

func TestLatestQuietFailures(t *testing.T) {
	tests := []struct {
		name string
		h    http.HandlerFunc
		want error
	}{
		{"404, the repository is private until launch", func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
		}, ErrNoRelease},
		{"403 with the rate limit spent", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("X-RateLimit-Remaining", "0")
			http.Error(w, `{"message":"API rate limit exceeded"}`, http.StatusForbidden)
		}, ErrRateLimited},
		{"429", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Retry-After", "60")
			http.Error(w, `{"message":"slow down"}`, http.StatusTooManyRequests)
		}, ErrRateLimited},
		{"a draft", func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, strings.Replace(releaseJSON, `"draft": false`, `"draft": true`, 1))
		}, ErrNoRelease},
		{"a pre-release", func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, strings.Replace(releaseJSON, `"prerelease": false`, `"prerelease": true`, 1))
		}, ErrNoRelease},
		{"a tag that is not a version", func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, strings.Replace(releaseJSON, `"v0.1.1"`, `"nightly"`, 1))
		}, ErrBadAnswer},
		{"not JSON", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "<html>") }, ErrBadAnswer},
		{"too large", func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, `{"tag_name":"v0.1.1","body":"`+strings.Repeat("x", MaxBody)+`"}`)
		}, ErrBadAnswer},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeGitHub(t, tt.h)
			_, err := f.client(t, time.Second).Latest(context.Background())
			if !errors.Is(err, tt.want) {
				t.Errorf("Latest = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestLatestServerError(t *testing.T) {
	f := newFakeGitHub(t, func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "down", http.StatusBadGateway) })
	_, err := f.client(t, time.Second).Latest(context.Background())
	var se *StatusError
	if !errors.As(err, &se) || se.Status != http.StatusBadGateway {
		t.Errorf("Latest = %v, want a StatusError 502", err)
	}
}

func TestLatestTimesOut(t *testing.T) {
	release := make(chan struct{})
	f := newFakeGitHub(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	defer close(release)
	start := time.Now()
	_, err := f.client(t, 50*time.Millisecond).Latest(context.Background())
	if err == nil {
		t.Fatal("Latest answered, want a timeout")
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("the timeout took %v", d)
	}
}

func TestLatestCleansTheName(t *testing.T) {
	long := strings.Repeat("é", 200)
	tests := map[string]string{
		"Semper\x00 0.1.1\u202e": "Semper 0.1.1",
		"  two\n\nlines \t ":     "two lines",
		long:                     strings.Repeat("é", MaxName),
		"":                       "",
	}
	for in, want := range tests {
		if got := cleanName(in); got != want {
			t.Errorf("cleanName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNewClientRefusesAnotherURL(t *testing.T) {
	for _, u := range []string{"https://evil.example.com" + LatestPath, "http://api.github.com" + LatestPath} {
		if _, err := NewClient(ClientOptions{URL: u}); !errors.Is(err, ErrNotAllowed) {
			t.Errorf("NewClient(%q) = %v, want ErrNotAllowed", u, err)
		}
	}
	c, err := NewClient(ClientOptions{UserAgent: "semper/0.1.0"})
	if err != nil {
		t.Fatal(err)
	}
	if c.URL() != LatestURL {
		t.Errorf("URL = %q, want %q", c.URL(), LatestURL)
	}
}

func TestUserAgent(t *testing.T) {
	if got := UserAgent("v0.1.0"); got != "semper/0.1.0" {
		t.Errorf("UserAgent = %q", got)
	}
	if got := UserAgent(""); got != "semper/dev" {
		t.Errorf("UserAgent = %q", got)
	}
}
