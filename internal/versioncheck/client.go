package versioncheck

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/dalton-hq/semper/internal/usage"
)

// Where Semper asks, and where it sends a person to download.
const (
	// Host is the only host the check talks to.
	Host = "api.github.com"
	// LatestPath is the newest published release. GitHub leaves drafts and
	// pre-releases out of it, so neither is ever announced (RELEASING 10).
	LatestPath = "/repos/dalton-hq/semper/releases/latest"
	// LatestURL is the one URL the check sends a request to.
	LatestURL = "https://" + Host + LatestPath
	// ReleasePage is where the app's link goes. A fixed address, never one
	// from GitHub's answer.
	ReleasePage = "https://github.com/dalton-hq/semper/releases/latest"

	// DefaultTimeout bounds the one call.
	DefaultTimeout = 10 * time.Second
	// MaxBody is the largest answer Semper reads. A release with its notes
	// and assets is a few tens of KB.
	MaxBody = 1 << 20
	// MaxName is how many characters of the release's name Semper keeps.
	MaxName = 120

	accept = "application/vnd.github+json"
)

var (
	// ErrNotAllowed means a request would go somewhere, or carry something,
	// the policy does not allow. Nothing was sent.
	ErrNotAllowed = errors.New("the version check may only GET " + LatestURL)
	// ErrNoRelease means there is no published release to compare with: a
	// 404 (the repository is private until launch, or nothing is published),
	// or an answer that is a draft or a pre-release.
	ErrNoRelease = errors.New("no published release")
	// ErrRateLimited means GitHub asked Semper to wait.
	ErrRateLimited = errors.New("GitHub's rate limit")
	// ErrRedirect means GitHub answered with a redirect, which Semper never follows.
	ErrRedirect = errors.New("GitHub answered with a redirect, which Semper never follows")
	// ErrBadAnswer means the answer did not read as a release.
	ErrBadAnswer = errors.New("GitHub's answer is not a release Semper can read")
)

// StatusError is any other answer that is not a 200.
type StatusError struct{ Status int }

func (e *StatusError) Error() string { return fmt.Sprintf("GitHub answered HTTP %d", e.Status) }

// Policy decides what the check may send (DECISIONS 157): a GET to LatestURL
// over https on port 443, with a User-Agent and an Accept header and nothing
// else: no credential, no cookie, no body, no query.
type Policy struct {
	// AllowLoopback lets tests talk to a fake GitHub on this computer, on
	// LatestPath only. Set it in code, never from the environment or a flag.
	AllowLoopback bool
}

// CheckURL returns nil when rawURL is the one URL the check may ask.
func (p Policy) CheckURL(rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return deny("not an absolute URL")
	}
	return p.checkURL(u)
}

func (p Policy) checkURL(u *url.URL) error {
	host := strings.ToLower(u.Hostname())
	switch {
	case u.User != nil:
		return deny("the URL has user info")
	case u.RawQuery != "" || u.ForceQuery:
		return deny("the URL has a query")
	case u.Fragment != "":
		return deny("the URL has a fragment")
	case u.Path != LatestPath || (u.RawPath != "" && u.RawPath != LatestPath):
		return deny("not " + LatestPath)
	}
	if p.AllowLoopback && (host == "127.0.0.1" || host == "::1" || host == "localhost") && (u.Scheme == "http" || u.Scheme == "https") {
		return nil
	}
	switch {
	case u.Scheme != "https":
		return deny("not https")
	case u.Port() != "" && u.Port() != "443":
		return deny("not port 443")
	case host != Host:
		return deny("not " + Host)
	}
	return nil
}

// allowedHeaders are the only headers the check sends. Go's transport adds
// Accept-Encoding itself.
var allowedHeaders = map[string]bool{"User-Agent": true, "Accept": true, "Accept-Encoding": true}

// Check returns nil when r may go: a GET of the one URL with no body and no
// header but User-Agent and Accept.
func (p Policy) Check(r *http.Request) error {
	if r.Method != http.MethodGet {
		return deny("not a GET")
	}
	if r.Body != nil && r.Body != http.NoBody || r.ContentLength != 0 {
		return deny("the request has a body")
	}
	for k := range r.Header {
		if !allowedHeaders[http.CanonicalHeaderKey(k)] {
			return deny("the request carries " + http.CanonicalHeaderKey(k))
		}
	}
	return p.checkURL(r.URL)
}

func deny(why string) error { return fmt.Errorf("%w: %s", ErrNotAllowed, why) }

// Release is the newest published release, as Semper keeps it.
type Release struct {
	Tag         string    // "v0.1.1"
	Version     string    // "0.1.1"
	Name        string    // its title on GitHub, plain text, at most MaxName characters; may be empty
	PublishedAt time.Time // zero when GitHub did not say
	// Off is the notes' semper-provider-off lines, one per line as
	// "<provider>\t<reason>" (DECISIONS 181). ProvidersOff reads it.
	Off string
}

// ClientOptions configures a Client.
type ClientOptions struct {
	// URL is where to ask. Empty means LatestURL; anything else must pass
	// Policy (tests point it at a fake GitHub on loopback).
	URL       string
	Policy    Policy
	UserAgent string // UserAgent(version)
	Timeout   time.Duration
	// Meter counts the call for Settings, Usage (DECISIONS 183). nil is
	// usage.Default.
	Meter *usage.Meter
}

// Client asks GitHub for the newest release, with one GET. No cookie jar, no
// credential, no redirects; every request is checked before it is sent.
type Client struct {
	url, ua string
	hc      *http.Client
	meter   *usage.Meter
}

// NewClient returns a client. It refuses a URL the policy does not allow.
func NewClient(o ClientOptions) (*Client, error) {
	if o.URL == "" {
		o.URL = LatestURL
	}
	if err := o.Policy.CheckURL(o.URL); err != nil {
		return nil, err
	}
	if o.Timeout <= 0 {
		o.Timeout = DefaultTimeout
	}
	if o.UserAgent == "" {
		o.UserAgent = UserAgent("")
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.ResponseHeaderTimeout = o.Timeout
	hc := &http.Client{
		Timeout:   o.Timeout,
		Transport: checked{policy: o.Policy, next: tr},
		// No Jar: a cookie GitHub sets is never sent back.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return &Client{url: o.URL, ua: o.UserAgent, hc: hc, meter: o.Meter}, nil
}

// URL is where the client asks.
func (c *Client) URL() string { return c.url }

// UserAgent is the one thing the check says about itself: "semper/0.1.0".
func UserAgent(running string) string { return "semper/" + Shown(running) }

// checked refuses any request the policy does not allow, before connecting.
type checked struct {
	policy Policy
	next   http.RoundTripper
}

func (c checked) RoundTrip(r *http.Request) (*http.Response, error) {
	if err := c.policy.Check(r); err != nil {
		return nil, err
	}
	return c.next.RoundTrip(r)
}

type releaseAnswer struct {
	TagName     string    `json:"tag_name"`
	Name        string    `json:"name"`
	Draft       bool      `json:"draft"`
	Prerelease  bool      `json:"prerelease"`
	PublishedAt time.Time `json:"published_at"`
	Body        string    `json:"body"`
}

// request is the one request the check sends, with its two headers.
func (c *Client) request(ctx context.Context) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", c.ua)
	req.Header.Set("Accept", accept)
	return req, nil
}

// Latest asks for the newest published release.
func (c *Client) Latest(ctx context.Context) (Release, error) {
	req, err := c.request(ctx)
	if err != nil {
		return Release{}, fmt.Errorf("ask GitHub: %w", err)
	}
	usage.Counter{Meter: c.meter, Tool: UsageTool, Routes: []string{latestRoute}}.Route(req.Method, LatestPath)
	resp, err := c.hc.Do(req)
	if err != nil {
		return Release{}, fmt.Errorf("ask GitHub: %w", err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return Release{}, ErrRedirect
	case resp.StatusCode == http.StatusNotFound:
		return Release{}, ErrNoRelease
	case resp.StatusCode == http.StatusTooManyRequests,
		resp.StatusCode == http.StatusForbidden && resp.Header.Get("X-RateLimit-Remaining") == "0":
		return Release{}, ErrRateLimited
	case resp.StatusCode != http.StatusOK:
		return Release{}, &StatusError{Status: resp.StatusCode}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxBody+1))
	if err != nil {
		return Release{}, fmt.Errorf("read GitHub's answer: %w", err)
	}
	if len(body) > MaxBody {
		return Release{}, fmt.Errorf("%w: larger than %d bytes", ErrBadAnswer, MaxBody)
	}
	var r releaseAnswer
	if err := json.Unmarshal(body, &r); err != nil {
		return Release{}, fmt.Errorf("%w: %v", ErrBadAnswer, err)
	}
	if r.Draft || r.Prerelease {
		return Release{}, ErrNoRelease
	}
	v, ok := Parse(r.TagName)
	if !ok {
		return Release{}, fmt.Errorf("%w: the tag %q is not a version", ErrBadAnswer, cleanName(r.TagName))
	}
	return Release{Tag: r.TagName, Version: v.String(), Name: cleanName(r.Name), PublishedAt: r.PublishedAt.UTC(), Off: offLines(r.Body)}, nil
}

// cleanName keeps a release's title as one line of plain text: no control
// or format characters, spaces folded, at most MaxName characters.
func cleanName(s string) string { return cleanText(s, MaxName) }

// cleanText keeps s as one line of plain text: no control or format
// characters, spaces folded, at most max characters.
func cleanText(s string, max int) string {
	var b strings.Builder
	space := false
	for _, r := range s {
		switch {
		case unicode.IsSpace(r):
			space = b.Len() > 0
			continue
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r), r == utf8.RuneError:
			continue
		}
		if space {
			b.WriteByte(' ')
			space = false
		}
		b.WriteRune(r)
	}
	out := b.String()
	if utf8.RuneCountInString(out) > max {
		out = string([]rune(out)[:max])
	}
	return out
}
