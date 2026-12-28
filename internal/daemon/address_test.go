package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/api"
	"github.com/dalton-hq/semper/internal/official"
	"github.com/dalton-hq/semper/internal/provider"
	mcpconn "github.com/dalton-hq/semper/internal/provider/connector"
)

const ownAddress = "https://brave-otter.trycloudflare.com"

// The public origin follows the door, and only the door (DECISIONS 281):
// the relay's address, Funnel's name, or the person's own address. Another
// door's name, kept from before, never leaks into it.
func TestPublicBaseFollowsTheDoor(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		demo                 bool
		way, public, address string
		want                 string
	}{
		{"the demo's relay", true, api.DoorRelay, publicHost, ownAddress, "https://" + DemoRelayHost},
		{"the relay with no address yet", false, api.DoorRelay, publicHost, ownAddress, ""},
		{"Funnel", false, api.DoorFunnel, publicHost, ownAddress, "https://" + publicHost},
		{"Funnel before Semper read its name", false, api.DoorFunnel, "", ownAddress, ""},
		{"your own address", false, api.DoorAddress, publicHost, ownAddress, ownAddress},
		{"your own address in the demo", true, api.DoorAddress, publicHost, ownAddress, ownAddress},
		{"your own address with a port", false, api.DoorAddress, "", "https://tunnel.example.org:8443", "https://tunnel.example.org:8443"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &mcpConnectorCtl{door: &officialCtl{opt: OfficialOptions{Demo: tc.demo}}, way: tc.way, public: tc.public, address: tc.address}
			if got := c.publicBase(); got != tc.want {
				t.Errorf("publicBase = %q, want %q", got, tc.want)
			}
		})
	}
}

// The door the settings choose: the person's own address only when one is
// kept that Semper can use; else as before (DECISIONS 228).
func TestTheDoorTheSettingsChoose(t *testing.T) {
	for _, tc := range []struct {
		name  string
		relay bool
		st    MCPConnectorSettings
		want  string
	}{
		{"nothing chosen: the relay", true, MCPConnectorSettings{}, api.DoorRelay},
		{"your own address", true, MCPConnectorSettings{Door: api.DoorAddress, Address: ownAddress}, api.DoorAddress},
		{"your own address with no relay offered", false, MCPConnectorSettings{Door: api.DoorAddress, Address: ownAddress}, api.DoorAddress},
		{"the address door with no address", true, MCPConnectorSettings{Door: api.DoorAddress}, api.DoorRelay},
		{"the address door with an address Semper cannot use", true, MCPConnectorSettings{Door: api.DoorAddress, Address: "http://x.example.org/path"}, api.DoorRelay},
		{"the address door with no address, Funnel before", true, MCPConnectorSettings{Door: api.DoorAddress, PublicHost: publicHost}, api.DoorFunnel},
		{"Funnel, an address kept", true, MCPConnectorSettings{Door: api.DoorFunnel, Address: ownAddress}, api.DoorFunnel},
		{"the relay, an address kept", true, MCPConnectorSettings{Door: api.DoorRelay, Address: ownAddress}, api.DoorRelay},
		{"no relay offered: Funnel", false, MCPConnectorSettings{Door: api.DoorRelay}, api.DoorFunnel},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &mcpConnectorCtl{log: slog.New(slog.DiscardHandler)}
			if tc.relay {
				c.relay = &relayCtl{}
			}
			if got := c.wayOf(tc.st); got != tc.want {
				t.Errorf("wayOf(%+v) = %q, want %q", tc.st, got, tc.want)
			}
		})
	}
}

// tunnel stands in for a Cloudflare quick tunnel: TLS ends there, and it
// hands each request to Semper's door on 127.0.0.1 over plain HTTP, the way
// `cloudflared tunnel --url http://127.0.0.1:<port>` does.
func tunnel(t *testing.T, port int) *httptest.Server {
	t.Helper()
	door, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", port))
	srv := httptest.NewTLSServer(httputil.NewSingleHostReverseProxy(door))
	t.Cleanup(srv.Close)
	return srv
}

// TestTheConnectorThroughYourOwnAddress: with the door on the person's own
// address, Claude Duet reaches Semper through a tunnel the person runs.
// Semper names only that address, checks the door through it, and never
// dials the relay. The address is kept across restarts and can change.
func TestTheConnectorThroughYourOwnAddress(t *testing.T) {
	port := freePort(t)
	cstore := NewMemMCPConnectorStore(MCPConnectorSettings{On: []provider.ID{mcpconn.DuetID}, RelayDomain: relayDomain,
		Door: api.DoorAddress, Address: ownAddress})
	tun := tunnel(t, port)
	var dials sync.Mutex
	dialed := 0
	relayOpt := func() *RelayOptions {
		return &RelayOptions{MinBackoff: 20 * time.Millisecond, MaxBackoff: 100 * time.Millisecond,
			Dial: func(context.Context, string, string) (net.Conn, error) {
				dials.Lock()
				dialed++
				dials.Unlock()
				return nil, errors.New("the test relay is down")
			}}
	}
	dlog := &syncLog{}
	r := start(t, shortDir(t), func(o *Options) {
		o.Logger = slog.New(slog.NewTextHandler(dlog, &slog.HandlerOptions{Level: slog.LevelDebug}))
		o.Official = &OfficialOptions{Store: NewMemOfficialStore(OfficialSettings{Port: port}, ""),
			Connector: &MCPConnectorOptions{Store: cstore, DoorClient: toServer(tun), Relay: relayOpt(),
				// A Funnel left on must not change the address platforms use.
				Funnel: func(context.Context, int) official.Funnel {
					return official.Funnel{Tailscale: official.Tailscale{Installed: true, LoggedIn: true, DNSName: publicHost}, Public: true}
				}}}
	})
	client := apiClient(r, signIn(t, r))
	ctx := context.Background()

	// The door is the person's address, kept from before: the relay stays off.
	st := relaySetup(t, client, "claude-duet", false)
	if st.PublicDoor != "address" || st.Address != ownAddress || st.ConnectorUrl != ownAddress+"/mcp/duet" || st.Relay == nil || st.Relay.State != "off" {
		t.Fatalf("setup = door %q address %q url %q relay %+v", st.PublicDoor, st.Address, st.ConnectorUrl, st.Relay)
	}

	// Check the door: out through the tunnel and back.
	if st := relaySetup(t, client, "claude-duet", true); st.Door == nil || !st.Door.Ok || !strings.Contains(st.Door.Words, "through your own address") ||
		!strings.Contains(st.Door.Words, ownAddress+"/mcp/duet") {
		t.Fatalf("door check = %+v", st.Door)
	}

	// The metadata names the address, never what a request says.
	d := connDoor{t: t, base: ownAddress, client: toServer(tun), public: ownAddress}
	for _, path := range []string{"/.well-known/oauth-protected-resource/mcp/duet", "/.well-known/oauth-authorization-server/oauth/duet"} {
		res, body := d.do(http.MethodGet, path, "", "", map[string]string{"X-Forwarded-Host": "evil.example"})
		if res.StatusCode != http.StatusOK || !strings.Contains(body, ownAddress) || strings.Contains(body, "evil.example") ||
			strings.Contains(body, "127.0.0.1") || strings.Contains(body, publicHost) {
			t.Fatalf("%s = %d %s", path, res.StatusCode, body)
		}
	}
	req, _ := http.NewRequest(http.MethodGet, ownAddress+"/.well-known/oauth-protected-resource/mcp/duet", nil)
	req.Host = "evil.example"
	if res, err := toServer(tun).Do(req); err != nil {
		t.Fatal(err)
	} else {
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		var doc struct {
			Resource string `json:"resource"`
		}
		if json.Unmarshal(b, &doc) != nil || doc.Resource != ownAddress+"/mcp/duet" {
			t.Errorf("with another Host, the metadata says %s", b)
		}
	}

	// Claude connects through the tunnel once the person allows it, and calls a tool.
	token := d.connect(mcpconn.Duet, duetBack, client)
	c := mcp.NewClient(&mcp.Implementation{Name: "claude", Version: "1"}, nil)
	s, err := c.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: ownAddress + "/mcp/duet",
		HTTPClient: &http.Client{Transport: bearerVia{next: toServer(tun).Transport, token: token}}, MaxRetries: -1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	callTool(t, s, "semper_checkin", map[string]any{"agent": "planner", "run_title": "Weekly plan"})
	waitFor(t, client, "Duet's check-in through the tunnel", func(s *semperv1.GetSnapshotResponse) bool {
		for _, b := range s.Bots {
			if b.BotKey == "claude-duet:planner" {
				return true
			}
		}
		return false
	})

	// Look at Funnel: a Funnel left on changes nothing here.
	if st := relaySetup(t, client, "claude-duet", false); st.ConnectorUrl != ownAddress+"/mcp/duet" {
		t.Fatalf("url = %q", st.ConnectorUrl)
	}
	if _, err := client.GetConnectorSetup(ctx, connect.NewRequest(&semperv1.GetConnectorSetupRequest{Provider: "claude-duet", CheckFunnel: true})); err != nil {
		t.Fatal(err)
	}
	if saved, _ := cstore.Load(); saved.PublicHost != "" || saved.Door != api.DoorAddress || saved.Address != ownAddress {
		t.Errorf("after a look at Funnel: %+v", saved)
	}
	if st := relaySetup(t, client, "claude-duet", false); st.ConnectorUrl != ownAddress+"/mcp/duet" {
		t.Errorf("a Funnel left on changed the address: %q", st.ConnectorUrl)
	}

	// The relay never dialed while the door was the person's address.
	dials.Lock()
	n := dialed
	dials.Unlock()
	if n != 0 {
		t.Fatalf("the relay dialed %d times with the door on your own address", n)
	}

	// A new address: written down, named, and the last check forgotten.
	const next = "https://calm-heron.trycloudflare.com"
	sw, err := client.SetConnectorDoor(ctx, connect.NewRequest(&semperv1.SetConnectorDoorRequest{Provider: "claude-duet", Door: "address", Address: next + "/"}))
	if err != nil {
		t.Fatal(err)
	}
	if st := sw.Msg.Setup; st.PublicDoor != "address" || st.Address != next || st.ConnectorUrl != next+"/mcp/duet" || st.Door != nil {
		t.Fatalf("after a new address: door %q address %q url %q check %+v", st.PublicDoor, st.Address, st.ConnectorUrl, st.Door)
	}
	if saved, _ := cstore.Load(); saved.Door != api.DoorAddress || saved.Address != next {
		t.Errorf("the new address was not kept: %+v", saved)
	}
	if res, body := d.do(http.MethodGet, "/.well-known/oauth-protected-resource/mcp/duet", "", "", nil); res.StatusCode != http.StatusOK ||
		!strings.Contains(body, next+"/mcp/duet") || strings.Contains(body, ownAddress) {
		t.Errorf("metadata after a new address = %d %s", res.StatusCode, body)
	}
	if !strings.Contains(dlog.String(), next) {
		t.Error("Semper's log does not name the new address")
	}

	// The Semper relay instead: the relay dials, and the address is kept for later.
	sw, err = client.SetConnectorDoor(ctx, connect.NewRequest(&semperv1.SetConnectorDoorRequest{Provider: "claude-duet", Door: "relay"}))
	if err != nil {
		t.Fatal(err)
	}
	if st := sw.Msg.Setup; st.PublicDoor != "relay" || st.Address != next || strings.Contains(st.ConnectorUrl, "trycloudflare") {
		t.Fatalf("after relay: door %q address %q url %q", st.PublicDoor, st.Address, st.ConnectorUrl)
	}
	waitStatus(t, "the relay dials once it is the door", func() bool {
		dials.Lock()
		defer dials.Unlock()
		return dialed > 0
	})
	if _, err := client.SetConnectorDoor(ctx, connect.NewRequest(&semperv1.SetConnectorDoorRequest{Provider: "claude-duet", Door: "address", Address: next})); err != nil {
		t.Fatal(err)
	}

	// After a restart, the same door and address.
	r2 := start(t, shortDir(t), func(o *Options) {
		o.Official = &OfficialOptions{Store: NewMemOfficialStore(OfficialSettings{Port: freePort(t)}, ""),
			Connector: &MCPConnectorOptions{Store: cstore, Relay: relayOpt()}}
	})
	if st := relaySetup(t, apiClient(r2, signIn(t, r2)), "claude-duet", false); st.PublicDoor != "address" || st.Address != next || st.ConnectorUrl != next+"/mcp/duet" {
		t.Errorf("after a restart: door %q address %q url %q", st.PublicDoor, st.Address, st.ConnectorUrl)
	}
}

// The daemon refuses an address it cannot use, whoever asks, before it
// reads or writes anything: the door and what Semper keeps stay as they were.
func TestTheDaemonRefusesAnAddressItCannotUse(t *testing.T) {
	cstore := NewMemMCPConnectorStore(MCPConnectorSettings{})
	c := &mcpConnectorCtl{opt: MCPConnectorOptions{Store: cstore}, relay: &relayCtl{}, way: api.DoorRelay, log: slog.New(slog.DiscardHandler)}
	for _, a := range []string{"", "http://brave-otter.trycloudflare.com", ownAddress + "/mcp/duet", "https://127.0.0.1:7725"} {
		if _, err := c.SetDoor(context.Background(), mcpconn.DuetID, api.DoorAddress, a); err == nil || err.Error() != official.AddressWords {
			t.Errorf("SetDoor(address, %q) = %v", a, err)
		}
	}
	if saved, _ := cstore.Load(); saved.Door != "" || saved.Address != "" {
		t.Errorf("a refused address was kept: %+v", saved)
	}
	if c.doorMode() != api.DoorRelay {
		t.Errorf("the door moved: %q", c.doorMode())
	}
}
