package mailbox

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"

	"github.com/dalton-hq/semper/internal/hook"
	"github.com/dalton-hq/semper/internal/usage"
)

// ErrSignedOut means the mailbox refused its app password. The watcher
// stops until the person signs in again in Settings.
var ErrSignedOut = errors.New("the mailbox refused its app password")

// Health a watcher reports to its Sink.
const (
	HealthOK        = "ok"
	HealthSignedOut = "signed_out"
)

// States of a watcher, for Settings.
const (
	StateConnecting = "connecting"
	StateWatching   = "watching"
	StateOffline    = "offline"
	StateSignedOut  = "signed_out"
	StateNoHooks    = "no_hooks"
)

// How a watcher learns of new mail.
const (
	ModeIdle = "idle" // the server tells it (IMAP IDLE)
	ModePoll = "poll" // it asks every Poll
)

// Cursor is how far a watcher has read one folder.
type Cursor struct {
	SourceID    string
	Folder      string
	UIDValidity uint32
	LastUID     uint32
}

// Rule is one hook on this mailbox, in the hooks' order.
type Rule struct {
	HookID string
	Rule   hook.Rule
}

// Sink is the daemon's side. Mail records the events and the cursor in one
// transaction, so a crash never skips or repeats a message.
type Sink interface {
	Cursor(ctx context.Context, mailboxID, folder string) (Cursor, bool, error)
	Mail(ctx context.Context, events []hook.Event, c Cursor) error
	Health(ctx context.Context, mailboxID, address, health string) error
}

// Options configure a Watcher.
type Options struct {
	Account Account
	// Password reads the app password from the keychain. It is called only
	// after TLS has checked the server's certificate for Account.Host.
	Password func(ctx context.Context) (string, error)
	// Rules are the on and paused hooks on this mailbox now.
	Rules func() []Rule
	Sink  Sink
	// TLS overrides the roots for tests. The server name is always Host.
	TLS *tls.Config
	// Poll is how often a server without IDLE is asked. Default 30 s.
	Poll time.Duration
	// Refresh is how often a watcher in IDLE reads anyway. Default 10 min.
	Refresh time.Duration
	// Heartbeat is how often a watcher checks whether the computer slept.
	Heartbeat time.Duration
	// Slept reports whether the computer slept between prev and now.
	Slept func(prev, now time.Time) bool
	Log   *slog.Logger
	// Meter counts the calls for Settings, Usage. nil is usage.Default.
	Meter *usage.Meter

	// forcePoll: tests, as the fake server always offers IDLE.
	forcePoll bool
}

// Status is what Settings shows for a mailbox.
type Status struct {
	State string    `json:"state"`
	Mode  string    `json:"mode,omitempty"`
	Note  string    `json:"note,omitempty"`
	At    time.Time `json:"at"`
}

// Watcher watches the folders a mailbox's hooks name.
type Watcher struct {
	o      Options
	count  usage.Counter
	reload chan struct{}

	mu       sync.Mutex
	status   Status
	sessions int
}

// New makes a watcher; Run starts it.
func New(o Options) *Watcher {
	if o.Poll <= 0 {
		o.Poll = 30 * time.Second
	}
	if o.Refresh <= 0 {
		o.Refresh = 10 * time.Minute
	}
	if o.Heartbeat <= 0 {
		o.Heartbeat = 15 * time.Second
	}
	if o.Slept == nil {
		o.Slept = Slept
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	if o.Rules == nil {
		o.Rules = func() []Rule { return nil }
	}
	return &Watcher{o: o, count: usage.Counter{Meter: o.Meter, Tool: UsageTool}, reload: make(chan struct{}, 1),
		status: Status{State: StateConnecting, At: time.Now()}}
}

// Slept compares the wall clock with the monotonic one, which stops while
// the computer sleeps.
func Slept(prev, now time.Time) bool {
	if prev.IsZero() {
		return false
	}
	return now.Round(0).Sub(prev.Round(0))-now.Sub(prev) > time.Minute
}

// Status is the watcher's state now.
func (w *Watcher) Status() Status {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.status
}

func (w *Watcher) set(state, mode, note string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if note == "" && state == w.status.State {
		note = w.status.Note // keep the last catch-up line while nothing changed
	}
	w.status = Status{State: state, Mode: mode, Note: note, At: time.Now()}
}

// Reload tells the watcher its hooks changed.
func (w *Watcher) Reload() {
	select {
	case w.reload <- struct{}{}:
	default:
	}
}

// Run watches until ctx ends, or the mailbox refuses the password.
func (w *Watcher) Run(ctx context.Context) error {
	for {
		folders := w.folders()
		if len(folders) == 0 {
			w.set(StateNoHooks, "", "No hook uses this mailbox yet.")
			select {
			case <-ctx.Done():
				return nil
			case <-w.reload:
				continue
			}
		}
		fctx, cancel := context.WithCancel(ctx)
		errc := make(chan error, len(folders))
		var wg sync.WaitGroup
		for _, f := range folders {
			wg.Add(1)
			go func() {
				defer wg.Done()
				errc <- w.watchFolder(fctx, f)
			}()
		}
		var err error
		select {
		case <-ctx.Done():
		case <-w.reload:
		case err = <-errc:
		}
		cancel()
		wg.Wait()
		switch {
		case ctx.Err() != nil:
			return nil
		case errors.Is(err, ErrSignedOut):
			w.set(StateSignedOut, "", "Signed out. Make a new app password and sign in again.")
			if herr := w.o.Sink.Health(ctx, w.o.Account.ID, w.o.Account.Address, HealthSignedOut); herr != nil {
				w.o.Log.Warn("record mailbox signed out", "mailbox", w.o.Account.ID, "err", herr)
			}
			return ErrSignedOut
		}
	}
}

// folders are the distinct folders the rules watch, in order.
func (w *Watcher) folders() []string {
	seen := map[string]bool{}
	var out []string
	for _, r := range w.o.Rules() {
		f := r.Rule.WatchedFolder()
		if !seen[f] {
			seen[f] = true
			out = append(out, f)
		}
	}
	return out
}

func (w *Watcher) watchFolder(ctx context.Context, folder string) error {
	backoff := time.Second
	var alive time.Time
	for {
		began := time.Now()
		err := w.session(ctx, folder, &alive)
		if ctx.Err() != nil {
			return nil
		}
		if errors.Is(err, ErrSignedOut) {
			return err
		}
		w.o.Log.Warn("mailbox connection ended", "mailbox", w.o.Account.ID, "folder", folder, "err", err)
		w.set(StateOffline, "", fmt.Sprintf("Can't reach %s. Trying again.", w.o.Account.Host))
		if time.Since(began) > time.Minute {
			backoff = time.Second
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 5*time.Minute)
	}
}

// dial connects over TLS to the account's host, and only there. Only the
// roots can be swapped (tests): the server name is always the account's
// host, and the certificate is always checked.
func dial(a Account, roots *tls.Config, h *imapclient.UnilateralDataHandler) (*imapclient.Client, error) {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: a.Host}
	if roots != nil {
		cfg.RootCAs = roots.RootCAs
	}
	port := a.Port
	if port == 0 {
		port = 993
	}
	return imapclient.DialTLS(net.JoinHostPort(a.Host, strconv.Itoa(port)), &imapclient.Options{
		TLSConfig: cfg, Dialer: &net.Dialer{Timeout: 30 * time.Second}, UnilateralDataHandler: h,
	})
}

// ErrUnreachable means Semper could not reach the host over a checked TLS
// connection, or it stopped answering.
var ErrUnreachable = errors.New("the mailbox's host could not be reached over checked TLS")

// CheckLogin signs in once and signs out: it reads nothing. ErrSignedOut
// when the mailbox refuses the password; ErrUnreachable when TLS or the
// network fails before the password is sent.
func CheckLogin(ctx context.Context, a Account, password string, roots *tls.Config, meter *usage.Meter) error {
	count := usage.Counter{Meter: meter, Tool: UsageTool}
	c, err := dial(a, roots, nil)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	count.Call(callLogin)
	if err := c.Login(a.Address, password).Wait(); err != nil {
		var ie *imap.Error
		if errors.As(err, &ie) {
			return ErrSignedOut
		}
		return fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	count.Call(callLogout)
	_ = c.Logout().Wait()
	return nil
}

func (w *Watcher) dial(updates chan<- struct{}) (*imapclient.Client, error) {
	return dial(w.o.Account, w.o.TLS, &imapclient.UnilateralDataHandler{
		Mailbox: func(d *imapclient.UnilateralDataMailbox) {
			if d.NumMessages != nil {
				select {
				case updates <- struct{}{}:
				default:
				}
			}
		},
	})
}

// session is one connection: sign in, read only, catch up, then wait.
func (w *Watcher) session(ctx context.Context, folder string, alive *time.Time) error {
	a := w.o.Account
	updates := make(chan struct{}, 1)
	c, err := w.dial(updates)
	if err != nil {
		return fmt.Errorf("connect to %s: %w", a.Host, err)
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()

	pass, err := w.o.Password(ctx)
	if err != nil {
		return fmt.Errorf("read the app password: %w", err)
	}
	w.count.Call(callLogin)
	if err := c.Login(a.Address, pass).Wait(); err != nil {
		var ie *imap.Error
		if errors.As(err, &ie) && ie.Type == imap.StatusResponseTypeNo {
			return ErrSignedOut
		}
		return fmt.Errorf("sign in: %w", err)
	}
	if err := w.o.Sink.Health(ctx, a.ID, a.Address, HealthOK); err != nil {
		return fmt.Errorf("record mailbox health: %w", err)
	}
	w.count.Call(callSelect)
	sel, err := c.Select(folder, &imap.SelectOptions{ReadOnly: true}).Wait()
	if err != nil {
		return fmt.Errorf("open %s: %w", folder, err)
	}

	w.mu.Lock()
	first := w.sessions == 0
	w.sessions++
	w.mu.Unlock()
	why := AwayOffline
	switch {
	case first:
		why = AwayOff
	case w.o.Slept(*alive, time.Now()):
		why = AwaySlept
	}

	mode := ModePoll
	if !w.o.forcePoll && (c.Caps().Has(imap.CapIdle) || c.Caps().Has(imap.CapIMAP4rev2)) {
		mode = ModeIdle
	}
	cur, have, err := w.o.Sink.Cursor(ctx, a.ID, folder)
	if err != nil {
		return fmt.Errorf("read the cursor: %w", err)
	}
	next := uint32(sel.UIDNext)
	if next == 0 {
		next = 1
	}
	note := ""
	switch {
	case !have:
		// A new mailbox or folder starts at its newest mail: a hook acts on
		// mail that arrives after it is on.
		cur = Cursor{SourceID: a.ID, Folder: folder, UIDValidity: sel.UIDValidity, LastUID: next - 1}
		if err := w.o.Sink.Mail(ctx, nil, cur); err != nil {
			return fmt.Errorf("save the cursor: %w", err)
		}
	case cur.UIDValidity != sel.UIDValidity:
		cur = Cursor{SourceID: a.ID, Folder: folder, UIDValidity: sel.UIDValidity, LastUID: next - 1}
		if err := w.o.Sink.Mail(ctx, nil, cur); err != nil {
			return fmt.Errorf("save the cursor: %w", err)
		}
		note = fmt.Sprintf("The folder %s was rebuilt on the server. Hooks act on mail from now on.", folder)
	default:
		n, err := w.fetchNew(ctx, c, folder, sel.UIDValidity, &cur, true)
		if err != nil {
			return err
		}
		note = CatchUpNote(n, why)
	}
	*alive = time.Now()
	w.set(StateWatching, mode, note)

	heartbeat := time.NewTicker(w.o.Heartbeat)
	defer heartbeat.Stop()
	refresh := w.o.Refresh
	if mode == ModePoll {
		refresh = w.o.Poll
	}
	for {
		var idle *imapclient.IdleCommand
		if mode == ModeIdle {
			w.count.Call(callIdle)
			if idle, err = c.Idle(); err != nil {
				return fmt.Errorf("idle: %w", err)
			}
		}
		timer := time.NewTimer(refresh)
		slept := false
	wait:
		for {
			select {
			case <-ctx.Done():
				timer.Stop()
				if idle != nil {
					_ = idle.Close()
				}
				return nil
			case <-c.Closed():
				timer.Stop()
				return errors.New("the server closed the connection")
			case <-updates:
				break wait
			case <-timer.C:
				break wait
			case now := <-heartbeat.C:
				if w.o.Slept(*alive, now) {
					slept = true
					break wait
				}
				*alive = now
			}
		}
		timer.Stop()
		if idle != nil {
			if err := idle.Close(); err != nil {
				return fmt.Errorf("stop idle: %w", err)
			}
			if err := idle.Wait(); err != nil {
				return fmt.Errorf("idle: %w", err)
			}
		}
		n, err := w.fetchNew(ctx, c, folder, sel.UIDValidity, &cur, slept)
		if err != nil {
			return err
		}
		*alive = time.Now()
		if slept {
			w.set(StateWatching, mode, CatchUpNote(n, AwaySlept))
		}
	}
}

const batch = 50

// fetchNew reads every message past the cursor, records the ones a hook
// matches, and moves the cursor. It returns how many new messages it read.
func (w *Watcher) fetchNew(ctx context.Context, c *imapclient.Client, folder string, validity uint32, cur *Cursor, caughtUp bool) (int, error) {
	a := w.o.Account
	set := imap.UIDSet{{Start: imap.UID(cur.LastUID + 1), Stop: 0}}
	w.count.Call(callList)
	msgs, err := c.Fetch(set, &imap.FetchOptions{UID: true, Envelope: true, InternalDate: true}).Collect()
	if err != nil {
		return 0, fmt.Errorf("list new mail in %s: %w", folder, err)
	}
	var fresh []*imapclient.FetchMessageBuffer
	for _, m := range msgs {
		if uint32(m.UID) > cur.LastUID {
			fresh = append(fresh, m)
		}
	}
	sort.Slice(fresh, func(i, j int) bool { return fresh[i].UID < fresh[j].UID })

	var events []hook.Event
	flush := func(last uint32) error {
		next := *cur
		next.LastUID = last
		if err := w.o.Sink.Mail(ctx, events, next); err != nil {
			return fmt.Errorf("record mail: %w", err)
		}
		*cur, events = next, nil
		return nil
	}
	rules := emailRules(w.o.Rules(), folder)
	for i, m := range fresh {
		head := hook.Event{Kind: hook.KindEmail, SourceID: a.ID, Folder: folder}
		if m.Envelope != nil && len(m.Envelope.From) > 0 {
			head.From = strings.ToLower(m.Envelope.From[0].Addr())
		}
		if len(matching(rules, head, false)) > 0 {
			e, err := w.fetchOne(c, folder, validity, m)
			if err != nil {
				return i, err
			}
			e.HookIDs = matching(rules, e, true)
			e.CaughtUp = caughtUp
			if len(e.HookIDs) > 0 {
				events = append(events, e)
			}
		}
		if (i+1)%batch == 0 || i == len(fresh)-1 {
			if err := flush(uint32(m.UID)); err != nil {
				return i, err
			}
		}
	}
	return len(fresh), nil
}

func (w *Watcher) fetchOne(c *imapclient.Client, folder string, validity uint32, m *imapclient.FetchMessageBuffer) (hook.Event, error) {
	section := &imap.FetchItemBodySection{Peek: true, Partial: &imap.SectionPartial{Offset: 0, Size: MaxFetch}}
	w.count.Call(callBody)
	got, err := c.Fetch(imap.UIDSetNum(m.UID), &imap.FetchOptions{UID: true, BodySection: []*imap.FetchItemBodySection{section}}).Collect()
	if err != nil {
		return hook.Event{}, fmt.Errorf("read a message in %s: %w", folder, err)
	}
	var raw []byte
	for _, g := range got {
		if g.UID == m.UID {
			raw = g.FindBodySection(section)
		}
	}
	return Parse(w.o.Account, folder, validity, uint32(m.UID), m.InternalDate, raw), nil
}

func emailRules(all []Rule, folder string) []Rule {
	var out []Rule
	for _, r := range all {
		if r.Rule.WatchedFolder() == folder {
			out = append(out, r)
		}
	}
	return out
}

// matching are the hooks whose rule matches, in order. Without the body,
// only who it is from counts.
func matching(rules []Rule, e hook.Event, body bool) []string {
	var ids []string
	for _, r := range rules {
		rule := r.Rule
		if !body {
			rule.Words = nil
		}
		if hook.Match(hook.KindEmail, rule, e) {
			ids = append(ids, r.HookID)
		}
	}
	return ids
}

// Presets are the mailboxes Settings offers. A preset's password goes only
// to its own host.
var Presets = map[string]Preset{
	"gmail":    {Name: "Gmail", Host: "imap.gmail.com", Port: 993, TrustedCheck: "mx.google.com", Help: "https://myaccount.google.com/apppasswords"},
	"icloud":   {Name: "iCloud", Host: "imap.mail.me.com", Port: 993, Help: "https://support.apple.com/en-us/102654"},
	"fastmail": {Name: "Fastmail", Host: "imap.fastmail.com", Port: 993, Help: "https://www.fastmail.help/hc/en-us/articles/360058752854"},
	"yahoo":    {Name: "Yahoo", Host: "imap.mail.yahoo.com", Port: 993, Help: "https://help.yahoo.com/kb/SLN15241.html"},
	"other":    {Name: "Other", Port: 993},
}

// Preset is one kind of mailbox.
type Preset struct {
	Name         string
	Host         string
	Port         int
	TrustedCheck string
	Help         string
}

// CheckAccount refuses a host a preset does not name, and anything but a
// bare host name and port.
func CheckAccount(preset, host string, port int) error {
	p, ok := Presets[preset]
	if !ok {
		return fmt.Errorf("%q is not a kind of mailbox Semper knows", preset)
	}
	if p.Host != "" && !strings.EqualFold(host, p.Host) {
		return fmt.Errorf("a %s mailbox is on %s, not %s", p.Name, p.Host, host)
	}
	if host == "" || strings.ContainsAny(host, "/:@?# ") {
		return fmt.Errorf("%q is not a host name. Type it like imap.example.org", host)
	}
	if port <= 0 || port > 65535 {
		return fmt.Errorf("%d is not a port", port)
	}
	return nil
}
