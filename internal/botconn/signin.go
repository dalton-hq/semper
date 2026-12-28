package botconn

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"golang.org/x/oauth2"
)

// A sign-in is the MCP spec's OAuth: where to sign in comes from the
// connector's metadata, Semper registers itself, and the browser comes back
// to a door on 127.0.0.1 that is open for this one sign-in. The SDK's
// AuthorizationCodeHandler does the protocol. What is here is what may be
// talked to, the door, and what is kept.

// signInTimeout bounds one request to a sign-in server.
const signInTimeout = 30 * time.Second

func (m *Manager) signInClient(to target, only string) *http.Client {
	return &http.Client{Transport: &signInDoor{to: to, only: only, next: m.net, reg: m.reg, count: m.count}, CheckRedirect: noRedirect, Timeout: signInTimeout}
}

// ---------- where to sign in ----------

// place is where a connector says to sign in.
type place struct {
	metadata string // the address of its own metadata; "" when it has none
	resource string // what the sign-in is for
	scope    string
}

const wantsToken = it + " asks for a token. Paste one."

// discover finds where to sign in, from the server's 401. It is a trouble in
// words when Semper cannot sign in there: then a token is the way.
func (m *Manager) discover(ctx context.Context, to target, challenge []string) (*place, *trouble) {
	ctx, cancel := context.WithTimeout(ctx, m.lim.connect)
	defer cancel()
	hc := m.signInClient(to, "")
	p := &place{resource: to.url}
	var urls []string
	if cs, err := oauthex.ParseWWWAuthenticate(challenge); err == nil {
		for _, c := range cs {
			if u := c.Params["resource_metadata"]; u != "" {
				urls = append(urls, u)
			}
			if c.Scheme == "bearer" && p.scope == "" {
				p.scope = c.Params["scope"]
			}
		}
	}
	const wellKnown = "/.well-known/oauth-protected-resource"
	base, err := url.Parse(to.url)
	if err != nil {
		return nil, &trouble{say: wantsToken, state: SignedOut, cause: err}
	}
	if path := strings.Trim(base.Path, "/"); path != "" {
		urls = append(urls, to.origin()+wellKnown+"/"+path)
	}
	urls = append(urls, to.origin()+wellKnown)

	issuer := to.origin() // before 2025-06-18 the server was its own sign-in server
	for _, u := range urls {
		var meta oauthex.ProtectedResourceMetadata
		if err := getJSON(ctx, hc, u, &meta); err != nil || len(meta.AuthorizationServers) == 0 || !to.covers(meta.Resource) {
			continue
		}
		p.metadata, p.resource, issuer = u, meta.Resource, meta.AuthorizationServers[0]
		break
	}
	cannot := func(why string, cause error) *trouble {
		return &trouble{say: "Semper cannot use " + it + "'s sign-in: " + why + " If " + it + " can give you a token, paste it instead.", state: SignedOut, cause: cause}
	}
	if !to.maySignInAtURL(issuer) {
		return nil, cannot("its sign-in server has no safe address.", nil)
	}
	meta, err := auth.GetAuthServerMetadata(ctx, issuer, hc)
	switch {
	case err != nil:
		return nil, cannot("its sign-in server did not answer as the MCP rules say.", err)
	case meta == nil && p.metadata == "":
		return nil, &trouble{say: wantsToken, state: SignedOut}
	case meta == nil:
		return p, nil // the SDK tries the addresses the older rules give
	case meta.RegistrationEndpoint == "":
		return nil, cannot("it takes only apps it knows already.", nil)
	}
	for _, u := range []string{meta.AuthorizationEndpoint, meta.TokenEndpoint, meta.RegistrationEndpoint} {
		if !to.maySignInAtURL(u) {
			return nil, cannot("its sign-in server has no safe address.", nil)
		}
	}
	return p, nil
}

// covers reports whether a sign-in for resource is one for this connector:
// the same scheme, host and port, and its address or a folder above it.
func (t target) covers(resource string) bool {
	u, err := url.Parse(resource)
	if err != nil || !t.is(u) || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	own, err := url.Parse(t.url)
	if err != nil {
		return false
	}
	above := strings.TrimRight(u.Path, "/")
	path := strings.TrimRight(own.Path, "/")
	return path == above || strings.HasPrefix(path, above+"/")
}

func getJSON(ctx context.Context, hc *http.Client, u string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if resp.StatusCode != http.StatusOK || mt != "application/json" {
		return errors.New("no metadata there")
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// challengeFor is a 401 that sends the SDK to exactly the place discover
// found, whatever the server's own header said.
func (p *place) challengeFor() http.Header {
	params := []string{}
	add := func(k, v string) {
		if v != "" && !strings.ContainsAny(v, "\"\\\r\n") {
			params = append(params, k+`="`+v+`"`)
		}
	}
	add("resource_metadata", p.metadata)
	add("scope", p.scope)
	h := http.Header{}
	h.Set("WWW-Authenticate", strings.TrimSpace("Bearer "+strings.Join(params, ", ")))
	return h
}

// ---------- one sign-in ----------

// signIn is one sign-in the person started: the page they opened, and the
// door their browser comes back to.
type signIn struct {
	m    *Manager
	to   target
	e    *entry
	host string // the door's address, as a browser names it
	reg  func(string)

	ctx  context.Context
	stop context.CancelCauseFunc

	page chan string                    // the page to open, once
	back chan *auth.AuthorizationResult // what the browser brought, once
	done chan struct{}                  // closed when it is decided; bad is set before

	mu       sync.Mutex
	state    string // the one-time value the browser must bring
	resource string
	used     bool
	no       *trouble // the sign-in server said no
	bad      *trouble // why it did not work; nil when it did
}

var (
	errReplaced = errors.New("a newer sign-in took this one's place")
	errTooSlow  = errors.New("the sign-in was not finished in time")
)

// SignIn starts a sign-in and returns the page to open in the person's
// browser. The rest happens on its own: OnChange says when the connector is
// ready, or when its Why has a new reason. Only the newest sign-in of a
// connector counts.
func (m *Manager) SignIn(ctx context.Context, id string) (string, error) {
	if err := m.begin(); err != nil {
		return "", err
	}
	defer m.busy.Done()
	row, to, e, err := m.find(ctx, id)
	if err != nil {
		return "", err
	}
	challenge, bad := m.asksWhat(ctx, row, to, e)
	if bad != nil {
		m.logTrouble("start a sign-in", id, to, bad)
		return "", bad.as(row.Name, ErrNoAnswer, "")
	}
	at, bad := m.discover(ctx, to, challenge)
	if bad != nil {
		m.logTrouble("start a sign-in", id, to, bad)
		return "", bad.as(row.Name, ErrNoAnswer, "")
	}
	s := &signIn{m: m, to: to, e: e, reg: func(v string) { register(m.reg, v) },
		page: make(chan string, 1), back: make(chan *auth.AuthorizationResult, 1), done: make(chan struct{})}
	door, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		m.log.Warn("open a door for a sign-in", "connector", id, "error", err)
		return "", &trouble{say: "Semper could not open the address your browser comes back to. Try again.", name: row.Name, kind: ErrNoAnswer}
	}
	s.host = door.Addr().String()
	handler, err := s.handler()
	if err != nil {
		door.Close()
		return "", err
	}
	timed, cancelTime := context.WithTimeoutCause(e.ctx, m.lim.signIn, errTooSlow)
	s.ctx, s.stop = context.WithCancelCause(timed)

	m.mu.Lock()
	if m.closed || e.gone {
		m.mu.Unlock()
		cancelTime()
		door.Close()
		return "", ErrNotFound
	}
	if e.signIn != nil {
		e.signIn.stop(errReplaced)
	}
	e.signIn = s
	m.busy.Go(func() { defer cancelTime(); s.run(door, handler, at) })
	m.mu.Unlock()

	wait := time.NewTimer(m.lim.connect)
	defer wait.Stop()
	select {
	case page := <-s.page:
		return page, nil
	case <-s.done:
		if s.bad != nil {
			return "", s.bad.as(row.Name, ErrNoAnswer, "")
		}
		return "", nil // cannot be: it needs the page first
	case <-ctx.Done():
		s.stop(ctx.Err())
		return "", ctx.Err()
	case <-wait.C:
		s.stop(errTooSlow)
		return "", &trouble{say: it + "'s sign-in server did not answer. Try again later.", name: row.Name, kind: ErrNoAnswer}
	}
}

// asksWhat asks the server without a token, and returns how its 401 says to
// sign in.
func (m *Manager) asksWhat(ctx context.Context, row Row, to target, e *entry) ([]string, *trouble) {
	bare := row
	bare.Auth = AuthNone
	l, _, bad := m.dial(ctx, bare, to, holding(nil))
	if bad != nil {
		if bad.status == http.StatusUnauthorized {
			return bad.challenge, nil
		}
		return nil, bad.trouble
	}
	m.closeLine(l)
	m.mu.Lock()
	defer m.mu.Unlock()
	if e.asked != nil {
		return e.asked, nil // it lists its tools to anyone, and asks at a call
	}
	return nil, &trouble{say: it + " does not ask for a sign-in. Check it again to use it as it is."}
}

// stopSignIn ends the connector's open sign-in, if any.
func (m *Manager) stopSignIn(e *entry, cause error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e.signIn != nil {
		e.signIn.stop(cause)
		e.signIn = nil
	}
}

func (s *signIn) handler() (*auth.AuthorizationCodeHandler, error) {
	return auth.NewAuthorizationCodeHandler(&auth.AuthorizationCodeHandlerConfig{
		DynamicClientRegistrationConfig: &auth.DynamicClientRegistrationConfig{Metadata: &oauthex.ClientRegistrationMetadata{
			ClientName: "Semper", RedirectURIs: []string{"http://" + s.host + backPath},
			GrantTypes: []string{"authorization_code", "refresh_token"}, ResponseTypes: []string{"code"}, TokenEndpointAuthMethod: "none",
		}},
		AuthorizationCodeFetcher: s.fetch,
		RequestRefreshToken:      true,
		AcceptUnadvertisedIss:    true, // one that does not match is refused either way
		Client:                   s.m.signInClient(s.to, ""),
		NewTokenSource:           s.keep,
	})
}

// run is the sign-in from the page to the kept token, and then the list of
// tools.
func (s *signIn) run(door net.Listener, h *auth.AuthorizationCodeHandler, at *place) {
	m := s.m
	defer s.stop(nil)
	srv := &http.Server{Handler: http.HandlerFunc(s.comeBack), ReadHeaderTimeout: 10 * time.Second, MaxHeaderBytes: 32 << 10,
		ErrorLog: slog.NewLogLogger(m.log.Handler(), slog.LevelDebug), BaseContext: func(net.Listener) context.Context { return m.ctx }}
	m.busy.Go(func() { _ = srv.Serve(door) })

	req, err := http.NewRequestWithContext(s.ctx, http.MethodPost, at.resource, nil)
	if err == nil {
		err = h.Authorize(s.ctx, req, &http.Response{StatusCode: http.StatusUnauthorized, Header: at.challengeFor(), Body: http.NoBody})
	}
	s.bad = s.explain(err)
	close(s.done)
	// The browser has its page before the door closes.
	bye, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if srv.Shutdown(bye) != nil {
		srv.Close()
	}

	m.mu.Lock()
	newest := s.e.signIn == s
	if newest {
		s.e.signIn = nil
	}
	working := s.e.cred != nil && s.e.state != SignedOut
	m.mu.Unlock()
	if !newest {
		return // a newer one, a new token or a removal took its place
	}
	if s.bad != nil {
		m.logTrouble("sign in to a connector", s.e.id, s.to, s.bad)
		if !working { // else the sign-in it had still works
			m.note(s.e, SignedOut, s.bad.say)
		}
		return
	}
	m.log.Info("signed in to a connector", "connector", s.e.id, "host", s.to.shown())
	s.list()
}

// list reads the tools with the new sign-in.
func (s *signIn) list() {
	m, ctx := s.m, s.e.ctx
	row, ok, err := m.store.One(ctx, s.e.id)
	if err != nil || !ok {
		return
	}
	tools, _ := m.check(ctx, row, s.to, s.e)
	if tools == nil {
		return // check said why
	}
	now := m.now()
	if _, err := m.store.Change(context.WithoutCancel(ctx), row.ID, Change{Tools: &tools, CheckedAt: &now}); err != nil {
		m.log.Warn("keep a connector's tools", "connector", row.ID, "error", causeText(err, m.reg))
	}
	m.changed(row.ID)
}

// fetch gives the page to open to SignIn, and waits for the browser.
func (s *signIn) fetch(ctx context.Context, args *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
	u, err := url.Parse(args.URL)
	if err != nil || !s.to.maySignInAt(u) {
		return nil, &trouble{say: it + "'s sign-in page has no safe address, so Semper does not open it."}
	}
	q := u.Query()
	s.mu.Lock()
	s.state, s.resource = q.Get("state"), q.Get("resource")
	s.mu.Unlock()
	s.reg(q.Get("state"))
	s.page <- args.URL
	select {
	case r := <-s.back:
		s.mu.Lock()
		no := s.no
		s.mu.Unlock()
		if no != nil {
			return nil, no
		}
		return r, nil
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	}
}

// keep saves the new sign-in: its tokens, and the token endpoint, which is
// the only place a refresh goes from now on.
func (s *signIn) keep(_ context.Context, cfg *oauth2.Config, tok *oauth2.Token) (oauth2.TokenSource, error) {
	m := s.m
	if !strings.EqualFold(tok.Type(), "bearer") || len(tok.AccessToken) < minToken {
		return nil, &trouble{say: it + " gave a kind of token Semper does not know. If it can give you a token, paste it instead."}
	}
	s.mu.Lock()
	resource := s.resource
	s.mu.Unlock()
	c := &credential{For: s.to.origin(), Access: secret(tok.AccessToken), Expiry: tok.Expiry, TokenURL: cfg.Endpoint.TokenURL,
		ClientID: cfg.ClientID, ClientSecret: secret(cfg.ClientSecret), InHeader: cfg.Endpoint.AuthStyle == oauth2.AuthStyleInHeader, Resource: resource}
	if len(tok.RefreshToken) >= minToken {
		c.Refresh = secret(tok.RefreshToken)
	}
	err := m.keep(s.e, c, AuthOAuth, func() bool { return s.e.signIn == s })
	if errors.Is(err, errMoved) {
		return nil, errReplaced
	}
	if err != nil {
		return nil, err
	}
	return oauth2.StaticTokenSource(tok), nil
}

// explain says why a sign-in did not work; nil when it did.
func (s *signIn) explain(err error) *trouble {
	if err == nil {
		return nil
	}
	var own *trouble
	var token *oauth2.RetrieveError
	t := &trouble{state: SignedOut, cause: err}
	switch {
	case errors.As(err, &own):
		t.say = own.say
	case errors.Is(err, errReplaced):
		t.say = "A newer sign-in took this one's place. Use that page, or start again from Semper."
	case errors.Is(err, errTooSlow):
		t.say = "The sign-in was not finished within " + strconv.Itoa(int(s.m.lim.signIn/time.Minute)) + " minutes. Sign in again."
	case s.ctx.Err() != nil:
		t.say = "The sign-in was stopped. Sign in again from Semper."
	case errors.As(err, &token):
		t.say = it + "'s sign-in server did not take the sign-in" + reason(token.ErrorCode) + ". Sign in again."
	default:
		t.say = it + "'s sign-in did not work: its sign-in server did not answer as the MCP rules say. Sign in again, or paste a token."
	}
	return t
}

var errorCode = regexp.MustCompile(`^[a-z_]{1,40}$`)

// reason is an OAuth error code in brackets, when it is one.
func reason(code string) string {
	if !errorCode.MatchString(code) {
		return ""
	}
	return " (" + code + ")"
}

// ---------- the door the browser comes back to ----------

// backPath is the one path of the door.
const backPath = "/signed-in"

const goBack = "You can close this page and go back to Semper."

func (s *signIn) comeBack(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	switch {
	case r.Host != s.host: // another site's name pointed at this computer
		http.Error(w, "not here", http.StatusMisdirectedRequest)
		return
	case r.URL.Path != backPath:
		http.NotFound(w, r)
		return
	case r.Method != http.MethodGet:
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	s.mu.Lock()
	ok := s.state != "" && subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(s.state)) == 1
	again := ok && s.used
	if ok && !again {
		s.used = true
		s.reg(q.Get("code")) // only the real one: any page can knock here
		if q.Has("error") || q.Get("code") == "" {
			s.no = refusedSignIn(q.Get("error"))
		}
	}
	s.mu.Unlock()
	switch {
	case !ok:
		s.show(w, http.StatusBadRequest, "This is not the sign-in Semper is waiting for. Start again from Semper.")
		return
	case again:
		s.show(w, http.StatusBadRequest, "This sign-in was used already. If it did not work, start again from Semper.")
		return
	}
	s.back <- &auth.AuthorizationResult{Code: q.Get("code"), State: q.Get("state"), Iss: q.Get("iss")}
	select {
	case <-s.done:
	case <-r.Context().Done():
		return
	}
	if s.bad != nil {
		s.show(w, http.StatusOK, s.bad.as(s.name(), nil, "").Error())
		return
	}
	s.show(w, http.StatusOK, "Signed in. "+goBack)
}

func refusedSignIn(code string) *trouble {
	if code == "access_denied" {
		return &trouble{say: "You did not allow Semper to use " + it + ". To use it, sign in again and allow it."}
	}
	return &trouble{say: it + "'s sign-in server said no" + reason(code) + ". Sign in again."}
}

func (s *signIn) name() string {
	row, ok, err := s.m.store.One(s.m.ctx, s.e.id)
	if err != nil || !ok {
		return s.to.shown()
	}
	return row.Name
}

// backPage is one line of text. It loads nothing and sends nothing.
var backPage = template.Must(template.New("back").Parse(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="referrer" content="no-referrer">
<title>Semper</title>
<style>
:root { color-scheme: light dark; }
body { font: 16px/1.5 system-ui, sans-serif; max-width: 30rem; margin: 20vh auto 0; padding: 0 1.5rem; }
</style>
</head>
<body><p>{{.}}</p></body>
</html>
`))

func (s *signIn) show(w http.ResponseWriter, status int, line string) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	h.Set("Connection", "close")
	w.WriteHeader(status)
	_ = backPage.Execute(w, line)
}

// ---------- renewing a sign-in ----------

// fresh makes sure a call has a token: it reads the keychain, and renews a
// sign-in whose token has ended.
func (m *Manager) fresh(ctx context.Context, row Row, to target, e *entry) *trouble {
	c, err := m.credential(row, e)
	if err == nil && row.Auth == AuthOAuth && c.stale(m.now()) && c.Refresh != "" {
		err = m.refresh(ctx, to, e, c.Access)
	}
	if err == nil {
		return nil
	}
	if t := (*trouble)(nil); errors.As(err, &t) {
		return t
	}
	return &trouble{say: "Stopped before the call left.", cause: err}
}

// refresh gets a new access token in place of used. It goes only to the token
// endpoint pinned at sign-in, and it runs once however many calls wait for it.
func (m *Manager) refresh(ctx context.Context, to target, e *entry, used secret) error {
	if err := e.refreshing.lock(ctx); err != nil {
		return err
	}
	defer e.refreshing.unlock()
	m.mu.Lock()
	c, gen := e.cred, e.gen
	m.mu.Unlock()
	switch {
	case c != nil && c.Access != "" && c.Access != used:
		return nil // renewed while this one waited
	case c == nil || c.Refresh == "" || c.TokenURL == "":
		return m.over(e, gen, it+"'s sign-in ran out. Sign in again.", nil)
	}
	// A stopped call must not lose the answer: many servers take a refresh
	// token once.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), signInTimeout)
	defer cancel()
	next, refused, err := m.renew(ctx, to, c)
	if err != nil {
		if refused {
			return m.over(e, gen, it+" ended your sign-in. Sign in again.", err)
		}
		return &trouble{say: it + "'s sign-in server did not answer, so Semper could not renew your sign-in. Try again later.", state: Failed, cause: err}
	}
	next.register(m.reg)
	still := func() bool { return e.gen == gen }
	if err := m.keep(e, next, "", still); err != nil && !errors.Is(err, errMoved) {
		// It works until Semper stops. After that the person signs in again.
		m.mu.Lock()
		if still() && !e.gone {
			e.cred = next
			e.gen++
		}
		m.mu.Unlock()
	}
	return nil
}

// over drops a sign-in that no longer works, and says so.
func (m *Manager) over(e *entry, gen int, say string, cause error) error {
	_ = m.keep(e, nil, "", func() bool { return e.gen == gen })
	return &trouble{say: say, state: SignedOut, cause: cause}
}

// renew makes the refresh request. refused: the server will not take this
// refresh token again.
func (m *Manager) renew(ctx context.Context, to target, c *credential) (next *credential, refused bool, err error) {
	form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {string(c.Refresh)}}
	if c.Resource != "" {
		form.Set("resource", c.Resource)
	}
	if !c.InHeader {
		form.Set("client_id", c.ClientID)
		if c.ClientSecret != "" {
			form.Set("client_secret", string(c.ClientSecret))
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, false, errors.New("the kept token endpoint is not an address")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if c.InHeader {
		req.SetBasicAuth(url.QueryEscape(c.ClientID), url.QueryEscape(string(c.ClientSecret)))
	}
	resp, err := m.signInClient(to, c.TokenURL).Do(req)
	if err != nil {
		return nil, false, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body) // the door has capped it
	if err != nil {
		return nil, false, err
	}
	var out struct {
		Access    string      `json:"access_token"`
		Type      string      `json:"token_type"`
		Refresh   string      `json:"refresh_token"`
		ExpiresIn json.Number `json:"expires_in"`
		Error     string      `json:"error"`
	}
	bad := json.Unmarshal(body, &out) != nil
	status := "HTTP " + strconv.Itoa(resp.StatusCode) + reason(out.Error)
	switch {
	case resp.StatusCode == http.StatusBadRequest, resp.StatusCode == http.StatusUnauthorized:
		wait := out.Error == "temporarily_unavailable" || out.Error == "slow_down"
		return nil, !wait, errors.New(status)
	case out.Error == "invalid_grant" || out.Error == "invalid_client":
		return nil, true, errors.New(status) // some servers say so with another status
	case resp.StatusCode != http.StatusOK, bad, len(out.Access) < minToken, out.Type != "" && !strings.EqualFold(out.Type, "bearer"):
		return nil, false, errors.New(status + " with no token")
	}
	n := *c
	n.Access, n.Expiry = secret(out.Access), time.Time{}
	if secs, err := strconv.ParseFloat(string(out.ExpiresIn), 64); err == nil && secs > 0 {
		n.Expiry = m.now().Add(time.Duration(min(secs, 10*365*24*3600)) * time.Second)
	}
	if len(out.Refresh) >= minToken {
		n.Refresh = secret(out.Refresh)
	}
	return &n, false, nil
}
