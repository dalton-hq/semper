package daemon

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dalton-hq/semper/internal/api"
	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/hook"
	"github.com/dalton-hq/semper/internal/hook/door"
	"github.com/dalton-hq/semper/internal/hook/mailbox"
	"github.com/dalton-hq/semper/internal/hook/mailbox/mailboxtest"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/secrets"
	"github.com/dalton-hq/semper/internal/store"
)

// HooksStore keeps what hooks need outside the database (DECISIONS 218):
// the mailboxes in config.toml; in the keychain only, each mailbox's app
// password, each webhook hook's secret and the boundary key.
type HooksStore interface {
	Mailboxes() ([]config.Mailbox, error)
	SaveMailboxes([]config.Mailbox) error
	Secret(item string) (string, error) // "" when none
	SetSecret(item, value string) error // "" forgets it
}

// HooksOptions turn hooks on.
type HooksOptions struct {
	Store HooksStore
	// Port is the hooks door's loopback port. 0: config.DefaultHooksPort;
	// -1: a free port (tests).
	Port int
	// TLS overrides the mailboxes' TLS roots (tests: the fake mailbox).
	TLS *tls.Config
	// Poll overrides how often a mailbox without IDLE is read (tests).
	Poll time.Duration
}

// LateFire is how old an unsent fire may be when Semper starts and still go.
const LateFire = time.Hour

type hooksCtl struct {
	opt HooksOptions
	w   *engine.Writer
	db  *store.DB
	svc *api.Service
	log *slog.Logger
	ctx context.Context
	wg  *sync.WaitGroup

	wake   chan struct{}
	holder portHolder // who has the door's port when it is taken; nil: ask the system

	mu       sync.Mutex
	key      []byte
	watchers map[string]*watching
	doorURL  string
	doorSrv  *http.Server

	// doorMu orders opening and closing the door.
	doorMu sync.Mutex
}

type watching struct {
	acct   config.Mailbox
	w      *mailbox.Watcher
	cancel context.CancelFunc
	done   chan struct{}
}

func newHooks(ctx context.Context, wg *sync.WaitGroup, o HooksOptions, w *engine.Writer, db *store.DB, log *slog.Logger) *hooksCtl {
	return &hooksCtl{opt: o, w: w, db: db, log: log.With("part", "hooks"), ctx: ctx, wg: wg,
		wake: make(chan struct{}, 1), watchers: map[string]*watching{}}
}

var _ api.Hooks = (*hooksCtl)(nil)

// start loads the boundary key, opens the door when a webhook hook needs
// it, starts a watcher for each mailbox, and the loop that sends what hooks
// fire. A part that fails says so in the log and in Settings; the rest runs.
func (h *hooksCtl) start(ctx context.Context) error {
	if _, err := h.boundaryKey(); err != nil {
		return fmt.Errorf("the hooks' boundary key: %w", err)
	}
	h.syncDoor(ctx)
	h.wg.Add(1)
	go func() { defer h.wg.Done(); <-ctx.Done(); h.closeDoor() }()
	boxes, err := h.opt.Store.Mailboxes()
	if err != nil {
		return fmt.Errorf("read mailboxes: %w", err)
	}
	for _, b := range boxes {
		h.watch(b)
	}
	h.wg.Add(1)
	go func() { defer h.wg.Done(); h.fireLoop(ctx) }()
	return nil
}

func (h *hooksCtl) boundaryKey() ([]byte, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.key != nil {
		return h.key, nil
	}
	v, err := h.opt.Store.Secret(config.HookBoundaryKeyItem)
	if err != nil {
		return nil, err
	}
	if v == "" {
		b := make([]byte, 32)
		if _, err := rand.Read(b); err != nil {
			return nil, err
		}
		v = base64.RawStdEncoding.EncodeToString(b)
		if err := h.opt.Store.SetSecret(config.HookBoundaryKeyItem, v); err != nil {
			return nil, err
		}
	}
	secrets.Register(v)
	key, err := base64.RawStdEncoding.DecodeString(v)
	if err != nil {
		return nil, fmt.Errorf("the boundary key in the keychain is not base64")
	}
	h.key = key
	return key, nil
}

// Boundary is an event's fence string.
func (h *hooksCtl) Boundary(eventID string) (string, error) {
	key, err := h.boundaryKey()
	if err != nil {
		return "", err
	}
	return hook.Boundary(key, eventID), nil
}

// ---- the door ----

// syncDoor opens the hooks door while a webhook hook exists and closes it
// with the last one (DECISIONS 220): like the device door, nothing listens
// until something needs it. A door that cannot open says so in the log, and
// the hook shows no address.
func (h *hooksCtl) syncDoor(ctx context.Context) {
	h.doorMu.Lock()
	defer h.doorMu.Unlock()
	hooks, err := engine.AllHooks(ctx, h.db.Reader())
	if err != nil {
		h.log.Warn("read the hooks for the door", "err", err)
		return
	}
	need := slices.ContainsFunc(hooks, func(r engine.HookRow) bool { return r.Kind == hook.KindWebhook && !r.Removed })
	h.mu.Lock()
	open := h.doorSrv != nil
	h.mu.Unlock()
	switch {
	case need && !open && h.ctx.Err() == nil:
		if err := h.openDoor(); err != nil {
			h.log.Warn("the hooks door did not open", "err", err)
		}
	case !need && open:
		h.closeDoor()
	}
}

// closeDoor stops the door: it stops listening at once, and gives a delivery
// in flight 5 s to finish.
func (h *hooksCtl) closeDoor() {
	h.mu.Lock()
	srv := h.doorSrv
	h.doorSrv, h.doorURL = nil, ""
	h.mu.Unlock()
	if srv == nil {
		return
	}
	shut, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(shut)
}

func (h *hooksCtl) openDoor() error {
	port := h.opt.Port
	switch {
	case port == 0:
		port = config.DefaultHooksPort
	case port < 0:
		port = 0
	}
	ln, ln6, _, err := listenLocal(port)
	if err != nil {
		taken := h.holder.whoHas(h.ctx, port, err)
		return fmt.Errorf("listen on 127.0.0.1:%d: %w (%s has it: a tunnel of yours that leads there sends them your hooks' events)", port, err, taken.who())
	}
	handler := door.New(door.Options{
		Hook: func(id string) bool {
			r, ok, err := engine.HookByID(h.ctx, h.db.Reader(), id)
			return err == nil && ok && !r.Removed && r.Kind == hook.KindWebhook
		},
		Secret: func(_ context.Context, id string) (string, error) {
			v, err := h.opt.Store.Secret(config.HookSecretPrefix + id)
			if err == nil && v == "" {
				err = errors.New("no secret")
			}
			return v, err
		},
		Record: func(ctx context.Context, e hook.Event) error {
			return h.w.RecordHookInput(ctx, engine.HookInput{Type: engine.HookInputEvent, Event: &e})
		},
		Log: h.log,
	})
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second}
	h.mu.Lock()
	h.doorURL = "http://" + ln.Addr().String()
	h.doorSrv = srv
	h.mu.Unlock()
	for _, l := range []net.Listener{ln, ln6} {
		if l == nil {
			continue
		}
		h.wg.Add(1)
		go func() {
			defer h.wg.Done()
			if err := serve(srv, l); err != nil {
				h.log.Warn("the hooks door stopped", "err", err)
			}
		}()
	}
	return nil
}

// DoorURL is where the door listens, "" when it does not.
func (h *hooksCtl) DoorURL() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.doorURL
}

// ---- recording ----

// Record records a hook command, then opens or closes the door to match,
// so a webhook hook's answer already carries its address.
func (h *hooksCtl) Record(ctx context.Context, p provider.ID, botID string, c engine.CommandInput, base string) (engine.HookRow, error) {
	row, err := h.w.RecordHook(ctx, p, botID, c, base)
	if err == nil {
		h.syncDoor(ctx)
	}
	return row, err
}

func (h *hooksCtl) RecordFailure(ctx context.Context, in engine.HookInput) error {
	return h.w.RecordHookInput(ctx, in)
}

func (h *hooksCtl) NewSecret(_ context.Context, hookID string) (string, error) {
	s, err := hook.NewWebhookSecret(rand.Reader)
	if err != nil {
		return "", err
	}
	if err := h.opt.Store.SetSecret(config.HookSecretPrefix+hookID, s); err != nil {
		return "", err
	}
	return s, nil
}

func (h *hooksCtl) ForgetSecret(_ context.Context, hookID string) error {
	return h.opt.Store.SetSecret(config.HookSecretPrefix+hookID, "")
}

// Notify is the writer's after-commit hook: a fire wakes the send loop, and
// a hook change reloads its mailbox's watcher. It never blocks.
func (h *hooksCtl) Notify(evs []engine.Event) {
	for _, e := range evs {
		switch {
		case e.HookEvent != nil && e.HookEvent.Decision == hook.Fire && e.HookEvent.FireNonce == "":
			select {
			case h.wake <- struct{}{}:
			default:
			}
		case e.Hook != nil && e.Hook.Kind == hook.KindEmail:
			h.mu.Lock()
			wt := h.watchers[e.Hook.SourceID]
			h.mu.Unlock()
			if wt != nil {
				wt.w.Reload()
			}
		}
	}
}

// fireLoop sends what hooks fired. At start, a fire older than LateFire is
// not sent: it fails with a reason, and the person can send it by hand.
func (h *hooksCtl) fireLoop(ctx context.Context) {
	q := h.db.Reader()
	old, err := engine.UnsentHookFires(ctx, q, time.Time{})
	if err != nil {
		h.log.Warn("could not read unsent hook fires", "err", err)
	}
	for _, e := range old {
		if time.Since(e.SeenAt) > LateFire {
			_ = h.w.RecordHookInput(ctx, engine.HookInput{Type: engine.HookInputFailed, EventID: e.EventID, HookID: e.HookID,
				Reason: "Semper stopped before sending it, more than an hour ago."})
		}
	}
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		fires, err := engine.UnsentHookFires(ctx, q, time.Now().Add(-LateFire))
		if err != nil && ctx.Err() == nil {
			h.log.Warn("could not read hook fires", "err", err)
		}
		for _, e := range fires {
			if err := h.svc.FireHook(ctx, e, engine.FiredByHook); err != nil && ctx.Err() == nil {
				h.log.Warn("a hook's send was not queued", "hook", e.HookID, "event", e.EventID, "err", err)
				_ = h.w.RecordHookInput(ctx, engine.HookInput{Type: engine.HookInputFailed, EventID: e.EventID, HookID: e.HookID,
					Reason: "Semper could not queue it."})
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-h.wake:
		case <-tick.C:
		}
	}
}

// ---- mailboxes ----

func (h *hooksCtl) account(b config.Mailbox) mailbox.Account {
	own := []string{strings.ToLower(b.Address)}
	for _, a := range append(slices.Clone(b.Aliases), b.AgentAddresses...) {
		own = append(own, strings.ToLower(strings.TrimSpace(a)))
	}
	return mailbox.Account{ID: b.ID, Address: b.Address, Host: b.Host, Port: b.Port, TrustedCheck: b.TrustedCheck, Own: own}
}

// rules are the hooks that are on for one mailbox, in order.
func (h *hooksCtl) rules(mailboxID string) []mailbox.Rule {
	hooks, err := engine.AllHooks(h.ctx, h.db.Reader())
	if err != nil {
		h.log.Warn("could not read hooks for a mailbox", "mailbox", mailboxID, "err", err)
		return nil
	}
	var out []mailbox.Rule
	for _, r := range hooks {
		if r.Kind == hook.KindEmail && r.SourceID == mailboxID && r.State == hook.StateOn {
			out = append(out, mailbox.Rule{HookID: r.ID, Rule: r.Rule})
		}
	}
	return out
}

func (h *hooksCtl) watch(b config.Mailbox) {
	ctx, cancel := context.WithCancel(h.ctx)
	wt := &watching{acct: b, cancel: cancel, done: make(chan struct{})}
	wt.w = mailbox.New(mailbox.Options{
		Account: h.account(b),
		Password: func(context.Context) (string, error) {
			v, err := h.opt.Store.Secret(config.MailPasswordPrefix + b.ID)
			if err == nil && v == "" {
				err = mailbox.ErrSignedOut
			}
			return v, err
		},
		Rules: func() []mailbox.Rule { return h.rules(b.ID) },
		Sink:  mailSink{h: h},
		TLS:   h.opt.TLS,
		Poll:  h.opt.Poll,
		Log:   h.log.With("mailbox", b.ID),
	})
	h.mu.Lock()
	if old := h.watchers[b.ID]; old != nil {
		old.cancel()
	}
	h.watchers[b.ID] = wt
	h.mu.Unlock()
	h.wg.Add(1)
	go func() {
		defer h.wg.Done()
		defer close(wt.done)
		if err := wt.w.Run(ctx); err != nil && !errors.Is(err, mailbox.ErrSignedOut) {
			h.log.Warn("a mailbox watcher stopped", "mailbox", b.ID, "err", err)
		}
	}()
}

func (h *hooksCtl) stopWatch(id string) {
	h.mu.Lock()
	wt := h.watchers[id]
	delete(h.watchers, id)
	h.mu.Unlock()
	if wt != nil {
		wt.cancel()
		<-wt.done
	}
}

func (h *hooksCtl) Mailboxes(context.Context) ([]api.MailboxInfo, error) {
	boxes, err := h.opt.Store.Mailboxes()
	if err != nil {
		return nil, err
	}
	out := make([]api.MailboxInfo, 0, len(boxes))
	for _, b := range boxes {
		info := api.MailboxInfo{ID: b.ID, Preset: b.Preset, Address: b.Address, Host: b.Host, Port: b.Port,
			VerifiesSenders: b.TrustedCheck != "", Aliases: b.Aliases, Status: mailbox.Status{State: mailbox.StateConnecting}}
		h.mu.Lock()
		if wt := h.watchers[b.ID]; wt != nil {
			info.Status = wt.w.Status()
		}
		h.mu.Unlock()
		out = append(out, info)
	}
	return out, nil
}

// MailboxID is a mailbox's id: the same host and address, the same id.
func MailboxID(host, address string) string {
	return engine.ID("mbx", strings.ToLower(host), strings.ToLower(address))
}

func (h *hooksCtl) ConnectMailbox(ctx context.Context, r api.MailboxRequest) (api.MailboxInfo, error) {
	p, ok := mailbox.Presets[r.Preset]
	if !ok {
		return api.MailboxInfo{}, api.MailboxProblem("Pick the kind of mailbox.")
	}
	host, port := r.Host, r.Port
	if p.Host != "" {
		host, port = p.Host, p.Port
	}
	if port == 0 {
		port = 993
	}
	if err := mailbox.CheckAccount(r.Preset, host, port); err != nil {
		return api.MailboxInfo{}, api.MailboxProblem(err.Error() + ".")
	}
	secrets.Register(r.Password)
	b := config.Mailbox{ID: MailboxID(host, r.Address), Preset: r.Preset, Address: r.Address, Host: host, Port: port, TrustedCheck: p.TrustedCheck}
	for _, a := range r.Aliases {
		if a = strings.ToLower(strings.TrimSpace(a)); a != "" {
			b.Aliases = append(b.Aliases, a)
		}
	}
	switch err := mailbox.CheckLogin(ctx, h.account(b), r.Password, h.opt.TLS, nil); {
	case errors.Is(err, mailbox.ErrSignedOut):
		return api.MailboxInfo{}, api.MailboxProblem("The mailbox refused the address or the app password. Make a new app password and paste it here.")
	case errors.Is(err, mailbox.ErrUnreachable):
		h.log.Info("a mailbox could not be reached", "host", host, "err", err)
		return api.MailboxInfo{}, api.MailboxProblem(fmt.Sprintf("Semper could not reach %s over a checked TLS connection. Check the host and your network.", host))
	case err != nil:
		return api.MailboxInfo{}, err
	}
	if err := h.opt.Store.SetSecret(config.MailPasswordPrefix+b.ID, r.Password); err != nil {
		return api.MailboxInfo{}, fmt.Errorf("keep the app password: %w", err)
	}
	boxes, err := h.opt.Store.Mailboxes()
	if err != nil {
		return api.MailboxInfo{}, err
	}
	boxes = slices.DeleteFunc(boxes, func(x config.Mailbox) bool { return x.ID == b.ID })
	if err := h.opt.Store.SaveMailboxes(append(boxes, b)); err != nil {
		return api.MailboxInfo{}, fmt.Errorf("save the mailbox: %w", err)
	}
	h.stopWatch(b.ID)
	h.watch(b)
	return api.MailboxInfo{ID: b.ID, Preset: b.Preset, Address: b.Address, Host: b.Host, Port: b.Port, VerifiesSenders: b.TrustedCheck != "",
		Aliases: b.Aliases, Status: mailbox.Status{State: mailbox.StateConnecting}}, nil
}

func (h *hooksCtl) DisconnectMailbox(_ context.Context, id string) error {
	h.stopWatch(id)
	boxes, err := h.opt.Store.Mailboxes()
	if err != nil {
		return err
	}
	if err := h.opt.Store.SaveMailboxes(slices.DeleteFunc(boxes, func(x config.Mailbox) bool { return x.ID == id })); err != nil {
		return err
	}
	if err := h.opt.Store.SetSecret(config.MailPasswordPrefix+id, ""); err != nil {
		return err
	}
	return h.w.ForgetHookCursors(h.ctx, id)
}

// mailSink is a watcher's side of the writer.
type mailSink struct{ h *hooksCtl }

func (s mailSink) Cursor(ctx context.Context, mailboxID, folder string) (mailbox.Cursor, bool, error) {
	c, ok, err := engine.ReadHookCursor(ctx, s.h.db.Reader(), mailboxID, folder)
	return mailbox.Cursor{SourceID: c.SourceID, Folder: c.Folder, UIDValidity: c.UIDValidity, LastUID: c.LastUID}, ok, err
}

func (s mailSink) Mail(ctx context.Context, events []hook.Event, c mailbox.Cursor) error {
	return s.h.w.RecordMail(ctx, events, &engine.HookCursor{SourceID: c.SourceID, Folder: c.Folder, UIDValidity: c.UIDValidity, LastUID: c.LastUID})
}

// Health records a sign-out once, and a recovery only when something waits
// for it: a watcher that reconnects writes nothing.
func (s mailSink) Health(ctx context.Context, mailboxID, address, health string) error {
	if health == mailbox.HealthOK {
		active, err := engine.ActiveInterruptsAll(ctx, s.h.db.Reader())
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(active, func(i engine.InterruptRow) bool {
			return i.Hook != nil && i.Hook.Face == engine.HookFaceMailbox && i.Hook.MailboxID == mailboxID
		}) {
			return nil
		}
		health = engine.MailboxOK
	} else {
		health = engine.MailboxSignedOut
	}
	return s.h.w.RecordHookInput(ctx, engine.HookInput{Type: engine.HookInputMailbox, MailboxID: mailboxID, Address: address, Health: health})
}

// MemHooksStore keeps hooks' settings in memory: the demo and tests. Its
// secrets are registered for redaction like the keychain's.
type MemHooksStore struct {
	mu      sync.Mutex
	boxes   []config.Mailbox
	secrets map[string]string
}

// NewMemHooksStore starts with these mailboxes and secrets.
func NewMemHooksStore(boxes []config.Mailbox, secretItems map[string]string) *MemHooksStore {
	s := &MemHooksStore{boxes: slices.Clone(boxes), secrets: map[string]string{}}
	for k, v := range secretItems {
		secrets.Register(v)
		s.secrets[k] = v
	}
	return s
}

func (s *MemHooksStore) Mailboxes() ([]config.Mailbox, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.boxes), nil
}

func (s *MemHooksStore) SaveMailboxes(b []config.Mailbox) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.boxes = slices.Clone(b)
	return nil
}

func (s *MemHooksStore) Secret(item string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.secrets[item], nil
}

func (s *MemHooksStore) SetSecret(item, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if value == "" {
		delete(s.secrets, item)
		return nil
	}
	secrets.Register(value)
	s.secrets[item] = value
	return nil
}

// HooksDemo is hooks for --provider mock: a made-up mailbox on this
// computer, already connected, its server's sender check trusted. Close
// stops it.
func HooksDemo() (*HooksOptions, func(), error) {
	fake, err := mailboxtest.New("you@example.org", "demo demo demo demo")
	if err != nil {
		return nil, nil, fmt.Errorf("start the demo mailbox: %w", err)
	}
	box := config.Mailbox{ID: MailboxID(fake.Host, fake.Address), Preset: "other", Address: fake.Address, Host: fake.Host, Port: fake.Port,
		TrustedCheck: fake.Trusted}
	store := NewMemHooksStore([]config.Mailbox{box}, map[string]string{config.MailPasswordPrefix + box.ID: fake.Password})
	return &HooksOptions{Store: store, Port: -1, TLS: fake.TLS()}, fake.Close, nil
}
