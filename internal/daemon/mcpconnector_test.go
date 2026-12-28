package daemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/gen/semper/v1/semperv1connect"
	"github.com/dalton-hq/semper/internal/official"
	"github.com/dalton-hq/semper/internal/official/events"
	"github.com/dalton-hq/semper/internal/provider"
	mcpconn "github.com/dalton-hq/semper/internal/provider/connector"
)

const (
	publicHost  = "mac.tail1.ts.net"
	duetBack    = "https://claude.ai/api/mcp/auth_callback"
	dotsHook    = "https://chatgpt.com/backend-api/mcp/events/e1"
	dotsSecret  = "whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw"
	theVerifier = "a-verifier-that-is-long-enough-to-pass-the-forty-three-char-rule"
)

// toServer dials one test server whatever the address: a request for
// chatgpt.com or this Mac's ts.net name reaches the fake, never the internet.
func toServer(srv *httptest.Server) *http.Client {
	addr := srv.Listener.Addr().String()
	tr := &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		},
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // a test server
	}
	return &http.Client{Transport: tr, Timeout: 10 * time.Second}
}

// fakeDot is ChatGPT's end of MCP Events: it echoes the challenge and keeps
// every event, with whether its signature held.
type fakeDot struct {
	mu     sync.Mutex
	events []map[string]any
	signed []bool
}

func (f *fakeDot) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	if body["type"] == "verification" {
		_ = json.NewEncoder(w).Encode(map[string]any{"challenge": body["challenge"]})
		return
	}
	ts, _ := strconv.ParseInt(r.Header.Get("webhook-timestamp"), 10, 64)
	want, _ := events.Sign(dotsSecret, r.Header.Get("webhook-id"), ts, raw)
	f.mu.Lock()
	f.events, f.signed = append(f.events, body), append(f.signed, want == r.Header.Get("webhook-signature"))
	f.mu.Unlock()
	w.WriteHeader(http.StatusAccepted)
}

func (f *fakeDot) got() ([]map[string]any, []bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]map[string]any(nil), f.events...), append([]bool(nil), f.signed...)
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

type connDoor struct {
	t    *testing.T
	base string // http://127.0.0.1:port
	// client reaches base: nil is the loopback's own. public is the origin
	// OAuth names: "" is this Mac's Funnel name.
	client *http.Client
	public string
	// waiting runs while the request waits for the person, before Allow.
	waiting func(page string)
}

func (d connDoor) do(method, path, ctype, body string, headers map[string]string) (*http.Response, string) {
	d.t.Helper()
	req, _ := http.NewRequest(method, d.base+path, strings.NewReader(body))
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	hc := &http.Client{}
	if d.client != nil {
		hc.Transport, hc.Timeout = d.client.Transport, d.client.Timeout
	}
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := hc.Do(req)
	if err != nil {
		d.t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	return res, string(b)
}

// connected is what one walk through OAuth gave: the access token, and the
// page's request id and the code, which must never show anywhere else.
type connected struct{ Token, PageID, Code string }

var (
	pageIDRe = regexp.MustCompile(`request=(smp_req_[A-Za-z0-9_-]+)`)
	matchRe  = regexp.MustCompile(`class="match">([a-z]+)<`)
)

// connect walks OAuth as claude.ai or ChatGPT would, while the person allows
// the request in Semper's app (DECISIONS 283), and returns an access token.
func (d connDoor) connect(p mcpconn.Platform, redirect string, app semperv1connect.SemperServiceClient) string {
	d.t.Helper()
	return d.connectAll(p, redirect, app).Token
}

func (d connDoor) connectAll(p mcpconn.Platform, redirect string, app semperv1connect.SemperServiceClient) connected {
	d.t.Helper()
	reg, _ := json.Marshal(map[string]any{"client_name": p.App, "redirect_uris": []string{redirect}, "token_endpoint_auth_method": "none",
		"grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"}})
	res, body := d.do(http.MethodPost, "/oauth/"+p.Slug+"/register", "application/json", string(reg), nil)
	if res.StatusCode != http.StatusCreated {
		d.t.Fatalf("register: %d %s", res.StatusCode, body)
	}
	var client struct {
		ID string `json:"client_id"`
	}
	_ = json.Unmarshal([]byte(body), &client)
	sum := sha256.Sum256([]byte(theVerifier))
	public := d.public
	if public == "" {
		public = "https://" + publicHost
	}
	resource := p.Resource(public)
	v := url.Values{"response_type": {"code"}, "client_id": {client.ID}, "redirect_uri": {redirect}, "state": {"s"}, "resource": {resource},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"}}
	res, body = d.do(http.MethodGet, "/oauth/"+p.Slug+"/authorize?"+v.Encode(), "", "", nil)
	rid, match := pageIDRe.FindStringSubmatch(body), matchRe.FindStringSubmatch(body)
	if res.StatusCode != http.StatusOK || rid == nil || match == nil {
		d.t.Fatalf("authorize: %d %s", res.StatusCode, body)
	}
	if d.waiting != nil {
		d.waiting(rid[1])
	}
	allowIn(d.t, app, p, match[1])
	res, body = d.do(http.MethodGet, "/oauth/"+p.Slug+"/continue?request="+rid[1], "", "", nil)
	if res.StatusCode != http.StatusSeeOther {
		d.t.Fatalf("continue: %d %s", res.StatusCode, body)
	}
	back, _ := url.Parse(res.Header.Get("Location"))
	tv := url.Values{"grant_type": {"authorization_code"}, "code": {back.Query().Get("code")}, "client_id": {client.ID},
		"redirect_uri": {redirect}, "code_verifier": {theVerifier}, "resource": {resource}}
	res, body = d.do(http.MethodPost, "/oauth/"+p.Slug+"/token", "application/x-www-form-urlencoded", tv.Encode(), nil)
	var tok struct {
		Access string `json:"access_token"`
	}
	_ = json.Unmarshal([]byte(body), &tok)
	if res.StatusCode != http.StatusOK || tok.Access == "" {
		d.t.Fatalf("token: %d %s", res.StatusCode, body)
	}
	return connected{Token: tok.Access, PageID: rid[1], Code: back.Query().Get("code")}
}

// allowIn is the person in Semper's app: they pick the word the page shows,
// and click Allow.
func allowIn(t *testing.T, app semperv1connect.SemperServiceClient, p mcpconn.Platform, match string) {
	t.Helper()
	ctx := context.Background()
	list, err := app.ListConnectionRequests(ctx, connect.NewRequest(&semperv1.ListConnectionRequestsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range list.Msg.Requests {
		if q.Provider == string(p.ID) && slices.Contains(q.Words, match) {
			if q.Name != p.Name || q.ExpiresAt == nil {
				t.Fatalf("the app's request = %+v", q)
			}
			if _, err := app.AllowConnection(ctx, connect.NewRequest(&semperv1.AllowConnectionRequest{Provider: q.Provider, Match: match})); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
	t.Fatalf("the app shows no %s request with %q: %+v", p.Name, match, list.Msg.Requests)
}

func (d connDoor) rpc(path, token, body string) (*http.Response, string) {
	return d.do(http.MethodPost, path, "application/json", body, map[string]string{"Authorization": "Bearer " + token, "Accept": "application/json, text/event-stream"})
}

func mcpAt(t *testing.T, port int, path, token string) *mcp.ClientSession {
	t.Helper()
	c := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	tr := &mcp.StreamableClientTransport{Endpoint: fmt.Sprintf("http://127.0.0.1:%d%s", port, path),
		HTTPClient: &http.Client{Transport: bearerTransport{token}}, MaxRetries: -1}
	s, err := c.Connect(context.Background(), tr, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// TestTheConnectorEndToEnd: Claude Duet and an OpenAI dot connect with the
// person's code, report through their own paths, get the person's words,
// and lose their way in the moment the person revokes them.
// An app calls Semper for a platform that is off: the Inbox says so until the
// platform is on or you dismiss it (DECISIONS 358).
func TestAnAppCallsAPlatformThatIsOff(t *testing.T) {
	port, ports := freePort(t), make(chan int, 4)
	r := start(t, shortDir(t), func(o *Options) {
		o.Official = &OfficialOptions{Store: NewMemOfficialStore(OfficialSettings{Port: port}, ""), Listening: func(p int, _ string) { ports <- p },
			Connector: &MCPConnectorOptions{Store: NewMemMCPConnectorStore(MCPConnectorSettings{On: []provider.ID{mcpconn.DuetID}}),
				Funnel: func(context.Context, int) official.Funnel { return official.Funnel{} }}}
	})
	select {
	case <-ports:
	case <-time.After(15 * time.Second):
		t.Fatal("the door never listened")
	}
	client, ctx := apiClient(r, signIn(t, r)), context.Background()
	d := connDoor{t: t, base: fmt.Sprintf("http://127.0.0.1:%d", port)}
	knock := func(path string) {
		t.Helper()
		if res, _ := d.rpc(path, "", `{"jsonrpc":"2.0","id":1,"method":"initialize"}`); res.StatusCode != http.StatusNotFound {
			t.Fatalf("%s = %d", path, res.StatusCode)
		}
	}
	said := func() (who []string) {
		t.Helper()
		res, err := client.ListConnectionRequests(ctx, connect.NewRequest(&semperv1.ListConnectionRequestsRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range res.Msg.Expired {
			if !e.PlatformOff || e.ExpiredAt == nil || e.Id == "" {
				t.Errorf("the line = %v", e)
			}
			who = append(who, e.Name)
		}
		return who
	}
	knock("/mcp/other")
	knock("/mcp/other")
	knock("/mcp/muse")
	if got := said(); strings.Join(got, ", ") != "Meta Muse, Another MCP agent" {
		t.Fatalf("said %v", got)
	}
	// Dismissed, it stays away while the app goes on trying.
	if _, err := client.DenyConnection(ctx, connect.NewRequest(&semperv1.DenyConnectionRequest{Provider: "meta-muse"})); err != nil {
		t.Fatal(err)
	}
	knock("/mcp/muse")
	if got := said(); strings.Join(got, ", ") != "Another MCP agent" {
		t.Fatalf("said %v", got)
	}
	// Turned on, there is nothing to say.
	if _, err := client.TurnOnConnector(ctx, connect.NewRequest(&semperv1.TurnOnConnectorRequest{Provider: "mcp-agent"})); err != nil {
		t.Fatal(err)
	}
	if got := said(); len(got) != 0 {
		t.Fatalf("said %v", got)
	}
}

func TestTheConnectorEndToEnd(t *testing.T) {
	dot := &fakeDot{}
	chatgpt := httptest.NewTLSServer(dot)
	t.Cleanup(chatgpt.Close)
	port := freePort(t)
	// This Mac as Funnel shows it: TLS in front of the door.
	funnel := httptest.NewTLSServer(httputil.NewSingleHostReverseProxy(&url.URL{Scheme: "http", Host: fmt.Sprintf("127.0.0.1:%d", port)}))
	t.Cleanup(funnel.Close)
	cstore := NewMemMCPConnectorStore(MCPConnectorSettings{On: []provider.ID{mcpconn.DuetID, mcpconn.DotsID}})
	ports := make(chan int, 4)
	r := start(t, shortDir(t), func(o *Options) {
		o.Official = &OfficialOptions{Store: NewMemOfficialStore(OfficialSettings{Port: port}, ""),
			Listening: func(p int, _ string) { ports <- p },
			Connector: &MCPConnectorOptions{Store: cstore,
				Funnel: func(_ context.Context, p int) official.Funnel {
					return official.Funnel{Tailscale: official.Tailscale{Installed: true, LoggedIn: true, DNSName: publicHost}, Public: p == port}
				},
				DoorClient: toServer(funnel), EventsClient: toServer(chatgpt)}}
	})
	select {
	case <-ports:
	case <-time.After(15 * time.Second):
		t.Fatal("the door never listened")
	}
	client := apiClient(r, signIn(t, r))
	ctx := context.Background()
	d := connDoor{t: t, base: fmt.Sprintf("http://127.0.0.1:%d", port)}

	// Grok Bot is off: its path is closed while the others answer.
	if res, _ := d.rpc("/mcp", "x", "{}"); res.StatusCode != http.StatusNotFound {
		t.Errorf("/mcp with official mode off = %d", res.StatusCode)
	}
	// Before Semper knows its public name, OAuth cannot name itself.
	if res, _ := d.do(http.MethodGet, "/.well-known/oauth-protected-resource/mcp/duet", "", "", nil); res.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("metadata before Funnel was seen = %d", res.StatusCode)
	}
	got, err := client.GetConnectorSetup(ctx, connect.NewRequest(&semperv1.GetConnectorSetupRequest{Provider: "claude-duet", CheckFunnel: true, CheckDoor: true}))
	if err != nil {
		t.Fatal(err)
	}
	st := got.Msg.Setup
	if !st.On || int(st.Port) != port || st.ConnectorUrl != "https://"+publicHost+"/mcp/duet" || st.Funnel == nil || !st.Funnel.Public ||
		st.FunnelCommand != fmt.Sprintf("tailscale funnel --bg %d", port) || !strings.Contains(st.Instructions, "a short name for yourself") ||
		strings.Contains(st.Instructions, "`duet`") {
		t.Fatalf("duet setup = %+v", st)
	}
	if st.Door == nil || !st.Door.Ok {
		t.Fatalf("door check = %+v", st.Door)
	}
	if saved, _ := cstore.Load(); saved.PublicHost != publicHost {
		t.Errorf("the public name was not kept: %+v", saved)
	}

	// A stranger without the code gets nowhere.
	if res, _ := d.rpc("/mcp/duet", "smp_at_made_up", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); res.StatusCode != http.StatusUnauthorized ||
		!strings.Contains(res.Header.Get("WWW-Authenticate"), `resource_metadata="https://`+publicHost+`/.well-known/oauth-protected-resource/mcp/duet"`) {
		t.Fatalf("a made-up token = %d %q", res.StatusCode, res.Header.Get("WWW-Authenticate"))
	}

	duetToken := d.connect(mcpconn.Duet, duetBack, client)
	dotsToken := d.connect(mcpconn.Dots, "https://chatgpt.com/connector_platform_oauth_redirect", client)
	if again, _ := client.GetConnectorSetup(ctx, connect.NewRequest(&semperv1.GetConnectorSetupRequest{Provider: "claude-duet"})); len(again.Msg.Setup.Connections) != 1 ||
		again.Msg.Setup.Connections[0].RedirectHost != "claude.ai" {
		t.Fatalf("after approval = %+v", again.Msg.Setup)
	}
	// One platform's token opens only its own path.
	if res, _ := d.rpc("/mcp/dots", duetToken, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("Duet's token on the dots path = %d", res.StatusCode)
	}

	// Duet checks in and asks about an approval waiting in Duet.
	duet := mcpAt(t, port, "/mcp/duet", duetToken)
	callTool(t, duet, "semper_checkin", map[string]any{"agent": "planner", "run_title": "Weekly plan"})
	callTool(t, duet, "semper_ask", map[string]any{"agent": "planner", "question": "Approve the calendar change in Duet?", "options": []string{"Done"}, "in_app": true})
	snap := waitFor(t, client, "Duet's agent and its ask", func(s *semperv1.GetSnapshotResponse) bool {
		for _, in := range s.Interrupts {
			if in.BotKey == "claude-duet:planner" && in.Ask != nil {
				return true
			}
		}
		return false
	})
	var askID string
	for _, in := range snap.Interrupts {
		if in.BotKey == "claude-duet:planner" {
			askID = in.Id
		}
	}
	if _, err := client.AnswerAsk(ctx, connect.NewRequest(&semperv1.AnswerAskRequest{InterruptId: askID, Action: semperv1.AskAction_ASK_ACTION_CHOOSE,
		Values: []string{"Done"}, ClientRequestId: "a1"})); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, "Duet's answer waits for semper_answers", func() bool {
		res := callTool(t, duet, "semper_answers", map[string]any{"agent": "planner"})
		b, _ := json.Marshal(res.StructuredContent)
		return strings.Contains(string(b), `"text":"Done"`)
	})

	// A dot subscribes, then a message to it is one signed event.
	sub := fmt.Sprintf(`{"jsonrpc":"2.0","id":2,"method":"events/subscribe","params":{"name":"answers_waiting","arguments":{"agent":"scout"},"delivery":{"mode":"webhook","url":%q,"secret":%q}}}`, dotsHook, dotsSecret)
	if res, body := d.rpc("/mcp/dots", dotsToken, sub); res.StatusCode != http.StatusOK || !strings.Contains(body, `"id":"sub_`) {
		t.Fatalf("subscribe = %d %s", res.StatusCode, body)
	}
	dots := mcpAt(t, port, "/mcp/dots", dotsToken)
	callTool(t, dots, "semper_checkin", map[string]any{"agent": "scout", "run_title": "Inbox sweep"})
	waitFor(t, client, "the dot", func(s *semperv1.GetSnapshotResponse) bool { return hasBot(s, "openai-dots:scout") })
	if _, err := client.SendPrompt(ctx, connect.NewRequest(&semperv1.SendPromptRequest{BotKey: "openai-dots:scout", Text: "Skip the newsletters", ClientRequestId: "m1"})); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, "the dot was woken", func() bool { evs, _ := dot.got(); return len(evs) == 1 })
	evs, signed := dot.got()
	if data, _ := evs[0]["data"].(map[string]any); evs[0]["name"] != "answers_waiting" || data["agent"] != "scout" || !signed[0] ||
		strings.Contains(fmt.Sprint(evs[0]), "newsletters") {
		t.Fatalf("event = %v signed %v", evs[0], signed)
	}
	res := callTool(t, dots, "semper_answers", map[string]any{"agent": "scout"})
	if b, _ := json.Marshal(res.StructuredContent); !strings.Contains(string(b), "Skip the newsletters") {
		t.Fatalf("the dot picked up %s", b)
	}
	ds, _ := client.GetConnectorSetup(ctx, connect.NewRequest(&semperv1.GetConnectorSetupRequest{Provider: "openai-dots"}))
	if len(ds.Msg.Setup.Agents) != 1 || !ds.Msg.Setup.Agents[0].Subscribed || ds.Msg.Setup.WayBack != "events" {
		t.Fatalf("dots setup = %+v", ds.Msg.Setup)
	}

	// Revoked: Duet's token stops at once.
	if _, err := client.RevokeConnectorConnection(ctx, connect.NewRequest(&semperv1.RevokeConnectorConnectionRequest{Provider: "claude-duet"})); err != nil {
		t.Fatal(err)
	}
	if res, _ := d.rpc("/mcp/duet", duetToken, `{"jsonrpc":"2.0","id":3,"method":"tools/list"}`); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("a revoked token = %d", res.StatusCode)
	}
	// Turned off: dots' path closes, its subscription and connection go,
	// and the door stays open for Duet.
	if _, err := client.TurnOffConnector(ctx, connect.NewRequest(&semperv1.TurnOffConnectorRequest{Provider: "openai-dots"})); err != nil {
		t.Fatal(err)
	}
	if res, _ := d.rpc("/mcp/dots", dotsToken, `{"jsonrpc":"2.0","id":4,"method":"tools/list"}`); res.StatusCode != http.StatusNotFound {
		t.Fatalf("dots off = %d", res.StatusCode)
	}
	if s, _ := cstore.Load(); len(s.On) != 1 || s.On[0] != mcpconn.DuetID {
		t.Fatalf("settings = %+v", s)
	}
	if _, err := client.TurnOnConnector(ctx, connect.NewRequest(&semperv1.TurnOnConnectorRequest{Provider: "openai-dots"})); err != nil {
		t.Fatal(err)
	}
	if res, _ := d.rpc("/mcp/dots", dotsToken, `{"jsonrpc":"2.0","id":5,"method":"tools/list"}`); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("an old dots token after off and on = %d", res.StatusCode)
	}
	// Off with both: the door stops listening.
	for _, p := range []string{"claude-duet", "openai-dots"} {
		if _, err := client.TurnOffConnector(ctx, connect.NewRequest(&semperv1.TurnOffConnectorRequest{Provider: p})); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := http.Post(d.base+"/mcp/duet", "application/json", bytes.NewReader(nil)); err == nil {
		t.Error("the door still listens with every platform off")
	}
}
