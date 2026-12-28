package oauth

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
)

// Client is an OAuth client: registered (KindDCR) or known by its metadata
// document's address (KindCIMD).
type Client struct {
	ID           string
	Provider     provider.ID
	Kind         string
	Name         string
	RedirectURIs []string
	CreatedAt    time.Time
}

// Client kinds.
const (
	KindDCR  = "dcr"
	KindCIMD = "cimd"
)

// Grant is one connection the person approved in Semper.
type Grant struct {
	ID           string
	Provider     provider.ID
	ClientID     string
	ClientName   string
	RedirectHost string
	CreatedAt    time.Time
	LastUsedAt   time.Time // zero: never used
	RevokedAt    time.Time // zero: live
}

// Live reports whether the grant is not revoked.
func (g Grant) Live() bool { return g.RevokedAt.IsZero() }

// Token is an access or refresh token, by its hash only.
type Token struct {
	Hash      string
	GrantID   string
	Kind      string
	ExpiresAt time.Time
	UsedAt    time.Time // a refresh token once rotated
}

// Token kinds.
const (
	KindAccess  = "access"
	KindRefresh = "refresh"
)

// Store keeps clients, grants and tokens. It never sees a token itself.
type Store interface {
	AddClient(ctx context.Context, c Client) error
	Client(ctx context.Context, id string) (Client, bool, error)
	// TrimClients keeps platform p's newest n registered clients, and those a
	// grant names: the others go, the oldest first.
	TrimClients(ctx context.Context, p provider.ID, n int) error
	// PruneClients drops registered clients made before t that no grant names.
	PruneClients(ctx context.Context, before time.Time) error

	AddGrant(ctx context.Context, g Grant) error
	Grant(ctx context.Context, id string) (Grant, bool, error)
	// Grants are the live grants of a platform, oldest first.
	Grants(ctx context.Context, p provider.ID) ([]Grant, error)
	RevokeGrant(ctx context.Context, id string, at time.Time) error
	TouchGrant(ctx context.Context, id string, at time.Time) error
	// LastUsed is the newest use of any grant of a platform, revoked ones
	// too: zero when none was ever used.
	LastUsed(ctx context.Context, p provider.ID) (time.Time, error)

	// NameHolder is the connection that last used an agent's name on p.
	NameHolder(ctx context.Context, p provider.ID, name string) (grant string, ok bool, err error)
	// HoldName makes a name the connection's.
	HoldName(ctx context.Context, p provider.ID, name, grant string) error

	AddToken(ctx context.Context, t Token) error
	Token(ctx context.Context, hash string) (Token, bool, error)
	// UseToken marks a refresh token used, once: false when it already was.
	UseToken(ctx context.Context, hash string, at time.Time) (bool, error)
	// PruneTokens drops tokens that expired before t.
	PruneTokens(ctx context.Context, before time.Time) error
}

// ---------- in memory: tests and the demo ----------

// MemStore keeps everything in memory.
type MemStore struct {
	mu      sync.Mutex
	clients map[string]Client
	grants  map[string]Grant
	tokens  map[string]Token
	names   map[[2]string]string // platform and name -> grant
}

// NewMemStore returns an empty store.
func NewMemStore() *MemStore {
	return &MemStore{clients: map[string]Client{}, grants: map[string]Grant{}, tokens: map[string]Token{}, names: map[[2]string]string{}}
}

func (m *MemStore) AddClient(_ context.Context, c Client) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c.RedirectURIs = slices.Clone(c.RedirectURIs)
	m.clients[c.ID] = c
	return nil
}

func (m *MemStore) Client(_ context.Context, id string) (Client, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.clients[id]
	return c, ok, nil
}

func (m *MemStore) TrimClients(_ context.Context, p provider.ID, n int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	named := m.namedLocked()
	var ids []string // registered for p, newest first
	for id, c := range m.clients {
		if c.Kind == KindDCR && c.Provider == p {
			ids = append(ids, id)
		}
	}
	slices.SortFunc(ids, func(a, b string) int {
		return cmp.Or(m.clients[b].CreatedAt.Compare(m.clients[a].CreatedAt), cmp.Compare(b, a))
	})
	for _, id := range ids[min(n, len(ids)):] {
		if !named[id] {
			delete(m.clients, id)
		}
	}
	return nil
}

// namedLocked are the clients a grant names. Holds m.mu.
func (m *MemStore) namedLocked() map[string]bool {
	named := map[string]bool{}
	for _, g := range m.grants {
		named[g.ClientID] = true
	}
	return named
}

func (m *MemStore) PruneClients(_ context.Context, before time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	named := m.namedLocked()
	for id, c := range m.clients {
		if c.Kind == KindDCR && c.CreatedAt.Before(before) && !named[id] {
			delete(m.clients, id)
		}
	}
	return nil
}

func (m *MemStore) AddGrant(_ context.Context, g Grant) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.grants[g.ID] = g
	return nil
}

func (m *MemStore) Grant(_ context.Context, id string) (Grant, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	g, ok := m.grants[id]
	return g, ok, nil
}

func (m *MemStore) Grants(_ context.Context, p provider.ID) ([]Grant, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Grant
	for _, g := range m.grants {
		if g.Provider == p && g.Live() {
			out = append(out, g)
		}
	}
	slices.SortFunc(out, func(a, b Grant) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return out, nil
}

func (m *MemStore) RevokeGrant(_ context.Context, id string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if g, ok := m.grants[id]; ok && g.Live() {
		g.RevokedAt = at
		m.grants[id] = g
	}
	for h, t := range m.tokens {
		if t.GrantID == id {
			delete(m.tokens, h)
		}
	}
	return nil
}

func (m *MemStore) TouchGrant(_ context.Context, id string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if g, ok := m.grants[id]; ok {
		g.LastUsedAt = at
		m.grants[id] = g
	}
	return nil
}

func (m *MemStore) LastUsed(_ context.Context, p provider.ID) (time.Time, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var last time.Time
	for _, g := range m.grants {
		if g.Provider == p && g.LastUsedAt.After(last) {
			last = g.LastUsedAt
		}
	}
	return last, nil
}

func (m *MemStore) AddToken(_ context.Context, t Token) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tokens[t.Hash] = t
	return nil
}

func (m *MemStore) Token(_ context.Context, hash string) (Token, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tokens[hash]
	return t, ok, nil
}

func (m *MemStore) UseToken(_ context.Context, hash string, at time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tokens[hash]
	if !ok || !t.UsedAt.IsZero() {
		return false, nil
	}
	t.UsedAt = at
	m.tokens[hash] = t
	return true, nil
}

func (m *MemStore) PruneTokens(_ context.Context, before time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for h, t := range m.tokens {
		if t.ExpiresAt.Before(before) {
			delete(m.tokens, h)
		}
	}
	return nil
}

// ---------- SQLite (migration 0026) ----------

// SQLStore keeps everything in Semper's database, through its own writer
// connection, as the app's sessions are (operational state, never replayed).
type SQLStore struct {
	Writer, Reader *sql.DB
}

var _ Store = SQLStore{}

func fromMS(v sql.NullInt64) time.Time {
	if !v.Valid {
		return time.Time{}
	}
	return time.UnixMilli(v.Int64).UTC()
}

// read never interrupts a read: a cancelled read can pin its connection to
// an old view (see api.SQLSessions).
func read(ctx context.Context) context.Context { return context.WithoutCancel(ctx) }

func (s SQLStore) AddClient(ctx context.Context, c Client) error {
	uris, err := json.Marshal(c.RedirectURIs)
	if err != nil {
		return err
	}
	_, err = s.Writer.ExecContext(ctx, `INSERT INTO connector_clients (client_id, provider, kind, name, redirect_uris, created_at)
		VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT (client_id) DO UPDATE SET name = excluded.name, redirect_uris = excluded.redirect_uris`,
		c.ID, string(c.Provider), c.Kind, c.Name, string(uris), c.CreatedAt.UnixMilli())
	if err != nil {
		return fmt.Errorf("keep an OAuth client: %w", err)
	}
	return nil
}

func (s SQLStore) Client(ctx context.Context, id string) (Client, bool, error) {
	var c Client
	var p, uris string
	var created int64
	err := s.Reader.QueryRowContext(read(ctx), `SELECT client_id, provider, kind, name, redirect_uris, created_at FROM connector_clients WHERE client_id = ?`, id).
		Scan(&c.ID, &p, &c.Kind, &c.Name, &uris, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return Client{}, false, nil
	}
	if err != nil {
		return Client{}, false, fmt.Errorf("read an OAuth client: %w", err)
	}
	c.Provider, c.CreatedAt = provider.ID(p), time.UnixMilli(created).UTC()
	if err := json.Unmarshal([]byte(uris), &c.RedirectURIs); err != nil {
		return Client{}, false, fmt.Errorf("read an OAuth client's redirect addresses: %w", err)
	}
	return c, true, nil
}

func (s SQLStore) TrimClients(ctx context.Context, p provider.ID, n int) error {
	_, err := s.Writer.ExecContext(ctx, `DELETE FROM connector_clients WHERE kind = 'dcr' AND provider = ?
		AND client_id NOT IN (SELECT client_id FROM connector_grants)
		AND client_id NOT IN (SELECT client_id FROM connector_clients WHERE kind = 'dcr' AND provider = ? ORDER BY created_at DESC, client_id DESC LIMIT ?)`,
		string(p), string(p), n)
	return err
}

func (s SQLStore) PruneClients(ctx context.Context, before time.Time) error {
	_, err := s.Writer.ExecContext(ctx, `DELETE FROM connector_clients WHERE kind = 'dcr' AND created_at < ?
		AND client_id NOT IN (SELECT client_id FROM connector_grants)`, before.UnixMilli())
	return err
}

func (s SQLStore) AddGrant(ctx context.Context, g Grant) error {
	_, err := s.Writer.ExecContext(ctx, `INSERT INTO connector_grants (id, provider, client_id, client_name, redirect_host, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		g.ID, string(g.Provider), g.ClientID, g.ClientName, g.RedirectHost, g.CreatedAt.UnixMilli())
	if err != nil {
		return fmt.Errorf("keep a connection: %w", err)
	}
	return nil
}

const grantCols = `id, provider, client_id, client_name, redirect_host, created_at, last_used_at, revoked_at`

func scanGrant(sc interface{ Scan(...any) error }) (Grant, error) {
	var g Grant
	var p string
	var created int64
	var used, revoked sql.NullInt64
	if err := sc.Scan(&g.ID, &p, &g.ClientID, &g.ClientName, &g.RedirectHost, &created, &used, &revoked); err != nil {
		return Grant{}, err
	}
	g.Provider, g.CreatedAt, g.LastUsedAt, g.RevokedAt = provider.ID(p), time.UnixMilli(created).UTC(), fromMS(used), fromMS(revoked)
	return g, nil
}

func (s SQLStore) Grant(ctx context.Context, id string) (Grant, bool, error) {
	g, err := scanGrant(s.Reader.QueryRowContext(read(ctx), `SELECT `+grantCols+` FROM connector_grants WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Grant{}, false, nil
	}
	if err != nil {
		return Grant{}, false, fmt.Errorf("read a connection: %w", err)
	}
	return g, true, nil
}

func (s SQLStore) Grants(ctx context.Context, p provider.ID) ([]Grant, error) {
	rows, err := s.Reader.QueryContext(read(ctx), `SELECT `+grantCols+` FROM connector_grants WHERE provider = ? AND revoked_at IS NULL ORDER BY created_at, id`, string(p))
	if err != nil {
		return nil, fmt.Errorf("read connections: %w", err)
	}
	defer rows.Close()
	var out []Grant
	for rows.Next() {
		g, err := scanGrant(rows)
		if err != nil {
			return nil, fmt.Errorf("read connections: %w", err)
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s SQLStore) RevokeGrant(ctx context.Context, id string, at time.Time) error {
	tx, err := s.Writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE connector_grants SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`, at.UnixMilli(), id); err != nil {
		return fmt.Errorf("revoke a connection: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM connector_tokens WHERE grant_id = ?`, id); err != nil {
		return fmt.Errorf("drop a connection's tokens: %w", err)
	}
	return tx.Commit()
}

func (s SQLStore) TouchGrant(ctx context.Context, id string, at time.Time) error {
	_, err := s.Writer.ExecContext(ctx, `UPDATE connector_grants SET last_used_at = ? WHERE id = ?`, at.UnixMilli(), id)
	return err
}

func (s SQLStore) LastUsed(ctx context.Context, p provider.ID) (time.Time, error) {
	var last sql.NullInt64
	if err := s.Reader.QueryRowContext(read(ctx), `SELECT max(last_used_at) FROM connector_grants WHERE provider = ?`, string(p)).Scan(&last); err != nil {
		return time.Time{}, fmt.Errorf("read when a platform last reached Semper: %w", err)
	}
	return fromMS(last), nil
}

func (s SQLStore) AddToken(ctx context.Context, t Token) error {
	_, err := s.Writer.ExecContext(ctx, `INSERT INTO connector_tokens (hash, grant_id, kind, expires_at) VALUES (?, ?, ?, ?)`,
		t.Hash, t.GrantID, t.Kind, t.ExpiresAt.UnixMilli())
	if err != nil {
		return fmt.Errorf("keep a token's hash: %w", err)
	}
	return nil
}

func (s SQLStore) Token(ctx context.Context, hash string) (Token, bool, error) {
	var t Token
	var expires int64
	var used sql.NullInt64
	err := s.Reader.QueryRowContext(read(ctx), `SELECT hash, grant_id, kind, expires_at, used_at FROM connector_tokens WHERE hash = ?`, hash).
		Scan(&t.Hash, &t.GrantID, &t.Kind, &expires, &used)
	if errors.Is(err, sql.ErrNoRows) {
		return Token{}, false, nil
	}
	if err != nil {
		return Token{}, false, fmt.Errorf("read a token's hash: %w", err)
	}
	t.ExpiresAt, t.UsedAt = time.UnixMilli(expires).UTC(), fromMS(used)
	return t, true, nil
}

func (s SQLStore) UseToken(ctx context.Context, hash string, at time.Time) (bool, error) {
	res, err := s.Writer.ExecContext(ctx, `UPDATE connector_tokens SET used_at = ? WHERE hash = ? AND used_at IS NULL`, at.UnixMilli(), hash)
	if err != nil {
		return false, fmt.Errorf("use a refresh token: %w", err)
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func (s SQLStore) PruneTokens(ctx context.Context, before time.Time) error {
	_, err := s.Writer.ExecContext(ctx, `DELETE FROM connector_tokens WHERE expires_at < ?`, before.UnixMilli())
	return err
}
