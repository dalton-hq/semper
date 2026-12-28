package client

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/relay"
	"github.com/dalton-hq/semper/internal/relay/relaytest"
	"github.com/dalton-hq/semper/internal/relay/server"
)

const domain = "test"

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

// relayRig is an in-process relay on loopback, which can be stopped and
// started again on the same port.
type relayRig struct {
	t      *testing.T
	ca     *relaytest.CA
	mu     sync.Mutex
	addr   string
	deny   string
	cancel context.CancelFunc
	done   chan struct{}
	log    *logBuf
}

func newRelay(t *testing.T) *relayRig {
	t.Helper()
	r := &relayRig{t: t, ca: relaytest.NewCA(t), deny: filepath.Join(t.TempDir(), "deny.txt"), log: &logBuf{}}
	r.start("127.0.0.1:0")
	t.Cleanup(r.stop)
	return r
}

func (r *relayRig) start(addr string) {
	r.t.Helper()
	srv, err := server.New(server.Options{Domain: domain, TLS: r.ca.ServerConfig(relay.ConnectHost(domain)), Denylist: r.deny,
		DenylistEvery: 50 * time.Millisecond, Abuse: "abuse@example.org", Limits: server.Limits{Ping: 100 * time.Millisecond},
		Logger: slog.New(slog.NewTextHandler(r.log, &slog.HandlerOptions{Level: slog.LevelDebug}))})
	if err != nil {
		r.t.Fatal(err)
	}
	var ln net.Listener
	for range 50 { // the old listener may take a moment to let go of the port
		if ln, err = net.Listen("tcp", addr); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		r.t.Fatal(err)
	}
	r.mu.Lock()
	r.addr = ln.Addr().String()
	r.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	r.cancel, r.done = cancel, make(chan struct{})
	go func() { defer close(r.done); _ = srv.Serve(ctx, ln) }()
}

func (r *relayRig) stop() {
	if r.cancel != nil {
		r.cancel()
		<-r.done
		r.cancel = nil
	}
}

func (r *relayRig) address() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.addr
}

func (r *relayRig) dial(ctx context.Context, network, _ string) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, network, r.address())
}

func (r *relayRig) tunnel(t *testing.T, id relay.Identity, tweak func(*Options)) (*Tunnel, *logBuf) {
	t.Helper()
	lb := &logBuf{}
	o := Options{Domain: domain, Identity: id, Dial: r.dial, RootCAs: r.ca.Pool(), MinBackoff: 20 * time.Millisecond, MaxBackoff: 100 * time.Millisecond,
		Quiet: 2 * time.Second, Logger: slog.New(slog.NewTextHandler(lb, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	if tweak != nil {
		tweak(&o)
	}
	tn, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	tn.Start(context.Background())
	t.Cleanup(func() { tn.Close() })
	return tn, lb
}

func waitPhase(t *testing.T, tn *Tunnel, want Phase) State {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		st := tn.State()
		if st.Phase == want {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("phase %s (%q), want %s", st.Phase, st.Words, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func newID(t *testing.T) relay.Identity {
	t.Helper()
	id, err := relay.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// public dials the relay as a platform would.
func (r *relayRig) public(host string) (*tls.Conn, error) {
	raw, err := net.DialTimeout("tcp", r.address(), 2*time.Second)
	if err != nil {
		return nil, err
	}
	c := tls.Client(raw, &tls.Config{ServerName: host, RootCAs: r.ca.Pool(), MinVersion: tls.VersionTLS12})
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	return c, c.Handshake()
}

// echo serves TLS for host on every connection the tunnel accepts.
func echo(tn *Tunnel, ca *relaytest.CA, host string, addrs chan<- net.Addr) {
	ln := tls.NewListener(tn, ca.ServerConfig(host))
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		if addrs != nil {
			addrs <- c.RemoteAddr()
		}
		go func() {
			defer c.Close()
			line, err := bufio.NewReader(c).ReadString('\n')
			if err == nil {
				io.WriteString(c, "echo: "+line)
			}
		}()
	}
}

func TestATunnelListensAndAccepts(t *testing.T) {
	r := newRelay(t)
	id := newID(t)
	tn, logs := r.tunnel(t, id, nil)
	if tn.Host() != relay.Host(id.ID(), domain) {
		t.Fatalf("host %q", tn.Host())
	}
	st := waitPhase(t, tn, Listening)
	if st.Words != "" {
		t.Errorf("listening says %q", st.Words)
	}
	addrs := make(chan net.Addr, 1)
	go echo(tn, r.ca, tn.Host(), addrs)
	c, err := r.public(tn.Host())
	if err != nil {
		t.Fatalf("a platform's handshake: %v", err)
	}
	io.WriteString(c, "hello\n")
	if line, err := bufio.NewReader(c).ReadString('\n'); err != nil || line != "echo: hello\n" {
		t.Fatalf("answer %q %v", line, err)
	}
	// The connection's address is the platform's, from the relay's preamble.
	if a := (<-addrs).(*net.TCPAddr); !a.IP.IsLoopback() || a.Port == 0 || a.Port == tcpPort(r.address()) {
		t.Errorf("remote address %v", a)
	}
	for _, secret := range []string{id.Encode(), "Semper-Relay-Signature", "/v1/accept/"} {
		if strings.Contains(logs.String(), secret) {
			t.Errorf("the tunnel logged %q", secret)
		}
	}
}

// TestATokenThatIsNoneIsRefused: whatever a relay sends as a token, the
// daemon keeps running, dials nothing for it and takes the next good one.
func TestATokenThatIsNoneIsRefused(t *testing.T) {
	ca := relaytest.NewCA(t)
	id := newID(t)
	bad := []string{"%zz", "a b", "a/../b", "a?b=c", "a#b", "\r\nHost: x", "\u0000", "é", strings.Repeat("a", 4000)}
	good, err := relay.NewToken()
	if err != nil {
		t.Fatal(err)
	}
	accepts := make(chan string, len(bad)+1)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if tok, ok := strings.CutPrefix(r.URL.Path, relay.AcceptPath); ok {
			accepts <- tok
			http.NotFound(w, r)
			return
		}
		enc := json.NewEncoder(w)
		_ = enc.Encode(relay.Line{Host: relay.Host(id.ID(), domain)})
		for _, tok := range append(bad, good) {
			_ = enc.Encode(relay.Line{Accept: tok})
		}
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	srv.TLS = ca.ServerConfig(relay.ConnectHost(domain))
	srv.StartTLS()
	t.Cleanup(srv.Close)
	r := &relayRig{t: t, ca: ca, addr: srv.Listener.Addr().String()}
	tn, logs := r.tunnel(t, id, nil)
	waitPhase(t, tn, Listening)
	select {
	case tok := <-accepts:
		if tok != good {
			t.Errorf("the tunnel asked for %q", tok)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the good token was not taken")
	}
	select {
	case tok := <-accepts:
		t.Errorf("the tunnel asked for %q too", tok)
	case <-time.After(200 * time.Millisecond):
	}
	if st := tn.State(); st.Phase != Listening {
		t.Errorf("phase %s after the bad tokens, want %s", st.Phase, Listening)
	}
	if strings.Contains(logs.String(), "%zz") || strings.Contains(logs.String(), good) {
		t.Error("the tunnel logged a token")
	}
}

func tcpPort(addr string) int {
	a, _ := net.ResolveTCPAddr("tcp", addr)
	return a.Port
}

func TestTheTunnelComesBackAfterTheRelayGoes(t *testing.T) {
	r := newRelay(t)
	tn, _ := r.tunnel(t, newID(t), nil)
	waitPhase(t, tn, Listening)
	r.stop()
	st := waitPhase(t, tn, Unreachable)
	if !strings.Contains(st.Words, "does not answer") {
		t.Errorf("words %q", st.Words)
	}
	r.start(r.address())
	waitPhase(t, tn, Listening)
	go echo(tn, r.ca, tn.Host(), nil)
	if _, err := r.public(tn.Host()); err != nil {
		t.Fatalf("after the relay came back: %v", err)
	}
}

func TestARefusedAddressSaysWhy(t *testing.T) {
	r := newRelay(t)
	id := newID(t)
	if err := os.WriteFile(r.deny, []byte(id.ID()+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	tn, _ := r.tunnel(t, id, nil)
	st := waitPhase(t, tn, Refused)
	if !strings.Contains(st.Words, "turned this address off") || !strings.Contains(st.Words, "abuse@example.org") {
		t.Errorf("words %q", st.Words)
	}
}

func TestAClockFarOffSaysSo(t *testing.T) {
	r := newRelay(t)
	tn, _ := r.tunnel(t, newID(t), func(o *Options) { o.Now = func() time.Time { return time.Now().Add(10 * time.Minute) } })
	st := waitPhase(t, tn, Refused)
	if !strings.Contains(st.Words, "clock") {
		t.Errorf("words %q", st.Words)
	}
}

func TestCloseEndsTheTunnelAtOnce(t *testing.T) {
	r := newRelay(t)
	tn, _ := r.tunnel(t, newID(t), nil)
	waitPhase(t, tn, Listening)
	accepted := make(chan net.Conn, 1)
	go func() {
		c, err := tn.Accept()
		if err == nil {
			accepted <- c
		}
	}()
	pub, err := net.Dial("tcp", r.address())
	if err != nil {
		t.Fatal(err)
	}
	defer pub.Close()
	go tls.Client(pub, &tls.Config{ServerName: tn.Host(), RootCAs: r.ca.Pool()}).Handshake() //nolint:errcheck
	select {
	case <-accepted:
	case <-time.After(5 * time.Second):
		t.Fatal("nothing was accepted")
	}
	if err := tn.Close(); err != nil {
		t.Fatal(err)
	}
	if st := tn.State(); st.Phase != Off {
		t.Errorf("after Close: %s", st.Phase)
	}
	if _, err := tn.Accept(); !errors.Is(err, net.ErrClosed) {
		t.Errorf("Accept after Close: %v", err)
	}
	// The platform's connection is cut, and the name no longer answers.
	_ = pub.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := io.ReadAll(pub); err != nil && !strings.Contains(err.Error(), "reset") {
		t.Errorf("the platform's connection: %v", err)
	}
	if _, err := r.public(tn.Host()); err == nil {
		t.Error("the name still answers after Close")
	}
}

func TestATunnelNeedsADomainAndAKey(t *testing.T) {
	if _, err := New(Options{Domain: domain}); err == nil {
		t.Error("no key")
	}
	if _, err := New(Options{Identity: newID(t), Domain: "Not A Domain"}); err == nil {
		t.Error("a bad domain")
	}
}
