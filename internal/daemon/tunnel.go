package daemon

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/dalton-hq/semper/internal/api"
	"github.com/dalton-hq/semper/internal/official"
	"github.com/dalton-hq/semper/internal/official/oauth"
	mcpconn "github.com/dalton-hq/semper/internal/provider/connector"
	"github.com/dalton-hq/semper/internal/relay"
	cftunnel "github.com/dalton-hq/semper/internal/tunnel"
)

// TunnelOptions offers Semper's own Cloudflare quick tunnel as a public door
// (DECISIONS 282): the default while the Semper relay has no domain. Only
// Home is needed; tests set the rest to fakes.
type TunnelOptions struct {
	// Home is the Semper home: the door's private socket, the tunnel's
	// record, cloudflared's configuration and log, and bin, where Get
	// cloudflared puts it.
	Home string
	// Runner runs cloudflared. nil: tunnel.ExecRunner.
	Runner cftunnel.Runner
	// Find and Download stand in for looking for and downloading
	// cloudflared. nil: the real ones.
	Find     func() string
	Download func(context.Context) (string, error)
	// Wait waits out Cloudflare's backoff. nil: a timer.
	Wait func(ctx context.Context, d time.Duration) error
	// Poll and Watch pace the reads of the tunnel's address. Zero: the
	// tunnel package's defaults.
	Poll, Watch time.Duration
	// CheckEvery is the first wait between door checks through a new
	// address, doubling to 30 s; Patience how long the light keeps working
	// while they fail. Zero: 3 s and 2 min.
	CheckEvery, Patience time.Duration
}

// tunnelCtl keeps Semper's tunnel while the door is the tunnel and a
// platform is on, and checks the door through each new address by itself.
// Only the person's commands stop it: Turn off of the last platform, or
// another door. Quitting Semper leaves it running (cftunnel.Manager): it
// leads to a socket only the person can open, so to no one (DECISIONS 374).
type tunnelCtl struct {
	c   *mcpConnectorCtl
	opt TunnelOptions
	m   *cftunnel.Manager
	log *slog.Logger

	mu       sync.Mutex
	checked  string              // the host the door answered through
	checking string              // the host being checked, or ""
	since    time.Time           // when checks of checking began
	last     *official.DoorCheck // the last automatic check of checking
}

const (
	defaultCheckEvery = 3 * time.Second
	maxCheckEvery     = 30 * time.Second
	defaultPatience   = 2 * time.Minute
)

func newTunnelCtl(c *mcpConnectorCtl, o TunnelOptions) *tunnelCtl {
	if o.CheckEvery <= 0 {
		o.CheckEvery = defaultCheckEvery
	}
	if o.Patience <= 0 {
		o.Patience = defaultPatience
	}
	t := &tunnelCtl{c: c, opt: o, log: c.log.With("door", "tunnel")}
	t.m = cftunnel.New(cftunnel.Options{Home: o.Home, Runner: o.Runner, Find: o.Find, Download: o.Download, Wait: o.Wait,
		Version: c.door.opt.Version, Now: c.opt.Now, Poll: o.Poll, Watch: o.Watch, Logger: t.log, OnChange: t.onChange})
	return t
}

// onChange follows the tunnel: a new address is checked, and the app hears
// of it, since a platform's card may come or go (DECISIONS 287).
func (t *tunnelCtl) onChange() {
	// The first call on a new address is noted at once: it is what says a
	// platform has it (DECISIONS 301).
	t.c.oauth.NoteNextUse()
	t.kick()
	t.c.changed()
}

// now is the tunnel's state, and whether the door answered through its
// address.
func (t *tunnelCtl) now() (cftunnel.State, bool) {
	st := t.m.State()
	t.mu.Lock()
	defer t.mu.Unlock()
	return st, st.Host != "" && t.checked == st.Host
}

// sync wants the tunnel while the door is open in tunnel mode. It never
// stops one: that is the person's command (stop).
func (t *tunnelCtl) sync(srv *official.Server) {
	if srv == nil || t.c.doorMode() != api.DoorTunnel {
		return
	}
	door, ok := t.c.door.tunnelDoor()
	if !ok {
		t.log.Warn("the tunnel has no door to lead to: Semper starts none")
		return
	}
	t.m.Ensure(t.c.door.rs.ctx, door)
	t.kick()
}

// stop is the person's command: cloudflared stops and is forgotten.
func (t *tunnelCtl) stop() {
	t.m.Stop()
	t.mu.Lock()
	t.checked, t.checking, t.last = "", "", nil
	t.mu.Unlock()
}

// getBinary downloads cloudflared, then starts the tunnel when it is wanted.
func (t *tunnelCtl) getBinary() { t.m.GetBinary(t.c.door.rs.ctx) }

// base is the tunnel's public origin while it has an address, else "". A
// tunnel that is reconnecting keeps it: the address comes back with it.
func (t *tunnelCtl) base() string {
	st := t.m.State()
	if !st.HasAddress() {
		return ""
	}
	return official.TunnelBase(st.Host)
}

// kick starts checking the door through the tunnel's address, once per
// new address, while a platform's path answers.
func (t *tunnelCtl) kick() {
	base := t.base()
	if base == "" || t.c.doorMode() != api.DoorTunnel {
		return
	}
	host := t.m.State().Host
	t.mu.Lock()
	if host == t.checked || host == t.checking {
		t.mu.Unlock()
		return
	}
	t.checking, t.since, t.last = host, t.c.opt.Now(), nil
	t.mu.Unlock()
	ctx := t.c.door.rs.ctx
	go t.checkLoop(ctx, host, base)
}

// checkLoop checks the door through a new address until it answers: a
// quick tunnel's name can take a moment to reach Cloudflare's DNS.
func (t *tunnelCtl) checkLoop(ctx context.Context, host, base string) {
	wait := t.opt.CheckEvery
	for ctx.Err() == nil {
		_, _, srv := t.c.door.doorState()
		p, ok := t.c.firstOpen()
		if srv == nil || !ok || t.base() != base {
			break
		}
		check := official.CheckTunnelDoor(ctx, t.c.opt.DoorClient, base, p, srv.NewCheck(), t.c.opt.Now())
		if ctx.Err() != nil {
			break
		}
		t.c.mu.Lock()
		t.c.checks[p.ID] = check
		t.c.mu.Unlock()
		t.mu.Lock()
		if t.checking != host {
			t.mu.Unlock()
			return
		}
		t.last = &check
		if check.OK {
			t.checked, t.checking = host, ""
			t.mu.Unlock()
			t.log.Info("the door answers through the tunnel", "address", base)
			t.c.changed()
			return
		}
		t.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
		wait = min(wait*2, maxCheckEvery)
	}
	t.mu.Lock()
	if t.checking == host {
		t.checking = "" // a later kick checks again
	}
	t.mu.Unlock()
}

// checkedNow keeps a manual check's result: one that passed through the
// tunnel's address makes it ready.
func (t *tunnelCtl) checkedNow(check official.DoorCheck) {
	if !check.OK {
		return
	}
	host := t.m.State().Host
	t.mu.Lock()
	was := t.checked
	t.checked = host
	if t.checking == host {
		t.checking = ""
	}
	t.mu.Unlock()
	if was != host {
		t.c.changed()
	}
}

// tunnelLeads reports whether the tunnel is the default door: the relay
// cannot carry it, for want of a domain or of the relay itself. Never in the
// demo, which offers no tunnel.
func (c *mcpConnectorCtl) tunnelLeads(st MCPConnectorSettings) bool {
	if c.tunnel == nil {
		return false
	}
	if c.relay == nil {
		return true
	}
	domain := cleanDomain(st.RelayDomain)
	if domain == "" {
		domain = relay.DefaultDomain
	}
	return domain == ""
}

// tunnelLeadsNow is tunnelLeads with the settings applied last.
func (c *mcpConnectorCtl) tunnelLeadsNow() bool {
	return c.tunnelLeads(MCPConnectorSettings{RelayDomain: c.relayDomain()})
}

// anyOn reports whether a platform is on, its path open or switched off.
func (c *mcpConnectorCtl) anyOn() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.adapters) > 0
}

// firstOpen is the first platform whose path answers, for the automatic
// door check.
func (c *mcpConnectorCtl) firstOpen() (mcpconn.Platform, bool) {
	for _, p := range mcpconn.OAuthPlatforms() {
		if c.roster(p.ID) != nil {
			return p, true
		}
	}
	return mcpconn.Platform{}, false
}

// who is who a platform's connector address goes to, in the changed light's
// words.
func who(p mcpconn.Platform) string { return p.Who() }

// state is the tunnel as one platform's setup shows it. grants are the
// platform's live connections: one made before the address changed, and
// none made or used since, means the platform still has the old address
// (stale, DECISIONS 287).
func (t *tunnelCtl) state(p mcpconn.Platform, grants []oauth.Grant, leads bool) api.ConnectorTunnel {
	st := t.m.State()
	out := api.ConnectorTunnel{State: api.TunnelOff, Binary: st.Binary, Leads: leads}
	if t.c.doorMode() != api.DoorTunnel {
		return out
	}
	switch st.Phase {
	case cftunnel.Missing:
		out.State, out.Words = api.TunnelMissing, st.Words
	case cftunnel.Downloading:
		out.State, out.Words = api.TunnelDownloading, st.Words
	case cftunnel.Busy:
		out.State, out.Words, out.RetryAt = api.TunnelBusy, st.Words, st.RetryAt
	case cftunnel.Failed:
		out.State, out.Words, out.RetryAt = api.TunnelDegraded, st.Words, st.RetryAt
	case cftunnel.Starting:
		out.State, out.Words = api.TunnelStarting, st.Words
	case cftunnel.Reconnecting:
		out.State, out.Words, out.Host = api.TunnelReconnecting, st.Words, st.Host
	case cftunnel.Up:
		out.Host = st.Host
		t.mu.Lock()
		checked, checking, since, last := t.checked == st.Host, t.checking == st.Host, t.since, t.last
		t.mu.Unlock()
		switch {
		case official.TunnelBase(st.Host) == "":
			out.State, out.Words = api.TunnelDegraded, "cloudflared gave an address that is not a quick tunnel's, so Semper does not use it."
		case checked && stale(grants, st.ChangedAt):
			out.State, out.Words, out.ChangedAt = api.TunnelChanged, p.Name+"'s address changed. Give "+who(p)+" the new one.", st.ChangedAt
		case checked:
			out.State, out.Words = api.TunnelReady, "Your address is ready."
		case checking && last != nil && !last.OK && t.c.opt.Now().Sub(since) > t.opt.Patience:
			out.State, out.Words = api.TunnelDegraded, last.Words
		default:
			out.State, out.Words = api.TunnelStarting, cftunnel.StartingWords
		}
	}
	return out
}
