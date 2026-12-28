package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/dalton-hq/semper/internal/api"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/official"
	"github.com/dalton-hq/semper/internal/official/connlog"
	"github.com/dalton-hq/semper/internal/official/events"
	"github.com/dalton-hq/semper/internal/official/oauth"
	"github.com/dalton-hq/semper/internal/provider"
	mcpconn "github.com/dalton-hq/semper/internal/provider/connector"
	"github.com/dalton-hq/semper/internal/relay"
)

// MCPConnectorStore keeps the Semper connector's choices for the platforms
// that sign in with OAuth (DECISIONS 198 to 203): which are on, the public
// door and this computer's public name, in config.toml; each MCP Events
// subscription's signing secret, the relay key and the address's
// certificate, in the OS keychain (DECISIONS 230). Tokens and grants are in
// Semper's database, hashed (migration 0026).
type MCPConnectorStore interface {
	Load() (MCPConnectorSettings, error)
	Save(MCPConnectorSettings) error
	events.Secrets
	// RelaySecret reads config.RelayKeyItem or a config.RelayCertPrefix
	// item: "" when there is none. SetRelaySecret keeps one; "" forgets it.
	RelaySecret(item string) (string, error)
	SetRelaySecret(item, value string) error
}

// MCPConnectorSettings are the connector's choices. Never a secret.
type MCPConnectorSettings struct {
	On []provider.ID
	// Door is the public door: api.DoorRelay, api.DoorFunnel,
	// api.DoorAddress, api.DoorTunnel, or "" before the person chose
	// (DECISIONS 228): the relay, unless Funnel carried the door before;
	// Semper's own Cloudflare tunnel while the relay is not live (282).
	Door string
	// Address is the person's own https address (DECISIONS 281), kept while
	// another door is picked. The door is api.DoorAddress only while it is
	// one official.NormalizeAddress accepts.
	Address string
	// RelayDomain is the relay's domain: "" is relay.DefaultDomain.
	RelayDomain string
	// PublicHost is this computer's name on the tailnet, kept once Funnel
	// was seen carrying the door, so OAuth can name itself after a restart.
	PublicHost string
}

// MCPConnectorOptions configures the connector beside official mode: both
// share one door (DECISIONS 199).
type MCPConnectorOptions struct {
	Store MCPConnectorStore
	// Funnel answers what `tailscale funnel status --json` says. nil: ask it.
	Funnel func(ctx context.Context, port int) official.Funnel
	// DoorClient makes the door check's one call (tests: a fake).
	DoorClient *http.Client
	// EventsClient and EventsPolicy point MCP Events at a fake ChatGPT in
	// tests. Zero: OpenAI's own hosts on 443.
	EventsClient *http.Client
	EventsPolicy events.Policy
	// Fetch reads OAuth clients' metadata documents (tests: a fake).
	Fetch oauth.Fetcher
	// Pacer paces wake-ups (tests: a short gap). nil: the default.
	Pacer func() *mcpconn.Pacer
	Now   func() time.Time
	// Relay offers the Semper relay as the public door (DECISIONS 228).
	// nil: only the person's own Funnel.
	Relay *RelayOptions
	// Tunnel offers Semper's own Cloudflare quick tunnel as the public
	// door (DECISIONS 282): the default while the relay is not live. nil, or
	// the demo: none.
	Tunnel *TunnelOptions
	// DemoAddressChange: the demo shows one made-up card that says another
	// MCP agent's address changed (DECISIONS 287, 304). Only with the demo.
	DemoAddressChange bool
	// demoAgents are the demo's made-up agents and their connections
	// (DECISIONS 304). Only with the demo.
	demoAgents []*demoAgent
}

// mcpConnectorCtl runs the OAuth platforms: an adapter each, the OAuth
// server and the MCP Events hub. officialCtl owns the door. Lock order:
// officialCtl.mu, then mcpConnectorCtl.mu; this never calls the door while
// holding its own lock.
type mcpConnectorCtl struct {
	opt   MCPConnectorOptions
	door  *officialCtl
	oauth *oauth.Server
	dots  *events.Hub
	log   *slog.Logger
	// connlog is the platforms' connection log (DECISIONS 298, 299).
	connlog *connlog.Log

	relay  *relayCtl  // nil: no relay
	tunnel *tunnelCtl // nil: no Cloudflare tunnel

	mu       sync.Mutex
	adapters map[provider.ID]*mcpconn.Adapter
	public   string // this computer's name on the tailnet, or ""
	address  string // the person's own address, https://host[:port], or ""
	way      string // the public door: api.DoorRelay, api.DoorFunnel, api.DoorAddress or api.DoorTunnel
	domain   string // the relay's domain
	checks   map[provider.ID]official.DoorCheck
	// The cards that say a platform's address changed (DECISIONS 287): the
	// ones the person dismissed, by id, and who hears of a change.
	dismissed map[string]bool
	watchers  map[chan struct{}]bool
	// knocks are the platforms an app called while they are off (DECISIONS 358).
	knocks map[provider.ID]knock
	demoAt time.Time // when the demo's made-up address changed
}

var _ api.MCPConnector = (*mcpConnectorCtl)(nil)

func newMCPConnectorCtl(o MCPConnectorOptions, door *officialCtl) *mcpConnectorCtl {
	if o.Now == nil {
		o.Now = time.Now
	}
	c := &mcpConnectorCtl{opt: o, door: door, log: door.log.With("connector", "oauth"),
		adapters: map[provider.ID]*mcpconn.Adapter{}, checks: map[provider.ID]official.DoorCheck{},
		way: api.DoorFunnel, domain: relay.DefaultDomain, dismissed: map[string]bool{}, watchers: map[chan struct{}]bool{}, knocks: map[provider.ID]knock{},
		demoAt: o.Now().Add(-4 * time.Minute).Truncate(time.Second)}
	if o.Relay != nil || door.opt.Demo {
		c.relay = newRelayCtl(c, ptrOr(o.Relay))
		c.way = api.DoorRelay
	}
	if o.Tunnel != nil && !door.opt.Demo {
		c.tunnel = newTunnelCtl(c, *o.Tunnel)
	}
	db := door.db
	c.connlog = connlog.New(connlog.SQLStore{Writer: db.Writer(), Reader: db.Reader()}, o.Now, c.log.With("log", "connections"))
	c.oauth = oauth.New(oauth.Options{
		Store:  oauth.SQLStore{Writer: db.Writer(), Reader: db.Reader()},
		Public: c.publicBase,
		On:     func(p provider.ID) bool { return c.roster(p) != nil },
		Fetch:  o.Fetch,
		OnApproved: func(g oauth.Grant) {
			c.log.Info("the person approved a connection", "provider", g.Provider, "connection", g.ID, "client", g.ClientName)
		},
		Log:    c.connlog,
		Now:    o.Now,
		Logger: c.log.With("server", "oauth"),
	})
	c.dots = events.New(events.Options{
		Platform: mcpconn.Dots,
		Store:    events.SQLStore{Writer: db.Writer(), Reader: db.Reader()},
		Secrets:  o.Store,
		Policy:   o.EventsPolicy,
		Live:     func(ctx context.Context, g string) bool { return c.oauth.Live(ctx, g, mcpconn.DotsID) },
		Client:   o.EventsClient,
		Now:      o.Now,
		Logger:   c.log.With("events", mcpconn.DotsID),
		Version:  door.opt.Version,
	})
	return c
}

func ptrOr(o *RelayOptions) RelayOptions {
	if o == nil {
		return RelayOptions{}
	}
	return *o
}

// publicBase is the connector's public origin: the address on the relay,
// this computer's Funnel name, the person's own address, or the address
// Cloudflare gave Semper's tunnel. "" before it is known. Never what a
// request says.
func (c *mcpConnectorCtl) publicBase() string {
	c.mu.Lock()
	way, public, address := c.way, c.public, c.address
	c.mu.Unlock()
	host := public
	switch way {
	case api.DoorAddress:
		return address
	case api.DoorTunnel:
		if c.tunnel == nil {
			return ""
		}
		return c.tunnel.base()
	case api.DoorRelay:
		host = c.relayHost()
	}
	if host == "" {
		return ""
	}
	return "https://" + host
}

func (c *mcpConnectorCtl) relayHost() string {
	if c.door.opt.Demo {
		return DemoRelayHost
	}
	return c.relay.host()
}

// doorMode is the public door now: api.DoorRelay, api.DoorFunnel,
// api.DoorAddress or api.DoorTunnel. The relay dials only while it is
// api.DoorRelay, and the tunnel runs only while it is api.DoorTunnel.
func (c *mcpConnectorCtl) doorMode() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.way
}

func (c *mcpConnectorCtl) relayDomain() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.domain
}

// wayOf is the public door the settings choose (DECISIONS 228): the one the
// person picked; before that, the relay, unless Funnel carried the door
// before, so an address that works keeps working. The person's own address
// needs no relay, and counts only while it is one Semper can use (281).
// While the relay is not live, Semper's own tunnel stands in for it (282),
// and it stays the door once picked.
func (c *mcpConnectorCtl) wayOf(st MCPConnectorSettings) string {
	if st.Door == api.DoorAddress {
		if _, err := official.NormalizeAddress(st.Address); err == nil {
			return api.DoorAddress
		}
	}
	if c.tunnel != nil {
		switch {
		case st.Door == api.DoorTunnel:
			return api.DoorTunnel
		case st.Door == api.DoorRelay && c.tunnelLeads(st):
			return api.DoorTunnel
		case st.Door == "" && st.PublicHost == "" && c.tunnelLeads(st):
			return api.DoorTunnel
		}
	}
	switch {
	case c.relay == nil:
		return api.DoorFunnel
	case st.Door == api.DoorRelay || st.Door == api.DoorFunnel:
		return st.Door
	case st.PublicHost != "":
		return api.DoorFunnel
	}
	return api.DoorRelay
}

func (c *mcpConnectorCtl) apply(st MCPConnectorSettings) {
	domain := cleanDomain(st.RelayDomain)
	if domain == "" {
		domain = relay.DefaultDomain
	}
	address, err := official.NormalizeAddress(st.Address)
	if err != nil {
		if st.Address != "" {
			c.log.Warn("config.toml keeps an address Semper cannot use, so the connector does not use it", "address", st.Address)
		}
		address = ""
	}
	c.mu.Lock()
	c.public, c.address, c.way, c.domain = st.PublicHost, address, c.wayOf(st), domain
	c.mu.Unlock()
}

// roster is a platform's adapter while its path answers, else nil.
func (c *mcpConnectorCtl) roster(p provider.ID) *mcpconn.Adapter {
	c.mu.Lock()
	a := c.adapters[p]
	c.mu.Unlock()
	if a == nil || a.StoppedWhy() != "" {
		return nil
	}
	return a
}

// anyOpen reports whether a platform's path answers.
func (c *mcpConnectorCtl) anyOpen() bool {
	for _, p := range mcpconn.OAuthPlatforms() {
		if c.roster(p.ID) != nil {
			return true
		}
	}
	return false
}

func (c *mcpConnectorCtl) pickedUp(p provider.ID, agent string) {
	c.mu.Lock()
	a := c.adapters[p]
	c.mu.Unlock()
	if a != nil {
		a.PickedUp(agent)
	}
}

// start brings up the platforms the person turned on before.
func (c *mcpConnectorCtl) start(ctx context.Context) error {
	st, err := c.opt.Store.Load()
	if err != nil {
		return fmt.Errorf("read the connector's settings: %w", err)
	}
	c.apply(st)
	if c.tunnel != nil && c.doorMode() != api.DoorTunnel {
		c.tunnel.stop() // a tunnel left from before is no door now
	}
	// Requests to connect live in memory: one still waiting in the log
	// ended with the last run (DECISIONS 299).
	c.connlog.EndWaiting()
	c.door.rs.wg.Add(1)
	go func() {
		defer c.door.rs.wg.Done()
		c.watchLog(c.door.rs.ctx)
	}()
	var errs []error
	if err := c.seedDemo(ctx); err != nil {
		errs = append(errs, err)
	}
	for _, id := range st.On {
		p, ok := mcpconn.ByID(id)
		if !ok || p.Auth != mcpconn.AuthOAuth {
			continue
		}
		if err := c.up(ctx, p); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// up starts one platform's adapter and opens its path.
func (c *mcpConnectorCtl) up(ctx context.Context, p mcpconn.Platform) error {
	c.mu.Lock()
	running := c.adapters[p.ID] != nil
	c.mu.Unlock()
	if running {
		return nil
	}
	known, err := engine.BotIDs(ctx, c.door.db.Reader(), p.ID)
	if err != nil {
		return fmt.Errorf("read %s's agents: %w", p.Name, err)
	}
	o := mcpconn.Options{Now: c.opt.Now}
	if p.Back == mcpconn.BackEvents {
		o.Waker = c.dots
	}
	if c.opt.Pacer != nil {
		o.Pacer = c.opt.Pacer()
	}
	a, err := mcpconn.New(p, known, o)
	if err != nil {
		return err
	}
	// The remote switch (DECISIONS 181) closes the platform's path: it
	// answers 404 and its sends are refused, until a later release drops the
	// line. The door stays open for the others.
	a.OnStopped(func(why string) {
		if why != "" {
			c.log.Warn("a platform is switched off: its path on the door is closed", "provider", p.ID, "why", why)
		}
		c.door.refreshDoor()
	})
	c.mu.Lock()
	c.adapters[p.ID] = a
	_, knocked := c.knocks[p.ID]
	delete(c.knocks, p.ID)
	c.mu.Unlock()
	if knocked {
		c.changed()
	}
	if err := c.door.rs.start(ctx, ProviderSpec{Provider: a, CredentialSource: "oauth", Address: c.door.address(p.Path())}); err != nil {
		c.mu.Lock()
		delete(c.adapters, p.ID)
		c.mu.Unlock()
		return err
	}
	c.door.refreshDoor()
	return nil
}

// down closes one platform's path and stops its adapter.
func (c *mcpConnectorCtl) down(p provider.ID) {
	c.mu.Lock()
	_, ok := c.adapters[p]
	delete(c.adapters, p)
	c.mu.Unlock()
	if !ok {
		return
	}
	c.door.refreshDoor()
	c.door.rs.stop(p)
}

func (c *mcpConnectorCtl) platform(id provider.ID) (mcpconn.Platform, error) {
	p, ok := mcpconn.ByID(id)
	if !ok || p.Auth != mcpconn.AuthOAuth {
		return mcpconn.Platform{}, provider.Words("Semper does not know that platform.")
	}
	return p, nil
}

func (c *mcpConnectorCtl) funnel(ctx context.Context, port int) official.Funnel {
	switch {
	case c.opt.Funnel != nil:
		return c.opt.Funnel(ctx, port)
	case c.door.opt.Demo:
		return official.Funnel{Tailscale: official.Tailscale{Installed: true, LoggedIn: true, DNSName: "demo-mac.tail0000.ts.net"}, Public: true}
	}
	return official.DetectFunnel(ctx, "", official.ExecRunner, port, c.door.socketPath())
}

// portWords says that another program has the door's port, when the door
// needs it: the person's own Funnel or tunnel leads there. The relay needs no
// port, and Semper's own tunnel only without its socket.
func (c *mcpConnectorCtl) portWords(taken takenPort) string {
	const then = "remove this platform's connections"
	switch c.doorMode() {
	case api.DoorFunnel:
		return taken.doorWords("Turn your Funnel off now: run "+official.FunnelOffCommand+".", then)
	case api.DoorAddress:
		return taken.doorWords("Stop the tunnel you run now.", then)
	case api.DoorTunnel:
		if _, ok := c.door.tunnelDoor(); !ok {
			return taken.doorWords("Ask them to free it, and turn the connection off and on.", then)
		}
	}
	return ""
}

// remember keeps this computer's public name once Funnel was seen carrying
// the door.
func (c *mcpConnectorCtl) remember(host string) {
	c.mu.Lock()
	same := c.public == host
	c.public = host
	c.mu.Unlock()
	if same {
		return
	}
	st, err := c.opt.Store.Load()
	if err == nil {
		st.PublicHost = host
		err = c.opt.Store.Save(st)
	}
	if err != nil {
		c.log.Warn("could not keep this computer's public name", "err", err)
	}
}

// Setup says what a platform's setup sheet shows.
func (c *mcpConnectorCtl) Setup(ctx context.Context, id provider.ID, checkFunnel, checkDoor bool) (api.ConnectorSetup, error) {
	p, err := c.platform(id)
	if err != nil {
		return api.ConnectorSetup{}, err
	}
	port, taken, srv := c.door.doorState()
	c.mu.Lock()
	on := c.adapters[p.ID] != nil
	c.mu.Unlock()
	out := api.ConnectorSetup{Provider: p.ID, Available: true, On: on, Port: port, ListenError: c.portWords(taken), Demo: c.door.opt.Demo,
		FunnelCommand: official.FunnelCommand(port), FunnelOffCommand: official.FunnelOffCommand, Instructions: official.AgentInstructions(p)}
	way := c.doorMode()
	out.PublicDoor = way
	c.mu.Lock()
	out.Address = c.address
	c.mu.Unlock()
	if c.relay != nil {
		rs := c.relay.state(srv != nil && c.anyOpen())
		if way != api.DoorRelay {
			rs = api.ConnectorRelay{State: api.RelayOff, Domain: rs.Domain, Host: rs.Host}
		}
		out.Relay = &rs
	}
	if checkFunnel {
		f := c.funnel(ctx, port)
		out.Funnel = &api.ConnectorFunnel{Installed: f.Installed, LoggedIn: f.LoggedIn, Public: f.Public, DNSName: f.DNSName, Problem: f.Problem}
		// Only Funnel's own door keeps its name: in relay mode, a Funnel
		// left on must not change the address platforms use.
		if f.Public && f.DNSName != "" && way == api.DoorFunnel {
			c.remember(f.DNSName)
		}
	}
	base := c.publicBase()
	if base != "" {
		out.ConnectorURL = p.Resource(base)
	}
	if checkDoor {
		var check official.DoorCheck
		viaTunnel := false
		switch {
		case c.door.opt.Demo:
			check = official.DoorCheck{OK: true, Words: "The demo's door answers. Nothing left this computer.", At: c.opt.Now()}
		case srv == nil || !on:
			check = official.DoorCheck{Words: "Turn " + p.Name + " on first: the door is closed.", At: c.opt.Now()}
		case way == api.DoorRelay && out.Relay != nil && out.Relay.State == api.RelayDegraded && out.Relay.Words != "":
			check = official.DoorCheck{Words: out.Relay.Words, At: c.opt.Now()} // what is wrong, never a wait for a light that cannot come
		case way == api.DoorRelay && (out.Relay == nil || out.Relay.State != api.RelayReady):
			check = official.DoorCheck{Words: "Your address on the Semper relay is not ready yet. Wait for its light, then check again.", At: c.opt.Now()}
		case way == api.DoorRelay:
			check = official.CheckRelayDoor(ctx, c.opt.DoorClient, "https://"+out.Relay.Host, out.Relay.Domain, p, srv.NewCheck(), c.opt.Now())
		case way == api.DoorAddress:
			check = official.CheckAddressDoor(ctx, c.opt.DoorClient, base, p, srv.NewCheck(), c.opt.Now())
		case way == api.DoorTunnel && base == "":
			check = official.DoorCheck{Words: "Cloudflare has not given Semper an address yet. Wait for its light, then check again.", At: c.opt.Now()}
		case way == api.DoorTunnel:
			check = official.CheckTunnelDoor(ctx, c.opt.DoorClient, base, p, srv.NewCheck(), c.opt.Now())
			viaTunnel = true
		case base == "":
			check = official.DoorCheck{Words: "Semper does not know this computer's public name yet. Click Look at Funnel first.", At: c.opt.Now()}
		default:
			check = official.CheckDoor(ctx, c.opt.DoorClient, base, p, srv.NewCheck(), c.opt.Now())
		}
		c.mu.Lock()
		c.checks[p.ID] = check
		c.mu.Unlock()
		if viaTunnel { // after the check is kept: this turns the tunnel's light to ready
			c.tunnel.checkedNow(check)
		}
	}
	grants, err := c.oauth.Grants(ctx, p.ID)
	if err != nil {
		return out, fmt.Errorf("could not read %s's connections: %w", p.Name, err)
	}
	unused := map[string]bool{}
	for _, g := range unusedSince(grants, c.tunnelChange().ChangedAt) {
		unused[g.ID] = true
	}
	for _, g := range grants {
		out.Connections = append(out.Connections, api.ConnectorConnection{ID: g.ID, ClientName: g.ClientName, RedirectHost: g.RedirectHost,
			CreatedAt: g.CreatedAt, LastUsedAt: g.LastUsedAt, UnusedSinceChange: unused[g.ID]})
	}
	if out.LastReachedAt, err = c.oauth.LastUsed(ctx, p.ID); err != nil {
		return out, fmt.Errorf("could not read when %s last reached Semper: %w", p.Name, err)
	}
	if out.Log, err = c.logOf(ctx, p.ID); err != nil {
		return out, fmt.Errorf("could not read %s's connection log: %w", p.Name, err)
	}
	if c.tunnel != nil {
		ts := c.tunnel.state(p, grants, c.tunnelLeadsNow())
		out.Tunnel = &ts
		// The address and its light are one read of the tunnel: it can come up
		// between two, and the sheet then said "address changed" with none.
		if way == api.DoorTunnel {
			out.ConnectorURL = ""
			if base := official.TunnelBase(ts.Host); base != "" {
				out.ConnectorURL = p.Resource(base)
			}
		}
	}
	// Read after the tunnel's state, so a tunnel that says ready always
	// comes with the check that made it so.
	c.mu.Lock()
	if d, ok := c.checks[p.ID]; ok {
		out.Door = &api.ConnectorDoorCheck{OK: d.OK, Words: d.Words, At: d.At}
	}
	c.mu.Unlock()
	keys, err := engine.BotIDs(ctx, api.Steady(c.door.db.Reader()), p.ID)
	if err != nil {
		return out, fmt.Errorf("could not read %s's agents: %w", p.Name, err)
	}
	slices.Sort(keys)
	c.mu.Lock()
	a := c.adapters[p.ID]
	c.mu.Unlock()
	for _, k := range keys {
		ag := api.ConnectorAgent{Key: k}
		if p.Back == mcpconn.BackEvents {
			ag.Subscribed = c.dots.Subscribed(k)
		}
		if a != nil {
			if w := a.LastWake(k); !w.Sent {
				ag.WakeProblem = w.Words
			}
		}
		out.Agents = append(out.Agents, ag)
	}
	out.Stop = c.stop(p, out)
	return out, nil
}

// TurnOn turns a platform on and opens its path.
func (c *mcpConnectorCtl) TurnOn(ctx context.Context, id provider.ID) (api.ConnectorSetup, error) {
	p, err := c.platform(id)
	if err != nil {
		return api.ConnectorSetup{}, err
	}
	st, err := c.opt.Store.Load()
	if err != nil {
		return api.ConnectorSetup{}, fmt.Errorf("could not read the connector's settings: %w", err)
	}
	// The door chosen by default is kept, so a Funnel seen later cannot
	// change the address platforms use.
	if !slices.Contains(st.On, p.ID) || st.Door == "" {
		if !slices.Contains(st.On, p.ID) {
			st.On = append(st.On, p.ID)
		}
		st.Door = c.wayOf(st)
		if err := c.opt.Store.Save(st); err != nil {
			return api.ConnectorSetup{}, fmt.Errorf("could not save the connector's settings: %w", err)
		}
	}
	c.apply(st)
	if err := c.up(ctx, p); err != nil {
		return api.ConnectorSetup{}, err
	}
	return c.Setup(ctx, p.ID, false, false)
}

// TurnOff closes a platform's path and revokes every connection it had, so
// turning it on again needs the person's approval again. Agents and their
// history stay.
func (c *mcpConnectorCtl) TurnOff(ctx context.Context, id provider.ID) (api.ConnectorSetup, error) {
	p, err := c.platform(id)
	if err != nil {
		return api.ConnectorSetup{}, err
	}
	c.down(p.ID)
	c.oauth.DropRequests(p.ID)
	if err := c.oauth.RevokeAll(ctx, p.ID, oauth.ByTurnOff); err != nil {
		return api.ConnectorSetup{}, fmt.Errorf("could not revoke %s's connections: %w", p.Name, err)
	}
	if p.Back == mcpconn.BackEvents {
		c.dots.DropAll(ctx)
	}
	st, err := c.opt.Store.Load()
	if err == nil {
		st.On = slices.DeleteFunc(st.On, func(x provider.ID) bool { return x == p.ID })
		err = c.opt.Store.Save(st)
	}
	if err != nil {
		return api.ConnectorSetup{}, fmt.Errorf("could not save the connector's settings: %w", err)
	}
	// The last platform off: Semper's tunnel stops, and its address is gone.
	if c.tunnel != nil && !c.anyOn() {
		c.tunnel.stop()
	}
	// Its card that says the address changed goes too (DECISIONS 287).
	cards := c.AddressChanges(ctx)
	c.mu.Lock()
	for _, a := range cards {
		if a.Provider == p.ID {
			c.dismissed[a.ID] = true
		}
	}
	c.mu.Unlock()
	c.changed()
	return c.Setup(ctx, p.ID, false, false)
}

// Requests are the waiting requests to connect (DECISIONS 283).
func (c *mcpConnectorCtl) Requests(context.Context) []api.ConnectorRequest {
	var out []api.ConnectorRequest
	for _, r := range c.oauth.Requests() {
		out = append(out, api.ConnectorRequest{ID: r.ID, Provider: r.Provider, RedirectHosts: r.RedirectHosts, Local: r.Local, Words: r.Words,
			CreatedAt: r.CreatedAt, ExpiresAt: r.ExpiresAt})
	}
	return out
}

// RanOut are the platforms whose last request ran out (DECISIONS 330), and
// those that are off and were called (DECISIONS 358).
func (c *mcpConnectorCtl) RanOut(context.Context) []api.ConnectorRanOut {
	var out []api.ConnectorRanOut
	for _, r := range c.oauth.Lapsed() {
		out = append(out, api.ConnectorRanOut{ID: r.ID, Provider: r.Provider, At: r.At})
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, p := range mcpconn.OAuthPlatforms() {
		if k, ok := c.knocks[p.ID]; ok && !k.dismissed && c.opt.Now().Sub(k.last) < knockFor {
			out = append(out, api.ConnectorRanOut{ID: fmt.Sprintf("off_%s_%d", p.ID, k.first.UnixMilli()), Provider: p.ID, At: k.last, Off: true})
		}
	}
	return out
}

// knock is that an app called a platform that is off, which the Inbox says
// for a day. Dismissed, it is not said again until the platform was on.
type knock struct {
	first, last time.Time
	dismissed   bool
}

const knockFor = 24 * time.Hour

// Knocked keeps that an app called a platform that is off.
func (c *mcpConnectorCtl) Knocked(p provider.ID) {
	c.mu.Lock()
	k, before := c.knocks[p]
	if c.adapters[p] != nil { // on, but stopped from afar (DECISIONS 181): that has words of its own
		c.mu.Unlock()
		return
	}
	now := c.opt.Now()
	news := !k.dismissed && (!before || now.Sub(k.last) >= time.Minute)
	if !before || now.Sub(k.last) >= knockFor {
		k.first = now
	}
	k.last = now
	c.knocks[p] = k
	c.mu.Unlock()
	if news {
		c.changed()
	}
}

// Allow is the person's click on Allow with the word they picked: the page
// that shows it goes on to the platform with a code. Never automatic
// (DECISIONS 008, 283, 310).
func (c *mcpConnectorCtl) Allow(ctx context.Context, id provider.ID, word string) (api.ConnectorSetup, error) {
	p, err := c.platform(id)
	if err != nil {
		return api.ConnectorSetup{}, err
	}
	if c.roster(p.ID) == nil {
		return api.ConnectorSetup{}, provider.Words("Turn " + p.Name + " on first.")
	}
	if err := c.oauth.Allow(p.ID, word); err != nil {
		return api.ConnectorSetup{}, err
	}
	return c.Setup(ctx, p.ID, false, false)
}

// Deny is the person's click on Deny: the platform's waiting pages say so.
func (c *mcpConnectorCtl) Deny(ctx context.Context, id provider.ID) (api.ConnectorSetup, error) {
	p, err := c.platform(id)
	if err != nil {
		return api.ConnectorSetup{}, err
	}
	c.mu.Lock()
	k, off := c.knocks[p.ID]
	if off { // Dismiss, on the line that says an app called while it was off
		k.dismissed = true
		c.knocks[p.ID] = k
	}
	c.mu.Unlock()
	if off {
		c.changed()
	}
	if err := c.oauth.Deny(p.ID); err != nil {
		return api.ConnectorSetup{}, err
	}
	return c.Setup(ctx, p.ID, false, false)
}

// SetDoor picks the public door for every platform: the Semper relay, the
// person's own Funnel, the person's own address, which a new address
// replaces, or Semper's own Cloudflare tunnel. The others close at once,
// and the tunnel stops; an address given before is kept.
func (c *mcpConnectorCtl) SetDoor(ctx context.Context, id provider.ID, door, address string) (api.ConnectorSetup, error) {
	p, err := c.platform(id)
	if err != nil {
		return api.ConnectorSetup{}, err
	}
	switch {
	case door != api.DoorRelay && door != api.DoorFunnel && door != api.DoorAddress && door != api.DoorTunnel:
		return api.ConnectorSetup{}, provider.Words("The door is the Semper relay, your own Funnel, your own address or a Cloudflare tunnel.")
	case door == api.DoorRelay && c.relay == nil:
		return api.ConnectorSetup{}, provider.Words("This Semper cannot use the Semper relay. Use your own Funnel.")
	case door == api.DoorRelay && c.tunnelLeadsNow():
		return api.ConnectorSetup{}, provider.Words("The Semper relay is not live yet, so it cannot carry the door. Semper uses a Cloudflare tunnel until it is.")
	case door == api.DoorTunnel && c.tunnel == nil:
		return api.ConnectorSetup{}, provider.Words("This Semper cannot run a Cloudflare tunnel. Use your own Funnel or your own address.")
	case door == api.DoorAddress:
		if address, err = official.NormalizeAddress(address); err != nil {
			return api.ConnectorSetup{}, provider.Words(official.AddressWords)
		}
	}
	st, err := c.opt.Store.Load()
	if err != nil {
		return api.ConnectorSetup{}, fmt.Errorf("could not read the connector's settings: %w", err)
	}
	st.Door = door
	if door == api.DoorAddress {
		st.Address = address
	}
	if err := c.opt.Store.Save(st); err != nil {
		return api.ConnectorSetup{}, fmt.Errorf("could not save the connector's settings: %w", err)
	}
	c.apply(st)
	if c.tunnel != nil && c.doorMode() != api.DoorTunnel {
		c.tunnel.stop() // Use the Semper relay instead, or another door: the tunnel's address is gone
	}
	c.mu.Lock()
	clear(c.checks) // a check of the other door says nothing of this one
	c.mu.Unlock()
	if door == api.DoorAddress {
		c.log.Info("the public door changed", "door", door, "address", address)
	} else {
		c.log.Info("the public door changed", "door", door)
	}
	c.door.refreshDoor()
	c.changed() // a card that says the tunnel's address changed goes with the tunnel (DECISIONS 287)
	return c.Setup(ctx, p.ID, false, false)
}

// GetCloudflared downloads the pinned cloudflared into the Semper home,
// checked against its pinned SHA-256 (DECISIONS 282), then starts the
// tunnel when it is the door. It returns at once; the setup shows the
// download, then the tunnel.
func (c *mcpConnectorCtl) GetCloudflared(ctx context.Context, id provider.ID) (api.ConnectorSetup, error) {
	p, err := c.platform(id)
	if err != nil {
		return api.ConnectorSetup{}, err
	}
	if c.tunnel == nil {
		return api.ConnectorSetup{}, provider.Words("This Semper does not run a Cloudflare tunnel, so it needs no cloudflared.")
	}
	c.tunnel.getBinary()
	return c.Setup(ctx, p.ID, false, false)
}

// Revoke revokes one connection of a platform, or all of them.
func (c *mcpConnectorCtl) Revoke(ctx context.Context, id provider.ID, grant string) (api.ConnectorSetup, error) {
	p, err := c.platform(id)
	if err != nil {
		return api.ConnectorSetup{}, err
	}
	if grant == "" {
		if err := c.oauth.RevokeAll(ctx, p.ID, oauth.ByPerson); err != nil {
			return api.ConnectorSetup{}, fmt.Errorf("could not revoke %s's connections: %w", p.Name, err)
		}
		return c.Setup(ctx, p.ID, false, false)
	}
	grants, err := c.oauth.Grants(ctx, p.ID)
	if err != nil {
		return api.ConnectorSetup{}, fmt.Errorf("could not read %s's connections: %w", p.Name, err)
	}
	if !slices.ContainsFunc(grants, func(g oauth.Grant) bool { return g.ID == grant }) {
		return api.ConnectorSetup{}, provider.Words("That connection is not one of " + p.Name + "'s, or it was revoked already.")
	}
	if err := c.oauth.Revoke(ctx, grant); err != nil {
		return api.ConnectorSetup{}, fmt.Errorf("could not revoke the connection: %w", err)
	}
	return c.Setup(ctx, p.ID, false, false)
}

// MemMCPConnectorStore keeps the connector in memory: the demo and tests.
type MemMCPConnectorStore struct {
	*events.MemSecrets
	mu    sync.Mutex
	st    MCPConnectorSettings
	relay map[string]string
}

// NewMemMCPConnectorStore returns a store with these settings.
func NewMemMCPConnectorStore(st MCPConnectorSettings) *MemMCPConnectorStore {
	return &MemMCPConnectorStore{MemSecrets: events.NewMemSecrets(), st: st}
}

func (m *MemMCPConnectorStore) Load() (MCPConnectorSettings, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.st
	st.On = slices.Clone(st.On)
	return st, nil
}

func (m *MemMCPConnectorStore) Save(st MCPConnectorSettings) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	st.On = slices.Clone(st.On)
	m.st = st
	return nil
}

func (m *MemMCPConnectorStore) RelaySecret(item string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.relay[item], nil
}

func (m *MemMCPConnectorStore) SetRelaySecret(item, value string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.relay == nil {
		m.relay = map[string]string{}
	}
	if value == "" {
		delete(m.relay, item)
	} else {
		m.relay[item] = value
	}
	return nil
}
