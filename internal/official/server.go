// Package official is the Semper connector: Semper's MCP server, the door
// agents use to report to Semper (DECISIONS 175, 198). It serves its tools
// over MCP's streamable HTTP transport, on its own port, separate from the
// app's 127.0.0.1 door, and reaches nothing of the app's API: check in,
// report, ask, ask for approval (DECISIONS 408), read the answers, and suggest
// tasks for Semper's Suggested (DECISIONS 260). The person's
// Tailscale carries it to the platforms: on their tailnet for Grok Bot, and
// through their own Funnel for Claude Duet, OpenAI dots, Meta Muse, Rakazo and
// other MCP agents.
//
// Each platform has its own path (connector.Platform.Path): /mcp for Grok
// Bot, /mcp/duet, /mcp/dots, /mcp/muse, /mcp/rakazo and /mcp/other. A call on
// Grok Bot's path needs the installation's bearer key; a call on another needs
// an OAuth access token Semper issued for that platform (DECISIONS 200). The path and the
// credential say which platform a call comes from, never an argument.
// Bodies and rates are capped. What an agent sends is untrusted text: it is
// checked here, checked again by the normalizer, and shown as text. The
// server executes nothing: each call becomes one input (a raw entry of the
// platform's provider), and semper_answers hands over what Semper holds for
// the agent.
package official

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/official/connlog"
	"github.com/dalton-hq/semper/internal/official/quietlog"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/connector"
	"github.com/dalton-hq/semper/internal/provider/grokofficial"
	"github.com/dalton-hq/semper/internal/provider/grokofficial/normalize"
	"github.com/dalton-hq/semper/internal/suggest"
)

// Path is the one path the server answers.
const Path = "/mcp"

// DefaultPort is where the server listens on 127.0.0.1 unless told
// otherwise: the app's port plus one.
const DefaultPort = 7725

// KeyPrefix starts every key Semper makes, so a person can tell it apart.
const KeyPrefix = "semper_mcp_"

// Recorder records inputs: the engine's writer.
type Recorder interface {
	RecordPage(ctx context.Context, p provider.ID, botID string, page provider.Page) error
	PickUp(ctx context.Context, p provider.ID, botID string, t engine.Taker, build func(held []engine.MessageRow) (provider.RawEntry, bool)) ([]engine.MessageRow, error)
}

// Roster is what the server needs of the official adapter: whether it has
// room for an agent, noting one that calls, and forgetting one whose first
// call was not saved.
type Roster interface {
	Knows(key string) bool
	Saw(key string) bool
	Forget(key string)
}

// Limits caps what a caller can send. Zero values take the defaults.
type Limits struct {
	BodyBytes int64 // per request; default 64 KiB
	// PerConnMinute and PerConnBurst cap one connection the person allowed,
	// or the installation's key (DECISIONS 309). Its calls count nowhere
	// else, so strangers and other makers' agents cannot use them up.
	// Defaults 120 and 60.
	PerConnMinute int
	PerConnBurst  int
	// PerMinute and Burst cap every other call together: no credential, or
	// one Semper refuses. Defaults 120 and 30.
	PerMinute int
	Burst     int
	// PerIPMinute and PerIPBurst cap one public address among those, and at
	// OAuth's endpoints: a request the Semper relay forwarded carries the
	// platform's own (DECISIONS 230). Requests from this computer (Funnel,
	// tailscale serve) are not counted by address. Defaults 60 and 20.
	PerIPMinute int
	PerIPBurst  int
}

func (l Limits) withDefaults() Limits {
	if l.BodyBytes <= 0 {
		l.BodyBytes = 64 << 10
	}
	if l.PerMinute <= 0 {
		l.PerMinute = 120
	}
	if l.Burst <= 0 {
		l.Burst = 30
	}
	if l.PerConnMinute <= 0 {
		l.PerConnMinute = 120
	}
	if l.PerConnBurst <= 0 {
		l.PerConnBurst = 60
	}
	if l.PerIPMinute <= 0 {
		l.PerIPMinute = 60
	}
	if l.PerIPBurst <= 0 {
		l.PerIPBurst = 20
	}
	return l
}

// Tokens checks the OAuth access tokens Semper issued (DECISIONS 200).
type Tokens interface {
	// Check returns the grant a live access token belongs to, when it was
	// issued for platform p and is neither expired nor revoked.
	Check(ctx context.Context, token string, p provider.ID) (grant string, ok bool)
}

// RanOut knows an access token that is past its hour: oauth.Server is one.
type RanOut interface {
	RanOut(ctx context.Context, token string, p provider.ID) (grant string, ok bool)
}

// Names ties the name an agent gave itself to the connection that uses it
// (DECISIONS 313): oauth.Server is one.
type Names interface {
	// NameTaken reports whether another live connection than grant uses name.
	NameTaken(ctx context.Context, p provider.ID, grant, name string) (bool, error)
	// TakeName makes name the connection's, or reports false when it is taken.
	TakeName(ctx context.Context, p provider.ID, grant, name string) (bool, error)
}

// Holder says whose a call to an OAuth endpoint is, when it carries something
// only Semper gives out: oauth.Server is one (DECISIONS 311).
type Holder interface {
	Holds(r *http.Request) (key string, ok bool)
}

// Options configures a Server.
type Options struct {
	Recorder Recorder
	// Roster is a platform's roster while the platform is on, else nil: its
	// path then answers 404.
	Roster func(p provider.ID) Roster
	// Key is Grok Bot's bearer key, read on every request so a new key
	// works at once. "" refuses every request on Grok Bot's path.
	Key func() string
	// Tokens checks the access tokens of the platforms that sign in with
	// OAuth. nil refuses every request on their paths.
	Tokens Tokens
	// Public is the door's public origin, https://<this Mac's name>, or ""
	// while Semper does not know it.
	Public func() string
	// OAuth serves the OAuth metadata and endpoints: /.well-known/... and
	// /oauth/... nil: they are not found. One that is a Holder keeps the
	// agents' own calls there apart from strangers'.
	OAuth http.Handler
	// Events answers MCP Events' methods for a platform that wakes its
	// agents (OpenAI dots, DECISIONS 201). nil: no events.
	Events Events
	// Chats looks an agent's chats up, and counts what waits for it in each
	// (DECISIONS 334). nil knows none.
	Chats Chats
	// Message reads one of the agent's messages by entry id: an ask's question.
	Message func(ctx context.Context, p provider.ID, agent, entryID string) (string, bool)
	// Question reads a question an agent asked, by its id (DECISIONS 357).
	// nil knows none.
	Question func(ctx context.Context, p provider.ID, agent, ask string) (Question, bool, error)
	// OnNewAgent is called with an agent Semper had not seen: read the roster.
	OnNewAgent func(p provider.ID, agent string)
	// OnPickup is called after an agent picked up what waited for it.
	OnPickup func(p provider.ID, agent string)
	// Log is the connection log (DECISIONS 298): the calls the door or a
	// tool refused, in words, for the platforms that sign in with OAuth.
	// nil writes nothing.
	Log *connlog.Log
	// Knocked hears that an app called an OAuth platform that is off, as MCP
	// clients call: the person may not know that it has to be on (DECISIONS
	// 358). Nil: nobody hears it.
	Knocked func(provider.ID)
	Limits  Limits
	Now     func() time.Time
	NewID   func(kind string) string // entry ids; tests make them fixed
	NewChat func() string            // a new chat's id, likewise
	Logger  *slog.Logger
	Version string
}

// Server is the MCP server.
type Server struct {
	opt      Options
	handlers map[provider.ID]http.Handler
	bucket   *bucket              // calls with no credential, or a refused one
	oauthB   *bucket              // OAuth's metadata and endpoints
	pollB    *bucket              // sign-in pages asking whether they were allowed
	perIP    *buckets[netip.Addr] // one public address, among those
	conns    *buckets[string]     // one allowed connection (DECISIONS 309)

	mu     sync.Mutex
	checks map[string]time.Time // self-check nonces, until they expire
}

// New returns a server. It listens only when Serve is called.
func New(o Options) *Server {
	s := newServer(o)
	for _, p := range connector.Platforms() {
		s.serveTools(&tools{s: s, p: p, w: wordsFor(p)})
	}
	return s
}

func newServer(o Options) *Server {
	o.Limits = o.Limits.withDefaults()
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.NewID == nil {
		o.NewID = newEntryID
	}
	if o.NewChat == nil {
		o.NewChat = newChatID
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	o.Logger = quietlog.New(o.Logger, o.Now)
	if o.Key == nil {
		o.Key = func() string { return "" }
	}
	if o.Roster == nil {
		o.Roster = func(provider.ID) Roster { return nil }
	}
	if o.Public == nil {
		o.Public = func() string { return "" }
	}
	if o.Chats == nil {
		o.Chats = noChats{}
	}
	if o.Message == nil {
		o.Message = func(context.Context, provider.ID, string, string) (string, bool) { return "", false }
	}
	if o.OnNewAgent == nil {
		o.OnNewAgent = func(provider.ID, string) {}
	}
	if o.OnPickup == nil {
		o.OnPickup = func(provider.ID, string) {}
	}
	return &Server{opt: o, handlers: map[provider.ID]http.Handler{}, checks: map[string]time.Time{},
		bucket: newBucket(o.Limits.PerMinute, o.Limits.Burst, o.Now),
		// OAuth's pages and metadata have their own, smaller allowance, so a
		// stranger at the authorize page cannot starve the agents' calls.
		oauthB: newBucket(60, 20, o.Now),
		// Pages that wait for Allow ask every 2 seconds: apart, so pages left
		// open cannot use up what a sign-in needs (DECISIONS 309).
		pollB: newBucket(240, 60, o.Now),
		perIP: newBuckets[netip.Addr](o.Limits.PerIPMinute, o.Limits.PerIPBurst, o.Now),
		conns: newBuckets[string](o.Limits.PerConnMinute, o.Limits.PerConnBurst, o.Now)}
}

// serveTools makes a platform's MCP server.
func (s *Server) serveTools(t *tools) {
	version := s.opt.Version
	if version == "" {
		version = "dev"
	}
	srv := mcp.NewServer(&mcp.Implementation{Name: "semper", Title: "Semper", Version: version}, &mcp.ServerOptions{
		Instructions: t.w.instructions,
		Capabilities: &mcp.ServerCapabilities{}, // tools only: no logging, prompts or resources
	})
	mcp.AddTool(srv, toolFor(t.w, "semper_checkin"), logged(t, "semper_checkin", t.checkin))
	mcp.AddTool(srv, toolFor(t.w, "semper_report"), logged(t, "semper_report", t.report))
	mcp.AddTool(srv, toolFor(t.w, "semper_ask"), logged(t, "semper_ask", t.ask))
	mcp.AddTool(srv, toolFor(t.w, "semper_ask_approval"), logged(t, "semper_ask_approval", t.askApproval))
	mcp.AddTool(srv, toolFor(t.w, "semper_answers"), logged(t, "semper_answers", t.answers))
	mcp.AddTool(srv, toolFor(t.w, "semper_suggest"), logged(t, "semper_suggest", t.suggest))
	if t.w.ends {
		mcp.AddTool(srv, toolFor(t.w, takeBackTool), logged(t, takeBackTool, t.takeBack))
	}
	// What the SDK refuses before a handler runs is written too (DECISIONS 298).
	srv.AddReceivingMiddleware(t.refusals)
	s.handlers[t.p.ID] = mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, &mcp.StreamableHTTPOptions{
		// Stateless: nothing to keep across requests or restarts.
		Stateless:    true,
		JSONResponse: true,
		// Tailscale (serve on the tailnet, Funnel in public) hands
		// requests over from 127.0.0.1 with the machine's name as Host,
		// which the SDK's own check would refuse. The credential and
		// the Origin rule below guard instead (DECISIONS 175, 199).
		DisableLocalhostProtection: true,
		MaxRequestBodyBytes:        s.opt.Limits.BodyBytes,
		Logger:                     slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
}

// toolFor is one of Semper's tools as a platform's agents see it.
func toolFor(w platformWords, name string) *mcp.Tool {
	t := &mcp.Tool{Name: name, Annotations: addsOnly()}
	switch name {
	case "semper_checkin":
		t.Title, t.Description, t.InputSchema = "Check in", w.checkinDescription, inputSchema[checkinIn](w, true)
	case "semper_report":
		t.Title, t.Description, t.InputSchema = "Report", w.reportDescription, inputSchema[reportIn](w, false)
	case "semper_ask":
		t.Title, t.Description, t.InputSchema = "Ask a question", w.askDescription, inputSchema[askIn](w, false)
	case "semper_ask_approval":
		t.Title, t.Description, t.InputSchema = "Ask for approval", w.approvalDescription, inputSchema[approvalIn](w, false)
	case "semper_answers":
		t.Title, t.Description, t.InputSchema = "Get your answers", w.answersDescription, inputSchema[answersIn](w, false)
	case "semper_suggest":
		t.Title, t.Description, t.InputSchema = "Suggest tasks", suggestDescription, inputSchema[suggestIn](w, false)
	case takeBackTool:
		t.Title, t.Description, t.InputSchema = "Take a question back", takeBackDescription, inputSchema[takeBackIn](w, false)
	}
	return t
}

// Handler is the whole door: the checks, then MCP or OAuth. Nothing else is served.
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		status := s.serve(w, r)
		if status != 0 {
			s.opt.Logger.Info("mcp request refused", "status", status, "method", quietlog.Clip(r.Method, 20), "path", quietlog.Clip(r.URL.Path, 100))
		}
	})
}

// CheckHeader carries a self-check's nonce there and back (DECISIONS 199):
// the door echoes a nonce it issued, so Semper knows its own public address
// reached this very server.
const CheckHeader = "Semper-Check"

// NewCheck issues a nonce for one self-check, good for a minute.
func (s *Server) NewCheck() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	nonce := hex.EncodeToString(b)
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.opt.Now()
	for n, until := range s.checks {
		if now.After(until) {
			delete(s.checks, n)
		}
	}
	s.checks[nonce] = now.Add(time.Minute)
	return nonce
}

// echoCheck answers a self-check with its nonce, once.
func (s *Server) echoCheck(w http.ResponseWriter, r *http.Request) {
	got := r.Header.Get(CheckHeader)
	if got == "" {
		return
	}
	s.mu.Lock()
	until, ok := s.checks[got]
	if ok {
		delete(s.checks, got)
	}
	s.mu.Unlock()
	if ok && !s.opt.Now().After(until) {
		w.Header().Set(CheckHeader, got)
	}
}

// isOAuth reports whether a path is OAuth's: its metadata or its endpoints.
func isOAuth(path string) bool {
	return strings.HasPrefix(path, "/.well-known/oauth-protected-resource/") ||
		strings.HasPrefix(path, "/.well-known/oauth-authorization-server/") ||
		strings.HasPrefix(path, "/oauth/")
}

// serve answers one request and returns the status of a refusal, or 0.
func (s *Server) serve(w http.ResponseWriter, r *http.Request) int {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	refuse := func(status int, msg string) int {
		http.Error(w, msg, status)
		return status
	}
	slow := func(msg string) int {
		w.Header().Set("Retry-After", "10")
		return refuse(http.StatusTooManyRequests, msg)
	}
	const oneAddress = "Too many calls to Semper from one address. Try again in a minute."
	s.echoCheck(w, r)
	if isOAuth(r.URL.Path) {
		// Clients read an OAuth endpoint's refusal as JSON (RFC 6749 5.2).
		slow = func(msg string) int {
			w.Header().Set("Retry-After", "10")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "temporarily_unavailable", "error_description": msg})
			return http.StatusTooManyRequests
		}
		if h, ok := s.opt.OAuth.(Holder); ok {
			// A connection renewing its token, or a page the person has open:
			// never slowed for what strangers do.
			if key, ok := h.Holds(r); ok {
				if !s.conns.take(key) {
					return slow("Too many calls to Semper from this connection. Try again in a minute.")
				}
				s.opt.OAuth.ServeHTTP(w, r)
				return 0
			}
		}
		if !s.addressMayCall(r.RemoteAddr) {
			return slow(oneAddress)
		}
		if s.opt.OAuth == nil {
			return refuse(http.StatusNotFound, "not found")
		}
		b := s.oauthB
		if strings.HasPrefix(r.URL.Path, "/oauth/") && strings.HasSuffix(r.URL.Path, "/status") {
			b = s.pollB
		}
		if !b.take() {
			return slow("Too many calls to Semper. Try again in a minute.")
		}
		s.opt.OAuth.ServeHTTP(w, r)
		return 0
	}
	p, ok := connector.ByPath(r.URL.Path)
	var roster Roster
	if ok {
		roster = s.opt.Roster(p.ID)
	}
	// Who calls comes before how often (DECISIONS 309): a connection the
	// person allowed has its own allowance, and everyone else shares the
	// small ones. Credentials are 32 random bytes, so there is no guessing
	// one at any speed the door could answer.
	grant, live := "", false
	if roster != nil && r.Header.Get("Origin") == "" {
		grant, live = s.known(r, p)
	}
	// An agent whose token ran out must hear so, or it never renews it: its
	// 401 does not wait behind strangers either. It counts apart from the
	// connection's own calls: an old token is a weaker thing to hold.
	who := string(p.ID) + "/" + grant
	known := live
	if !live && roster != nil {
		if o, ok := s.opt.Tokens.(RanOut); ok && p.Auth == connector.AuthOAuth {
			if token, has := bearerToken(r); has {
				var g string
				g, known = o.RanOut(r.Context(), token, p.ID)
				who = "ran out/" + g
			}
		}
	}
	if !known && !s.addressMayCall(r.RemoteAddr) {
		return slow(oneAddress)
	}
	switch {
	case known && !s.conns.take(who):
		return slow("Too many calls to Semper from this connection. Try again in a minute.")
	case !known && !s.bucket.take():
		// Before anything is written down: a refusal costs a line in the
		// connection log, and a stranger can ask without end (DECISIONS 312).
		return slow("Too many calls to Semper. Try again in a minute.")
	case !ok:
		s.refusedAtDoor(p, false, connlog.WhyUnknownPath, unknownPathWords(r.URL.Path))
		return refuse(http.StatusNotFound, "This is not a platform's address in Semper. Copy the whole address from Semper's Settings, under Connections.")
	case roster == nil:
		s.refusedAtDoor(p, true, connlog.WhyPlatformOff, fmt.Sprintf("Refused a call: %s is off in Semper. Turn it on in Settings, Connections, for its agents to report.", p.Name))
		if p.Auth != connector.AuthOAuth {
			return refuse(http.StatusNotFound, "not found")
		}
		if s.opt.Knocked != nil && r.Method == http.MethodPost && r.Header.Get("Origin") == "" && strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			s.opt.Knocked(p.ID)
		}
		return refuse(http.StatusNotFound, p.Name+" is off in Semper. Turn it on in Semper's Settings, under Connections, then connect again.")
	case r.Header.Get("Origin") != "":
		// A web page, not an agent: browsers send Origin, MCP clients do not.
		return refuse(http.StatusForbidden, "Semper's MCP server does not take requests from web pages.")
	case r.Method != http.MethodPost:
		w.Header().Set("Allow", http.MethodPost)
		return refuse(http.StatusMethodNotAllowed, "POST only.")
	case !live && p.Auth == connector.AuthKey:
		w.Header().Set("WWW-Authenticate", `Bearer realm="semper"`)
		return refuse(http.StatusUnauthorized, "Semper needs its key: add the header Semper shows in Settings, Official mode.")
	case !live:
		token, has := bearerToken(r)
		s.tokenRefused(r.Context(), p, token)
		w.Header().Set("WWW-Authenticate", s.challenge(p, has))
		return refuse(http.StatusUnauthorized, "Semper needs you to connect this agent: add Semper's connector again, and approve it in Semper.")
	}
	if r.ContentLength > s.opt.Limits.BodyBytes {
		return refuse(http.StatusRequestEntityTooLarge, "That call is too large for Semper.")
	}
	r = r.Clone(r.Context())
	r.Header.Set(grantHeader, grant)
	r.Body = http.MaxBytesReader(w, r.Body, s.opt.Limits.BodyBytes)
	if p.Back == connector.BackEvents && s.opt.Events != nil {
		return s.serveWithEvents(w, r, p, grant)
	}
	if p.Watches {
		return s.serveWatch(w, r, p, grant)
	}
	s.handlers[p.ID].ServeHTTP(w, r)
	return 0
}

// bearerToken is a request's bearer token, and whether it carried one.
func bearerToken(r *http.Request) (string, bool) {
	return strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
}

// known reports whether a call to p carries a credential that is good now,
// and the connection it belongs to ("" for the installation's key).
func (s *Server) known(r *http.Request, p connector.Platform) (string, bool) {
	if p.Auth == connector.AuthKey {
		return "", keyMatches(r.Header.Get("Authorization"), s.opt.Key())
	}
	token, has := bearerToken(r)
	if !has || token == "" || s.opt.Tokens == nil {
		return "", false
	}
	return s.opt.Tokens.Check(r.Context(), token, p.ID)
}

// challenge is the 401's WWW-Authenticate for a platform that signs in with
// OAuth: where its protected resource metadata is (RFC 9728), and the scope.
func (s *Server) challenge(p connector.Platform, hadToken bool) string {
	base := s.opt.Public()
	if base == "" {
		return `Bearer realm="semper"`
	}
	v := fmt.Sprintf(`Bearer resource_metadata="%s", scope="%s"`, base+"/.well-known/oauth-protected-resource"+p.Path(), Scope)
	if hadToken {
		v += `, error="invalid_token"`
	}
	return v
}

// Scope is the one scope Semper's connector grants: the tools, and
// MCP Events for a platform that has them.
const Scope = "semper"

// Serve listens on ln until ctx ends.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	hs := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second,
		WriteTimeout: 60 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 16 << 10,
		ErrorLog: slog.NewLogLogger(s.opt.Logger.Handler(), slog.LevelDebug)}
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			hs.Shutdown(sctx)
		case <-done:
		}
	}()
	err := hs.Serve(ln)
	close(done)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// keyMatches compares a request's Authorization header with the key in
// constant time. Only "Bearer <key>" counts; an empty key matches nothing.
func keyMatches(header, key string) bool {
	got, ok := strings.CutPrefix(header, "Bearer ")
	if !ok || key == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(key)) == 1
}

// NewKey makes a new installation key: 32 random bytes.
func NewKey() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("make a key: %w", err)
	}
	return KeyPrefix + base64.RawURLEncoding.EncodeToString(b), nil
}

func newEntryID(kind string) string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%s_%013x%s", kind, time.Now().UnixMilli(), hex.EncodeToString(b))
}

// ---------- the tools ----------

// addsOnly says what every one of Semper's tools does, in the terms a client
// decides by when it asks the person before a call (DECISIONS 332): it adds
// to the person's own Semper, deletes nothing and reaches nothing else. MCP
// reads a tool that says nothing as one that may destroy. None says it only
// reads: a check-in is written down, and a pickup hands the answers over.
func addsOnly() *mcp.ToolAnnotations {
	no := false
	return &mcp.ToolAnnotations{DestructiveHint: &no, OpenWorldHint: &no}
}

// inputSchema is In's input schema as the platform's agents see it. Where
// the agent names itself, agent and chat say so (DECISIONS 284, 334). Grok
// Bot's agents are given a Semper id and have no chats: their tools keep the
// arguments they had.
func inputSchema[In any](w platformWords, first bool) any {
	s, err := jsonschema.For[In](nil)
	if err != nil { // the types are ours and fixed: a test lists every tool's schema
		return nil
	}
	drop := func(names ...string) {
		for _, name := range names {
			delete(s.Properties, name)
			s.PropertyOrder = slices.DeleteFunc(s.PropertyOrder, func(p string) bool { return p == name })
		}
	}
	if !w.local {
		drop("wait") // only a bot on this computer can hold a call open (DECISIONS 354)
	}
	if !w.ends {
		drop("expires_in")
	}
	if !w.selfNamed {
		drop("chat", "job", "asked")
		if _, report := any(*new(In)).(reportIn); report {
			drop("details") // an approval's stays: the person decides by it
		}
		return s
	}
	agent, chat := w.agentAgain, chatAgain
	if first {
		agent, chat = w.agentFirst, chatFirst
	}
	if a := s.Properties["agent"]; a != nil {
		a.Description = agent
	}
	if c := s.Properties["chat"]; c != nil {
		c.Description = chat
	}
	return s
}

type checkinIn struct {
	Agent    string `json:"agent" jsonschema:"your Semper id, exactly as your instructions give it, like blog"`
	RunTitle string `json:"run_title,omitempty" jsonschema:"a few words on what this run is for, like Daily post or Reply to Dana"`
	Chat     string `json:"chat,omitempty" jsonschema:"the conversation's chat id"`
	Job      string `json:"job,omitempty" jsonschema:"for scheduled or repeated work only: its name, the same every time, like Daily post. All its runs are one chat"`
	Asked    string `json:"asked,omitempty" jsonschema:"what the person asked you for in this conversation, in their words, up to 2000 characters. Leave it out when nobody asked, such as a scheduled run"`
}

type reportIn struct {
	Agent    string           `json:"agent" jsonschema:"your Semper id, exactly as your instructions give it"`
	Status   string           `json:"status" jsonschema:"done, failed, blocked or working"`
	Summary  string           `json:"summary" jsonschema:"one line, under 280 characters: what you did, what failed, or what you need"`
	Links    []normalize.Link `json:"links,omitempty" jsonschema:"what you made or changed in this run, each with its real https address and a short title"`
	Deadline string           `json:"deadline,omitempty" jsonschema:"the deadline id your instructions name, if any, like blog-daily"`
	InApp    bool             `json:"in_app,omitempty" jsonschema:"with blocked: true when you wait for the person in your own app, such as an approval card there"`
	Chat     string           `json:"chat,omitempty" jsonschema:"the conversation's chat id"`
	Details  string           `json:"details,omitempty" jsonschema:"what you did and what you found, as you would tell the person in your own app, up to 6000 characters. They read the run in Semper, so say enough to follow it"`
}

type askIn struct {
	Agent    string   `json:"agent" jsonschema:"your Semper id, exactly as your instructions give it"`
	Question string   `json:"question" jsonschema:"the question for the person, in one or two sentences"`
	Options  []string `json:"options,omitempty" jsonschema:"up to 10 short answers the person can pick; they can always write their own"`
	Urgency  string   `json:"urgency,omitempty" jsonschema:"low, normal or high"`
	InApp    bool     `json:"in_app,omitempty" jsonschema:"true when you also wait for the person in your own app, such as an approval card there"`
	Chat     string   `json:"chat,omitempty" jsonschema:"the conversation's chat id"`
	// ExpiresIn: the person's own programs only (DECISIONS 359).
	ExpiresIn int `json:"expires_in,omitempty" jsonschema:"seconds until you go on without an answer. The question then ends in Semper by itself. Leave it out to let it wait"`
}

type approvalIn struct {
	Agent   string `json:"agent" jsonschema:"your Semper id, exactly as your instructions give it"`
	Action  string `json:"action" jsonschema:"the one thing you want to do, in one line under 280 characters, with who or what it touches, like Send the March invoice to dana@example.com"`
	Details string `json:"details,omitempty" jsonschema:"what exactly you will do, in full, up to 6000 characters: the whole message and who gets it, the full command, every change. The person decides by this, and it comes back to you with their answer, so a later run can do exactly this"`
	Urgency string `json:"urgency,omitempty" jsonschema:"low, normal or high"`
	Chat    string `json:"chat,omitempty" jsonschema:"the conversation's chat id"`
	// ExpiresIn: the person's own programs only (DECISIONS 359).
	ExpiresIn int `json:"expires_in,omitempty" jsonschema:"seconds until it is too late to do it. The approval then ends in Semper by itself, with no yes. Leave it out to let it wait"`
}

type askOut struct {
	AskID string `json:"ask_id" jsonschema:"the id of your question: an answer names it"`
}

type takeBackIn struct {
	Agent string `json:"agent" jsonschema:"your Semper id, exactly as your instructions give it"`
	AskID string `json:"ask_id" jsonschema:"the id semper_ask or semper_ask_approval gave you"`
	// Chat is taken and not needed: agents give it in every call.
	Chat string `json:"chat,omitempty" jsonschema:"the conversation's chat id"`
}

type suggestIn struct {
	Agent string           `json:"agent" jsonschema:"your Semper id, exactly as your instructions give it"`
	Tasks []normalize.Task `json:"tasks" jsonschema:"1 to 5 tasks you could take on next, each a short title (up to 120 characters) and why (up to 280), as plain text"`
	Chat  string           `json:"chat,omitempty" jsonschema:"the conversation's chat id"`
}

type answersIn struct {
	Agent string `json:"agent" jsonschema:"your Semper id, exactly as your instructions give it"`
	Chat  string `json:"chat,omitempty" jsonschema:"the conversation's chat id"`
	// Wait: this computer's own bots only.
	Wait int `json:"wait,omitempty" jsonschema:"seconds to wait for an answer or a message when none is there yet, up to 50. Call again to wait longer"`
}

// Item is one answer or message handed over by semper_answers.
type Item struct {
	Kind  string `json:"kind" jsonschema:"answer, to something you asked, or message"`
	AskID string `json:"ask_id,omitempty" jsonschema:"for an answer: the ask_id you got when you asked"`
	// Decision and Details are an approval's (DECISIONS 408).
	Decision string `json:"decision,omitempty" jsonschema:"for an answer to semper_ask_approval: approved or denied. Without approved, do not do it"`
	Question string `json:"question,omitempty" jsonschema:"for an answer: your question, or the action you asked to do"`
	Details  string `json:"details,omitempty" jsonschema:"for an answer to semper_ask_approval: what exactly the person decided on"`
	Text     string `json:"text" jsonschema:"what the person wrote, or their decision in words"`
	SentAt   string `json:"sent_at" jsonschema:"when they wrote it, RFC 3339"`
}

type answersOut struct {
	Items []Item `json:"items"`
	// Elsewhere are the agent's other chats with something waiting.
	Elsewhere []elsewhere `json:"elsewhere,omitempty"`
}

// tools are the tools for one platform: every call records under the
// platform's provider.
type tools struct {
	s *Server
	p connector.Platform
	w platformWords
	// local is the door for this computer's own bots (DECISIONS 353), nil on
	// every platform's.
	local *Local
}

// agent checks an agent's Semper id, or the name it gave itself.
func (t *tools) agent(raw string) (string, Roster, error) {
	key, err := normalize.AgentKey(raw)
	if err != nil {
		if t.w.selfNamed {
			return "", nil, refuseFor(connlog.WhyAgent, provider.Words(SelfNameWords)) // read as written: one sentence
		}
		return "", nil, refuseFor(connlog.WhyAgent, err)
	}
	roster := t.s.opt.Roster(t.p.ID)
	if roster == nil {
		return "", nil, refuseFor(connlog.WhyPlatformOff, provider.Words("Semper's connector for "+t.p.Name+" is off. Ask the person to turn it on in Semper"))
	}
	if !roster.Knows(key) {
		if t.w.selfNamed {
			return "", nil, refuseFor(connlog.WhyAgent, provider.Words(fmt.Sprintf("Semper keeps at most %d agents on %s, and %s is not one of them. Use the name you checked in with before", grokofficial.MaxAgents, t.p.Name, key)))
		}
		return "", nil, refuseFor(connlog.WhyAgent, provider.Words(fmt.Sprintf("Semper keeps at most %d agents on %s, and %s is not one of them. Ask the person to check your Semper id", grokofficial.MaxAgents, t.p.Name, key)))
	}
	return key, roster, nil
}

// names is what knows whose name is whose, on a platform whose connections
// are of different makers or installations: nil elsewhere, where one maker's
// agents share them.
func (t *tools) names() Names { return t.s.namesOn(t.p) }

func (s *Server) namesOn(p connector.Platform) Names {
	if !p.AnyRedirect {
		return nil
	}
	n, _ := s.opt.Tokens.(Names)
	return n
}

// hold makes an agent's name its connection's, before a call is kept or
// anything that waits is handed over. Another live connection's is refused.
func (t *tools) hold(ctx context.Context, key string) error {
	names := t.names()
	if names == nil {
		return nil
	}
	grant, _ := ctx.Value(grantKey{}).(string)
	ok, err := names.TakeName(ctx, t.p.ID, grant, key)
	if err != nil {
		t.s.opt.Logger.Warn("could not check whose name it is", "platform", t.p.ID, "agent", key, "err", err)
		return refuseFor(connlog.WhyNotSaved, provider.Words("Semper could not save this. Try once more in a minute"))
	}
	if !ok {
		return refuseFor(connlog.WhyAgent, provider.Words(fmt.Sprintf("Another connection to Semper uses the name %s. If it was yours, the person must revoke the old connection in Semper: Settings, Connections, %s. If not, pick another name", key, t.p.Name)))
	}
	return nil
}

// record writes one call as one input: isNew says the call was the agent's
// first. A new agent joins the list before the write, so no look at the list
// in between says that it is gone.
func (t *tools) record(ctx context.Context, key string, roster Roster, c normalize.Call) (isNew bool, err error) {
	if err := t.hold(ctx, key); err != nil {
		return false, err
	}
	c.Agent, c.AtMS = key, t.s.opt.Now().UnixMilli()
	c.NoWords = noWords(ctx)
	raw, err := json.Marshal(c)
	if err != nil {
		return false, err
	}
	page := provider.Page{Entries: []provider.RawEntry{{Provider: t.p.ID, BotID: key, EntryID: c.ID, JSON: raw}}}
	isNew = roster.Saw(key)
	if err := t.s.opt.Recorder.RecordPage(ctx, t.p.ID, key, page); err != nil {
		if isNew {
			roster.Forget(key)
		}
		t.s.opt.Logger.Warn("could not record a call", "platform", t.p.ID, "tool", c.Kind, "agent", key, "err", err)
		return false, refuseFor(connlog.WhyNotSaved, provider.Words("Semper could not save this. Try once more in a minute"))
	}
	if isNew {
		t.s.opt.OnNewAgent(t.p.ID, key)
	}
	t.s.opt.Logger.Info("mcp call", "platform", t.p.ID, "tool", c.Kind, "agent", key)
	return isNew, nil
}

// lister is a roster that names its agents: every connector adapter.
type lister interface {
	ListBots(ctx context.Context) ([]provider.Bot, error)
}

// maxNamed is how many other agents a new name hears of.
const maxNamed = 10

// newName is what a check-in under a name Semper had not seen adds, on a
// platform where the agent names itself (DECISIONS 284). A new name is a new
// agent: Semper never guesses that two names are one agent, and keeps both.
// It names the platform's other agents, so one that renamed itself by
// mistake can go back at once.
func (t *tools) newName(ctx context.Context, key string, roster Roster) string {
	var others []string
	if l, ok := roster.(lister); ok {
		if bots, err := l.ListBots(ctx); err == nil {
			names := t.names()
			grant, _ := ctx.Value(grantKey{}).(string)
			for _, b := range bots {
				if b.ID == key {
					continue
				}
				if names != nil { // another connection's name is not this one's to go back to
					if taken, err := names.NameTaken(ctx, t.p.ID, grant, b.ID); err != nil || taken {
						continue
					}
				}
				others = append(others, b.ID)
			}
		}
	}
	if len(others) == 0 {
		return fmt.Sprintf(", a new agent in Semper. Use %s every run.", key)
	}
	names, them := others[0], "that is you"
	switch n := len(others); {
	case n > maxNamed:
		names, them = fmt.Sprintf("%s and %d more", strings.Join(others[:maxNamed], ", "), n-maxNamed), "one of them is you"
	case n > 1:
		names, them = strings.Join(others[:n-1], ", ")+" and "+others[n-1], "one of them is you"
	}
	return fmt.Sprintf(", a new agent in Semper. Semper also knows %s on %s: if %s, call semper_checkin again with that name now, and use it every run. If not, use %s every run.",
		names, t.p.Name, them, key)
}

func text(format string, args ...any) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf(format, args...)}}}
}

func tooLong(s string, max int) bool { return utf8.RuneCountInString(strings.TrimSpace(s)) > max }

func (t *tools) checkin(ctx context.Context, _ *mcp.CallToolRequest, in checkinIn) (*mcp.CallToolResult, any, error) {
	key, roster, err := t.agent(in.Agent)
	if err != nil {
		return nil, nil, err
	}
	if tooLong(in.RunTitle, normalize.MaxRunTitle) {
		return nil, nil, fmt.Errorf("run_title is longer than %d characters: say it in a few words", normalize.MaxRunTitle)
	}
	c := normalize.Call{Kind: normalize.KindCheckIn, ID: t.s.opt.NewID("chk"), RunTitle: in.RunTitle}
	about, err := t.startChat(ctx, key, in, &c)
	if err != nil {
		return nil, nil, err
	}
	isNew, err := t.record(ctx, key, roster, c)
	if err != nil {
		return nil, nil, err
	}
	who := "Checked in as " + key + "."
	if isNew && t.w.selfNamed {
		who = "Checked in as " + key + t.newName(ctx, key, roster)
	}
	mine, others, counted := t.waiting(ctx, key, c.Chat)
	waits := "Nothing waits for you. Call semper_report when this run ends."
	switch {
	case !counted:
		// The check-in is saved. The writer can still hand messages over.
		waits = "Semper could not count your messages. Call semper_answers now, before you start."
	case mine == 1:
		waits = "1 answer or message waits for you: call semper_answers now, before you start."
	case mine > 1:
		waits = fmt.Sprintf("%d answers or messages wait for you: call semper_answers now, before you start.", mine)
	case len(others) > 0:
		waits = "Call semper_report when this run ends."
	}
	var out any
	if c.Chat != "" {
		out = checkinOut{Chat: c.Chat, Elsewhere: others}
	}
	return text("%s%s %s%s", who, about, waits, elsewhereWords(others)), out, nil
}

// checkReport says what is wrong with a report, for whoever made it.
func checkReport(in reportIn) error {
	statuses := []string{normalize.StatusDone, normalize.StatusFailed, normalize.StatusBlocked, normalize.StatusWorking}
	switch {
	case !slices.Contains(statuses, in.Status):
		return errors.New("status must be one of done, failed, blocked or working")
	case strings.TrimSpace(in.Summary) == "":
		return errors.New("summary is empty: say in one line what you did")
	case tooLong(in.Summary, normalize.MaxSummary):
		return fmt.Errorf("summary is longer than %d characters: say it in one line", normalize.MaxSummary)
	case len(in.Links) > normalize.MaxLinks:
		return fmt.Errorf("at most %d links: keep the ones you made or changed", normalize.MaxLinks)
	case in.Deadline != "" && !normalize.DeadlineID(in.Deadline):
		return errors.New("deadline must be the id your instructions name: lowercase letters, digits and -, like blog-daily")
	}
	if tooLong(in.Details, normalize.MaxDetails) {
		return fmt.Errorf("details is longer than %d characters: keep what the person needs to follow the run", normalize.MaxDetails)
	}
	for i, l := range in.Links {
		if _, ok := normalize.CleanURL(l.URL); !ok {
			return fmt.Errorf("link %d: give its real http or https address", i+1)
		}
		if tooLong(l.Title, normalize.MaxTitle) {
			return fmt.Errorf("link %d: the title is longer than %d characters", i+1, normalize.MaxTitle)
		}
	}
	return nil
}

func (t *tools) report(ctx context.Context, _ *mcp.CallToolRequest, in reportIn) (*mcp.CallToolResult, any, error) {
	key, roster, err := t.agent(in.Agent)
	if err != nil {
		return nil, nil, err
	}
	if err := checkReport(in); err != nil {
		return nil, nil, err
	}
	chat, other, err := t.chatOf(ctx, key, in.Chat)
	if err != nil {
		return nil, nil, err
	}
	c := normalize.Call{Kind: normalize.KindReport, ID: t.s.opt.NewID("rep"), Chat: chat, Status: in.Status, Summary: in.Summary, Details: in.Details,
		Links: in.Links, Deadline: in.Deadline, InApp: in.InApp}
	if _, err := t.record(ctx, key, roster, c); err != nil {
		return nil, nil, err
	}
	if in.Status == normalize.StatusWorking {
		return text("Noted. The person sees this in Semper. Call semper_report again when the run ends.%s", other), nil, nil
	}
	return text("Reported. The person sees this in Semper.%s", other), nil, nil
}

func (t *tools) ask(ctx context.Context, _ *mcp.CallToolRequest, in askIn) (*mcp.CallToolResult, askOut, error) {
	key, roster, err := t.agent(in.Agent)
	if err != nil {
		return nil, askOut{}, err
	}
	switch {
	case strings.TrimSpace(in.Question) == "":
		return nil, askOut{}, errors.New("question is empty: ask in one or two sentences")
	case tooLong(in.Question, normalize.MaxQuestion):
		return nil, askOut{}, fmt.Errorf("question is longer than %d characters: ask in one or two sentences", normalize.MaxQuestion)
	case len(in.Options) > normalize.MaxOptions:
		return nil, askOut{}, fmt.Errorf("at most %d options", normalize.MaxOptions)
	case in.Urgency != "" && !slices.Contains(normalize.Urgencies, in.Urgency):
		return nil, askOut{}, errors.New("urgency must be low, normal or high")
	}
	for i, o := range in.Options {
		if strings.TrimSpace(o) == "" || tooLong(o, normalize.MaxOption) {
			return nil, askOut{}, fmt.Errorf("option %d must be 1 to %d characters", i+1, normalize.MaxOption)
		}
	}
	chat, other, err := t.chatOf(ctx, key, in.Chat)
	if err != nil {
		return nil, askOut{}, err
	}
	id := t.s.opt.NewID("ask")
	c := normalize.Call{Kind: normalize.KindAsk, ID: id, Chat: chat, Question: in.Question, Options: in.Options, Urgency: in.Urgency, InApp: in.InApp,
		ExpiresMS: t.ends(in.ExpiresIn)}
	if _, err := t.record(ctx, key, roster, c); err != nil {
		return nil, askOut{}, err
	}
	return text("Asked. Your ask_id is %s.%s %s%s", id, t.dontWait(), t.w.askDone, other),
		askOut{AskID: id}, nil
}

// ends is when a question that ends by itself after some seconds does, or 0.
func (t *tools) ends(seconds int) int64 {
	if seconds <= 0 {
		return 0
	}
	return t.s.opt.Now().Add(time.Duration(min(seconds, maxExpiresIn)) * time.Second).UnixMilli()
}

func (t *tools) dontWait() string {
	if t.w.local {
		return ""
	}
	return " Do not wait for the answer: end this run or go on with other work."
}

// approvalID starts the id of every approval, and of nothing else.
const approvalID = "apr"

// askApproval asks for a yes before the agent does one thing (DECISIONS 408).
// The person decides by what they read, so what they could not read whole, or
// not see, is refused before it is asked.
func (t *tools) askApproval(ctx context.Context, _ *mcp.CallToolRequest, in approvalIn) (*mcp.CallToolResult, askOut, error) {
	key, roster, err := t.agent(in.Agent)
	if err != nil {
		return nil, askOut{}, err
	}
	lines := strings.NewReplacer("\r\n", "\n")
	action, details := lines.Replace(in.Action), lines.Replace(in.Details)
	switch {
	case strings.TrimSpace(action) == "":
		return nil, askOut{}, errors.New("action is empty: say in one line what you want to do")
	case tooLong(action, normalize.MaxAction):
		return nil, askOut{}, fmt.Errorf("action is longer than %d characters: say it in one line, and the rest in details", normalize.MaxAction)
	case tooLong(details, normalize.MaxDetails):
		return nil, askOut{}, fmt.Errorf("details is longer than %d characters: the person must be able to read all of it, so ask for less at once", normalize.MaxDetails)
	case fact.Hidden(action) || fact.Hidden(details):
		return nil, askOut{}, errors.New("this holds characters nobody can see, so the person could not tell what they approve: write it again without them")
	case in.Urgency != "" && !slices.Contains(normalize.Urgencies, in.Urgency):
		return nil, askOut{}, errors.New("urgency must be low, normal or high")
	}
	chat, other, err := t.chatOf(ctx, key, in.Chat)
	if err != nil {
		return nil, askOut{}, err
	}
	id := t.s.opt.NewID(approvalID)
	c := normalize.Call{Kind: normalize.KindApproval, ID: id, Chat: chat, Action: action, Details: details, Urgency: in.Urgency, ExpiresMS: t.ends(in.ExpiresIn)}
	if _, err := t.record(ctx, key, roster, c); err != nil {
		return nil, askOut{}, err
	}
	return text("Asked. Your ask_id is %s. Do not do it yet: only an answer to %s with decision approved lets you.%s %s%s", id, id, t.dontWait(), t.w.askDone, other),
		askOut{AskID: id}, nil
}

// takeBack ends a question of the agent's own that needs no answer any more.
func (t *tools) takeBack(ctx context.Context, _ *mcp.CallToolRequest, in takeBackIn) (*mcp.CallToolResult, any, error) {
	key, _, err := t.agent(in.Agent)
	if err != nil {
		return nil, nil, err
	}
	if err := t.hold(ctx, key); err != nil {
		return nil, nil, err
	}
	id := strings.TrimSpace(in.AskID)
	q, ok, err := t.s.question(ctx, t.p.ID, key, id)
	switch {
	case err != nil:
		return nil, nil, refuseFor(connlog.WhyNotSaved, provider.Words("Semper could not read this question. Try once more in a minute"))
	case !ok:
		return nil, nil, provider.Words(fmt.Sprintf("Semper has no question %q of yours. Give the ask_id semper_ask gave you", fact.Sanitize(id)))
	case !q.Open && q.Why == "" && !q.Answered:
		return text("The question is over already. If the person answered it, semper_answers has the answer."), nil, nil
	case !q.Open:
		return text("The question is over already."), nil, nil
	}
	if err := t.s.takeBack(ctx, t.p.ID, key, q); err != nil {
		return nil, nil, refuseFor(connlog.WhyNotSaved, provider.Words("Semper could not save this. Try once more in a minute"))
	}
	t.s.opt.Logger.Info("mcp call", "platform", t.p.ID, "tool", "take_back", "agent", key)
	return text("Taken back. The question is out of the person's inbox."), nil, nil
}

// question reads a question an agent asked. What goes wrong is in the log.
func (s *Server) question(ctx context.Context, p provider.ID, agent, ask string) (q Question, ok bool, err error) {
	if s.opt.Question == nil || ask == "" {
		return q, false, nil
	}
	if q, ok, err = s.opt.Question(ctx, p, agent, ask); err != nil {
		s.opt.Logger.Warn("could not read a question", "platform", p, "agent", agent, "err", err)
	}
	return q, ok, err
}

// takeBack closes a question: the program that asked stopped waiting. The
// same entry, closed, so nothing of it is lost.
func (s *Server) takeBack(ctx context.Context, p provider.ID, agent string, q Question) error {
	c := q.Call
	c.Agent, c.Closed, c.AtMS = agent, true, s.opt.Now().UnixMilli()
	raw, err := json.Marshal(c)
	if err == nil {
		err = s.opt.Recorder.RecordPage(ctx, p, agent, provider.Page{Entries: []provider.RawEntry{{Provider: p, BotID: agent, EntryID: c.ID, JSON: raw}}})
	}
	if err != nil {
		s.opt.Logger.Warn("could not take a question back", "platform", p, "agent", agent, "err", err)
	}
	return err
}

func (t *tools) suggest(ctx context.Context, _ *mcp.CallToolRequest, in suggestIn) (*mcp.CallToolResult, any, error) {
	key, roster, err := t.agent(in.Agent)
	if err != nil {
		return nil, nil, err
	}
	if len(in.Tasks) == 0 || len(in.Tasks) > normalize.MaxTasks {
		return nil, nil, fmt.Errorf("give 1 to %d tasks: the few you would take on first", normalize.MaxTasks)
	}
	for i, task := range in.Tasks {
		switch {
		case strings.TrimSpace(task.Title) == "":
			return nil, nil, fmt.Errorf("task %d: the title is empty: say what the task is in a few words", i+1)
		case tooLong(task.Title, suggest.MaxTitle):
			return nil, nil, fmt.Errorf("task %d: the title is longer than %d characters", i+1, suggest.MaxTitle)
		case tooLong(task.Why, suggest.MaxWhy):
			return nil, nil, fmt.Errorf("task %d: why is longer than %d characters: say it in one or two sentences", i+1, suggest.MaxWhy)
		case tooLong(task.For, suggest.MaxFor):
			return nil, nil, fmt.Errorf("task %d: for is longer than %d characters: give only the other agent's name", i+1, suggest.MaxFor)
		}
	}
	chat, other, err := t.chatOf(ctx, key, in.Chat)
	if err != nil {
		return nil, nil, err
	}
	c := normalize.Call{Kind: normalize.KindSuggest, ID: t.s.opt.NewID("sug"), Chat: chat, Tasks: in.Tasks}
	if _, err := t.record(ctx, key, roster, c); err != nil {
		return nil, nil, err
	}
	word := "tasks"
	if len(in.Tasks) == 1 {
		word = "task"
	}
	// The same words whether Semper knows the other agent or not: a call never
	// says which agents the person has (DECISIONS 307).
	handed := ""
	if slices.ContainsFunc(in.Tasks, func(t normalize.Task) bool { return strings.TrimSpace(t.For) != "" }) {
		handed = " A task for another agent waits for the person too: they send it, or not."
	}
	return text("Added %d %s to Suggested in Semper. Never start one on your own: when the person starts one, it comes to you as a message.%s%s",
		len(in.Tasks), word, handed, other), nil, nil
}

func (t *tools) answers(ctx context.Context, _ *mcp.CallToolRequest, in answersIn) (*mcp.CallToolResult, answersOut, error) {
	key, roster, err := t.agent(in.Agent)
	if err != nil {
		return nil, answersOut{}, err
	}
	if err := t.hold(ctx, key); err != nil {
		return nil, answersOut{}, err
	}
	chat, _, err := t.chatOf(ctx, key, in.Chat)
	if err != nil {
		return nil, answersOut{}, err
	}
	held, err := t.local.wait(ctx, key, in.Wait, func(ctx context.Context) ([]engine.MessageRow, error) {
		return t.s.pickUp(ctx, t.p.ID, key, engine.Taker{Chat: chat, NoWords: noWords(ctx)})
	})
	if err != nil {
		t.s.opt.Logger.Warn("could not hand answers over", "platform", t.p.ID, "agent", key, "err", err)
		return nil, answersOut{}, refuseFor(connlog.WhyNotSaved, provider.Words("Semper could not read what waits for you. Try once more in a minute"))
	}
	if roster.Saw(key) {
		t.s.opt.OnNewAgent(t.p.ID, key)
	}
	t.s.opt.OnPickup(t.p.ID, key)
	_, others, counted := t.waiting(ctx, key, chat)
	out := answersOut{Items: []Item{}, Elsewhere: others}
	var lines []string
	for _, m := range held {
		it := t.item(ctx, key, m)
		out.Items = append(out.Items, it)
		lines = append(lines, it.line())
	}
	t.s.opt.Logger.Info("mcp call", "platform", t.p.ID, "tool", "answers", "agent", key, "handed", len(held))
	if len(held) == 0 {
		nothing := "Nothing waits for you."
		if len(others) > 0 || (!counted && t.w.selfNamed) {
			nothing = "Nothing waits for you here."
		}
		return text("%s%s", nothing, elsewhereWords(others)), out, nil
	}
	return text("From the person, through Semper, oldest first. They are yours now: Semper will not send them again.\n%s%s",
		strings.Join(lines, "\n"), elsewhereWords(others)), out, nil
}

// item is one thing the person sent, as the agent gets it.
func (t *tools) item(ctx context.Context, key string, m engine.MessageRow) Item {
	it := Item{Kind: "message", Text: m.Text, SentAt: m.At.UTC().Format(time.RFC3339)}
	if m.ReplyToID == "" {
		return it
	}
	it.Kind, it.AskID = "answer", m.ReplyToID
	if !strings.HasPrefix(m.ReplyToID, approvalID+"_") {
		if q, ok := t.s.opt.Message(ctx, t.p.ID, key, m.ReplyToID); ok {
			it.Question = q
		}
		return it
	}
	q, ok, err := t.s.question(ctx, t.p.ID, key, m.ReplyToID)
	if err != nil || !ok {
		it.Text = "Semper could not read what this answer is for, so it is not a yes. Do not do it. If it still matters, call semper_ask_approval again."
		return it
	}
	it.Decision, it.Text = q.Decision, q.said(m.Text)
	it.Question, it.Details, _ = q.Call.Approval()
	return it
}

// line is an item for a client that hands its model only the text.
func (it Item) line() string {
	switch {
	case it.Kind != "answer":
		return "Message: " + fact.Sanitize(it.Text)
	case it.Decision == "":
		return fmt.Sprintf("Answer to %s (%q): %s", it.AskID, it.Question, fact.Sanitize(it.Text))
	}
	return fmt.Sprintf("Answer to %s, decision %s: %s", it.AskID, it.Decision, fact.Sanitize(it.Text)) + it.DetailLines()
}

// DetailLines is what exactly an approval was for, for whoever reads only the
// text: empty for anything else. Each line is a quote. An agent can put
// somebody else's words there, such as a whole email, and no line of them may
// read as Semper's.
func (it Item) DetailLines() string {
	if it.Details == "" {
		return ""
	}
	return "\nDetails:\n> " + strings.ReplaceAll(it.Details, "\n", "\n> ")
}

// pickUp hands what waits for an agent over, once, and writes down that it did.
func (s *Server) pickUp(ctx context.Context, p provider.ID, key string, t engine.Taker) ([]engine.MessageRow, error) {
	id := s.opt.NewID("ans")
	return s.opt.Recorder.PickUp(ctx, p, key, t, func(held []engine.MessageRow) (provider.RawEntry, bool) {
		ids := make([]string, len(held))
		for i, m := range held {
			ids[i] = m.EntryID
		}
		raw, err := json.Marshal(normalize.Call{Kind: normalize.KindAnswers, ID: id, Agent: key, Chat: t.Chat, AtMS: s.opt.Now().UnixMilli(), Delivered: ids, NoWords: t.NoWords})
		return provider.RawEntry{Provider: p, BotID: key, EntryID: id, JSON: raw}, err == nil
	})
}

// addressMayCall reports whether a request from addr (host:port) may go on.
// Loopback is this computer (Funnel and tailscale serve hand every request
// over from 127.0.0.1), so it is not counted here: the door's bucket covers it.
func (s *Server) addressMayCall(addr string) bool {
	ap, err := netip.ParseAddrPort(addr)
	if err != nil {
		return true // not a network address: a test's or an in-process caller's
	}
	ip := ap.Addr().Unmap()
	return ip.IsLoopback() || s.perIP.take(ip)
}

// ---------- a small rate limit ----------

// buckets keeps a bucket for each key: a public address, or a connection.
type buckets[K comparable] struct {
	perMinute, burst int
	now              func() time.Time

	mu sync.Mutex
	m  map[K]*bucket
}

func newBuckets[K comparable](perMinute, burst int, now func() time.Time) *buckets[K] {
	return &buckets[K]{perMinute: perMinute, burst: burst, now: now, m: map[K]*bucket{}}
}

// take reports whether k may go on.
func (p *buckets[K]) take(k K) bool {
	p.mu.Lock()
	b := p.m[k]
	if b == nil {
		if len(p.m) >= 10_000 { // forget full buckets first, then everyone
			for k, v := range p.m {
				if v.full() {
					delete(p.m, k)
				}
			}
			if len(p.m) >= 10_000 {
				clear(p.m)
			}
		}
		b = newBucket(p.perMinute, p.burst, p.now)
		p.m[k] = b
	}
	p.mu.Unlock()
	return b.take()
}

// bucket is a token bucket.
type bucket struct {
	mu     sync.Mutex
	tokens float64
	burst  float64
	rate   float64 // tokens a second
	last   time.Time
	now    func() time.Time
}

func newBucket(perMinute, burst int, now func() time.Time) *bucket {
	return &bucket{tokens: float64(burst), burst: float64(burst), rate: float64(perMinute) / 60, now: now}
}

// full reports whether the bucket has refilled: its address is quiet.
func (b *bucket) full() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.last.IsZero() || b.tokens+b.now().Sub(b.last).Seconds()*b.rate >= b.burst
}

func (b *bucket) take() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	if !b.last.IsZero() {
		b.tokens = min(b.burst, b.tokens+now.Sub(b.last).Seconds()*b.rate)
	}
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}
