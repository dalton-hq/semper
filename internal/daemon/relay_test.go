package daemon

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/gen/semper/v1/semperv1connect"
	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/provider"
	mcpconn "github.com/dalton-hq/semper/internal/provider/connector"
	"github.com/dalton-hq/semper/internal/relay"
	relayclient "github.com/dalton-hq/semper/internal/relay/client"
	"github.com/dalton-hq/semper/internal/relay/relaytest"
	"github.com/dalton-hq/semper/internal/relay/server"
)

const relayDomain = "test"

// tapListener records every byte the relay read from and wrote to the
// public: everything it forwarded, as it saw it.
type tapListener struct {
	net.Listener
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *tapListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &tapConn{Conn: c, l: l}, nil
}

func (l *tapListener) seen() []byte {
	l.mu.Lock()
	defer l.mu.Unlock()
	return bytes.Clone(l.buf.Bytes())
}

type tapConn struct {
	net.Conn
	l *tapListener
}

func (c *tapConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.l.mu.Lock()
	c.l.buf.Write(p[:n])
	c.l.mu.Unlock()
	return n, err
}

func (c *tapConn) Write(p []byte) (int, error) {
	c.l.mu.Lock()
	c.l.buf.Write(p)
	c.l.mu.Unlock()
	return c.Conn.Write(p)
}

type testRelay struct {
	ca   *relaytest.CA
	tap  *tapListener
	addr string
	log  *syncLog
}

type syncLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *syncLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}
func (l *syncLog) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.buf.String() }

// startRelay runs the Semper relay in this process, on loopback, for the
// domain "test", with a test authority in place of Let's Encrypt.
func startRelay(t *testing.T) *testRelay {
	t.Helper()
	ca := relaytest.NewCA(t)
	lg := &syncLog{}
	srv, err := server.New(server.Options{Domain: relayDomain, TLS: ca.ServerConfig(relay.ConnectHost(relayDomain)), Abuse: "abuse@example.org",
		Limits: server.Limits{Ping: 200 * time.Millisecond}, Logger: slog.New(slog.NewTextHandler(lg, &slog.HandlerOptions{Level: slog.LevelDebug}))})
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tap := &tapListener{Listener: ln}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = srv.Serve(ctx, tap) }()
	t.Cleanup(func() { cancel(); <-done })
	return &testRelay{ca: ca, tap: tap, addr: ln.Addr().String(), log: lg}
}

func (r *testRelay) dial(ctx context.Context, network, _ string) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, network, r.addr)
}

// platform is Claude's or ChatGPT's side: the public internet, where every
// name under the relay's domain leads to the relay.
func (r *testRelay) platform() *http.Client {
	tr := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if !strings.HasSuffix(strings.TrimSuffix(addr, ":443"), "."+relayDomain) {
				return nil, fmt.Errorf("the test internet has no %s", addr)
			}
			return r.dial(ctx, network, addr)
		},
		TLSClientConfig:   &tls.Config{RootCAs: r.ca.Pool(), MinVersion: tls.VersionTLS12},
		ForceAttemptHTTP2: false,
	}
	return &http.Client{Transport: tr, Timeout: 10 * time.Second}
}

type bearerVia struct {
	next  http.RoundTripper
	token string
}

func (b bearerVia) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return b.next.RoundTrip(r)
}

func relaySetup(t *testing.T, client semperv1connect.SemperServiceClient, p string, check bool) *semperv1.ConnectorSetup {
	t.Helper()
	res, err := client.GetConnectorSetup(context.Background(), connect.NewRequest(&semperv1.GetConnectorSetupRequest{Provider: p, CheckDoor: check}))
	if err != nil {
		t.Fatal(err)
	}
	return res.Msg.Setup
}

func waitRelay(t *testing.T, client semperv1connect.SemperServiceClient, want string) *semperv1.ConnectorSetup {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		st := relaySetup(t, client, "claude-duet", false)
		if st.Relay != nil && st.Relay.State == want {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("relay %+v, want %s", st.Relay, want)
		}
		time.Sleep(30 * time.Millisecond)
	}
}

// TestTheConnectorThroughTheRelay: Claude Duet reaches Semper at its
// address on the relay, from the public internet, with no Funnel. The relay
// passes only TLS on: no path, tool or token crosses it in
// the clear. Turning Duet off closes the tunnel at once.
func TestTheConnectorThroughTheRelay(t *testing.T) {
	rl := startRelay(t)
	port := freePort(t)
	cstore := NewMemMCPConnectorStore(MCPConnectorSettings{On: []provider.ID{mcpconn.DuetID}, RelayDomain: relayDomain})
	var mu sync.Mutex
	var certs *relaytest.Source
	dlog := &syncLog{}
	r := start(t, shortDir(t), func(o *Options) {
		o.Logger = slog.New(slog.NewTextHandler(dlog, &slog.HandlerOptions{Level: slog.LevelDebug}))
		o.Official = &OfficialOptions{Store: NewMemOfficialStore(OfficialSettings{Port: port}, ""),
			Connector: &MCPConnectorOptions{Store: cstore, DoorClient: rl.platform(),
				Relay: &RelayOptions{Dial: rl.dial, RootCAs: rl.ca.Pool(), MinBackoff: 20 * time.Millisecond, MaxBackoff: 200 * time.Millisecond,
					CertRetry: 100 * time.Millisecond,
					Certs: func(host string) relayclient.Certs {
						mu.Lock()
						defer mu.Unlock()
						certs = rl.ca.Source(host)
						return certs
					}}}}
	})
	client := apiClient(r, signIn(t, r))
	ctx := context.Background()

	// The address: the relay is the door, and the address is ready.
	st := waitRelay(t, client, "ready")
	key, _ := cstore.RelaySecret(config.RelayKeyItem)
	id, err := relay.ParseIdentity(key)
	if err != nil {
		t.Fatalf("the relay key is not in the keychain: %v", err)
	}
	host := relay.Host(id.ID(), relayDomain)
	base := "https://" + host
	if st.PublicDoor != "relay" || st.Relay.Host != host || st.Relay.Domain != relayDomain || st.ConnectorUrl != base+"/mcp/duet" || st.Relay.Words != "" {
		t.Fatalf("setup = door %q relay %+v url %q", st.PublicDoor, st.Relay, st.ConnectorUrl)
	}
	// Check the door: out through the relay and back.
	if st := relaySetup(t, client, "claude-duet", true); st.Door == nil || !st.Door.Ok || !strings.Contains(st.Door.Words, "through the Semper relay") {
		t.Fatalf("door check = %+v", st.Door)
	}

	// Claude connects from the internet, once the person allows it in Semper.
	d := connDoor{t: t, base: base, client: rl.platform(), public: base}
	walk := d.connectAll(mcpconn.Duet, duetBack, client)
	token := walk.Token
	// The metadata names the relay address, never the computer's own.
	if res, body := d.do(http.MethodGet, "/.well-known/oauth-protected-resource/mcp/duet", "", "", nil); res.StatusCode != http.StatusOK || !strings.Contains(body, base+"/mcp/duet") {
		t.Fatalf("metadata = %d %s", res.StatusCode, body)
	}

	// A tool call, and the held answer, over the relay.
	c := mcp.NewClient(&mcp.Implementation{Name: "claude", Version: "1"}, nil)
	s, err := c.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: base + "/mcp/duet",
		HTTPClient: &http.Client{Transport: bearerVia{next: rl.platform().Transport, token: token}}, MaxRetries: -1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	callTool(t, s, "semper_checkin", map[string]any{"agent": "planner", "run_title": "Weekly plan"})
	callTool(t, s, "semper_ask", map[string]any{"agent": "planner", "question": "Move the standup to 10?", "options": []string{"Yes", "No"}})
	snap := waitFor(t, client, "Duet's ask", func(s *semperv1.GetSnapshotResponse) bool {
		for _, in := range s.Interrupts {
			if in.BotKey == "claude-duet:planner" && in.Ask != nil {
				return true
			}
		}
		return false
	})
	var askID string
	for _, in := range snap.Interrupts {
		if in.BotKey == "claude-duet:planner" {
			askID = in.Id
		}
	}
	if _, err := client.AnswerAsk(ctx, connect.NewRequest(&semperv1.AnswerAskRequest{InterruptId: askID, Action: semperv1.AskAction_ASK_ACTION_CHOOSE,
		Values: []string{"Yes"}, ClientRequestId: "r1"})); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, "the answer waits for semper_answers", func() bool {
		res := callTool(t, s, "semper_answers", map[string]any{"agent": "planner"})
		b, _ := json.Marshal(res.StructuredContent)
		return strings.Contains(string(b), `"text":"Yes"`)
	})

	// The relay saw only TLS: no path, tool, code or token in the clear.
	seen := rl.tap.seen()
	if len(seen) < 1000 {
		t.Fatalf("the relay forwarded only %d bytes", len(seen))
	}
	for _, plain := range []string{"/mcp/duet", "semper_checkin", "semper_answers", "standup", "oauth", "Bearer", token, walk.PageID, walk.Code} {
		if bytes.Contains(seen, []byte(plain)) {
			t.Errorf("%q crossed the relay in the clear", plain)
		}
	}
	// No secret in either log, nor in what the app reads.
	answers, _ := json.Marshal(relaySetup(t, client, "claude-duet", false))
	for _, secret := range []string{token, walk.PageID, walk.Code, key} {
		if strings.Contains(rl.log.String(), secret) {
			t.Error("the relay logged a secret")
		}
		if strings.Contains(dlog.String(), secret) {
			t.Error("Semper logged a secret")
		}
		if strings.Contains(string(answers), secret) {
			t.Error("the setup answer holds a secret")
		}
	}
	for _, header := range []string{relay.HeaderSignature, relay.HeaderNonce, "PRIVATE KEY"} {
		if strings.Contains(dlog.String(), header) {
			t.Errorf("Semper logged %s", header)
		}
	}
	if !strings.Contains(dlog.String(), host) {
		t.Error("Semper's log does not name the address")
	}

	// Every call the relay's run made is one Settings, Usage describes.
	u, err := client.GetUsage(ctx, connect.NewRequest(&semperv1.GetUsageRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range u.Msg.Undescribed {
		if c.Tool == relayclient.UsageTool || c.Tool == "claude-duet" {
			t.Errorf("%s made %s, which no declaration names", c.Tool, c.Key)
		}
	}

	// The person's own Funnel instead: the tunnel closes and the address goes.
	sw, err := client.SetConnectorDoor(ctx, connect.NewRequest(&semperv1.SetConnectorDoorRequest{Provider: "claude-duet", Door: "funnel"}))
	if err != nil {
		t.Fatal(err)
	}
	if sw.Msg.Setup.PublicDoor != "funnel" || strings.Contains(sw.Msg.Setup.ConnectorUrl, host) {
		t.Fatalf("after funnel = %q %q", sw.Msg.Setup.PublicDoor, sw.Msg.Setup.ConnectorUrl)
	}
	if saved, _ := cstore.Load(); saved.Door != "funnel" {
		t.Errorf("the door was not kept: %+v", saved)
	}
	if _, err := rl.platform().Get(base + "/.well-known/oauth-protected-resource/mcp/duet"); err == nil {
		t.Error("the relay address still answers with the door on Funnel")
	}
	if _, err := client.SetConnectorDoor(ctx, connect.NewRequest(&semperv1.SetConnectorDoorRequest{Provider: "claude-duet", Door: "relay"})); err != nil {
		t.Fatal(err)
	}
	if st := waitRelay(t, client, "ready"); st.Relay.Host != host {
		t.Fatalf("the address changed: %q", st.Relay.Host)
	}

	// Turned off: the tunnel closes at once, and the address is gone.
	if _, err := client.TurnOffConnector(ctx, connect.NewRequest(&semperv1.TurnOffConnectorRequest{Provider: "claude-duet"})); err != nil {
		t.Fatal(err)
	}
	if st := relaySetup(t, client, "claude-duet", false); st.Relay == nil || st.Relay.State != "off" {
		t.Fatalf("after off: %+v", st.Relay)
	}
	if _, err := rl.platform().Get(base + "/.well-known/oauth-protected-resource/mcp/duet"); err == nil {
		t.Error("the relay address answers after turning off")
	}
}

// When the relay or Let's Encrypt fails, the setup says so in words, and
// gets better by itself.
func TestTheRelayDegradesHonestly(t *testing.T) {
	rl := startRelay(t)
	cstore := NewMemMCPConnectorStore(MCPConnectorSettings{On: []provider.ID{mcpconn.DuetID}, RelayDomain: relayDomain})
	var mu sync.Mutex
	var certs *relaytest.Source
	var down sync.Mutex
	unreachable := true
	r := start(t, shortDir(t), func(o *Options) {
		o.Official = &OfficialOptions{Store: NewMemOfficialStore(OfficialSettings{Port: freePort(t)}, ""),
			Connector: &MCPConnectorOptions{Store: cstore,
				Relay: &RelayOptions{RootCAs: rl.ca.Pool(), MinBackoff: 20 * time.Millisecond, MaxBackoff: 100 * time.Millisecond, CertRetry: 50 * time.Millisecond,
					Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
						down.Lock()
						defer down.Unlock()
						if unreachable {
							return nil, errors.New("connection refused")
						}
						return rl.dial(ctx, network, addr)
					},
					Certs: func(host string) relayclient.Certs {
						mu.Lock()
						defer mu.Unlock()
						certs = rl.ca.Source(host)
						certs.Fail(errors.New("acme/autocert: unable to satisfy the challenge"))
						return certs
					}}}}
	})
	client := apiClient(r, signIn(t, r))
	st := waitRelay(t, client, "degraded")
	if !strings.Contains(st.Relay.Words, "does not answer") {
		t.Errorf("unreachable: %q", st.Relay.Words)
	}
	down.Lock()
	unreachable = false
	down.Unlock()
	waitStatus(t, "Let's Encrypt's failure is said", func() bool {
		st := relaySetup(t, client, "claude-duet", false)
		return st.Relay.State == "degraded" && strings.Contains(st.Relay.Words, "Let's Encrypt")
	})
	mu.Lock()
	certs.Fail(nil)
	mu.Unlock()
	waitRelay(t, client, "ready")
}

// Until Dalton's relay domain is live there is no default: relay mode says
// so in words, shows no address, and dials nothing. A domain Semper does
// not own would hand its owner every address under it.
func TestNoRelayDomainMeansNoAddressAndNoDial(t *testing.T) {
	if relay.DefaultDomain != "" {
		t.Skip("the hosted relay's domain is set")
	}
	cstore := NewMemMCPConnectorStore(MCPConnectorSettings{On: []provider.ID{mcpconn.DuetID}})
	var dials sync.Mutex
	dialed := 0
	r := start(t, shortDir(t), func(o *Options) {
		o.Official = &OfficialOptions{Store: NewMemOfficialStore(OfficialSettings{Port: freePort(t)}, ""),
			Connector: &MCPConnectorOptions{Store: cstore,
				Relay: &RelayOptions{MinBackoff: 20 * time.Millisecond, MaxBackoff: 100 * time.Millisecond,
					Dial: func(context.Context, string, string) (net.Conn, error) {
						dials.Lock()
						dialed++
						dials.Unlock()
						return nil, errors.New("no dial expected")
					}}}}
	})
	client := apiClient(r, signIn(t, r))
	st := waitRelay(t, client, "degraded")
	if !strings.Contains(st.Relay.Words, "not live yet") || !strings.Contains(st.Relay.Words, "Tailscale Funnel") {
		t.Errorf("words %q", st.Relay.Words)
	}
	if st.Relay.Host != "" || st.ConnectorUrl != "" {
		t.Errorf("an address with no relay: host %q, url %q", st.Relay.Host, st.ConnectorUrl)
	}
	time.Sleep(200 * time.Millisecond)
	dials.Lock()
	defer dials.Unlock()
	if dialed != 0 {
		t.Errorf("dialed %d times with no relay domain", dialed)
	}
}

// Before any platform is on, relay mode with no domain already says the
// relay is not live: the setup sheet never promises an address Semper cannot
// open, the door check says why, and Usage says the same (DECISIONS 245).
func TestNoRelayDomainIsSaidBeforeAPlatformIsOn(t *testing.T) {
	if relay.DefaultDomain != "" {
		t.Skip("the hosted relay's domain is set")
	}
	r := start(t, shortDir(t), func(o *Options) {
		o.Official = &OfficialOptions{Store: NewMemOfficialStore(OfficialSettings{Port: freePort(t)}, ""),
			Connector: &MCPConnectorOptions{Store: NewMemMCPConnectorStore(MCPConnectorSettings{}),
				Relay: &RelayOptions{Dial: func(context.Context, string, string) (net.Conn, error) {
					return nil, errors.New("no dial expected")
				}}}}
	})
	client := apiClient(r, signIn(t, r))
	ctx := context.Background()
	st := relaySetup(t, client, "claude-duet", false)
	if st.On || st.PublicDoor != "relay" || st.Relay == nil || st.Relay.State != "degraded" || st.Relay.Words != relay.NotLiveWords {
		t.Errorf("before a platform is on: on %v, door %q, relay %+v; want the relay not live", st.On, st.PublicDoor, st.Relay)
	}
	usageRelay := func() *semperv1.UsageTool {
		t.Helper()
		u, err := client.GetUsage(ctx, connect.NewRequest(&semperv1.GetUsageRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		for _, tool := range u.Msg.Tools {
			if tool.Id == relayclient.UsageTool {
				return tool
			}
		}
		t.Fatal("no relay on Usage")
		return nil
	}
	if u := usageRelay(); u.Active || u.WhyOff != relay.NotLiveWords || u.GetRelay().GetState() != "degraded" {
		t.Errorf("Usage's relay: active %v, why off %q, relay %+v; want off and not live", u.Active, u.WhyOff, u.Relay)
	}
	if _, err := client.TurnOnConnector(ctx, connect.NewRequest(&semperv1.TurnOnConnectorRequest{Provider: "claude-duet"})); err != nil {
		t.Fatal(err)
	}
	if st := relaySetup(t, client, "claude-duet", true); st.Door == nil || st.Door.Ok || st.Door.Words != relay.NotLiveWords {
		t.Errorf("the door check: %+v, want the relay's own words, never a wait for a light that cannot come", st.Door)
	}
	if u := usageRelay(); u.Active || u.WhyOff != relay.NotLiveWords {
		t.Errorf("Usage's relay with a platform on: active %v, why off %q", u.Active, u.WhyOff)
	}
}

// The demo's relay is made up: an address, ready, and nothing leaves this
// computer.
func TestTheDemoRelayIsMadeUp(t *testing.T) {
	r := start(t, shortDir(t), func(o *Options) {
		o.Demo = true
		o.Official = OfficialDemo(context.Background(), nil)
	})
	client := apiClient(r, signIn(t, r))
	ctx := context.Background()
	if _, err := client.TurnOnConnector(ctx, connect.NewRequest(&semperv1.TurnOnConnectorRequest{Provider: "claude-duet"})); err != nil {
		t.Fatal(err)
	}
	st := relaySetup(t, client, "claude-duet", true)
	if st.PublicDoor != "relay" || st.Relay == nil || st.Relay.State != "ready" || st.Relay.Host != DemoRelayHost ||
		st.ConnectorUrl != "https://"+DemoRelayHost+"/mcp/duet" || st.Door == nil || !st.Door.Ok || !strings.Contains(st.Door.Words, "demo") {
		t.Fatalf("demo setup = %+v", st)
	}
}

// Grok Bot's official mode alone opens the door but never the relay: its
// /mcp stays on the person's tailnet. The relay opens with the first
// connector platform, and closes with the last.
func TestOfficialModeAloneNeverOpensTheRelay(t *testing.T) {
	rl := startRelay(t)
	cstore := NewMemMCPConnectorStore(MCPConnectorSettings{RelayDomain: relayDomain})
	ports := make(chan int, 4)
	var dials sync.Mutex
	dialed := 0
	r := start(t, shortDir(t), func(o *Options) {
		o.Official = &OfficialOptions{Store: NewMemOfficialStore(OfficialSettings{On: true, Port: freePort(t)}, "semper_mcp_test_key_0123456789"),
			Listening: func(p int, _ string) { ports <- p },
			Connector: &MCPConnectorOptions{Store: cstore,
				Relay: &RelayOptions{RootCAs: rl.ca.Pool(), MinBackoff: 20 * time.Millisecond, MaxBackoff: 100 * time.Millisecond,
					Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
						dials.Lock()
						dialed++
						dials.Unlock()
						return rl.dial(ctx, network, addr)
					},
					Certs: func(host string) relayclient.Certs { return rl.ca.Source(host) }}}}
	})
	select {
	case <-ports:
	case <-time.After(15 * time.Second):
		t.Fatal("the door never listened")
	}
	client := apiClient(r, signIn(t, r))
	time.Sleep(200 * time.Millisecond)
	if st := relaySetup(t, client, "claude-duet", false); st.Relay == nil || st.Relay.State != "off" || st.PublicDoor != "relay" {
		t.Fatalf("with official mode alone: %+v", st.Relay)
	}
	dials.Lock()
	n := dialed
	dials.Unlock()
	if n != 0 {
		t.Fatalf("the tunnel dialed the relay %d times with only official mode on", n)
	}
	if key, _ := cstore.RelaySecret(config.RelayKeyItem); key != "" {
		t.Error("a relay key was made with no connector platform on")
	}
	ctx := context.Background()
	if _, err := client.TurnOnConnector(ctx, connect.NewRequest(&semperv1.TurnOnConnectorRequest{Provider: "openai-dots"})); err != nil {
		t.Fatal(err)
	}
	waitRelay(t, client, "ready")
	if _, err := client.TurnOffConnector(ctx, connect.NewRequest(&semperv1.TurnOffConnectorRequest{Provider: "openai-dots"})); err != nil {
		t.Fatal(err)
	}
	if st := relaySetup(t, client, "claude-duet", false); st.Relay.State != "off" {
		t.Fatalf("after the last platform went: %+v", st.Relay)
	}
}
