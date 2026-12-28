package daemon

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"time"

	"github.com/dalton-hq/semper/internal/api"
	"github.com/dalton-hq/semper/internal/official/connlog"
	"github.com/dalton-hq/semper/internal/official/oauth"
	"github.com/dalton-hq/semper/internal/provider"
	mcpconn "github.com/dalton-hq/semper/internal/provider/connector"
	cftunnel "github.com/dalton-hq/semper/internal/tunnel"
)

// The connection log (DECISIONS 299) beside the OAuth server's own lines:
// each change of Semper's tunnel address, from and to, and each connection
// left on the old address while a newer one is in use. And whether each
// platform's agents can reach Semper now (301), from what Semper knows: a
// past call is evidence of the past only, never of now.

// logLines is how many lines of the log a setup sheet shows.
const logLines = 100

// unusedSince are a platform's live connections that were made before the
// address changed and not used since, while another live one was made or
// used at or after the change: the platform's old connector, still on the
// old address. Pure. Semper never revokes them: the person does.
func unusedSince(grants []oauth.Grant, changed time.Time) []oauth.Grant {
	if changed.IsZero() {
		return nil
	}
	changed = changed.Truncate(time.Millisecond) // grants are kept to the millisecond
	var old []oauth.Grant
	newer := false
	for _, g := range grants {
		if !g.Live() {
			continue
		}
		if g.CreatedAt.Before(changed) && g.LastUsedAt.Before(changed) {
			old = append(old, g)
		} else {
			newer = true
		}
	}
	if !newer {
		return nil
	}
	return old
}

// unusedWords say what to do about a connection left on the old address:
// the person removes it in the platform, then revokes it in Semper.
func unusedWords(p mcpconn.Platform) string {
	if p.ID != mcpconn.OtherID {
		who := p.Who()
		return "Not used since the address changed. " + who + "'s old connector still points at the old address: remove it in " + who + ", then Revoke it here."
	}
	return "Not used since the address changed. Your agent's platform may still have its old connector, on the old address: remove it there, then Revoke it here."
}

// unusedLogWords are the log's line for one such connection.
func unusedLogWords(p mcpconn.Platform, g oauth.Grant) string {
	conn := "A connection of " + p.Who() + "'s"
	if g.RedirectHost != "" {
		conn += " (back to " + g.RedirectHost + ")"
	}
	return conn + " was not used since the address changed, while a newer one is. " + unusedWords(p)[len("Not used since the address changed. "):]
}

// addressWords are the log's line for an address change.
func addressWords(p mcpconn.Platform, from, to string) string {
	w := "Semper's address changed"
	if from != "" && to != "" {
		w += " from " + from + " to " + to
	}
	return w + ". " + p.Who() + " keeps calling the old one until you give it the new one."
}

// reachInput is what one platform's reach is made from.
type reachInput struct {
	P mcpconn.Platform
	// Grants are its live connections.
	Grants []oauth.Grant
	// LastUsed is when any of its connections, revoked ones too, last
	// made a call Semper took.
	LastUsed time.Time
	// ChangedAt is when Semper's address last changed, as far as Semper
	// knows: zero when it knows of none.
	ChangedAt time.Time
	// DoorKnownClosed: Semper knows its public address does not answer now.
	// Unknown is not closed: Semper says only what it knows.
	DoorKnownClosed bool
	Asks            bool
}

// reachOf is whether one platform's agents can reach Semper now. Pure. A
// live connection is not evidence: one made or used before the address
// changed, with none since, still has the old address.
func reachOf(in reachInput) api.ConnectorReach {
	out := api.ConnectorReach{Provider: in.P.ID, LastReachedAt: in.LastUsed, AddressChangedAt: in.ChangedAt, AsksToConnect: in.Asks}
	switch {
	case !slices.ContainsFunc(in.Grants, oauth.Grant.Live):
		out.Blocked = api.ReachNoConnection
	case stale(in.Grants, in.ChangedAt):
		out.Blocked = api.ReachAddressChanged
	case in.DoorKnownClosed:
		out.Blocked = api.ReachDoorClosed
	}
	return out
}

// tunnelChange is the tunnel's address change while it is the door and up:
// zero when there is none.
func (c *mcpConnectorCtl) tunnelChange() cftunnel.State {
	if c.tunnel == nil || c.doorMode() != api.DoorTunnel {
		return cftunnel.State{}
	}
	st, _ := c.tunnel.now()
	if st.Phase != cftunnel.Up || st.ChangedAt.IsZero() {
		return cftunnel.State{}
	}
	return st
}

// doorKnownClosed reports whether Semper knows its public door does not
// answer now. The person's own Funnel or address are not watched: unknown.
func (c *mcpConnectorCtl) doorKnownClosed(srv bool) bool {
	if !srv {
		return true
	}
	switch c.doorMode() {
	case api.DoorTunnel:
		if c.tunnel == nil {
			return true
		}
		st, ready := c.tunnel.now()
		return st.Phase != cftunnel.Up || !ready
	case api.DoorRelay:
		return c.relay != nil && c.relay.state(true).State != api.RelayReady
	}
	_, taken, _ := c.door.doorState()
	return taken.err != nil // the port is somebody else's
}

// Reach says, for each platform that is on, whether its agents can reach
// Semper now (DECISIONS 301).
func (c *mcpConnectorCtl) Reach(ctx context.Context) []api.ConnectorReach {
	_, _, srv := c.door.doorState()
	asks := map[provider.ID]bool{}
	for _, r := range c.oauth.Requests() {
		asks[r.Provider] = true
	}
	changed := c.tunnelChange().ChangedAt
	if c.door.opt.Demo && c.opt.DemoAddressChange {
		changed = c.demoAt
	}
	closed := c.doorKnownClosed(srv != nil)
	var out []api.ConnectorReach
	for _, p := range mcpconn.OAuthPlatforms() {
		if c.roster(p.ID) == nil {
			continue
		}
		grants, err := c.oauth.Grants(ctx, p.ID)
		if err != nil {
			c.log.Warn("could not read a platform's connections for its reach", "provider", p.ID, "err", err)
			continue
		}
		last, err := c.oauth.LastUsed(ctx, p.ID)
		if err != nil {
			c.log.Warn("could not read when a platform last reached Semper", "provider", p.ID, "err", err)
		}
		out = append(out, reachOf(reachInput{P: p, Grants: grants, LastUsed: last, ChangedAt: changed, DoorKnownClosed: closed, Asks: asks[p.ID]}))
	}
	return out
}

// keepLog writes what the OAuth server cannot see: the tunnel's address
// changes, once each, and the connections left on the old address, once per
// change. It runs after every change the watchers hear of, so a line is
// written when Semper first sees it; a second run writes nothing.
func (c *mcpConnectorCtl) keepLog(ctx context.Context) {
	st := c.tunnelChange()
	if st.ChangedAt.IsZero() {
		return
	}
	ms := strconv.FormatInt(st.ChangedAt.UnixMilli(), 10)
	for _, p := range mcpconn.OAuthPlatforms() {
		if c.roster(p.ID) == nil {
			continue
		}
		c.connlog.Note(connlog.Entry{Provider: p.ID, Kind: connlog.KindAddress, From: st.Previous, Host: st.Host, At: st.ChangedAt,
			Ref: "addr_" + ms, Words: addressWords(p, st.Previous, st.Host)})
		grants, err := c.oauth.Grants(ctx, p.ID)
		if err != nil {
			c.log.Warn("could not read a platform's connections for its log", "provider", p.ID, "err", err)
			continue
		}
		for _, g := range unusedSince(grants, st.ChangedAt) {
			c.connlog.Note(connlog.Entry{Provider: p.ID, Kind: connlog.KindUnused, Client: g.ClientName, Host: g.RedirectHost,
				Ref: "unused_" + g.ID + "_" + ms, Words: unusedLogWords(p, g)})
		}
	}
}

// watchLog runs keepLog after each change, until ctx ends: a new address,
// a connection made, used or revoked.
func (c *mcpConnectorCtl) watchLog(ctx context.Context) {
	changes := c.WatchRequests(ctx)
	c.keepLog(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-changes:
			c.keepLog(ctx)
		}
	}
}

// logOf is a platform's log as its sheet shows it: its own lines and the
// door's, newest first, at most logLines.
func (c *mcpConnectorCtl) logOf(ctx context.Context, p provider.ID) ([]api.ConnectorLogEntry, error) {
	own, err := c.connlog.List(ctx, p, logLines)
	if err != nil {
		return nil, err
	}
	// The door's are refusals only: few of them, so they and the platform's
	// own refusals always leave room for what the person did (DECISIONS 312).
	door, err := c.connlog.List(ctx, "", logLines/4)
	if err != nil {
		return nil, err
	}
	out := make([]api.ConnectorLogEntry, 0, len(own)+len(door))
	for _, e := range own {
		out = append(out, logEntry(e, false))
	}
	for _, e := range door {
		out = append(out, logEntry(e, true))
	}
	slices.SortStableFunc(out, func(a, b api.ConnectorLogEntry) int {
		if n := b.LastAt.Compare(a.LastAt); n != 0 {
			return n
		}
		return cmp.Compare(b.ID, a.ID)
	})
	if len(out) > logLines {
		out = out[:logLines]
	}
	return out, nil
}

func logEntry(e connlog.Entry, door bool) api.ConnectorLogEntry {
	return api.ConnectorLogEntry{ID: e.ID, Kind: e.Kind, Outcome: e.Outcome, Words: e.Words, ClientName: e.Client, Host: e.Host, From: e.From,
		Agent: e.Agent, Tool: e.Tool, At: e.At, LastAt: e.LastAt, Count: e.Count, Door: door}
}
