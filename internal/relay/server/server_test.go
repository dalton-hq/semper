package server

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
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
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/relay"
	"github.com/dalton-hq/semper/internal/relay/relaytest"
)

const domain = "test"

// logBuf is a log the test reads while the server writes.
type logBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}
func (l *logBuf) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.buf.String() }

type harness struct {
	t    *testing.T
	ca   *relaytest.CA
	addr string
	srv  *Server
	log  *logBuf
	deny string
}

func newHarness(t *testing.T, l Limits) *harness {
	t.Helper()
	ca := relaytest.NewCA(t)
	lb := &logBuf{}
	deny := filepath.Join(t.TempDir(), "denylist.txt")
	srv, err := New(Options{Domain: domain, TLS: ca.ServerConfig(relay.ConnectHost(domain)), Denylist: deny, DenylistEvery: 50 * time.Millisecond,
		Abuse: "abuse@example.org", Limits: l, Logger: slog.New(slog.NewTextHandler(lb, &slog.HandlerOptions{Level: slog.LevelDebug}))})
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = srv.Serve(ctx, ln) }()
	t.Cleanup(func() { cancel(); <-done })
	return &harness{t: t, ca: ca, addr: ln.Addr().String(), srv: srv, log: lb, deny: deny}
}

func (h *harness) client() *http.Client {
	tr := &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, h.addr)
		},
		TLSClientConfig:   &tls.Config{RootCAs: h.ca.Pool(), MinVersion: tls.VersionTLS12},
		ForceAttemptHTTP2: false,
	}
	return &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// semper is a hand-made tunnel: the listen stream and the accepts.
type semper struct {
	h     *harness
	id    relay.Identity
	res   *http.Response
	lines chan relay.Line
}

func (h *harness) listenWith(id relay.Identity, p relay.Proof) (*semper, *http.Response) {
	h.t.Helper()
	req, _ := http.NewRequest(http.MethodGet, "https://"+relay.ConnectHost(domain)+relay.ListenPath, nil)
	p.Apply(req.Header)
	res, err := h.client().Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	if res.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		res.Body = io.NopCloser(bytes.NewReader(b))
		return nil, res
	}
	s := &semper{h: h, id: id, res: res, lines: make(chan relay.Line, 16)}
	go func() {
		defer close(s.lines)
		sc := bufio.NewScanner(res.Body)
		for sc.Scan() {
			var l relay.Line
			if json.Unmarshal(sc.Bytes(), &l) == nil {
				s.lines <- l
			}
		}
	}()
	h.t.Cleanup(func() { res.Body.Close() })
	return s, res
}

func (h *harness) listen(id relay.Identity) *semper {
	h.t.Helper()
	p, err := id.Prove(relay.ConnectHost(domain), time.Now())
	if err != nil {
		h.t.Fatal(err)
	}
	s, res := h.listenWith(id, p)
	if s == nil {
		b, _ := io.ReadAll(res.Body)
		h.t.Fatalf("listen: %d %s", res.StatusCode, b)
	}
	if l := s.next(); l.Host != relay.Host(id.ID(), domain) {
		h.t.Fatalf("first line %+v", l)
	}
	return s
}

func (s *semper) next() relay.Line {
	s.h.t.Helper()
	for {
		select {
		case l, ok := <-s.lines:
			if !ok {
				s.h.t.Fatal("the listen stream ended")
			}
			if l.Ping {
				continue
			}
			return l
		case <-time.After(5 * time.Second):
			s.h.t.Fatal("no line from the relay")
		}
	}
}

// ended reports whether the stream ends within a few seconds.
func (s *semper) ended() bool {
	deadline := time.After(5 * time.Second)
	for {
		select {
		case _, ok := <-s.lines:
			if !ok {
				return true
			}
		case <-deadline:
			return false
		}
	}
}

// accept takes one token the way the daemon does: an upgrade, then the
// preamble, then the public client's bytes.
func (h *harness) accept(token string) (net.Conn, netip.AddrPort, int) {
	h.t.Helper()
	raw, err := net.Dial("tcp", h.addr)
	if err != nil {
		h.t.Fatal(err)
	}
	c := tls.Client(raw, &tls.Config{ServerName: relay.ConnectHost(domain), RootCAs: h.ca.Pool(), MinVersion: tls.VersionTLS12, NextProtos: []string{"http/1.1"}})
	req, _ := http.NewRequest(http.MethodPost, "https://"+relay.ConnectHost(domain)+relay.AcceptPath+token, nil)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", relay.Proto)
	if err := req.Write(c); err != nil {
		h.t.Fatal(err)
	}
	br := bufio.NewReader(c)
	res, err := http.ReadResponse(br, req)
	if err != nil {
		h.t.Fatal(err)
	}
	if res.StatusCode != http.StatusSwitchingProtocols {
		c.Close()
		return nil, netip.AddrPort{}, res.StatusCode
	}
	client, err := relay.ReadPreamble(br)
	if err != nil {
		h.t.Fatal(err)
	}
	return &bufConn{Conn: c, r: br}, client, res.StatusCode
}

// serveTLS answers one public connection as the Semper would: TLS with its
// own certificate, then an echo of one line.
func (h *harness) serveTLS(c net.Conn, host string) {
	tc := tls.Server(c, h.ca.ServerConfig(host))
	defer tc.Close()
	_ = tc.SetDeadline(time.Now().Add(5 * time.Second))
	line, err := bufio.NewReader(tc).ReadString('\n')
	if err != nil {
		return
	}
	_, _ = io.WriteString(tc, "echo: "+line)
}

// tap records every byte a public client sent and got.
type tap struct {
	net.Conn
	mu  sync.Mutex
	buf bytes.Buffer
}

func (t *tap) Read(p []byte) (int, error) {
	n, err := t.Conn.Read(p)
	t.mu.Lock()
	t.buf.Write(p[:n])
	t.mu.Unlock()
	return n, err
}

func (t *tap) Write(p []byte) (int, error) {
	t.mu.Lock()
	t.buf.Write(p)
	t.mu.Unlock()
	return t.Conn.Write(p)
}

func (t *tap) bytes() []byte { t.mu.Lock(); defer t.mu.Unlock(); return bytes.Clone(t.buf.Bytes()) }

// public dials the relay as a platform would, with the Semper's name.
func (h *harness) public(name string) (*tls.Conn, *tap, error) {
	raw, err := net.DialTimeout("tcp", h.addr, 2*time.Second)
	if err != nil {
		return nil, nil, err
	}
	tp := &tap{Conn: raw}
	c := tls.Client(tp, &tls.Config{ServerName: name, RootCAs: h.ca.Pool(), MinVersion: tls.VersionTLS12})
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	return c, tp, c.Handshake()
}

func newID(t *testing.T) relay.Identity {
	t.Helper()
	id, err := relay.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// A platform's connection reaches the Semper that listens for its name,
// with the client's address in front, and the relay sees only TLS.
func TestAPublicConnectionReachesItsSemper(t *testing.T) {
	h := newHarness(t, Limits{})
	id := newID(t)
	s := h.listen(id)
	host := relay.Host(id.ID(), domain)
	got := make(chan netip.AddrPort, 1)
	go func() {
		l := s.next()
		c, client, status := h.accept(l.Accept)
		if status != http.StatusSwitchingProtocols {
			t.Errorf("accept = %d", status)
			return
		}
		got <- client
		h.serveTLS(c, host)
	}()
	c, tp, err := h.public(host)
	if err != nil {
		t.Fatalf("handshake through the relay: %v", err)
	}
	if _, err := io.WriteString(c, "the secret word is marmalade\n"); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(c).ReadString('\n')
	if err != nil || line != "echo: the secret word is marmalade\n" {
		t.Fatalf("answer %q %v", line, err)
	}
	if client := <-got; !client.Addr().IsLoopback() || client.Port() == 0 {
		t.Errorf("the preamble said %v", client)
	}
	if bytes.Contains(tp.bytes(), []byte("marmalade")) {
		t.Error("plain text crossed the relay")
	}
	if strings.Contains(h.log.String(), "marmalade") {
		t.Error("the relay logged a payload")
	}
}

func TestNamesWithNoSemperAreClosed(t *testing.T) {
	h := newHarness(t, Limits{})
	h.listen(newID(t)) // someone else listens
	for _, name := range []string{relay.Host(newID(t).ID(), domain), "example.org", "x." + domain, relay.Host("abcdefghijklmnopqrst", "other")} {
		if _, _, err := h.public(name); err == nil {
			t.Errorf("%s: a handshake completed", name)
		}
	}
	// No name at all.
	raw, err := net.Dial("tcp", h.addr)
	if err != nil {
		t.Fatal(err)
	}
	c := tls.Client(raw, &tls.Config{InsecureSkipVerify: true}) //nolint:gosec // no name is the point
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	if err := c.Handshake(); err == nil {
		t.Error("a hello with no name was answered")
	}
}

func TestListenNeedsAFreshSignatureMadeForThisRelay(t *testing.T) {
	h := newHarness(t, Limits{})
	id := newID(t)
	now := time.Now()
	good, _ := id.Prove(relay.ConnectHost(domain), now)
	cases := map[string]relay.Proof{}
	stale, _ := id.Prove(relay.ConnectHost(domain), now.Add(-3*time.Minute))
	cases["stale"] = stale
	other, _ := id.Prove(relay.ConnectHost("other.run"), now)
	cases["for another relay"] = other
	forged := good
	forged.Key = func() string { p, _ := newID(t).Prove("x", now); return p.Key }()
	cases["another key"] = forged
	cases["no headers"] = relay.Proof{}
	for name, p := range cases {
		if s, res := h.listenWith(id, p); s != nil || res.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s: %d", name, res.StatusCode)
		}
	}
	if s, res := h.listenWith(id, good); s == nil {
		t.Fatalf("a good proof: %d", res.StatusCode)
	}
	// The same proof again: its nonce was used.
	if s, res := h.listenWith(id, good); s != nil || res.StatusCode != http.StatusUnauthorized {
		t.Errorf("a replayed nonce: %d", res.StatusCode)
	}
}

func TestATokenWorksOnceAndNotForLong(t *testing.T) {
	h := newHarness(t, Limits{AcceptWait: 300 * time.Millisecond})
	id := newID(t)
	s := h.listen(id)
	host := relay.Host(id.ID(), domain)
	go h.public(host) //nolint:errcheck // its end is the point
	tok := s.next().Accept
	c, _, status := h.accept(tok)
	if status != http.StatusSwitchingProtocols {
		t.Fatalf("first accept = %d", status)
	}
	defer c.Close()
	if _, _, status := h.accept(tok); status != http.StatusNotFound {
		t.Errorf("the same token again = %d", status)
	}
	if _, _, status := h.accept("made-up"); status != http.StatusNotFound {
		t.Errorf("a made-up token = %d", status)
	}
	// Nobody accepts: the token lapses and the public connection closes.
	done := make(chan error, 1)
	go func() { _, _, err := h.public(host); done <- err }()
	late := s.next().Accept
	select {
	case err := <-done:
		if err == nil {
			t.Error("a connection nobody accepted completed")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the unaccepted connection stayed open")
	}
	if _, _, status := h.accept(late); status != http.StatusNotFound {
		t.Errorf("a lapsed token = %d", status)
	}
}

func TestASecondListenReplacesTheFirst(t *testing.T) {
	h := newHarness(t, Limits{})
	id := newID(t)
	first := h.listen(id)
	h.listen(id)
	if !first.ended() {
		t.Error("the first listen still runs")
	}
}

func TestLimits(t *testing.T) {
	t.Run("connections per id", func(t *testing.T) {
		h := newHarness(t, Limits{ConnsPerID: 1})
		id := newID(t)
		s := h.listen(id)
		host := relay.Host(id.ID(), domain)
		go h.public(host) //nolint:errcheck
		c, _, _ := h.accept(s.next().Accept)
		defer c.Close()
		if _, _, err := h.public(host); err == nil {
			t.Error("a second connection over the cap completed")
		}
	})
	t.Run("new ids per source address", func(t *testing.T) {
		h := newHarness(t, Limits{NewIDsPerIP: 2})
		a, b := newID(t), newID(t)
		h.listen(a)
		h.listen(b)
		h.listen(a) // one it has seen still listens
		p, _ := newID(t).Prove(relay.ConnectHost(domain), time.Now())
		if s, res := h.listenWith(relay.Identity{}, p); s != nil || res.StatusCode != http.StatusTooManyRequests {
			t.Errorf("a third new id = %d", res.StatusCode)
		}
	})
	t.Run("an idle connection closes", func(t *testing.T) {
		h := newHarness(t, Limits{Idle: 200 * time.Millisecond})
		id := newID(t)
		s := h.listen(id)
		host := relay.Host(id.ID(), domain)
		tunnel := make(chan net.Conn, 1)
		go func() {
			c, _, _ := h.accept(s.next().Accept)
			tc := tls.Server(c, h.ca.ServerConfig(host))
			_ = tc.Handshake()
			tunnel <- tc
		}()
		c, _, err := h.public(host)
		if err != nil {
			t.Fatal(err)
		}
		defer (<-tunnel).Close()
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		start := time.Now()
		if _, err := c.Read(make([]byte, 1)); err == nil || time.Since(start) > 4*time.Second {
			t.Errorf("read after idle: %v after %v", err, time.Since(start))
		}
	})
	t.Run("a silent hello closes", func(t *testing.T) {
		h := newHarness(t, Limits{HelloTimeout: 200 * time.Millisecond})
		raw, err := net.Dial("tcp", h.addr)
		if err != nil {
			t.Fatal(err)
		}
		defer raw.Close()
		_ = raw.SetReadDeadline(time.Now().Add(5 * time.Second))
		start := time.Now()
		if _, err := raw.Read(make([]byte, 1)); !errors.Is(err, io.EOF) && !isReset(err) {
			t.Errorf("read: %v", err)
		}
		if time.Since(start) > 4*time.Second {
			t.Error("the relay waited too long for a hello")
		}
	})
	t.Run("connections per source address", func(t *testing.T) {
		h := newHarness(t, Limits{ConnsPerIP: 2, HelloTimeout: 3 * time.Second})
		var held []net.Conn
		for range 2 {
			c, err := net.Dial("tcp", h.addr)
			if err != nil {
				t.Fatal(err)
			}
			held = append(held, c)
		}
		defer func() {
			for _, c := range held {
				c.Close()
			}
		}()
		time.Sleep(100 * time.Millisecond)
		c, err := net.Dial("tcp", h.addr)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
		if _, err := c.Read(make([]byte, 1)); !errors.Is(err, io.EOF) && !isReset(err) {
			t.Errorf("a third connection from one address: %v", err)
		}
	})
}

// TestOneAddressCannotHoldASemper: one address gets half of an id's
// connections, so whoever holds them leaves room for the platform, and a
// connection that ends gives its place back.
func TestOneAddressCannotHoldASemper(t *testing.T) {
	if l := (Limits{}).withDefaults(); l.ConnsPerIDPerIP != 16 || l.ConnsPerID != 32 {
		t.Errorf("one address gets %d of %d", l.ConnsPerIDPerIP, l.ConnsPerID)
	}
	if l := (Limits{ConnsPerID: 1}).withDefaults(); l.ConnsPerIDPerIP != 1 {
		t.Errorf("one address gets %d of 1", l.ConnsPerIDPerIP)
	}
	h := newHarness(t, Limits{ConnsPerID: 4, AcceptWait: time.Minute})
	id := newID(t)
	s := h.listen(id)
	// offer brings a public connection from ip, and says whether it waits for its Semper.
	offer := func(ip string) bool {
		t.Helper()
		public, relayEnd := net.Pipe()
		t.Cleanup(func() { public.Close() })
		h.srv.forward(context.Background(), id.ID(), relayEnd, []byte("hello"), netip.AddrPortFrom(netip.MustParseAddr(ip), 999))
		_ = public.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
		_, err := public.Read(make([]byte, 1))
		return errors.Is(err, os.ErrDeadlineExceeded)
	}
	const one, same64, platform = "2001:db8:1:2::1", "2001:db8:1:2:ffff::9", "203.0.113.9"
	if !offer(one) || !offer(same64) {
		t.Fatal("one address did not get half of the id's connections")
	}
	first := s.next().Accept
	s.next()
	if offer(one) || offer(same64) {
		t.Error("one network took more than half of the id's connections")
	}
	if !offer(platform) {
		t.Error("another address did not get in")
	}
	s.next()
	// One of the first network's ends: its place is free again.
	c, _, _ := h.accept(first)
	c.Close()
	deadline := time.Now().Add(5 * time.Second)
	for !offer(one) {
		if time.Now().After(deadline) {
			t.Fatal("a connection that ended kept its place")
		}
	}
	// The id's own cap holds whoever asks.
	if !offer("198.51.100.4") || offer("198.51.100.5") {
		t.Error("the id did not take 4 connections, its cap")
	}
}

// TestOneAddressCannotFillTheNonces: a listen the relay refuses keeps no
// nonce, and one address keeps only so many, so it cannot use up the relay's
// room for them and lock every other Semper out.
func TestOneAddressCannotFillTheNonces(t *testing.T) {
	now := time.Now()
	deny := filepath.Join(t.TempDir(), "denylist.txt")
	srv, err := New(Options{Domain: domain, TLS: relaytest.NewCA(t).ServerConfig(relay.ConnectHost(domain)), Denylist: deny,
		Limits: Limits{NewIDsPerIP: 2, ListensPerIP: 4}, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	gone, cancel := context.WithCancel(context.Background())
	cancel() // each Semper goes as soon as it listens
	listen := func(id relay.Identity, from string) int {
		t.Helper()
		p, err := id.Prove(relay.ConnectHost(domain), now)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodGet, "https://"+relay.ConnectHost(domain)+relay.ListenPath, nil).WithContext(gone)
		r.RemoteAddr = netip.AddrPortFrom(netip.MustParseAddr(from), 999).String()
		p.Apply(r.Header)
		w := httptest.NewRecorder()
		srv.handler().ServeHTTP(w, r)
		return w.Code
	}
	const one, other = "198.51.100.7", "203.0.113.9"
	known := newID(t)
	for i, want := range []int{200, 200, 429, 429, 429} { // new ids, over the allowance of 2
		id := known
		if i > 0 {
			id = newID(t)
		}
		if got := listen(id, one); got != want {
			t.Errorf("new id %d = %d, want %d", i, got, want)
		}
	}
	if n := len(srv.nonces); n != 2 {
		t.Errorf("%d nonces kept, want the 2 of the listens let in", n)
	}
	for i, want := range []int{200, 200, 429, 429} { // an id it knows, over the 4 listens
		if got := listen(known, one); got != want {
			t.Errorf("listen %d again = %d, want %d", i, got, want)
		}
	}
	if n := len(srv.nonces); n != 4 {
		t.Errorf("%d nonces kept, want 4", n)
	}
	if got := listen(newID(t), other); got != http.StatusOK {
		t.Errorf("a Semper elsewhere = %d", got)
	}
	// One home on IPv6 has a whole /64 of addresses: they count as one.
	for i, want := range []int{200, 200, 429} {
		if got := listen(newID(t), fmt.Sprintf("2001:db8:1:2::%d", i+1)); got != want {
			t.Errorf("new id %d from one /64 = %d, want %d", i, got, want)
		}
	}
	// A denied id keeps none either.
	before := len(srv.nonces)
	denied := newID(t)
	if err := os.WriteFile(deny, []byte(denied.ID()), 0o600); err != nil {
		t.Fatal(err)
	}
	srv.loadDenylist()
	if got := listen(denied, "192.0.2.1"); got != http.StatusForbidden || len(srv.nonces) != before {
		t.Errorf("a denied id = %d, %d nonces kept, want 403 and %d", got, len(srv.nonces), before)
	}
	// Once its nonces lapse, the address may listen again.
	now = now.Add(2*relay.MaxClockSkew + 2*time.Minute)
	if got := listen(known, one); got != http.StatusOK || len(srv.nonces) != 1 {
		t.Errorf("after the nonces lapse = %d, %d kept, want 200 and 1", got, len(srv.nonces))
	}
}

func isReset(err error) bool {
	return err != nil && (strings.Contains(err.Error(), "reset") || strings.Contains(err.Error(), "broken pipe"))
}

func TestTheByteLimiterPacesEachID(t *testing.T) {
	now := time.Unix(0, 0)
	l := newByteLimiter(6000, func() time.Time { return now }) // 100 bytes a second, a minute's worth at once
	if d := l.reserve(6000); d != 0 {
		t.Fatalf("the first minute waits %v", d)
	}
	if d := l.reserve(100); d != time.Second {
		t.Fatalf("100 more bytes wait %v", d)
	}
	now = now.Add(time.Minute)
	if d := l.reserve(1000); d != 0 {
		t.Fatalf("after a minute: %v", d)
	}
}

func TestTheDenylist(t *testing.T) {
	h := newHarness(t, Limits{})
	bad, good := newID(t), newID(t)
	s := h.listen(bad)
	other := h.listen(good)
	if err := os.WriteFile(h.deny, []byte("# abuse report 2026-12-13\n"+bad.ID()+"\nnot-an-id\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !s.ended() {
		t.Fatal("a denied id still listens")
	}
	p, _ := bad.Prove(relay.ConnectHost(domain), time.Now())
	if s, res := h.listenWith(bad, p); s != nil || res.StatusCode != http.StatusForbidden || !strings.Contains(readAll(res), "abuse@example.org") {
		t.Errorf("a denied id listens again = %d", res.StatusCode)
	}
	if _, _, err := h.public(relay.Host(bad.ID(), domain)); err == nil {
		t.Error("a denied id's name still answers")
	}
	// The other one is untouched, until the whole relay is turned off.
	go h.public(relay.Host(good.ID(), domain)) //nolint:errcheck
	if l := other.next(); l.Accept == "" {
		t.Fatal("the other id lost its connection")
	}
	if err := os.WriteFile(h.deny, []byte("*\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !other.ended() {
		t.Error("* left an id listening")
	}
}

func readAll(res *http.Response) string {
	b, _ := io.ReadAll(res.Body)
	return string(b)
}

// The relay keeps no payload, token, nonce or signature in its log.
func TestTheRelayNeverLogsPayloadsTokensOrSignatures(t *testing.T) {
	h := newHarness(t, Limits{})
	id := newID(t)
	p, _ := id.Prove(relay.ConnectHost(domain), time.Now())
	s, res := h.listenWith(id, p)
	if s == nil {
		t.Fatalf("listen: %d", res.StatusCode)
	}
	s.next()
	host := relay.Host(id.ID(), domain)
	var token string
	go func() {
		l := s.next()
		token = l.Accept
		c, _, _ := h.accept(l.Accept)
		h.serveTLS(c, host)
	}()
	c, _, err := h.public(host)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(c, "Authorization: Bearer smp_at_supersecret\n")
	_, _ = bufio.NewReader(c).ReadString('\n')
	// A replay and a bad signature log their refusals.
	h.listenWith(id, p)
	bad := p
	bad.Signature = "AAAA"
	h.listenWith(id, bad)
	log := h.log.String()
	for _, secret := range []string{"supersecret", "Bearer", token, p.Signature, p.Nonce} {
		if secret != "" && strings.Contains(log, secret) {
			t.Errorf("the log holds %q:\n%s", secret, log)
		}
	}
	if !strings.Contains(log, id.ID()) {
		t.Errorf("the log does not say which id listened:\n%s", log)
	}
}

func TestTheRelaysOwnPageNamesTheAbuseContact(t *testing.T) {
	h := newHarness(t, Limits{})
	res, err := h.client().Get("https://" + relay.ConnectHost(domain) + "/")
	if err != nil {
		t.Fatal(err)
	}
	if body := readAll(res); res.StatusCode != http.StatusOK || !strings.Contains(body, "abuse@example.org") || !strings.Contains(body, "does not read them") {
		t.Errorf("/ = %d %q", res.StatusCode, body)
	}
	if res.ProtoMajor != 1 {
		t.Errorf("the relay speaks %s: upgrades need HTTP/1.1", res.Proto)
	}
	if res, _ := h.client().Get("https://" + relay.ConnectHost(domain) + "/nothing"); res.StatusCode != http.StatusNotFound {
		t.Errorf("/nothing = %d", res.StatusCode)
	}
}

func TestNewChecksItsOptions(t *testing.T) {
	ca := relaytest.NewCA(t)
	for name, o := range map[string]Options{
		"no domain": {TLS: ca.ServerConfig("x")},
		"no tls":    {Domain: domain},
		"bad":       {Domain: "Not A Domain", TLS: ca.ServerConfig("x")},
	} {
		if _, err := New(o); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	_ = fmt.Sprint
}
