package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/gen/semper/v1/semperv1connect"
	"github.com/dalton-hq/semper/internal/api"
	"github.com/dalton-hq/semper/internal/official/oauth"
	"github.com/dalton-hq/semper/internal/provider"
	mcpconn "github.com/dalton-hq/semper/internal/provider/connector"
	"github.com/dalton-hq/semper/internal/relay"
)

// TestReachSaysOnlyWhatSemperKnows: a platform can reach Semper only as far
// as Semper has evidence (DECISIONS 301). A live connection is not evidence,
// and neither is a call made before the address changed, however recent:
// only a connection made or used at or after the change is. The time of the
// last call always travels as the past it is.
func TestReachSaysOnlyWhatSemperKnows(t *testing.T) {
	yesterday := time.Date(2026, 12, 14, 19, 45, 0, 0, time.UTC)
	changed := time.Date(2026, 12, 15, 9, 31, 0, 0, time.UTC)
	grant := func(id string, created, used, revoked time.Time) oauth.Grant {
		return oauth.Grant{ID: id, Provider: mcpconn.DuetID, ClientName: "Claude", RedirectHost: "claude.ai", CreatedAt: created, LastUsedAt: used, RevokedAt: revoked}
	}
	old := grant("g_old", yesterday.Add(-2*time.Hour), yesterday, time.Time{})
	for _, tc := range []struct {
		name    string
		in      reachInput
		blocked string
	}{
		{"no connection at all", reachInput{}, api.ReachNoConnection},
		{"only a revoked one, used yesterday", reachInput{Grants: []oauth.Grant{grant("g", yesterday, yesterday, changed)}, LastUsed: yesterday}, api.ReachNoConnection},
		{"used yesterday, no change Semper knows of", reachInput{Grants: []oauth.Grant{old}, LastUsed: yesterday}, ""},
		// One night: the tunnel was replaced at 09:31, Claude last called at 19:45.
		{"used yesterday, the address changed since", reachInput{Grants: []oauth.Grant{old}, LastUsed: yesterday, ChangedAt: changed}, api.ReachAddressChanged},
		{"used a millisecond before the change", reachInput{Grants: []oauth.Grant{grant("g", yesterday, changed.Add(-time.Millisecond), time.Time{})}, ChangedAt: changed}, api.ReachAddressChanged},
		{"used at the change", reachInput{Grants: []oauth.Grant{grant("g", yesterday, changed, time.Time{})}, ChangedAt: changed}, ""},
		{"a new connection made after the change", reachInput{Grants: []oauth.Grant{old, grant("g_new", changed.Add(6*time.Hour), time.Time{}, time.Time{})}, ChangedAt: changed}, ""},
		// Used 40 minutes ago, then the address changed again: stale, however recent.
		{"used just before a later change", reachInput{Grants: []oauth.Grant{grant("g", changed, changed.Add(6*time.Hour), time.Time{})},
			LastUsed: changed.Add(6 * time.Hour), ChangedAt: changed.Add(6*time.Hour + 40*time.Minute)}, api.ReachAddressChanged},
		{"the door is known closed", reachInput{Grants: []oauth.Grant{grant("g", changed, changed.Add(time.Hour), time.Time{})}, ChangedAt: changed, DoorKnownClosed: true}, api.ReachDoorClosed},
		{"the old address and a closed door: the address first", reachInput{Grants: []oauth.Grant{old}, ChangedAt: changed, DoorKnownClosed: true}, api.ReachAddressChanged},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.in.P = mcpconn.Duet
			got := reachOf(tc.in)
			if got.Blocked != tc.blocked {
				t.Errorf("blocked = %q, want %q", got.Blocked, tc.blocked)
			}
			if got.Provider != mcpconn.DuetID || !got.LastReachedAt.Equal(tc.in.LastUsed) || !got.AddressChangedAt.Equal(tc.in.ChangedAt) {
				t.Errorf("reach = %+v: the last call and the change travel as they are", got)
			}
		})
	}
	if r := reachOf(reachInput{P: mcpconn.Duet, Asks: true}); !r.AsksToConnect || r.Blocked != api.ReachNoConnection {
		t.Errorf("a request waiting = %+v", r)
	}
}

// TestUnusedSinceTheChange: a connection is left on the old address when it
// was made and last used before the change while a newer one was made or
// used since (DECISIONS 299). Alone, it is the address card's business.
func TestUnusedSinceTheChange(t *testing.T) {
	changed := time.Date(2026, 12, 15, 9, 31, 0, 0, time.UTC)
	before, after := changed.Add(-14*time.Hour), changed.Add(6*time.Hour)
	grant := func(id string, created, used, revoked time.Time) oauth.Grant {
		return oauth.Grant{ID: id, CreatedAt: created, LastUsedAt: used, RevokedAt: revoked}
	}
	old := grant("g_old", before, before, time.Time{})
	for _, tc := range []struct {
		name    string
		grants  []oauth.Grant
		changed time.Time
		want    []string
	}{
		{"no change", []oauth.Grant{old, grant("g_new", after, after, time.Time{})}, time.Time{}, nil},
		{"only the old one", []oauth.Grant{old}, changed, nil},
		{"a new one made since", []oauth.Grant{old, grant("g_new", after, time.Time{}, time.Time{})}, changed, []string{"g_old"}},
		{"a new one used since", []oauth.Grant{old, grant("g_new", before, after, time.Time{})}, changed, []string{"g_old"}},
		{"the old one used since too", []oauth.Grant{grant("g_old", before, after, time.Time{}), grant("g_new", after, after, time.Time{})}, changed, nil},
		{"the old one revoked", []oauth.Grant{grant("g_old", before, before, after), grant("g_new", after, after, time.Time{})}, changed, nil},
		{"the new one revoked", []oauth.Grant{old, grant("g_new", after, after, after)}, changed, nil},
		{"never used, made before", []oauth.Grant{grant("g_old", before, time.Time{}, time.Time{}), grant("g_new", after, after, time.Time{})}, changed, []string{"g_old"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, g := range unusedSince(tc.grants, tc.changed) {
				got = append(got, g.ID)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("unused = %v, want %v", got, tc.want)
			}
		})
	}
	if w := unusedWords(mcpconn.Duet); w != "Not used since the address changed. Claude's old connector still points at the old address: remove it in Claude, then Revoke it here." {
		t.Errorf("Duet's words = %q", w)
	}
	if w := unusedWords(mcpconn.Muse); w != "Not used since the address changed. Muse's old connector still points at the old address: remove it in Muse, then Revoke it here." {
		t.Errorf("Muse's words = %q", w)
	}
	if w := unusedLogWords(mcpconn.Dots, old); !strings.HasPrefix(w, "A connection of ChatGPT's was not used since the address changed, while a newer one is. ChatGPT's old connector") {
		t.Errorf("dots' log words = %q", w)
	}
}

// TestAReconnectContinuesTheSameAgent is one night from start to end, in-process
// (DECISIONS 299 to 301): Claude Duet's agent blog reports through a
// connection made on the tunnel's address, the person writes to it, the
// tunnel is replaced, and the person writes again while Claude cannot reach
// Semper. Claude connects again through the new address, which waits for the
// person's Allow like any request. blog checks in on the new connection
// under its own name: the same agent and thread, with its history, and both
// messages handed over once, each with when. The old connection is left on
// the old address and says so; revoking it loses nothing. The log has every
// step and no secret.
func TestAReconnectContinuesTheSameAgent(t *testing.T) {
	if relay.DefaultDomain != "" {
		t.Skip("the hosted relay's domain is set")
	}
	port := freePort(t)
	f := newFakeCloudflared(t, "up:"+tunnelHost, "up:"+nextHost)
	cstore := NewMemMCPConnectorStore(MCPConnectorSettings{On: []provider.ID{mcpconn.DuetID}})
	tun := tunnel(t, port)
	r := start(t, shortDir(t), func(o *Options) {
		o.Official = &OfficialOptions{Store: NewMemOfficialStore(OfficialSettings{Port: port}, ""),
			Connector: &MCPConnectorOptions{Store: cstore, DoorClient: toServer(tun), Relay: noDial(t), Tunnel: tunnelOpts(shortDir(t), f)}}
	})
	client := apiClient(r, signIn(t, r))
	ctx := context.Background()
	const blog = "claude-duet:blog"
	waitTunnel(t, client, "claude-duet", "ready")

	// First connection, on the first address; blog checks in and reports.
	tokenA := connDoor{t: t, base: tunnelBase, client: toServer(tun), public: tunnelBase}.connect(mcpconn.Duet, duetBack, client)
	a := mcpAt(t, port, "/mcp/duet", tokenA)
	callTool(t, a, "semper_checkin", map[string]any{"agent": "blog", "run_title": "Draft the post"})
	callTool(t, a, "semper_report", map[string]any{"agent": "blog", "status": "working", "summary": "The outline is ready."})
	waitFor(t, client, "blog", func(s *semperv1.GetSnapshotResponse) bool { return hasBot(s, blog) })
	if rc := reachNow(t, client); rc.Blocked != "" || rc.LastReachedAt == nil {
		t.Fatalf("reach while it works = %+v", rc)
	}
	lastA := reachNow(t, client).LastReachedAt.AsTime()
	send(t, client, blog, "Use the short title.", "m1")

	// The tunnel is replaced: Claude still has the old address.
	time.Sleep(5 * time.Millisecond)
	f.kill(7101)
	waitTunnel(t, client, "claude-duet", "changed")
	rc := reachNow(t, client)
	if rc.Blocked != api.ReachAddressChanged || !rc.LastReachedAt.AsTime().Equal(lastA) || rc.AddressChangedAt == nil ||
		!rc.AddressChangedAt.AsTime().After(lastA) {
		t.Fatalf("reach after the change = %+v: a live connection and a past call are not reach", rc)
	}
	send(t, client, blog, "Add a summary at the top.", "m2")
	for _, m := range thread(t, client, blog) {
		if m.Role == semperv1.MessageRole_MESSAGE_ROLE_USER && (!m.Held || m.HandedAt != nil) {
			t.Fatalf("a message waits while Claude cannot reach Semper: %+v", m)
		}
	}

	// Claude connects again through the new address, the same client: it waits for Allow.
	d := connDoor{t: t, base: nextBase, client: toServer(tun), public: nextBase, waiting: func(page string) {
		res, body := connDoor{t: t, base: nextBase, client: toServer(tun)}.do(http.MethodGet, "/oauth/duet/continue?request="+page, "", "", nil)
		if res.StatusCode != http.StatusOK || res.Header.Get("Location") != "" {
			t.Fatalf("a reconnect went on before Allow: %d %s", res.StatusCode, body)
		}
		if st := relaySetup(t, client, "claude-duet", false); len(st.Connections) != 1 {
			t.Fatalf("a connection was made before Allow: %+v", st.Connections)
		}
		if rc := reachNow(t, client); !rc.AsksToConnect || rc.Blocked != api.ReachAddressChanged {
			t.Fatalf("reach while the request waits = %+v", rc)
		}
	}}
	tokenB := d.connect(mcpconn.Duet, duetBack, client)
	st := relaySetup(t, client, "claude-duet", false)
	if len(st.Connections) != 2 {
		t.Fatalf("connections after Allow = %+v", st.Connections)
	}
	var oldID string
	for _, c := range st.Connections {
		if c.UnusedSinceChange {
			oldID = c.Id
		}
	}
	if oldID == "" || st.Connections[0].CreatedAt.AsTime().Equal(st.Connections[1].CreatedAt.AsTime()) {
		t.Fatalf("which connection is on the old address: %+v", st.Connections)
	}

	// blog checks in on the new connection, under its own name.
	b := mcpAt(t, port, "/mcp/duet", tokenB)
	callTool(t, b, "semper_checkin", map[string]any{"agent": "blog", "run_title": "Finish the post"})
	if rc := reachNow(t, client); rc.Blocked != "" || !rc.LastReachedAt.AsTime().After(rc.AddressChangedAt.AsTime()) {
		t.Fatalf("reach after a call on the new address = %+v", rc)
	}
	res := callTool(t, b, "semper_answers", map[string]any{"agent": "blog"})
	got, _ := json.Marshal(res.StructuredContent)
	if !strings.Contains(string(got), "Use the short title.") || !strings.Contains(string(got), "Add a summary at the top.") {
		t.Fatalf("blog picked up %s", got)
	}
	again, _ := json.Marshal(callTool(t, b, "semper_answers", map[string]any{"agent": "blog"}).StructuredContent)
	if strings.Contains(string(again), "short title") || strings.Contains(string(again), "summary at the top") {
		t.Fatalf("handed over twice: %s", again)
	}
	snap := waitFor(t, client, "blog's messages handed over", func(s *semperv1.GetSnapshotResponse) bool { return true })
	n := 0
	for _, x := range snap.Bots {
		if strings.HasPrefix(x.BotKey, "claude-duet:") {
			n++
		}
	}
	if n != 1 || !hasBot(snap, blog) {
		t.Fatalf("Duet's agents after the reconnect: %d", n)
	}

	// Revoking the old connection loses nothing.
	if _, err := client.RevokeConnectorConnection(ctx, connect.NewRequest(&semperv1.RevokeConnectorConnectionRequest{Provider: "claude-duet", ConnectionId: oldID})); err != nil {
		t.Fatal(err)
	}
	var texts []string
	handed := 0
	for _, m := range thread(t, client, blog) {
		texts = append(texts, m.Text)
		if m.Role == semperv1.MessageRole_MESSAGE_ROLE_USER {
			if m.Held || m.HandedAt == nil || m.HandedAt.AsTime().Before(rc.AddressChangedAt.AsTime()) {
				t.Errorf("a message after pickup = %+v", m)
			}
			handed++
		}
	}
	all := strings.Join(texts, "\n")
	if handed != 2 || !strings.Contains(all, "The outline is ready.") || !strings.Contains(all, "Use the short title.") {
		t.Fatalf("blog's thread after the revoke: %d handed over in %q", handed, all)
	}
	if rc := reachNow(t, client); rc.Blocked != "" {
		t.Errorf("reach after revoking the old connection = %+v", rc)
	}

	// The log: both requests and how they ended, both connections, the
	// change, the connection left on the old address, the revoke.
	var lg []*semperv1.ConnectorLogEntry
	waitStatus(t, "the log has the connection left on the old address", func() bool {
		lg = relaySetup(t, client, "claude-duet", false).Log
		return slices.ContainsFunc(lg, func(e *semperv1.ConnectorLogEntry) bool { return e.Kind == "unused" })
	})
	kinds := map[string]int{}
	for _, e := range lg {
		kinds[e.Kind+"/"+e.Outcome]++
		for _, secret := range []string{tokenA, tokenB} {
			if strings.Contains(e.Words+e.ClientName+e.Host+e.FromHost, secret) {
				t.Fatalf("a token in the log: %+v", e)
			}
		}
		if e.Kind == "address" && (e.FromHost != tunnelHost || e.Host != nextHost) {
			t.Errorf("the change = %+v", e)
		}
	}
	for _, k := range []string{"request/allowed", "connected/", "address/", "unused/", "revoked/"} {
		want := 1
		if k == "request/allowed" || k == "connected/" {
			want = 2
		}
		if kinds[k] != want {
			t.Errorf("log %s = %d, want %d; the log: %v", k, kinds[k], want, kinds)
		}
	}
}

// reachNow is Claude Duet's reach, from the Inbox's feed.
func reachNow(t *testing.T, client semperv1connect.SemperServiceClient) *semperv1.ConnectorReach {
	t.Helper()
	list, err := client.ListConnectionRequests(context.Background(), connect.NewRequest(&semperv1.ListConnectionRequestsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range list.Msg.Reach {
		if r.Provider == string(mcpconn.DuetID) {
			return r
		}
	}
	t.Fatalf("no reach for Claude Duet: %+v", list.Msg.Reach)
	return nil
}

// send is the person's message to an agent, from the thread.
func send(t *testing.T, client semperv1connect.SemperServiceClient, bot, text, id string) {
	t.Helper()
	if _, err := client.SendPrompt(context.Background(), connect.NewRequest(&semperv1.SendPromptRequest{BotKey: bot, Text: text, ClientRequestId: id})); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, "the message is in the thread", func() bool {
		return slices.ContainsFunc(thread(t, client, bot), func(m *semperv1.Message) bool { return m.Text == text })
	})
}

// thread is an agent's whole thread, oldest run first.
func thread(t *testing.T, client semperv1connect.SemperServiceClient, bot string) []*semperv1.Message {
	t.Helper()
	ctx := context.Background()
	runs, err := client.ListRuns(ctx, connect.NewRequest(&semperv1.ListRunsRequest{BotKey: bot, Limit: 100}))
	if err != nil {
		t.Fatal(err)
	}
	var out []*semperv1.Message
	for i := len(runs.Msg.Runs) - 1; i >= 0; i-- {
		run, err := client.GetRun(ctx, connect.NewRequest(&semperv1.GetRunRequest{RunId: runs.Msg.Runs[i].Id}))
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, run.Msg.Messages...)
	}
	return out
}
