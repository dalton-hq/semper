package oauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	neturl "net/url"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/dalton-hq/semper/internal/ident"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/usage"
)

// Fetcher reads a client's metadata document (CIMD): the JSON at the
// address that is its client_id.
type Fetcher interface {
	// Fetch reads it for platform p, whose row in Settings, Usage counts
	// the read.
	Fetch(ctx context.Context, p provider.ID, url string) (Client, error)
}

// MetadataCall is what each read of a client's metadata document counts as.
const MetadataCall = "GET <a client's metadata document>"

// maxDocument is how much of a metadata document Semper reads.
const maxDocument = 16 << 10

// HTTPFetcher reads metadata documents over https only, from public
// addresses only, without credentials or redirects, and keeps each for an
// hour. Which hosts it may ask is the platform's (connector.Platform's
// MetadataHosts), checked before it is called.
type HTTPFetcher struct {
	client  *http.Client
	version string

	mu     sync.Mutex
	cache  map[string]cached
	failed map[string]failure
	reads  map[provider.ID][]time.Time // the last minute's, by platform
	now    func() time.Time
}

// A stranger can name any address on a maker's site, and each is a request
// from the person's computer (DECISIONS 312): a failure is remembered for a
// minute, and a platform's documents are read a few times a minute at most.
const (
	failureKept      = time.Minute
	fetchesPerMinute = 10
)

type failure struct {
	err     error
	expires time.Time
}

// errTooMany: too many documents were asked for in the last minute.
var errTooMany = errors.New("too many client details asked for: try again in a minute")

type cached struct {
	c       Client
	expires time.Time
}

// NewHTTPFetcher returns a fetcher that names Semper's version.
func NewHTTPFetcher(version string) *HTTPFetcher {
	dialer := &net.Dialer{Timeout: 5 * time.Second, Control: publicOnly}
	tr := &http.Transport{DialContext: dialer.DialContext, TLSHandshakeTimeout: 5 * time.Second, ResponseHeaderTimeout: 5 * time.Second,
		MaxResponseHeaderBytes: 16 << 10, Proxy: nil}
	return &HTTPFetcher{version: version, cache: map[string]cached{}, failed: map[string]failure{}, reads: map[provider.ID][]time.Time{}, now: time.Now,
		client: &http.Client{Transport: tr, Timeout: 10 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// errPrivate: the address is this computer or a private network.
var errPrivate = errors.New("client details come only from public addresses")

// publicOnly refuses to connect anywhere but the public internet, so a
// client_id cannot point Semper at the person's own network.
func publicOnly(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return errPrivate
	}
	if !Public(ap.Addr()) {
		return errPrivate
	}
	return nil
}

// cgnat is 100.64.0.0/10, where Tailscale's own addresses are.
var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// Public reports whether an address is on the public internet.
func Public(a netip.Addr) bool {
	a = a.Unmap()
	return a.IsValid() && a.IsGlobalUnicast() && !a.IsPrivate() && !a.IsLoopback() && !a.IsLinkLocalUnicast() && !cgnat.Contains(a)
}

// kept answers from what Semper read or tried before: done says no read is
// needed now. When the platform's reads are used up, details past their hour
// still serve. A read that goes on is counted here.
func (f *HTTPFetcher) kept(p provider.ID, url string) (c Client, err error, done bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := f.now()
	old, had := f.cache[url]
	if had && now.Before(old.expires) {
		return old.c, nil, true
	}
	for u, x := range f.failed {
		if !now.Before(x.expires) {
			delete(f.failed, u)
		}
	}
	if x, ok := f.failed[url]; ok {
		return Client{}, x.err, true
	}
	recent := slices.DeleteFunc(f.reads[p], func(at time.Time) bool { return now.Sub(at) >= time.Minute })
	if len(recent) >= fetchesPerMinute {
		f.reads[p] = recent
		if had {
			return old.c, nil, true
		}
		return Client{}, errTooMany, true
	}
	f.reads[p] = append(recent, now)
	return Client{}, nil, false
}

// Fetch reads one document.
func (f *HTTPFetcher) Fetch(ctx context.Context, p provider.ID, url string) (Client, error) {
	if c, err, done := f.kept(p, url); done {
		return c, err
	}
	c, err := f.read(ctx, p, url)
	f.mu.Lock()
	defer f.mu.Unlock()
	if err != nil {
		if ctx.Err() == nil { // the caller hanging up says nothing of the address
			f.failed[url] = failure{err: err, expires: f.now().Add(failureKept)}
		}
		return Client{}, err
	}
	f.cache[url] = cached{c: c, expires: f.now().Add(time.Hour)}
	return c, nil
}

func (f *HTTPFetcher) read(ctx context.Context, p provider.ID, url string) (Client, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return Client{}, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", ident.UserAgent(f.version))
	usage.Counter{Tool: string(p)}.Call(MetadataCall)
	res, err := f.client.Do(req)
	if err != nil {
		var ue *neturl.Error
		if errors.As(err, &ue) {
			err = ue.Err // it repeats the address, a stranger's text
		}
		return Client{}, fmt.Errorf("read client details: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return Client{}, fmt.Errorf("read client details: HTTP %d", res.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, maxDocument+1))
	if err != nil {
		return Client{}, fmt.Errorf("read client details: %w", err)
	}
	if len(b) > maxDocument {
		return Client{}, errors.New("the client's details are too long")
	}
	return ParseDocument(url, b)
}

// ParseDocument checks a metadata document: JSON whose client_id is its
// own address exactly, with at least one redirect address.
func ParseDocument(url string, b []byte) (Client, error) {
	var doc struct {
		ClientID     string   `json:"client_id"`
		ClientName   string   `json:"client_name"`
		RedirectURIs []string `json:"redirect_uris"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return Client{}, errors.New("the client's details are not JSON")
	}
	if doc.ClientID != url {
		return Client{}, errors.New("the client's details name another client")
	}
	if len(doc.RedirectURIs) == 0 || len(doc.RedirectURIs) > 10 {
		return Client{}, errors.New("the client's details give no return address")
	}
	name := clean(doc.ClientName, 80)
	if name == "" {
		name = hostOf(url)
	}
	return Client{ID: url, Name: name, RedirectURIs: doc.RedirectURIs}, nil
}
