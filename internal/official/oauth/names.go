package oauth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/connector"
)

// Names (DECISIONS 313). An agent names itself, and Semper holds what the
// person writes to it under that name. Where the connections are of different
// makers, a name belongs to the live connection that uses it: another one
// asking for it is refused, so no agent reads what waits for another.

// taken reports whether another live connection than grant has the name.
// Free again: a revoked connection's names, and those of one unused for so
// long that its refresh token ran out. The same program that connected again,
// known by the client id Semper gave it, goes on under its old names. So does
// the same installation, known by the address it sends the person back to, on
// a platform where that names one (connector.Platform.OnePerHost).
func (s *Server) taken(ctx context.Context, p provider.ID, grant, name string) (bool, error) {
	holder, ok, err := s.opt.Store.NameHolder(ctx, p, name)
	if err != nil || !ok || holder == grant {
		return false, err
	}
	h, ok, err := s.opt.Store.Grant(ctx, holder)
	if err != nil || !ok || !h.Live() {
		return false, err
	}
	last := h.CreatedAt
	if h.LastUsedAt.After(last) {
		last = h.LastUsedAt
	}
	if s.opt.Now().Sub(last) > RefreshTTL+AccessTTL {
		return false, nil
	}
	g, ok, err := s.opt.Store.Grant(ctx, grant)
	if err != nil || !ok {
		return true, err
	}
	if pf, known := connector.ByID(p); known && pf.OnePerHost && g.RedirectHost != "" && g.RedirectHost == h.RedirectHost {
		return false, nil
	}
	if g.ClientID != h.ClientID {
		return true, nil
	}
	c, ok, err := s.opt.Store.Client(ctx, g.ClientID)
	return !ok || c.Kind != KindDCR, err
}

// NameTaken reports whether another live connection than grant uses name.
func (s *Server) NameTaken(ctx context.Context, p provider.ID, grant, name string) (bool, error) {
	s.names.Lock()
	defer s.names.Unlock()
	return s.taken(ctx, p, grant, name)
}

// TakeName makes name the connection's, or reports false when another live
// one uses it.
func (s *Server) TakeName(ctx context.Context, p provider.ID, grant, name string) (bool, error) {
	s.names.Lock()
	defer s.names.Unlock()
	if taken, err := s.taken(ctx, p, grant, name); err != nil || taken {
		return false, err
	}
	return true, s.opt.Store.HoldName(ctx, p, name, grant)
}

// ---------- the stores ----------

func (m *MemStore) NameHolder(_ context.Context, p provider.ID, name string) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	g, ok := m.names[[2]string{string(p), name}]
	return g, ok, nil
}

func (m *MemStore) HoldName(_ context.Context, p provider.ID, name, grant string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.names[[2]string{string(p), name}] = grant
	return nil
}

func (s SQLStore) NameHolder(ctx context.Context, p provider.ID, name string) (string, bool, error) {
	var g string
	err := s.Reader.QueryRowContext(read(ctx), `SELECT grant_id FROM connector_names WHERE provider = ? AND agent = ?`, string(p), name).Scan(&g)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read whose name it is: %w", err)
	}
	return g, true, nil
}

func (s SQLStore) HoldName(ctx context.Context, p provider.ID, name, grant string) error {
	if _, err := s.Writer.ExecContext(ctx, `INSERT INTO connector_names (provider, agent, grant_id) VALUES (?, ?, ?)
		ON CONFLICT (provider, agent) DO UPDATE SET grant_id = excluded.grant_id WHERE grant_id <> excluded.grant_id`, string(p), name, grant); err != nil {
		return fmt.Errorf("keep whose name it is: %w", err)
	}
	return nil
}
