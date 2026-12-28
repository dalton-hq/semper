package siteicon

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/net/html"

	"github.com/dalton-hq/semper/internal/usage"
)

type certPool = *x509.CertPool

// The calls as Settings, Usage names them (DECISIONS 183).
const (
	routePage    = "GET /"
	routeIcon    = "GET <icon the page names>"
	routeFavicon = "GET /favicon.ico"
)

var errRefused = errors.New("refused")

// fetcher is the one HTTP client site icons use: its own, never a provider's.
type fetcher struct {
	o      Options
	hc     *http.Client
	count  usage.Counter
	guard  func(netip.Addr) bool
	lookup func(ctx context.Context, host string) ([]netip.Addr, error)
}

func newFetcher(o Options) *fetcher {
	f := &fetcher{o: o, count: usage.Counter{Meter: o.Meter, Tool: UsageTool}, guard: publicAddr, lookup: lookupHost}
	h := o.hooks
	var roots *x509.CertPool
	if h != nil {
		if h.resolve != nil {
			f.lookup = h.resolve
		}
		if h.allow != nil {
			f.guard = h.allow
		}
		roots = h.rootCAs
	}
	tr := &http.Transport{
		// Never a proxy from the environment: it would see every host, and dial past the guard.
		Proxy:                  nil,
		DialContext:            f.dial,
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots},
		TLSHandshakeTimeout:    o.Timeout,
		ResponseHeaderTimeout:  o.Timeout,
		MaxResponseHeaderBytes: 64 << 10,
		DisableCompression:     false,
		MaxIdleConns:           8,
		IdleConnTimeout:        o.Timeout * 10,
		ForceAttemptHTTP2:      true,
	}
	f.hc = &http.Client{
		Timeout:   o.Timeout,
		Transport: tr,
		// No Jar: a cookie a site sets is never sent back.
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 4 {
				return fmt.Errorf("%w: too many redirects", errRefused)
			}
			if err := allowedURL(req.URL, via[0].URL.Hostname()); err != nil {
				return err
			}
			// Nothing the first request carried goes on but the two headers Semper sets.
			for k := range req.Header {
				if k != "User-Agent" && k != "Accept" {
					req.Header.Del(k)
				}
			}
			return nil
		},
	}
	return f
}

func lookupHost(ctx context.Context, host string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

// dial resolves the host and connects only to a public address, the one it
// checked: a name that resolves to loopback, a private or a link-local
// address is refused, however the request got there.
func (f *fetcher) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := splitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if _, ok := CleanHost(host); !ok {
		return nil, fmt.Errorf("%w: host %q", errRefused, host)
	}
	if port != "443" {
		return nil, fmt.Errorf("%w: port %s", errRefused, port)
	}
	if h := f.o.hooks; h != nil && h.port != "" {
		port = h.port
	}
	addrs, err := f.lookup(ctx, host)
	if err != nil {
		return nil, err
	}
	d := net.Dialer{Timeout: f.o.Timeout}
	var last error = fmt.Errorf("%w: %s resolves to no public address", errRefused, host)
	for _, a := range addrs {
		if !f.guard(a) {
			continue
		}
		target := net.JoinHostPort(a.Unmap().String(), port)
		if h := f.o.hooks; h != nil && h.dialed != nil {
			h.dialed(target)
		}
		c, err := d.DialContext(ctx, network, target)
		if err == nil {
			return c, nil
		}
		last = err
	}
	return nil, last
}

// allowedURL says a request may go to u: https, port 443, no credential, a
// host Semper may ask, on the same site as the link's host.
func allowedURL(u *url.URL, site string) error {
	switch {
	case u.Scheme != "https":
		return fmt.Errorf("%w: scheme %q", errRefused, u.Scheme)
	case u.User != nil:
		return fmt.Errorf("%w: a credential in the address", errRefused)
	case u.Port() != "" && u.Port() != "443":
		return fmt.Errorf("%w: port %s", errRefused, u.Port())
	case !sameSite(u.Hostname(), site):
		return fmt.Errorf("%w: %s is not on %s's site", errRefused, u.Hostname(), site)
	}
	return nil
}

func (f *fetcher) get(ctx context.Context, u *url.URL, accept, route string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	if f.o.UserAgent != "" {
		req.Header.Set("User-Agent", f.o.UserAgent)
	}
	req.Header.Set("Accept", accept)
	f.count.Call(route)
	resp, err := f.hc.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return resp, nil
}

// icon asks the site's home page for the icons it names, tries them, then
// /favicon.ico.
func (f *fetcher) icon(ctx context.Context, host string) (Icon, error) {
	home := &url.URL{Scheme: "https", Host: host, Path: "/"}
	cands, base := f.pageIcons(ctx, home)
	var last error = errors.New("no icon")
	tried := map[string]bool{}
	n := 0
	for _, c := range cands {
		if n == maxCandidates {
			break
		}
		if allowedURL(c, host) != nil || tried[c.String()] {
			continue
		}
		tried[c.String()] = true
		n++
		icon, err := f.image(ctx, c, routeIcon)
		if err == nil {
			return icon, nil
		}
		last = err
	}
	fav := base.ResolveReference(&url.URL{Path: "/favicon.ico"})
	if tried[fav.String()] {
		return Icon{}, last
	}
	return f.image(ctx, fav, routeFavicon)
}

// candidate is one icon a page names.
type candidate struct {
	u     *url.URL
	rank  int // lower first: an SVG icon, another icon, an apple-touch-icon
	size  int // the largest of its sizes, 0 when it says none
	order int
}

// pageIcons is the icons the page's head names, best first, and the address
// the page was read from after its redirects. A page that does not load
// names none, and its host stays the base.
func (f *fetcher) pageIcons(ctx context.Context, home *url.URL) ([]*url.URL, *url.URL) {
	resp, err := f.get(ctx, home, "text/html,application/xhtml+xml", routePage)
	if err != nil {
		return nil, home
	}
	defer resp.Body.Close()
	base := resp.Request.URL
	mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if mt != "text/html" && mt != "application/xhtml+xml" {
		return nil, base
	}
	var cands []candidate
	z := html.NewTokenizer(io.LimitReader(resp.Body, MaxBytes))
	for len(cands) < 32 {
		tt := z.Next()
		if tt == html.ErrorToken {
			break
		}
		name, hasAttr := z.TagName()
		tag := string(name)
		if tt == html.EndTagToken && tag == "head" || tt == html.StartTagToken && tag == "body" {
			break
		}
		if (tt != html.StartTagToken && tt != html.SelfClosingTagToken) || tag != "link" || !hasAttr {
			continue
		}
		attrs := map[string]string{}
		for {
			k, v, more := z.TagAttr()
			attrs[string(k)] = string(v)
			if !more {
				break
			}
		}
		rank, ok := iconRank(attrs["rel"], attrs["type"], attrs["href"])
		if !ok {
			continue
		}
		u, err := base.Parse(strings.TrimSpace(attrs["href"]))
		if err != nil {
			continue
		}
		cands = append(cands, candidate{u: u, rank: rank, size: largestSize(attrs["sizes"]), order: len(cands)})
	}
	sort.SliceStable(cands, func(i, j int) bool {
		a, b := cands[i], cands[j]
		if a.rank != b.rank {
			return a.rank < b.rank
		}
		return sizeScore(a.size) < sizeScore(b.size)
	})
	out := make([]*url.URL, 0, len(cands))
	for _, c := range cands {
		out = append(out, c.u)
	}
	return out, base
}

// iconRank orders a <link>: 0 an SVG icon, 1 any other icon, 2 an
// apple-touch-icon. Not an icon, or a data: address: not ok.
func iconRank(rel, typ, href string) (int, bool) {
	if strings.TrimSpace(href) == "" || strings.HasPrefix(strings.ToLower(strings.TrimSpace(href)), "data:") {
		return 0, false
	}
	icon, apple := false, false
	for _, r := range strings.Fields(strings.ToLower(rel)) {
		switch r {
		case "icon":
			icon = true
		case "apple-touch-icon", "apple-touch-icon-precomposed":
			apple = true
		}
	}
	switch {
	case icon && (strings.EqualFold(typ, "image/svg+xml") || strings.HasSuffix(strings.ToLower(strings.SplitN(href, "?", 2)[0]), ".svg")):
		return 0, true
	case icon:
		return 1, true
	case apple:
		return 2, true
	}
	return 0, false
}

// largestSize reads sizes="16x16 32x32" as 32; "any" as a large size.
func largestSize(sizes string) int {
	best := 0
	for _, s := range strings.Fields(strings.ToLower(sizes)) {
		if s == "any" {
			return 512
		}
		w, _, ok := strings.Cut(s, "x")
		if n, err := strconv.Atoi(w); ok && err == nil && n > best {
			best = n
		}
	}
	return best
}

// sizeScore puts the icon nearest 32 px and not smaller first: it shows at
// 14 px, twice that on a sharp screen. No size sorts after sized ones.
func sizeScore(n int) int {
	switch {
	case n == 0:
		return 10_000
	case n >= 32:
		return n - 32
	default:
		return 1_000 + (32 - n)
	}
}

// image fetches one icon and keeps it only if it is an image: its type said
// so and its bytes agree, within MaxBytes.
func (f *fetcher) image(ctx context.Context, u *url.URL, route string) (Icon, error) {
	resp, err := f.get(ctx, u, "image/*", route)
	if err != nil {
		return Icon{}, err
	}
	defer resp.Body.Close()
	if resp.ContentLength > MaxBytes {
		return Icon{}, fmt.Errorf("%w: %d bytes", errRefused, resp.ContentLength)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxBytes+1))
	if err != nil {
		return Icon{}, err
	}
	if len(data) > MaxBytes {
		return Icon{}, fmt.Errorf("%w: larger than %d bytes", errRefused, MaxBytes)
	}
	typ, ok := imageType(resp.Header.Get("Content-Type"), data)
	if !ok {
		return Icon{}, fmt.Errorf("%w: not an image (%q)", errRefused, resp.Header.Get("Content-Type"))
	}
	return Icon{Type: typ, Data: data}, nil
}

// said are the types an answer may say it is.
var said = map[string]bool{
	"image/png": true, "image/x-icon": true, "image/vnd.microsoft.icon": true, "image/svg+xml": true,
	"image/gif": true, "image/jpeg": true, "image/webp": true,
}

// sniffed are the types Semper keeps, as Go reads them from the bytes.
var sniffed = map[string]bool{"image/png": true, "image/x-icon": true, "image/gif": true, "image/jpeg": true, "image/webp": true}

// imageType is the type an icon is kept and served with: the header must say
// an image, and the bytes must be one. An SVG must start as an SVG document.
func imageType(header string, data []byte) (string, bool) {
	if len(data) == 0 {
		return "", false
	}
	mt, _, err := mime.ParseMediaType(header)
	if err != nil || !said[mt] {
		return "", false
	}
	if mt == "image/svg+xml" {
		return mt, looksSVG(data)
	}
	got := http.DetectContentType(data)
	return got, sniffed[got]
}

// looksSVG says the document's first element is <svg>, after an XML
// declaration, comments, a doctype and white space.
func looksSVG(data []byte) bool {
	d := bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	for {
		d = bytes.TrimLeft(d, " \t\r\n")
		switch {
		case bytes.HasPrefix(d, []byte("<?")):
			i := bytes.Index(d, []byte("?>"))
			if i < 0 {
				return false
			}
			d = d[i+2:]
		case bytes.HasPrefix(d, []byte("<!--")):
			i := bytes.Index(d, []byte("-->"))
			if i < 0 {
				return false
			}
			d = d[i+3:]
		case len(d) >= 9 && bytes.EqualFold(d[:9], []byte("<!doctype")):
			if !bytes.Contains(bytes.ToLower(d[:min(len(d), 64)]), []byte("svg")) {
				return false
			}
			i := bytes.IndexByte(d, '>')
			if i < 0 {
				return false
			}
			d = d[i+1:]
		default:
			return len(d) > 4 && bytes.EqualFold(d[:4], []byte("<svg")) && (d[4] == ' ' || d[4] == '>' || d[4] == '\n' || d[4] == '\t' || d[4] == '\r' || d[4] == '/')
		}
	}
}
