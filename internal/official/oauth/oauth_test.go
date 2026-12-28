package oauth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/official/connlog"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/connector"
)

const base = "https://mac.tail1.ts.net"

const (
	chatgptRedirect = "https://chatgpt.com/connector_platform_oauth_redirect"
	museRegistered  = "https://agent.meta.ai/api/hatch/oauth/callback"
	museDocument    = "https://muse.ai/oauth/client.json"
	museRedirect    = "https://muse.ai/api/hatch/oauth/callback"
	claudeRedirect  = "https://claude.ai/api/mcp/auth_callback"
	rakazoRedirect  = "http://127.0.0.1:5173/mcp/oauth/callback"
	verifier        = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk_verifier_0001"
)

func challengeOf(v string) string {
	sum := sha256.Sum256([]byte(v))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

type fakeFetcher struct {
	docs  map[string]Client
	calls []string
}

func (f *fakeFetcher) Fetch(_ context.Context, _ provider.ID, url string) (Client, error) {
	f.calls = append(f.calls, url)
	c, ok := f.docs[url]
	if !ok {
		return Client{}, errors.New("404")
	}
	return c, nil
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

type rig struct {
	t        *testing.T
	s        *Server
	store    *MemStore
	srv      *httptest.Server
	now      time.Time
	on       map[provider.ID]bool
	fetch    *fakeFetcher
	approved []Grant
	logs     *syncBuf
	public   string
	connLog  *connlog.MemStore
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{t: t, store: NewMemStore(), now: time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC), logs: &syncBuf{}, public: base, connLog: connlog.NewMemStore(),
		on: map[provider.ID]bool{connector.DuetID: true, connector.DotsID: true, connector.MuseID: true, connector.RakazoID: true, connector.OtherID: true},
		fetch: &fakeFetcher{docs: map[string]Client{
			museDocument:                            {Name: "Muse", RedirectURIs: []string{museRedirect}},
			"https://chatgpt.com/oauth/client.json": {Name: "ChatGPT", RedirectURIs: []string{chatgptRedirect, "https://evil.example/cb"}},
		}}}
	r.s = New(Options{Store: r.store, Public: func() string { return r.public }, On: func(p provider.ID) bool { return r.on[p] },
		Fetch: r.fetch, Now: func() time.Time { return r.now }, OnApproved: func(g Grant) { r.approved = append(r.approved, g) },
		Log:    connlog.New(r.connLog, func() time.Time { return r.now }, nil),
		Logger: slog.New(slog.NewTextHandler(r.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))})
	r.srv = httptest.NewServer(r.s)
	t.Cleanup(r.srv.Close)
	return r
}

var noRedirect = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (r *rig) do(method, path string, body io.Reader, mutate func(*http.Request)) (*http.Response, string) {
	r.t.Helper()
	req, _ := http.NewRequest(method, r.srv.URL+path, body)
	if mutate != nil {
		mutate(req)
	}
	res, err := noRedirect.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	return res, string(b)
}

func form(v url.Values) (io.Reader, func(*http.Request)) {
	return strings.NewReader(v.Encode()), func(r *http.Request) { r.Header.Set("Content-Type", "application/x-www-form-urlencoded") }
}

func (r *rig) post(path string, v url.Values, mutate func(*http.Request)) (*http.Response, string) {
	body, ct := form(v)
	return r.do(http.MethodPost, path, body, func(req *http.Request) {
		ct(req)
		if mutate != nil {
			mutate(req)
		}
	})
}

// register registers a client for a platform, as claude.ai or ChatGPT does.
func (r *rig) register(slug string, redirects ...string) string {
	r.t.Helper()
	b, _ := json.Marshal(map[string]any{"client_name": "Claude", "redirect_uris": redirects, "grant_types": []string{"authorization_code", "refresh_token"},
		"response_types": []string{"code"}, "token_endpoint_auth_method": "none"})
	res, body := r.do(http.MethodPost, "/oauth/"+slug+"/register", bytes.NewReader(b), func(req *http.Request) { req.Header.Set("Content-Type", "application/json") })
	if res.StatusCode != http.StatusCreated {
		r.t.Fatalf("register: %d %s", res.StatusCode, body)
	}
	var out struct {
		ClientID string `json:"client_id"`
		Method   string `json:"token_endpoint_auth_method"`
	}
	json.Unmarshal([]byte(body), &out)
	if out.ClientID == "" || out.Method != "none" {
		r.t.Fatalf("registered %s", body)
	}
	return out.ClientID
}

func authParams(p connector.Platform, client, redirect string) url.Values {
	return url.Values{"response_type": {"code"}, "client_id": {client}, "redirect_uri": {redirect}, "state": {"st-1"},
		"code_challenge": {challengeOf(verifier)}, "code_challenge_method": {"S256"}, "resource": {p.Resource(base)}, "scope": {"semper offline_access"}}
}

var (
	ridRe   = regexp.MustCompile(`request=(smp_req_[A-Za-z0-9_-]+)`)
	matchRe = regexp.MustCompile(`class="match">([a-z]+)<`)
)

// open opens the authorize page as the person's browser does, and returns
// the request's page id and the match word the page shows.
func (r *rig) open(p connector.Platform, v url.Values) (rid, match, page string) {
	r.t.Helper()
	res, page := r.do(http.MethodGet, "/oauth/"+p.Slug+"/authorize?"+v.Encode(), nil, nil)
	if res.StatusCode != http.StatusOK {
		r.t.Fatalf("authorize: %d %s", res.StatusCode, page)
	}
	m, w := ridRe.FindStringSubmatch(page), matchRe.FindStringSubmatch(page)
	if m == nil || w == nil {
		r.t.Fatalf("the page names no request or no match word: %s", page)
	}
	return m[1], w[1], page
}

// request is the platform's waiting request as the app sees it.
func (r *rig) request(p provider.ID) Request {
	r.t.Helper()
	for _, q := range r.s.Requests() {
		if q.Provider == p {
			return q
		}
	}
	r.t.Fatalf("no request for %s in %+v", p, r.s.Requests())
	return Request{}
}

func (r *rig) status(slug, rid string) string {
	r.t.Helper()
	res, body := r.do(http.MethodGet, "/oauth/"+slug+"/status?request="+url.QueryEscape(rid), nil, nil)
	if res.StatusCode != http.StatusOK {
		r.t.Fatalf("status: %d %s", res.StatusCode, body)
	}
	var out map[string]string
	if err := json.Unmarshal([]byte(body), &out); err != nil || len(out) != 1 {
		r.t.Fatalf("status says more than its state: %s", body)
	}
	return out["state"]
}

func (r *rig) goOn(slug, rid string) (*http.Response, string) {
	r.t.Helper()
	return r.do(http.MethodGet, "/oauth/"+slug+"/continue?request="+url.QueryEscape(rid), nil, nil)
}

// approve walks the page and the person's Allow in Semper, and returns the
// redirect's query.
func (r *rig) approve(p connector.Platform, v url.Values) url.Values {
	r.t.Helper()
	rid, match, _ := r.open(p, v)
	if q := r.request(p.ID); !slices.Contains(q.Words, match) {
		r.t.Fatalf("the app offers %q, the page shows %q", q.Words, match)
	}
	if err := r.s.Allow(p.ID, match); err != nil {
		r.t.Fatal(err)
	}
	if st := r.status(p.Slug, rid); st != StateAllowed {
		r.t.Fatalf("status after Allow: %s", st)
	}
	res, body := r.goOn(p.Slug, rid)
	if res.StatusCode != http.StatusSeeOther {
		r.t.Fatalf("continue: %d %s", res.StatusCode, body)
	}
	u, _ := url.Parse(res.Header.Get("Location"))
	return u.Query()
}

func cloneValues(v url.Values) url.Values {
	out := url.Values{}
	for k, vs := range v {
		out[k] = append([]string(nil), vs...)
	}
	return out
}

type tokens struct {
	Access, Refresh string
	Error           string
	Status          int
}

func (r *rig) exchange(p connector.Platform, v url.Values) tokens {
	r.t.Helper()
	res, body := r.post("/oauth/"+p.Slug+"/token", v, nil)
	var out struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		TokenType    string `json:"token_type"`
		ExpiresIn    int    `json:"expires_in"`
		Error        string `json:"error"`
	}
	json.Unmarshal([]byte(body), &out)
	if out.AccessToken != "" && (out.TokenType != "Bearer" || out.ExpiresIn != 3600 || res.Header.Get("Cache-Control") != "no-store") {
		r.t.Errorf("token answer %s", body)
	}
	return tokens{out.AccessToken, out.RefreshToken, out.Error, res.StatusCode}
}

func codeGrant(client, code, redirect, verifier string) url.Values {
	return url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {client}, "redirect_uri": {redirect},
		"code_verifier": {verifier}, "resource": {connector.Duet.Resource(base)}}
}

func TestMetadataFollowsTheMCPAuthorizationSpec(t *testing.T) {
	r := newRig(t)
	_, body := r.do(http.MethodGet, "/.well-known/oauth-protected-resource/mcp/dots", nil, nil)
	var prm map[string]any
	json.Unmarshal([]byte(body), &prm)
	if prm["resource"] != base+"/mcp/dots" || prm["authorization_servers"].([]any)[0] != base+"/oauth/dots" {
		t.Errorf("protected resource metadata %s", body)
	}
	_, body = r.do(http.MethodGet, "/.well-known/oauth-authorization-server/oauth/dots", nil, nil)
	var as map[string]any
	json.Unmarshal([]byte(body), &as)
	for k, want := range map[string]any{
		"issuer": base + "/oauth/dots", "authorization_endpoint": base + "/oauth/dots/authorize", "token_endpoint": base + "/oauth/dots/token",
		"registration_endpoint": base + "/oauth/dots/register", "client_id_metadata_document_supported": true,
		"authorization_response_iss_parameter_supported": true,
	} {
		if as[k] != want {
			t.Errorf("%s = %v, want %v", k, as[k], want)
		}
	}
	if j, _ := json.Marshal(as["code_challenge_methods_supported"]); string(j) != `["S256"]` {
		t.Errorf("PKCE methods %s", j)
	}
	if j, _ := json.Marshal(as["token_endpoint_auth_methods_supported"]); string(j) != `["none"]` {
		t.Errorf("auth methods %s", j)
	}
	// Another MCP agent registers; Semper reads no metadata document for it.
	_, body = r.do(http.MethodGet, "/.well-known/oauth-authorization-server/oauth/other", nil, nil)
	if !strings.Contains(body, `"client_id_metadata_document_supported":false`) {
		t.Errorf("other: %s", body)
	}
	// Grok Bot signs in with its key: no OAuth at all.
	if res, _ := r.do(http.MethodGet, "/.well-known/oauth-protected-resource/mcp", nil, nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("Grok Bot's path: %d", res.StatusCode)
	}
	// A platform that is off is not there; an unknown public address is said.
	r.on[connector.DuetID] = false
	if res, _ := r.do(http.MethodGet, "/.well-known/oauth-authorization-server/oauth/duet", nil, nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("duet off: %d", res.StatusCode)
	}
	r.public = ""
	if res, body := r.do(http.MethodGet, "/.well-known/oauth-authorization-server/oauth/dots", nil, nil); res.StatusCode != http.StatusServiceUnavailable || !strings.Contains(body, "public address") {
		t.Errorf("no public address: %d %s", res.StatusCode, body)
	}
}

func TestTheWholeFlowWithRefreshRotation(t *testing.T) {
	r := newRig(t)
	p := connector.Duet
	client := r.register("duet", claudeRedirect)
	v := authParams(p, client, claudeRedirect)

	res, page := r.do(http.MethodGet, "/oauth/duet/authorize?"+v.Encode(), nil, nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(page, "<strong>Claude</strong> wants to connect to Semper as Claude Duet") ||
		!strings.Contains(page, "In Semper on your computer, pick this word, then click Allow:") ||
		!strings.Contains(page, "claude.ai") || res.Header.Get("X-Frame-Options") != "DENY" || !strings.Contains(res.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatalf("page %d %s", res.StatusCode, page)
	}
	pageRID := ridRe.FindStringSubmatch(page)[1]
	if q := r.request(connector.DuetID); !slices.Equal(q.RedirectHosts, []string{"claude.ai"}) || q.Local || len(q.Words) != 1+decoys ||
		!q.ExpiresAt.Equal(r.now.Add(RequestTTL)) || strings.Contains(q.ID, pageRID) {
		t.Fatalf("the app's request %+v", q)
	}
	// Opening the page again is a new request, beside the first.
	back := r.approve(p, v)
	if back.Get("state") != "st-1" || back.Get("iss") != base+"/oauth/duet" || back.Get("code") == "" {
		t.Fatalf("redirect %v", back)
	}
	if len(r.approved) != 1 || r.approved[0].ClientName != "Claude" || r.approved[0].RedirectHost != "claude.ai" {
		t.Fatalf("approved %+v", r.approved)
	}
	tok := r.exchange(p, codeGrant(client, back.Get("code"), claudeRedirect, verifier))
	if tok.Access == "" || tok.Refresh == "" {
		t.Fatalf("tokens %+v", tok)
	}
	ctx := context.Background()
	grant, ok := r.s.Check(ctx, tok.Access, connector.DuetID)
	if !ok || grant != r.approved[0].ID {
		t.Fatal("the access token works on Duet")
	}
	if _, ok := r.s.Check(ctx, tok.Access, connector.DotsID); ok {
		t.Fatal("a Duet token is not a dots token")
	}
	if g, _ := r.s.Grants(ctx, connector.DuetID); len(g) != 1 || g[0].LastUsedAt.IsZero() {
		t.Fatalf("grants %+v", g)
	}

	// Refresh rotates: a new pair, and the old refresh token is spent.
	refresh := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tok.Refresh}, "client_id": {client}}
	next := r.exchange(p, refresh)
	if next.Access == "" || next.Refresh == "" || next.Refresh == tok.Refresh {
		t.Fatalf("refresh %+v", next)
	}
	// A second use of the spent refresh token: someone else has it, so the connection ends.
	if again := r.exchange(p, refresh); again.Error != "invalid_grant" {
		t.Fatalf("reuse %+v", again)
	}
	if _, ok := r.s.Check(ctx, next.Access, connector.DuetID); ok {
		t.Fatal("after a reused refresh token every token of the connection stops")
	}
	for _, secret := range []string{tok.Access, tok.Refresh, next.Access, next.Refresh, back.Get("code"), pageRID} {
		if strings.Contains(r.logs.String(), secret) {
			t.Fatalf("a token reached the log")
		}
	}
	r.store.mu.Lock()
	for h := range r.store.tokens {
		if strings.HasPrefix(h, "smp_") {
			t.Fatal("a token is kept as itself")
		}
	}
	r.store.mu.Unlock()
}

func TestBadExchangesAreRefused(t *testing.T) {
	r := newRig(t)
	p := connector.Duet
	client := r.register("duet", claudeRedirect)
	fresh := func() string { return r.approve(p, authParams(p, client, claudeRedirect)).Get("code") }

	cases := []struct {
		name string
		v    func(code string) url.Values
		want string
	}{
		{"wrong PKCE verifier", func(c string) url.Values { return codeGrant(client, c, claudeRedirect, strings.Repeat("x", 43)) }, "invalid_grant"},
		{"no verifier", func(c string) url.Values { return codeGrant(client, c, claudeRedirect, "") }, "invalid_grant"},
		{"another client", func(c string) url.Values { return codeGrant("smp_client_other", c, claudeRedirect, verifier) }, "invalid_grant"},
		{"another redirect", func(c string) url.Values { return codeGrant(client, c, "https://claude.ai/other", verifier) }, "invalid_grant"},
		{"a made-up code", func(string) url.Values { return codeGrant(client, "smp_code_nope", claudeRedirect, verifier) }, "invalid_grant"},
		{"another resource", func(c string) url.Values {
			v := codeGrant(client, c, claudeRedirect, verifier)
			v.Set("resource", base+"/mcp/dots")
			return v
		}, "invalid_target"},
		{"an unknown grant type", func(c string) url.Values { return url.Values{"grant_type": {"client_credentials"}} }, "unsupported_grant_type"},
	}
	for _, c := range cases {
		if got := r.exchange(p, c.v(fresh())); got.Error != c.want || got.Access != "" {
			t.Errorf("%s: %+v, want %s", c.name, got, c.want)
		}
	}

	// A code on another platform's issuer is not a code there.
	code := fresh()
	atDots := codeGrant(client, code, claudeRedirect, verifier)
	atDots.Del("resource")
	if got := r.exchange(connector.Dots, atDots); got.Error != "invalid_grant" {
		t.Errorf("Duet's code at dots: %+v", got)
	}

	// A replayed code: refused, and the connection it made is revoked.
	code = fresh()
	first := r.exchange(p, codeGrant(client, code, claudeRedirect, verifier))
	if first.Access == "" {
		t.Fatalf("first use %+v", first)
	}
	if again := r.exchange(p, codeGrant(client, code, claudeRedirect, verifier)); again.Error != "invalid_grant" {
		t.Fatalf("replay %+v", again)
	}
	if _, ok := r.s.Check(context.Background(), first.Access, connector.DuetID); ok {
		t.Fatal("a replayed code revokes its connection")
	}

	// An expired code.
	code = fresh()
	r.now = r.now.Add(CodeTTL + time.Second)
	if got := r.exchange(p, codeGrant(client, code, claudeRedirect, verifier)); got.Error != "invalid_grant" {
		t.Errorf("expired code: %+v", got)
	}
	// From a web page.
	res, _ := r.post("/oauth/duet/token", codeGrant(client, fresh(), claudeRedirect, verifier), func(req *http.Request) { req.Header.Set("Origin", "https://evil.example") })
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("token from a browser: %d", res.StatusCode)
	}
}

func TestExpiredAndRevokedTokensStopWorking(t *testing.T) {
	r := newRig(t)
	p := connector.Dots
	ctx := context.Background()
	v := authParams(p, "https://chatgpt.com/oauth/client.json", chatgptRedirect)
	v.Set("resource", p.Resource(base))
	back := r.approve(p, v)
	ex := codeGrant("https://chatgpt.com/oauth/client.json", back.Get("code"), chatgptRedirect, verifier)
	ex.Set("resource", p.Resource(base))
	tok := r.exchange(p, ex)
	if _, ok := r.s.Check(ctx, tok.Access, connector.DotsID); !ok {
		t.Fatalf("CIMD client's token %+v", tok)
	}
	r.now = r.now.Add(AccessTTL)
	if _, ok := r.s.Check(ctx, tok.Access, connector.DotsID); ok {
		t.Fatal("an access token lives an hour")
	}
	next := r.exchange(p, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tok.Refresh}, "client_id": {"https://chatgpt.com/oauth/client.json"}})
	if _, ok := r.s.Check(ctx, next.Access, connector.DotsID); !ok {
		t.Fatalf("refreshed %+v", next)
	}
	grants, _ := r.s.Grants(ctx, connector.DotsID)
	if err := r.s.Revoke(ctx, grants[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.s.Check(ctx, next.Access, connector.DotsID); ok {
		t.Fatal("a revoked connection's token")
	}
	if got := r.exchange(p, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {next.Refresh}, "client_id": {"https://chatgpt.com/oauth/client.json"}}); got.Error != "invalid_grant" {
		t.Fatalf("a revoked connection's refresh: %+v", got)
	}
	if g, _ := r.s.Grants(ctx, connector.DotsID); len(g) != 0 {
		t.Fatal("revoked connections are not listed")
	}
	// RevokeAll ends a platform's every connection.
	back = r.approve(p, v)
	tok = r.exchange(p, func() url.Values {
		e := codeGrant("https://chatgpt.com/oauth/client.json", back.Get("code"), chatgptRedirect, verifier)
		e.Set("resource", p.Resource(base))
		return e
	}())
	if err := r.s.RevokeAll(ctx, connector.DotsID, ByPerson); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.s.Check(ctx, tok.Access, connector.DotsID); ok {
		t.Fatal("RevokeAll")
	}
	// An expired refresh token.
	back = r.approve(p, v)
	e := codeGrant("https://chatgpt.com/oauth/client.json", back.Get("code"), chatgptRedirect, verifier)
	e.Set("resource", p.Resource(base))
	tok = r.exchange(p, e)
	r.now = r.now.Add(RefreshTTL)
	if got := r.exchange(p, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tok.Refresh}, "client_id": {"https://chatgpt.com/oauth/client.json"}}); got.Error != "invalid_grant" {
		t.Fatalf("an expired refresh token: %+v", got)
	}
}

func TestNothingConnectsUntilThePersonAllowsIt(t *testing.T) {
	r := newRig(t)
	p := connector.Duet
	client := r.register("duet", claudeRedirect)
	v := authParams(p, client, claudeRedirect)

	rid, match, _ := r.open(p, v)
	// The page waits, and going on while it waits shows the page again: no code, no redirect.
	r.now = r.now.Add(RequestTTL - time.Second)
	if st := r.status("duet", rid); st != StateWaiting {
		t.Fatalf("status %s", st)
	}
	res, body := r.goOn("duet", rid)
	if res.StatusCode != http.StatusOK || res.Header.Get("Location") != "" || !strings.Contains(body, match) {
		t.Fatalf("continue while it waits: %d %s", res.StatusCode, body)
	}
	if len(r.approved) != 0 {
		t.Fatal("nothing is approved without a click")
	}
	// The old form that took a typed code is gone.
	v2 := cloneValues(v)
	v2.Set("approval_code", "AAAA-AAAA")
	v2.Set("action", "allow")
	if res, _ := r.post("/oauth/duet/authorize", v2, nil); res.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("a typed code: %d", res.StatusCode)
	}
	// Allowing twice is one Allow; the page goes on once.
	for range 2 {
		if err := r.s.Allow(connector.DuetID, match); err != nil {
			t.Fatal(err)
		}
	}
	if res, _ := r.goOn("duet", rid); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("continue: %d", res.StatusCode)
	}
	if res, body := r.goOn("duet", rid); res.StatusCode != http.StatusGone || res.Header.Get("Location") != "" || !strings.Contains(body, "went on already") {
		t.Fatalf("a second continue: %d %s", res.StatusCode, body)
	}
	if len(r.s.Requests()) != 0 {
		t.Fatal("an allowed request no longer waits")
	}
	// A page id nobody made.
	if res, _ := r.goOn("duet", "smp_req_nope"); res.StatusCode != http.StatusNotFound || res.Header.Get("Location") != "" {
		t.Fatalf("a made-up page id: %d", res.StatusCode)
	}
}

func TestDenyTellsThePage(t *testing.T) {
	r := newRig(t)
	p := connector.Duet
	v := authParams(p, r.register("duet", claudeRedirect), claudeRedirect)
	rid, match, _ := r.open(p, v)
	other, _, _ := r.open(p, v)
	if err := r.s.Deny(connector.DuetID); err != nil {
		t.Fatal(err)
	}
	if st := r.status("duet", other); st != StateDenied {
		t.Fatalf("every page that waits is told: %s", st)
	}
	if st := r.status("duet", rid); st != StateDenied {
		t.Fatalf("status %s", st)
	}
	res, body := r.goOn("duet", rid)
	if res.StatusCode != http.StatusForbidden || res.Header.Get("Location") != "" || !strings.Contains(body, "Semper did not allow this") {
		t.Fatalf("continue after Deny: %d %s", res.StatusCode, body)
	}
	if err := r.s.Allow(connector.DuetID, match); err == nil {
		t.Fatal("a denied request cannot be allowed after")
	}
	if len(r.s.Requests()) != 0 || len(r.approved) != 0 {
		t.Fatal("a denied request is gone and approved nothing")
	}
}

func TestARequestExpiresInTenMinutes(t *testing.T) {
	r := newRig(t)
	p := connector.Duet
	v := authParams(p, r.register("duet", claudeRedirect), claudeRedirect)
	rid, match, _ := r.open(p, v)
	r.now = r.now.Add(RequestTTL)
	if len(r.s.Requests()) != 0 {
		t.Fatal("an expired request is not listed")
	}
	if st := r.status("duet", rid); st != StateExpired {
		t.Fatalf("status %s", st)
	}
	if err := r.s.Allow(connector.DuetID, match); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("Allow after expiry: %v", err)
	}
	res, body := r.goOn("duet", rid)
	if res.StatusCode != http.StatusGone || res.Header.Get("Location") != "" || !strings.Contains(body, "expired") {
		t.Fatalf("continue after expiry: %d %s", res.StatusCode, body)
	}
	// An Allow just before the end still lets the page go on a moment later.
	rid, match, _ = r.open(p, v)
	r.now = r.now.Add(RequestTTL - time.Second)
	if err := r.s.Allow(connector.DuetID, match); err != nil {
		t.Fatal(err)
	}
	r.now = r.now.Add(2 * PollEvery)
	if res, _ := r.goOn("duet", rid); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("continue right after a late Allow: %d", res.StatusCode)
	}
}

// A request that ran out leaves a line that says so (DECISIONS 330), until a
// new page waits, the person dismisses it, the platform goes off, or a day.
func TestARequestThatRanOutIsSaid(t *testing.T) {
	p := connector.Duet
	start := func(t *testing.T) (*rig, func()) {
		r := newRig(t)
		v := authParams(p, r.register("duet", claudeRedirect), claudeRedirect)
		r.open(p, v)
		if got := r.s.Lapsed(); len(got) != 0 {
			t.Fatalf("while it waits: %+v", got)
		}
		end := r.now.Add(RequestTTL)
		r.now = end.Add(3 * time.Minute)
		got := r.s.Lapsed()
		if len(got) != 1 || got[0].Provider != p.ID || !got[0].At.Equal(end) || !strings.HasPrefix(got[0].ID, "creq_") {
			t.Fatalf("after its end: %+v", got)
		}
		return r, func() { r.open(p, v) }
	}
	gone := func(t *testing.T, r *rig) {
		t.Helper()
		if got := r.s.Lapsed(); len(got) != 0 {
			t.Fatalf("still said: %+v", got)
		}
	}
	t.Run("a new page waits", func(t *testing.T) { r, again := start(t); again(); gone(t, r) })
	t.Run("the person dismisses it", func(t *testing.T) {
		r, _ := start(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		ch := r.s.Watch(ctx)
		if err := r.s.Deny(p.ID); err != nil {
			t.Fatal(err)
		}
		gone(t, r)
		select {
		case <-ch:
		default:
			t.Error("the app did not hear that it went")
		}
	})
	t.Run("the platform goes off", func(t *testing.T) { r, _ := start(t); r.s.DropRequests(p.ID); gone(t, r) })
	t.Run("a day passed", func(t *testing.T) { r, _ := start(t); r.now = r.now.Add(lapsedFor); gone(t, r) })
}

// Another page of the platform that still waits says more than one that ran out.
func TestARequestThatRanOutIsNotSaidWhileAnotherWaits(t *testing.T) {
	r := newRig(t)
	p := connector.Duet
	v := authParams(p, r.register("duet", claudeRedirect), claudeRedirect)
	r.open(p, v)
	r.now = r.now.Add(RequestTTL / 2)
	_, word, _ := r.open(p, v)
	r.now = r.now.Add(RequestTTL/2 + time.Second)
	if got := r.s.Lapsed(); len(got) != 0 {
		t.Fatalf("while another waits: %+v", got)
	}
	if err := r.s.Allow(p.ID, word); err != nil {
		t.Fatal(err)
	}
	if got := r.s.Lapsed(); len(got) != 0 {
		t.Fatalf("after the person allowed one: %+v", got)
	}
}

// A stranger who knows the address can open the page too, calling itself
// Claude (DECISIONS 310). It cannot take the person's place, the app never
// says which word is whose, and only the word on the person's own page lets
// that page on.
func TestAStrangersPageCannotPassForThePersons(t *testing.T) {
	r := newRig(t)
	p := connector.Duet
	v := authParams(p, r.register("duet", claudeRedirect), claudeRedirect)
	stranger, strangersWord, _ := r.open(p, v)
	mine, myWord, _ := r.open(p, v)
	stranger2, strangersWord2, _ := r.open(p, v)

	q := r.request(p.ID)
	if len(r.s.Requests()) != 1 || len(q.Words) != 3+decoys || !slices.IsSorted(q.Words) {
		t.Fatalf("one item with every page's word among others, in order: %+v", r.s.Requests())
	}
	for _, w := range []string{strangersWord, myWord, strangersWord2} {
		if !slices.Contains(q.Words, w) {
			t.Fatalf("%q is not offered: %v", w, q.Words)
		}
	}
	if len(slices.Compact(slices.Clone(q.Words))) != len(q.Words) {
		t.Fatalf("a word twice: %v", q.Words)
	}
	if st := r.status("duet", mine); st != StateWaiting {
		t.Fatalf("a newer page took the person's place: %s", st)
	}
	if err := r.s.Allow(p.ID, myWord); err != nil {
		t.Fatal(err)
	}
	for rid, want := range map[string]string{mine: StateAllowed, stranger: StateReplaced, stranger2: StateReplaced} {
		if st := r.status("duet", rid); st != want {
			t.Errorf("status %s, want %s", st, want)
		}
	}
	for _, rid := range []string{stranger, stranger2} {
		if res, body := r.goOn("duet", rid); res.StatusCode != http.StatusGone || res.Header.Get("Location") != "" || !strings.Contains(body, "Another request") {
			t.Errorf("the stranger goes on: %d %s", res.StatusCode, body)
		}
	}
	if len(r.s.Requests()) != 0 {
		t.Error("nothing waits after Allow")
	}
}

// A word no page shows is a guess: it ends every page that waits.
func TestAWordNoPageShowsConnectsNothing(t *testing.T) {
	r := newRig(t)
	p := connector.Duet
	v := authParams(p, r.register("duet", claudeRedirect), claudeRedirect)
	a, wa, _ := r.open(p, v)
	b, wb, _ := r.open(p, v)
	for _, w := range r.request(p.ID).Words {
		if w == wa || w == wb {
			continue
		}
		if err := r.s.Allow(p.ID, w); err == nil || !strings.Contains(err.Error(), "No page shows that word") {
			t.Fatalf("a word no page shows: %v", err)
		}
		break
	}
	if r.status("duet", a) != StateDenied || r.status("duet", b) != StateDenied || len(r.s.Requests()) != 0 || len(r.approved) != 0 {
		t.Fatal("a guess ends every page that waits")
	}
	if err := r.s.Allow(p.ID, wa); err == nil {
		t.Fatal("a second try after a wrong word")
	}
	// The next page starts with new words.
	r.open(p, v)
	if got := r.request(p.ID).Words; len(got) != 1+decoys || slices.Contains(got, wa) || slices.Contains(got, wb) {
		t.Fatalf("words after a new start: %v", got)
	}
}

func TestAFewPagesWaitPerPlatform(t *testing.T) {
	r := newRig(t)
	p := connector.Duet
	v := authParams(p, r.register("duet", claudeRedirect), claudeRedirect)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	changes := r.s.Watch(ctx)

	first, firstWord, _ := r.open(p, v)
	old := r.request(connector.DuetID)
	select {
	case <-changes:
	default:
		t.Fatal("a new request is a change the app hears of")
	}
	var last, lastWord string
	for range maxWaiting {
		last, lastWord, _ = r.open(p, v)
	}
	if got := r.request(p.ID); len(got.Words) != maxWaiting+decoys || got.ID == old.ID || slices.Contains(got.Words, firstWord) {
		t.Fatalf("the newest %d wait: %+v", maxWaiting, got)
	}
	if st := r.status("duet", first); st != StateReplaced {
		t.Fatalf("the oldest says %s", st)
	}
	if err := r.s.Allow(connector.DuetID, firstWord); err == nil || !strings.Contains(err.Error(), "Newer pages") {
		t.Fatalf("Allow on the oldest: %v", err)
	}
	if st := r.status("duet", last); st != StateWaiting {
		t.Fatalf("a word that was a page's a moment ago ends nothing: %s", st)
	}
	// Another platform's request waits beside it, on its own.
	dv := authParams(connector.Dots, "https://chatgpt.com/oauth/client.json", chatgptRedirect)
	dv.Set("resource", connector.Dots.Resource(base))
	dots, _, _ := r.open(connector.Dots, dv)
	if got := r.s.Requests(); len(got) != 2 || got[0].Provider != p.ID {
		t.Fatalf("Duet's and dots' requests: %+v", got)
	}
	if err := r.s.Allow(connector.DuetID, lastWord); err != nil {
		t.Fatal(err)
	}
	// Many requests keep memory bounded, and end neither another platform's
	// page nor one that was allowed and has not gone on.
	for range 3 * maxRequests {
		r.open(p, v)
	}
	if st := r.status("dots", dots); st != StateWaiting {
		t.Fatalf("a flood on Duet ended dots' page: %s", st)
	}
	if res, _ := r.goOn("duet", last); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("the allowed page goes on: %d", res.StatusCode)
	}
	r.s.mu.Lock()
	n := len(r.s.requests)
	r.s.mu.Unlock()
	if n > maxRequests {
		t.Fatalf("%d requests kept", n)
	}
}

func TestARequestGrantsOnlyItsPlatform(t *testing.T) {
	r := newRig(t)
	p := connector.Duet
	client := r.register("duet", claudeRedirect)
	rid, match, _ := r.open(p, authParams(p, client, claudeRedirect))
	if err := r.s.Allow(connector.DotsID, match); err == nil {
		t.Fatal("Duet's request allowed as dots")
	}
	if err := r.s.Allow(connector.DuetID, match); err != nil {
		t.Fatal(err)
	}
	// Its page id on dots' path is no request there, and its state is not told.
	if res, _ := r.goOn("dots", rid); res.StatusCode != http.StatusNotFound || res.Header.Get("Location") != "" {
		t.Fatalf("Duet's request through dots: %d", res.StatusCode)
	}
	if st := r.status("dots", rid); st != StateExpired {
		t.Fatalf("Duet's request's state on dots: %s", st)
	}
	res, _ := r.goOn("duet", rid)
	code, _ := url.Parse(res.Header.Get("Location"))
	tok := r.exchange(p, codeGrant(client, code.Query().Get("code"), claudeRedirect, verifier))
	if _, ok := r.s.Check(context.Background(), tok.Access, connector.DuetID); !ok {
		t.Fatalf("Duet's token %+v", tok)
	}
	if _, ok := r.s.Check(context.Background(), tok.Access, connector.DotsID); ok {
		t.Fatal("Duet's token on dots")
	}
	// A platform turned off lists no request, and its page is not there.
	rid, _, _ = r.open(p, authParams(p, client, claudeRedirect))
	r.on[connector.DuetID] = false
	if len(r.s.Requests()) != 0 {
		t.Fatal("a platform that is off lists no request")
	}
	if res, _ := r.do(http.MethodGet, "/oauth/duet/status?request="+rid, nil, nil); res.StatusCode != http.StatusNotFound {
		t.Fatalf("status on a platform that is off: %d", res.StatusCode)
	}
	r.on[connector.DuetID] = true
	r.s.DropRequests(connector.DuetID)
	if len(r.s.Requests()) != 0 || r.status("duet", rid) != StateExpired {
		t.Fatal("turning a platform off drops its request")
	}
}

func TestTheStatusSaysOnlyTheState(t *testing.T) {
	r := newRig(t)
	p := connector.Duet
	rid, match, _ := r.open(p, authParams(p, r.register("duet", claudeRedirect), claudeRedirect))
	q := r.request(connector.DuetID)
	res, body := r.do(http.MethodGet, "/oauth/duet/status?request="+rid, nil, nil)
	if body != `{"state":"waiting"}` || res.Header.Get("Cache-Control") != "no-store" || res.Header.Get("X-Content-Type-Options") != "nosniff" ||
		res.Header.Get("Cross-Origin-Resource-Policy") != "same-origin" {
		t.Fatalf("status %d %q %v", res.StatusCode, body, res.Header)
	}
	for _, leak := range []string{match, "Claude", "claude.ai", q.ID, "smp_", "expires"} {
		if strings.Contains(body, leak) {
			t.Fatalf("the status says %q", leak)
		}
	}
	// An unknown id reads as an expired one: nothing tells them apart.
	if _, body := r.do(http.MethodGet, "/oauth/duet/status?request=smp_req_nope", nil, nil); body != `{"state":"expired"}` {
		t.Fatalf("an unknown id: %s", body)
	}
	if _, body := r.do(http.MethodGet, "/oauth/duet/status", nil, nil); body != `{"state":"expired"}` {
		t.Fatalf("no id: %s", body)
	}
	if res, _ := r.do(http.MethodGet, "/oauth/duet/status?request="+rid, nil, func(req *http.Request) { req.Header.Set("Origin", "https://evil.example") }); res.StatusCode != http.StatusForbidden {
		t.Fatalf("from another page: %d", res.StatusCode)
	}
	if res, _ := r.post("/oauth/duet/status", url.Values{"request": {rid}}, nil); res.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST: %d", res.StatusCode)
	}
}

func TestThePageRunsOnlyItsOwnScript(t *testing.T) {
	r := newRig(t)
	p := connector.Duet
	res, page := r.do(http.MethodGet, "/oauth/duet/authorize?"+authParams(p, r.register("duet", claudeRedirect), claudeRedirect).Encode(), nil, nil)
	csp := res.Header.Get("Content-Security-Policy")
	sum := sha256.Sum256([]byte(pageScript))
	hash := "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
	if !strings.Contains(csp, "script-src "+hash+";") || !strings.Contains(csp, "connect-src 'self'") || !strings.Contains(csp, "default-src 'none'") ||
		!strings.Contains(page, "<script>"+pageScript+"</script>") {
		t.Fatalf("CSP %q", csp)
	}
	for _, outside := range []string{"http://", "src=", "<link", "<iframe", "<form"} {
		if strings.Contains(page, outside) {
			t.Fatalf("the page carries %q", outside)
		}
	}
	// Without a script, the page looks again by itself.
	if !strings.Contains(page, `<noscript><meta http-equiv="refresh" content="3;url=/oauth/duet/continue?request=smp_req_`) {
		t.Fatalf("no fallback: %s", page)
	}
}

// ngrok's free plan answers a browser's request that carries neither its
// cookie nor this header with its own warning page, so a page that polls
// without cookies never saw the person's Allow (DECISIONS 302). The page's
// poll carries the header; the door answers it as before.
func TestThePageLooksPastATunnelsWarningPage(t *testing.T) {
	poll := pageScript[strings.Index(pageScript, "fetch("):]
	poll = poll[:strings.Index(poll, ".then(")]
	if !strings.Contains(poll, `headers: { "ngrok-skip-browser-warning": "1" }`) || !strings.Contains(poll, `credentials: "omit"`) {
		t.Fatalf("the page's poll: %s", poll)
	}
	r := newRig(t)
	p := connector.Duet
	_, page := r.do(http.MethodGet, "/oauth/duet/authorize?"+authParams(p, r.register("duet", claudeRedirect), claudeRedirect).Encode(), nil, nil)
	i := strings.Index(page, `data-status="`)
	if i < 0 {
		t.Fatalf("no status address: %s", page)
	}
	status := html.UnescapeString(page[i+len(`data-status="`):])
	status = status[:strings.Index(status, `"`)]
	res, body := r.do(http.MethodGet, status, nil, func(q *http.Request) { q.Header.Set("ngrok-skip-browser-warning", "1") })
	if res.StatusCode != http.StatusOK || !strings.Contains(res.Header.Get("Content-Type"), "application/json") || !strings.Contains(body, `"state":"waiting"`) {
		t.Fatalf("status %d %q: %s", res.StatusCode, res.Header.Get("Content-Type"), body)
	}
}

// "Slow down" (429) says nothing about the request, so the page asks again
// later. Its body is JSON since DECISIONS 309: read as an answer, the page
// would say the request expired while it still waits.
func TestThePageAsksAgainWhenToldToSlowDown(t *testing.T) {
	if !strings.Contains(pageScript, `.then(function (r) { if (r.status === 429) { throw new Error("slow down"); } return r.json(); })`) ||
		!strings.Contains(pageScript, `}, function () { setTimeout(look, 5000); });`) {
		t.Fatalf("the page's poll reads a 429 as an answer: %s", pageScript)
	}
}

func TestUnknownClientsAndAddressesAreNeverSentBack(t *testing.T) {
	r := newRig(t)
	p := connector.Duet
	client := r.register("duet", claudeRedirect)
	cases := []struct {
		name string
		v    url.Values
		want string
	}{
		{"an unknown client", authParams(p, "smp_client_nope", claudeRedirect), "does not know this client"},
		{"no client", authParams(p, "", claudeRedirect), "no client_id"},
		{"an address it did not register", authParams(p, client, "https://claude.ai/elsewhere"), "did not register"},
		{"a dots client on Duet", authParams(p, r.register("dots", chatgptRedirect), chatgptRedirect), "does not know this client"},
		{"a metadata document off the platform's hosts", authParams(p, "https://evil.example/client.json", claudeRedirect), "does not know this client"},
	}
	for _, c := range cases {
		res, body := r.do(http.MethodGet, "/oauth/duet/authorize?"+c.v.Encode(), nil, nil)
		if res.StatusCode != http.StatusBadRequest || res.Header.Get("Location") != "" || !strings.Contains(body, c.want) {
			t.Errorf("%s: %d %q %s", c.name, res.StatusCode, res.Header.Get("Location"), body)
		}
	}
	// Problems with a trusted address go back there, with the issuer.
	back := func(v url.Values) url.Values {
		res, _ := r.do(http.MethodGet, "/oauth/duet/authorize?"+v.Encode(), nil, nil)
		u, _ := url.Parse(res.Header.Get("Location"))
		if res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(u.String(), claudeRedirect) || u.Query().Get("iss") != base+"/oauth/duet" {
			t.Fatalf("%d %s", res.StatusCode, u)
		}
		return u.Query()
	}
	v := authParams(p, client, claudeRedirect)
	v.Del("code_challenge")
	if q := back(v); q.Get("error") != "invalid_request" || q.Get("state") != "st-1" {
		t.Errorf("no PKCE: %v", q)
	}
	v = authParams(p, client, claudeRedirect)
	v.Set("code_challenge_method", "plain")
	if q := back(v); q.Get("error") != "invalid_request" {
		t.Errorf("plain PKCE: %v", q)
	}
	v = authParams(p, client, claudeRedirect)
	v.Set("resource", base+"/mcp/dots")
	if q := back(v); q.Get("error") != "invalid_target" {
		t.Errorf("another resource: %v", q)
	}
	v = authParams(p, client, claudeRedirect)
	v.Set("resource", "HTTPS://MAC.TAIL1.TS.NET/mcp/duet")
	res, _ := r.do(http.MethodGet, "/oauth/duet/authorize?"+v.Encode(), nil, nil)
	if res.StatusCode != http.StatusOK {
		t.Errorf("a resource in upper case is the same resource: %d", res.StatusCode)
	}
	// A CIMD client keeps only the addresses the platform trusts.
	v = authParams(connector.Dots, "https://chatgpt.com/oauth/client.json", "https://evil.example/cb")
	if res, body := r.do(http.MethodGet, "/oauth/dots/authorize?"+v.Encode(), nil, nil); res.StatusCode != http.StatusBadRequest || res.Header.Get("Location") != "" {
		t.Errorf("CIMD with an untrusted address: %d %s", res.StatusCode, body)
	}
}

func TestRegistrationIsCheckedAndCapped(t *testing.T) {
	r := newRig(t)
	reg := func(slug string, body map[string]any, mutate func(*http.Request)) (int, string) {
		b, _ := json.Marshal(body)
		res, out := r.do(http.MethodPost, "/oauth/"+slug+"/register", bytes.NewReader(b), mutate)
		return res.StatusCode, out
	}
	cases := []struct {
		name string
		slug string
		body map[string]any
		want string
	}{
		{"a redirect off Claude's hosts", "duet", map[string]any{"redirect_uris": []string{"https://evil.example/cb"}}, "invalid_redirect_uri"},
		{"no redirect", "duet", map[string]any{"redirect_uris": []string{}}, "invalid_redirect_uri"},
		{"client credentials", "dots", map[string]any{"redirect_uris": []string{chatgptRedirect}, "grant_types": []string{"client_credentials"}}, "invalid_client_metadata"},
		{"http to the internet", "other", map[string]any{"redirect_uris": []string{"http://evil.example/cb"}}, "invalid_redirect_uri"},
	}
	for _, c := range cases {
		if code, body := reg(c.slug, c.body, nil); code != http.StatusBadRequest || !strings.Contains(body, c.want) {
			t.Errorf("%s: %d %s", c.name, code, body)
		}
	}
	if code, _ := reg("other", map[string]any{"client_name": "Claude Code", "redirect_uris": []string{"http://127.0.0.1:53111/callback"}}, nil); code != http.StatusCreated {
		t.Errorf("a program on this computer registers for another MCP agent: %d", code)
	}
	if code, _ := reg("duet", map[string]any{"redirect_uris": []string{claudeRedirect}}, func(req *http.Request) { req.Header.Set("Origin", "https://evil.example") }); code != http.StatusForbidden {
		t.Errorf("from a web page: %d", code)
	}
}

// Registering is open to anyone who knows the address, so a stranger who
// registers without end must not keep the person's agent out (DECISIONS 311):
// a new client is always taken, and the oldest that nobody allowed makes room.
func TestStrangersRegistrationsNeverKeepAnAgentOut(t *testing.T) {
	r := newRig(t)
	allowed := r.register("duet", claudeRedirect)
	r.approve(connector.Duet, authParams(connector.Duet, allowed, claudeRedirect))
	dots := r.register("dots", chatgptRedirect)
	first := r.register("duet", claudeRedirect)
	for range MaxClients {
		r.now = r.now.Add(time.Second)
		r.register("duet", claudeRedirect)
	}
	mine := r.register("duet", claudeRedirect)
	ctx := context.Background()
	for id, want := range map[string]bool{allowed: true, dots: true, first: false, mine: true} {
		if _, ok, _ := r.store.Client(ctx, id); ok != want {
			t.Errorf("client kept: %v, want %v (the allowed %s, another platform's %s, the oldest %s, the new %s: %s)", ok, want, allowed, dots, first, mine, id)
		}
	}
	r.approve(connector.Duet, authParams(connector.Duet, mine, claudeRedirect))
	r.now = r.now.Add(clientMaxAge + time.Hour)
	r.register("duet", claudeRedirect)
	if n := len(r.store.clients); n != 3 {
		t.Errorf("%d clients kept a day later, want the two allowed and the new one: the rest are pruned", n)
	}
}

// Holds says which connection or page a call to /oauth belongs to, so the
// door gives it its own allowance (DECISIONS 311). It uses nothing up.
func TestHoldsKnowsTheAgentsOwnCalls(t *testing.T) {
	r := newRig(t)
	p := connector.Duet
	post := func(slug string, v url.Values, mutate func(*http.Request)) (string, bool, *http.Request) {
		req := httptest.NewRequest(http.MethodPost, "/oauth/"+slug+"/token", strings.NewReader(v.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if mutate != nil {
			mutate(req)
		}
		key, ok := r.s.Holds(req)
		return key, ok, req
	}
	page := func(what, rid string) bool {
		_, ok := r.s.Holds(httptest.NewRequest(http.MethodGet, "/oauth/duet/"+what+"?request="+url.QueryEscape(rid), nil))
		return ok
	}
	client := r.register("duet", claudeRedirect)
	rid, match, _ := r.open(p, authParams(p, client, claudeRedirect))
	if !page("status", rid) || !page("continue", rid) || page("status", "smp_req_guess") || page("status", "") || page("authorize", rid) {
		t.Error("only a page Semper knows holds its own allowance")
	}
	if err := r.s.Allow(p.ID, match); err != nil {
		t.Fatal(err)
	}
	res, _ := r.goOn("duet", rid)
	u, _ := url.Parse(res.Header.Get("Location"))
	good := codeGrant(client, u.Query().Get("code"), claudeRedirect, verifier)
	key, ok, req := post("duet", good, nil)
	if !ok || key == "" {
		t.Fatal("a code Semper just made is the connection's own")
	}
	if b, _ := io.ReadAll(req.Body); string(b) != good.Encode() {
		t.Errorf("the token endpoint would read %q after Holds", b)
	}
	guess := cloneValues(good)
	guess.Set("code", "smp_code_guess")
	if _, ok, _ := post("duet", guess, nil); ok {
		t.Error("a guessed code holds nothing")
	}
	if _, ok, _ := post("dots", good, nil); ok {
		t.Error("another platform's code holds nothing")
	}
	if _, ok, _ := post("duet", good, func(q *http.Request) { q.Header.Set("Origin", "https://evil.example") }); ok {
		t.Error("a web page holds nothing")
	}
	big := cloneValues(good)
	big.Set("pad", strings.Repeat("x", maxForm))
	if _, ok, _ := post("duet", big, nil); ok {
		t.Error("a form past the cap holds nothing")
	}
	tk := r.exchange(p, good)
	if tk.Refresh == "" {
		t.Fatalf("the exchange after Holds: %+v", tk)
	}
	if _, ok, _ := post("duet", good, nil); ok {
		t.Error("a used code holds nothing")
	}
	refresh := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tk.Refresh}, "client_id": {client}}
	if again, ok, _ := post("duet", refresh, nil); !ok || again != key {
		t.Errorf("a refresh is the same connection's: %q %v, want %q", again, ok, key)
	}
	if next := r.exchange(p, refresh); next.Refresh == "" {
		t.Fatalf("the refresh after Holds: %+v", next)
	}
	if _, ok, _ := post("duet", refresh, nil); ok {
		t.Error("a used refresh token holds nothing")
	}
}

// Meta Muse signs in with either of its two ways (DECISIONS 303): it registers
// itself with agent.meta.ai's callback, or names muse.ai's client document.
// Both end in a token for /mcp/muse only.
func TestMuseConnectsEitherWay(t *testing.T) {
	r := newRig(t)
	p := connector.Muse
	for name, c := range map[string]struct{ client, redirect string }{
		"registered":          {r.register("muse", museRegistered), museRegistered},
		"by its own document": {museDocument, museRedirect},
	} {
		back := r.approve(p, authParams(p, c.client, c.redirect))
		grant := codeGrant(c.client, back.Get("code"), c.redirect, verifier)
		grant.Set("resource", p.Resource(base))
		tok := r.exchange(p, grant)
		if _, ok := r.s.Check(context.Background(), tok.Access, connector.MuseID); !ok {
			t.Errorf("%s: Muse's token is refused on its own path", name)
		}
		if _, ok := r.s.Check(context.Background(), tok.Access, connector.DuetID); ok {
			t.Errorf("%s: Muse's token works on Duet's path", name)
		}
	}
	for _, redirect := range []string{claudeRedirect, "https://meta.ai.evil.example/cb", "https://www.facebook.com/cb", "http://agent.meta.ai/api/hatch/oauth/callback"} {
		b, _ := json.Marshal(map[string]any{"client_name": "Muse", "redirect_uris": []string{redirect}})
		if res, body := r.do(http.MethodPost, "/oauth/muse/register", bytes.NewReader(b), nil); res.StatusCode != http.StatusBadRequest || !strings.Contains(body, "invalid_redirect_uri") {
			t.Errorf("registered with %s: %d %s", redirect, res.StatusCode, body)
		}
	}
}

// Rakazo signs in from wherever the person runs it (DECISIONS 336): it
// registers itself, as its docs say, with its own web address and one path.
func TestRakazoConnectsFromWhereverItRuns(t *testing.T) {
	r := newRig(t)
	p := connector.Rakazo
	for _, redirect := range []string{rakazoRedirect, "https://app.rakazo.com/mcp/oauth/callback", "https://bots.example.org/mcp/oauth/callback"} {
		client := r.register("rakazo", redirect)
		back := r.approve(p, authParams(p, client, redirect))
		grant := codeGrant(client, back.Get("code"), redirect, verifier)
		grant.Set("resource", p.Resource(base))
		tok := r.exchange(p, grant)
		if _, ok := r.s.Check(context.Background(), tok.Access, connector.RakazoID); !ok {
			t.Errorf("%s: Rakazo's token is refused on its own path", redirect)
		}
		if _, ok := r.s.Check(context.Background(), tok.Access, connector.OtherID); ok {
			t.Errorf("%s: Rakazo's token works on another agent's path", redirect)
		}
	}
	// Another platform given Rakazo's address by mistake is told no, and so
	// is a Rakazo on plain http anywhere but this computer.
	for _, redirect := range []string{claudeRedirect, "https://bots.example.org/cb", "http://192.168.1.20:5173/mcp/oauth/callback"} {
		b, _ := json.Marshal(map[string]any{"client_name": "Rakazo", "redirect_uris": []string{redirect}})
		if res, body := r.do(http.MethodPost, "/oauth/rakazo/register", bytes.NewReader(b), nil); res.StatusCode != http.StatusBadRequest || !strings.Contains(body, "invalid_redirect_uri") {
			t.Errorf("registered with %s: %d %s", redirect, res.StatusCode, body)
		}
	}
}

// One Rakazo that connects again registers anew, as after Semper's address
// changed, and its bots go on under their names. Another Rakazo's do not
// take them (DECISIONS 313, 336).
func TestARakazoKeepsItsBotsNamesWhenItConnectsAgain(t *testing.T) {
	r := newRig(t)
	ctx, p := context.Background(), connector.RakazoID
	for id, host := range map[string]string{"old": "127.0.0.1:5173", "new": "127.0.0.1:5173", "work": "bots.example.org", "blank": "", "blank2": ""} {
		r.store.AddClient(ctx, Client{ID: "client-" + id, Provider: p, Kind: KindDCR, Name: "Rakazo", CreatedAt: r.now})
		r.store.AddGrant(ctx, Grant{ID: id, Provider: p, ClientID: "client-" + id, RedirectHost: host, CreatedAt: r.now})
	}
	for _, c := range []struct {
		grant, name string
		ok          bool
	}{{"old", "mailroom", true}, {"work", "mailroom", false}, {"new", "mailroom", true}, {"old", "mailroom", true}, {"blank", "desk", true}, {"blank2", "desk", false}} {
		if ok, err := r.s.TakeName(ctx, p, c.grant, c.name); ok != c.ok || err != nil {
			t.Errorf("%s takes %s: %v %v, want %v", c.grant, c.name, ok, err, c.ok)
		}
	}
	// On another MCP agent's path an address in common proves nothing.
	for _, id := range []string{"a", "b"} {
		r.store.AddGrant(ctx, Grant{ID: id, Provider: connector.OtherID, ClientID: "client-" + id, RedirectHost: "127.0.0.1:5173", CreatedAt: r.now})
	}
	if ok, _ := r.s.TakeName(ctx, connector.OtherID, "a", "scout"); !ok {
		t.Fatal("a takes scout")
	}
	if ok, _ := r.s.TakeName(ctx, connector.OtherID, "b", "scout"); ok {
		t.Error("another program on the same address took a's name")
	}
}

func TestMetadataDocuments(t *testing.T) {
	const u = "https://chatgpt.com/oauth/client.json"
	cases := []struct {
		doc  string
		want string
	}{
		{`{"client_id":"` + u + `","client_name":"ChatGPT","redirect_uris":["` + chatgptRedirect + `"]}`, ""},
		{`{"client_id":"https://chatgpt.com/other.json","redirect_uris":["x"]}`, "another client"},
		{`{"client_id":"` + u + `","redirect_uris":[]}`, "no return address"},
		{`not json`, "not JSON"},
	}
	for _, c := range cases {
		got, err := ParseDocument(u, []byte(c.doc))
		if c.want == "" && (err != nil || got.Name != "ChatGPT") {
			t.Errorf("%s: %v %+v", c.doc, err, got)
		}
		if c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v", c.doc, err)
		}
	}
	for addr, want := range map[string]bool{"104.18.32.47": true, "127.0.0.1": false, "10.0.0.2": false, "192.168.1.9": false,
		"100.101.102.103": false, "169.254.169.254": false, "::1": false, "fd7a:115c:a1e0::1": false, "2606:4700::6810:1": true} {
		if got := Public(netip.MustParseAddr(addr)); got != want {
			t.Errorf("Public(%s) = %v", addr, got)
		}
	}
}

// A connection's use, noted at most once a minute, and a revoke are changes
// the app hears of: a card that says a platform's address changed goes once
// the platform uses a connection again (DECISIONS 287).
func TestAUseAndARevokeAreChangesTheAppHears(t *testing.T) {
	r := newRig(t)
	p := connector.Duet
	client := r.register("duet", claudeRedirect)
	back := r.approve(p, authParams(p, client, claudeRedirect))
	tok := r.exchange(p, codeGrant(client, back.Get("code"), claudeRedirect, verifier))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	changes := r.s.Watch(ctx)
	heard := func() bool {
		select {
		case <-changes:
			return true
		default:
			return false
		}
	}
	heard() // the approval's own signal

	if _, ok := r.s.Check(ctx, tok.Access, connector.DuetID); !ok || !heard() {
		t.Fatal("the first use is a change the app hears of")
	}
	grants, _ := r.s.Grants(ctx, connector.DuetID)
	if len(grants) != 1 || !grants[0].LastUsedAt.Equal(r.now) {
		t.Fatalf("the use is noted: %+v", grants)
	}
	r.now = r.now.Add(30 * time.Second)
	if _, ok := r.s.Check(ctx, tok.Access, connector.DuetID); !ok || heard() {
		t.Fatal("a use within the minute is not noted, and not heard")
	}
	r.now = r.now.Add(time.Minute)
	if _, ok := r.s.Check(ctx, tok.Access, connector.DuetID); !ok || !heard() {
		t.Fatal("a use a minute later is noted and heard")
	}
	if err := r.s.Revoke(ctx, grants[0].ID); err != nil || !heard() {
		t.Fatalf("a revoke is a change the app hears of: %v", err)
	}
}

// connLines are the platform's connection log, oldest first, as kind,
// outcome and words.
func (r *rig) connLines(p provider.ID) []string {
	r.t.Helper()
	es, err := r.connLog.List(context.Background(), p, 100)
	if err != nil {
		r.t.Fatal(err)
	}
	var out []string
	for i := len(es) - 1; i >= 0; i-- {
		out = append(out, es[i].Kind+" "+es[i].Outcome+": "+es[i].Words)
	}
	return out
}

// TestTheConnectionLogHasEveryRequestAndHowItEnded (DECISIONS 299): each
// request to connect is written with the client's name and where it sends
// the person back, then how it ended: allowed, denied, expired, replaced or
// ended by Turn off. Connections made and revoked are written too, with who
// revoked them. Nothing in the log is a page id, a match word, a code or a
// token.
func TestTheConnectionLogHasEveryRequestAndHowItEnded(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	p := connector.Duet
	client := r.register("duet", claudeRedirect)
	v := authParams(p, client, claudeRedirect)
	var secrets []string

	// Allowed, then connected, then a token: the whole flow.
	q := r.approve(p, v)
	secrets = append(secrets, q.Get("code"))
	tk := r.exchange(p, codeGrant(client, q.Get("code"), claudeRedirect, verifier))
	secrets = append(secrets, tk.Access, tk.Refresh)

	// Denied.
	rid, match, _ := r.open(p, v)
	secrets = append(secrets, rid, match)
	if err := r.s.Deny(p.ID); err != nil {
		t.Fatal(err)
	}
	// Replaced when too many wait; the others then expire.
	for range maxWaiting + 1 {
		rid, match, _ = r.open(p, v)
		secrets = append(secrets, rid, match)
	}
	r.now = r.now.Add(RequestTTL + time.Second)
	if len(r.s.Requests()) != 0 {
		t.Fatal("an expired request no longer waits")
	}
	// Ended when the platform is turned off.
	rid, match, _ = r.open(p, v)
	secrets = append(secrets, rid, match)
	r.s.DropRequests(p.ID)
	// Revoked by the person, then a new connection revoked by Turn off.
	g := r.approved[0]
	if err := r.s.Revoke(ctx, g.ID); err != nil {
		t.Fatal(err)
	}
	if err := r.s.Revoke(ctx, g.ID); err != nil { // a second revoke writes nothing more
		t.Fatal(err)
	}
	q = r.approve(p, v)
	secrets = append(secrets, q.Get("code"))
	if err := r.s.RevokeAll(ctx, p.ID, ByTurnOff); err != nil {
		t.Fatal(err)
	}
	// A code used twice: Semper revokes the connection itself.
	q = r.approve(p, v)
	code := q.Get("code")
	secrets = append(secrets, code)
	r.exchange(p, codeGrant(client, code, claudeRedirect, verifier))
	r.exchange(p, codeGrant(client, code, claudeRedirect, verifier))

	got := r.connLines(p.ID)
	asked := "Claude asked to connect, back to claude.ai."
	want := []string{
		"request allowed: " + asked + " You allowed it.",
		"connected : Claude connected, back to claude.ai.",
		"request denied: " + asked + " You denied it.",
		"request replaced: " + asked + " Another request took its place.",
		"request expired: " + asked + " Nobody allowed it within 10 minutes, so it expired.",
		"request expired: " + asked + " Nobody allowed it within 10 minutes, so it expired.",
		"request expired: " + asked + " Nobody allowed it within 10 minutes, so it expired.",
		"request expired: " + asked + " Nobody allowed it within 10 minutes, so it expired.",
		"request ended: " + asked + " It ended when Claude Duet was turned off.",
		"revoked : You revoked Claude's connection (back to claude.ai).",
		"request allowed: " + asked + " You allowed it.",
		"connected : Claude connected, back to claude.ai.",
		"revoked : Claude's connection (back to claude.ai) was revoked when Claude Duet was turned off.",
		"request allowed: " + asked + " You allowed it.",
		"connected : Claude connected, back to claude.ai.",
		"revoked : Semper revoked Claude's connection (back to claude.ai): its code was used twice, so someone else may have it. Connect again.",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("the log:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	es, _ := r.connLog.List(ctx, p.ID, 100)
	all := fmt.Sprintf("%+v", es)
	for _, sec := range secrets {
		if sec == "" {
			t.Fatal("a secret the test meant to check is empty")
		}
		// A match word is a plain noun; it may only show as part of a longer word.
		if regexp.MustCompile(`\b` + regexp.QuoteMeta(sec) + `\b`).MatchString(all) {
			t.Fatalf("the connection log keeps %q", sec)
		}
	}
	if other := r.connLines(connector.DotsID); len(other) != 0 {
		t.Fatalf("another platform's log: %v", other)
	}
}

// TestAReconnectAlwaysWaitsForAllow pins DECISIONS 008 and 283 for the
// case seen live on 2026-12-15: Claude, already connected, connects again
// after the address changed, from the same client and with the same name.
// Nothing is allowed for it: the page waits, going on shows the page again,
// and no connection is made until the person clicks Allow in Semper. The
// old connection stays until the person revokes it.
func TestAReconnectAlwaysWaitsForAllow(t *testing.T) {
	r := newRig(t)
	p := connector.Duet
	client := r.register("duet", claudeRedirect)
	v := authParams(p, client, claudeRedirect)
	q := r.approve(p, v)
	r.exchange(p, codeGrant(client, q.Get("code"), claudeRedirect, verifier))
	if len(r.approved) != 1 {
		t.Fatal("the first connection")
	}

	// The address changes; Claude connects again through the new one, the same client.
	r.public = "https://new-name.trycloudflare.com"
	v2 := cloneValues(v)
	v2.Set("resource", p.Resource(r.public))
	rid, match, _ := r.open(p, v2)
	for range 3 {
		r.now = r.now.Add(time.Minute)
		if st := r.status(p.Slug, rid); st != StateWaiting {
			t.Fatalf("a reconnect from the same client is %s before any click", st)
		}
		res, body := r.goOn(p.Slug, rid)
		if res.StatusCode != http.StatusOK || res.Header.Get("Location") != "" || !strings.Contains(body, match) {
			t.Fatalf("going on before Allow: %d %s", res.StatusCode, body)
		}
	}
	if len(r.approved) != 1 {
		t.Fatal("a reconnect made a connection without the person's Allow")
	}
	gs, _ := r.s.Grants(context.Background(), p.ID)
	if len(gs) != 1 {
		t.Fatalf("connections before Allow: %+v", gs)
	}
	// Left alone, it expires: still nothing.
	r.now = r.now.Add(RequestTTL)
	if st := r.status(p.Slug, rid); st != StateExpired {
		t.Fatalf("left alone: %s", st)
	}
	if res, _ := r.goOn(p.Slug, rid); res.StatusCode != http.StatusGone || len(r.approved) != 1 {
		t.Fatalf("an expired reconnect went on: %d", res.StatusCode)
	}
	// With the person's Allow, a second connection; the first stays until they revoke it.
	q = r.approve(p, v2)
	if q.Get("code") == "" || len(r.approved) != 2 {
		t.Fatalf("Allow connects: %v", q)
	}
	gs, _ = r.s.Grants(context.Background(), p.ID)
	if len(gs) != 2 || gs[0].ID == gs[1].ID {
		t.Fatalf("both connections stay: %+v", gs)
	}
}

// TestWhySaysWhyATokenWasRefused: the connection log's reason for a 401,
// read from hashes only (DECISIONS 298).
func TestWhySaysWhyATokenWasRefused(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	client := r.register("duet", claudeRedirect)
	q := r.approve(connector.Duet, authParams(connector.Duet, client, claudeRedirect))
	tk := r.exchange(connector.Duet, codeGrant(client, q.Get("code"), claudeRedirect, verifier))
	if why, _ := r.s.Why(ctx, tk.Access, connector.DuetID); why != "" {
		t.Fatalf("a live token: %q", why)
	}
	if why, other := r.s.Why(ctx, tk.Access, connector.DotsID); why != connlog.WhyOtherPlatform || other != connector.DuetID {
		t.Fatalf("on dots' path: %q %q", why, other)
	}
	for _, c := range []struct{ token, want string }{{"", connlog.WhyNoToken}, {"smp_at_nope", connlog.WhyUnknownToken}, {tk.Refresh, connlog.WhyUnknownToken}} {
		if why, _ := r.s.Why(ctx, c.token, connector.DuetID); why != c.want {
			t.Errorf("%q: %q, want %q", c.token, why, c.want)
		}
	}
	r.now = r.now.Add(AccessTTL)
	if why, _ := r.s.Why(ctx, tk.Access, connector.DuetID); why != connlog.WhyExpiredToken {
		t.Fatalf("an hour on: %q", why)
	}
	if err := r.s.Revoke(ctx, r.approved[0].ID); err != nil {
		t.Fatal(err)
	}
	if why, _ := r.s.Why(ctx, tk.Access, connector.DuetID); why != connlog.WhyUnknownToken {
		t.Fatalf("revoked, its tokens dropped: %q", why)
	}
}

// TestTheFirstCallAfterAnAddressChangeIsNotedAtOnce: uses are noted at most
// once a minute, but after the address changed the next call is noted at
// once (DECISIONS 301): it is what says the platform has the new address.
func TestTheFirstCallAfterAnAddressChangeIsNotedAtOnce(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	client := r.register("duet", claudeRedirect)
	q := r.approve(connector.Duet, authParams(connector.Duet, client, claudeRedirect))
	tk := r.exchange(connector.Duet, codeGrant(client, q.Get("code"), claudeRedirect, verifier))
	used := func() time.Time {
		t.Helper()
		at, err := r.s.LastUsed(ctx, connector.DuetID)
		if err != nil {
			t.Fatal(err)
		}
		return at
	}
	first := r.now
	if _, ok := r.s.Check(ctx, tk.Access, connector.DuetID); !ok || !used().Equal(first) {
		t.Fatalf("first use: %v", used())
	}
	r.now = r.now.Add(20 * time.Second)
	if _, ok := r.s.Check(ctx, tk.Access, connector.DuetID); !ok || !used().Equal(first) {
		t.Fatalf("within the minute, noted again: %v", used())
	}
	r.s.NoteNextUse() // the address changed
	r.now = r.now.Add(10 * time.Second)
	if _, ok := r.s.Check(ctx, tk.Access, connector.DuetID); !ok || !used().Equal(r.now) {
		t.Fatalf("after the change: %v, want %v", used(), r.now)
	}
}

// A connection nobody can use any more does not keep its names: unused for
// longer than a refresh token lives, it can only connect again.
func TestALongDeadConnectionFreesItsNames(t *testing.T) {
	r := newRig(t)
	ctx, p := context.Background(), connector.OtherID
	for _, g := range []string{"old", "new"} {
		r.store.AddGrant(ctx, Grant{ID: g, Provider: p, ClientID: "client-" + g, CreatedAt: r.now})
	}
	if ok, err := r.s.TakeName(ctx, p, "old", "scout"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	r.store.TouchGrant(ctx, "old", r.now.Add(24*time.Hour))
	r.now = r.now.Add(RefreshTTL)
	if ok, _ := r.s.TakeName(ctx, p, "new", "scout"); ok {
		t.Error("a connection used within the month keeps its name")
	}
	r.now = r.now.Add(48 * time.Hour)
	if taken, _ := r.s.NameTaken(ctx, p, "new", "scout"); taken {
		t.Error("a dead connection keeps its name")
	}
}

// An old access token is still known as its connection's when a daily run
// comes back with it, whatever other agents renewed since.
func TestAnOldTokenIsRememberedUntilItsConnectionCouldNotRenew(t *testing.T) {
	r := newRig(t)
	p := connector.Duet
	client := r.register("duet", claudeRedirect)
	code := r.approve(p, authParams(p, client, claudeRedirect)).Get("code")
	tk := r.exchange(p, codeGrant(client, code, claudeRedirect, verifier))
	ctx := context.Background()
	if _, ok := r.s.RanOut(ctx, tk.Access, p.ID); ok {
		t.Error("a live token did not run out")
	}
	r.now = r.now.Add(23 * time.Hour)
	next := r.exchange(p, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tk.Refresh}, "client_id": {client}}) // prunes
	if next.Access == "" {
		t.Fatalf("renew: %+v", next)
	}
	if g, ok := r.s.RanOut(ctx, tk.Access, p.ID); !ok || g == "" {
		t.Error("yesterday's token is forgotten")
	}
	for token, why := range map[string]string{next.Access: "live", next.Refresh: "a refresh token", "guess": "a guess", "": "nothing"} {
		if _, ok := r.s.RanOut(ctx, token, p.ID); ok {
			t.Errorf("%s counts as run out", why)
		}
	}
	if _, ok := r.s.RanOut(ctx, tk.Access, connector.DotsID); ok {
		t.Error("another platform's")
	}
}
