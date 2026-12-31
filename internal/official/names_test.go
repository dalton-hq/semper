package official

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/official/oauth"
	"github.com/dalton-hq/semper/internal/provider/connector"
)

// connections makes the door check real grants: each token is one live
// connection of the platform that the person allowed.
func (h *harness) connections(p connector.Platform, byClient map[string]string) *oauth.Server {
	h.t.Helper()
	ctx, st := context.Background(), oauth.NewMemStore()
	for token, client := range byClient {
		st.AddClient(ctx, oauth.Client{ID: client, Provider: p.ID, Kind: oauth.KindDCR, Name: client, CreatedAt: t0})
		st.AddGrant(ctx, oauth.Grant{ID: "grant_" + token, Provider: p.ID, ClientID: client, ClientName: client, CreatedAt: t0})
		st.AddToken(ctx, oauth.Token{Hash: oauth.Hash(token), GrantID: "grant_" + token, Kind: oauth.KindAccess, ExpiresAt: t0.Add(time.Hour)})
	}
	s := oauth.New(oauth.Options{Store: st, Now: func() time.Time { return t0 }})
	h.srv.opt.Tokens = s
	return s
}

// /mcp/other takes agents of any maker. One of them must not be able to call
// itself by another's name and read what waits for it (DECISIONS 313).
func TestAnAgentCannotTakeAnothersName(t *testing.T) {
	h := newHarness(t, Limits{})
	auth := h.connections(connector.Other, map[string]string{"tok-scout": "scout-app", "tok-stranger": "other-app", "tok-again": "scout-app"})
	scout, stranger := h.clientAt("/mcp/other", "tok-scout"), h.clientAt("/mcp/other", "tok-stranger")
	if res, text := call(t, scout, "semper_checkin", map[string]any{"agent": "scout"}); res.IsError {
		t.Fatal(text)
	}
	before := len(h.store.Inputs())
	for tool, args := range map[string]map[string]any{
		"semper_checkin":      {"agent": "scout"},
		"semper_report":       {"agent": "Scout", "status": "done", "summary": "x"},
		"semper_ask":          {"agent": "scout", "question": "q"},
		"semper_ask_approval": {"agent": "scout", "action": "a"},
		"semper_answers":      {"agent": "scout"},
		"semper_suggest":      {"agent": "scout", "tasks": []map[string]string{{"title": "t"}}},
	} {
		res, text := call(t, stranger, tool, args)
		if !res.IsError || !strings.Contains(text, "Another connection to Semper uses the name scout") || !strings.Contains(text, "pick another name") {
			t.Errorf("%s under scout's name: error=%v %q", tool, res.IsError, text)
		}
	}
	if n := len(h.store.Inputs()) - before; n != 0 || len(h.pickups) != 0 {
		t.Errorf("%d inputs and pickups %v from another's name", n, h.pickups)
	}
	if lines := strings.Join(h.logLines(connector.OtherID), "\n"); !strings.Contains(lines, "agent|scout|semper_answers|Refused semper_answers from scout: Another connection to Semper uses") {
		t.Errorf("the person's log does not say so:\n%s", lines)
	}
	// Under a name of its own it is welcome, and is not told of scout: that
	// name is not its to use.
	if res, text := call(t, stranger, "semper_checkin", map[string]any{"agent": "rover"}); res.IsError || strings.Contains(text, "scout") {
		t.Errorf("rover's check-in: %q", text)
	}
	// Its own other names it does hear of, as before (DECISIONS 284).
	if _, text := call(t, stranger, "semper_checkin", map[string]any{"agent": "rover2"}); !strings.Contains(text, "also knows rover on") {
		t.Errorf("rover2's check-in: %q", text)
	}
	// The same program, connected again, goes on as scout.
	if res, text := call(t, h.clientAt("/mcp/other", "tok-again"), "semper_checkin", map[string]any{"agent": "scout"}); res.IsError {
		t.Errorf("scout after connecting again: %q", text)
	}
	// Once the person revokes scout's connections, the name is free.
	for _, g := range []string{"grant_tok-scout", "grant_tok-again"} {
		if err := auth.Revoke(context.Background(), g); err != nil {
			t.Fatal(err)
		}
	}
	if res, text := call(t, stranger, "semper_checkin", map[string]any{"agent": "scout"}); res.IsError {
		t.Errorf("a revoked connection's name: %q", text)
	}
}

// A caller's own header never says which connection it is.
func TestTheConnectionIsNeverTheCallersWord(t *testing.T) {
	h := newHarness(t, Limits{})
	h.connections(connector.Other, map[string]string{"tok-scout": "scout-app", "tok-stranger": "other-app"})
	call(t, h.clientAt("/mcp/other", "tok-scout"), "semper_checkin", map[string]any{"agent": "scout"})
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"semper_answers","arguments":{"agent":"scout"}}}`
	res := postAt(t, h, "/mcp/other", body, func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer tok-stranger")
		r.Header.Set(grantHeader, "grant_tok-scout")
	})
	b, _ := io.ReadAll(res.Body)
	if !strings.Contains(string(b), "uses the name scout") {
		t.Errorf("a caller named its own connection: %d %s", res.StatusCode, b)
	}
}

// One maker's agents share a platform: Claude reconnected goes on as before.
func TestOneMakersConnectionsShareNames(t *testing.T) {
	h := newHarness(t, Limits{})
	h.connections(connector.Duet, map[string]string{"tok-old": "a", "tok-new": "b"})
	for _, token := range []string{"tok-old", "tok-new"} {
		if res, text := call(t, h.clientAt("/mcp/duet", token), "semper_checkin", map[string]any{"agent": "blog"}); res.IsError {
			t.Errorf("%s: %q", token, text)
		}
	}
}

// An agent learns that its hourly token ran out from a 401, and renews it.
// Told to slow down instead, it would never renew: a stranger's flood must
// not get in the way of that answer either (DECISIONS 311).
func TestAFloodNeverHidesThatATokenRanOut(t *testing.T) {
	h := newHarness(t, Limits{PerMinute: 5, Burst: 5, PerIPMinute: 5, PerIPBurst: 5, PerConnMinute: 4, PerConnBurst: 4})
	ctx, st, p := context.Background(), oauth.NewMemStore(), connector.Duet
	now := t0
	add := func(token, grant, kind string, expires time.Time) {
		st.AddToken(ctx, oauth.Token{Hash: oauth.Hash(token), GrantID: grant, Kind: kind, ExpiresAt: expires})
	}
	for _, g := range []string{"grant_1", "grant_gone"} {
		st.AddGrant(ctx, oauth.Grant{ID: g, Provider: p.ID, ClientID: "c", ClientName: "Claude", CreatedAt: t0.Add(-48 * time.Hour)})
	}
	add("ran-out", "grant_1", oauth.KindAccess, t0.Add(-23*time.Hour)) // a daily run's, from yesterday
	add("live", "grant_1", oauth.KindAccess, t0.Add(time.Hour))
	add("refresh", "grant_1", oauth.KindRefresh, t0.Add(-time.Hour))
	h.srv.opt.Tokens = oauth.New(oauth.Options{Store: st, Now: func() time.Time { return now }})
	st.RevokeGrant(ctx, "grant_gone", t0)
	add("gone", "grant_gone", oauth.KindAccess, t0.Add(-time.Hour))
	for _, addr := range []string{"127.0.0.1:1", "203.0.113.5:1"} { // through Funnel, and through the relay
		for range 20 {
			from(h, addr, "/mcp/duet", "guess")
		}
		for _, token := range []string{"guess", "refresh", "gone", ""} {
			if c := from(h, addr, "/mcp/duet", token); c != http.StatusTooManyRequests {
				t.Errorf("%q at %s got %d, want it slowed: it is a stranger's", token, addr, c)
			}
		}
		if c := from(h, addr, "/mcp/duet", "ran-out"); c != http.StatusUnauthorized {
			t.Errorf("a token that ran out got %d at %s during the flood, want 401", c, addr)
		}
		if c := from(h, addr, "/mcp/dots", "ran-out"); c != http.StatusTooManyRequests {
			t.Errorf("on another platform's path it got %d", c)
		}
	}
	for range 10 {
		from(h, "127.0.0.1:1", "/mcp/duet", "ran-out")
	}
	if c := from(h, "127.0.0.1:1", "/mcp/duet", "ran-out"); c != http.StatusTooManyRequests {
		t.Errorf("one old token without end got %d, want it slowed alone", c)
	}
	if c := from(h, "127.0.0.1:1", "/mcp/duet", "live"); c != http.StatusOK {
		t.Errorf("whoever holds an old token used up the connection's own allowance: %d", c)
	}
}
