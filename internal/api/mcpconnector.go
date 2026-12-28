package api

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/official"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/connector"
)

// MCPConnector is the Semper connector for the platforms that sign in with
// OAuth (DECISIONS 198 to 203): Claude Duet, OpenAI dots, Meta Muse, Rakazo and any other MCP
// agent. Each call names one platform by its provider. Errors are shown to
// the person, so they say what happened in plain words.
type MCPConnector interface {
	// Setup says what a platform's setup sheet shows. checkFunnel asks
	// `tailscale funnel status --json`, which only reads; checkDoor calls the
	// connector's own public address once.
	Setup(ctx context.Context, p provider.ID, checkFunnel, checkDoor bool) (ConnectorSetup, error)
	TurnOn(ctx context.Context, p provider.ID) (ConnectorSetup, error)
	// TurnOff closes the platform's path and revokes its connections.
	TurnOff(ctx context.Context, p provider.ID) (ConnectorSetup, error)
	// Requests are the waiting requests to connect, oldest first (DECISIONS
	// 283). WatchRequests signals after each change to them or to a
	// platform's connections, until ctx ends.
	Requests(ctx context.Context) []ConnectorRequest
	// RanOut are the platforms whose last request ran out before the person
	// allowed it (DECISIONS 330). WatchRequests signals when they change
	// too. Deny is also the person's click on Dismiss.
	RanOut(ctx context.Context) []ConnectorRanOut
	WatchRequests(ctx context.Context) <-chan struct{}
	// AddressChanges are the cards that say a platform's address changed
	// while it has a connection (DECISIONS 287), one per platform.
	// WatchRequests signals when they change too. DismissAddressChange is
	// the person's click on Dismiss: that card goes, for that change only.
	AddressChanges(ctx context.Context) []ConnectorAddressChange
	DismissAddressChange(ctx context.Context, p provider.ID, id string) error
	// Reach says, for each platform that is on, whether its agents can
	// reach Semper now (DECISIONS 301): what Semper knows stops them, and
	// when one of its connections last made a call. WatchRequests signals
	// when it changes too.
	Reach(ctx context.Context) []ConnectorReach
	// Allow is the person's click on Allow with the word they picked, the one
	// their page shows; Deny their click on Deny. A refusal is the person's
	// words.
	Allow(ctx context.Context, p provider.ID, word string) (ConnectorSetup, error)
	Deny(ctx context.Context, p provider.ID) (ConnectorSetup, error)
	// Revoke revokes one connection, or every one of the platform's when id
	// is "".
	Revoke(ctx context.Context, p provider.ID, id string) (ConnectorSetup, error)
	// SetDoor picks how every platform reaches the door: DoorRelay,
	// DoorFunnel or DoorAddress, with the address written as
	// official.NormalizeAddress writes it. p is the platform whose setup to
	// answer with.
	SetDoor(ctx context.Context, p provider.ID, door, address string) (ConnectorSetup, error)
	// GetCloudflared starts downloading the pinned cloudflared for Semper's
	// own tunnel (DECISIONS 282) and answers at once; the setup says how it
	// went.
	GetCloudflared(ctx context.Context, p provider.ID) (ConnectorSetup, error)
}

// The public doors (DECISIONS 228, 230, 281, 282): the Semper relay, the
// default once it is live; the person's own Tailscale Funnel; an https
// address the person gives, such as a tunnel they run, for testing; or a
// Cloudflare quick tunnel Semper runs itself, the default while the relay
// has no domain.
const (
	DoorRelay   = "relay"
	DoorFunnel  = "funnel"
	DoorAddress = "address"
	DoorTunnel  = "tunnel"
)

// Semper's tunnel's states, for the setup sheet and the rows (DECISIONS 282).
const (
	TunnelOff         = "off"
	TunnelMissing     = "missing"
	TunnelDownloading = "downloading"
	TunnelBusy        = "busy"
	TunnelStarting    = "starting"
	TunnelReady       = "ready"
	TunnelChanged     = "changed"
	// TunnelReconnecting: cloudflared runs with its address, but holds no
	// connection to Cloudflare (DECISIONS 285).
	TunnelReconnecting = "reconnecting"
	TunnelDegraded     = "degraded"
)

// The relay's states, for the setup sheet and the rows.
const (
	RelayOff        = "off"
	RelayConnecting = "connecting"
	RelayReady      = "ready"
	RelayDegraded   = "degraded"
)

// ConnectorSetup is what a platform's setup sheet shows. Never a token.
type ConnectorSetup struct {
	Provider         provider.ID
	Available        bool
	WhyNot           string
	On               bool
	Port             int
	ListenError      string
	ConnectorURL     string
	Funnel           *ConnectorFunnel
	Door             *ConnectorDoorCheck
	Connections      []ConnectorConnection
	Instructions     string
	Agents           []ConnectorAgent
	Demo             bool
	FunnelCommand    string
	FunnelOffCommand string
	// PublicDoor is DoorRelay, DoorFunnel, DoorAddress or DoorTunnel; Relay
	// is set while it is DoorRelay. Address is the person's own address,
	// kept while another door is picked. Tunnel is set while this Semper can
	// run its own tunnel.
	PublicDoor string
	Relay      *ConnectorRelay
	Address    string
	Tunnel     *ConnectorTunnel
	// Log is the platform's connection log, newest first (DECISIONS 299),
	// with the door's own refusals among it. LastReachedAt is when any of
	// its connections last made a call Semper took: past evidence only.
	Log           []ConnectorLogEntry
	LastReachedAt time.Time
	// Stop is where the way from the platform to Semper stops now, or nil
	// (DECISIONS 388).
	Stop *ConnectorStop
}

// ConnectorStop is the first thing between a platform and Semper that is not
// done, and what to do about it.
type ConnectorStop struct{ At, Words string }

// ConnectorLogEntry is one line of a platform's connection log (DECISIONS
// 299). Never a token, a code or a match word.
type ConnectorLogEntry struct {
	ID                                           int64
	Kind, Outcome, Words, ClientName, Host, From string
	Agent, Tool                                  string
	At, LastAt                                   time.Time
	Count                                        int
	Door                                         bool // the door's own line: a path no platform has
}

// Why a platform's agents cannot reach Semper now (DECISIONS 301).
const (
	// ReachAddressChanged: Semper's address changed and the platform has
	// not used the new one.
	ReachAddressChanged = "address_changed"
	// ReachNoConnection: the platform has no live connection.
	ReachNoConnection = "no_connection"
	// ReachDoorClosed: Semper's own public address does not answer now.
	ReachDoorClosed = "door_closed"
)

// ConnectorReach is whether one platform's agents can reach Semper now
// (DECISIONS 301). Blocked is one of the Reach reasons, or "" when nothing
// Semper knows of stops them. LastReachedAt is past evidence, never proof
// of now: a time before AddressChangedAt was on the old address.
type ConnectorReach struct {
	Provider                        provider.ID
	Blocked                         string
	LastReachedAt, AddressChangedAt time.Time
	AsksToConnect                   bool
}

// ConnectorTunnel is Semper's own tunnel for one platform's setup: State is
// one of the Tunnel states, RetryAt when Semper tries again while busy or
// degraded, and Leads whether it is the default door.
type ConnectorTunnel struct {
	State, Words, Host string
	RetryAt            time.Time
	Binary             string
	Leads              bool
	// ChangedAt is when the address changed, while State is TunnelChanged.
	ChangedAt time.Time
}

// ConnectorAddressChange is a card that says a platform's address changed
// while it has a connection (DECISIONS 287): URL is the connector's full new
// address, Previous the host the platform still has.
type ConnectorAddressChange struct {
	ID            string
	Provider      provider.ID
	URL, Previous string
	ChangedAt     time.Time
}

// ConnectorRequest is a platform asking to connect, as the app shows it
// (DECISIONS 283). Never the id a page waits with, and never which word is a
// page's (DECISIONS 310).
type ConnectorRequest struct {
	ID                   string
	Provider             provider.ID
	RedirectHosts        []string
	Local                bool
	Words                []string
	CreatedAt, ExpiresAt time.Time
}

// ConnectorRanOut is a platform's last request to connect that ended before
// the person allowed it (DECISIONS 330), or, with Off, that an app called it
// while it is off (DECISIONS 358).
type ConnectorRanOut struct {
	ID       string
	Provider provider.ID
	At       time.Time
	Off      bool
}

// ConnectorRelay is the Semper relay's state for this computer.
type ConnectorRelay struct {
	State, Words string
	Host, Domain string
}

// ConnectorFunnel is what `tailscale funnel status --json` said.
type ConnectorFunnel struct {
	Installed, LoggedIn, Public bool
	DNSName, Problem            string
}

// ConnectorDoorCheck is how the last door check ended.
type ConnectorDoorCheck struct {
	OK    bool
	Words string
	At    time.Time
}

// ConnectorConnection is one connection the person approved.
// UnusedSinceChange: Semper's address changed, this connection was not made
// or used since, and a newer one of the platform's is (DECISIONS 299). The
// person removes it in the platform and revokes it here; Semper never does.
type ConnectorConnection struct {
	ID, ClientName, RedirectHost string
	CreatedAt, LastUsedAt        time.Time
	UnusedSinceChange            bool
}

// ConnectorAgent is one agent that reported through a platform.
type ConnectorAgent struct {
	Key         string
	Subscribed  bool
	WakeProblem string
}

func (s *Service) mcpConnector(name string) (MCPConnector, connector.Platform, error) {
	if s.opt.MCPConnector == nil {
		return nil, connector.Platform{}, refuse(connect.CodeUnavailable, "This Semper cannot run the Semper connector while it runs.")
	}
	p, ok := connector.ByID(provider.ID(name))
	if !ok || p.Auth != connector.AuthOAuth {
		return nil, connector.Platform{}, connect.NewError(connect.CodeInvalidArgument, errors.New("pick Claude Duet, OpenAI dots, Meta Muse, Rakazo or another MCP agent"))
	}
	return s.opt.MCPConnector, p, nil
}

func (s *Service) connectorAnswer(p connector.Platform, st ConnectorSetup, err error, what string) (*semperv1.ConnectorSetup, error) {
	if err != nil {
		s.opt.Logger.Warn("a connector call failed", "provider", p.ID, "what", what, "err", err)
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	}
	return toConnectorSetup(p, st), nil
}

// GetConnectorSetup says what one platform's setup sheet shows.
func (s *Service) GetConnectorSetup(ctx context.Context, req *connect.Request[semperv1.GetConnectorSetupRequest]) (*connect.Response[semperv1.GetConnectorSetupResponse], error) {
	c, p, err := s.mcpConnector(req.Msg.Provider)
	if err != nil {
		return nil, err
	}
	st, err := c.Setup(ctx, p.ID, req.Msg.CheckFunnel, req.Msg.CheckDoor)
	out, err := s.connectorAnswer(p, st, err, "read the setup")
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&semperv1.GetConnectorSetupResponse{Setup: out}), nil
}

// TurnOnConnector turns a platform on.
func (s *Service) TurnOnConnector(ctx context.Context, req *connect.Request[semperv1.TurnOnConnectorRequest]) (*connect.Response[semperv1.TurnOnConnectorResponse], error) {
	c, p, err := s.mcpConnector(req.Msg.Provider)
	if err != nil {
		return nil, err
	}
	st, err := c.TurnOn(ctx, p.ID)
	out, err := s.connectorAnswer(p, st, err, "turn on")
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&semperv1.TurnOnConnectorResponse{Setup: out}), nil
}

// TurnOffConnector turns a platform off and revokes its connections.
func (s *Service) TurnOffConnector(ctx context.Context, req *connect.Request[semperv1.TurnOffConnectorRequest]) (*connect.Response[semperv1.TurnOffConnectorResponse], error) {
	c, p, err := s.mcpConnector(req.Msg.Provider)
	if err != nil {
		return nil, err
	}
	st, err := c.TurnOff(ctx, p.ID)
	out, err := s.connectorAnswer(p, st, err, "turn off")
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&semperv1.TurnOffConnectorResponse{Setup: out}), nil
}

// ListConnectionRequests lists the waiting requests to connect.
func (s *Service) ListConnectionRequests(ctx context.Context, _ *connect.Request[semperv1.ListConnectionRequestsRequest]) (*connect.Response[semperv1.ListConnectionRequestsResponse], error) {
	if err := localOnly(ctx); err != nil {
		return nil, err
	}
	c := s.opt.MCPConnector
	if c == nil {
		return connect.NewResponse(&semperv1.ListConnectionRequestsResponse{Requests: []*semperv1.ConnectionRequest{},
			AddressChanges: []*semperv1.ConnectorAddressChange{}, Reach: []*semperv1.ConnectorReach{}, Expired: []*semperv1.ExpiredConnectionRequest{}}), nil
	}
	return connect.NewResponse(&semperv1.ListConnectionRequestsResponse{Requests: toConnectionRequests(c.Requests(ctx)),
		AddressChanges: toAddressChanges(c.AddressChanges(ctx)), Reach: toReach(c.Reach(ctx)), Expired: toRanOut(c.RanOut(ctx))}), nil
}

// WatchConnectionRequests sends the waiting requests at once, then again
// after each change, with a heartbeat while nothing changes.
func (s *Service) WatchConnectionRequests(ctx context.Context, _ *connect.Request[semperv1.WatchConnectionRequestsRequest], stream *connect.ServerStream[semperv1.WatchConnectionRequestsResponse]) error {
	if err := localOnly(ctx); err != nil {
		return err
	}
	c := s.opt.MCPConnector
	if c == nil {
		return refuse(connect.CodeUnavailable, "This Semper cannot run the Semper connector while it runs.")
	}
	changes := c.WatchRequests(ctx)
	beat := time.NewTicker(s.opt.Heartbeat)
	defer beat.Stop()
	for {
		if err := stream.Send(&semperv1.WatchConnectionRequestsResponse{Requests: toConnectionRequests(c.Requests(ctx)),
			AddressChanges: toAddressChanges(c.AddressChanges(ctx)), Reach: toReach(c.Reach(ctx)), Expired: toRanOut(c.RanOut(ctx))}); err != nil {
			return err
		}
	wait:
		for {
			select {
			case <-ctx.Done():
				return nil
			case <-changes:
				break wait
			case <-beat.C:
				if err := stream.Send(&semperv1.WatchConnectionRequestsResponse{Heartbeat: true}); err != nil {
					return err
				}
			}
		}
	}
}

// AllowConnection is the person's click on Allow. Nothing else allows a
// request (DECISIONS 008, 283).
func (s *Service) AllowConnection(ctx context.Context, req *connect.Request[semperv1.AllowConnectionRequest]) (*connect.Response[semperv1.AllowConnectionResponse], error) {
	if err := localOnly(ctx); err != nil {
		return nil, err
	}
	c, p, err := s.mcpConnector(req.Msg.Provider)
	if err != nil {
		return nil, err
	}
	st, err := c.Allow(ctx, p.ID, req.Msg.Match)
	out, err := s.connectorAnswer(p, st, err, "allow a connection")
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&semperv1.AllowConnectionResponse{Setup: out}), nil
}

// DenyConnection is the person's click on Deny.
func (s *Service) DenyConnection(ctx context.Context, req *connect.Request[semperv1.DenyConnectionRequest]) (*connect.Response[semperv1.DenyConnectionResponse], error) {
	if err := localOnly(ctx); err != nil {
		return nil, err
	}
	c, p, err := s.mcpConnector(req.Msg.Provider)
	if err != nil {
		return nil, err
	}
	st, err := c.Deny(ctx, p.ID)
	out, err := s.connectorAnswer(p, st, err, "deny a connection")
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&semperv1.DenyConnectionResponse{Setup: out}), nil
}

// DismissAddressChange is the person's click on Dismiss on a card that says
// a platform's address changed (DECISIONS 287).
func (s *Service) DismissAddressChange(ctx context.Context, req *connect.Request[semperv1.DismissAddressChangeRequest]) (*connect.Response[semperv1.DismissAddressChangeResponse], error) {
	if err := localOnly(ctx); err != nil {
		return nil, err
	}
	c, p, err := s.mcpConnector(req.Msg.Provider)
	if err != nil {
		return nil, err
	}
	if err := c.DismissAddressChange(ctx, p.ID, req.Msg.Id); err != nil {
		s.opt.Logger.Warn("a connector call failed", "provider", p.ID, "what", "dismiss an address card", "err", err)
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	}
	return connect.NewResponse(&semperv1.DismissAddressChangeResponse{}), nil
}

func toAddressChanges(as []ConnectorAddressChange) []*semperv1.ConnectorAddressChange {
	out := []*semperv1.ConnectorAddressChange{}
	for _, a := range as {
		p, _ := connector.ByID(a.Provider)
		out = append(out, &semperv1.ConnectorAddressChange{Id: a.ID, Provider: string(a.Provider), Name: p.Name, Url: a.URL,
			Previous: a.Previous, ChangedAt: ts(a.ChangedAt)})
	}
	return out
}

func toReach(rs []ConnectorReach) []*semperv1.ConnectorReach {
	out := []*semperv1.ConnectorReach{}
	for _, r := range rs {
		p, _ := connector.ByID(r.Provider)
		out = append(out, &semperv1.ConnectorReach{Provider: string(r.Provider), Name: p.Name, Blocked: r.Blocked,
			LastReachedAt: ts(r.LastReachedAt), AsksToConnect: r.AsksToConnect, AddressChangedAt: ts(r.AddressChangedAt)})
	}
	return out
}

func toRanOut(rs []ConnectorRanOut) []*semperv1.ExpiredConnectionRequest {
	out := []*semperv1.ExpiredConnectionRequest{}
	for _, r := range rs {
		p, _ := connector.ByID(r.Provider)
		out = append(out, &semperv1.ExpiredConnectionRequest{Id: r.ID, Provider: string(r.Provider), Name: p.Name, ExpiredAt: ts(r.At), PlatformOff: r.Off})
	}
	return out
}

func toConnectionRequests(rs []ConnectorRequest) []*semperv1.ConnectionRequest {
	out := []*semperv1.ConnectionRequest{}
	for _, r := range rs {
		p, _ := connector.ByID(r.Provider)
		out = append(out, &semperv1.ConnectionRequest{Id: r.ID, Provider: string(r.Provider), Name: p.Name,
			RedirectHosts: r.RedirectHosts, Local: r.Local, Words: r.Words, CreatedAt: ts(r.CreatedAt), ExpiresAt: ts(r.ExpiresAt)})
	}
	return out
}

// RevokeConnectorConnection revokes one connection or all of a platform's.
func (s *Service) RevokeConnectorConnection(ctx context.Context, req *connect.Request[semperv1.RevokeConnectorConnectionRequest]) (*connect.Response[semperv1.RevokeConnectorConnectionResponse], error) {
	c, p, err := s.mcpConnector(req.Msg.Provider)
	if err != nil {
		return nil, err
	}
	st, err := c.Revoke(ctx, p.ID, req.Msg.ConnectionId)
	out, err := s.connectorAnswer(p, st, err, "revoke")
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&semperv1.RevokeConnectorConnectionResponse{Setup: out}), nil
}

// SetConnectorDoor picks the relay, the person's own Funnel, the person's
// own address, which must be https://host or https://host:port, or Semper's
// own tunnel.
func (s *Service) SetConnectorDoor(ctx context.Context, req *connect.Request[semperv1.SetConnectorDoorRequest]) (*connect.Response[semperv1.SetConnectorDoorResponse], error) {
	c, p, err := s.mcpConnector(req.Msg.Provider)
	if err != nil {
		return nil, err
	}
	address := ""
	switch req.Msg.Door {
	case DoorRelay, DoorFunnel, DoorTunnel:
	case DoorAddress:
		if address, err = official.NormalizeAddress(req.Msg.Address); err != nil {
			return nil, connect.NewError(connect.CodeInvalidArgument, err)
		}
	default:
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("pick relay, funnel, address or tunnel"))
	}
	st, err := c.SetDoor(ctx, p.ID, req.Msg.Door, address)
	out, err := s.connectorAnswer(p, st, err, "set the door")
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&semperv1.SetConnectorDoorResponse{Setup: out}), nil
}

// GetCloudflared starts the download of the pinned cloudflared for Semper's
// own tunnel. A command of the person's: Semper never downloads it unasked.
func (s *Service) GetCloudflared(ctx context.Context, req *connect.Request[semperv1.GetCloudflaredRequest]) (*connect.Response[semperv1.GetCloudflaredResponse], error) {
	c, p, err := s.mcpConnector(req.Msg.Provider)
	if err != nil {
		return nil, err
	}
	st, err := c.GetCloudflared(ctx, p.ID)
	out, err := s.connectorAnswer(p, st, err, "get cloudflared")
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&semperv1.GetCloudflaredResponse{Setup: out}), nil
}

func toConnectorSetup(p connector.Platform, st ConnectorSetup) *semperv1.ConnectorSetup {
	out := &semperv1.ConnectorSetup{
		Provider: string(p.ID), Name: p.Name, Available: st.Available, WhyNot: st.WhyNot, On: st.On, Port: int32(st.Port),
		ListenError: st.ListenError, FunnelCommand: st.FunnelCommand, FunnelOffCommand: st.FunnelOffCommand,
		ConnectorUrl: st.ConnectorURL,
		Instructions: st.Instructions, OpenLabel: p.OpenLabel, OpenUrl: p.OpenURL, WayBack: connector.RoutePickup, Demo: st.Demo,
		Connections: []*semperv1.ConnectorConnection{}, Agents: []*semperv1.ConnectorAgent{}, PublicDoor: st.PublicDoor, Address: st.Address,
		Log: []*semperv1.ConnectorLogEntry{}, LastReachedAt: ts(st.LastReachedAt),
	}
	for _, e := range st.Log {
		out.Log = append(out.Log, &semperv1.ConnectorLogEntry{Id: e.ID, Kind: e.Kind, Outcome: e.Outcome, Words: e.Words, ClientName: e.ClientName,
			Host: e.Host, FromHost: e.From, Agent: e.Agent, Tool: e.Tool, At: ts(e.At), LastAt: ts(e.LastAt), Count: int32(e.Count), Door: e.Door})
	}
	if tu := st.Tunnel; tu != nil {
		out.Tunnel = &semperv1.ConnectorTunnel{State: tu.State, Words: tu.Words, Host: tu.Host, RetryAt: ts(tu.RetryAt), Binary: tu.Binary, Leads: tu.Leads,
			ChangedAt: ts(tu.ChangedAt)}
	}
	if r := st.Relay; r != nil {
		out.Relay = &semperv1.ConnectorRelay{State: r.State, Words: r.Words, Host: r.Host, Domain: r.Domain}
	}
	if p.Back == connector.BackEvents {
		out.WayBack = connector.RouteEvents
	}
	if f := st.Funnel; f != nil {
		out.Funnel = &semperv1.ConnectorFunnel{Installed: f.Installed, LoggedIn: f.LoggedIn, DnsName: f.DNSName, Public: f.Public, Problem: f.Problem}
	}
	if s := st.Stop; s != nil {
		out.Stop = &semperv1.ConnectorStop{At: s.At, Words: s.Words}
	}
	if d := st.Door; d != nil {
		out.Door = &semperv1.ConnectorDoorCheck{Ok: d.OK, Words: d.Words, At: ts(d.At)}
	}
	for _, c := range st.Connections {
		out.Connections = append(out.Connections, &semperv1.ConnectorConnection{Id: c.ID, ClientName: c.ClientName, RedirectHost: c.RedirectHost,
			CreatedAt: ts(c.CreatedAt), LastUsedAt: ts(c.LastUsedAt), UnusedSinceChange: c.UnusedSinceChange})
	}
	for _, a := range st.Agents {
		out.Agents = append(out.Agents, &semperv1.ConnectorAgent{Key: a.Key, BotKey: BotKey(p.ID, a.Key), Subscribed: a.Subscribed, WakeProblem: a.WakeProblem})
	}
	return out
}
