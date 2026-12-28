// Package connmock is a fake remote MCP server on loopback, for the tests of
// Semper bots' connectors, the demo and the lab. It is a made-up issue
// tracker called Tracker: two tools that read, two that change something, and
// a small fixed set of issues. It is made with the same SDK a real server
// would use, and it never calls anything.
//
// It has three doors: open, a token, or a sign-in with its own small
// authorization server (metadata, registration, PKCE, refresh, and a consent
// page that approves at once).
package connmock

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Mode is how the fake asks who calls.
type Mode int

const (
	Open   Mode = iota // anyone may call
	Token              // a bearer token: FakeToken
	SignIn             // OAuth, as the MCP spec has it
)

// FakeToken is the token Mode Token takes. It is not a secret.
const FakeToken = "tracker-fake-token-0001"

// Path is where the fake's MCP endpoint is.
const Path = "/mcp"

// Options configures a fake.
type Options struct {
	Mode Mode
	// Addr is the loopback address to listen on; default a free port.
	Addr string
	// AuthAddr is the authorization server's; default a free port.
	AuthAddr string
	// Stateless serves the newer, sessionless protocol. Otherwise a session.
	Stateless bool
	// PageSize is how many tools one page lists; default all.
	PageSize int
	// TokenLife is how long an access token lasts; default an hour.
	TokenLife time.Duration
	// NoRefresh gives no refresh token.
	NoRefresh bool
	// ClientSecret gives a client that registers a secret.
	ClientSecret bool
	// Metadata is put over the authorization server's metadata.
	Metadata map[string]any
	// Iss is what the consent page says as the issuer, in place of its own.
	Iss string
}

// Call is one tool call that ran.
type Call struct {
	Tool  string
	Input json.RawMessage // exactly as it came
}

// Request is one HTTP request the fake got, at either of its two servers.
type Request struct {
	Auth          bool // at the authorization server
	Method, Path  string
	Authorization string
	RPC           string // the MCP method, on a POST to the MCP endpoint
	Body          string
}

// Issue is one of Tracker's issues.
type Issue struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Status   string `json:"status"`
	Assignee string `json:"assignee"`
	Updated  string `json:"updated"`
	Body     string `json:"body"`
}

// issues is the fixed set every fake starts with.
var issues = []Issue{
	{"TRK-101", "Export stops at 500 rows", "open", "Mara Lind", "2026-12-21", "A long list exports only its first 500 rows, with no warning."},
	{"TRK-104", "Sign-up email arrives twice", "open", "Joao Prates", "2026-12-23", "Two people wrote in. Both signed up on a phone."},
	{"TRK-108", "Search ignores accents", "in progress", "Mara Lind", "2026-12-24", "Searching for \"cafe\" does not find \"café\"."},
	{"TRK-112", "Dark theme: chart labels are too faint", "open", "", "2026-12-26", "The axis labels need more contrast."},
	{"TRK-097", "Old invoices show the wrong year", "closed", "Tess Okoro", "2026-12-18", "Fixed in the December release."},
}

// Server is the fake.
type Server struct {
	o    Options
	web  *httptest.Server // the MCP endpoint
	auth *httptest.Server // the authorization server; nil unless Mode is SignIn
	mcp  http.Handler

	mu       sync.Mutex
	issues   []Issue
	calls    []Call
	requests []Request
	status   int           // the next call is refused with this status, unrun
	drop     bool          // the next call runs, then its connection is cut
	slow     time.Duration // every call waits this long before it runs
	redirect string        // every request is sent there
	big      int           // every answer has this many characters more
	as       authState
}

// New starts a fake on loopback.
func New(o Options) (*Server, error) {
	if o.TokenLife <= 0 {
		o.TokenLife = time.Hour
	}
	s := &Server{o: o, issues: slices.Clone(issues), as: newAuthState()}
	tools := s.tools()
	s.mcp = mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return tools }, &mcp.StreamableHTTPOptions{Stateless: o.Stateless})
	mux := http.NewServeMux()
	mux.HandleFunc(Path, s.serve)
	mux.HandleFunc("GET /.well-known/oauth-protected-resource"+Path, s.resource)
	var err error
	if s.web, err = listen(o.Addr, s.kept(false, mux)); err != nil {
		return nil, err
	}
	if o.Mode == SignIn {
		if s.auth, err = listen(o.AuthAddr, s.kept(true, s.authMux())); err != nil {
			s.web.Close()
			return nil, err
		}
	}
	return s, nil
}

func listen(addr string, h http.Handler) (*httptest.Server, error) {
	srv := httptest.NewUnstartedServer(h)
	if addr != "" {
		host, _, err := net.SplitHostPort(addr)
		if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() {
			srv.Listener.Close()
			return nil, fmt.Errorf("the fake listens only on this computer, not on %q", addr)
		}
		l, err := net.Listen("tcp", addr)
		if err != nil {
			srv.Listener.Close()
			return nil, fmt.Errorf("start the fake: %w", err)
		}
		srv.Listener.Close()
		srv.Listener = l
	}
	srv.Start()
	return srv, nil
}

// Close stops the fake.
func (s *Server) Close() {
	for _, srv := range []*httptest.Server{s.web, s.auth} {
		if srv != nil {
			srv.CloseClientConnections()
			srv.Close()
		}
	}
}

// URL is the MCP endpoint, as a person would add it.
func (s *Server) URL() string { return s.web.URL + Path }

// AuthURL is the authorization server; empty unless Mode is SignIn.
func (s *Server) AuthURL() string {
	if s.auth == nil {
		return ""
	}
	return s.auth.URL
}

// ---------- what it saw ----------

// Calls are the tool calls that ran, in order.
func (s *Server) Calls() []Call {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.calls)
}

// Requests are the HTTP requests both servers got, in order.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.requests)
}

// Count is how many times an MCP method was asked for, such as "tools/call".
func (s *Server) Count(rpc string) int {
	n := 0
	for _, r := range s.Requests() {
		if r.RPC == rpc {
			n++
		}
	}
	return n
}

// Issues are Tracker's issues now.
func (s *Server) Issues() []Issue {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.issues)
}

// ---------- switches ----------

// RefuseNext answers the next tool call with an HTTP status and does not run it.
func (s *Server) RefuseNext(status int) { s.set(func() { s.status = status }) }

// DropNext runs the next tool call, then cuts the connection before it answers.
func (s *Server) DropNext() { s.set(func() { s.drop = true }) }

// Slow makes every tool call wait before it runs; 0 ends it.
func (s *Server) Slow(d time.Duration) { s.set(func() { s.slow = d }) }

// Redirect answers every MCP request with a redirect to a URL; "" ends it.
func (s *Server) Redirect(to string) { s.set(func() { s.redirect = to }) }

// Big adds n characters to every answer; 0 ends it.
func (s *Server) Big(n int) { s.set(func() { s.big = n }) }

func (s *Server) set(f func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f()
}

// ---------- the MCP endpoint ----------

// kept writes down every request before h answers it.
func (s *Server) kept(auth bool, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		if err != nil {
			http.Error(w, "too large", http.StatusRequestEntityTooLarge)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		req := Request{Auth: auth, Method: r.Method, Path: r.URL.Path, Authorization: r.Header.Get("Authorization"), Body: string(body)}
		if !auth && r.URL.Path == Path {
			req.RPC = rpcMethod(body)
		}
		s.set(func() { s.requests = append(s.requests, req) })
		h.ServeHTTP(w, r)
	})
}

func rpcMethod(body []byte) string {
	var m struct {
		Method string `json:"method"`
	}
	_ = json.Unmarshal(body, &m)
	return m.Method
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	redirect := s.redirect
	s.mu.Unlock()
	if redirect != "" {
		http.Redirect(w, r, redirect, http.StatusTemporaryRedirect)
		return
	}
	if !s.allowed(r) {
		challenge := `Bearer error="invalid_token"`
		if s.o.Mode == SignIn {
			challenge += `, resource_metadata="` + s.web.URL + "/.well-known/oauth-protected-resource" + Path + `"`
		}
		w.Header().Set("WWW-Authenticate", challenge)
		http.Error(w, "sign in first", http.StatusUnauthorized)
		return
	}
	body, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(body))
	if rpcMethod(body) != "tools/call" {
		s.mcp.ServeHTTP(w, r)
		return
	}
	s.mu.Lock()
	status, drop, slow := s.status, s.drop, s.slow
	s.status, s.drop = 0, false
	s.mu.Unlock()
	if status != 0 {
		http.Error(w, http.StatusText(status), status)
		return
	}
	if slow > 0 {
		select {
		case <-time.After(slow):
		case <-r.Context().Done():
			return
		}
	}
	if drop {
		s.mcp.ServeHTTP(&silent{h: http.Header{}}, r)
		panic(http.ErrAbortHandler) // cut the connection: the call ran, nobody hears how it went
	}
	s.mcp.ServeHTTP(w, r)
}

// silent swallows an answer.
type silent struct{ h http.Header }

func (s *silent) Header() http.Header         { return s.h }
func (s *silent) Write(b []byte) (int, error) { return len(b), nil }
func (s *silent) WriteHeader(int)             {}
func (s *silent) Flush()                      {}

func (s *Server) allowed(r *http.Request) bool {
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	switch s.o.Mode {
	case Token:
		return token == FakeToken
	case SignIn:
		return s.validAccess(token)
	}
	return true
}

// ---------- the tools ----------

const (
	schemaList   = `{"type":"object","properties":{"status":{"type":"string","enum":["open","in progress","closed"],"description":"Only issues in this state"},"assignee":{"type":"string","description":"Only this person's issues"}},"additionalProperties":false}`
	schemaGet    = `{"type":"object","properties":{"id":{"type":"string","description":"The issue, such as TRK-101"}},"required":["id"],"additionalProperties":false}`
	schemaCreate = `{"type":"object","properties":{"title":{"type":"string"},"body":{"type":"string"},"assignee":{"type":"string"}},"required":["title"],"additionalProperties":false}`
	schemaClose  = `{"type":"object","properties":{"id":{"type":"string","description":"The issue, such as TRK-101"},"reason":{"type":"string"}},"required":["id"],"additionalProperties":false}`
)

func (s *Server) tools() *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{Name: "tracker", Title: "Tracker", Version: "1.0.0"}, &mcp.ServerOptions{PageSize: s.o.PageSize})
	add := func(name, title, desc, schema string, reads bool, run func(args) (string, error)) {
		t := &mcp.Tool{Name: name, Title: title, Description: desc, InputSchema: json.RawMessage(schema)}
		if reads {
			t.Annotations = &mcp.ToolAnnotations{ReadOnlyHint: true}
		}
		srv.AddTool(t, func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			var a args
			if err := json.Unmarshal(req.Params.Arguments, &a); err != nil {
				return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "the input is not an object of text fields"}
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			text, err := run(a)
			if bad := (*jsonrpc.Error)(nil); errors.As(err, &bad) {
				return nil, bad // refused before it ran
			}
			s.calls = append(s.calls, Call{Tool: name, Input: slices.Clone(req.Params.Arguments)})
			if err != nil {
				return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}}, nil
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text + strings.Repeat("x", s.big)}}}, nil
		})
	}
	add("list_issues", "List issues", "List Tracker issues, newest change first.", schemaList, true, s.list)
	add("get_issue", "Read an issue", "Read one Tracker issue in full.", schemaGet, true, s.get)
	add("create_issue", "Create an issue", "Create a Tracker issue.", schemaCreate, false, s.create)
	add("close_issue", "Close an issue", "Close a Tracker issue.", schemaClose, false, s.close)
	return srv
}

type args struct{ ID, Title, Body, Status, Assignee, Reason string }

func needs(field string) error {
	return &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "missing " + field}
}

// The four tools run with s.mu held.

func (s *Server) list(a args) (string, error) {
	out := []Issue{}
	for _, i := range s.issues {
		if (a.Status == "" || a.Status == i.Status) && (a.Assignee == "" || a.Assignee == i.Assignee) {
			i.Body = ""
			out = append(out, i)
		}
	}
	slices.SortStableFunc(out, func(a, b Issue) int { return strings.Compare(b.Updated, a.Updated) })
	return pretty(out)
}

func (s *Server) get(a args) (string, error) {
	if a.ID == "" {
		return "", needs("id")
	}
	i, err := s.find(a.ID)
	if err != nil {
		return "", err
	}
	return pretty(s.issues[i])
}

func (s *Server) create(a args) (string, error) {
	if a.Title == "" {
		return "", needs("title")
	}
	n := Issue{ID: fmt.Sprintf("TRK-%d", 108+len(s.issues)), Title: a.Title, Status: "open", Assignee: a.Assignee, Updated: "2026-12-27", Body: a.Body}
	s.issues = append(s.issues, n)
	return "Created " + n.ID + ": " + n.Title, nil
}

func (s *Server) close(a args) (string, error) {
	if a.ID == "" {
		return "", needs("id")
	}
	i, err := s.find(a.ID)
	if err != nil {
		return "", err
	}
	s.issues[i].Status, s.issues[i].Updated = "closed", "2026-12-27"
	return "Closed " + a.ID, nil
}

func (s *Server) find(id string) (int, error) {
	i := slices.IndexFunc(s.issues, func(i Issue) bool { return i.ID == id })
	if i < 0 {
		return 0, fmt.Errorf("no issue %s", id)
	}
	return i, nil
}

func pretty(v any) (string, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	return string(b), err
}
