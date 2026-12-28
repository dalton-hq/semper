package botconn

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
)

// Row is a connector as the database has it (semper_bot_connectors,
// migration 0035). Whether it can be used now is not in it, and neither is
// its token.
type Row struct {
	ID        string
	Name      string
	URL       string
	Auth      string
	AskAll    bool
	Tools     []Tool
	CheckedAt time.Time // when it last listed its tools; zero: never
	CreatedAt time.Time
}

// Change is what to change of a row; nil fields stay.
type Change struct {
	Name      *string
	Auth      *string
	AskAll    *bool
	Tools     *[]Tool
	CheckedAt *time.Time
}

// Store keeps the connectors.
type Store interface {
	// Add keeps a new one, unless there are max already: then false.
	Add(ctx context.Context, r Row, max int) (bool, error)
	// All are the connectors, oldest first.
	All(ctx context.Context) ([]Row, error)
	One(ctx context.Context, id string) (Row, bool, error)
	// Change returns false when there is no such connector.
	Change(ctx context.Context, id string, c Change) (bool, error)
	// Remove returns false when there is no such connector.
	Remove(ctx context.Context, id string) (bool, error)
}

// ---------- in memory: tests and the demo ----------

// MemStore keeps the connectors in memory.
type MemStore struct {
	mu   sync.Mutex
	rows map[string]Row
}

// NewMemStore returns an empty store.
func NewMemStore() *MemStore { return &MemStore{rows: map[string]Row{}} }

var _ Store = (*MemStore)(nil)

func (m *MemStore) Add(_ context.Context, r Row, max int) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.rows) >= max {
		return false, nil
	}
	r.Tools = slices.Clone(r.Tools)
	m.rows[r.ID] = r
	return true, nil
}

func (m *MemStore) All(context.Context) ([]Row, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Row, 0, len(m.rows))
	for _, r := range m.rows {
		r.Tools = slices.Clone(r.Tools)
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b Row) int { return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.ID, b.ID)) })
	return out, nil
}

func (m *MemStore) One(_ context.Context, id string) (Row, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.rows[id]
	r.Tools = slices.Clone(r.Tools)
	return r, ok, nil
}

func (m *MemStore) Change(_ context.Context, id string, c Change) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.rows[id]
	if !ok {
		return false, nil
	}
	if c.Name != nil {
		r.Name = *c.Name
	}
	if c.Auth != nil {
		r.Auth = *c.Auth
	}
	if c.AskAll != nil {
		r.AskAll = *c.AskAll
	}
	if c.Tools != nil {
		r.Tools = slices.Clone(*c.Tools)
	}
	if c.CheckedAt != nil {
		r.CheckedAt = *c.CheckedAt
	}
	m.rows[id] = r
	return true, nil
}

func (m *MemStore) Remove(_ context.Context, id string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.rows[id]
	delete(m.rows, id)
	return ok, nil
}

// ---------- SQLite (migration 0035) ----------

// SQLStore keeps the connectors in Semper's database, in a table that is the
// bots' own (DECISIONS 343): never replayed, never the engine's.
type SQLStore struct {
	Writer, Reader *sql.DB
}

var _ Store = SQLStore{}

// read never interrupts a read: a cancelled read can pin its connection to
// an old view (see api.SQLSessions).
func read(ctx context.Context) context.Context { return context.WithoutCancel(ctx) }

const rowCols = `id, name, url, auth, ask_all, tools, checked_at, created_at`

func scanRow(sc interface{ Scan(...any) error }) (Row, error) {
	var r Row
	var tools string
	var checked sql.NullInt64
	var created int64
	if err := sc.Scan(&r.ID, &r.Name, &r.URL, &r.Auth, &r.AskAll, &tools, &checked, &created); err != nil {
		return Row{}, err
	}
	if err := json.Unmarshal([]byte(tools), &r.Tools); err != nil {
		return Row{}, fmt.Errorf("the tools of %s: %w", r.ID, err)
	}
	if checked.Valid {
		r.CheckedAt = time.UnixMilli(checked.Int64).UTC()
	}
	r.CreatedAt = time.UnixMilli(created).UTC()
	return r, nil
}

func toolsJSON(ts []Tool) (string, error) {
	if ts == nil {
		ts = []Tool{}
	}
	b, err := json.Marshal(ts)
	return string(b), err
}

func millis(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UnixMilli()
}

func (s SQLStore) Add(ctx context.Context, r Row, max int) (bool, error) {
	tools, err := toolsJSON(r.Tools)
	if err != nil {
		return false, fmt.Errorf("keep a connector: %w", err)
	}
	res, err := s.Writer.ExecContext(ctx, `INSERT INTO semper_bot_connectors (`+rowCols+`)
		SELECT ?, ?, ?, ?, ?, ?, ?, ? WHERE (SELECT count(*) FROM semper_bot_connectors) < ?`,
		r.ID, r.Name, r.URL, r.Auth, r.AskAll, tools, millis(r.CheckedAt), r.CreatedAt.UnixMilli(), max)
	return changed(res, err, "keep a connector")
}

func changed(res sql.Result, err error, doing string) (bool, error) {
	if err != nil {
		return false, fmt.Errorf("%s: %w", doing, err)
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func (s SQLStore) All(ctx context.Context) ([]Row, error) {
	rows, err := s.Reader.QueryContext(read(ctx), `SELECT `+rowCols+` FROM semper_bot_connectors ORDER BY created_at, id`)
	if err != nil {
		return nil, fmt.Errorf("read the connectors: %w", err)
	}
	defer rows.Close()
	out := []Row{}
	for rows.Next() {
		r, err := scanRow(rows)
		if err != nil {
			return nil, fmt.Errorf("read the connectors: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s SQLStore) One(ctx context.Context, id string) (Row, bool, error) {
	r, err := scanRow(s.Reader.QueryRowContext(read(ctx), `SELECT `+rowCols+` FROM semper_bot_connectors WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Row{}, false, nil
	}
	if err != nil {
		return Row{}, false, fmt.Errorf("read a connector: %w", err)
	}
	return r, true, nil
}

func (s SQLStore) Change(ctx context.Context, id string, c Change) (bool, error) {
	var tools, checked any
	if c.Tools != nil {
		j, err := toolsJSON(*c.Tools)
		if err != nil {
			return false, fmt.Errorf("change a connector: %w", err)
		}
		tools = j
	}
	if c.CheckedAt != nil {
		checked = millis(*c.CheckedAt)
	}
	res, err := s.Writer.ExecContext(ctx, `UPDATE semper_bot_connectors SET name = coalesce(?, name), auth = coalesce(?, auth),
		ask_all = coalesce(?, ask_all), tools = coalesce(?, tools), checked_at = coalesce(?, checked_at) WHERE id = ?`,
		c.Name, c.Auth, c.AskAll, tools, checked, id)
	return changed(res, err, "change a connector")
}

func (s SQLStore) Remove(ctx context.Context, id string) (bool, error) {
	res, err := s.Writer.ExecContext(ctx, `DELETE FROM semper_bot_connectors WHERE id = ?`, id)
	return changed(res, err, "remove a connector")
}
