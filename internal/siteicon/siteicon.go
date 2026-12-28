// Package siteicon gets a web site's own icon for the links Semper shows
// (DECISIONS 195, ARCHITECTURE 14.4). A link to a site with no curated mark
// shows the icon the site itself publishes, fetched by the daemon and kept on
// disk, never through a third-party favicon service, which would learn every
// link the person is shown.
//
// Links come from agents, and a host is words too: https://<secret>.stranger.example
// would hand the secret to stranger.example the moment the link shows, with no
// click. So the daemon asks only the registrable domain (Registrable), and
// nothing else of a link ever leaves.
//
// The fetch is a plain GET on a client of its own: no cookie jar, no
// credential, no proxy, https only, redirects only within the same
// registrable domain, and never to a loopback, private or link-local address,
// checked on the address actually dialed after DNS resolution. Each request
// has 3 s and at most 256 KB, and only an image is kept. The page's
// <link rel="icon"> and apple-touch-icon come first, then /favicon.ico.
//
// Settings' "Show site icons on links" turns it off (config.toml); off, the
// daemon asks no site for anything and the app draws its neutral glyph.
package siteicon

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/publicsuffix"

	"github.com/dalton-hq/semper/internal/usage"
)

const (
	// Timeout is how long one request may take, from dialing to the last byte.
	Timeout = 3 * time.Second
	// MaxBytes is the most one answer may hold: a page's head or an icon.
	MaxBytes = 256 << 10
	// TTL is how long a fetched icon is kept before the site is asked again.
	TTL = 7 * 24 * time.Hour
	// NegativeTTL is how long "this site has no icon Semper can show" is kept.
	NegativeTTL = 24 * time.Hour
	// Path is where the daemon serves icons: /siteicons/<host>.
	Path = "/siteicons/"

	// fetchers is how many sites are asked at once.
	fetchers = 4
	// maxCandidates is how many icons the page names that are tried before /favicon.ico.
	maxCandidates = 3
)

var (
	// ErrOff is the answer while the switch is off, or where icons are never fetched (the demo).
	ErrOff = errors.New("site icons are off")
	// ErrNoIcon is the answer for a site with no icon Semper can show, or one it may not ask.
	ErrNoIcon = errors.New("no site icon")
)

// Icon is a site's icon as kept: its type, read from its bytes, and the bytes.
type Icon struct {
	Type string
	Data []byte
}

// Status is the switch as the app shows it.
type Status struct {
	Enabled bool
	// WhyNot says why icons are never fetched here even while on (the demo). Empty otherwise.
	WhyNot string
}

// Options configures a Service.
type Options struct {
	// Dir is the cache folder, created 0700. Empty keeps nothing on disk.
	Dir string
	// Enabled is the switch as config.toml has it: on unless turned off.
	Enabled bool
	// Save keeps the switch (config.toml). nil keeps it in memory only.
	Save func(on bool) error
	// NoFetch, when set, says why this Semper never fetches (the demo).
	NoFetch string
	// UserAgent names Semper to the site.
	UserAgent string
	// Timeout per request. 0 is Timeout.
	Timeout time.Duration
	Now     func() time.Time
	Logger  *slog.Logger
	// Meter counts the calls for Settings, Usage. nil is usage.Default.
	Meter *usage.Meter

	hooks *hooks
}

// hooks are the tests' way in: a fake DNS, a guard that lets loopback
// through, the fake site's port and its certificate.
type hooks struct {
	resolve func(ctx context.Context, host string) ([]netip.Addr, error)
	allow   func(netip.Addr) bool
	port    string
	rootCAs certPool
	dialed  func(addr string)
}

// Service fetches, keeps and serves site icons.
type Service struct {
	o      Options
	client *fetcher
	sem    chan struct{}

	mu       sync.Mutex
	enabled  bool
	inflight map[string]*call
}

type call struct {
	done chan struct{}
	icon Icon
	err  error
}

// New returns a Service.
func New(o Options) *Service {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	if o.Timeout <= 0 {
		o.Timeout = Timeout
	}
	return &Service{o: o, client: newFetcher(o), sem: make(chan struct{}, fetchers), enabled: o.Enabled, inflight: map[string]*call{}}
}

// Status is the switch and why icons are not fetched here, if they are not.
func (s *Service) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Status{Enabled: s.enabled, WhyNot: s.o.NoFetch}
}

// SetEnabled turns site icons on or off and keeps the choice. Off asks no
// site for anything from then on.
func (s *Service) SetEnabled(on bool) (Status, error) {
	if s.o.Save != nil {
		if err := s.o.Save(on); err != nil {
			return s.Status(), err
		}
	}
	s.mu.Lock()
	s.enabled = on
	s.mu.Unlock()
	return s.Status(), nil
}

// Icon is the icon of the site rawHost is on: from the cache while it is
// fresh, else fetched once for every caller waiting on the same site. The
// site's registrable domain is all that is asked, waited on and kept, so
// every link to one site shares one answer. ErrOff while off, ErrNoIcon for a
// host Semper may not ask or a site that has no icon it can show.
func (s *Service) Icon(ctx context.Context, rawHost string) (Icon, error) {
	if st := s.Status(); !st.Enabled || st.WhyNot != "" {
		return Icon{}, ErrOff
	}
	host, ok := Registrable(rawHost)
	if !ok {
		return Icon{}, ErrNoIcon
	}
	if e, ok := s.cached(host); ok {
		return e.icon, e.err
	}

	s.mu.Lock()
	if c, ok := s.inflight[host]; ok {
		s.mu.Unlock()
		select {
		case <-c.done:
			return c.icon, c.err
		case <-ctx.Done():
			return Icon{}, ctx.Err()
		}
	}
	c := &call{done: make(chan struct{})}
	s.inflight[host] = c
	s.mu.Unlock()

	// The fetch outlives a caller that went away, so its answer is kept for the next.
	go func() {
		c.icon, c.err = s.fetchAndKeep(host)
		s.mu.Lock()
		delete(s.inflight, host)
		s.mu.Unlock()
		close(c.done)
	}()
	select {
	case <-c.done:
		return c.icon, c.err
	case <-ctx.Done():
		return Icon{}, ctx.Err()
	}
}

func (s *Service) fetchAndKeep(host string) (Icon, error) {
	s.sem <- struct{}{}
	defer func() { <-s.sem }()
	// A cached answer may have landed while this waited.
	if e, ok := s.cached(host); ok {
		return e.icon, e.err
	}
	// The page, up to maxCandidates icons and /favicon.ico, each within its timeout.
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(maxCandidates+2)*s.o.Timeout)
	defer cancel()
	icon, err := s.client.icon(ctx, host)
	if err != nil {
		s.o.Logger.Debug("no site icon", "host", host, "err", err)
		err = ErrNoIcon
	}
	s.keep(host, icon, err == nil)
	return icon, err
}

// reserved are names that never leave this computer or its network.
var reserved = []string{"localhost", "local", "internal", "lan", "home", "arpa", "intranet", "corp", "private"}

// CleanHost is a host as Semper reads it: lower case, no trailing dot, a DNS
// name with a registrable domain. Never an address, a port, a credential, a
// path, or a name that stays on this computer or its network.
func CleanHost(raw string) (string, bool) {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(raw)), ".")
	if h == "" || len(h) > 253 {
		return "", false
	}
	if _, err := netip.ParseAddr(strings.Trim(h, "[]")); err == nil {
		return "", false
	}
	labels := strings.Split(h, ".")
	if len(labels) < 2 {
		return "", false
	}
	for _, l := range labels {
		if !label(l) {
			return "", false
		}
	}
	tld := labels[len(labels)-1]
	if strings.Trim(tld, "0123456789") == "" {
		return "", false
	}
	for _, r := range reserved {
		if tld == r {
			return "", false
		}
	}
	if _, err := publicsuffix.EffectiveTLDPlusOne(h); err != nil {
		return "", false
	}
	return h, true
}

// Registrable is the one host Semper asks for the icon of a link to raw: the
// domain someone registered, stranger.example for a.b.stranger.example, never
// what stands in front of it. Not ok for a host with none, for a public
// suffix (github.io), and under a suffix a customer has to themselves.
func Registrable(raw string) (string, bool) {
	h, ok := CleanHost(raw)
	if !ok {
		return "", false
	}
	site, err := publicsuffix.EffectiveTLDPlusOne(h)
	if err != nil || customerSuffix(h) {
		return "", false
	}
	return site, true
}

// customerSuffix says h's public suffix is one a hosting company gives each
// customer, by a wildcard rule such as *.compute.estate. There the
// "registrable" domain of <words>.<customer>.compute.estate is all of it, and
// the customer reads the words. Such a suffix is told by its rule: any other
// name in the customer's place is a suffix too.
func customerSuffix(h string) bool {
	suffix, icann := publicsuffix.PublicSuffix(h)
	_, parent, ok := strings.Cut(suffix, ".")
	if icann || !ok {
		return false
	}
	other := "any-other-name." + parent
	got, _ := publicsuffix.PublicSuffix(other)
	return got == other
}

func label(l string) bool {
	if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
		return false
	}
	for i := 0; i < len(l); i++ {
		c := l[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

// sameSite says two hosts share a registrable domain: www.example.com and
// cdn.example.com do, example.com and example.net do not.
func sameSite(a, b string) bool {
	ra, ok1 := Registrable(a)
	rb, ok2 := Registrable(b)
	return ok1 && ok2 && ra == rb
}

// blocked are ranges no request goes to, beyond what netip names: shared
// address space, benchmarking, documentation, reserved, and the IPv6
// translations that can reach an IPv4 private address.
var blocked = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("2001::/32"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("100::/64"),
}

// publicAddr says a request may go to a: a public unicast address, never
// loopback, private, link-local, multicast or unspecified.
func publicAddr(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsValid() || !a.IsGlobalUnicast() || a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() ||
		a.IsMulticast() || a.IsUnspecified() || a.IsInterfaceLocalMulticast() || a.IsLinkLocalMulticast() {
		return false
	}
	for _, p := range blocked {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

// splitHostPort is net.SplitHostPort for a dial address.
func splitHostPort(addr string) (string, string, error) { return net.SplitHostPort(addr) }
