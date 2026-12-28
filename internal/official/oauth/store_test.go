package oauth

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/provider/connector"
	"github.com/dalton-hq/semper/internal/store"
)

// TestStoresKeepTheSameContract runs one script against the memory store
// and the SQLite one (migration 0026).
func TestStoresKeepTheSameContract(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "semper.db"), store.Options{NormalizeVersion: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	t0 := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
	for name, s := range map[string]Store{"memory": NewMemStore(), "sqlite": SQLStore{Writer: db.Writer(), Reader: db.Reader()}} {
		t.Run(name, func(t *testing.T) {
			c := Client{ID: "smp_client_1", Provider: connector.DuetID, Kind: KindDCR, Name: "Claude", RedirectURIs: []string{"https://claude.ai/api/mcp/auth_callback"}, CreatedAt: t0}
			if err := s.AddClient(ctx, c); err != nil {
				t.Fatal(err)
			}
			if got, ok, err := s.Client(ctx, c.ID); err != nil || !ok || got.Name != "Claude" || got.RedirectURIs[0] != c.RedirectURIs[0] || got.Provider != connector.DuetID {
				t.Fatalf("client %+v %v %v", got, ok, err)
			}
			old := Client{ID: "smp_client_old", Provider: connector.DuetID, Kind: KindDCR, Name: "x", RedirectURIs: []string{"https://claude.ai/x"}, CreatedAt: t0.Add(-48 * time.Hour)}
			s.AddClient(ctx, old)
			g := Grant{ID: "grant_1", Provider: connector.DuetID, ClientID: c.ID, ClientName: "Claude", RedirectHost: "claude.ai", CreatedAt: t0}
			if err := s.AddGrant(ctx, g); err != nil {
				t.Fatal(err)
			}
			if err := s.PruneClients(ctx, t0.Add(-time.Hour)); err != nil {
				t.Fatal(err)
			}
			if _, ok, _ := s.Client(ctx, old.ID); ok {
				t.Fatal("an old client no one approved is pruned")
			}
			if _, ok, _ := s.Client(ctx, c.ID); !ok {
				t.Fatal("a client a grant names stays")
			}
			// Past the cap the oldest go first, but never one a grant names, and
			// never another platform's (DECISIONS 311).
			for i, id := range []string{"smp_client_a", "smp_client_b", "smp_client_c"} {
				s.AddClient(ctx, Client{ID: id, Provider: connector.DuetID, Kind: KindDCR, Name: "x", CreatedAt: t0.Add(time.Duration(i+1) * time.Second)})
			}
			s.AddClient(ctx, Client{ID: "smp_client_dots", Provider: connector.DotsID, Kind: KindDCR, Name: "x", CreatedAt: t0})
			s.AddClient(ctx, Client{ID: "https://claude.ai/client", Provider: connector.DuetID, Kind: KindCIMD, Name: "x", CreatedAt: t0})
			if err := s.TrimClients(ctx, connector.DuetID, 2); err != nil {
				t.Fatal(err)
			}
			for id, want := range map[string]bool{c.ID: true, "smp_client_a": false, "smp_client_b": true, "smp_client_c": true, "smp_client_dots": true, "https://claude.ai/client": true} {
				if _, ok, _ := s.Client(ctx, id); ok != want {
					t.Errorf("%s kept: %v, want %v", id, ok, want)
				}
			}
			if _, ok, err := s.NameHolder(ctx, connector.OtherID, "scout"); ok || err != nil {
				t.Fatalf("a name nobody used: %v %v", ok, err)
			}
			for _, g := range []string{"grant_1", "grant_1", "grant_2"} {
				if err := s.HoldName(ctx, connector.OtherID, "scout", g); err != nil {
					t.Fatal(err)
				}
			}
			if g, ok, _ := s.NameHolder(ctx, connector.OtherID, "scout"); !ok || g != "grant_2" {
				t.Fatalf("the name's connection: %q %v", g, ok)
			}
			if _, ok, _ := s.NameHolder(ctx, connector.DuetID, "scout"); ok {
				t.Fatal("each platform has its own names")
			}
			s.AddToken(ctx, Token{Hash: "h-access", GrantID: g.ID, Kind: KindAccess, ExpiresAt: t0.Add(time.Hour)})
			s.AddToken(ctx, Token{Hash: "h-refresh", GrantID: g.ID, Kind: KindRefresh, ExpiresAt: t0.Add(RefreshTTL)})
			if first, _ := s.UseToken(ctx, "h-refresh", t0); !first {
				t.Fatal("first use")
			}
			if again, _ := s.UseToken(ctx, "h-refresh", t0); again {
				t.Fatal("a refresh token is used once")
			}
			if last, err := s.LastUsed(ctx, connector.DuetID); err != nil || !last.IsZero() {
				t.Fatalf("never used: %v %v", last, err)
			}
			s.TouchGrant(ctx, g.ID, t0.Add(time.Minute))
			if gs, _ := s.Grants(ctx, connector.DuetID); len(gs) != 1 || !gs[0].LastUsedAt.Equal(t0.Add(time.Minute)) {
				t.Fatalf("grants %+v", gs)
			}
			if err := s.RevokeGrant(ctx, g.ID, t0.Add(2*time.Minute)); err != nil {
				t.Fatal(err)
			}
			if gs, _ := s.Grants(ctx, connector.DuetID); len(gs) != 0 {
				t.Fatal("a revoked grant is not listed")
			}
			if got, ok, _ := s.Grant(ctx, g.ID); !ok || got.Live() {
				t.Fatal("a revoked grant is kept, revoked")
			}
			if _, ok, _ := s.Token(ctx, "h-access"); ok {
				t.Fatal("revoking drops the grant's tokens")
			}
			// When the platform last reached Semper outlives the connection: a
			// revoke must not lose it (DECISIONS 299).
			if last, _ := s.LastUsed(ctx, connector.DuetID); !last.Equal(t0.Add(time.Minute)) {
				t.Fatalf("last used after a revoke: %v", last)
			}
			if last, _ := s.LastUsed(ctx, connector.DotsID); !last.IsZero() {
				t.Fatalf("another platform's: %v", last)
			}
			s.AddToken(ctx, Token{Hash: "h-old", GrantID: "grant_2", Kind: KindAccess, ExpiresAt: t0})
			s.PruneTokens(ctx, t0.Add(time.Second))
			if _, ok, _ := s.Token(ctx, "h-old"); ok {
				t.Fatal("expired tokens are pruned")
			}
		})
	}
}
