package daemon

import (
	"context"
	"net/http"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/api"
	"github.com/dalton-hq/semper/internal/official/oauth"
	"github.com/dalton-hq/semper/internal/provider"
	mcpconn "github.com/dalton-hq/semper/internal/provider/connector"
	"github.com/dalton-hq/semper/internal/relay"
	cftunnel "github.com/dalton-hq/semper/internal/tunnel"
)

// The rules of the card that says a platform's address changed (DECISIONS
// 287): one per platform that is on and has a connection made and last used
// before the change, until one is made or used after it, the person
// dismisses it, or the platform is turned off.
func TestAddressChangeCards(t *testing.T) {
	changed := time.Date(2026, 12, 14, 21, 20, 0, 0, time.UTC)
	before, after := changed.Add(-time.Hour), changed.Add(time.Minute)
	up := cftunnel.State{Phase: cftunnel.Up, Host: nextHost, Previous: tunnelHost, ChangedAt: changed}
	grant := func(id string, created, used, revoked time.Time) oauth.Grant {
		return oauth.Grant{ID: id, CreatedAt: created, LastUsedAt: used, RevokedAt: revoked}
	}
	old := grant("g1", before, before.Add(time.Minute), time.Time{})
	duet := func(on bool, gs ...oauth.Grant) addressPlatform {
		return addressPlatform{P: mcpconn.Duet, On: on, Grants: gs}
	}
	dots := func(on bool, gs ...oauth.Grant) addressPlatform {
		return addressPlatform{P: mcpconn.Dots, On: on, Grants: gs}
	}
	duetID, dotsID := addressChangeID(mcpconn.Duet, changed), addressChangeID(mcpconn.Dots, changed)

	cases := []struct {
		name      string
		tunnel    cftunnel.State
		ready     bool
		platforms []addressPlatform
		dismissed []string
		want      []string // card ids, in platform order
	}{
		{"a change with a connection from before", up, true, []addressPlatform{duet(true, old)}, nil, []string{duetID}},
		{"a connection never used, made before", up, true, []addressPlatform{duet(true, grant("g1", before, time.Time{}, time.Time{}))}, nil, []string{duetID}},
		{"no change", cftunnel.State{Phase: cftunnel.Up, Host: tunnelHost}, true, []addressPlatform{duet(true, old)}, nil, nil},
		{"a change with no connection", up, true, []addressPlatform{duet(true)}, nil, nil},
		{"used after the change", up, true, []addressPlatform{duet(true, grant("g1", before, after, time.Time{}))}, nil, nil},
		{"used at the change", up, true, []addressPlatform{duet(true, grant("g1", before, changed, time.Time{}))}, nil, nil},
		{"made after the change", up, true, []addressPlatform{duet(true, old, grant("g2", after, time.Time{}, time.Time{}))}, nil, nil},
		{"one of two used after the change", up, true, []addressPlatform{duet(true, old, grant("g2", before, after, time.Time{}))}, nil, nil},
		{"dismissed", up, true, []addressPlatform{duet(true, old)}, []string{duetID}, nil},
		{"dismissed for an older change", up, true, []addressPlatform{duet(true, old)}, []string{addressChangeID(mcpconn.Duet, before)}, []string{duetID}},
		{"the platform is off", up, true, []addressPlatform{duet(false, old)}, nil, nil},
		{"only a revoked connection", up, true, []addressPlatform{duet(true, grant("g1", before, before, after))}, nil, nil},
		{"a revoked connection used after does not count", up, true,
			[]addressPlatform{duet(true, old, grant("g2", before, after, after))}, nil, []string{duetID}},
		{"the door has not answered through the new address yet", up, false, []addressPlatform{duet(true, old)}, nil, nil},
		{"the tunnel is not up", cftunnel.State{Phase: cftunnel.Starting, Previous: tunnelHost, ChangedAt: changed}, true,
			[]addressPlatform{duet(true, old)}, nil, nil},
		{"not a quick tunnel's address", cftunnel.State{Phase: cftunnel.Up, Host: "evil.example", Previous: tunnelHost, ChangedAt: changed}, true,
			[]addressPlatform{duet(true, old)}, nil, nil},
		{"one card per platform, however many connections", up, true,
			[]addressPlatform{duet(true, old, grant("g2", before, time.Time{}, time.Time{}), grant("g3", before, before, time.Time{})), dots(true, old)},
			nil, []string{duetID, dotsID}},
		{"one platform used it, the other did not", up, true,
			[]addressPlatform{duet(true, grant("g1", before, after, time.Time{})), dots(true, old)}, nil, []string{dotsID}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dismissed := map[string]bool{}
			for _, id := range c.dismissed {
				dismissed[id] = true
			}
			got := addressChanges(addressInput{Tunnel: c.tunnel, Ready: c.ready, Platforms: c.platforms, Dismissed: dismissed})
			var ids []string
			for _, a := range got {
				ids = append(ids, a.ID)
			}
			if len(ids) != len(c.want) {
				t.Fatalf("cards %v, want %v", ids, c.want)
			}
			for i := range ids {
				if ids[i] != c.want[i] {
					t.Fatalf("cards %v, want %v", ids, c.want)
				}
			}
		})
	}

	// What one card says: the platform, its full new address, the old host and when.
	got := addressChanges(addressInput{Tunnel: up, Ready: true, Platforms: []addressPlatform{duet(true, old)}})
	want := api.ConnectorAddressChange{ID: duetID, Provider: mcpconn.DuetID, URL: nextBase + "/mcp/duet", Previous: tunnelHost, ChangedAt: changed}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("the card = %+v, want %+v", got, want)
	}
	if addressChangeID(mcpconn.Duet, changed) == addressChangeID(mcpconn.Duet, after) || duetID == dotsID {
		t.Fatal("each change of each platform is its own card")
	}
}

// When Semper's tunnel is replaced, a platform with a connection gets a card
// in the Inbox's feed, once the door answers through the new address. The
// sheet says when it changed. Dismiss takes the card away for that change
// only: the next change brings a new card. Using a connection through the new
// address takes it away by itself, and the sheet's light is ready again.
func TestAnAddressChangeIsACardUntilUsedOrDismissed(t *testing.T) {
	if relay.DefaultDomain != "" {
		t.Skip("the hosted relay's domain is set")
	}
	const thirdHost = "quiet-lynx.trycloudflare.com"
	port := freePort(t)
	f := newFakeCloudflared(t, "up:"+tunnelHost, "up:"+nextHost, "up:"+thirdHost)
	cstore := NewMemMCPConnectorStore(MCPConnectorSettings{On: []provider.ID{mcpconn.DuetID, mcpconn.DotsID}})
	tun := tunnel(t, port)
	r := start(t, shortDir(t), func(o *Options) {
		o.Official = &OfficialOptions{Store: NewMemOfficialStore(OfficialSettings{Port: port}, ""),
			Connector: &MCPConnectorOptions{Store: cstore, DoorClient: toServer(tun), Relay: noDial(t), Tunnel: tunnelOpts(shortDir(t), f)}}
	})
	client := apiClient(r, signIn(t, r))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	waitTunnel(t, client, "claude-duet", "ready")
	token := connDoor{t: t, base: tunnelBase, client: toServer(tun), public: tunnelBase}.connect(mcpconn.Duet, duetBack, client)
	if got := changesNow(t, client); len(got) != 0 {
		t.Fatalf("cards before any change: %+v", got)
	}

	// The feed: every list, as the app follows it.
	stream, err := client.WatchConnectionRequests(ctx, connect.NewRequest(&semperv1.WatchConnectionRequestsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	feed := make(chan []*semperv1.ConnectorAddressChange, 64)
	go func() {
		for stream.Receive() {
			if m := stream.Msg(); !m.Heartbeat {
				feed <- m.AddressChanges
			}
		}
	}()

	time.Sleep(5 * time.Millisecond) // the change comes after the connection, on any clock
	f.kill(7101)
	st := waitTunnel(t, client, "claude-duet", "changed")
	if st.Tunnel.ChangedAt == nil || st.Tunnel.ChangedAt.AsTime().IsZero() {
		t.Fatalf("the sheet does not say when it changed: %+v", st.Tunnel)
	}
	first := waitFeed(t, feed, 1)[0]
	if first.Provider != "claude-duet" || first.Name != "Claude Duet" || first.Url != nextBase+"/mcp/duet" || first.Previous != tunnelHost ||
		!first.ChangedAt.AsTime().Equal(st.Tunnel.ChangedAt.AsTime()) || first.Id == "" {
		t.Fatalf("the card = %+v", first)
	}
	if got := changesNow(t, client); len(got) != 1 || got[0].Id != first.Id {
		t.Fatalf("the list: %+v (dots has no connection, so no card)", got)
	}

	// Dismiss: the card goes, the sheet still says the address changed.
	if _, err := client.DismissAddressChange(ctx, connect.NewRequest(&semperv1.DismissAddressChangeRequest{Provider: "claude-duet", Id: first.Id})); err != nil {
		t.Fatal(err)
	}
	waitFeed(t, feed, 0)
	if st := relaySetup(t, client, "claude-duet", false); st.Tunnel.State != api.TunnelChanged {
		t.Errorf("Dismiss changed the sheet: %+v", st.Tunnel)
	}

	// Another change is another card.
	time.Sleep(5 * time.Millisecond)
	f.kill(7102)
	second := waitFeed(t, feed, 1)[0]
	if second.Id == first.Id || second.Url != "https://"+thirdHost+"/mcp/duet" || second.Previous != nextHost {
		t.Fatalf("the next change's card = %+v", second)
	}

	// Claude was given the new address and uses its connection: the card goes by itself.
	time.Sleep(5 * time.Millisecond)
	d := connDoor{t: t, base: "https://" + thirdHost, client: toServer(tun), public: "https://" + thirdHost}
	if res, body := d.rpc("/mcp/duet", token, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); res.StatusCode != http.StatusOK {
		t.Fatalf("a call with the old connection = %d %s", res.StatusCode, body)
	}
	waitFeed(t, feed, 0)
	if st := relaySetup(t, client, "claude-duet", false); st.Tunnel.State != api.TunnelReady || st.Tunnel.ChangedAt != nil {
		t.Errorf("after a use through the new address: %+v", st.Tunnel)
	}
}

// Turning a platform off takes its card away.
func TestTurnOffEndsTheAddressChangeCard(t *testing.T) {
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
	connDoor{t: t, base: tunnelBase, client: toServer(tun), public: tunnelBase}.connect(mcpconn.Duet, duetBack, client)
	time.Sleep(5 * time.Millisecond)
	f.kill(7101)
	waitTunnel(t, client, "claude-duet", "changed")
	if got := changesNow(t, client); len(got) != 1 {
		t.Fatalf("cards after the change: %+v", got)
	}
	if _, err := client.TurnOffConnector(context.Background(), connect.NewRequest(&semperv1.TurnOffConnectorRequest{Provider: "claude-duet"})); err != nil {
		t.Fatal(err)
	}
	if got := changesNow(t, client); len(got) != 0 {
		t.Fatalf("cards after Turn off: %+v", got)
	}
}

// The demo shows one made-up card for another MCP agent, with the demo's own
// address, until it is dismissed. Nothing leaves the computer.
func TestTheDemoShowsAnAddressChange(t *testing.T) {
	r := start(t, shortDir(t), func(o *Options) {
		o.Demo = true
		o.Official = &OfficialOptions{Store: NewMemOfficialStore(OfficialSettings{Port: freePort(t)}, ""), Demo: true,
			Connector: &MCPConnectorOptions{Store: NewMemMCPConnectorStore(MCPConnectorSettings{}), DemoAddressChange: true}}
	})
	client := apiClient(r, signIn(t, r))
	got := changesNow(t, client)
	if len(got) != 1 || got[0].Provider != "mcp-agent" || got[0].Url != "https://"+DemoRelayHost+"/mcp/other" || got[0].ChangedAt == nil {
		t.Fatalf("the demo's cards: %+v", got)
	}
	if _, err := client.DismissAddressChange(context.Background(), connect.NewRequest(&semperv1.DismissAddressChangeRequest{Provider: "mcp-agent", Id: got[0].Id})); err != nil {
		t.Fatal(err)
	}
	if got := changesNow(t, client); len(got) != 0 {
		t.Fatalf("after Dismiss: %+v", got)
	}
}

func changesNow(t *testing.T, client interface {
	ListConnectionRequests(context.Context, *connect.Request[semperv1.ListConnectionRequestsRequest]) (*connect.Response[semperv1.ListConnectionRequestsResponse], error)
}) []*semperv1.ConnectorAddressChange {
	t.Helper()
	list, err := client.ListConnectionRequests(context.Background(), connect.NewRequest(&semperv1.ListConnectionRequestsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	return list.Msg.AddressChanges
}

// waitFeed waits for a list with n cards on the feed.
func waitFeed(t *testing.T, feed <-chan []*semperv1.ConnectorAddressChange, n int) []*semperv1.ConnectorAddressChange {
	t.Helper()
	deadline := time.After(15 * time.Second)
	for {
		select {
		case got := <-feed:
			if len(got) == n {
				return got
			}
		case <-deadline:
			t.Fatalf("no list with %d cards on the feed", n)
		}
	}
}
