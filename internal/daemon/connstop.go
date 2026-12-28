package daemon

import (
	"strings"

	"github.com/dalton-hq/semper/internal/api"
	"github.com/dalton-hq/semper/internal/official/connlog"
	"github.com/dalton-hq/semper/internal/provider"
	mcpconn "github.com/dalton-hq/semper/internal/provider/connector"
)

// Where the way from a platform to Semper stops now (DECISIONS 388): the
// setup sheet opens the step it names, and semper doctor prints its words. It
// is the first thing not done, from this computer outwards: on, the door, the
// address, the connection, the first check-in. Semper cannot see the platform,
// so it says what it knows and where to look, never what the platform did.

const (
	stopOff         = "off"
	stopCalled      = "called"
	stopSwitchedOff = "switched_off"
	stopDoor        = "door"
	stopAddress     = "address"
	stopAdd         = "add"
	stopAllow       = "allow"
	stopCheckIn     = "checkin"
	stopRefused     = "refused"
)

// stopInput is everything the stop is made from.
type stopInput struct {
	P     mcpconn.Platform
	Setup api.ConnectorSetup
	// SwitchedOff is why the Semper team switched the platform off, or "".
	SwitchedOff string
	// Asks: a request to connect waits. RanOut: the last one waited too
	// long. Knocked: an app called the platform while it is off.
	Asks, RanOut, Knocked bool
}

// stopOf is where the way stops, or nil when an agent of the platform reports
// and nothing Semper knows of is in the way. Pure.
func stopOf(in stopInput) *api.ConnectorStop {
	s, who := in.Setup, in.P.Who()
	Who := strings.ToUpper(who[:1]) + who[1:]
	at := func(at, words string) *api.ConnectorStop { return &api.ConnectorStop{At: at, Words: words} }
	switch {
	case !s.On && in.Knocked:
		return at(stopCalled, in.P.Name+" is off, and an app called it. Turn it on, then connect again there.")
	case !s.On:
		return at(stopOff, in.P.Name+" is off. Turn it on to get its address.")
	case in.SwitchedOff != "":
		return at(stopSwitchedOff, in.SwitchedOff)
	case s.ListenError != "":
		return at(stopDoor, s.ListenError)
	}
	if words := addressMissing(s); words != "" {
		return at(stopAddress, words)
	}
	if s.Door != nil && !s.Door.OK && !s.LastReachedAt.After(s.Door.At) {
		return at(stopDoor, s.Door.Words)
	}
	// The log's newest line says what came of the last try.
	var last api.ConnectorLogEntry
	if len(s.Log) > 0 {
		last = s.Log[0]
	}
	switch {
	case s.Tunnel != nil && s.Tunnel.State == api.TunnelChanged:
		return at(stopAdd, s.Tunnel.Words)
	case in.Asks:
		return at(stopAllow, Who+" asks to connect. Pick the word its page shows, then click Allow.")
	case len(s.Connections) > 0:
		if len(s.Agents) > 0 {
			return nil
		}
		if last.Kind == connlog.KindRefused && last.Tool != "" {
			return at(stopRefused, "Connected, but an agent's last call did not go through. "+last.Words)
		}
		return at(stopCheckIn, "Connected, and no agent has checked in yet. Ask one to. If it says it did, it may be waiting for you to allow Semper's tools: look in your conversation with it.")
	case in.RanOut:
		return at(stopAdd, Who+" asked to connect, and the request waited too long. Click Connect there again, then Allow it here.")
	case last.Kind == connlog.KindRequest && last.Outcome == connlog.OutcomeDenied:
		return at(stopAdd, "You clicked Deny on the last request. To connect after all, click Connect there again.")
	case last.Kind == connlog.KindRefused && last.Outcome == connlog.WhyNoToken:
		return at(stopAdd, Who+" found your address and has not asked to connect yet. Click Connect there.")
	case last.Kind == connlog.KindRefused && (last.Outcome == connlog.WhyUnknownToken || last.Outcome == connlog.WhyRevoked):
		return at(stopAdd, Who+" still calls with a connection that ended here. Click Connect there again, then Allow it here.")
	case last.Kind == connlog.KindRefused && last.Outcome == connlog.WhyUnknownPath:
		return at(stopAdd, last.Words+" Copy the address again, all of it.")
	case len(s.Agents) > 0:
		return at(stopAdd, in.P.Name+" has no connection now, so its agents cannot reach Semper. Click Connect there again, then Allow it here.")
	}
	return at(stopAdd, Who+" has not asked to connect yet. Add Semper there, then click Connect.")
}

// addressMissing says why there is no address to give the platform yet, or "".
func addressMissing(s api.ConnectorSetup) string {
	switch {
	case s.PublicDoor == api.DoorTunnel && s.Tunnel != nil && s.Tunnel.State != api.TunnelReady && s.Tunnel.State != api.TunnelChanged:
		return orWords(s.Tunnel.Words, "Your address is not ready yet. Wait a minute, then look again.")
	case s.PublicDoor == api.DoorRelay && s.Relay != nil && s.Relay.State != api.RelayReady:
		return orWords(s.Relay.Words, "Your address is not ready yet. Wait a minute, then look again.")
	case s.ConnectorURL == "" && s.PublicDoor == api.DoorFunnel:
		return "Semper does not know this computer's public name yet. Open the platform's setup in Settings, Connections, then click Look at Funnel."
	case s.ConnectorURL == "":
		return "There is no address to give yet. Open the platform's setup in Settings, Connections."
	}
	return ""
}

func orWords(words, or string) string {
	if words != "" {
		return words
	}
	return or
}

// stop is where one platform's way stops, from its setup as it was just read.
func (c *mcpConnectorCtl) stop(p mcpconn.Platform, setup api.ConnectorSetup) *api.ConnectorStop {
	in := stopInput{P: p, Setup: setup}
	c.mu.Lock()
	a := c.adapters[p.ID]
	k, knocked := c.knocks[p.ID]
	in.Knocked = knocked && c.opt.Now().Sub(k.last) < knockFor
	c.mu.Unlock()
	if a != nil {
		in.SwitchedOff = a.StoppedWhy()
	}
	in.Asks = asks(c, p.ID)
	for _, r := range c.oauth.Lapsed() {
		in.RanOut = in.RanOut || r.Provider == p.ID
	}
	return stopOf(in)
}

func asks(c *mcpConnectorCtl, id provider.ID) bool {
	for _, r := range c.oauth.Requests() {
		if r.Provider == id {
			return true
		}
	}
	return false
}
