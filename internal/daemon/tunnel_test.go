package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/gen/semper/v1/semperv1connect"
	"github.com/dalton-hq/semper/internal/api"
	"github.com/dalton-hq/semper/internal/provider"
	mcpconn "github.com/dalton-hq/semper/internal/provider/connector"
	"github.com/dalton-hq/semper/internal/relay"
	cftunnel "github.com/dalton-hq/semper/internal/tunnel"
)

const (
	tunnelHost = "brave-otter.trycloudflare.com"
	tunnelBase = "https://" + tunnelHost
	nextHost   = "calm-heron.trycloudflare.com"
	nextBase   = "https://" + nextHost
)

// fakeCloudflared stands in for cloudflared in the daemon: each start does
// the next step of its script, "up:<host>" (serves /quicktunnel and /ready
// on the metrics port its arguments name) or "busy" (Cloudflare's 429, then
// it exits). drop and back take its connections to Cloudflare away and give
// them back. It never runs anything and calls no one.
type fakeCloudflared struct {
	t *testing.T

	mu      sync.Mutex
	script  []string
	procs   map[int]*fakeTunnelProc
	next    int
	doors   []string
	stopped []int
}

type fakeTunnelProc struct {
	done chan struct{}
	srv  *http.Server
	once sync.Once
	down atomic.Bool // no connection to Cloudflare: /ready answers 503
}

func (p *fakeTunnelProc) exit() {
	p.once.Do(func() {
		if p.srv != nil {
			p.srv.Close()
		}
		close(p.done)
	})
}

func newFakeCloudflared(t *testing.T, script ...string) *fakeCloudflared {
	f := &fakeCloudflared{t: t, script: script, procs: map[int]*fakeTunnelProc{}, next: 7100}
	t.Cleanup(func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, p := range f.procs {
			p.exit()
		}
	})
	return f
}

func (f *fakeCloudflared) Start(_ string, args []string, log string) (cftunnel.Proc, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(args) != 8 || len(f.script) == 0 {
		f.t.Errorf("an unexpected cloudflared %v", args)
		return cftunnel.Proc{}, errors.New("unexpected")
	}
	conf, err := os.ReadFile(args[7])
	if err != nil {
		f.t.Errorf("cloudflared's configuration: %v", err)
	}
	_, door, _ := strings.Cut(string(conf), "service: ")
	f.doors = append(f.doors, strings.Trim(strings.TrimSpace(door), `"`))
	step := f.script[0]
	f.script = f.script[1:]
	f.next++
	p := &fakeTunnelProc{done: make(chan struct{})}
	f.procs[f.next] = p
	switch {
	case step == "busy":
		os.WriteFile(log, []byte(`ERR Error unmarshaling QuickTunnel response: error code: 1015 status_code="429 Too Many Requests"`+"\n"), 0o600)
		p.exit()
	case strings.HasPrefix(step, "up:"):
		host := strings.TrimPrefix(step, "up:")
		ln, err := net.Listen("tcp", args[3])
		if err != nil {
			f.t.Errorf("listen %s: %v", args[3], err)
			p.exit()
			break
		}
		p.srv = &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/quicktunnel":
				fmt.Fprintf(w, `{"hostname":"%s"}`, host)
			case r.URL.Path == "/ready" && p.down.Load():
				w.WriteHeader(http.StatusServiceUnavailable)
				fmt.Fprint(w, `{"status":503,"readyConnections":0}`)
			case r.URL.Path == "/ready":
				fmt.Fprint(w, `{"status":200,"readyConnections":4}`)
			default:
				http.NotFound(w, r)
			}
		})}
		go p.srv.Serve(ln)
	}
	return cftunnel.Proc{Pid: f.next, Done: p.done}, nil
}

func (f *fakeCloudflared) Alive(pid int) bool {
	f.mu.Lock()
	p := f.procs[pid]
	f.mu.Unlock()
	if p == nil {
		return false
	}
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

func (f *fakeCloudflared) Stop(pid int) error {
	f.mu.Lock()
	p := f.procs[pid]
	f.stopped = append(f.stopped, pid)
	f.mu.Unlock()
	if p == nil {
		return errors.New("no such process")
	}
	p.exit()
	return nil
}

func (f *fakeCloudflared) kill(pid int) {
	f.mu.Lock()
	p := f.procs[pid]
	f.mu.Unlock()
	p.exit()
}

// drop and back take the tunnel's connections to Cloudflare away and give
// them back.
func (f *fakeCloudflared) drop(pid int) { f.proc(pid).down.Store(true) }
func (f *fakeCloudflared) back(pid int) { f.proc(pid).down.Store(false) }

func (f *fakeCloudflared) proc(pid int) *fakeTunnelProc {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.procs[pid]
}

func (f *fakeCloudflared) stops() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.stopped)
}

func (f *fakeCloudflared) starts() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.next - 7100
}

// tunnelOpts runs Semper's tunnel on the fake, with cloudflared found where
// Homebrew puts it.
func tunnelOpts(home string, f *fakeCloudflared) *TunnelOptions {
	return &TunnelOptions{Home: home, Runner: f, Find: func() string { return "/opt/homebrew/bin/cloudflared" },
		Poll: 5 * time.Millisecond, Watch: 20 * time.Millisecond, CheckEvery: 10 * time.Millisecond}
}

// noDial is a relay that must never be dialed.
func noDial(t *testing.T) *RelayOptions {
	return &RelayOptions{Dial: func(context.Context, string, string) (net.Conn, error) {
		t.Error("the relay dialed")
		return nil, errors.New("no dial expected")
	}}
}

func waitTunnel(t *testing.T, client semperv1connect.SemperServiceClient, p, want string) *semperv1.ConnectorSetup {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		st := relaySetup(t, client, p, false)
		if st.Tunnel != nil && st.Tunnel.State == want {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("tunnel %+v, want %s", st.Tunnel, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestTheTunnelIsTheDoorWhileTheRelayIsNotLive: with no relay domain,
// Turn on Claude Duet starts Semper's own tunnel, reads its address,
// checks the door through it by itself, and names only that address. The
// relay never dials. Turn off stops cloudflared and forgets it.
func TestTheTunnelIsTheDoorWhileTheRelayIsNotLive(t *testing.T) {
	if relay.DefaultDomain != "" {
		t.Skip("the hosted relay's domain is set")
	}
	port := freePort(t)
	home := shortDir(t)
	f := newFakeCloudflared(t, "up:"+tunnelHost)
	cstore := NewMemMCPConnectorStore(MCPConnectorSettings{})
	tun := tunnel(t, port)
	r := start(t, shortDir(t), func(o *Options) {
		o.Official = &OfficialOptions{Store: NewMemOfficialStore(OfficialSettings{Port: port}, ""),
			Connector: &MCPConnectorOptions{Store: cstore, DoorClient: toServer(tun), Relay: noDial(t), Tunnel: tunnelOpts(home, f)}}
	})
	client := apiClient(r, signIn(t, r))
	ctx := context.Background()

	stops := func(st *semperv1.ConnectorSetup, at string) {
		t.Helper()
		if st.Stop.GetAt() != at {
			t.Errorf("it stops at %+v, want %q", st.Stop, at)
		}
	}
	// Before anything is on: the tunnel leads, and nothing runs.
	st := relaySetup(t, client, "claude-duet", false)
	stops(st, stopOff)
	if st.PublicDoor != "tunnel" || st.Tunnel == nil || st.Tunnel.State != "off" || !st.Tunnel.Leads || st.ConnectorUrl != "" {
		t.Fatalf("before: door %q, tunnel %+v, url %q", st.PublicDoor, st.Tunnel, st.ConnectorUrl)
	}

	// One click.
	if _, err := client.TurnOnConnector(ctx, connect.NewRequest(&semperv1.TurnOnConnectorRequest{Provider: "claude-duet"})); err != nil {
		t.Fatal(err)
	}
	st = waitTunnel(t, client, "claude-duet", "ready")
	if st.PublicDoor != "tunnel" || st.Tunnel.Host != tunnelHost || st.ConnectorUrl != tunnelBase+"/mcp/duet" ||
		st.Tunnel.Words != "Your address is ready." || st.Tunnel.Binary != "/opt/homebrew/bin/cloudflared" {
		t.Fatalf("ready: door %q url %q tunnel %+v", st.PublicDoor, st.ConnectorUrl, st.Tunnel)
	}
	if st.Door == nil || !st.Door.Ok || !strings.Contains(st.Door.Words, "through its Cloudflare tunnel") {
		t.Errorf("the automatic door check: %+v", st.Door)
	}
	if saved, _ := cstore.Load(); saved.Door != api.DoorTunnel {
		t.Errorf("the door written down: %q", saved.Door)
	}
	stops(st, stopAdd)
	if f.doors[0] != "unix:"+filepath.Join(home, cftunnel.SocketFile) {
		t.Errorf("the tunnel points at %s, not the door", f.doors[0])
	}

	// publicBase follows the tunnel: the metadata names its address, never what a request says.
	d := connDoor{t: t, base: tunnelBase, client: toServer(tun), public: tunnelBase}
	res, body := d.do(http.MethodGet, "/.well-known/oauth-protected-resource/mcp/duet", "", "", map[string]string{"X-Forwarded-Host": "evil.example"})
	if res.StatusCode != http.StatusOK || !strings.Contains(body, tunnelBase+"/mcp/duet") || strings.Contains(body, "evil.example") {
		t.Fatalf("metadata = %d %s", res.StatusCode, body)
	}

	// Connected, then checked in: nothing is in the way any more.
	token := d.connect(mcpconn.Duet, duetBack, client)
	stops(relaySetup(t, client, "claude-duet", false), stopCheckIn)
	callTool(t, mcpAt(t, port, "/mcp/duet", token), "semper_checkin", map[string]any{"agent": "planner"})
	waitStatus(t, "the agent reports", func() bool { return relaySetup(t, client, "claude-duet", false).Stop == nil })

	// The relay is not a door while it is not live: Semper says so and keeps the tunnel.
	if _, err := client.SetConnectorDoor(ctx, connect.NewRequest(&semperv1.SetConnectorDoorRequest{Provider: "claude-duet", Door: "relay"})); err == nil ||
		!strings.Contains(err.Error(), "not live") {
		t.Errorf("relay while not live: %v", err)
	}
	if len(f.stops()) != 0 {
		t.Errorf("a refused door stopped the tunnel: %v", f.stops())
	}

	// Turn off: cloudflared stops and is forgotten.
	if _, err := client.TurnOffConnector(ctx, connect.NewRequest(&semperv1.TurnOffConnectorRequest{Provider: "claude-duet"})); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.stops(), []int{7101}) || f.Alive(7101) {
		t.Fatalf("after Turn off: stops %v", f.stops())
	}
	if _, err := os.Stat(filepath.Join(home, cftunnel.RecordFile)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the tunnel's record stays after Turn off: %v", err)
	}
	if st := relaySetup(t, client, "claude-duet", false); st.Tunnel.State != "off" || st.ConnectorUrl != "" {
		t.Errorf("after Turn off: tunnel %+v url %q", st.Tunnel, st.ConnectorUrl)
	}
}

// When the tunnel dies, Semper starts a new one. The address changed, so a
// platform that was given the old one shows the needs-you state with the
// new URL, until a connection is approved again. One with no connection
// just shows the new address.
func TestANewTunnelAddressNeedsYou(t *testing.T) {
	if relay.DefaultDomain != "" {
		t.Skip("the hosted relay's domain is set")
	}
	port := freePort(t)
	f := newFakeCloudflared(t, "up:"+tunnelHost, "up:"+nextHost)
	cstore := NewMemMCPConnectorStore(MCPConnectorSettings{On: []provider.ID{mcpconn.DuetID, mcpconn.DotsID}})
	tun := tunnel(t, port)
	r := start(t, shortDir(t), func(o *Options) {
		o.Official = &OfficialOptions{Store: NewMemOfficialStore(OfficialSettings{Port: port}, ""),
			Connector: &MCPConnectorOptions{Store: cstore, DoorClient: toServer(tun), Relay: noDial(t), Tunnel: tunnelOpts(shortDir(t), f)}}
	})
	client := apiClient(r, signIn(t, r))
	waitTunnel(t, client, "claude-duet", "ready")

	// Claude connects through the first address.
	connDoor{t: t, base: tunnelBase, client: toServer(tun), public: tunnelBase}.connect(mcpconn.Duet, duetBack, client)

	time.Sleep(5 * time.Millisecond) // the change comes after the connection, on any clock
	f.kill(7101)
	st := waitTunnel(t, client, "claude-duet", "changed")
	if st.Tunnel.Host != nextHost || st.ConnectorUrl != nextBase+"/mcp/duet" ||
		st.Tunnel.Words != "Claude Duet's address changed. Give Claude the new one." {
		t.Fatalf("after the change: url %q tunnel %+v", st.ConnectorUrl, st.Tunnel)
	}
	if dots := relaySetup(t, client, "openai-dots", false); dots.Tunnel.State != "ready" || dots.ConnectorUrl != nextBase+"/mcp/dots" {
		t.Errorf("dots, with no connection: %+v %q", dots.Tunnel, dots.ConnectorUrl)
	}
	// The metadata names only the new address.
	d := connDoor{t: t, base: nextBase, client: toServer(tun), public: nextBase}
	if res, body := d.do(http.MethodGet, "/.well-known/oauth-protected-resource/mcp/duet", "", "", nil); res.StatusCode != http.StatusOK ||
		!strings.Contains(body, nextBase) || strings.Contains(body, tunnelHost) {
		t.Fatalf("metadata after the change = %d %s", res.StatusCode, body)
	}

	// Claude is given the new address and connects again: the light is ready.
	d.connect(mcpconn.Duet, duetBack, client)
	if st := relaySetup(t, client, "claude-duet", false); st.Tunnel.State != "ready" {
		t.Errorf("after a new connection: %+v", st.Tunnel)
	}
}

// A tunnel that loses its connection to Cloudflare (a sleep, a lost
// network) says so with the failed light's state and keeps its address,
// which still names the door; once it is back, it is ready again, with no
// new cloudflared and nothing for the person to do (DECISIONS 285).
func TestALostTunnelConnectionSaysSo(t *testing.T) {
	if relay.DefaultDomain != "" {
		t.Skip("the hosted relay's domain is set")
	}
	port := freePort(t)
	f := newFakeCloudflared(t, "up:"+tunnelHost)
	cstore := NewMemMCPConnectorStore(MCPConnectorSettings{On: []provider.ID{mcpconn.DuetID}})
	tun := tunnel(t, port)
	r := start(t, shortDir(t), func(o *Options) {
		o.Official = &OfficialOptions{Store: NewMemOfficialStore(OfficialSettings{Port: port}, ""),
			Connector: &MCPConnectorOptions{Store: cstore, DoorClient: toServer(tun), Relay: noDial(t), Tunnel: tunnelOpts(shortDir(t), f)}}
	})
	client := apiClient(r, signIn(t, r))
	waitTunnel(t, client, "claude-duet", "ready")

	f.drop(7101)
	st := waitTunnel(t, client, "claude-duet", "reconnecting")
	if st.Tunnel.Host != tunnelHost || st.ConnectorUrl != tunnelBase+"/mcp/duet" ||
		st.Tunnel.Words != "The tunnel lost its connection. Semper waits for it to come back." {
		t.Fatalf("while reconnecting: url %q tunnel %+v", st.ConnectorUrl, st.Tunnel)
	}
	d := connDoor{t: t, base: tunnelBase, client: toServer(tun), public: tunnelBase}
	if res, body := d.do(http.MethodGet, "/.well-known/oauth-protected-resource/mcp/duet", "", "", nil); res.StatusCode != http.StatusOK ||
		!strings.Contains(body, tunnelBase+"/mcp/duet") {
		t.Fatalf("metadata while reconnecting = %d %s", res.StatusCode, body)
	}

	f.back(7101)
	waitTunnel(t, client, "claude-duet", "ready")
	if f.starts() != 1 || len(f.stops()) != 0 {
		t.Errorf("%d cloudflareds started, stops %v: a tunnel that came back was replaced", f.starts(), f.stops())
	}
}

// A restart of Semper keeps the address: the tunnel runs on, and the next
// Semper reuses it without starting another.
func TestARestartKeepsTheTunnelsAddress(t *testing.T) {
	if relay.DefaultDomain != "" {
		t.Skip("the hosted relay's domain is set")
	}
	port := freePort(t)
	home := shortDir(t)
	f := newFakeCloudflared(t, "up:"+tunnelHost)
	cstore := NewMemMCPConnectorStore(MCPConnectorSettings{On: []provider.ID{mcpconn.DuetID}})
	tun := tunnel(t, port)
	opts := func(o *Options) {
		o.Official = &OfficialOptions{Store: NewMemOfficialStore(OfficialSettings{Port: port}, ""),
			Connector: &MCPConnectorOptions{Store: cstore, DoorClient: toServer(tun), Relay: noDial(t), Tunnel: tunnelOpts(home, f)}}
	}
	r := start(t, shortDir(t), opts)
	waitTunnel(t, apiClient(r, signIn(t, r)), "claude-duet", "ready")
	r.cancel()
	err := <-r.errc
	r.errc <- err // for the cleanup, which waits for it too
	if err != nil {
		t.Fatal(err)
	}
	if !f.Alive(7101) || len(f.stops()) != 0 {
		t.Fatalf("quitting Semper stopped the tunnel: stops %v", f.stops())
	}

	r2 := start(t, shortDir(t), opts)
	st := waitTunnel(t, apiClient(r2, signIn(t, r2)), "claude-duet", "ready")
	if st.ConnectorUrl != tunnelBase+"/mcp/duet" || f.starts() != 1 {
		t.Errorf("after a restart: url %q, %d cloudflareds started", st.ConnectorUrl, f.starts())
	}
}

// Once the relay is live it leads again, and the tunnel is a way in the
// person picks. Use the Semper relay instead stops it.
func TestUseTheRelayInsteadStopsTheTunnel(t *testing.T) {
	port := freePort(t)
	f := newFakeCloudflared(t, "up:"+tunnelHost)
	cstore := NewMemMCPConnectorStore(MCPConnectorSettings{On: []provider.ID{mcpconn.DuetID}, RelayDomain: relayDomain})
	tun := tunnel(t, port)
	r := start(t, shortDir(t), func(o *Options) {
		o.Official = &OfficialOptions{Store: NewMemOfficialStore(OfficialSettings{Port: port}, ""),
			Connector: &MCPConnectorOptions{Store: cstore, DoorClient: toServer(tun), Tunnel: tunnelOpts(shortDir(t), f),
				Relay: &RelayOptions{MinBackoff: 20 * time.Millisecond, MaxBackoff: 100 * time.Millisecond,
					Dial: func(context.Context, string, string) (net.Conn, error) {
						return nil, errors.New("the test relay is down")
					}}}}
	})
	client := apiClient(r, signIn(t, r))
	ctx := context.Background()
	st := relaySetup(t, client, "claude-duet", false)
	if st.PublicDoor != "relay" || st.Tunnel == nil || st.Tunnel.Leads || st.Tunnel.State != "off" {
		t.Fatalf("with a live relay: door %q tunnel %+v", st.PublicDoor, st.Tunnel)
	}
	if f.starts() != 0 {
		t.Fatal("the tunnel started while the relay leads")
	}
	if _, err := client.SetConnectorDoor(ctx, connect.NewRequest(&semperv1.SetConnectorDoorRequest{Provider: "claude-duet", Door: "tunnel"})); err != nil {
		t.Fatal(err)
	}
	waitTunnel(t, client, "claude-duet", "ready")
	sw, err := client.SetConnectorDoor(ctx, connect.NewRequest(&semperv1.SetConnectorDoorRequest{Provider: "claude-duet", Door: "relay"}))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.stops(), []int{7101}) || sw.Msg.Setup.PublicDoor != "relay" || sw.Msg.Setup.Tunnel.State != "off" {
		t.Errorf("after Use the Semper relay instead: stops %v, door %q, tunnel %+v", f.stops(), sw.Msg.Setup.PublicDoor, sw.Msg.Setup.Tunnel)
	}
}

// No cloudflared: the sheet says so, Get cloudflared downloads it, and the
// tunnel starts. Cloudflare's 429 shows as busy, with when Semper tries again.
func TestGetCloudflaredThenBusyCloudflare(t *testing.T) {
	if relay.DefaultDomain != "" {
		t.Skip("the hosted relay's domain is set")
	}
	port := freePort(t)
	f := newFakeCloudflared(t, "busy", "up:"+tunnelHost)
	cstore := NewMemMCPConnectorStore(MCPConnectorSettings{})
	tun := tunnel(t, port)
	var mu sync.Mutex
	found := ""
	hold := make(chan struct{})
	to := tunnelOpts(shortDir(t), f)
	to.Find = func() string { mu.Lock(); defer mu.Unlock(); return found }
	to.Download = func(context.Context) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		found = "/semper-home/bin/cloudflared"
		return found, nil
	}
	to.Wait = func(ctx context.Context, d time.Duration) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-hold:
			return nil
		}
	}
	r := start(t, shortDir(t), func(o *Options) {
		o.Official = &OfficialOptions{Store: NewMemOfficialStore(OfficialSettings{Port: port}, ""),
			Connector: &MCPConnectorOptions{Store: cstore, DoorClient: toServer(tun), Relay: noDial(t), Tunnel: to}}
	})
	client := apiClient(r, signIn(t, r))
	ctx := context.Background()
	if _, err := client.TurnOnConnector(ctx, connect.NewRequest(&semperv1.TurnOnConnectorRequest{Provider: "claude-duet"})); err != nil {
		t.Fatal(err)
	}
	st := waitTunnel(t, client, "claude-duet", "missing")
	if !strings.Contains(st.Tunnel.Words, "cloudflared") {
		t.Errorf("missing: %+v", st.Tunnel)
	}
	got, err := client.GetCloudflared(ctx, connect.NewRequest(&semperv1.GetCloudflaredRequest{Provider: "claude-duet"}))
	if err != nil {
		t.Fatal(err)
	}
	if s := got.Msg.Setup.Tunnel.State; s != "downloading" && s != "starting" && s != "busy" {
		t.Errorf("right after Get cloudflared: %q", s)
	}
	st = waitTunnel(t, client, "claude-duet", "busy")
	if st.Tunnel.Words != "Cloudflare is busy. Semper tries again in 1 min." || st.Tunnel.RetryAt == nil || st.Tunnel.Binary != "/semper-home/bin/cloudflared" {
		t.Errorf("busy: %+v", st.Tunnel)
	}
	close(hold)
	waitTunnel(t, client, "claude-duet", "ready")
}

// The door the settings choose with Semper's tunnel offered: the tunnel
// while the relay is not live, even over a relay door written down before;
// the relay once it is live; the person's own pick otherwise.
func TestTheDoorTheSettingsChooseWithTheTunnel(t *testing.T) {
	if relay.DefaultDomain != "" {
		t.Skip("the hosted relay's domain is set")
	}
	live := MCPConnectorSettings{RelayDomain: relayDomain}
	for _, tc := range []struct {
		name   string
		relay  bool
		tunnel bool
		st     MCPConnectorSettings
		want   string
	}{
		{"nothing chosen, the relay not live", true, true, MCPConnectorSettings{}, api.DoorTunnel},
		{"the relay written down, not live", true, true, MCPConnectorSettings{Door: api.DoorRelay}, api.DoorTunnel},
		{"nothing chosen, the relay live", true, true, live, api.DoorRelay},
		{"the tunnel picked, the relay live", true, true, MCPConnectorSettings{Door: api.DoorTunnel, RelayDomain: relayDomain}, api.DoorTunnel},
		{"Funnel picked", true, true, MCPConnectorSettings{Door: api.DoorFunnel}, api.DoorFunnel},
		{"Funnel before", true, true, MCPConnectorSettings{PublicHost: publicHost}, api.DoorFunnel},
		{"your own address", true, true, MCPConnectorSettings{Door: api.DoorAddress, Address: ownAddress}, api.DoorAddress},
		{"the tunnel picked, none offered", true, false, MCPConnectorSettings{Door: api.DoorTunnel}, api.DoorRelay},
		{"nothing chosen, no tunnel offered", true, false, MCPConnectorSettings{}, api.DoorRelay},
		{"no relay offered: the tunnel", false, true, MCPConnectorSettings{}, api.DoorTunnel},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &mcpConnectorCtl{log: slog.New(slog.DiscardHandler)}
			if tc.relay {
				c.relay = &relayCtl{}
			}
			if tc.tunnel {
				c.tunnel = &tunnelCtl{}
			}
			if got := c.wayOf(tc.st); got != tc.want {
				t.Errorf("wayOf(%+v) = %q, want %q", tc.st, got, tc.want)
			}
		})
	}
}
