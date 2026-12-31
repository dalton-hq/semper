package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/dalton-hq/semper/internal/api"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/official"
	"github.com/dalton-hq/semper/internal/portholder"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/grokofficial"
	"github.com/dalton-hq/semper/internal/provider/grokofficial/normalize"
	"github.com/dalton-hq/semper/internal/store"
	cftunnel "github.com/dalton-hq/semper/internal/tunnel"
)

// OfficialStore keeps Grok Bot's official mode (DECISIONS 175): choices in
// config.toml, keys in the OS keychain. The CLI implements it; the demo and
// tests keep it in memory.
type OfficialStore interface {
	Load() (OfficialSettings, error)
	Save(OfficialSettings) error
	Key() (string, error)    // "" when none
	SetKey(key string) error // "" forgets it
	WebhookKey(agent string) (string, error)
	SetWebhookKey(agent, key string) error // "" forgets it
}

// OfficialSettings are official mode's choices. Never a key.
type OfficialSettings struct {
	On     bool
	Port   int // 0: official.DefaultPort
	Agents []OfficialAgentSettings
}

// OfficialAgentSettings is one agent the person set up.
type OfficialAgentSettings struct {
	Key        string
	AppID      string
	WebhookURL string
}

// OfficialOptions configures official mode in the daemon.
type OfficialOptions struct {
	Store   OfficialStore
	Version string
	// Demo: a made-up key and server on a free port, and a scripted agent
	// that reports through it. Nothing reaches Grok Bot.
	Demo bool
	// Tailscale answers what `tailscale status --json` says. nil: ask it.
	Tailscale func(ctx context.Context) official.Tailscale
	// Adapter points the webhook sender at a fake routine in tests.
	Adapter grokofficial.Options
	// Listening is called with the MCP port once it listens (the demo's agent).
	Listening func(port int, key string)
	// Connector is the Semper connector for the platforms that sign in with
	// OAuth (DECISIONS 198): Claude Duet, OpenAI dots, Meta Muse and other MCP agents,
	// on the same door. nil: only Grok Bot.
	Connector *MCPConnectorOptions
	// demoAgents are the demo's made-up Grok Bot agents (DECISIONS 405).
	// Only with the demo.
	demoAgents []*demoAgent
}

// officialCtl runs official mode: the adapter as a provider (its roster and
// the way back). It also owns the door: Semper's MCP server on its own port,
// one listener for every platform (DECISIONS 199), open while any
// platform's path answers. It is api.Official.
type officialCtl struct {
	opt OfficialOptions
	rs  *runners
	w   *engine.Writer
	db  *store.DB
	log *slog.Logger
	mcp *mcpConnectorCtl // nil: only Grok Bot

	doorMu sync.Mutex // one door change at a time

	holder portHolder // who has a port that is taken

	mu      sync.Mutex
	key     string
	adapter *grokofficial.Adapter
	run     *doorRun
	port    int
	taken   takenPort // the port, while another program has it
}

// doorRun is the door from open to closed: one server, on its port and on
// its private socket. Either can be missing while the other works, and the
// relay needs neither.
type doorRun struct {
	ctx      context.Context
	stop     context.CancelFunc
	srv      *official.Server
	serving  sync.WaitGroup
	onPort   bool
	onSocket bool
}

// newOfficialCtl returns official mode, with the connector when offered.
func newOfficialCtl(o OfficialOptions, rs *runners, w *engine.Writer, db *store.DB, log *slog.Logger) *officialCtl {
	c := &officialCtl{opt: o, rs: rs, w: w, db: db, log: log, holder: portholder.Of}
	if o.Connector != nil && o.Connector.Store != nil {
		c.mcp = newMCPConnectorCtl(*o.Connector, c)
	}
	return c
}

func (c *officialCtl) currentKey() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.key
}

// start brings official mode and the connector's platforms up when the
// person turned them on before.
func (c *officialCtl) start(ctx context.Context) error {
	st, err := c.opt.Store.Load()
	if err != nil {
		return fmt.Errorf("read official mode's settings: %w", err)
	}
	c.mu.Lock()
	c.port = c.settingsPort(st)
	c.mu.Unlock()
	var errs []error
	if c.mcp != nil {
		if err := c.mcp.start(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if !st.On {
		return errors.Join(errs...)
	}
	key, err := c.opt.Store.Key()
	if err != nil {
		c.log.Warn("official mode is on but its key could not be read", "err", err)
		return errors.Join(errs...)
	}
	if key == "" {
		return errors.Join(errs...)
	}
	if c.opt.Demo {
		for _, a := range c.opt.demoAgents {
			if err := a.recordNight(ctx, c.w, time.Now()); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(append(errs, c.up(ctx, st, key))...)
}

// settingsPort is the door's port: the one set, else the default; the demo
// takes a free one.
func (c *officialCtl) settingsPort(st OfficialSettings) int {
	if st.Port == 0 && !c.opt.Demo {
		return official.DefaultPort
	}
	return st.Port
}

// up starts the adapter and the MCP server. Called with official mode off.
func (c *officialCtl) up(ctx context.Context, st OfficialSettings, key string) error {
	known, err := engine.BotIDs(ctx, c.db.Reader(), grokofficial.ID)
	if err != nil {
		return fmt.Errorf("read official agents: %w", err)
	}
	var agents []grokofficial.Agent
	for _, a := range st.Agents {
		ag := grokofficial.Agent{Key: a.Key, AppID: a.AppID}
		if a.WebhookURL != "" {
			hk, err := c.opt.Store.WebhookKey(a.Key)
			if err != nil || hk == "" {
				c.log.Warn("an agent's webhook key could not be read: its words wait in Semper", "agent", a.Key, "err", err)
			} else {
				ag.WebhookURL, ag.WebhookKey = a.WebhookURL, hk
			}
		}
		agents = append(agents, ag)
	}
	ao := c.opt.Adapter
	ao.Version = c.opt.Version
	question := questions(c.db.Reader())
	ao.Asked = func(ctx context.Context, agent, ask string) (normalize.Call, bool, error) {
		q, ok, err := question(ctx, grokofficial.ID, agent, ask)
		return q.Call, ok, err
	}
	adapter, err := grokofficial.New(agents, known, ao)
	if err != nil {
		return err
	}
	c.mu.Lock()
	if c.run == nil { // a running door keeps its port
		c.port = c.settingsPort(st)
	}
	c.key, c.adapter = key, adapter
	port := c.port
	c.mu.Unlock()
	// The remote switch (DECISIONS 181) stops official mode whole: the
	// adapter refuses every send and /mcp closes. With no other platform on,
	// the MCP server stops listening until a later release drops the line.
	adapter.OnStopped(func(why string) {
		if why != "" {
			c.log.Warn("official mode is switched off: its path on the door is closed", "why", why)
		} else {
			c.log.Info("official mode is no longer switched off: its path on the door answers again")
		}
		c.refreshDoor()
	})
	if err := c.rs.start(ctx, ProviderSpec{Provider: adapter, CredentialSource: "keychain", Address: "127.0.0.1:" + strconv.Itoa(port)}); err != nil {
		return err
	}
	c.refreshDoor()
	return nil
}

// address is where a platform's path is on this computer, for Settings.
func (c *officialCtl) address(path string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return "127.0.0.1:" + strconv.Itoa(c.port) + path
}

// doorState is the door's port, who else has it (the zero value for no one),
// and its server while it is open.
func (c *officialCtl) doorState() (int, takenPort, *official.Server) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.run == nil {
		return c.port, c.taken, nil
	}
	return c.port, c.taken, c.run.srv
}

// tunnelDoor is where Semper's own tunnel leads: the door's private socket,
// or its port where the socket cannot be. ok is false while neither is
// Semper's: a port somebody else has is no door.
func (c *officialCtl) tunnelDoor() (d cftunnel.Door, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.run == nil {
		return d, false
	}
	d.Port = c.port
	if c.run.onSocket {
		d.Socket = c.socketPath()
	}
	return d, c.run.onSocket || c.run.onPort
}

// socketPath is the door's private socket in the Semper home, "" for none.
func (c *officialCtl) socketPath() string {
	if c.mcp == nil || c.mcp.tunnel == nil || c.mcp.tunnel.opt.Home == "" {
		return ""
	}
	return cftunnel.DoorFor(runtime.GOOS, c.mcp.tunnel.opt.Home, 0).Socket
}

// grokRoster is official mode's adapter while /mcp answers, else nil.
func (c *officialCtl) grokRoster() *grokofficial.Adapter {
	c.mu.Lock()
	a := c.adapter
	c.mu.Unlock()
	if a == nil || a.StoppedWhy() != "" {
		return nil
	}
	return a
}

// roster is a platform's roster while its path answers, else nil: the path
// then answers 404.
func (c *officialCtl) roster(p provider.ID) official.Roster {
	if p == grokofficial.ID {
		if a := c.grokRoster(); a != nil {
			return a
		}
		return nil
	}
	if c.mcp == nil {
		return nil
	}
	if a := c.mcp.roster(p); a != nil {
		return a
	}
	return nil
}

// refreshDoor opens the door while any platform's path answers and closes
// it when none does.
func (c *officialCtl) refreshDoor() {
	c.doorMu.Lock()
	defer c.doorMu.Unlock()
	if c.grokRoster() != nil || (c.mcp != nil && c.mcp.anyOpen()) {
		c.serve()
	} else {
		c.stopServer()
	}
	// The relay carries the same door while a connector platform is on
	// (DECISIONS 230). Grok Bot's official mode alone never opens it: its
	// /mcp stays on the person's tailnet.
	if c.mcp != nil && c.mcp.relay != nil && !c.opt.Demo {
		_, _, srv := c.doorState()
		if !c.mcp.anyOpen() {
			srv = nil
		}
		c.mcp.relay.sync(srv)
	}
	// Semper's own tunnel likewise (DECISIONS 282). It never stops here:
	// only the person's Turn off or another door stops it.
	if c.mcp != nil && c.mcp.tunnel != nil {
		_, _, srv := c.doorState()
		if !c.mcp.anyOpen() {
			srv = nil
		}
		c.mcp.tunnel.sync(srv)
	}
}

// serve opens the door unless it is open, and listens where it does not
// listen yet: a port that was taken is tried again. Called by refreshDoor
// only.
func (c *officialCtl) serve() {
	c.mu.Lock()
	r, port, key := c.run, c.port, c.key
	c.mu.Unlock()
	if r == nil {
		r = &doorRun{srv: c.newServer()}
		r.ctx, r.stop = context.WithCancel(c.rs.ctx)
		c.mu.Lock()
		c.run = r
		c.mu.Unlock()
	}
	if path := c.socketPath(); path != "" && !r.onSocket {
		if ln, err := listenSocket(path); err != nil {
			c.log.Warn("the door has no private socket: Semper's own tunnel leads to its port instead", "err", err)
		} else {
			c.mu.Lock()
			r.onSocket = true
			c.mu.Unlock()
			c.serveOn(r, ln)
		}
	}
	if r.onPort {
		return
	}
	four, six, sixErr, err := listenLocal(port)
	var taken takenPort
	if err != nil {
		taken = c.holder.whoHas(r.ctx, port, err)
		four, six, sixErr, err = listenLocal(port) // it may have ended meanwhile
	}
	if err != nil {
		c.mu.Lock()
		c.taken = taken
		c.mu.Unlock()
		c.log.Warn("the door could not listen", "port", port, "err", err, "who", taken.who(), "another_user", taken.other())
		return
	}
	port = four.Addr().(*net.TCPAddr).Port
	c.mu.Lock()
	c.port, c.taken, r.onPort = port, takenPort{}, true
	c.mu.Unlock()
	c.serveOn(r, four)
	if six != nil {
		c.serveOn(r, six)
	} else if errors.Is(sixErr, syscall.EADDRINUSE) {
		c.log.Warn("another program listens on ::1 at the door's port: a tunnel of yours that leads to localhost may reach it, so point it at 127.0.0.1", "port", port)
	}
	c.log.Info("the door: Semper's MCP server listens", "address", four.Addr().String())
	if c.opt.Listening != nil {
		c.opt.Listening(port, key)
	}
}

// serveOn serves the door on one listener until the door closes.
func (c *officialCtl) serveOn(r *doorRun, ln net.Listener) {
	r.serving.Add(1)
	c.rs.wg.Add(1)
	go func() {
		defer c.rs.wg.Done()
		defer r.serving.Done()
		if err := r.srv.Serve(r.ctx, ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			c.log.Warn("official mode's MCP server stopped", "address", ln.Addr().String(), "err", err)
		}
	}()
}

// newServer is the door's server, before it listens anywhere.
func (c *officialCtl) newServer() *official.Server {
	reader := c.db.Reader()
	o := official.Options{
		Recorder: c.w, Roster: c.roster, Key: c.currentKey, Logger: c.log.With("server", "mcp"), Version: c.opt.Version,
		Chats: officialChats{api.Steady(reader)},
		Message: func(ctx context.Context, p provider.ID, agent, entryID string) (string, bool) {
			m, ok, err := engine.MessageByEntry(ctx, api.Steady(reader), p, agent, entryID)
			return m.Text, ok && err == nil
		},
		Question: questions(reader),
		OnNewAgent: func(p provider.ID, _ string) {
			if r, ok := c.rs.get(p); ok {
				r.poller.RefreshRoster()
			}
		},
	}
	if m := c.mcp; m != nil {
		o.Tokens, o.OAuth, o.Events, o.Public, o.Log = m.oauth, m.oauth, m.dots, m.publicBase, m.connlog
		o.OnPickup, o.Knocked = m.pickedUp, m.Knocked
	}
	return official.New(o)
}

// officialChats reads an agent's chats for the door (DECISIONS 334).
type officialChats struct{ q engine.Queryer }

func (c officialChats) Chat(ctx context.Context, p provider.ID, agent, id string) (engine.ChatRow, bool, error) {
	return engine.ChatByID(ctx, c.q, p, agent, id)
}

func (c officialChats) Job(ctx context.Context, p provider.ID, agent, name string) (engine.ChatRow, bool, error) {
	return engine.JobByTitle(ctx, c.q, p, agent, name)
}

func (c officialChats) Waiting(ctx context.Context, p provider.ID, agent string) ([]engine.Waiting, error) {
	return engine.WaitingChats(ctx, c.q, p, agent)
}

func (c officialChats) Newest(ctx context.Context, p provider.ID, agent string) (string, time.Time, bool, error) {
	return engine.NewestHeld(ctx, c.q, p, agent)
}

// stopServer closes the door everywhere it listens and waits for it. The
// adapters keep running, so the status can say why. Called by refreshDoor
// only.
func (c *officialCtl) stopServer() {
	c.mu.Lock()
	r := c.run
	c.run, c.taken = nil, takenPort{}
	c.mu.Unlock()
	if r != nil {
		r.stop()
		r.serving.Wait()
	}
}

// sayWhatStaysOn says, as Semper quits, what the person runs that still
// leads to the door's port: Semper cannot turn it off, and while Semper is
// closed another user of this computer could listen there (DECISIONS 374).
func (c *officialCtl) sayWhatStaysOn() {
	if c.opt.Demo {
		return
	}
	port, _, srv := c.doorState()
	if srv == nil {
		return
	}
	said := func(what, off string) {
		c.log.Info(what+" still leads to port "+strconv.Itoa(port)+" on this computer while Semper is closed. If other people use this computer, turn it off until Semper runs again: "+off, "port", port)
	}
	if c.mcp != nil && c.mcp.anyOpen() {
		switch c.mcp.doorMode() {
		case api.DoorFunnel:
			said("your Funnel", official.FunnelOffCommand)
		case api.DoorAddress:
			said("your own address", "stop the tunnel you run")
		}
	}
	if c.grokRoster() != nil {
		said("what serves Semper on your tailnet", official.ServeOffCommand)
	}
}

// down closes /mcp and stops the adapter. The door stays open while another
// platform's path answers.
func (c *officialCtl) down() {
	c.mu.Lock()
	c.adapter, c.key = nil, ""
	c.mu.Unlock()
	c.refreshDoor()
	c.rs.stop(grokofficial.ID)
}

func (c *officialCtl) running() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.adapter != nil
}

// Setup says what Settings shows.
func (c *officialCtl) Setup(ctx context.Context, checkTailscale bool) (api.OfficialSetup, error) {
	st, err := c.opt.Store.Load()
	if err != nil {
		return api.OfficialSetup{}, fmt.Errorf("could not read official mode's settings: %w", err)
	}
	key, err := c.opt.Store.Key()
	if err != nil {
		c.log.Warn("could not read official mode's key", "err", err)
	}
	c.mu.Lock()
	port, on, open := c.port, c.adapter != nil, c.run != nil
	listenErr := c.taken.doorWords("Turn off what serves it on your tailnet now: run "+official.ServeOffCommand+".", "make a new key")
	c.mu.Unlock()
	if !open {
		port = c.settingsPort(st)
	}
	out := api.OfficialSetup{Available: true, On: on, Port: port, ListenError: listenErr, HasKey: key != "", Demo: c.opt.Demo,
		ServeCommand: official.ServeCommand(port), SkillMarkdown: official.Skill()}
	if checkTailscale {
		t := c.tailscale(ctx)
		out.Tailscale = &api.OfficialTailscale{Installed: t.Installed, LoggedIn: t.LoggedIn, DNSName: t.DNSName, Problem: t.Problem}
		out.ConnectorURL = t.ConnectorURL()
	}
	out.Agents, err = c.agents(ctx, st)
	return out, err
}

func (c *officialCtl) tailscale(ctx context.Context) official.Tailscale {
	switch {
	case c.opt.Tailscale != nil:
		return c.opt.Tailscale(ctx)
	case c.opt.Demo:
		return official.Tailscale{Installed: true, LoggedIn: true, DNSName: "demo-mac.tail0000.ts.net"}
	}
	return official.DetectTailscale(ctx, "", official.ExecRunner)
}

// agents is every agent official mode knows: the ones set up, and the ones
// that reported, by key.
func (c *officialCtl) agents(ctx context.Context, st OfficialSettings) ([]api.OfficialAgent, error) {
	keys, err := engine.BotIDs(ctx, api.Steady(c.db.Reader()), grokofficial.ID)
	if err != nil {
		return nil, fmt.Errorf("could not read official mode's agents: %w", err)
	}
	byKey := map[string]OfficialAgentSettings{}
	for _, a := range st.Agents {
		byKey[a.Key] = a
		if !slices.Contains(keys, a.Key) {
			keys = append(keys, a.Key)
		}
	}
	slices.Sort(keys)
	out := make([]api.OfficialAgent, 0, len(keys))
	for _, k := range keys {
		a := byKey[k]
		out = append(out, api.OfficialAgent{Key: k, AppBotID: a.AppID, WebhookURL: a.WebhookURL, HasWebhook: a.WebhookURL != "",
			AgentLine: official.AgentLine(k), RoutineMessage: official.RoutineMessage(k)})
	}
	return out, nil
}

// TurnOn makes a key when there is none, or when asked, and starts.
func (c *officialCtl) TurnOn(ctx context.Context, newKey bool) (api.OfficialSetup, string, error) {
	st, err := c.opt.Store.Load()
	if err != nil {
		return api.OfficialSetup{}, "", fmt.Errorf("could not read official mode's settings: %w", err)
	}
	key, err := c.opt.Store.Key()
	if err != nil {
		return api.OfficialSetup{}, "", fmt.Errorf("could not read official mode's key from the keychain: %w", err)
	}
	made := ""
	if key == "" || newKey {
		if key, err = official.NewKey(); err != nil {
			return api.OfficialSetup{}, "", err
		}
		if err := c.opt.Store.SetKey(key); err != nil {
			return api.OfficialSetup{}, "", fmt.Errorf("could not keep official mode's key in the keychain: %w", err)
		}
		made = key
	}
	if !st.On {
		st.On = true
		if err := c.opt.Store.Save(st); err != nil {
			return api.OfficialSetup{}, "", fmt.Errorf("could not save official mode's settings: %w", err)
		}
	}
	if c.running() {
		c.mu.Lock()
		c.key = key // a new key works at once; the old one stops
		c.mu.Unlock()
	} else if err := c.up(ctx, st, key); err != nil {
		return api.OfficialSetup{}, "", err
	}
	setup, err := c.Setup(ctx, false)
	return setup, made, err
}

// TurnOff stops official mode and forgets the key. Agents and history stay.
func (c *officialCtl) TurnOff(ctx context.Context) (api.OfficialSetup, error) {
	c.down()
	if err := c.opt.Store.SetKey(""); err != nil {
		return api.OfficialSetup{}, fmt.Errorf("could not forget official mode's key: %w", err)
	}
	st, err := c.opt.Store.Load()
	if err == nil {
		st.On = false
		err = c.opt.Store.Save(st)
	}
	if err != nil {
		return api.OfficialSetup{}, fmt.Errorf("could not save official mode's settings: %w", err)
	}
	return c.Setup(ctx, false)
}

// SetAgent sets up one agent's share link and webhook routine.
func (c *officialCtl) SetAgent(ctx context.Context, ch api.OfficialAgentChange) (api.OfficialSetup, error) {
	st, err := c.opt.Store.Load()
	if err != nil {
		return api.OfficialSetup{}, fmt.Errorf("could not read official mode's settings: %w", err)
	}
	i := slices.IndexFunc(st.Agents, func(a OfficialAgentSettings) bool { return a.Key == ch.Key })
	if i < 0 {
		if len(st.Agents) >= grokofficial.MaxAgents {
			return api.OfficialSetup{}, provider.Words(fmt.Sprintf("Semper keeps at most %d agents in official mode.", grokofficial.MaxAgents))
		}
		st.Agents = append(st.Agents, OfficialAgentSettings{Key: ch.Key})
		i = len(st.Agents) - 1
	}
	a := &st.Agents[i]
	switch ch.ShareLink {
	case "":
	case api.ClearShareLink:
		a.AppID = ""
	default:
		a.AppID = ch.ShareLink
	}
	hookKey := ""
	switch {
	case ch.RemoveWebhook:
		a.WebhookURL = ""
		if err := c.opt.Store.SetWebhookKey(a.Key, ""); err != nil {
			return api.OfficialSetup{}, fmt.Errorf("could not forget the routine's key: %w", err)
		}
	case ch.WebhookURL != "":
		// Checked in full before anything is kept.
		if _, err := grokofficial.New([]grokofficial.Agent{{Key: a.Key, WebhookURL: ch.WebhookURL, WebhookKey: ch.WebhookKey}}, nil, c.opt.Adapter); err != nil {
			return api.OfficialSetup{}, err
		}
		if err := c.opt.Store.SetWebhookKey(a.Key, ch.WebhookKey); err != nil {
			return api.OfficialSetup{}, fmt.Errorf("could not keep the routine's key in the keychain: %w", err)
		}
		a.WebhookURL, hookKey = ch.WebhookURL, ch.WebhookKey
	case a.WebhookURL != "":
		if hookKey, err = c.opt.Store.WebhookKey(a.Key); err != nil {
			c.log.Warn("an agent's webhook key could not be read", "agent", a.Key, "err", err)
		}
	}
	if err := c.opt.Store.Save(st); err != nil {
		return api.OfficialSetup{}, fmt.Errorf("could not save official mode's settings: %w", err)
	}
	c.mu.Lock()
	adapter := c.adapter
	c.mu.Unlock()
	if adapter != nil {
		ag := grokofficial.Agent{Key: a.Key, AppID: a.AppID}
		if a.WebhookURL != "" && hookKey != "" {
			ag.WebhookURL, ag.WebhookKey = a.WebhookURL, hookKey
		}
		if err := adapter.SetAgent(ag); err != nil {
			return api.OfficialSetup{}, err
		}
		if r, ok := c.rs.get(grokofficial.ID); ok {
			r.poller.RefreshRoster()
		}
	}
	return c.Setup(ctx, false)
}

// MemOfficialStore keeps official mode in memory: the demo and tests.
type MemOfficialStore struct {
	mu       sync.Mutex
	settings OfficialSettings
	key      string
	hooks    map[string]string
}

// NewMemOfficialStore returns a store with these settings and key.
func NewMemOfficialStore(st OfficialSettings, key string) *MemOfficialStore {
	return &MemOfficialStore{settings: st, key: key, hooks: map[string]string{}}
}

func (m *MemOfficialStore) Load() (OfficialSettings, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.settings
	st.Agents = slices.Clone(st.Agents)
	return st, nil
}

func (m *MemOfficialStore) Save(st OfficialSettings) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	st.Agents = slices.Clone(st.Agents)
	m.settings = st
	return nil
}

func (m *MemOfficialStore) Key() (string, error) { m.mu.Lock(); defer m.mu.Unlock(); return m.key, nil }

func (m *MemOfficialStore) SetKey(k string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.key = k
	return nil
}

func (m *MemOfficialStore) WebhookKey(agent string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.hooks[agent], nil
}

func (m *MemOfficialStore) SetWebhookKey(agent, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if key == "" {
		delete(m.hooks, agent)
	} else {
		m.hooks[agent] = key
	}
	return nil
}
