package daemon

import (
	"context"
	"strconv"
	"time"

	"github.com/dalton-hq/semper/internal/api"
	"github.com/dalton-hq/semper/internal/official"
	"github.com/dalton-hq/semper/internal/official/oauth"
	"github.com/dalton-hq/semper/internal/provider"
	mcpconn "github.com/dalton-hq/semper/internal/provider/connector"
	cftunnel "github.com/dalton-hq/semper/internal/tunnel"
)

// A platform's address changed (DECISIONS 287): Semper's Cloudflare tunnel
// stopped and Semper started a new one, while the platform has a connection
// made with the old address. Claude or ChatGPT keeps calling the old one, so
// its agents cannot reach Semper until the person gives it the new one. The
// Inbox shows a needs-you card per platform until a connection of the
// platform is made or used after the change, the person dismisses it, or
// the platform is turned off. Like a request to connect (283), it is not an
// input: it is made, each time it is asked for, from the tunnel's record and
// the platform's connections, which are operational state; a dismissal is
// kept in memory for that change only.

// addressPlatform is one platform as the cards see it.
type addressPlatform struct {
	P mcpconn.Platform
	// On: the platform's path answers.
	On     bool
	Grants []oauth.Grant
}

// addressInput is everything the cards are made from.
type addressInput struct {
	Tunnel cftunnel.State
	// Ready: the door answered through Tunnel.Host.
	Ready     bool
	Platforms []addressPlatform
	// Dismissed are the card ids the person dismissed.
	Dismissed map[string]bool
}

// addressChangeID is a card's id: one platform, one change.
func addressChangeID(p mcpconn.Platform, changed time.Time) string {
	return "addr_" + p.Slug + "_" + strconv.FormatInt(changed.UnixMilli(), 10)
}

// addressChanges are the cards, in the platforms' order. Pure.
func addressChanges(in addressInput) []api.ConnectorAddressChange {
	st := in.Tunnel
	base := official.TunnelBase(st.Host)
	if st.Phase != cftunnel.Up || !in.Ready || base == "" || st.ChangedAt.IsZero() {
		return nil
	}
	var out []api.ConnectorAddressChange
	for _, ap := range in.Platforms {
		id := addressChangeID(ap.P, st.ChangedAt)
		if !ap.On || in.Dismissed[id] || !stale(ap.Grants, st.ChangedAt) {
			continue
		}
		out = append(out, api.ConnectorAddressChange{ID: id, Provider: ap.P.ID, URL: ap.P.Resource(base), Previous: st.Previous, ChangedAt: st.ChangedAt})
	}
	return out
}

// stale reports whether a platform still has the address from before the
// change: it has a live connection, and none was made or used since.
// Revoked connections never count.
func stale(grants []oauth.Grant, changed time.Time) bool {
	if changed.IsZero() {
		return false
	}
	changed = changed.Truncate(time.Millisecond) // grants are kept to the millisecond
	live := false
	for _, g := range grants {
		if !g.Live() {
			continue
		}
		if !g.CreatedAt.Before(changed) || !g.LastUsedAt.Before(changed) {
			return false
		}
		live = true
	}
	return live
}

// AddressChanges are the cards that say a platform's address changed. The
// demo shows one made up for another MCP agent, with its own address: the
// platforms its agents are on do reach Semper (DECISIONS 304).
func (c *mcpConnectorCtl) AddressChanges(ctx context.Context) []api.ConnectorAddressChange {
	c.mu.Lock()
	dismissed := make(map[string]bool, len(c.dismissed))
	for id := range c.dismissed {
		dismissed[id] = true
	}
	c.mu.Unlock()
	if c.door.opt.Demo {
		if !c.opt.DemoAddressChange {
			return nil
		}
		card := api.ConnectorAddressChange{ID: addressChangeID(mcpconn.Other, c.demoAt), Provider: mcpconn.OtherID,
			URL: mcpconn.Other.Resource("https://" + DemoRelayHost), Previous: "brave-otter.trycloudflare.com", ChangedAt: c.demoAt}
		if dismissed[card.ID] {
			return nil
		}
		return []api.ConnectorAddressChange{card}
	}
	if c.tunnel == nil || c.doorMode() != api.DoorTunnel {
		return nil
	}
	st, ready := c.tunnel.now()
	if st.Phase != cftunnel.Up || !ready || st.ChangedAt.IsZero() {
		return nil
	}
	in := addressInput{Tunnel: st, Ready: ready, Dismissed: dismissed}
	for _, p := range mcpconn.OAuthPlatforms() {
		ap := addressPlatform{P: p, On: c.roster(p.ID) != nil}
		if ap.On {
			grants, err := c.oauth.Grants(ctx, p.ID)
			if err != nil {
				c.log.Warn("could not read a platform's connections for its address card", "provider", p.ID, "err", err)
				continue
			}
			ap.Grants = grants
		}
		in.Platforms = append(in.Platforms, ap)
	}
	return addressChanges(in)
}

// DismissAddressChange is the person's click on Dismiss: that card goes, for
// this change only, until Semper restarts. A card that is gone already is
// no error: a second click does nothing.
func (c *mcpConnectorCtl) DismissAddressChange(ctx context.Context, id provider.ID, card string) error {
	p, err := c.platform(id)
	if err != nil {
		return err
	}
	for _, a := range c.AddressChanges(ctx) {
		if a.ID != card || a.Provider != p.ID {
			continue
		}
		c.mu.Lock()
		c.dismissed[card] = true
		c.mu.Unlock()
		c.log.Info("the person dismissed a platform's address card", "provider", p.ID)
		c.changed()
	}
	return nil
}

// WatchRequests signals after each change to the requests, a platform's
// connections, or the cards that say a platform's address changed.
func (c *mcpConnectorCtl) WatchRequests(ctx context.Context) <-chan struct{} {
	ch := make(chan struct{}, 1)
	c.mu.Lock()
	c.watchers[ch] = true
	c.mu.Unlock()
	from := c.oauth.Watch(ctx)
	go func() {
		for {
			select {
			case <-ctx.Done():
				c.mu.Lock()
				delete(c.watchers, ch)
				c.mu.Unlock()
				return
			case <-from:
				poke(ch)
			}
		}
	}()
	return ch
}

// changed tells the watchers. Never under c.mu.
func (c *mcpConnectorCtl) changed() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for ch := range c.watchers {
		poke(ch)
	}
}

func poke(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}
