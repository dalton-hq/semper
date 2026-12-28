package api

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/official"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/connector"
)

// fakeMCPConnector is the daemon's connector, as the API sees it.
type fakeMCPConnector struct {
	on      map[provider.ID]bool
	revoked []string
	checks  []bool
	door    string
	address string               // the address SetDoor was given, as the daemon gets it
	waiting map[provider.ID]bool // on, with no connection approved yet
	relay   *ConnectorRelay      // the relay's state; nil is ready
	// Requests to connect (DECISIONS 283) and what the person clicked.
	requests []ConnectorRequest
	ranOut   []ConnectorRanOut
	changes  chan struct{}
	clicks   []string
	tunnel   *ConnectorTunnel // Semper's tunnel; nil: not offered
	gets     int              // GetCloudflared calls
	// Cards that say a platform's address changed (DECISIONS 287), and the
	// ones the person dismissed.
	cards     []ConnectorAddressChange
	dismissed []string
	// Whether each platform can reach Semper (DECISIONS 301), and the
	// sheet's connection log (299).
	reach []ConnectorReach
	log   []ConnectorLogEntry
}

func (f *fakeMCPConnector) setup(p provider.ID) ConnectorSetup {
	at := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
	st := ConnectorSetup{Provider: p, Available: true, On: f.on[p], Port: 7725, FunnelCommand: "tailscale funnel --bg 7725",
		ConnectorURL: "https://mac.tail1.ts.net/mcp/x", Instructions: "Report to Semper.",
		Connections: []ConnectorConnection{{ID: "g1", ClientName: "Claude", RedirectHost: "claude.ai", CreatedAt: at}},
		Agents:      []ConnectorAgent{{Key: "planner", Subscribed: true}}, PublicDoor: f.door, Address: f.address,
		Relay: &ConnectorRelay{State: RelayReady, Host: "abcdefghijklmnopqrst.relay.example", Domain: "relay.example"}}
	if f.waiting[p] {
		st.Connections = nil
	}
	if f.relay != nil {
		r := *f.relay
		st.Relay = &r
	}
	if f.tunnel != nil {
		tu := *f.tunnel
		st.Tunnel = &tu
	}
	st.Log = f.log
	return st
}

func (f *fakeMCPConnector) GetCloudflared(_ context.Context, p provider.ID) (ConnectorSetup, error) {
	f.gets++
	return f.setup(p), nil
}

func (f *fakeMCPConnector) Setup(_ context.Context, p provider.ID, funnel, door bool) (ConnectorSetup, error) {
	f.checks = append(f.checks, funnel, door)
	st := f.setup(p)
	if funnel {
		st.Funnel = &ConnectorFunnel{Installed: true, LoggedIn: true, Public: true, DNSName: "mac.tail1.ts.net"}
	}
	if door {
		st.Door = &ConnectorDoorCheck{OK: true, Words: "The door answers.", At: time.Date(2026, 12, 13, 9, 1, 0, 0, time.UTC)}
	}
	return st, nil
}

func (f *fakeMCPConnector) TurnOn(_ context.Context, p provider.ID) (ConnectorSetup, error) {
	f.on[p] = true
	return f.setup(p), nil
}

func (f *fakeMCPConnector) TurnOff(_ context.Context, p provider.ID) (ConnectorSetup, error) {
	f.on[p] = false
	return f.setup(p), nil
}

func (f *fakeMCPConnector) Requests(context.Context) []ConnectorRequest { return f.requests }

func (f *fakeMCPConnector) RanOut(context.Context) []ConnectorRanOut { return f.ranOut }

func (f *fakeMCPConnector) WatchRequests(context.Context) <-chan struct{} { return f.changes }

func (f *fakeMCPConnector) AddressChanges(context.Context) []ConnectorAddressChange { return f.cards }

func (f *fakeMCPConnector) Reach(context.Context) []ConnectorReach { return f.reach }

func (f *fakeMCPConnector) DismissAddressChange(_ context.Context, p provider.ID, id string) error {
	f.dismissed = append(f.dismissed, string(p)+"/"+id)
	f.cards = nil
	return nil
}

func (f *fakeMCPConnector) Allow(_ context.Context, p provider.ID, word string) (ConnectorSetup, error) {
	if len(f.requests) == 0 || word != "otter" || p != f.requests[0].Provider {
		return ConnectorSetup{}, provider.Words("That request is gone. Add the connector again, then allow the new request here.")
	}
	f.clicks = append(f.clicks, "allow "+string(p)+"/"+word)
	f.requests = nil
	return f.setup(p), nil
}

func (f *fakeMCPConnector) Deny(_ context.Context, p provider.ID) (ConnectorSetup, error) {
	f.clicks = append(f.clicks, "deny "+string(p))
	return f.setup(p), nil
}

func (f *fakeMCPConnector) Revoke(_ context.Context, p provider.ID, id string) (ConnectorSetup, error) {
	f.revoked = append(f.revoked, string(p)+"/"+id)
	return f.setup(p), nil
}

func (f *fakeMCPConnector) SetDoor(_ context.Context, p provider.ID, door, address string) (ConnectorSetup, error) {
	f.door = door
	if door == DoorAddress {
		f.address = address
	}
	return f.setup(p), nil
}

func TestConnectorSetupCalls(t *testing.T) {
	f := &fakeMCPConnector{on: map[provider.ID]bool{}, door: DoorRelay}
	e := newEnv(t, time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC), func(o *ServiceOptions) { o.MCPConnector = f })
	ctx := context.Background()

	got, err := e.client.GetConnectorSetup(ctx, connect.NewRequest(&semperv1.GetConnectorSetupRequest{Provider: "openai-dots"}))
	if err != nil {
		t.Fatal(err)
	}
	st := got.Msg.Setup
	if st.Name != "OpenAI dots" || st.WayBack != "events" || st.OpenLabel != "Open in ChatGPT" || st.OpenUrl != "https://chatgpt.com/" ||
		st.Funnel != nil || st.Door != nil || len(st.Connections) != 1 || st.Agents[0].BotKey != "openai-dots:planner" || !st.Agents[0].Subscribed {
		t.Errorf("dots setup = %+v", st)
	}
	got, _ = e.client.GetConnectorSetup(ctx, connect.NewRequest(&semperv1.GetConnectorSetupRequest{Provider: "claude-duet", CheckFunnel: true, CheckDoor: true}))
	st = got.Msg.Setup
	if st.WayBack != "pickup" || st.OpenUrl != "https://claude.ai/duet" || st.OpenLabel != "Open in Duet" || st.Funnel == nil || !st.Funnel.Public || st.Door == nil || !st.Door.Ok {
		t.Errorf("duet setup = %+v", st)
	}
	got, _ = e.client.GetConnectorSetup(ctx, connect.NewRequest(&semperv1.GetConnectorSetupRequest{Provider: "mcp-agent"}))
	if st = got.Msg.Setup; st.OpenUrl != "" || st.WayBack != "pickup" {
		t.Errorf("other setup = %+v", st)
	}

	on, err := e.client.TurnOnConnector(ctx, connect.NewRequest(&semperv1.TurnOnConnectorRequest{Provider: "claude-duet"}))
	if err != nil || !on.Msg.Setup.On {
		t.Fatalf("turn on = %+v, %v", on, err)
	}
	if _, err := e.client.RevokeConnectorConnection(ctx, connect.NewRequest(&semperv1.RevokeConnectorConnectionRequest{Provider: "claude-duet", ConnectionId: "g1"})); err != nil {
		t.Fatal(err)
	}
	if _, err := e.client.RevokeConnectorConnection(ctx, connect.NewRequest(&semperv1.RevokeConnectorConnectionRequest{Provider: "claude-duet"})); err != nil {
		t.Fatal(err)
	}
	if len(f.revoked) != 2 || f.revoked[0] != "claude-duet/g1" || f.revoked[1] != "claude-duet/" {
		t.Errorf("revoked = %v", f.revoked)
	}
	off, err := e.client.TurnOffConnector(ctx, connect.NewRequest(&semperv1.TurnOffConnectorRequest{Provider: "claude-duet"}))
	if err != nil || off.Msg.Setup.On {
		t.Fatalf("turn off = %+v, %v", off, err)
	}

	// The door: the relay by default, the person's Funnel on request, and
	// nothing else.
	if st.PublicDoor != "relay" || st.Relay == nil || st.Relay.State != "ready" || st.Relay.Host != "abcdefghijklmnopqrst.relay.example" || st.Relay.Domain != "relay.example" {
		t.Errorf("relay = %q %+v", st.PublicDoor, st.Relay)
	}
	door, err := e.client.SetConnectorDoor(ctx, connect.NewRequest(&semperv1.SetConnectorDoorRequest{Provider: "claude-duet", Door: "funnel"}))
	if err != nil || door.Msg.Setup.PublicDoor != "funnel" || f.door != DoorFunnel {
		t.Fatalf("set door = %+v, %v", door, err)
	}
	for _, d := range []string{"", "tailscale", "RELAY", "ADDRESS"} {
		if _, err := e.client.SetConnectorDoor(ctx, connect.NewRequest(&semperv1.SetConnectorDoorRequest{Provider: "claude-duet", Door: d})); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("door %q: %v", d, err)
		}
	}

	// The person's own address (DECISIONS 281): written one way before the
	// daemon sees it, and refused with one sentence that says what to paste.
	door, err = e.client.SetConnectorDoor(ctx, connect.NewRequest(&semperv1.SetConnectorDoorRequest{Provider: "claude-duet", Door: "address",
		Address: " https://Brave-Otter.trycloudflare.com/ "}))
	if err != nil || door.Msg.Setup.PublicDoor != "address" || f.door != DoorAddress || f.address != "https://brave-otter.trycloudflare.com" ||
		door.Msg.Setup.Address != "https://brave-otter.trycloudflare.com" {
		t.Fatalf("set the address = %+v, %v; the daemon got %q", door, err, f.address)
	}
	for _, a := range []string{"", "http://brave-otter.trycloudflare.com", "https://brave-otter.trycloudflare.com/mcp/duet", "https://127.0.0.1:7725"} {
		_, err := e.client.SetConnectorDoor(ctx, connect.NewRequest(&semperv1.SetConnectorDoorRequest{Provider: "claude-duet", Door: "address", Address: a}))
		var ce *connect.Error
		if !errors.As(err, &ce) || ce.Code() != connect.CodeInvalidArgument || ce.Message() != official.AddressWords {
			t.Errorf("address %q: %v", a, err)
		}
	}
	if f.address != "https://brave-otter.trycloudflare.com" {
		t.Errorf("a refused address reached the daemon: %q", f.address)
	}
	// The other doors ignore an address.
	if _, err := e.client.SetConnectorDoor(ctx, connect.NewRequest(&semperv1.SetConnectorDoorRequest{Provider: "claude-duet", Door: "relay", Address: "nonsense"})); err != nil || f.door != DoorRelay {
		t.Errorf("relay with an address: %v", err)
	}

	// Grok Bot is official mode's, and an unknown name is refused.
	for _, p := range []string{"grokbot-official", "grokbot", "", "nope"} {
		if _, err := e.client.TurnOnConnector(ctx, connect.NewRequest(&semperv1.TurnOnConnectorRequest{Provider: p})); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("turn on %q: %v", p, err)
		}
	}
}

func TestConnectorCallsAreUnavailableWithoutIt(t *testing.T) {
	e := newEnv(t, time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC), nil)
	_, err := e.client.GetConnectorSetup(context.Background(), connect.NewRequest(&semperv1.GetConnectorSetupRequest{Provider: "claude-duet"}))
	if connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("err = %v", err)
	}
}

func TestConnectionRequestCalls(t *testing.T) {
	at := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
	req := ConnectorRequest{ID: "creq_1", Provider: "claude-duet", RedirectHosts: []string{"claude.ai"}, Words: []string{"badger", "otter"},
		CreatedAt: at, ExpiresAt: at.Add(10 * time.Minute)}
	f := &fakeMCPConnector{on: map[provider.ID]bool{"claude-duet": true}, door: DoorRelay, requests: []ConnectorRequest{req}, changes: make(chan struct{}, 1),
		ranOut: []ConnectorRanOut{{ID: "creq_0", Provider: "openai-dots", At: at.Add(-time.Minute)}}}
	e := newEnv(t, at, func(o *ServiceOptions) { o.MCPConnector = f })
	ctx := context.Background()

	list, err := e.client.ListConnectionRequests(ctx, connect.NewRequest(&semperv1.ListConnectionRequestsRequest{}))
	if err != nil || len(list.Msg.Requests) != 1 {
		t.Fatalf("list = %+v, %v", list, err)
	}
	if q := list.Msg.Requests[0]; q.Id != "creq_1" || q.Provider != "claude-duet" || q.Name != "Claude Duet" ||
		!slices.Equal(q.RedirectHosts, []string{"claude.ai"}) || !slices.Equal(q.Words, []string{"badger", "otter"}) || q.Local || !q.ExpiresAt.AsTime().Equal(at.Add(10*time.Minute)) {
		t.Errorf("request = %+v", q)
	}

	if q := list.Msg.Expired; len(q) != 1 || q[0].Id != "creq_0" || q[0].Provider != "openai-dots" || q[0].Name != "OpenAI dots" || !q[0].ExpiredAt.AsTime().Equal(at.Add(-time.Minute)) {
		t.Errorf("ran out = %+v", q)
	}

	// The watch sends the list at once, then again after each change.
	wctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := e.client.WatchConnectionRequests(wctx, connect.NewRequest(&semperv1.WatchConnectionRequestsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if !stream.Receive() || len(stream.Msg().Requests) != 1 || len(stream.Msg().Expired) != 1 || stream.Msg().Heartbeat {
		t.Fatalf("first = %+v, %v", stream.Msg(), stream.Err())
	}

	// Allow carries the word the person picked; a refusal says why in words.
	_, err = e.client.AllowConnection(ctx, connect.NewRequest(&semperv1.AllowConnectionRequest{Provider: "claude-duet", Match: "badger"}))
	var ce *connect.Error
	if !errors.As(err, &ce) || ce.Code() != connect.CodeFailedPrecondition || ce.Message() != "That request is gone. Add the connector again, then allow the new request here." {
		t.Fatalf("a wrong match word: %v", err)
	}
	ok, err := e.client.AllowConnection(ctx, connect.NewRequest(&semperv1.AllowConnectionRequest{Provider: "claude-duet", Match: "otter"}))
	if err != nil || ok.Msg.Setup == nil || ok.Msg.Setup.Provider != "claude-duet" {
		t.Fatalf("allow = %+v, %v", ok, err)
	}
	f.changes <- struct{}{}
	if !stream.Receive() || len(stream.Msg().Requests) != 0 || stream.Msg().Heartbeat {
		t.Fatalf("after Allow = %+v, %v", stream.Msg(), stream.Err())
	}
	if _, err := e.client.DenyConnection(ctx, connect.NewRequest(&semperv1.DenyConnectionRequest{Provider: "openai-dots"})); err != nil {
		t.Fatal(err)
	}
	if len(f.clicks) != 2 || f.clicks[0] != "allow claude-duet/otter" || f.clicks[1] != "deny openai-dots" {
		t.Errorf("clicks = %v", f.clicks)
	}
	for _, p := range []string{"grokbot-official", ""} {
		if _, err := e.client.AllowConnection(ctx, connect.NewRequest(&semperv1.AllowConnectionRequest{Provider: p, Match: "otter"})); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("allow on %q: %v", p, err)
		}
	}
}

// Semper's own tunnel through the API (DECISIONS 282): the door "tunnel",
// its state with when Semper tries again, and Get cloudflared.
func TestTheTunnelThroughTheAPI(t *testing.T) {
	retry := time.Date(2026, 12, 14, 9, 1, 0, 0, time.UTC)
	f := &fakeMCPConnector{on: map[provider.ID]bool{"claude-duet": true}, door: DoorTunnel,
		tunnel: &ConnectorTunnel{State: TunnelBusy, Words: "Cloudflare is busy. Semper tries again in 1 min.", RetryAt: retry,
			Binary: "/opt/homebrew/bin/cloudflared", Leads: true}}
	e := newEnv(t, time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC), func(o *ServiceOptions) { o.MCPConnector = f })
	ctx := context.Background()
	got, err := e.client.GetConnectorSetup(ctx, connect.NewRequest(&semperv1.GetConnectorSetupRequest{Provider: "claude-duet"}))
	if err != nil {
		t.Fatal(err)
	}
	tu := got.Msg.Setup.Tunnel
	if got.Msg.Setup.PublicDoor != "tunnel" || tu == nil || tu.State != "busy" || tu.Words != f.tunnel.Words || !tu.RetryAt.AsTime().Equal(retry) ||
		tu.Binary != "/opt/homebrew/bin/cloudflared" || !tu.Leads {
		t.Fatalf("tunnel = %q %+v", got.Msg.Setup.PublicDoor, tu)
	}
	f.tunnel = &ConnectorTunnel{State: TunnelReady, Host: "brave-otter.trycloudflare.com"}
	got, _ = e.client.GetConnectorSetup(ctx, connect.NewRequest(&semperv1.GetConnectorSetupRequest{Provider: "claude-duet"}))
	if tu := got.Msg.Setup.Tunnel; tu.RetryAt != nil || tu.Host != "brave-otter.trycloudflare.com" {
		t.Errorf("ready tunnel = %+v", tu)
	}
	if _, err := e.client.GetCloudflared(ctx, connect.NewRequest(&semperv1.GetCloudflaredRequest{Provider: "claude-duet"})); err != nil || f.gets != 1 {
		t.Fatalf("GetCloudflared: %v, %d calls", err, f.gets)
	}
	if _, err := e.client.GetCloudflared(ctx, connect.NewRequest(&semperv1.GetCloudflaredRequest{Provider: "grokbot"})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("GetCloudflared for Grok Bot: %v", err)
	}
	f.door = DoorRelay
	if _, err := e.client.SetConnectorDoor(ctx, connect.NewRequest(&semperv1.SetConnectorDoorRequest{Provider: "claude-duet", Door: "tunnel"})); err != nil || f.door != DoorTunnel {
		t.Fatalf("set the tunnel: %v, door %q", err, f.door)
	}
	if _, err := e.client.SetConnectorDoor(ctx, connect.NewRequest(&semperv1.SetConnectorDoorRequest{Provider: "claude-duet", Door: "TUNNEL"})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("TUNNEL: %v", err)
	}
}

// The cards that say a platform's address changed (DECISIONS 287) travel
// with the requests to connect, in the list and on the feed, and Dismiss is
// local only.
func TestAddressChangeCalls(t *testing.T) {
	at := time.Date(2026, 12, 14, 21, 20, 0, 0, time.UTC)
	card := ConnectorAddressChange{ID: "addr_duet_1", Provider: "claude-duet", URL: "https://calm-heron.trycloudflare.com/mcp/duet",
		Previous: "brave-otter.trycloudflare.com", ChangedAt: at}
	f := &fakeMCPConnector{on: map[provider.ID]bool{"claude-duet": true}, door: DoorTunnel, cards: []ConnectorAddressChange{card},
		changes: make(chan struct{}, 1), tunnel: &ConnectorTunnel{State: TunnelChanged, Host: "calm-heron.trycloudflare.com", ChangedAt: at}}
	e := newEnv(t, at, func(o *ServiceOptions) { o.MCPConnector = f })
	ctx := context.Background()

	list, err := e.client.ListConnectionRequests(ctx, connect.NewRequest(&semperv1.ListConnectionRequestsRequest{}))
	if err != nil || len(list.Msg.AddressChanges) != 1 || len(list.Msg.Requests) != 0 {
		t.Fatalf("list = %+v, %v", list, err)
	}
	if a := list.Msg.AddressChanges[0]; a.Id != "addr_duet_1" || a.Provider != "claude-duet" || a.Name != "Claude Duet" ||
		a.Url != card.URL || a.Previous != card.Previous || !a.ChangedAt.AsTime().Equal(at) {
		t.Errorf("card = %+v", a)
	}
	got, _ := e.client.GetConnectorSetup(ctx, connect.NewRequest(&semperv1.GetConnectorSetupRequest{Provider: "claude-duet"}))
	if tu := got.Msg.Setup.Tunnel; tu.State != "changed" || !tu.ChangedAt.AsTime().Equal(at) {
		t.Errorf("the sheet's tunnel = %+v", tu)
	}

	wctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := e.client.WatchConnectionRequests(wctx, connect.NewRequest(&semperv1.WatchConnectionRequestsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if !stream.Receive() || len(stream.Msg().AddressChanges) != 1 {
		t.Fatalf("first = %+v, %v", stream.Msg(), stream.Err())
	}
	if _, err := e.client.DismissAddressChange(ctx, connect.NewRequest(&semperv1.DismissAddressChangeRequest{Provider: "claude-duet", Id: "addr_duet_1"})); err != nil {
		t.Fatal(err)
	}
	f.changes <- struct{}{}
	if !stream.Receive() || len(stream.Msg().AddressChanges) != 0 || stream.Msg().Heartbeat {
		t.Fatalf("after Dismiss = %+v, %v", stream.Msg(), stream.Err())
	}
	if len(f.dismissed) != 1 || f.dismissed[0] != "claude-duet/addr_duet_1" {
		t.Errorf("dismissed = %v", f.dismissed)
	}
	if _, err := e.client.DismissAddressChange(ctx, connect.NewRequest(&semperv1.DismissAddressChangeRequest{Provider: "grokbot", Id: "x"})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("Dismiss for Grok Bot: %v", err)
	}

	// No connector: an empty list, never an error.
	none := newEnv(t, at, nil)
	list, err = none.client.ListConnectionRequests(ctx, connect.NewRequest(&semperv1.ListConnectionRequestsRequest{}))
	if err != nil || len(list.Msg.AddressChanges) != 0 {
		t.Fatalf("without a connector: %+v, %v", list, err)
	}
}

// The sheet carries the connection log, when the platform last reached
// Semper, and which connection was left on an old address (DECISIONS 299);
// the Inbox's feed carries whether each platform can reach Semper now (301).
// A past call is never sent as more than its time.
func TestConnectionLogAndReachCalls(t *testing.T) {
	changed := time.Date(2026, 12, 15, 9, 31, 0, 0, time.UTC)
	last := time.Date(2026, 12, 14, 19, 45, 0, 0, time.UTC)
	f := &fakeMCPConnector{on: map[provider.ID]bool{"claude-duet": true}, door: DoorTunnel, changes: make(chan struct{}, 1),
		reach: []ConnectorReach{{Provider: "claude-duet", Blocked: ReachAddressChanged, LastReachedAt: last, AddressChangedAt: changed}},
		log: []ConnectorLogEntry{
			{ID: 2, Kind: "address", Words: "Semper's address changed.", Host: "calm-heron.trycloudflare.com", From: "brave-otter.trycloudflare.com", At: changed, LastAt: changed, Count: 1},
			{ID: 1, Kind: "refused", Outcome: "unknown_path", Words: "Refused a call to a path Semper does not serve.", At: last, LastAt: changed, Count: 3, Door: true},
		}}
	e := newEnv(t, changed, func(o *ServiceOptions) { o.MCPConnector = f })
	ctx := context.Background()

	got, err := e.client.GetConnectorSetup(ctx, connect.NewRequest(&semperv1.GetConnectorSetupRequest{Provider: "claude-duet"}))
	if err != nil {
		t.Fatal(err)
	}
	lg := got.Msg.Setup.Log
	if len(lg) != 2 || lg[0].Id != 2 || lg[0].Kind != "address" || lg[0].FromHost != "brave-otter.trycloudflare.com" ||
		lg[0].Host != "calm-heron.trycloudflare.com" || !lg[0].At.AsTime().Equal(changed) || lg[0].Count != 1 || lg[0].Door {
		t.Errorf("log[0] = %+v", lg[0])
	}
	if lg[1].Outcome != "unknown_path" || !lg[1].Door || lg[1].Count != 3 || !lg[1].LastAt.AsTime().Equal(changed) {
		t.Errorf("log[1] = %+v", lg[1])
	}

	list, err := e.client.ListConnectionRequests(ctx, connect.NewRequest(&semperv1.ListConnectionRequestsRequest{}))
	if err != nil || len(list.Msg.Reach) != 1 {
		t.Fatalf("list = %+v, %v", list, err)
	}
	r := list.Msg.Reach[0]
	if r.Provider != "claude-duet" || r.Name != "Claude Duet" || r.Blocked != "address_changed" || !r.LastReachedAt.AsTime().Equal(last) ||
		!r.AddressChangedAt.AsTime().Equal(changed) || r.AsksToConnect {
		t.Errorf("reach = %+v", r)
	}

	wctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := e.client.WatchConnectionRequests(wctx, connect.NewRequest(&semperv1.WatchConnectionRequestsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if !stream.Receive() || len(stream.Msg().Reach) != 1 || stream.Msg().Reach[0].Blocked != "address_changed" {
		t.Fatalf("first = %+v, %v", stream.Msg(), stream.Err())
	}
	// Claude uses the new address: nothing blocks it, and its last call is
	// after the change. The feed says only that, never "connected".
	now := changed.Add(6 * time.Hour)
	f.reach = []ConnectorReach{{Provider: "claude-duet", LastReachedAt: now, AddressChangedAt: changed}}
	f.changes <- struct{}{}
	if !stream.Receive() || stream.Msg().Reach[0].Blocked != "" || !stream.Msg().Reach[0].LastReachedAt.AsTime().Equal(now) {
		t.Fatalf("after a call = %+v, %v", stream.Msg(), stream.Err())
	}

	// No connector: an empty list, never an error.
	none := newEnv(t, changed, nil)
	list, err = none.client.ListConnectionRequests(ctx, connect.NewRequest(&semperv1.ListConnectionRequestsRequest{}))
	if err != nil || len(list.Msg.Reach) != 0 {
		t.Fatalf("without a connector: %+v, %v", list, err)
	}
}

func TestConnectionsSayWhichWasLeftOnAnOldAddress(t *testing.T) {
	at := time.Date(2026, 12, 15, 15, 20, 0, 0, time.UTC)
	st := toConnectorSetup(connector.Duet, ConnectorSetup{Connections: []ConnectorConnection{
		{ID: "g1", ClientName: "Claude", RedirectHost: "claude.ai", CreatedAt: at.Add(-30 * time.Hour), LastUsedAt: at.Add(-20 * time.Hour), UnusedSinceChange: true},
		{ID: "g2", ClientName: "Claude", RedirectHost: "claude.ai", CreatedAt: at, LastUsedAt: at.Add(time.Minute)},
	}, LastReachedAt: at.Add(time.Minute)})
	if c := st.Connections; len(c) != 2 || !c[0].UnusedSinceChange || c[1].UnusedSinceChange || !c[1].CreatedAt.AsTime().Equal(at) {
		t.Errorf("connections = %+v", c)
	}
	if !st.LastReachedAt.AsTime().Equal(at.Add(time.Minute)) || len(st.Log) != 0 || st.Log == nil {
		t.Errorf("setup = %+v", st)
	}
}
