// Package server is the Semper relay (DECISIONS 228, 229): one port, 443.
// It reads each connection's TLS server name without ending TLS. A name
// <id>.<domain> is spliced, encrypted, to that Semper's tunnel; the relay's
// own name, connect.<domain>, is the only one where it ends TLS, to serve
// the Sempers' side: the signed listen stream and the accepts. Every other
// name is closed.
//
// The relay keeps no database: an id lives only while its Semper listens.
// It never logs or keeps a payload, a token, a nonce or a signature.
package server

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dalton-hq/semper/internal/relay"
)

// Limits caps what the relay carries. Zero values take the defaults.
type Limits struct {
	HelloBytes   int           // a ClientHello's size; 16 KiB
	HelloTimeout time.Duration // to read it; 10 s
	Conns        int           // public connections at once, in all; 4096
	ConnsPerIP   int           // connections at once from one address; 256
	ConnsPerID   int           // connections at once to one Semper; 32
	// ConnsPerIDPerIP is one address's share (a /64's, on IPv6) of ConnsPerID; half of it, 16.
	// Anyone who learns an address can hold connections to it, so no one
	// address may take them all: the rest stays for the platform. Not
	// smaller, because the platform itself may be the one address: a maker
	// runs its agents from few, and several may call one Semper at once.
	ConnsPerIDPerIP int
	BytesPerMinute  int64         // to and from one Semper, paced; 64 MiB
	Idle            time.Duration // a spliced connection with no bytes either way; 2 min
	AcceptWait      time.Duration // for the Semper to accept a connection; 10 s
	NewIDsPerIP     int           // new ids one address may listen for in NewIDWindow; 5
	NewIDWindow     time.Duration // 1 h
	// ListensPerIP is how many listens one address may make while their
	// nonces are kept (nonceTTL, 5 min); 100. A Semper that keeps losing its
	// stream makes about 10 in that time.
	ListensPerIP int
	Ping         time.Duration // a ping on the listen stream; 25 s
}

func (l Limits) withDefaults() Limits {
	def := func(v *int, d int) {
		if *v <= 0 {
			*v = d
		}
	}
	dur := func(v *time.Duration, d time.Duration) {
		if *v <= 0 {
			*v = d
		}
	}
	def(&l.HelloBytes, 16<<10)
	dur(&l.HelloTimeout, 10*time.Second)
	def(&l.Conns, 4096)
	def(&l.ConnsPerIP, 256)
	def(&l.ConnsPerID, 32)
	def(&l.ConnsPerIDPerIP, (l.ConnsPerID+1)/2)
	if l.BytesPerMinute <= 0 {
		l.BytesPerMinute = 64 << 20
	}
	dur(&l.Idle, 2*time.Minute)
	dur(&l.AcceptWait, 10*time.Second)
	def(&l.NewIDsPerIP, 5)
	dur(&l.NewIDWindow, time.Hour)
	def(&l.ListensPerIP, 100)
	dur(&l.Ping, 25*time.Second)
	return l
}

// Options configures a relay.
type Options struct {
	// Domain: the relay serves <id>.<domain> and connect.<domain>.
	Domain string
	// TLS holds connect.<domain>'s certificate: autocert in production, a
	// test authority in tests. HTTP/2 is turned off: accepts upgrade.
	TLS *tls.Config
	// Denylist is a file of ids the relay refuses, one a line, # for a
	// note; a line * refuses every id. Read again when it changes.
	Denylist      string
	DenylistEvery time.Duration // how often to look; 30 s
	// Abuse is where to report abuse, shown on the relay's own page and in
	// a refusal.
	Abuse  string
	Limits Limits
	Logger *slog.Logger
	Now    func() time.Time
}

// Server is the relay.
type Server struct {
	o       Options
	l       Limits
	connect string
	tls     *tls.Config
	log     *slog.Logger

	mu       sync.Mutex
	sessions map[string]*session
	tokens   map[string]*pending
	nonces   map[string]nonce
	listens  map[netip.Addr]int // the nonces kept, by the network that sent them
	newIDs   map[netip.Addr][]seen
	perIP    map[netip.Addr]int
	total    int
	deny     denylist
}

type seen struct {
	id string
	at time.Time
}

// nonce is a listen's one-use number: when it came, and from which network.
type nonce struct {
	at   time.Time
	from netip.Addr
}

const (
	// nonceTTL is how long a nonce is kept: as long as its signature could
	// still pass, and a minute more.
	nonceTTL = 2*relay.MaxClockSkew + time.Minute
	// maxNonces caps the nonces kept, from every network.
	maxNonces = 100_000
)

// network is what one address's listens and share of a Semper count under:
// the address, or its /64 on IPv6, where one home or one host has them all.
func network(ip netip.Addr) netip.Addr {
	if !ip.Is6() {
		return ip
	}
	p, err := ip.WithZone("").Prefix(64)
	if err != nil {
		return ip
	}
	return p.Addr()
}

// New checks the options and returns a relay. It listens only in Serve.
func New(o Options) (*Server, error) {
	o.Domain = strings.ToLower(strings.TrimSuffix(o.Domain, "."))
	if err := relay.CheckDomain(o.Domain); err != nil {
		return nil, err
	}
	if o.TLS == nil {
		return nil, errors.New("the relay needs a certificate for its own name")
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.DenylistEvery <= 0 {
		o.DenylistEvery = 30 * time.Second
	}
	cfg := o.TLS.Clone()
	// HTTP/1.1 only: an accept is an upgrade. acme-tls/1 stays when the
	// certificate source answers TLS-ALPN-01 challenges.
	cfg.NextProtos = slices.DeleteFunc(slices.Clone(cfg.NextProtos), func(p string) bool { return p == "h2" })
	if !slices.Contains(cfg.NextProtos, "http/1.1") {
		cfg.NextProtos = append([]string{"http/1.1"}, cfg.NextProtos...)
	}
	if cfg.MinVersion < tls.VersionTLS12 {
		cfg.MinVersion = tls.VersionTLS12
	}
	return &Server{o: o, l: o.Limits.withDefaults(), connect: relay.ConnectHost(o.Domain), tls: cfg, log: o.Logger,
		sessions: map[string]*session{}, tokens: map[string]*pending{}, nonces: map[string]nonce{}, listens: map[netip.Addr]int{},
		newIDs: map[netip.Addr][]seen{}, perIP: map[netip.Addr]int{}}, nil
}

// Serve answers connections on ln, the public port, until ctx ends.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s.loadDenylist()
	inner := newChanListener(ln.Addr())
	hs := &http.Server{Handler: s.handler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 8 << 10,
		TLSNextProto: map[string]func(*http.Server, *tls.Conn, http.Handler){}, // no HTTP/2
		ErrorLog:     slog.NewLogLogger(s.log.Handler(), slog.LevelDebug),
		BaseContext:  func(net.Listener) context.Context { return ctx }}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); _ = hs.Serve(inner) }()
	go func() { defer wg.Done(); s.watchDenylist(ctx) }()
	go func() {
		<-ctx.Done()
		ln.Close()
		inner.Close()
		hs.Close()
		s.endAll()
	}()
	defer wg.Wait()
	s.log.Info("the relay listens", "address", ln.Addr().String(), "domain", s.o.Domain)
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				time.Sleep(50 * time.Millisecond)
				continue
			}
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			s.log.Warn("accept failed", "err", err)
			time.Sleep(100 * time.Millisecond)
			continue
		}
		go s.handle(ctx, c, inner)
	}
}

func addrOf(a net.Addr) netip.AddrPort {
	ap, _ := netip.ParseAddrPort(a.String())
	return netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port())
}

// handle reads one public connection's server name and routes it.
func (s *Server) handle(ctx context.Context, raw net.Conn, inner *chanListener) {
	client := addrOf(raw.RemoteAddr())
	if !s.admit(client.Addr()) {
		raw.Close()
		return
	}
	c := &trackedConn{Conn: raw, release: func() { s.release(client.Addr()) }}
	name, hello, err := relay.PeekHello(c, s.l.HelloBytes, s.l.HelloTimeout)
	if err != nil {
		c.Close()
		return
	}
	name = strings.TrimSuffix(strings.ToLower(name), ".")
	if name == s.connect {
		if !inner.push(tls.Server(relay.Replay(c, hello), s.tls)) {
			c.Close()
		}
		return
	}
	id, ok := relay.IDFromHost(name, s.o.Domain)
	if !ok {
		c.Close()
		return
	}
	s.forward(ctx, id, c, hello, client)
}

func (s *Server) admit(ip netip.Addr) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.total >= s.l.Conns || s.perIP[ip] >= s.l.ConnsPerIP {
		return false
	}
	s.total++
	s.perIP[ip]++
	return true
}

func (s *Server) release(ip netip.Addr) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.total--
	if s.perIP[ip]--; s.perIP[ip] <= 0 {
		delete(s.perIP, ip)
	}
}

// trackedConn gives its slot back once, when it closes.
type trackedConn struct {
	net.Conn
	once    sync.Once
	release func()
}

func (t *trackedConn) Close() error {
	err := t.Conn.Close()
	t.once.Do(t.release)
	return err
}

// ---------- sessions: one Semper's listen stream ----------

type session struct {
	id    string
	out   chan relay.Line
	done  chan struct{}
	once  sync.Once
	bytes *byteLimiter

	// guarded by Server.mu
	conns  int
	shares map[netip.Addr]int // conns, by the network they come from
	live   map[net.Conn]struct{}
}

// take counts one more connection from a network, and leave one less. Called
// with Server.mu held.
func (s *session) take(from netip.Addr) {
	s.conns++
	s.shares[from]++
}

func (s *session) leave(from netip.Addr) {
	s.conns--
	if s.shares[from]--; s.shares[from] <= 0 {
		delete(s.shares, from)
	}
}

// pending is a public connection waiting for its Semper's accept.
type pending struct {
	sess   *session
	conn   net.Conn
	hello  []byte
	client netip.AddrPort
	from   netip.Addr // its network
	timer  *time.Timer
}

func (s *session) ended() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}

// forward offers a public connection to its Semper with a one-use token.
func (s *Server) forward(ctx context.Context, id string, c net.Conn, hello []byte, client netip.AddrPort) {
	token, err := relay.NewToken()
	if err != nil {
		c.Close()
		return
	}
	from := network(client.Addr())
	s.mu.Lock()
	sess := s.sessions[id]
	switch {
	case sess == nil, s.deny.denies(id):
		s.mu.Unlock()
		c.Close()
		return
	case sess.conns >= s.l.ConnsPerID:
		s.mu.Unlock()
		s.log.Debug("a connection over the cap was closed", "id", id)
		c.Close()
		return
	case sess.shares[from] >= s.l.ConnsPerIDPerIP:
		s.mu.Unlock()
		s.log.Debug("a connection over its address's share was closed", "id", id)
		c.Close()
		return
	}
	sess.take(from)
	p := &pending{sess: sess, conn: c, hello: hello, client: client, from: from}
	s.tokens[token] = p
	p.timer = time.AfterFunc(s.l.AcceptWait, func() { s.drop(token) })
	s.mu.Unlock()
	select {
	case sess.out <- relay.Line{Accept: token}:
	case <-sess.done:
		s.drop(token)
	case <-ctx.Done():
		s.drop(token)
	default: // the Semper is far behind
		s.drop(token)
	}
}

// drop forgets a token nobody took and closes its connection.
func (s *Server) drop(token string) {
	s.mu.Lock()
	p := s.tokens[token]
	if p != nil {
		delete(s.tokens, token)
		p.sess.leave(p.from)
	}
	s.mu.Unlock()
	if p != nil {
		p.timer.Stop()
		p.conn.Close()
	}
}

// end closes a session: its stream, its waiting and its live connections.
func (s *Server) end(sess *session) {
	sess.once.Do(func() { close(sess.done) })
	s.mu.Lock()
	if s.sessions[sess.id] == sess {
		delete(s.sessions, sess.id)
	}
	var tokens []string
	for t, p := range s.tokens {
		if p.sess == sess {
			tokens = append(tokens, t)
		}
	}
	live := make([]net.Conn, 0, len(sess.live))
	for c := range sess.live {
		live = append(live, c)
	}
	s.mu.Unlock()
	for _, t := range tokens {
		s.drop(t)
	}
	for _, c := range live {
		c.Close()
	}
}

func (s *Server) endAll() {
	s.mu.Lock()
	all := make([]*session, 0, len(s.sessions))
	for _, sess := range s.sessions {
		all = append(all, sess)
	}
	s.mu.Unlock()
	for _, sess := range all {
		s.end(sess)
	}
}

// ---------- the Sempers' side, on connect.<domain> ----------

func (s *Server) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+relay.ListenPath, s.listen)
	mux.HandleFunc("POST "+relay.AcceptPath+"{token}", s.accept)
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprintf(w, "The Semper relay. It passes encrypted connections on to Semper on people's own computers, and does not read them.\n")
		if s.o.Abuse != "" {
			fmt.Fprintf(w, "Report abuse of an address under %s: %s\n", s.o.Domain, s.o.Abuse)
		}
	})
	mux.HandleFunc("GET /v1/health", func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "ok\n") })
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		mux.ServeHTTP(w, r)
	})
}

func (s *Server) refuse(w http.ResponseWriter, status int, why, words string, attrs ...any) {
	s.log.Info("a listen was refused", append([]any{"status", status, "why", why}, attrs...)...)
	http.Error(w, words, status)
}

// listen is a Semper's control stream: verified by its signature, then one
// line per public connection until it goes.
func (s *Server) listen(w http.ResponseWriter, r *http.Request) {
	from := addrOf(stringAddr(r.RemoteAddr)).Addr()
	now := s.o.Now()
	p := relay.ProofFrom(r.Header)
	id, err := p.Verify(s.connect, now)
	if err != nil {
		words := "The Semper relay could not verify this Semper's signature."
		if strings.Contains(err.Error(), "time") {
			words = "This computer's clock is too far from the Semper relay's. Set the clock, then try again."
		}
		s.refuse(w, http.StatusUnauthorized, "no proof", words, "from", from)
		return
	}
	netw := network(from)
	s.mu.Lock()
	for n, x := range s.nonces {
		if now.Sub(x.at) > nonceTTL {
			delete(s.nonces, n)
			if s.listens[x.from]--; s.listens[x.from] <= 0 {
				delete(s.listens, x.from)
			}
		}
	}
	// Every refusal comes before the nonce is kept: keys cost nothing, so a
	// refused listen that took room would let one address use it all up.
	_, again := s.nonces[p.Nonce]
	switch {
	case again:
		s.mu.Unlock()
		s.refuse(w, http.StatusUnauthorized, "a nonce seen before", "The Semper relay saw this request before.", "id", id)
		return
	case s.deny.denies(id):
		s.mu.Unlock()
		words := "The Semper relay turned this address off."
		if s.o.Abuse != "" {
			words += " If you think this is a mistake, write to " + s.o.Abuse + "."
		}
		s.refuse(w, http.StatusForbidden, "denied", words, "id", id)
		return
	case s.listens[netw] >= s.l.ListensPerIP:
		s.mu.Unlock()
		s.refuse(w, http.StatusTooManyRequests, "too many listens", "Too many tries from one network. Try again in a few minutes.", "id", id, "from", from)
		return
	case len(s.nonces) >= maxNonces:
		s.mu.Unlock()
		s.refuse(w, http.StatusServiceUnavailable, "busy", "The Semper relay is busy. Try again in a minute.", "id", id)
		return
	case !s.allowID(netw, id, now):
		s.mu.Unlock()
		s.refuse(w, http.StatusTooManyRequests, "too many new ids", "Too many new Semper addresses from one network. Try again in an hour.", "id", id, "from", from)
		return
	}
	s.nonces[p.Nonce] = nonce{at: now, from: netw}
	s.listens[netw]++
	sess := &session{id: id, out: make(chan relay.Line, 64), done: make(chan struct{}), live: map[net.Conn]struct{}{}, shares: map[netip.Addr]int{},
		bytes: newByteLimiter(s.l.BytesPerMinute, s.o.Now)}
	old := s.sessions[id]
	s.sessions[id] = sess
	s.mu.Unlock()
	if old != nil {
		s.end(old)
	}
	defer s.end(sess)
	s.log.Info("a Semper listens", "id", id, "from", from)
	defer s.log.Info("a Semper stopped listening", "id", id)

	w.Header().Set("Content-Type", "application/x-ndjson")
	w.WriteHeader(http.StatusOK)
	rc := http.NewResponseController(w)
	enc := json.NewEncoder(w)
	send := func(l relay.Line) bool {
		_ = rc.SetWriteDeadline(time.Now().Add(30 * time.Second))
		return enc.Encode(l) == nil && rc.Flush() == nil
	}
	if !send(relay.Line{Host: relay.Host(id, s.o.Domain)}) {
		return
	}
	tick := time.NewTicker(s.l.Ping)
	defer tick.Stop()
	for {
		select {
		case l := <-sess.out:
			if !send(l) {
				return
			}
		case <-tick.C:
			if !send(relay.Line{Ping: true}) {
				return
			}
		case <-sess.done:
			return
		case <-r.Context().Done():
			return
		}
	}
}

// allowID caps the new ids one address listens for. Called with s.mu held.
func (s *Server) allowID(from netip.Addr, id string, now time.Time) bool {
	list := slices.DeleteFunc(s.newIDs[from], func(x seen) bool { return now.Sub(x.at) > s.l.NewIDWindow })
	defer func() {
		if len(list) == 0 {
			delete(s.newIDs, from)
		} else {
			s.newIDs[from] = list
		}
	}()
	if slices.ContainsFunc(list, func(x seen) bool { return x.id == id }) {
		return true
	}
	if len(list) >= s.l.NewIDsPerIP {
		return false
	}
	list = append(list, seen{id: id, at: now})
	return true
}

// accept upgrades a Semper's connection and splices it to the public
// connection its token names. A token works once.
func (s *Server) accept(w http.ResponseWriter, r *http.Request) {
	if !strings.EqualFold(r.Header.Get("Upgrade"), relay.Proto) || !headerHas(r.Header, "Connection", "upgrade") {
		http.Error(w, "Upgrade to "+relay.Proto+".", http.StatusBadRequest)
		return
	}
	token := r.PathValue("token")
	s.mu.Lock()
	p := s.tokens[token]
	if p != nil {
		delete(s.tokens, token)
	}
	s.mu.Unlock()
	if p == nil {
		http.Error(w, "No such connection: it was taken, or it waited too long.", http.StatusNotFound)
		return
	}
	p.timer.Stop()
	finish := func() {
		p.conn.Close()
		s.mu.Lock()
		p.sess.leave(p.from)
		s.mu.Unlock()
	}
	if p.sess.ended() {
		finish()
		http.Error(w, "No such connection.", http.StatusNotFound)
		return
	}
	conn, brw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		finish()
		return
	}
	_ = conn.SetDeadline(time.Time{})
	fmt.Fprintf(brw, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: %s\r\nConnection: Upgrade\r\n\r\n", relay.Proto)
	if relay.WritePreamble(brw, p.client) != nil || func() error { _, err := brw.Write(p.hello); return err }() != nil || brw.Flush() != nil {
		conn.Close()
		finish()
		return
	}
	s.splice(p.sess, p.conn, &bufConn{Conn: conn, r: brw.Reader})
	s.mu.Lock()
	p.sess.leave(p.from)
	s.mu.Unlock()
}

func headerHas(h http.Header, name, token string) bool {
	for _, v := range h.Values(name) {
		for _, t := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(t), token) {
				return true
			}
		}
	}
	return false
}

type stringAddr string

func (a stringAddr) Network() string { return "tcp" }
func (a stringAddr) String() string  { return string(a) }

// bufConn reads what a bufio.Reader already holds before the connection.
type bufConn struct {
	net.Conn
	r *bufio.Reader
}

func (b *bufConn) Read(p []byte) (int, error) { return b.r.Read(p) }

// splice copies both ways until either side ends or both are idle. Only
// encrypted bytes pass: the relay holds no key for them, and looks at none.
func (s *Server) splice(sess *session, public, tunnel net.Conn) {
	s.mu.Lock()
	if sess.ended() {
		s.mu.Unlock()
		public.Close()
		tunnel.Close()
		return
	}
	sess.live[public], sess.live[tunnel] = struct{}{}, struct{}{}
	s.mu.Unlock()
	var last atomic.Int64
	last.Store(time.Now().UnixNano())
	var wg sync.WaitGroup
	closeBoth := sync.OnceFunc(func() { public.Close(); tunnel.Close() })
	pipe := func(dst, src net.Conn) {
		defer wg.Done()
		defer closeBoth()
		buf := make([]byte, 32<<10)
		for {
			_ = src.SetReadDeadline(time.Now().Add(s.l.Idle))
			n, err := src.Read(buf)
			if n > 0 {
				last.Store(time.Now().UnixNano())
				if !sess.bytes.wait(n, sess.done) {
					return
				}
				if _, werr := dst.Write(buf[:n]); werr != nil {
					return
				}
			}
			if err != nil {
				var ne net.Error
				if errors.As(err, &ne) && ne.Timeout() && time.Since(time.Unix(0, last.Load())) < s.l.Idle {
					continue // the other way is busy
				}
				return
			}
		}
	}
	wg.Add(2)
	go pipe(tunnel, public)
	go pipe(public, tunnel)
	wg.Wait()
	s.mu.Lock()
	delete(sess.live, public)
	delete(sess.live, tunnel)
	s.mu.Unlock()
}

// ---------- pacing ----------

// byteLimiter paces one Semper's bytes: a minute's worth at once, then the
// minute's rate.
type byteLimiter struct {
	mu     sync.Mutex
	tokens float64
	burst  float64
	rate   float64 // a second
	last   time.Time
	now    func() time.Time
}

func newByteLimiter(perMinute int64, now func() time.Time) *byteLimiter {
	return &byteLimiter{tokens: float64(perMinute), burst: float64(perMinute), rate: float64(perMinute) / 60, now: now}
}

// reserve takes n bytes and says how long to wait before sending them.
func (b *byteLimiter) reserve(n int) time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	if !b.last.IsZero() {
		b.tokens = min(b.burst, b.tokens+now.Sub(b.last).Seconds()*b.rate)
	}
	b.last = now
	b.tokens -= float64(n)
	if b.tokens >= 0 {
		return 0
	}
	return time.Duration(-b.tokens / b.rate * float64(time.Second))
}

// wait reserves n bytes and waits for them, or reports false when done
// closes first.
func (b *byteLimiter) wait(n int, done <-chan struct{}) bool {
	d := b.reserve(n)
	if d <= 0 {
		return true
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-done:
		return false
	}
}

// ---------- the denylist ----------

type denylist struct {
	all  bool
	ids  map[string]bool
	mod  time.Time
	size int64
}

func (d denylist) denies(id string) bool { return d.all || d.ids[id] }

// loadDenylist reads the file when it changed, and ends every session it
// now refuses.
func (s *Server) loadDenylist() {
	if s.o.Denylist == "" {
		return
	}
	fi, err := os.Stat(s.o.Denylist)
	s.mu.Lock()
	same := err == nil && fi.ModTime().Equal(s.deny.mod) && fi.Size() == s.deny.size
	gone := err != nil && s.deny.mod.IsZero() && !s.deny.all && len(s.deny.ids) == 0
	s.mu.Unlock()
	if same || gone {
		return
	}
	next := denylist{ids: map[string]bool{}}
	skipped := 0
	if err == nil {
		raw, rerr := os.ReadFile(s.o.Denylist)
		if rerr != nil {
			s.log.Warn("could not read the denylist", "err", rerr)
			return
		}
		next.mod, next.size = fi.ModTime(), fi.Size()
		for _, line := range strings.Split(string(raw), "\n") {
			line, _, _ = strings.Cut(line, "#")
			line = strings.TrimSpace(strings.ToLower(line))
			switch {
			case line == "":
			case line == "*":
				next.all = true
			case relay.ValidID(line):
				next.ids[line] = true
			default:
				skipped++
			}
		}
	}
	s.mu.Lock()
	s.deny = next
	var ended []*session
	for id, sess := range s.sessions {
		if next.denies(id) {
			ended = append(ended, sess)
		}
	}
	s.mu.Unlock()
	s.log.Info("the denylist was read", "ids", len(next.ids), "all", next.all, "skipped", skipped)
	for _, sess := range ended {
		s.log.Info("a denied Semper was turned off", "id", sess.id)
		s.end(sess)
	}
}

func (s *Server) watchDenylist(ctx context.Context) {
	if s.o.Denylist == "" {
		return
	}
	t := time.NewTicker(s.o.DenylistEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loadDenylist()
		}
	}
}

// ---------- a listener the HTTP server reads connect.<domain>'s connections from ----------

type chanListener struct {
	addr  net.Addr
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

func newChanListener(addr net.Addr) *chanListener {
	return &chanListener{addr: addr, conns: make(chan net.Conn), done: make(chan struct{})}
}

func (l *chanListener) push(c net.Conn) bool {
	select {
	case l.conns <- c:
		return true
	case <-l.done:
		return false
	}
}

func (l *chanListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *chanListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *chanListener) Addr() net.Addr { return l.addr }
