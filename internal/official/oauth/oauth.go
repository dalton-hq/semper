// Package oauth is the Semper connector's OAuth 2.1 (DECISIONS 200): the
// authorization server and the protected resource's metadata for the
// platforms that sign in with OAuth (Claude Duet, OpenAI dots, Meta Muse, Rakazo,
// another MCP agent), as the MCP authorization spec of 2026-07-28 asks.
//
// Each platform has its own issuer (https://<host>/oauth/<slug>), so a token
// is bound to one platform. Clients register (RFC 7591) or are known by a
// metadata document on the platform's own hosts (CIMD). The authorization
// code flow needs PKCE with S256. Access tokens live an hour; refresh tokens
// rotate on every use, and a second use of one revokes its connection.
// Tokens are kept as their SHA-256 only.
//
// The authorize page sits on the public door, so a stranger must not be
// able to connect: the page waits while the person allows the request in
// Semper's app, on their own computer, with a match word on both screens
// (request.go, DECISIONS 283). Each Allow approves one connection.
package oauth

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/official/connlog"
	"github.com/dalton-hq/semper/internal/official/quietlog"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/connector"
)

// Lifetimes and caps.
const (
	AccessTTL    = time.Hour
	RefreshTTL   = 30 * 24 * time.Hour
	CodeTTL      = 5 * time.Minute // an authorization code
	MaxClients   = 200             // registered clients nobody allowed yet, kept per platform
	clientMaxAge = 24 * time.Hour  // a registered client no one approved is pruned after this
	maxForm      = 16 << 10
	maxID        = 512  // bytes of a client_id: a document's address is the longest
	maxRedirect  = 2048 // bytes of a return address
)

// Scope is the one scope Semper grants: the connector's tools, and MCP Events for
// a platform that has them. offline_access is offered so clients ask for
// refresh tokens; Semper issues one either way.
const Scope = "semper"

// Options configures a Server.
type Options struct {
	Store Store
	// Public is the door's public origin, https://<host>; "" while unknown.
	Public func() string
	// On reports whether a platform is turned on in Semper.
	On func(p provider.ID) bool
	// Fetch reads a client's metadata document (CIMD); nil uses HTTPFetcher.
	Fetch Fetcher
	// OnApproved hears of a connection the person just approved, once its
	// page went on with a code.
	OnApproved func(Grant)
	// Log is the connection log (DECISIONS 299): requests and how they
	// ended, connections made and revoked. nil writes nothing.
	Log    *connlog.Log
	Now    func() time.Time
	Logger *slog.Logger
}

// Server is the authorization server. It is an http.Handler for the door's
// /.well-known and /oauth paths, and checks access tokens for the MCP paths.
type Server struct {
	opt   Options
	names sync.Mutex // one name is given at a time

	mu       sync.Mutex
	codes    map[string]*authCode     // by the code's hash
	requests map[string]*connRequest  // by the page id's hash
	seq      int                      // requests so far
	decoys   map[provider.ID][]string // words offered beside the real ones, that no page shows
	lapsed   map[provider.ID]Lapse    // each platform's last request that ran out (DECISIONS 330)
	watchers map[chan struct{}]bool
	touched  map[string]time.Time // grants, when last noted as used
}

type authCode struct {
	p           provider.ID
	clientID    string
	redirectURI string
	challenge   string
	grantID     string
	expires     time.Time
	used        bool
}

// New returns a server.
func New(o Options) *Server {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	o.Logger = quietlog.New(o.Logger, o.Now)
	if o.Public == nil {
		o.Public = func() string { return "" }
	}
	if o.On == nil {
		o.On = func(provider.ID) bool { return true }
	}
	if o.Fetch == nil {
		o.Fetch = NewHTTPFetcher("")
	}
	if o.OnApproved == nil {
		o.OnApproved = func(Grant) {}
	}
	return &Server{opt: o, codes: map[string]*authCode{}, requests: map[string]*connRequest{}, decoys: map[provider.ID][]string{}, lapsed: map[provider.ID]Lapse{},
		watchers: map[chan struct{}]bool{}, touched: map[string]time.Time{}}
}

// ---------- what the app asks ----------

// Grants are a platform's live connections.
func (s *Server) Grants(ctx context.Context, p provider.ID) ([]Grant, error) {
	return s.opt.Store.Grants(ctx, p)
}

// Revoke is the person's Revoke: one connection ends, and its tokens stop
// working at once.
func (s *Server) Revoke(ctx context.Context, id string) error { return s.RevokeBy(ctx, id, ByPerson) }

// RevokeBy ends one connection; by says who did, for the connection log:
// ByPerson, ByTurnOff, ByCodeReuse or ByRefreshReuse.
func (s *Server) RevokeBy(ctx context.Context, id, by string) error {
	g, known, err := s.opt.Store.Grant(ctx, id)
	if err != nil {
		return err
	}
	if err := s.opt.Store.RevokeGrant(ctx, id, s.opt.Now()); err != nil {
		return err
	}
	if known && g.Live() {
		s.opt.Log.Note(connlog.Entry{Provider: g.Provider, Kind: connlog.KindRevoked, Ref: g.ID, Client: g.ClientName, Host: g.RedirectHost,
			Words: revokedWords(g, by), At: s.opt.Now()})
	}
	s.changed()
	return nil
}

// RevokeAll ends every connection of a platform; by says who did.
func (s *Server) RevokeAll(ctx context.Context, p provider.ID, by string) error {
	gs, err := s.opt.Store.Grants(ctx, p)
	if err != nil {
		return err
	}
	for _, g := range gs {
		if err := s.RevokeBy(ctx, g.ID, by); err != nil {
			return err
		}
	}
	return nil
}

// Live reports whether a grant is a live connection of platform p.
func (s *Server) Live(ctx context.Context, grant string, p provider.ID) bool {
	g, ok, err := s.opt.Store.Grant(ctx, grant)
	return err == nil && ok && g.Live() && g.Provider == p
}

// Check returns the grant of a live access token issued for platform p.
func (s *Server) Check(ctx context.Context, token string, p provider.ID) (string, bool) {
	t, ok, err := s.opt.Store.Token(ctx, Hash(token))
	now := s.opt.Now()
	if err != nil || !ok || t.Kind != KindAccess || !now.Before(t.ExpiresAt) {
		return "", false
	}
	g, ok, err := s.opt.Store.Grant(ctx, t.GrantID)
	if err != nil || !ok || !g.Live() || g.Provider != p {
		return "", false
	}
	s.mu.Lock()
	last := s.touched[g.ID]
	note := now.Sub(last) >= time.Minute
	if note {
		s.touched[g.ID] = now
	}
	s.mu.Unlock()
	if note {
		if err := s.opt.Store.TouchGrant(ctx, g.ID, now); err != nil {
			s.opt.Logger.Warn("could not note a connection's use", "grant", g.ID, "err", err)
		}
		// A use is a change the app hears of: a platform that uses a
		// connection after its address changed has the new one (DECISIONS 287).
		s.changed()
	}
	return g.ID, true
}

// RanOut returns the live connection an access token for platform p was
// issued to, when the token is past its hour: its agent is about to renew it.
func (s *Server) RanOut(ctx context.Context, token string, p provider.ID) (string, bool) {
	t, ok, err := s.opt.Store.Token(ctx, Hash(token))
	if err != nil || !ok || t.Kind != KindAccess || s.opt.Now().Before(t.ExpiresAt) || !s.Live(ctx, t.GrantID, p) {
		return "", false
	}
	return t.GrantID, true
}

// Hash is how a token is kept: its SHA-256, in hex.
func Hash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func random(prefix string, n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return prefix + base64.RawURLEncoding.EncodeToString(b), nil
}

// ---------- the door ----------

var slugRe = regexp.MustCompile(`^[a-z]{1,16}$`)

// ServeHTTP answers the door's OAuth paths.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	path := r.URL.Path
	var slug, rest string
	switch {
	case strings.HasPrefix(path, "/.well-known/oauth-protected-resource/mcp/"):
		slug, rest = strings.TrimPrefix(path, "/.well-known/oauth-protected-resource/mcp/"), "prm"
	case strings.HasPrefix(path, "/.well-known/oauth-authorization-server/oauth/"):
		slug, rest = strings.TrimPrefix(path, "/.well-known/oauth-authorization-server/oauth/"), "as"
	case strings.HasPrefix(path, "/oauth/"):
		slug, rest, _ = strings.Cut(strings.TrimPrefix(path, "/oauth/"), "/")
	}
	p, ok := connector.BySlug(slug)
	if !slugRe.MatchString(slug) || !ok || !s.opt.On(p.ID) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	base := s.opt.Public()
	if base == "" {
		writeJSON(w, http.StatusServiceUnavailable, oauthError{"temporarily_unavailable",
			"Semper does not know its public address yet. Open Semper, Settings, Connections, and check the door."})
		return
	}
	switch rest {
	case "prm":
		s.get(w, r, func() { writeJSON(w, http.StatusOK, s.resourceMetadata(p, base)) })
	case "as":
		s.get(w, r, func() { writeJSON(w, http.StatusOK, s.serverMetadata(p, base)) })
	case "authorize":
		s.authorize(w, r, p, base)
	case "status":
		s.status(w, r, p, base)
	case "continue":
		s.goOn(w, r, p, base)
	case "token":
		s.token(w, r, p, base)
	case "register":
		s.register(w, r, p)
	default:
		http.Error(w, "not found", http.StatusNotFound)
	}
}

// oauthPath is a path's platform and endpoint, when the platform is on.
func (s *Server) oauthPath(path string) (connector.Platform, string, bool) {
	slug, rest, _ := strings.Cut(strings.TrimPrefix(path, "/oauth/"), "/")
	p, ok := connector.BySlug(slug)
	return p, rest, ok && slugRe.MatchString(slug) && s.opt.On(p.ID)
}

// Holds says whose call this is, when it carries something only Semper gives
// out: a code or a refresh token that is good now, or the id of a page Semper
// knows. The door then counts it apart from strangers' calls (DECISIONS 311).
// It uses nothing up, and leaves the body for the token endpoint to read.
func (s *Server) Holds(r *http.Request) (string, bool) {
	if !strings.HasPrefix(r.URL.Path, "/oauth/") {
		return "", false
	}
	p, rest, ok := s.oauthPath(r.URL.Path)
	if !ok {
		return "", false
	}
	switch rest {
	case "status", "continue":
		h := Hash(r.URL.Query().Get("request"))
		s.mu.Lock()
		c := s.requests[h]
		s.mu.Unlock()
		if c == nil || c.auth.p.ID != p.ID {
			return "", false
		}
		return "page/" + c.id, true
	case "token":
		if r.Method != http.MethodPost || fromBrowser(r) || r.Body == nil {
			return "", false
		}
		head, err := io.ReadAll(io.LimitReader(r.Body, maxForm+1))
		r.Body = struct {
			io.Reader
			io.Closer
		}{io.MultiReader(bytes.NewReader(head), r.Body), r.Body}
		if err != nil || len(head) > maxForm {
			return "", false
		}
		v, err := url.ParseQuery(string(head))
		if err != nil {
			return "", false
		}
		if grant := s.grantOf(r.Context(), p, v); grant != "" {
			return string(p.ID) + "/" + grant, true
		}
	}
	return "", false
}

// grantOf is the live connection a token request's code or refresh token
// belongs to, or "": one Semper does not know, one used, or one expired.
func (s *Server) grantOf(ctx context.Context, p connector.Platform, v url.Values) string {
	now := s.opt.Now()
	grant := ""
	switch v.Get("grant_type") {
	case "authorization_code":
		s.mu.Lock()
		if c := s.codes[Hash(v.Get("code"))]; c != nil && !c.used && c.clientID == v.Get("client_id") && now.Before(c.expires) {
			grant = c.grantID
		}
		s.mu.Unlock()
	case "refresh_token":
		t, ok, err := s.opt.Store.Token(ctx, Hash(v.Get("refresh_token")))
		if err == nil && ok && t.Kind == KindRefresh && t.UsedAt.IsZero() && now.Before(t.ExpiresAt) {
			grant = t.GrantID
		}
	}
	if grant == "" || !s.Live(ctx, grant, p.ID) {
		return ""
	}
	return grant
}

func (s *Server) get(w http.ResponseWriter, r *http.Request, f func()) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET")
		http.Error(w, "GET only.", http.StatusMethodNotAllowed)
		return
	}
	f()
}

// resourceMetadata is RFC 9728's document for a platform's MCP path.
func (s *Server) resourceMetadata(p connector.Platform, base string) map[string]any {
	return map[string]any{
		"resource":                 p.Resource(base),
		"authorization_servers":    []string{p.Issuer(base)},
		"scopes_supported":         []string{Scope},
		"bearer_methods_supported": []string{"header"},
		"resource_name":            "Semper, for " + p.Name,
	}
}

// serverMetadata is RFC 8414's document for a platform's issuer.
func (s *Server) serverMetadata(p connector.Platform, base string) map[string]any {
	iss := p.Issuer(base)
	return map[string]any{
		"issuer":                                iss,
		"authorization_endpoint":                iss + "/authorize",
		"token_endpoint":                        iss + "/token",
		"registration_endpoint":                 iss + "/register",
		"response_types_supported":              []string{"code"},
		"response_modes_supported":              []string{"query"},
		"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":      []string{"S256"},
		"token_endpoint_auth_methods_supported": []string{"none"},
		"scopes_supported":                      []string{Scope, "offline_access"},
		// Client ID Metadata Documents, when the platform's client lives
		// on its own hosts (CIMD); every platform can also register.
		"client_id_metadata_document_supported":          len(p.MetadataHosts) > 0,
		"authorization_response_iss_parameter_supported": true,
	}
}

// ---------- errors ----------

type oauthError struct {
	Code        string `json:"error"`
	Description string `json:"error_description,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		http.Error(w, "Semper could not write its answer.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Pragma", "no-cache")
	w.WriteHeader(status)
	_, _ = w.Write(b)
}

// fromBrowserElsewhere: the token and register endpoints are called by the
// platform's servers, never by a web page.
func fromBrowser(r *http.Request) bool { return r.Header.Get("Origin") != "" }

// ---------- the authorization request ----------

// authRequest is an authorization request, checked.
type authRequest struct {
	p           connector.Platform
	client      Client
	redirectURI string
	state       string
	challenge   string
}

// pageErr is a problem with the client or its address: shown on the page,
// never sent back to an address Semper cannot trust.
type pageErr string

// backErr is a problem Semper sends back to the client's own address.
type backErr oauthError

var challengeRe = regexp.MustCompile(`^[A-Za-z0-9\-._~]{43,128}$`)

// check reads an authorization request from a GET's query or the page's form.
func (s *Server) check(ctx context.Context, p connector.Platform, base string, v url.Values) (authRequest, pageErr, *backErr) {
	req := authRequest{p: p, state: v.Get("state")}
	clientID := v.Get("client_id")
	if clientID == "" {
		return req, "This link has no client_id. Start again from the app you are connecting.", nil
	}
	if len(clientID) > maxID {
		return req, "This link's client_id is too long. Start again from the app you are connecting.", nil
	}
	c, perr := s.client(ctx, p, clientID)
	if perr != "" {
		return req, perr, nil
	}
	req.client = c
	redirect := v.Get("redirect_uri")
	if redirect == "" && len(c.RedirectURIs) == 1 {
		redirect = c.RedirectURIs[0]
	}
	if !slices.Contains(c.RedirectURIs, redirect) || !p.AllowsRedirect(redirect) {
		return req, pageErr(fmt.Sprintf("%s did not register this return address. Semper sends nobody there.", c.Name)), nil
	}
	req.redirectURI = redirect
	switch {
	case v.Get("response_type") != "code":
		return req, "", &backErr{"unsupported_response_type", "Semper supports the authorization code flow only."}
	case v.Get("code_challenge") == "":
		return req, "", &backErr{"invalid_request", "PKCE is required: send code_challenge with S256."}
	case v.Get("code_challenge_method") != "S256":
		return req, "", &backErr{"invalid_request", "code_challenge_method must be S256."}
	case !challengeRe.MatchString(v.Get("code_challenge")):
		return req, "", &backErr{"invalid_request", "code_challenge is not an S256 challenge."}
	case v.Get("resource") != "" && !sameResource(v.Get("resource"), p.Resource(base)):
		return req, "", &backErr{"invalid_target", "resource must be " + p.Resource(base) + "."}
	}
	req.challenge = v.Get("code_challenge")
	return req, "", nil
}

// sameResource compares a resource indicator with the platform's, taking a
// scheme and host in any case (the MCP spec's canonical URI).
func sameResource(got, want string) bool {
	u, err := url.Parse(got)
	if err != nil || u.Fragment != "" || u.RawQuery != "" {
		return false
	}
	u.Scheme, u.Host = strings.ToLower(u.Scheme), strings.ToLower(u.Host)
	return strings.TrimSuffix(u.String(), "/") == want
}

// client finds a registered client, or reads the metadata document of one
// whose id is an https address on the platform's hosts. A refusal is the
// page's words.
func (s *Server) client(ctx context.Context, p connector.Platform, id string) (Client, pageErr) {
	if strings.HasPrefix(id, "https://") {
		if !p.AllowsMetadata(id) {
			return Client{}, pageErr(fmt.Sprintf("Semper does not know this client. %s's clients live on %s.", p.Name, strings.Join(p.MetadataHosts, " or ")))
		}
		c, err := s.opt.Fetch.Fetch(ctx, p.ID, id)
		if err != nil {
			s.opt.Logger.Warn("could not read a client's metadata document", "platform", p.ID, "client", quietlog.Clip(id, 100), "err", err)
			return Client{}, "Semper could not read this client's details. Try again in a minute."
		}
		var keep []string
		for _, u := range c.RedirectURIs {
			if p.AllowsRedirect(u) {
				keep = append(keep, u)
			}
		}
		if len(keep) == 0 {
			return Client{}, pageErr("This client returns to no address Semper trusts for " + p.Name + ".")
		}
		c.ID, c.Provider, c.Kind, c.RedirectURIs, c.CreatedAt = id, p.ID, KindCIMD, keep, s.opt.Now()
		if err := s.opt.Store.AddClient(ctx, c); err != nil {
			s.opt.Logger.Warn("could not keep a client", "platform", p.ID, "err", err)
			return Client{}, "Semper could not keep this client. Try again in a minute."
		}
		return c, ""
	}
	c, ok, err := s.opt.Store.Client(ctx, id)
	if err != nil {
		s.opt.Logger.Warn("could not read the clients", "platform", p.ID, "err", err)
		return Client{}, "Semper could not read its clients. Try again in a minute."
	}
	if !ok || c.Provider != p.ID {
		return Client{}, "Semper does not know this client. Remove the connector in the app you are connecting, then add it again."
	}
	return c, ""
}

// sendBack redirects to the client's address with these parameters, its
// state and Semper's issuer (RFC 9207).
func sendBack(w http.ResponseWriter, r *http.Request, req authRequest, iss string, params url.Values) {
	u, _ := url.Parse(req.redirectURI)
	q := u.Query()
	for k, vs := range params {
		q[k] = vs
	}
	if req.state != "" {
		q.Set("state", req.state)
	}
	q.Set("iss", iss)
	u.RawQuery = q.Encode()
	http.Redirect(w, r, u.String(), http.StatusSeeOther)
}

func (s *Server) authorize(w http.ResponseWriter, r *http.Request, p connector.Platform, base string) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "GET only.", http.StatusMethodNotAllowed)
		return
	}
	req, perr, berr := s.check(r.Context(), p, base, r.URL.Query())
	if perr != "" {
		s.page(w, http.StatusBadRequest, pageData{Platform: p.Name, Problem: string(perr)})
		return
	}
	if berr != nil {
		sendBack(w, r, req, p.Issuer(base), url.Values{"error": {berr.Code}, "error_description": {berr.Description}})
		return
	}
	rid, c, err := s.newRequest(req)
	if err != nil {
		s.opt.Logger.Warn("could not keep a request to connect", "platform", p.ID, "err", err)
		s.page(w, http.StatusInternalServerError, pageData{Platform: p.Name, Problem: "Semper could not start this. Try again."})
		return
	}
	s.opt.Logger.Info("a platform asks to connect", "platform", p.ID, "client", req.client.Name, "host", hostOf(req.redirectURI))
	s.page(w, http.StatusOK, s.waiting(p, c, rid))
}

// waiting is the page while a request waits for the person.
func (s *Server) waiting(p connector.Platform, c *connRequest, rid string) pageData {
	q := "?request=" + url.QueryEscape(rid)
	return pageData{Platform: p.Name, Client: c.auth.client.Name, Host: hostOf(c.auth.redirectURI), Local: isLocal(c.auth.redirectURI),
		Match: c.match, Status: "/oauth/" + p.Slug + "/status" + q, Continue: "/oauth/" + p.Slug + "/continue" + q,
		Ended: endedWords(c.auth.client.Name)}
}

// status says a request's state, and nothing else: the page polls it.
func (s *Server) status(w http.ResponseWriter, r *http.Request, p connector.Platform, base string) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "GET only.", http.StatusMethodNotAllowed)
		return
	}
	if o := r.Header.Get("Origin"); o != "" && o != base {
		http.Error(w, "Semper answers this only to its own page.", http.StatusForbidden)
		return
	}
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	writeJSON(w, http.StatusOK, map[string]string{"state": s.requestState(p, r.URL.Query().Get("request"))})
}

// goOn is where the page goes once the person allowed its request: the
// code goes back to the platform, once. While the request waits it shows
// the page again, so a page without its script gets there too.
func (s *Server) goOn(w http.ResponseWriter, r *http.Request, p connector.Platform, base string) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "GET only.", http.StatusMethodNotAllowed)
		return
	}
	rid := r.URL.Query().Get("request")
	now := s.opt.Now()
	s.mu.Lock()
	c := s.requests[Hash(rid)]
	if rid == "" || c == nil || c.auth.p.ID != p.ID {
		s.mu.Unlock()
		s.page(w, http.StatusNotFound, pageData{Platform: p.Name, Problem: "Semper does not know this request. Start again from the app you are connecting."})
		return
	}
	state, used := c.stateAt(now), c.used
	if state == StateAllowed && !used {
		c.used = true
	}
	s.mu.Unlock()
	words := endedWords(c.auth.client.Name)
	switch {
	case state == StateWaiting:
		s.page(w, http.StatusOK, s.waiting(p, c, rid))
		return
	case state == StateDenied:
		s.page(w, http.StatusForbidden, pageData{Platform: p.Name, Problem: words.Denied})
		return
	case state == StateReplaced:
		s.page(w, http.StatusGone, pageData{Platform: p.Name, Problem: words.Replaced})
		return
	case state == StateExpired:
		s.page(w, http.StatusGone, pageData{Platform: p.Name, Problem: words.Expired})
		return
	case used:
		s.page(w, http.StatusGone, pageData{Platform: p.Name, Problem: "This connection went on already. You can close this page."})
		return
	}
	s.connect(w, r, p, base, c.auth)
}

// connect makes the connection the person allowed and sends its code back.
func (s *Server) connect(w http.ResponseWriter, r *http.Request, p connector.Platform, base string, req authRequest) {
	grantID, err := random("grant_", 12)
	if err != nil {
		s.page(w, http.StatusInternalServerError, pageData{Platform: p.Name, Problem: "Semper could not finish. Add the connector again."})
		return
	}
	g := Grant{ID: grantID, Provider: p.ID, ClientID: req.client.ID, ClientName: req.client.Name, RedirectHost: hostOf(req.redirectURI), CreatedAt: s.opt.Now()}
	if err := s.opt.Store.AddGrant(r.Context(), g); err != nil {
		s.opt.Logger.Warn("could not keep a connection", "platform", p.ID, "err", err)
		s.page(w, http.StatusInternalServerError, pageData{Platform: p.Name, Problem: "Semper could not keep this connection. Add the connector again."})
		return
	}
	code, err := random("smp_code_", 32)
	if err != nil {
		s.page(w, http.StatusInternalServerError, pageData{Platform: p.Name, Problem: "Semper could not finish. Add the connector again."})
		return
	}
	s.mu.Lock()
	now := s.opt.Now()
	for h, c := range s.codes {
		if now.After(c.expires) {
			delete(s.codes, h)
		}
	}
	s.codes[Hash(code)] = &authCode{p: p.ID, clientID: req.client.ID, redirectURI: req.redirectURI, challenge: req.challenge, grantID: grantID, expires: now.Add(CodeTTL)}
	s.mu.Unlock()
	s.opt.Logger.Info("a connection was approved", "platform", p.ID, "client", req.client.Name, "host", g.RedirectHost)
	s.opt.Log.Note(connlog.Entry{Provider: p.ID, Kind: connlog.KindConnected, Ref: g.ID, Client: g.ClientName, Host: g.RedirectHost,
		Words: connectedWords(g), At: g.CreatedAt})
	s.opt.OnApproved(g)
	s.changed()
	sendBack(w, r, req, p.Issuer(base), url.Values{"code": {code}})
}

func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Host
}

func isLocal(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	h := u.Hostname()
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

// ---------- the token endpoint ----------

type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
	RefreshToken string `json:"refresh_token"`
	Scope        string `json:"scope"`
}

func (s *Server) token(w http.ResponseWriter, r *http.Request, p connector.Platform, base string) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "POST only.", http.StatusMethodNotAllowed)
		return
	}
	if fromBrowser(r) {
		writeJSON(w, http.StatusForbidden, oauthError{"invalid_request", "Semper does not take this from web pages."})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxForm)
	if err := r.ParseForm(); err != nil {
		writeJSON(w, http.StatusBadRequest, oauthError{"invalid_request", "Send the form as application/x-www-form-urlencoded."})
		return
	}
	v := r.PostForm
	if res := v.Get("resource"); res != "" && !sameResource(res, p.Resource(base)) {
		writeJSON(w, http.StatusBadRequest, oauthError{"invalid_target", "resource must be " + p.Resource(base) + "."})
		return
	}
	var grantID string
	switch v.Get("grant_type") {
	case "authorization_code":
		id, oe := s.exchange(r.Context(), p, v)
		if oe != nil {
			writeJSON(w, http.StatusBadRequest, oe)
			return
		}
		grantID = id
	case "refresh_token":
		id, oe := s.refresh(r.Context(), p, v)
		if oe != nil {
			writeJSON(w, http.StatusBadRequest, oe)
			return
		}
		grantID = id
	default:
		writeJSON(w, http.StatusBadRequest, oauthError{"unsupported_grant_type", "Semper takes authorization_code and refresh_token."})
		return
	}
	res, err := s.issue(r.Context(), grantID)
	if err != nil {
		s.opt.Logger.Warn("could not issue tokens", "platform", p.ID, "err", err)
		writeJSON(w, http.StatusInternalServerError, oauthError{"server_error", "Semper could not issue tokens. Try again."})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

var errGrant = &oauthError{"invalid_grant", "That code or token is not valid. Connect again."}

// exchange redeems an authorization code. A code used twice revokes the
// connection it made (OAuth 2.1, 4.1.3).
func (s *Server) exchange(ctx context.Context, p connector.Platform, v url.Values) (string, *oauthError) {
	h := Hash(v.Get("code"))
	s.mu.Lock()
	c := s.codes[h]
	var replayed bool
	if c != nil {
		replayed = c.used
		c.used = true
	}
	s.mu.Unlock()
	switch {
	case c == nil || c.p != p.ID:
		return "", errGrant
	case replayed:
		if err := s.RevokeBy(ctx, c.grantID, ByCodeReuse); err != nil {
			s.opt.Logger.Warn("could not revoke a connection whose code was used twice", "err", err)
		}
		s.opt.Logger.Warn("an authorization code was used twice: its connection is revoked", "platform", p.ID, "grant", c.grantID)
		return "", errGrant
	case !s.opt.Now().Before(c.expires):
		return "", errGrant
	case v.Get("client_id") != c.clientID:
		return "", errGrant
	case v.Get("redirect_uri") != c.redirectURI:
		return "", errGrant
	case !verifies(v.Get("code_verifier"), c.challenge):
		return "", &oauthError{"invalid_grant", "code_verifier does not match the code_challenge (PKCE)."}
	case !s.Live(ctx, c.grantID, p.ID):
		return "", errGrant
	}
	return c.grantID, nil
}

var verifierRe = regexp.MustCompile(`^[A-Za-z0-9\-._~]{43,128}$`)

// verifies checks a PKCE verifier against its S256 challenge.
func verifies(verifier, challenge string) bool {
	if !verifierRe.MatchString(verifier) {
		return false
	}
	sum := sha256.Sum256([]byte(verifier))
	return subtle.ConstantTimeCompare([]byte(base64.RawURLEncoding.EncodeToString(sum[:])), []byte(challenge)) == 1
}

// refresh rotates a refresh token. A second use of one revokes the
// connection: someone else has it.
func (s *Server) refresh(ctx context.Context, p connector.Platform, v url.Values) (string, *oauthError) {
	h := Hash(v.Get("refresh_token"))
	t, ok, err := s.opt.Store.Token(ctx, h)
	if err != nil || !ok || t.Kind != KindRefresh || !s.opt.Now().Before(t.ExpiresAt) {
		return "", errGrant
	}
	g, ok, err := s.opt.Store.Grant(ctx, t.GrantID)
	if err != nil || !ok || !g.Live() || g.Provider != p.ID || g.ClientID != v.Get("client_id") {
		return "", errGrant
	}
	first, err := s.opt.Store.UseToken(ctx, h, s.opt.Now())
	if err != nil {
		return "", &oauthError{"server_error", "Semper could not read the token. Try again."}
	}
	if !first {
		if err := s.RevokeBy(ctx, g.ID, ByRefreshReuse); err != nil {
			s.opt.Logger.Warn("could not revoke a connection whose refresh token was used twice", "err", err)
		}
		s.opt.Logger.Warn("a refresh token was used twice: its connection is revoked", "platform", p.ID, "grant", g.ID)
		return "", errGrant
	}
	return g.ID, nil
}

// issue makes an access token and a refresh token for a connection.
func (s *Server) issue(ctx context.Context, grantID string) (tokenResponse, error) {
	access, err := random("smp_at_", 32)
	if err != nil {
		return tokenResponse{}, err
	}
	refresh, err := random("smp_rt_", 32)
	if err != nil {
		return tokenResponse{}, err
	}
	now := s.opt.Now()
	if err := s.opt.Store.AddToken(ctx, Token{Hash: Hash(access), GrantID: grantID, Kind: KindAccess, ExpiresAt: now.Add(AccessTTL)}); err != nil {
		return tokenResponse{}, err
	}
	if err := s.opt.Store.AddToken(ctx, Token{Hash: Hash(refresh), GrantID: grantID, Kind: KindRefresh, ExpiresAt: now.Add(RefreshTTL)}); err != nil {
		return tokenResponse{}, err
	}
	// An access token that ran out is kept as long as its connection could
	// renew: a daily run comes back with yesterday's (RanOut).
	if err := s.opt.Store.PruneTokens(ctx, now.Add(-RefreshTTL)); err != nil {
		s.opt.Logger.Warn("could not drop old tokens", "err", err)
	}
	return tokenResponse{AccessToken: access, TokenType: "Bearer", ExpiresIn: int(AccessTTL / time.Second), RefreshToken: refresh, Scope: Scope}, nil
}

// ---------- dynamic client registration (RFC 7591) ----------

type registration struct {
	ClientName              string   `json:"client_name"`
	RedirectURIs            []string `json:"redirect_uris"`
	GrantTypes              []string `json:"grant_types"`
	ResponseTypes           []string `json:"response_types"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
}

func (s *Server) register(w http.ResponseWriter, r *http.Request, p connector.Platform) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "POST only.", http.StatusMethodNotAllowed)
		return
	}
	if fromBrowser(r) {
		writeJSON(w, http.StatusForbidden, oauthError{"invalid_request", "Semper does not take this from web pages."})
		return
	}
	var reg registration
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxForm)).Decode(&reg); err != nil {
		writeJSON(w, http.StatusBadRequest, oauthError{"invalid_client_metadata", "Send the registration as JSON."})
		return
	}
	switch {
	case len(reg.RedirectURIs) == 0 || len(reg.RedirectURIs) > 5:
		writeJSON(w, http.StatusBadRequest, oauthError{"invalid_redirect_uri", "Give 1 to 5 redirect_uris."})
		return
	case len(reg.GrantTypes) > 0 && (!slices.Contains(reg.GrantTypes, "authorization_code") || !subset(reg.GrantTypes, "authorization_code", "refresh_token")):
		writeJSON(w, http.StatusBadRequest, oauthError{"invalid_client_metadata", "Semper takes authorization_code and refresh_token."})
		return
	case len(reg.ResponseTypes) > 0 && !subset(reg.ResponseTypes, "code"):
		writeJSON(w, http.StatusBadRequest, oauthError{"invalid_client_metadata", "Semper takes the code response type only."})
		return
	}
	for _, u := range reg.RedirectURIs {
		if len(u) > maxRedirect {
			writeJSON(w, http.StatusBadRequest, oauthError{"invalid_redirect_uri", "A redirect_uri is too long."})
			return
		}
		if !p.AllowsRedirect(u) {
			writeJSON(w, http.StatusBadRequest, oauthError{"invalid_redirect_uri", "Semper sends nobody to " + hostOf(u) + " for " + p.Name + "."})
			return
		}
	}
	ctx := r.Context()
	now := s.opt.Now()
	if err := s.opt.Store.PruneClients(ctx, now.Add(-clientMaxAge)); err != nil {
		s.opt.Logger.Warn("could not prune clients", "err", err)
	}
	id, err := random("smp_client_", 16)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, oauthError{"server_error", "Semper could not register the client."})
		return
	}
	name := clean(reg.ClientName, 80)
	if name == "" {
		name = "An MCP client"
	}
	c := Client{ID: id, Provider: p.ID, Kind: KindDCR, Name: name, RedirectURIs: reg.RedirectURIs, CreatedAt: now}
	if err := s.opt.Store.AddClient(ctx, c); err != nil {
		s.opt.Logger.Warn("could not keep a client", "platform", p.ID, "err", err)
		writeJSON(w, http.StatusInternalServerError, oauthError{"server_error", "Semper could not register the client."})
		return
	}
	// Anyone can register, so a full list makes room instead of refusing: a
	// stranger must not keep the person's agent out (DECISIONS 311).
	if err := s.opt.Store.TrimClients(ctx, p.ID, MaxClients); err != nil {
		s.opt.Logger.Warn("could not drop old clients", "err", err)
	}
	s.opt.Logger.Info("a client registered", "platform", p.ID, "client", name)
	writeJSON(w, http.StatusCreated, map[string]any{
		"client_id":                  id,
		"client_id_issued_at":        now.Unix(),
		"client_name":                name,
		"redirect_uris":              reg.RedirectURIs,
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": "none",
	})
}

func subset(got []string, allowed ...string) bool {
	for _, g := range got {
		if !slices.Contains(allowed, g) {
			return false
		}
	}
	return true
}

// clean is one line of a client's own words: sanitized and capped.
func clean(s string, max int) string {
	s = strings.TrimSpace(fact.Sanitize(s))
	if utf8.RuneCountInString(s) > max {
		s = string([]rune(s)[:max])
	}
	return s
}
