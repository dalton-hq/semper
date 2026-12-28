package botconn

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/dalton-hq/semper/internal/secrets"
	"github.com/dalton-hq/semper/internal/usage"
)

// MaxConnectors is how many connectors a person can add.
const MaxConnectors = 30

// How long things may take.
const (
	connectTime = 30 * time.Second // to connect and list the tools
	callTime    = 2 * time.Minute  // for one tool call
	idleTime    = 5 * time.Minute  // a connection without calls stays open this long
	signInTime  = 10 * time.Minute // for the person to finish a sign-in
)

// Options configures a Manager.
type Options struct {
	Store    Store
	Secrets  Secrets           // the OS keychain
	Registry *secrets.Registry // every token is registered here; default secrets.Default
	Log      *slog.Logger
	Now      func() time.Time
	Version  string       // Semper's version, as it tells a server
	Meter    *usage.Meter // counts every request; default usage.Default
}

// limits are the times above, shorter in tests.
type limits struct{ connect, call, idle, signIn time.Duration }

// Manager keeps the connectors, their connections and their sign-ins. It is
// safe for many goroutines.
type Manager struct {
	store Store
	keys  Secrets
	reg   *secrets.Registry
	log   *slog.Logger
	now   func() time.Time
	count usage.Counter
	lim   limits
	max   int64 // the largest answer, in bytes

	mcp  *mcp.Client
	net  *http.Transport
	ctx  context.Context // ends with Close
	end  context.CancelFunc
	busy sync.WaitGroup // operations, sign-ins and closing connections

	mu       sync.Mutex
	closed   bool
	onChange func(id string)
	entries  map[string]*entry
}

// entry is what is in memory about one connector.
type entry struct {
	id  string
	ctx context.Context // ends when the connector is removed, or with Close
	end context.CancelFunc

	dialing    gate // held while its connection is made or replaced
	refreshing gate // held while its sign-in is renewed
	saving     sync.Mutex

	// Guarded by Manager.mu.
	gone   bool
	loaded bool // cred is what the keychain has
	cred   *credential
	gen    int // grows with every new cred
	state  State
	why    string
	line   *line
	signIn *signIn
	asked  []string // the WWW-Authenticate of a refused call, for a later sign-in
}

// line is an open connection to a connector.
type line struct {
	s     *mcp.ClientSession
	tools []Tool // what the server said it has when this connection opened
	// Guarded by Manager.mu.
	uses    int
	retired bool // closes when its last call ends
	idle    *time.Timer
}

// gate is a lock that a context can stop waiting for.
type gate chan struct{}

func (g gate) lock(ctx context.Context) error {
	select {
	case g <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (g gate) unlock() { <-g }

// New returns a manager. Close it when done.
func New(o Options) *Manager {
	if o.Registry == nil {
		o.Registry = secrets.Default
	}
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Version == "" {
		o.Version = "dev"
	}
	m := &Manager{
		store: o.Store, keys: o.Secrets, reg: o.Registry, log: o.Log, now: o.Now,
		count: usage.Counter{Meter: o.Meter, Tool: UsageTool},
		lim:   limits{connect: connectTime, call: callTime, idle: idleTime, signIn: signInTime},
		max:   maxBody, net: newTransport(), entries: map[string]*entry{},
	}
	m.ctx, m.end = context.WithCancel(context.Background())
	m.mcp = mcp.NewClient(&mcp.Implementation{Name: "semper", Title: "Semper", Version: o.Version}, &mcp.ClientOptions{
		// Semper offers a server nothing: no sampling, no forms, no folders.
		Capabilities: &mcp.ClientCapabilities{},
		// Left on, the SDK would send a tool call again to answer a server's
		// question in the middle of it.
		MultiRoundTrip: &mcp.MultiRoundTripOptions{Disabled: true},
		// Its log lines can quote a server. Semper writes its own.
		Logger: slog.New(slog.DiscardHandler),
	})
	return m
}

// Format prints the manager without what it holds.
func (m *Manager) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, "botconn.Manager") }

// OnChange sets who to tell, by id, when a connector's state or tools
// changed. It is called without a lock held, from any goroutine.
func (m *Manager) OnChange(f func(id string)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onChange = f
}

func (m *Manager) changed(id string) {
	m.mu.Lock()
	f := m.onChange
	m.mu.Unlock()
	if f != nil {
		f(id)
	}
}

// Close ends every sign-in, call and connection. A call that was on its way
// has an unknown outcome.
func (m *Manager) Close() {
	m.mu.Lock()
	m.closed = true
	for _, e := range m.entries {
		m.hangUpLocked(e)
	}
	m.mu.Unlock()
	m.end()
	done := make(chan struct{})
	go func() { m.busy.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(6 * time.Second): // the SDK gives a server 5 s to hear that a connection ends
	}
	m.net.CloseIdleConnections()
}

// begin counts one operation, so that Close waits for what it leaves behind.
// It is an error after Close. An operation that began ends with m.busy.Done.
func (m *Manager) begin() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return &trouble{say: "Semper is closing. Try again when it runs.", kind: ErrNoAnswer}
	}
	m.busy.Add(1)
	return nil
}

// ---------- the list ----------

// List returns every connector, oldest first.
func (m *Manager) List(ctx context.Context) ([]Connector, error) {
	rows, err := m.store.All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Connector, len(rows))
	for i, r := range rows {
		out[i] = m.shown(r)
	}
	return out, nil
}

// Get returns the connectors with these ids, in their order. An id that is
// no connector is skipped.
func (m *Manager) Get(ctx context.Context, ids []string) ([]Connector, error) {
	rows, err := m.store.All(ctx)
	if err != nil {
		return nil, err
	}
	by := make(map[string]Row, len(rows))
	for _, r := range rows {
		by[r.ID] = r
	}
	out := []Connector{}
	for _, id := range ids {
		if r, ok := by[id]; ok {
			out = append(out, m.shown(r))
		}
	}
	return out, nil
}

// shown is a row with its state.
func (m *Manager) shown(r Row) Connector {
	state, why := m.state(r, m.entry(r.ID))
	return Connector{ID: r.ID, Name: r.Name, URL: r.URL, Auth: r.Auth, State: state, Why: strings.ReplaceAll(why, it, r.Name),
		AskAll: r.AskAll, Tools: r.Tools, CheckedAt: r.CheckedAt}
}

// state is whether a connector can be used: what the last call or check
// said, or, before any, whether the keychain has what it needs.
func (m *Manager) state(r Row, e *entry) (State, string) {
	m.mu.Lock()
	state, why := e.state, e.why
	m.mu.Unlock()
	if state != "" {
		return state, why
	}
	if r.Auth == AuthNone {
		return Ready, ""
	}
	c, err := m.credential(r, e)
	switch {
	case err != nil:
		return Failed, err.Error()
	case c != nil:
		return Ready, ""
	case r.Auth == AuthToken:
		return SignedOut, "Your keychain has no token for " + it + ". Give it one."
	}
	return SignedOut, "Sign in to " + it + " to use it."
}

// credential is a connector's token or sign-in, read from the keychain once.
// nil: there is none.
func (m *Manager) credential(r Row, e *entry) (*credential, error) {
	e.saving.Lock()
	defer e.saving.Unlock()
	m.mu.Lock()
	c, loaded := e.cred, e.loaded
	m.mu.Unlock()
	if loaded || r.Auth == AuthNone {
		return c, nil
	}
	v, err := m.keys.Get(Item(r.ID))
	if errors.Is(err, secrets.ErrNotFound) {
		c = nil
	} else if err != nil {
		m.log.Warn("read a connector's keychain item", "connector", r.ID, "error", causeText(err, m.reg))
		return nil, &trouble{say: "Semper could not read its token from your keychain. Unlock the keychain, then check " + it + " again.", name: r.Name}
	} else if c, err = decodeCredential(v); err != nil {
		m.log.Warn("read a connector's keychain item", "connector", r.ID, "error", err)
		c = nil
	}
	if c != nil {
		c.register(m.reg)
		// The database names the address and the keychain names who it is for.
		// If they disagree, the token stays home.
		if to, err := parseAddress(r.URL); err != nil || c.For != to.origin() {
			c = nil
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !e.loaded {
		e.cred, e.loaded = c, true
		e.gen++
	}
	return e.cred, nil
}

// entry is what is in memory about a connector, made when first asked for.
func (m *Manager) entry(id string) *entry {
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.entries[id]
	if e == nil {
		e = m.newEntry(id)
		m.entries[id] = e
	}
	return e
}

func (m *Manager) newEntry(id string) *entry {
	e := &entry{id: id, dialing: make(gate, 1), refreshing: make(gate, 1)}
	e.ctx, e.end = context.WithCancel(m.ctx)
	return e
}

// note keeps what an attempt said about a connector, and tells the daemon
// when that is new.
func (m *Manager) note(e *entry, state State, why string) {
	if state == "" {
		return
	}
	m.mu.Lock()
	same := e.state == state && e.why == why
	// A connector nobody asked about is ready until something says otherwise.
	quiet := e.state == "" && state == Ready
	if !e.gone {
		e.state, e.why = state, why
	}
	gone := e.gone
	m.mu.Unlock()
	if !same && !quiet && !gone {
		m.changed(e.id)
	}
}

// errMoved: what was to be kept is no longer wanted: something newer is.
var errMoved = errors.New("something newer took its place")

// keep replaces a connector's credential (nil: none) in the keychain and in
// memory, and, with auth, how the database says it signs in. All of it under
// one lock, so a sign-in, a refresh and a new token never mix. still, when
// not nil, says whether it is still wanted; it runs with m.mu held. When
// saving fails, the old one stays.
func (m *Manager) keep(e *entry, c *credential, auth string, still func() bool) error {
	e.saving.Lock()
	defer e.saving.Unlock()
	m.mu.Lock()
	old, ok := e.cred, !e.gone && (still == nil || still())
	m.mu.Unlock()
	if !ok {
		return errMoved
	}
	if c == nil {
		if err := m.keys.Delete(Item(e.id)); err != nil && !errors.Is(err, secrets.ErrNotFound) {
			m.log.Warn("delete a connector's keychain item", "connector", e.id, "error", causeText(err, m.reg))
			return &trouble{say: "Semper could not delete its token from your keychain. Unlock the keychain and try again.", kind: ErrNoAnswer}
		}
	} else {
		c.register(m.reg)
		if err := save(m.keys, e.id, c); err != nil {
			m.log.Warn("save a connector's keychain item", "connector", e.id, "error", causeText(err, m.reg))
			return &trouble{say: "Semper could not save it in your keychain. Unlock the keychain and try again.", kind: ErrNoAnswer}
		}
	}
	if auth != "" {
		if ok, err := m.store.Change(m.ctx, e.id, Change{Auth: &auth}); err != nil || !ok {
			if old != nil {
				_ = save(m.keys, e.id, old)
			} else {
				_ = m.keys.Delete(Item(e.id))
			}
			return &trouble{say: "Semper could not save how it signs in to " + it + ". Try again.", kind: ErrNoAnswer, cause: err}
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	e.cred, e.loaded = c, true
	e.gen++
	return nil
}

// ---------- adding and changing ----------

// Add connects to a server, lists its tools and keeps it. With no token, a
// server that asks for a sign-in is kept signed out: SignIn is next. Anything
// else that goes wrong is an error in words, and nothing is kept.
func (m *Manager) Add(ctx context.Context, name, url, token string) (Connector, error) {
	if err := m.begin(); err != nil {
		return Connector{}, err
	}
	defer m.busy.Done()
	name, err := cleanName(name)
	if err != nil {
		return Connector{}, err
	}
	to, err := parseAddress(url)
	if err != nil {
		return Connector{}, err
	}
	if token, err = cleanToken(token); err != nil {
		return Connector{}, err
	}
	full := input("You have " + strconv.Itoa(MaxConnectors) + " connectors, which is the most. Remove one first.")
	if rows, err := m.store.All(ctx); err != nil {
		return Connector{}, err
	} else if len(rows) >= MaxConnectors {
		return Connector{}, full
	}
	row := Row{ID: "conn_" + strings.ToLower(rand.Text()[:16]), Name: name, URL: to.url, Auth: AuthNone, CreatedAt: m.now()}
	e := m.newEntry(row.ID)
	e.loaded = true
	kept := false
	defer func() {
		if !kept {
			e.end()
		}
	}()
	var cred *credential
	if token != "" {
		row.Auth = AuthToken
		cred = &credential{For: to.origin(), Token: secret(token)}
		cred.register(m.reg)
	}
	l, tools, bad := m.dial(ctx, row, to, holding(cred))
	switch {
	case bad == nil:
		row.Tools, row.CheckedAt = tools, m.now()
		e.state = Ready
	case token == "" && bad.status == http.StatusUnauthorized:
		if _, no := m.discover(ctx, to, bad.challenge); no != nil {
			return Connector{}, no.as(name, ErrNoAnswer, "Nothing was added.")
		}
		row.Auth, e.state, e.why = AuthOAuth, SignedOut, "Sign in to "+it+" to use it."
	default:
		m.logTrouble("add a connector", row.ID, to, bad.trouble)
		return Connector{}, bad.as(name, ErrNoAnswer, "Nothing was added.")
	}
	drop := func() {
		if l != nil {
			m.mu.Lock()
			m.retireLocked(l)
			m.mu.Unlock()
		}
	}
	if cred != nil {
		if err := m.keep(e, cred, "", nil); err != nil {
			drop()
			return Connector{}, err
		}
	}
	ok, err := m.store.Add(ctx, row, MaxConnectors)
	if err != nil || !ok {
		if cred != nil {
			_ = m.keep(e, nil, "", nil)
		}
		drop()
		if err == nil {
			err = full
		}
		return Connector{}, err
	}
	kept = true
	m.mu.Lock()
	m.entries[row.ID] = e
	if l != nil {
		m.holdLocked(e, l)
	}
	m.mu.Unlock()
	m.log.Info("connector added", "connector", row.ID, "host", to.shown(), "auth", row.Auth, "tools", len(row.Tools))
	m.changed(row.ID)
	return m.shown(row), nil
}

// SetRequest is what to change of a connector.
type SetRequest struct {
	Name   *string
	AskAll *bool
	// Check connects and lists the tools again. A connector that does not
	// answer is no error: its State and Why say so.
	Check bool
	// Token is a new token in place of what it signed in with. It is tried
	// first; a refused one is an error, and nothing changes.
	Token string
}

// Set changes a connector.
func (m *Manager) Set(ctx context.Context, id string, r SetRequest) (Connector, error) {
	if err := m.begin(); err != nil {
		return Connector{}, err
	}
	defer m.busy.Done()
	row, to, e, err := m.find(ctx, id)
	if err != nil {
		return Connector{}, err
	}
	ch := Change{AskAll: r.AskAll}
	if r.Name != nil {
		name, err := cleanName(*r.Name)
		if err != nil {
			return Connector{}, err
		}
		ch.Name, row.Name = &name, name
	}
	token, err := cleanToken(r.Token)
	if err != nil {
		return Connector{}, err
	}
	switch {
	case token != "":
		cred := &credential{For: to.origin(), Token: secret(token)}
		cred.register(m.reg)
		trial := row
		trial.Auth = AuthToken
		l, tools, bad := m.dial(ctx, trial, to, holding(cred))
		if bad != nil {
			m.logTrouble("try a connector's new token", id, to, bad.trouble)
			return Connector{}, bad.as(row.Name, ErrNoAnswer, "Nothing was changed.")
		}
		m.stopSignIn(e, errReplaced)
		if err := m.keep(e, cred, AuthToken, nil); err != nil {
			m.closeLine(l)
			return Connector{}, named(err, row.Name)
		}
		now := m.now()
		ch.Tools, ch.CheckedAt = &tools, &now
		m.swap(e, l)
		m.note(e, Ready, "")
	case r.Check:
		tools, auth := m.check(ctx, row, to, e)
		if tools != nil {
			now := m.now()
			ch.Tools, ch.CheckedAt = &tools, &now
		}
		if auth != row.Auth {
			ch.Auth = &auth
		}
	}
	if ch != (Change{}) {
		ok, err := m.store.Change(ctx, id, ch)
		if err != nil {
			return Connector{}, err
		}
		if !ok {
			return Connector{}, ErrNotFound
		}
		m.changed(id)
	}
	row, ok, err := m.store.One(ctx, id)
	if err != nil {
		return Connector{}, err
	}
	if !ok {
		return Connector{}, ErrNotFound
	}
	return m.shown(row), nil
}

// check connects anew and lists the tools. nil tools: it did not work, and
// the connector's state says why. auth is how it signs in now: a server that
// was open can start to ask.
func (m *Manager) check(ctx context.Context, row Row, to target, e *entry) (tools []Tool, auth string) {
	auth = row.Auth
	c, err := m.credential(row, e)
	if err != nil {
		return nil, auth // state says it
	}
	if c == nil && auth != AuthNone {
		return nil, auth
	}
	l, tools, bad := m.dial(ctx, row, to, m.held(row, to, e))
	if bad == nil {
		m.swap(e, l)
		m.note(e, Ready, "")
		return tools, auth
	}
	m.logTrouble("check a connector", row.ID, to, bad.trouble)
	if auth == AuthNone && bad.status == http.StatusUnauthorized {
		auth = m.nowAsks(ctx, to, e, bad.challenge)
		return nil, auth
	}
	m.note(e, bad.state, bad.say)
	return nil, auth
}

// nowAsks is for a connector that was open and now answers 401: whether it
// wants a sign-in Semper can do, or a token.
func (m *Manager) nowAsks(ctx context.Context, to target, e *entry, challenge []string) string {
	m.mu.Lock()
	e.asked = challenge
	m.mu.Unlock()
	if _, no := m.discover(ctx, to, challenge); no != nil {
		m.note(e, SignedOut, no.say)
		return AuthNone
	}
	m.note(e, SignedOut, it+" now wants you to sign in. Sign in to use it.")
	return AuthOAuth
}

// Remove forgets a connector: its keychain item, its connection, a sign-in
// that is open, and its row.
func (m *Manager) Remove(ctx context.Context, id string) error {
	if err := m.begin(); err != nil {
		return err
	}
	defer m.busy.Done()
	row, ok, err := m.store.One(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotFound
	}
	e := m.entry(id)
	if err := m.keep(e, nil, "", nil); err != nil {
		return named(err, row.Name)
	}
	// From here nothing writes its keychain item again: keep looks at gone
	// under the same lock.
	e.saving.Lock()
	m.mu.Lock()
	e.gone = true
	m.hangUpLocked(e)
	delete(m.entries, id)
	m.mu.Unlock()
	err = m.keys.Delete(Item(id)) // a refresh may have saved one in between
	e.saving.Unlock()
	if err != nil && !errors.Is(err, secrets.ErrNotFound) {
		m.log.Warn("delete a connector's keychain item", "connector", id, "error", causeText(err, m.reg))
	}
	e.end()
	ok, err = m.store.Remove(ctx, id)
	m.mu.Lock()
	delete(m.entries, id) // a list may have asked for it in between
	m.mu.Unlock()
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotFound
	}
	m.log.Info("connector removed", "connector", id)
	m.changed(id)
	return nil
}

// find reads one connector and its address.
func (m *Manager) find(ctx context.Context, id string) (Row, target, *entry, error) {
	row, ok, err := m.store.One(ctx, id)
	if err != nil {
		return Row{}, target{}, nil, err
	}
	if !ok {
		return Row{}, target{}, nil, ErrNotFound
	}
	to, err := parseAddress(row.URL)
	if err != nil {
		return Row{}, target{}, nil, err
	}
	return row, to, m.entry(id), nil
}

// ---------- connections ----------

// failure is a trouble, with what the server said about signing in.
type failure struct {
	*trouble
	status    int
	challenge []string
}

// holding gives the door one fixed credential, or none.
func holding(c *credential) *bearer {
	return &bearer{token: c.bearer}
}

// held gives the door the connector's credential as it is at each request,
// and renews a sign-in the server does not take.
func (m *Manager) held(row Row, to target, e *entry) *bearer {
	b := &bearer{token: func() secret {
		m.mu.Lock()
		defer m.mu.Unlock()
		return e.cred.bearer()
	}}
	if row.Auth == AuthOAuth {
		b.again = func(ctx context.Context, used secret) error { return m.refresh(ctx, to, e, used) }
	}
	return b
}

// dial opens a connection and reads the tools. It always does: what a tool is
// marked as decides if the person is asked, and the SDK makes the headers some
// tools want (x-mcp-header) only from a list read on the same connection.
func (m *Manager) dial(ctx context.Context, row Row, to target, b *bearer) (*line, []Tool, *failure) {
	f := &flight{limit: m.lim.connect}
	ctx, cancel := context.WithTimeout(withFlight(ctx, f), m.lim.connect)
	defer cancel()
	defer context.AfterFunc(m.ctx, cancel)()
	s, err := m.mcp.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:             to.url,
		HTTPClient:           &http.Client{Transport: &door{to: to, next: m.net, max: m.max, count: m.count}, CheckRedirect: noRedirect},
		OAuthHandler:         b,
		DisableStandaloneSSE: true, // Semper asks; it does not listen
		MaxEventSize:         int(m.max) + 1<<10,
	}, nil)
	var tools []Tool
	if err == nil {
		var left int
		if tools, left, err = listTools(ctx, s, m.reg); err != nil {
			m.closeLine(&line{s: s})
		} else if left > 0 {
			m.log.Warn("left out some of a connector's tools", "connector", row.ID, "left_out", left, "kept", len(tools))
		}
	}
	if err != nil {
		seen := f.seen()
		t := m.explain(to, row.Auth, f, err)
		t.name = row.Name
		return nil, nil, &failure{trouble: t, status: seen.status, challenge: seen.challenge}
	}
	return &line{s: s, tools: tools}, tools, nil
}

// take returns an open connection for one call, and whether it was open
// before. release gives it back.
func (m *Manager) take(ctx context.Context, row Row, to target, e *entry) (*line, bool, *failure) {
	if l := m.open(e); l != nil {
		return l, true, nil
	}
	if err := e.dialing.lock(ctx); err != nil {
		return nil, false, &failure{trouble: &trouble{say: "Stopped before " + it + " answered.", name: row.Name, cause: err}}
	}
	defer e.dialing.unlock()
	if l := m.open(e); l != nil {
		return l, true, nil
	}
	l, tools, bad := m.dial(ctx, row, to, m.held(row, to, e))
	if bad != nil {
		return nil, false, bad
	}
	m.keepTools(ctx, row, tools)
	m.mu.Lock()
	defer m.mu.Unlock()
	l.uses = 1
	if e.gone || m.closed {
		l.retired = true // closes when this call gives it back
	} else {
		m.putLocked(e, l)
	}
	return l, false, nil
}

// keepTools keeps a list that changed since the last one.
func (m *Manager) keepTools(ctx context.Context, row Row, tools []Tool) {
	was, _ := json.Marshal(row.Tools)
	is, _ := json.Marshal(tools)
	if bytes.Equal(was, is) {
		return
	}
	now := m.now()
	ok, err := m.store.Change(ctx, row.ID, Change{Tools: &tools, CheckedAt: &now})
	if err != nil {
		// The call goes by the new list all the same (Call).
		m.log.Warn("keep a connector's new list of tools", "connector", row.ID, "error", causeText(err, m.reg))
	}
	if ok {
		m.changed(row.ID)
	}
}

// open is the connector's open connection, taken for one more call.
func (m *Manager) open(e *entry) *line {
	m.mu.Lock()
	defer m.mu.Unlock()
	l := e.line
	if l == nil {
		return nil
	}
	l.uses++
	if l.idle != nil {
		l.idle.Stop()
	}
	return l
}

// release ends one call on a connection. A broken one takes no more calls.
func (m *Manager) release(e *entry, l *line, broken bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l.uses--
	if broken {
		l.retired = true
		if e.line == l {
			e.line = nil
		}
	}
	m.restLocked(e, l)
}

// restLocked closes a connection nobody uses: now when it is retired, or
// after a while without a call.
func (m *Manager) restLocked(e *entry, l *line) {
	switch {
	case l.uses > 0:
	case l.retired:
		m.closeLine(l)
	default:
		l.idle = time.AfterFunc(m.lim.idle, func() {
			m.mu.Lock()
			defer m.mu.Unlock()
			if e.line == l && l.uses == 0 {
				e.line = nil
				m.closeLine(l)
			}
		})
	}
}

// putLocked makes l the connector's connection. The one before it closes when
// its last call ends.
func (m *Manager) putLocked(e *entry, l *line) {
	if old := e.line; old != nil && old != l {
		m.retireLocked(old)
	}
	e.line = l
}

func (m *Manager) retireLocked(l *line) {
	if l.idle != nil {
		l.idle.Stop()
	}
	l.retired = true
	if l.uses == 0 {
		m.closeLine(l)
	}
}

// holdLocked keeps an unused connection open for the next call.
func (m *Manager) holdLocked(e *entry, l *line) {
	if e.gone || m.closed {
		m.closeLine(l)
		return
	}
	m.putLocked(e, l)
	m.restLocked(e, l)
}

func (m *Manager) swap(e *entry, l *line) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.holdLocked(e, l)
}

// hangUpLocked ends a connector's connection and its sign-in.
func (m *Manager) hangUpLocked(e *entry) {
	if l := e.line; l != nil {
		e.line = nil
		m.retireLocked(l)
	}
	if s := e.signIn; s != nil {
		e.signIn = nil
		s.stop(nil)
	}
}

// closeLine says goodbye to the server in the background: it takes up to 5 s
// when the server does not answer.
func (m *Manager) closeLine(l *line) {
	m.busy.Go(func() { _ = l.s.Close() })
}

// ---------- calls ----------

// The JSON-RPC errors with which a server refuses a call before it runs it: a
// method or tool it does not have, an input it does not take, and the MCP
// checks of a request's headers and version. "Parse error" and "invalid
// request" are not here: Semper's calls are well formed, so a server that says
// so speaks of something else, maybe from inside the tool.
var refusals = map[int64]bool{
	jsonrpc.CodeMethodNotFound: true, jsonrpc.CodeInvalidParams: true,
	mcp.CodeHeaderMismatch: true, mcp.CodeMissingRequiredClientCapabilities: true, mcp.CodeUnsupportedProtocolVersion: true,
}

// Call runs one tool, with input exactly as given, and returns its answer. It
// sends the call at most once: again only when the server refused it with a
// 401 and Semper got a new token.
//
// An error that is ErrNotSent means nothing ran. Any other error means the
// call may have run.
func (m *Manager) Call(ctx context.Context, id, tool string, input json.RawMessage) (Result, error) {
	if m.begin() != nil {
		return Result{}, &trouble{say: "Semper is closing. " + nothingRan, kind: ErrNotSent}
	}
	defer m.busy.Done()
	row, to, e, err := m.find(ctx, id)
	if err != nil {
		return Result{}, err
	}
	refuse := func(say string) (Result, error) {
		return Result{}, &trouble{say: say, name: row.Name, kind: ErrNotSent}
	}
	theTool := func(t Tool) bool { return t.Name == tool }
	none := it + " has no tool called " + shorten(tool, 128) + ". " + nothingRan
	was := slices.IndexFunc(row.Tools, theTool)
	if was < 0 {
		return refuse(none)
	}
	input, ok := toolInput(input)
	if !ok {
		return refuse("The input of a tool is a JSON object, and this is not one. " + nothingRan)
	}
	if state, why := m.state(row, e); state == SignedOut {
		return refuse(why + " " + nothingRan)
	}
	if bad := m.fresh(ctx, row, to, e); bad != nil {
		m.logTrouble("call a tool", id, to, bad)
		m.note(e, bad.state, bad.say)
		return Result{}, bad.as(row.Name, ErrNotSent, nothingRan)
	}

	// Stop with the connector, the manager or the caller.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(e.ctx, cancel)()

	for {
		l, reused, bad := m.take(ctx, row, to, e)
		if bad != nil {
			m.logTrouble("connect to a connector", id, to, bad.trouble)
			m.refused(ctx, row, to, e, bad)
			return Result{}, bad.as(row.Name, ErrNotSent, nothingRan)
		}
		// The caller went by the list Semper had. This connection's may be newer.
		is := slices.IndexFunc(l.tools, theTool)
		if is < 0 || row.Tools[was].Reads && !l.tools[is].Reads {
			m.release(e, l, false)
			if is < 0 {
				return refuse(none)
			}
			return refuse(it + " changed this tool: it no longer says that it only reads. " + nothingRan + " Try again.")
		}
		f := &flight{limit: m.lim.call, call: true, told: make(chan struct{})}
		res, stopped, err := m.send(ctx, l, f, tool, input)
		seen := f.seen()
		var said *jsonrpc.Error
		answered := err == nil || errors.As(err, &said) && fromServer(said.Code) && seen.status < 300
		if stopped {
			m.holdUntilTold(e, l, f)
		}
		m.release(e, l, !answered && ctx.Err() == nil)
		switch {
		case err == nil && res.NeedsInput():
			return Result{}, &trouble{say: it + " asked a question in the middle of the call, which Semper does not answer. " + mayHaveRun, name: row.Name}
		case err == nil:
			m.note(e, Ready, "")
			return answerOf(res, m.reg), nil
		case reused && !f.left() && ctx.Err() == nil:
			continue // the connection had ended before the call left on it: open a new one
		}
		return Result{}, m.unanswered(ctx, row, to, e, f, err)
	}
}

// send makes the one request of a call. stopped: it ended because of its time
// or its caller, and the server may still be at work.
func (m *Manager) send(ctx context.Context, l *line, f *flight, tool string, input json.RawMessage) (res *mcp.CallToolResult, stopped bool, err error) {
	ctx, cancel := context.WithTimeout(withFlight(ctx, f), m.lim.call)
	defer cancel()
	res, err = l.s.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: input})
	return res, err != nil && ctx.Err() != nil, err
}

// tellTime is how long a connection waits for its server to hear that a call
// was stopped.
const tellTime = 2 * time.Second

// holdUntilTold keeps a stopped call's connection until the SDK has told the
// server, which it does on its own time. Without this the connection could
// end first, and the server would work on for nobody.
func (m *Manager) holdUntilTold(e *entry, l *line, f *flight) {
	m.mu.Lock()
	l.uses++
	m.mu.Unlock()
	m.busy.Go(func() {
		wait := time.NewTimer(tellTime)
		defer wait.Stop()
		select {
		case <-f.told:
		case <-wait.C:
		}
		m.release(e, l, false)
	})
}

// left reports whether the call was handed to the network at all.
func (f *flight) left() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.launched
}

// unanswered says what a call without an answer means.
func (m *Manager) unanswered(ctx context.Context, row Row, to target, e *entry, f *flight, err error) error {
	seen := f.seen()
	t := m.explain(to, row.Auth, f, err)
	m.logTrouble("call a tool", row.ID, to, t)
	var said *jsonrpc.Error
	switch {
	case !seen.mayHaveRun: // it never got a connection, or it got a 401
		m.refused(ctx, row, to, e, &failure{trouble: t, status: seen.status, challenge: seen.challenge})
		return t.as(row.Name, ErrNotSent, nothingRan)
	case errors.As(err, &said) && refusals[said.Code]:
		m.note(e, Ready, "") // it answered
		return (&trouble{say: it + " did not take the call: " + quoted(said.Message, m.reg) + "."}).as(row.Name, ErrNotSent, nothingRan)
	case seen.status == http.StatusNotFound && seen.session:
		// The MCP spec: a 404 to a request that names a session means that
		// session is over. The next call opens a new one.
		return (&trouble{say: it + " had closed the connection. Try again."}).as(row.Name, ErrNotSent, nothingRan)
	case seen.status == http.StatusForbidden && lacksScope(seen.challenge):
		m.note(e, SignedOut, t.say)
		return t.as(row.Name, ErrNotSent, nothingRan)
	case errors.As(err, &said) && fromServer(said.Code) && seen.trouble == nil:
		m.note(e, Ready, "")
	default:
		m.note(e, t.state, t.say)
	}
	return t.as(row.Name, nil, mayHaveRun)
}

// refused keeps what a refusal says about the connector.
func (m *Manager) refused(ctx context.Context, row Row, to target, e *entry, bad *failure) {
	if row.Auth == AuthNone && bad.status == http.StatusUnauthorized {
		if auth := m.nowAsks(ctx, to, e, bad.challenge); auth != row.Auth {
			if _, err := m.store.Change(context.WithoutCancel(ctx), row.ID, Change{Auth: &auth}); err != nil {
				m.log.Warn("keep how a connector signs in", "connector", row.ID, "error", causeText(err, m.reg))
			}
		}
		return
	}
	m.note(e, bad.state, bad.say)
}

func (m *Manager) logTrouble(doing, id string, to target, t *trouble) {
	m.log.Warn(doing, "connector", id, "host", to.shown(), "said", m.reg.Scrub(t.Error()), "cause", causeText(t.cause, m.reg))
}
