package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sync"
	"time"
)

// PageSession is a sign-in held the way Semper's page holds one (Guard): the
// cookie, the key, and the run of Semper its proofs are for. The lab and the
// tests use it as the transport of their calls, in place of a browser. It
// talks to one address, the link's.
type PageSession struct {
	base, key string
	cookies   []*http.Cookie
	next      http.RoundTripper

	mu  sync.Mutex
	run string
}

var pageKeyInPage = regexp.MustCompile(`data-key="([A-Za-z0-9_-]{43})"`)

// OpenPage follows a one-time sign-in link, as `semper open` has a browser do.
func OpenPage(ctx context.Context, link string) (*PageSession, error) {
	u, err := url.Parse(link)
	if err != nil {
		return nil, errors.New("the sign-in link is not an address")
	}
	p := &PageSession{base: u.Scheme + "://" + u.Host, next: http.DefaultTransport}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	res, err := p.get(ctx, link)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if err != nil {
		return nil, fmt.Errorf("read the sign-in page: %w", err)
	}
	m := pageKeyInPage.FindSubmatch(body)
	if res.StatusCode != http.StatusOK || m == nil {
		return nil, fmt.Errorf("signing in gave no session (%d)", res.StatusCode)
	}
	p.key = string(m[1])
	for _, c := range res.Cookies() {
		if c.MaxAge >= 0 {
			p.cookies = append(p.cookies, &http.Cookie{Name: c.Name, Value: c.Value})
		}
	}
	res, err = p.get(ctx, p.base+SessionPath)
	if err != nil {
		return nil, err
	}
	res.Body.Close()
	p.run = res.Header.Get(RunHeader)
	return p, nil
}

func (p *PageSession) get(ctx context.Context, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, errors.New("the sign-in link is not an address")
	}
	res, err := p.next.RoundTrip(req)
	if err != nil {
		return nil, fmt.Errorf("reach Semper: %w", err)
	}
	return res, nil
}

// Cookies are the half a browser sends to every port on 127.0.0.1.
func (p *PageSession) Cookies() []*http.Cookie { return p.cookies }

// RoundTrip sends a call as the page does. After a restart of Semper it makes
// its proof again, for the new run, and sends the call once more.
func (p *PageSession) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme+"://"+r.URL.Host != p.base {
		return nil, errors.New("this sign-in is for " + p.base)
	}
	p.mu.Lock()
	run := p.run
	p.mu.Unlock()
	res, err := p.next.RoundTrip(p.signed(r, run))
	if err != nil || res.StatusCode != http.StatusUnauthorized {
		return res, err
	}
	now := res.Header.Get(RunHeader)
	if now == "" || now == run || (r.Body != nil && r.GetBody == nil) {
		return res, nil
	}
	p.mu.Lock()
	p.run = now
	p.mu.Unlock()
	again := p.signed(r, now)
	if r.GetBody != nil {
		if again.Body, err = r.GetBody(); err != nil {
			return res, nil
		}
	}
	res.Body.Close()
	return p.next.RoundTrip(again)
}

func (p *PageSession) signed(r *http.Request, run string) *http.Request {
	r = r.Clone(r.Context())
	for _, c := range p.cookies {
		r.AddCookie(c)
	}
	r.Header.Set("Origin", p.base)
	r.Header.Set(ProofHeader, Proof(p.key, run))
	return r
}
