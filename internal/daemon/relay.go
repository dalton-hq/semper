package daemon

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"time"

	"github.com/dalton-hq/semper/internal/api"
	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/official"
	"github.com/dalton-hq/semper/internal/relay"
	relayclient "github.com/dalton-hq/semper/internal/relay/client"
)

// DemoRelayHost is the demo's made-up address on the Semper relay. Nothing
// dials it.
var DemoRelayHost = "demodemodemodemodemo." + relay.Shown(relay.DefaultDomain)

// RelayOptions turns on the Semper relay as the connector's public door
// (DECISIONS 228 to 230). Zero values: the relay at connect.<domain>:443,
// this computer's roots, and Let's Encrypt for the address's certificate.
// Tests point each at a fake on loopback.
type RelayOptions struct {
	Dial    func(ctx context.Context, network, addr string) (net.Conn, error)
	RootCAs *x509.CertPool
	// Certs is the address's certificate source. nil: Let's Encrypt, with
	// the certificate and its account key in the OS keychain.
	Certs func(host string) relayclient.Certs
	// MinBackoff and MaxBackoff pace the tunnel's tries: 1 s and 5 min.
	MinBackoff, MaxBackoff time.Duration
	// CertRetry is the first wait after Let's Encrypt fails:
	// relayclient.DefaultCertRetry, then doubling up to MaxCertRetry.
	CertRetry time.Duration
	// ACME is the ACME directory for the address's certificate, and
	// ACMERoots checks its server. Zero: Let's Encrypt and this computer's
	// roots. Only lab mode sets them, to the lab's Pebble (DECISIONS 235).
	ACME      string
	ACMERoots *x509.CertPool
}

// relayCtl keeps this computer's address on the relay while the door is
// open in relay mode: the tunnel, the certificate, and the door's own
// server on the tunnel. Only refreshDoor starts and stops it, under doorMu.
type relayCtl struct {
	c   *mcpConnectorCtl
	opt RelayOptions
	log *slog.Logger

	mu      sync.Mutex
	id      relay.Identity // this Semper's key, once read
	looked  bool           // the keychain was read once
	problem string         // why the relay could not start, or ""
	run     *relayRun
}

// relayRun is one tunnel and its server, from start to stop.
type relayRun struct {
	tun       *relayclient.Tunnel
	certs     relayclient.Certs
	srv       *official.Server
	cancel    context.CancelFunc
	done      chan struct{}
	listening chan struct{}

	mu        sync.Mutex
	certOK    bool
	certWords string
}

func newRelayCtl(c *mcpConnectorCtl, o RelayOptions) *relayCtl {
	if o.CertRetry <= 0 {
		o.CertRetry = relayclient.DefaultCertRetry
	}
	return &relayCtl{c: c, opt: o, log: c.log.With("door", "relay")}
}

// identity is this Semper's relay key from the keychain. create makes one
// when there is none. The key never leaves the keychain and this process.
func (r *relayCtl) identity(create bool) (relay.Identity, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.id.Valid() || (r.looked && !create) {
		return r.id, nil
	}
	r.looked = true
	s, err := r.c.opt.Store.RelaySecret(config.RelayKeyItem)
	if err != nil {
		return relay.Identity{}, fmt.Errorf("read the relay key from the keychain: %w", err)
	}
	if s != "" {
		id, err := relay.ParseIdentity(s)
		if err != nil {
			return relay.Identity{}, fmt.Errorf("the relay key in the keychain is damaged: %w", err)
		}
		r.id = id
		return id, nil
	}
	if !create {
		return relay.Identity{}, nil
	}
	id, err := relay.NewIdentity()
	if err != nil {
		return relay.Identity{}, err
	}
	if err := r.c.opt.Store.SetRelaySecret(config.RelayKeyItem, id.Encode()); err != nil {
		return relay.Identity{}, fmt.Errorf("keep the relay key in the keychain: %w", err)
	}
	r.id = id
	return id, nil
}

// host is this Semper's address on the relay, or "" before it has a key.
func (r *relayCtl) host() string {
	if r == nil {
		return ""
	}
	id, err := r.identity(false)
	domain := r.c.relayDomain()
	if err != nil || !id.Valid() || domain == "" {
		return ""
	}
	return relay.Host(id.ID(), domain)
}

// sync starts the tunnel while the door is open in relay mode, and stops it
// at once otherwise. srv is the door's server, nil while it is closed.
func (r *relayCtl) sync(srv *official.Server) {
	want := srv != nil && r.c.doorMode() == api.DoorRelay
	r.mu.Lock()
	old := r.run
	keep := old != nil && want && old.srv == srv
	if !keep {
		r.run = nil
	}
	if !want {
		r.problem = ""
	}
	r.mu.Unlock()
	if keep {
		return
	}
	if old != nil {
		old.stop()
		r.log.Info("the Semper relay: the tunnel is closed")
	}
	if want {
		r.start(srv)
	}
}

func (r *relayCtl) fail(words string, err error) {
	r.log.Warn("the Semper relay could not start", "err", err)
	r.mu.Lock()
	r.problem = words
	r.mu.Unlock()
}

// start opens the tunnel and serves the door on it. Called by sync only.
func (r *relayCtl) start(srv *official.Server) {
	if r.c.relayDomain() == "" {
		r.log.Info("the Semper relay has no domain yet; no tunnel")
		r.mu.Lock()
		r.problem = relay.NotLiveWords
		r.mu.Unlock()
		return
	}
	id, err := r.identity(true)
	if err != nil {
		r.fail("Semper could not read or keep its relay key in this computer's keychain, so it has no address. Check that the keychain is unlocked and Semper may use it, then turn the connector off and on.", err)
		return
	}
	domain := r.c.relayDomain()
	run := &relayRun{srv: srv, done: make(chan struct{}), listening: make(chan struct{}, 1)}
	tun, err := relayclient.New(relayclient.Options{Domain: domain, Identity: id, Dial: r.opt.Dial, RootCAs: r.opt.RootCAs,
		MinBackoff: r.opt.MinBackoff, MaxBackoff: r.opt.MaxBackoff, Version: r.c.door.opt.Version, Logger: r.log,
		OnState: func(st relayclient.State) {
			// Never a lock here: Close calls this.
			if st.Phase == relayclient.Listening {
				select {
				case run.listening <- struct{}{}:
				default:
				}
			}
		}})
	if err != nil {
		r.fail(fmt.Sprintf("The relay domain %q in config.toml is not one Semper can use. Fix relay_domain under [connector], or remove it.", domain), err)
		return
	}
	host := tun.Host()
	if r.opt.Certs != nil {
		run.certs = r.opt.Certs(host)
	} else {
		run.certs = relayclient.NewAutocert(relayclient.AutocertOptions{Host: host, Version: r.c.door.opt.Version,
			DirectoryURL: r.opt.ACME, RootCAs: r.opt.ACMERoots,
			Cache: relayclient.SecretCache{Secrets: relaySecrets{r.c.opt.Store}, Prefix: config.RelayCertPrefix}})
	}
	run.tun = tun
	ctx, cancel := context.WithCancel(r.c.door.rs.ctx)
	run.cancel = cancel
	r.mu.Lock()
	r.run, r.problem = run, ""
	r.mu.Unlock()

	tun.Start(ctx)
	ln := tls.NewListener(tun, run.certs.TLSConfig())
	rs := r.c.door.rs
	rs.wg.Add(1)
	go func() {
		defer rs.wg.Done()
		defer close(run.done)
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			run.certLoop(ctx, r.opt.CertRetry, r.log)
		}()
		if err := srv.Serve(ctx, ln); err != nil && ctx.Err() == nil && !errors.Is(err, net.ErrClosed) {
			r.log.Warn("the door on the Semper relay stopped", "err", err)
		}
		cancel()
		wg.Wait()
	}()
	r.log.Info("the Semper relay: the tunnel opens", "address", host)
}

// stop closes the tunnel and every connection on it at once, then waits.
func (run *relayRun) stop() {
	run.cancel()
	run.tun.Close()
	<-run.done
}

// certLoop gets the address's certificate once the relay forwards: Let's
// Encrypt checks through the tunnel. After a failure it waits, longer each
// time.
func (run *relayRun) certLoop(ctx context.Context, retry time.Duration, log *slog.Logger) {
	select {
	case <-ctx.Done():
		return
	case <-run.listening:
	}
	wait := retry
	for {
		err := run.certs.Ready(ctx)
		if ctx.Err() != nil {
			return
		}
		run.mu.Lock()
		run.certOK, run.certWords = err == nil, relayclient.CertWords(err)
		run.mu.Unlock()
		if err == nil {
			log.Info("the Semper relay: the address's certificate is ready")
			return
		}
		log.Warn("the Semper relay: the address's certificate is not issued yet", "err", err, "again_in", wait)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(wait*2, relayclient.MaxCertRetry)
	}
}

func (run *relayRun) cert() (bool, string) {
	run.mu.Lock()
	defer run.mu.Unlock()
	return run.certOK, run.certWords
}

// state is what the setup sheet shows of the relay.
func (r *relayCtl) state(open bool) api.ConnectorRelay {
	domain := r.c.relayDomain()
	out := api.ConnectorRelay{State: api.RelayOff, Domain: domain}
	if r.c.door.opt.Demo {
		out.Host = DemoRelayHost
		if open {
			out.State = api.RelayReady
		}
		return out
	}
	if domain == "" {
		// Not live (DECISIONS 233), even before a platform is on: the setup
		// sheet must not promise an address Semper cannot open (DECISIONS 245).
		out.State, out.Words = api.RelayDegraded, relay.NotLiveWords
		return out
	}
	out.Host = r.host()
	r.mu.Lock()
	run, problem := r.run, r.problem
	r.mu.Unlock()
	if run == nil {
		if problem != "" {
			out.State, out.Words = api.RelayDegraded, problem
		}
		return out
	}
	out.Host = run.tun.Host()
	st := run.tun.State()
	switch st.Phase {
	case relayclient.Listening:
		ok, words := run.cert()
		switch {
		case ok:
			out.State = api.RelayReady
		case words != "":
			out.State, out.Words = api.RelayDegraded, words
		default:
			out.State = api.RelayConnecting
		}
	case relayclient.Unreachable, relayclient.Refused:
		out.State, out.Words = api.RelayDegraded, st.Words
	default:
		out.State = api.RelayConnecting
	}
	return out
}

// relaySecrets keeps the certificate's pieces in the keychain through the
// connector's store.
type relaySecrets struct{ s MCPConnectorStore }

func (r relaySecrets) Secret(item string) (string, error) { return r.s.RelaySecret(item) }
func (r relaySecrets) SetSecret(item, value string) error { return r.s.SetRelaySecret(item, value) }
