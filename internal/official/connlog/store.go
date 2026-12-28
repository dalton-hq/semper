package connlog

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
)

// ---------- in memory: tests and the demo ----------

// MemStore keeps the log in memory.
type MemStore struct {
	mu      sync.Mutex
	entries []Entry // oldest first
	next    int64
}

// NewMemStore returns an empty store.
func NewMemStore() *MemStore { return &MemStore{} }

var _ Store = (*MemStore)(nil)

func (m *MemStore) Add(_ context.Context, e Entry) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e.Ref != "" {
		for _, o := range m.entries {
			if o.Provider == e.Provider && o.Kind == e.Kind && o.Ref == e.Ref {
				return false, nil
			}
		}
	}
	m.next++
	e.ID = m.next
	m.entries = append(m.entries, e)
	h, n := shareOf(e.Kind), 0
	for i := len(m.entries) - 1; i >= 0; i-- {
		if m.entries[i].Provider != e.Provider || !h.has(m.entries[i].Kind) {
			continue
		}
		if n++; n > h.keep {
			m.entries = slices.Delete(m.entries, i, i+1)
		}
	}
	return true, nil
}

func (m *MemStore) Again(_ context.Context, e Entry, since time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := len(m.entries) - 1; i >= 0; i-- {
		o := &m.entries[i]
		if o.Provider != e.Provider || o.Kind != e.Kind {
			continue
		}
		if o.Outcome != e.Outcome || o.Agent != e.Agent || o.Tool != e.Tool || o.Words != e.Words || o.LastAt.Before(since) {
			return false, nil // only the newest of its kind counts again
		}
		o.Count++
		if e.At.After(o.LastAt) {
			o.LastAt = e.At
		}
		return true, nil
	}
	return false, nil
}

func (m *MemStore) Settle(_ context.Context, p provider.ID, ref, outcome, words string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.entries {
		o := &m.entries[i]
		if o.Provider == p && o.Kind == KindRequest && o.Ref == ref && o.Outcome == OutcomeWaiting {
			o.Outcome, o.Words = outcome, words
		}
	}
	return nil
}

func (m *MemStore) EndWaiting(_ context.Context, words string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.entries {
		if o := &m.entries[i]; o.Kind == KindRequest && o.Outcome == OutcomeWaiting {
			o.Outcome, o.Words = OutcomeExpired, words
		}
	}
	return nil
}

func (m *MemStore) List(_ context.Context, p provider.ID, n int) ([]Entry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Entry
	shown := map[string]int{}
	for i := len(m.entries) - 1; i >= 0 && len(out) < n; i-- {
		h := shareOf(m.entries[i].Kind)
		if m.entries[i].Provider == p && shown[h.kind] < h.show(n) {
			shown[h.kind]++
			out = append(out, m.entries[i])
		}
	}
	return out, nil
}

// ---------- SQLite (migration 0031) ----------

// SQLStore keeps the log in Semper's database, through its own writer
// connection, as the grants are (operational state, never replayed).
type SQLStore struct {
	Writer, Reader *sql.DB
}

var _ Store = SQLStore{}

func (s SQLStore) Add(ctx context.Context, e Entry) (bool, error) {
	res, err := s.Writer.ExecContext(ctx, `INSERT INTO connector_log (provider, kind, outcome, client, host, from_host, agent, tool, words, ref, at, last_at, count)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		string(e.Provider), e.Kind, e.Outcome, e.Client, e.Host, e.From, e.Agent, e.Tool, e.Words, e.Ref, e.At.UnixMilli(), e.LastAt.UnixMilli(), max(e.Count, 1))
	if err != nil {
		return false, fmt.Errorf("keep a connection log entry: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return false, err
	}
	h := shareOf(e.Kind)
	where, args := h.where()
	args = append([]any{string(e.Provider)}, args...)
	if _, err := s.Writer.ExecContext(ctx, `DELETE FROM connector_log WHERE provider = ? AND `+where+` AND id <= (
		SELECT id FROM connector_log WHERE provider = ? AND `+where+` ORDER BY id DESC LIMIT 1 OFFSET ?)`,
		slices.Concat(args, args, []any{h.keep})...); err != nil {
		return true, fmt.Errorf("drop old connection log entries: %w", err)
	}
	return true, nil
}

func (s SQLStore) Again(ctx context.Context, e Entry, since time.Time) (bool, error) {
	res, err := s.Writer.ExecContext(ctx, `UPDATE connector_log SET count = count + 1, last_at = max(last_at, ?)
		WHERE id = (SELECT id FROM connector_log WHERE provider = ? AND kind = ? ORDER BY id DESC LIMIT 1)
		AND outcome = ? AND agent = ? AND tool = ? AND words = ? AND last_at >= ?`,
		e.At.UnixMilli(), string(e.Provider), e.Kind, e.Outcome, e.Agent, e.Tool, e.Words, since.UnixMilli())
	if err != nil {
		return false, fmt.Errorf("count a connection log entry again: %w", err)
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func (s SQLStore) Settle(ctx context.Context, p provider.ID, ref, outcome, words string) error {
	_, err := s.Writer.ExecContext(ctx, `UPDATE connector_log SET outcome = ?, words = ? WHERE provider = ? AND kind = ? AND ref = ? AND outcome = ?`,
		outcome, words, string(p), KindRequest, ref, OutcomeWaiting)
	if err != nil {
		return fmt.Errorf("settle a request in the connection log: %w", err)
	}
	return nil
}

func (s SQLStore) EndWaiting(ctx context.Context, words string) error {
	_, err := s.Writer.ExecContext(ctx, `UPDATE connector_log SET outcome = ?, words = ? WHERE kind = ? AND outcome = ?`,
		OutcomeExpired, words, KindRequest, OutcomeWaiting)
	if err != nil {
		return fmt.Errorf("end the requests a restart forgot: %w", err)
	}
	return nil
}

func (s SQLStore) List(ctx context.Context, p provider.ID, n int) ([]Entry, error) {
	// A read is never cancelled: a cancelled read can pin its connection to
	// an old view (see api.SQLSessions).
	var ids []string
	var args []any
	for _, h := range shares {
		where, more := h.where()
		ids = append(ids, `SELECT id FROM (SELECT id FROM connector_log WHERE provider = ? AND `+where+` ORDER BY id DESC LIMIT ?)`)
		args = slices.Concat(args, []any{string(p)}, more, []any{h.show(n)})
	}
	rows, err := s.Reader.QueryContext(context.WithoutCancel(ctx), `SELECT id, provider, kind, outcome, client, host, from_host, agent, tool, words, ref, at, last_at, count
		FROM connector_log WHERE id IN (`+strings.Join(ids, " UNION ALL ")+`) ORDER BY id DESC LIMIT ?`, append(args, n)...)
	if err != nil {
		return nil, fmt.Errorf("read the connection log: %w", err)
	}
	defer rows.Close()
	var out []Entry
	for rows.Next() {
		var e Entry
		var prov string
		var at, last int64
		if err := rows.Scan(&e.ID, &prov, &e.Kind, &e.Outcome, &e.Client, &e.Host, &e.From, &e.Agent, &e.Tool, &e.Words, &e.Ref, &at, &last, &e.Count); err != nil {
			return nil, fmt.Errorf("read the connection log: %w", err)
		}
		e.Provider, e.At, e.LastAt = provider.ID(prov), time.UnixMilli(at).UTC(), time.UnixMilli(last).UTC()
		out = append(out, e)
	}
	return out, rows.Err()
}
