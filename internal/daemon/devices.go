package daemon

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	"github.com/dalton-hq/semper/gen/semper/v1/semperv1connect"
	"github.com/dalton-hq/semper/internal/api"
	"github.com/dalton-hq/semper/internal/devices"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/siteicon"
	"github.com/dalton-hq/semper/internal/store"
)

// DeviceOptions configures pairing and the device door (DECISIONS
// 222). nil in Options: Semper pairs no device.
type DeviceOptions struct {
	// KeyPath is the device door's key, a 0600 file in the Semper home,
	// made at the first pairing.
	KeyPath string
	// Port is the door's port: devices.DefaultPort unless set.
	Port int
	// Host to listen on: empty for every IPv4 address, keeping only private
	// and tailnet peers. Tests set 127.0.0.1.
	Host string
	// Addresses, when set, replaces this computer's addresses in the
	// pairing link (tests).
	Addresses func(port int) []string
	// Name is this computer's name as devices show it. Default: the host
	// name without .local.
	Name string
	// UnpairedGrace is how long the door stays open after a device is
	// unpaired, so the device hears it on its next call. Default
	// DefaultUnpairedGrace.
	UnpairedGrace time.Duration
}

// deviceCtl runs the device door for the API: it loads the key at the
// first pairing, opens the door then (or at start when a device is
// paired), and closes it when the last device goes.
type deviceCtl struct {
	opt     DeviceOptions
	db      *store.DB
	pairing *devices.Pairing
	log     *slog.Logger
	app     http.Handler // the app's API and files, as on the local door

	mu      sync.Mutex
	id      *devices.Identity
	door    *devices.Door
	closing *time.Timer // closes the door after the last device goes, once the grace is over
}

func newDeviceCtl(o DeviceOptions, db *store.DB, log *slog.Logger) *deviceCtl {
	if o.Port == 0 {
		o.Port = devices.DefaultPort
	}
	if o.Addresses == nil {
		o.Addresses = devices.Addresses
	}
	if o.Name == "" {
		o.Name = hostName()
	}
	if o.UnpairedGrace == 0 {
		o.UnpairedGrace = DefaultUnpairedGrace
	}
	return &deviceCtl{opt: o, db: db, pairing: devices.NewPairing(nil), log: log.With("part", "device door")}
}

func hostName() string {
	h, err := os.Hostname()
	if err != nil || h == "" {
		return "This computer"
	}
	return strings.TrimSuffix(h, ".local")
}

// identity loads the door's key, making it on first use.
func (c *deviceCtl) identity() (*devices.Identity, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.id != nil {
		return c.id, nil
	}
	id, err := devices.LoadIdentity(c.opt.KeyPath, time.Now())
	if err != nil {
		return nil, err
	}
	c.id = id
	ps := &devices.PairService{Pairing: c.pairing, Identity: id, Name: c.Name,
		Addresses: func() []string { return c.opt.Addresses(c.port()) }}
	path, h := semperv1connect.NewPairingServiceHandler(ps)
	pair := http.NewServeMux()
	pair.Handle(path, h)
	c.door = devices.NewDoor(devices.DoorOptions{Identity: id, Port: c.opt.Port, Host: c.opt.Host, Pairing: c.pairing,
		Lookup: func(ctx context.Context, keyHash string) (engine.DeviceRow, bool, error) {
			return engine.DeviceByKeyHash(ctx, api.Steady(c.db.Reader()), keyHash)
		}, App: c.app, Pair: pair, Logger: c.log})
	return id, nil
}

func (c *deviceCtl) port() int {
	c.mu.Lock()
	d := c.door
	c.mu.Unlock()
	if d == nil {
		return c.opt.Port
	}
	return d.Port()
}

// ID is this Semper's id, or "" before the first pairing made the key.
func (c *deviceCtl) ID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.id == nil {
		return ""
	}
	return c.id.ID
}

func (c *deviceCtl) Name() string { return c.opt.Name }

// Open opens the door and says where devices find it.
func (c *deviceCtl) Open() ([]string, string, error) {
	if _, err := c.identity(); err != nil {
		return nil, "", err
	}
	if err := c.door.Start(); err != nil {
		return nil, "", err
	}
	addrs := c.opt.Addresses(c.door.Port())
	if len(addrs) == 0 {
		return nil, "This computer is not on a home network or a tailnet. Join one, then pair again.", nil
	}
	return addrs, "", nil
}

func (c *deviceCtl) Running() bool {
	c.mu.Lock()
	d := c.door
	c.mu.Unlock()
	return d != nil && d.Running()
}

// DefaultUnpairedGrace is how long the door stays open after a device is
// unpaired: a phone that is open retries within seconds, and one picked up
// soon after hears it too (DECISIONS 243).
const DefaultUnpairedGrace = time.Minute

// Revoked closes the device's connections at once. The door stays open for
// the grace, so the device's next call is refused and told it was unpaired
// (a device that unpaired itself gets its answer first); then it closes if
// no device is paired and no pairing is open.
func (c *deviceCtl) Revoked(ctx context.Context, deviceID string) {
	c.mu.Lock()
	d := c.door
	c.mu.Unlock()
	if d == nil {
		return
	}
	d.Revoked(ctx, deviceID)
	c.mu.Lock()
	if c.closing != nil {
		c.closing.Stop()
	}
	c.closing = time.AfterFunc(c.opt.UnpairedGrace, func() { c.closeIfUnused(d) })
	c.mu.Unlock()
}

// closeIfUnused closes the door when no device is paired and no pairing is
// open.
func (c *deviceCtl) closeIfUnused(d *devices.Door) {
	rows, err := engine.Devices(context.Background(), api.Steady(c.db.Reader()))
	if err != nil {
		c.log.Warn("could not read the devices after a revoke", "err", err)
		return
	}
	for _, r := range rows {
		if r.Paired() {
			return
		}
	}
	if !c.pairing.Open() {
		d.Stop()
		c.log.Info("the device door is closed: no device is paired")
	}
}

func (c *deviceCtl) Presence(deviceID string) (devices.Presence, bool) {
	c.mu.Lock()
	d := c.door
	c.mu.Unlock()
	if d == nil {
		return devices.Presence{}, false
	}
	return d.Presence(deviceID)
}

// startIfPaired opens the door at start when a device is paired. A failure
// leaves Semper running: the device shows "Cannot reach your computer".
func (c *deviceCtl) startIfPaired(ctx context.Context) {
	rows, err := engine.Devices(ctx, api.Steady(c.db.Reader()))
	if err != nil {
		c.log.Warn("could not read the devices", "err", err)
		return
	}
	for _, r := range rows {
		if r.Paired() {
			if _, _, err := c.Open(); err != nil {
				c.log.Warn("the device door did not open", "err", err)
			}
			return
		}
	}
}

func (c *deviceCtl) stop() {
	c.mu.Lock()
	d := c.door
	if c.closing != nil {
		c.closing.Stop()
	}
	c.mu.Unlock()
	if d != nil {
		d.Stop()
	}
}

// deviceApp is what a paired device reaches: the app's API, kept files and
// site icons, as on the local door. The door's guard decides which calls.
func deviceApp(svc semperv1connect.SemperServiceHandler, files, icons http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.Handle(semperv1connect.NewSemperServiceHandler(svc, connect.WithReadMaxBytes(api.MaxUploadBytes)))
	mux.Handle(api.AttachmentsPath, files)
	if icons != nil {
		mux.Handle(siteicon.Path, icons)
	}
	return mux
}
