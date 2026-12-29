package devices

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dalton-hq/semper/internal/engine"
)

// DefaultPort is the device door's port. 7724 is the local door and 7725
// official mode's MCP server.
const DefaultPort = 7726

// Paths on the device door.
const (
	appPrefix  = "/semper.v1.SemperService/"
	pairPrefix = "/semper.v1.PairingService/"
	pathClaim  = pairPrefix + "Claim"
	pathAwait  = pairPrefix + "AwaitConfirm"
)

// DeviceProcedures are the app's calls a paired device may make:
// reading (the thread's search, tokens, rules, history and hooks too),
// sending, answering with its signature, stopping (Stop all too), turning
// Keep going off (on stays here), Not now
// and Dismiss (an interrupt or a suggestion), stars and notes, and unpairing itself. Everything else stays
// on this computer's own door: pairing, connecting providers and their keys,
// official mode and the Semper connector, hooks
// and mailboxes, Ask Semper's model, the receipt skill, the switches in
// Settings. Deny by default: a new call is local until it is added here
// (TestEveryProcedureIsClassified).
var DeviceProcedures = map[string]bool{
	"GetSnapshot": true, "WatchEvents": true, "SetViewing": true, "ListRuns": true, "ListChats": true, "GetRun": true,
	"SendPrompt": true, "AnswerAsk": true, "StopRun": true, "RateRun": true, "ActOnRoutine": true,
	"SnoozeInterrupt": true, "DismissInterrupt": true, "DismissSuggestion": true,
	"ListDuties": true, "PreviewDutySchedule": true, "GetProviderStatus": true, "ListBatches": true, "ListGroups": true,
	"AskSemper": true, "AskSemperStream": true, "SuggestTargets": true, "SetFavorite": true, "PinNote": true, "RemoveNote": true,
	"ListUpdates": true, "MarkUpdatesSeen": true, "ListOutputs": true, "GetVersionStatus": true,
	"GetSiteIcons": true, "GetServerInfo": true, "ListDevices": true, "RevokeDevice": true,
	"SearchThread": true, "GetAgentTokens": true, "ListRules": true, "ListHistory": true,
	"PreviewStopAll": true, "StopAgents": true,
	"ListHooks": true, "ListHookEvents": true, "ListMailboxes": true,
	"ListSemperBots": true, "GetSemperBotMemory": true,
	// Keep going: a device may only turn it off (DECISIONS 293).
	"SetKeepGoing": true,
}

// LocalProcedures are the app's calls that stay on this computer's door.
var LocalProcedures = map[string]bool{
	"UpsertDuty": true, "DeleteDuty": true, "PreviewReceiptSkill": true,
	"RetryProvider": true, "ConnectProvider": true, "DisconnectProvider": true, "AllowProviderAgain": true,
	"SaveGroup": true, "ArchiveGroup": true, "GetAskModel": true, "SetAskModel": true, "FindLocalModels": true, "FindInstalledAgents": true, "UploadAttachment": true,
	"SetVersionCheck": true, "CheckVersion": true, "SetSiteIcons": true, "GetOfficialSetup": true, "SetUpOfficial": true,
	"SetOfficialAgent": true, "TurnOffOfficial": true, "GetUsage": true,
	// The Semper connector's setup (DECISIONS 203): a new connection is
	// allowed with a click on this computer, never from a device (283).
	"GetConnectorSetup": true, "TurnOnConnector": true, "TurnOffConnector": true,
	"RevokeConnectorConnection": true, "SetConnectorDoor": true, "GetCloudflared": true,
	"ListConnectionRequests": true, "WatchConnectionRequests": true, "AllowConnection": true, "DenyConnection": true,
	"DismissAddressChange": true,
	// Hooks (DECISIONS 218): turning one on is standing consent, given where
	// the app shows what it agrees to; a mailbox's password stays here too.
	"SaveHook": true, "SetHookState": true, "RemoveHook": true, "DecideHookEvents": true,
	"ConnectMailbox": true, "DisconnectMailbox": true,
	// Semper bots (DECISIONS 341, 342): what a bot may touch, and a
	// connector's token, are given where the app shows what they open up.
	"SaveSemperBot": true, "ArchiveSemperBot": true, "SetSemperBotMemory": true, "AddBotConnector": true, "SignInBotConnector": true,
	"SetBotConnector": true, "RemoveBotConnector": true,
	// The command names a path on this computer (DECISIONS 353).
	"GetOwnBotSetup": true,
	"StartPairing":   true, "WatchPairing": true, "ConfirmPairing": true, "CancelPairing": true,
	// Approving a run's asks together (DECISIONS 206) carries no device
	// signature, so a phone answers each ask on its own (DECISIONS 223).
	"AnswerAsks": true,
}

// Caller is who is calling through the device door, put in each request's
// context. Handlers ask it to refuse what is local only, to require a
// device's signature and to record where an answer came from.
type Caller struct {
	KeyHash  string            // the hash of the client certificate's key
	Exporter []byte            // this TLS connection's exporter value (ExporterLabel)
	Route    string            // home_network, tailnet or loopback
	Device   *engine.DeviceRow // paired and not revoked; nil before pairing
}

// Client is the device's kind for the record: ClientPhone or ClientComputer.
func (c *Caller) Client() string {
	if c == nil || c.Device == nil {
		return ""
	}
	switch c.Device.Platform {
	case engine.DevicePlatformIOS, engine.DevicePlatformAndroid:
		return engine.ClientPhone
	}
	return engine.ClientComputer
}

type callerKey struct{}

// WithCaller puts c in ctx. Only the door and tests call it.
func WithCaller(ctx context.Context, c *Caller) context.Context {
	return context.WithValue(ctx, callerKey{}, c)
}

// CallerFrom is the device calling, or nil on the local door.
func CallerFrom(ctx context.Context) *Caller {
	c, _ := ctx.Value(callerKey{}).(*Caller)
	return c
}

// DoorOptions configures the device door.
type DoorOptions struct {
	Identity *Identity
	Port     int // 0: DefaultPort
	// Host to listen on: "" listens on every IPv4 address and keeps only
	// connections whose both ends are private, tailnet or loopback
	// addresses. Tests use 127.0.0.1.
	Host string
	// Lookup finds a device by its key's hash, revoked ones too. The door
	// asks twice a call: to let it in, and once more when a revoke can end it.
	Lookup  func(ctx context.Context, keyHash string) (engine.DeviceRow, bool, error)
	Pairing *Pairing
	// App serves the paired device's calls: the app's API, attachments and
	// site icons. Pair serves the PairingService.
	App  http.Handler
	Pair http.Handler
	// Now is the clock for last seen. Default time.Now.
	Now    func() time.Time
	Logger *slog.Logger
}

// Door is the device door: a TLS 1.3 listener that lets in paired devices
// by their key, and an unknown key only to the pairing calls while an
// offer is open. Off until Start; Start and Stop are safe to call again.
type Door struct {
	opt DoorOptions

	mu    sync.Mutex
	srv   *http.Server
	ln    net.Listener
	conns map[string]map[net.Conn]bool // device id → its open connections
	calls map[string]map[*call]bool    // device id → its calls in flight
	seen  map[string]Presence          // device id → last call
}

// call is one request of a paired device in flight: cancel ends it at once
// when the device is unpaired. A device that unpairs itself gets its answer
// first; closeAfter then closes its connection.
type call struct {
	cancel     context.CancelFunc
	conn       net.Conn
	closeAfter bool
}

type callKey struct{}

// closeGrace is how long a device that unpaired itself keeps its connection
// for the answer to reach it. Every other call of it has ended already.
const closeGrace = time.Second

// Presence is when a device last called, by which route, and whether it
// has a connection open now. In memory only: it starts again with Semper.
type Presence struct {
	LastSeen  time.Time
	Route     string
	Connected bool
}

// NewDoor returns a door, not listening yet.
func NewDoor(o DoorOptions) *Door {
	if o.Port == 0 {
		o.Port = DefaultPort
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Door{opt: o, conns: map[string]map[net.Conn]bool{}, calls: map[string]map[*call]bool{}, seen: map[string]Presence{}}
}

// TLSConfig is the door's TLS: 1.3 only, this Semper's certificate, and a
// client certificate required but not chained: its key is checked against
// the paired devices on every request.
func (d *Door) TLSConfig() *tls.Config {
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{d.opt.Identity.Cert},
		ClientAuth:   tls.RequireAnyClientCert,
		NextProtos:   []string{"h2", "http/1.1"},
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			if len(raw) != 1 {
				return errors.New("send exactly one certificate")
			}
			return nil
		},
	}
}

// Running says the door listens.
func (d *Door) Running() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.srv != nil
}

// Port is the port the door listens on, or would.
func (d *Door) Port() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.ln != nil {
		if a, ok := d.ln.Addr().(*net.TCPAddr); ok {
			return a.Port
		}
	}
	return d.opt.Port
}

// Start opens the door. It is a no-op when it is open.
func (d *Door) Start() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.srv != nil {
		return nil
	}
	host := d.opt.Host
	network := "tcp"
	if host == "" {
		host, network = "0.0.0.0", "tcp4"
	}
	ln, err := net.Listen(network, net.JoinHostPort(host, strconv.Itoa(d.opt.Port)))
	if err != nil {
		return fmt.Errorf("open the device door on port %d: %w", d.opt.Port, err)
	}
	if d.opt.Port == 0 {
		d.opt.Port = ln.Addr().(*net.TCPAddr).Port
	}
	ln = filteredListener{Listener: ln, log: d.opt.Logger}
	srv := &http.Server{
		Handler:           d,
		TLSConfig:         d.TLSConfig(),
		ReadHeaderTimeout: 10 * time.Second,
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			return context.WithValue(ctx, connKey{}, c)
		},
		ConnState: d.connState,
		// A refused handshake is the door working, not news.
		ErrorLog: log.New(io.Discard, "", 0),
	}
	d.srv, d.ln = srv, ln
	go func() {
		if err := srv.ServeTLS(ln, "", ""); err != nil && !errors.Is(err, http.ErrServerClosed) {
			d.opt.Logger.Warn("the device door stopped", "err", err)
		}
	}()
	d.opt.Logger.Info("the device door is open", "port", ln.Addr().(*net.TCPAddr).Port)
	return nil
}

// Stop closes the door and every connection through it.
func (d *Door) Stop() {
	d.mu.Lock()
	srv := d.srv
	d.srv, d.ln = nil, nil
	d.conns = map[string]map[net.Conn]bool{}
	d.calls = map[string]map[*call]bool{}
	d.mu.Unlock()
	if srv != nil {
		srv.Close()
	}
}

// Revoked ends every call and closes every open connection of a device at
// once: its streams end, and its next request is refused by its
// key. When the device unpaired itself, ctx is that call: it gets its
// answer, then its connection closes.
func (d *Door) Revoked(ctx context.Context, deviceID string) {
	self, _ := ctx.Value(callKey{}).(*call)
	d.mu.Lock()
	conns, calls := d.conns[deviceID], d.calls[deviceID]
	delete(d.conns, deviceID)
	delete(d.calls, deviceID)
	if p, ok := d.seen[deviceID]; ok {
		p.Connected = false
		d.seen[deviceID] = p
	}
	if calls[self] {
		self.closeAfter = true
	} else {
		self = nil
	}
	d.mu.Unlock()
	for c := range calls {
		if c != self {
			c.cancel()
		}
	}
	for c := range conns {
		if self == nil || c != self.conn {
			c.Close()
		}
	}
}

// Presence is a device's last call, if any since Semper started.
func (d *Door) Presence(deviceID string) (Presence, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	p, ok := d.seen[deviceID]
	if ok {
		p.Connected = len(d.conns[deviceID]) > 0
	}
	return p, ok
}

type connKey struct{}

func (d *Door) connState(c net.Conn, s http.ConnState) {
	if s != http.StateClosed && s != http.StateHijacked {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for id, set := range d.conns {
		if set[c] {
			delete(set, c)
			if len(set) == 0 {
				delete(d.conns, id)
			}
		}
	}
}

func (d *Door) track(deviceID string, c net.Conn, route string, k *call) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.calls[deviceID] == nil {
		d.calls[deviceID] = map[*call]bool{}
	}
	d.calls[deviceID][k] = true
	if c != nil {
		if d.conns[deviceID] == nil {
			d.conns[deviceID] = map[net.Conn]bool{}
		}
		d.conns[deviceID][c] = true
	}
	d.seen[deviceID] = Presence{LastSeen: d.opt.Now(), Route: route, Connected: true}
}

// done ends a call: after its answer, it closes the connection of a device
// that unpaired itself, or that was unpaired as the call came in.
func (d *Door) done(deviceID string, k *call) {
	d.mu.Lock()
	delete(d.calls[deviceID], k)
	closeAfter := k.closeAfter
	d.mu.Unlock()
	k.cancel()
	if closeAfter && k.conn != nil {
		time.AfterFunc(closeGrace, func() { k.conn.Close() })
	}
}

// refuse answers a refusal the way the Connect protocol reads it for a
// call, and as plain text for anything else.
func refuse(w http.ResponseWriter, r *http.Request, status int, code, msg string) {
	if strings.HasPrefix(r.URL.Path, appPrefix) || strings.HasPrefix(r.URL.Path, pairPrefix) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		fmt.Fprintf(w, `{"code":%q,"message":%q}`, code, msg)
		return
	}
	http.Error(w, msg, status)
}

// refuseUnpaired is the answer to a device that was unpaired.
func refuseUnpaired(w http.ResponseWriter, r *http.Request) {
	if r.ProtoMajor == 1 {
		w.Header().Set("Connection", "close")
	}
	w.Header().Set(DeviceStateHeader, DeviceUnpaired)
	refuse(w, r, http.StatusForbidden, "permission_denied", "This device was unpaired. Pair it again from the computer.")
}

// ServeHTTP is the door's guard (DECISIONS 222).
func (d *Door) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
	if r.TLS == nil || len(r.TLS.PeerCertificates) != 1 || r.TLS.Version != tls.VersionTLS13 {
		refuse(w, r, http.StatusUnauthorized, "unauthenticated", "Pair this device first.")
		return
	}
	keyHash, err := KeyHash(r.TLS.PeerCertificates[0].PublicKey)
	if err != nil {
		refuse(w, r, http.StatusUnauthorized, "unauthenticated", "Pair this device first.")
		return
	}
	exporter, err := r.TLS.ExportKeyingMaterial(ExporterLabel, nil, ExporterLen)
	if err != nil {
		refuse(w, r, http.StatusUnauthorized, "unauthenticated", "Pair this device first.")
		return
	}
	conn, _ := r.Context().Value(connKey{}).(net.Conn)
	route := ""
	if conn != nil {
		route = routeOfAddr(conn.RemoteAddr())
	}
	caller := &Caller{KeyHash: keyHash, Exporter: exporter, Route: route}
	dev, known, err := d.opt.Lookup(r.Context(), keyHash)
	if err != nil {
		d.opt.Logger.Warn("the device door could not read the devices", "err", err)
		refuse(w, r, http.StatusServiceUnavailable, "unavailable", "Semper could not check this device. Try again.")
		return
	}
	path := r.URL.Path
	pairing := path == pathClaim || path == pathAwait
	switch {
	case known && dev.RevokedAt != nil:
		refuseUnpaired(w, r)
		return
	case known:
		caller.Device = &dev
		if !pairing && !deviceMayReach(r) {
			refuse(w, r, http.StatusForbidden, "permission_denied", "Do this on the computer that runs Semper.")
			return
		}
		ctx, cancel := context.WithCancel(r.Context())
		k := &call{cancel: cancel, conn: conn}
		d.track(dev.ID, conn, route, k)
		defer d.done(dev.ID, k)
		// Revoked ends the calls it can see, and it could not see this one
		// until track. A device that was unpaired since the lookup above is
		// found here; one unpaired from here on has its call ended by Revoked.
		now, still, err := d.opt.Lookup(r.Context(), keyHash)
		if err != nil {
			d.opt.Logger.Warn("the device door could not read the devices", "err", err)
			refuse(w, r, http.StatusServiceUnavailable, "unavailable", "Semper could not check this device. Try again.")
			return
		}
		if !still || now.RevokedAt != nil {
			d.mu.Lock()
			k.closeAfter = true
			d.mu.Unlock()
			refuseUnpaired(w, r)
			return
		}
		r = r.WithContext(context.WithValue(ctx, callKey{}, k))
	case pairing && d.opt.Pairing != nil && d.opt.Pairing.Recent():
		// An unknown key reaches only the pairing calls, and only around an
		// offer: while it is open, and a while after, so a late device hears
		// that it expired or was used rather than nothing. AwaitConfirm
		// answers only the device that claimed.
	default:
		refuse(w, r, http.StatusUnauthorized, "unauthenticated", "Pair this device first: open Settings, Devices on the computer.")
		return
	}
	r = r.WithContext(WithCaller(r.Context(), caller))
	if pairing {
		d.opt.Pair.ServeHTTP(w, r)
		return
	}
	d.opt.App.ServeHTTP(w, r)
}

// deviceMayReach says a paired device may make this request: one of the
// app's calls it is allowed, or reading a kept file or a site icon.
func deviceMayReach(r *http.Request) bool {
	p := r.URL.Path
	if name, ok := strings.CutPrefix(p, appPrefix); ok {
		return r.Method == http.MethodPost && DeviceProcedures[name] || r.Method == http.MethodGet && DeviceProcedures[name]
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	return strings.HasPrefix(p, "/attachments/") || strings.HasPrefix(p, "/siteicons/")
}

// DeviceStateHeader is set on the refusal of a device that was unpaired
// (DECISIONS 243): the phone forgets its pairing on it and offers to pair
// again. Nothing else carries it, so a refusal for another reason never
// drops a pairing.
const (
	DeviceStateHeader = "Semper-Device"
	DeviceUnpaired    = "unpaired"
)

// filteredListener keeps only connections whose both ends are private,
// tailnet or loopback addresses; a public address is closed before TLS.
type filteredListener struct {
	net.Listener
	log *slog.Logger
}

func (l filteredListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if routeOfAddr(c.RemoteAddr()) != "" && routeOfAddr(c.LocalAddr()) != "" {
			return c, nil
		}
		l.log.Debug("the device door closed a connection from outside the home network and tailnet")
		c.Close()
	}
}
