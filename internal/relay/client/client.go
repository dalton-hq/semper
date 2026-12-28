// Package client is the daemon's side of the Semper relay (DECISIONS 228,
// 230): a Tunnel keeps the signed listen stream to connect.<domain> open,
// with backoff and jitter, and dials back once for each public connection
// the relay offers. The Tunnel is a net.Listener of those connections, each
// still encrypted by the platform: the daemon ends TLS itself, with its own
// certificate (Certs), and never gives the relay its key.
//
// The tunnel talks to one host only, connect.<domain>, and follows no
// redirect. It never logs its key, a signature or a token.
package client

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/dalton-hq/semper/internal/ident"
	"github.com/dalton-hq/semper/internal/relay"
	"github.com/dalton-hq/semper/internal/usage"
)

// Phase is where a tunnel is.
type Phase string

const (
	Off         Phase = "off"         // closed, or not started
	Connecting  Phase = "connecting"  // reaching the relay
	Listening   Phase = "listening"   // the relay forwards this Semper's name here
	Unreachable Phase = "unreachable" // the relay does not answer; trying again
	Refused     Phase = "refused"     // the relay said no; trying again, slowly
)

// State is a tunnel's phase, in words for the person when something is
// wrong, and since when.
type State struct {
	Phase Phase
	Words string
	Since time.Time
}

// Options configures a Tunnel.
type Options struct {
	Domain   string
	Identity relay.Identity
	// Dial opens a TCP connection to the relay (tests: one on loopback).
	// nil: the internet, connect.<domain>:443.
	Dial func(ctx context.Context, network, addr string) (net.Conn, error)
	// RootCAs checks the relay's certificate (tests: a test authority).
	// nil: this computer's.
	RootCAs *x509.CertPool
	// MinBackoff and MaxBackoff pace tries after a failure: 1 s and 5 min.
	MinBackoff, MaxBackoff time.Duration
	// Quiet is how long the listen stream may say nothing before the tunnel
	// calls it gone and dials again: 90 s (the relay pings every 25 s).
	Quiet   time.Duration
	Version string
	Logger  *slog.Logger
	Now     func() time.Time
	// OnState is called after each change of phase.
	OnState func(State)
}

// The tunnel's pace after a failure, and the certificate's (the daemon
// waits that long after Let's Encrypt fails, doubling up to MaxCertRetry,
// under its limit of failed checks an hour).
const (
	defaultMinBackoff = time.Second
	defaultMaxBackoff = 5 * time.Minute
	DefaultCertRetry  = 5 * time.Minute
	MaxCertRetry      = time.Hour
)

// Tunnel is a net.Listener of the public connections the relay forwards.
type Tunnel struct {
	o       Options
	host    string
	connect string
	httpc   *http.Client
	conns   chan net.Conn
	done    chan struct{}
	once    sync.Once
	cancel  context.CancelFunc
	wg      sync.WaitGroup

	mu    sync.Mutex
	state State
	live  map[net.Conn]struct{}
}

// New checks the options and returns a tunnel. It dials nothing until Start.
func New(o Options) (*Tunnel, error) {
	if !o.Identity.Valid() {
		return nil, errors.New("the tunnel needs this Semper's relay key")
	}
	o.Domain = strings.ToLower(strings.TrimSuffix(o.Domain, "."))
	if err := relay.CheckDomain(o.Domain); err != nil {
		return nil, err
	}
	if o.MinBackoff <= 0 {
		o.MinBackoff = defaultMinBackoff
	}
	if o.MaxBackoff <= 0 {
		o.MaxBackoff = defaultMaxBackoff
	}
	if o.Quiet <= 0 {
		o.Quiet = 90 * time.Second
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	t := &Tunnel{o: o, host: relay.Host(o.Identity.ID(), o.Domain), connect: relay.ConnectHost(o.Domain),
		conns: make(chan net.Conn), done: make(chan struct{}), live: map[net.Conn]struct{}{}}
	t.state = State{Phase: Off, Since: o.Now()}
	tr := &http.Transport{
		DialContext:           t.dial,
		TLSClientConfig:       t.tlsConfig(),
		ForceAttemptHTTP2:     false,
		ResponseHeaderTimeout: 15 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		MaxIdleConns:          1,
	}
	t.httpc = &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return t, nil
}

// Host is this Semper's public name on the relay.
func (t *Tunnel) Host() string { return t.host }

// State is where the tunnel is now.
func (t *Tunnel) State() State {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.state
}

func (t *Tunnel) set(p Phase, words string) {
	t.mu.Lock()
	changed := t.state.Phase != p || t.state.Words != words
	if changed {
		t.state = State{Phase: p, Words: words, Since: t.o.Now()}
	}
	st := t.state
	t.mu.Unlock()
	if changed {
		if t.o.OnState != nil {
			t.o.OnState(st)
		}
	}
}

func (t *Tunnel) tlsConfig() *tls.Config {
	return &tls.Config{ServerName: t.connect, RootCAs: t.o.RootCAs, MinVersion: tls.VersionTLS12, NextProtos: []string{"http/1.1"}}
}

// dial reaches connect.<domain>, whatever address the caller names.
func (t *Tunnel) dial(ctx context.Context, network, _ string) (net.Conn, error) {
	addr := t.connect + ":443"
	if t.o.Dial != nil {
		return t.o.Dial(ctx, network, addr)
	}
	return (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext(ctx, network, addr)
}

// Start keeps the listen stream open until Close or ctx ends.
func (t *Tunnel) Start(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	t.cancel = cancel
	t.set(Connecting, "")
	t.wg.Add(1)
	go func() {
		defer t.wg.Done()
		t.loop(ctx)
	}()
}

func (t *Tunnel) loop(ctx context.Context) {
	backoff := t.o.MinBackoff
	for ctx.Err() == nil {
		started := time.Now()
		wait := t.session(ctx)
		if ctx.Err() != nil {
			return
		}
		if time.Since(started) > time.Minute {
			backoff = t.o.MinBackoff
		}
		d := max(backoff, wait)
		d += time.Duration(rand.Int64N(int64(d)/5 + 1)) // up to a fifth more, so Sempers do not come back at once
		t.o.Logger.Debug("the tunnel tries again", "in", d.Round(time.Millisecond))
		select {
		case <-ctx.Done():
			return
		case <-time.After(d):
		}
		backoff = min(backoff*2, t.o.MaxBackoff)
	}
}

// session runs one listen stream until it ends, and says how long to wait
// at least before the next.
func (t *Tunnel) session(ctx context.Context) time.Duration {
	p, err := t.o.Identity.Prove(t.connect, t.o.Now())
	if err != nil {
		t.set(Unreachable, "Semper could not sign its request to the Semper relay.")
		return 0
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+t.connect+relay.ListenPath, nil)
	if err != nil {
		return 0
	}
	p.Apply(req.Header)
	req.Header.Set("User-Agent", ident.UserAgent(t.o.Version))
	usage.Counter{Tool: UsageTool}.Call(ListenCall)
	res, err := t.httpc.Do(req)
	if err != nil {
		t.o.Logger.Info("the Semper relay does not answer", "err", errWords(err))
		t.set(Unreachable, "The Semper relay does not answer, so platforms cannot reach this computer. Semper keeps trying.")
		return 0
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		said := relayWords(res.Body)
		t.o.Logger.Info("the Semper relay refused this Semper", "status", res.StatusCode)
		switch res.StatusCode {
		case http.StatusUnauthorized:
			if said == "" {
				said = "The Semper relay did not accept this Semper's signature."
			}
			t.set(Refused, said)
			return time.Minute
		case http.StatusForbidden:
			if said == "" {
				said = "The Semper relay turned this address off."
			}
			t.set(Refused, said)
			return 30 * time.Minute
		case http.StatusTooManyRequests:
			if said == "" {
				said = "Too many new Semper addresses from this network."
			}
			t.set(Refused, said+" Semper tries again later.")
			return 15 * time.Minute
		}
		t.set(Unreachable, "The Semper relay does not answer, so platforms cannot reach this computer. Semper keeps trying.")
		return 0
	}
	// A watchdog: the relay pings, so a quiet stream is a dead one.
	quiet := time.AfterFunc(t.o.Quiet, cancel)
	defer quiet.Stop()
	sc := bufio.NewScanner(res.Body)
	sc.Buffer(make([]byte, 4<<10), 4<<10)
	first := true
	for sc.Scan() {
		quiet.Reset(t.o.Quiet)
		var l relay.Line
		if json.Unmarshal(sc.Bytes(), &l) != nil {
			continue
		}
		if first {
			first = false
			if l.Host != t.host {
				t.set(Unreachable, "The Semper relay named another address. Semper keeps trying.")
				return time.Minute
			}
			t.o.Logger.Info("the tunnel listens", "host", t.host)
			t.set(Listening, "")
			continue
		}
		if l.Accept != "" {
			// The token goes into a path, and a relay may send anything.
			if !relay.ValidToken(l.Accept) {
				t.o.Logger.Debug("the relay sent a token that is none")
				continue
			}
			t.wg.Add(1)
			go func(token string) {
				defer t.wg.Done()
				t.accept(ctx, token)
			}(l.Accept)
		}
	}
	if ctx.Err() == nil || errors.Is(context.Cause(ctx), context.Canceled) {
		t.o.Logger.Info("the listen stream ended")
	}
	t.set(Connecting, "")
	return 0
}

// accept dials back for one public connection and hands it to Accept.
func (t *Tunnel) accept(ctx context.Context, token string) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequest(http.MethodPost, "https://"+t.connect+relay.AcceptPath+token, nil)
	if err != nil { // never the error: it holds the token
		t.o.Logger.Debug("an accept could not be asked for")
		return
	}
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", relay.Proto)
	req.Header.Set("User-Agent", ident.UserAgent(t.o.Version))
	usage.Counter{Tool: UsageTool}.Call(AcceptCall)
	raw, err := t.dial(ctx, "tcp", "")
	if err != nil {
		t.o.Logger.Debug("an accept could not reach the relay", "err", errWords(err))
		return
	}
	c := tls.Client(raw, t.tlsConfig())
	if err := c.HandshakeContext(ctx); err != nil {
		raw.Close()
		t.o.Logger.Debug("an accept's handshake failed", "err", errWords(err))
		return
	}
	deadline, _ := ctx.Deadline()
	_ = c.SetDeadline(deadline)
	br := bufio.NewReader(c)
	if err := req.Write(c); err != nil {
		c.Close()
		return
	}
	res, err := http.ReadResponse(br, req)
	if err != nil || res.StatusCode != http.StatusSwitchingProtocols {
		c.Close()
		if err == nil {
			t.o.Logger.Debug("the relay did not hand a connection over", "status", res.StatusCode)
		}
		return
	}
	client, err := relay.ReadPreamble(br)
	if err != nil {
		c.Close()
		return
	}
	_ = c.SetDeadline(time.Time{})
	conn := &tunnelConn{Conn: c, r: br, remote: net.TCPAddrFromAddrPort(client), local: t.Addr()}
	conn.forget = func() { t.mu.Lock(); delete(t.live, conn); t.mu.Unlock() }
	t.mu.Lock()
	select {
	case <-t.done:
		t.mu.Unlock()
		c.Close()
		return
	default:
	}
	t.live[conn] = struct{}{}
	t.mu.Unlock()
	select {
	case t.conns <- conn:
	case <-t.done:
		conn.Close()
	case <-ctx.Done():
		conn.Close() // nobody took it in time
	}
}

// Accept returns the next public connection. Its RemoteAddr is the
// platform's address, as the relay saw it.
func (t *Tunnel) Accept() (net.Conn, error) {
	select {
	case c := <-t.conns:
		return c, nil
	case <-t.done:
		return nil, net.ErrClosed
	}
}

// Close ends the listen stream and every connection at once: the relay
// forgets this Semper's name.
func (t *Tunnel) Close() error {
	t.once.Do(func() {
		close(t.done)
		if t.cancel != nil {
			t.cancel()
		}
		t.mu.Lock()
		live := make([]net.Conn, 0, len(t.live))
		for c := range t.live {
			live = append(live, c)
		}
		t.mu.Unlock()
		for _, c := range live {
			c.Close()
		}
		t.wg.Wait()
		t.set(Off, "")
		t.httpc.CloseIdleConnections()
	})
	return nil
}

// Addr names the tunnel.
func (t *Tunnel) Addr() net.Addr { return relayAddr(t.host) }

type relayAddr string

func (a relayAddr) Network() string { return "semper-relay" }
func (a relayAddr) String() string  { return string(a) }

// tunnelConn is one forwarded connection: what the relay already sent
// after the preamble, then the stream.
type tunnelConn struct {
	net.Conn
	r      *bufio.Reader
	remote net.Addr
	local  net.Addr
	once   sync.Once
	forget func()
}

func (c *tunnelConn) Read(p []byte) (int, error) { return c.r.Read(p) }
func (c *tunnelConn) RemoteAddr() net.Addr       { return c.remote }
func (c *tunnelConn) LocalAddr() net.Addr        { return c.local }
func (c *tunnelConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(c.forget)
	return err
}

// relayWords is the relay's own sentence for a refusal: plain, short, one line.
func relayWords(r io.Reader) string {
	b, _ := io.ReadAll(io.LimitReader(r, 400))
	s := strings.Map(func(c rune) rune {
		if unicode.IsControl(c) {
			return ' '
		}
		return c
	}, string(b))
	s = strings.TrimSpace(s)
	if len(s) > 300 {
		s = s[:300]
	}
	return s
}

// errWords is an error without anything a request carried: dial and TLS
// errors name the host, never a path or a header.
func errWords(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		return fmt.Sprint(ue.Err)
	}
	return fmt.Sprint(err)
}
