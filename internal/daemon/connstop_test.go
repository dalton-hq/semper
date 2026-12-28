package daemon

import (
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/api"
	"github.com/dalton-hq/semper/internal/official/connlog"
	mcpconn "github.com/dalton-hq/semper/internal/provider/connector"
)

// Where the way from a platform to Semper stops (DECISIONS 388): one place, the
// first that is not done, from the computer outwards. Only what Semper knows.
func TestConnectorStops(t *testing.T) {
	now := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)
	const url = "https://" + tunnelHost + "/mcp/duet"
	ready := &api.ConnectorTunnel{State: api.TunnelReady, Words: "Your address is ready.", Host: tunnelHost}
	on := func(f func(*stopInput)) stopInput {
		in := stopInput{P: mcpconn.Duet, Setup: api.ConnectorSetup{Available: true, On: true, PublicDoor: api.DoorTunnel, Tunnel: ready, ConnectorURL: url}}
		if f != nil {
			f(&in)
		}
		return in
	}
	conn := []api.ConnectorConnection{{ID: "g1", ClientName: "Claude", CreatedAt: now}}
	entry := func(kind, outcome, words string, door bool) []api.ConnectorLogEntry {
		return []api.ConnectorLogEntry{{Kind: kind, Outcome: outcome, Words: words, Door: door, At: now.Add(time.Minute), LastAt: now.Add(time.Minute)},
			{Kind: connlog.KindRequest, Outcome: connlog.OutcomeDenied, At: now.Add(-time.Hour), LastAt: now.Add(-time.Hour)}}
	}

	cases := []struct {
		name, at string
		in       stopInput
		says     []string
	}{
		{"off", stopOff, stopInput{P: mcpconn.Duet, Setup: api.ConnectorSetup{Available: true}}, []string{"Claude Duet is off", "Turn it on"}},
		{"off, and called", stopCalled, stopInput{P: mcpconn.Rakazo, Setup: api.ConnectorSetup{Available: true}, Knocked: true},
			[]string{"Rakazo is off", "called it", "Turn it on"}},
		{"switched off from afar", stopSwitchedOff, on(func(in *stopInput) { in.SwitchedOff = "Semper switched this off for now." }), []string{"Semper switched this off for now."}},
		{"the port is taken", stopDoor, on(func(in *stopInput) { in.Setup.ListenError = "Port 7725 on this computer is taken." }), []string{"Port 7725"}},
		{"the tunnel starts", stopAddress, on(func(in *stopInput) {
			in.Setup.ConnectorURL = ""
			in.Setup.Tunnel = &api.ConnectorTunnel{State: api.TunnelStarting, Words: "Cloudflare is making your address."}
		}), []string{"Cloudflare is making your address."}},
		{"the relay has no words yet", stopAddress, on(func(in *stopInput) {
			in.Setup.PublicDoor, in.Setup.Tunnel, in.Setup.Relay = api.DoorRelay, nil, &api.ConnectorRelay{State: api.RelayConnecting}
		}), []string{"address is not ready yet"}},
		{"Funnel is not looked at", stopAddress, on(func(in *stopInput) {
			in.Setup.PublicDoor, in.Setup.Tunnel, in.Setup.ConnectorURL = api.DoorFunnel, nil, ""
		}),
			[]string{"does not know this computer's public name"}},
		{"the address does not answer", stopDoor, on(func(in *stopInput) {
			in.Setup.PublicDoor, in.Setup.Tunnel, in.Setup.Door = api.DoorAddress, nil, &api.ConnectorDoorCheck{Words: "Nothing answers at that address.", At: now}
		}), []string{"Nothing answers at that address."}},
		{"the platform has the old address", stopAdd, on(func(in *stopInput) {
			in.Setup.Tunnel = &api.ConnectorTunnel{State: api.TunnelChanged, Words: "Claude Duet's address changed. Give Claude the new one."}
			in.Setup.Connections = conn
		}), []string{"Give Claude the new one."}},
		{"it asks", stopAllow, on(func(in *stopInput) { in.Asks = true }), []string{"Claude asks to connect", "Allow"}},
		{"nothing asked", stopAdd, on(nil), []string{"Claude has not asked to connect yet"}},
		{"it asked too long ago", stopAdd, on(func(in *stopInput) { in.RanOut = true }), []string{"waited too long", "Connect"}},
		{"the person said no", stopAdd, on(func(in *stopInput) { in.Setup.Log = entry(connlog.KindRequest, connlog.OutcomeDenied, "", false) }), []string{"Deny", "Connect"}},
		{"it looked and did not ask", stopAdd, on(func(in *stopInput) {
			in.Setup.Log = entry(connlog.KindRefused, connlog.WhyNoToken, "Refused a call with no connection.", false)
		}), []string{"Claude found your address", "Connect"}},
		{"it still has a connection the person revoked", stopAdd, on(func(in *stopInput) {
			in.Setup.Log = entry(connlog.KindRefused, connlog.WhyUnknownToken, "Refused a call with a token Semper does not know.", false)
		}), []string{"a connection that ended here", "Connect"}},
		{"a wrong path", stopAdd, on(func(in *stopInput) {
			in.Setup.Log = entry(connlog.KindRefused, connlog.WhyUnknownPath, "Refused a call to /mpc.", true)
		}), []string{"Refused a call to /mpc.", "Copy the address again"}},
		{"connected, nobody checked in", stopCheckIn, on(func(in *stopInput) { in.Setup.Connections = conn }),
			[]string{"no agent has checked in", "allow Semper's tools"}},
		{"connected, and its first call failed", stopRefused, on(func(in *stopInput) {
			in.Setup.Connections = conn
			in.Setup.Log = entry(connlog.KindRefused, connlog.WhyArguments, "Refused semper_check_in: it needs a name.", false)
			in.Setup.Log[0].Tool = "semper_check_in"
		}), []string{"did not go through", "it needs a name"}},
		{"an agent reports", "", on(func(in *stopInput) {
			in.Setup.Connections, in.Setup.Agents = conn, []api.ConnectorAgent{{Key: "Notes"}}
		}), nil},
		{"it reached Semper after a check that failed", "", on(func(in *stopInput) {
			in.Setup.PublicDoor, in.Setup.Tunnel, in.Setup.Door = api.DoorAddress, nil, &api.ConnectorDoorCheck{Words: "Nothing answers.", At: now}
			in.Setup.Connections, in.Setup.Agents, in.Setup.LastReachedAt = conn, []api.ConnectorAgent{{Key: "Notes"}}, now.Add(time.Minute)
		}), nil},
		{"an agent from before, and no connection", stopAdd, on(func(in *stopInput) { in.Setup.Agents = []api.ConnectorAgent{{Key: "Notes"}} }),
			[]string{"has no connection"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := stopOf(c.in)
			if c.at == "" {
				if got != nil {
					t.Fatalf("stops at %+v", got)
				}
				return
			}
			if got == nil || got.At != c.at {
				t.Fatalf("stops at %+v, want %q", got, c.at)
			}
			for _, w := range c.says {
				if !strings.Contains(got.Words, w) {
					t.Errorf("does not say %q: %q", w, got.Words)
				}
			}
			if len(got.Words) > 330 || strings.Contains(got.Words, "\u2014") {
				t.Errorf("too long or badly written: %q", got.Words)
			}
		})
	}

	// Another MCP agent has no app of a known name.
	other := stopOf(stopInput{P: mcpconn.Other, Setup: api.ConnectorSetup{Available: true, On: true, PublicDoor: api.DoorTunnel, Tunnel: ready, ConnectorURL: url}})
	if other == nil || !strings.HasPrefix(other.Words, "Your agent's platform has not asked") {
		t.Errorf("another MCP agent: %+v", other)
	}
}
