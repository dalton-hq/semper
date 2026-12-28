// Package hermesmock is a fake Hermes Agent API server on loopback, for tests
// and for `semper serve --provider mock`. NewTLSServer serves it over https,
// as a Hermes on another machine behind a proxy would be. It speaks the
// canonical shapes in docs/HERMES_API.md: sessions and messages, runs with an
// Idempotency-Key ledger, pending approvals and clarify questions, profiles
// under /p/<name> with a key each, and Hermes's error bodies. It never
// contacts anything.
//
// Its agent is scripted: a prompt that mentions "build", "clean" or "deploy"
// asks for approval to run a command (denied after the approval timeout, as
// Hermes does); one that mentions "which" asks a clarify question; one that
// mentions "fail" fails with a reason; one with Suggest tasks' words answers
// with two "Suggested:" lines; any other gets a short reply. Time
// comes from Clock, so tests decide when things happen: the agent moves on
// whenever the server is called, or on Tick.
//
// Each run has a live stream, GET /v1/runs/{id}/events, in Hermes's SSE
// frames (HERMES_API 4.12): approval and clarify requests and settles, tool
// starts, and the run's end, the only place a failure's reason appears.
package hermesmock

import (
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dalton-hq/semper/internal/suggest"
)

// Key is the API key of the default profile in Demo. It is not a secret.
const Key = "hermes-mock-key-not-a-secret-0000"

// Server is the fake API server.
type Server struct {
	srv *httptest.Server

	mu       sync.Mutex
	hold     chan struct{} // HoldAnswers: answers' replies wait on it
	held     int
	profiles map[string]*Profile // by path name; "default" is also served unprefixed
	failNext []int
	requests int
	// Clock is the server's time. Default time.Now.
	Clock func() time.Time
	// version is what GET /health says Hermes' version is: SetVersion. Default "mock".
	version string
	// ReplyAfter is how long the agent takes to answer a prompt. Default 1.5 s.
	ReplyAfter time.Duration
	// ApprovalTimeout is Hermes's approvals.timeout. Default 300 s.
	ApprovalTimeout time.Duration
	// ClarifyTimeout is Hermes's clarify.timeout. Default 90 s.
	ClarifyTimeout time.Duration
	// MaxRuns is the concurrent-run cap; 0 means 10.
	MaxRuns int
	// Choices records every approval choice the server received, for tests
	// that check Semper only ever sends once or deny.
	Choices []string

	// Live streams: changed wakes every open stream when an event is added,
	// drop ends them all, and swept makes every stream answer 404, as Hermes
	// does once it has swept a run's transport.
	changed      chan struct{}
	drop         chan struct{}
	swept        bool
	streams      int
	opened       int
	lastEventIDs []string

	// Cron jobs (jobs.go).
	// NoStop: this Hermes has no POST /v1/runs/{id}/stop, and its
	// capabilities do not list run_stop (an older Hermes).
	NoStop    bool
	failStops []int

	noCron   bool
	failJobs int
	jobCalls []string
	jobReads int
}

// Profile is one Hermes profile: its own key, model name, sessions, runs.
type Profile struct {
	name, key, model string
	nextID           int64
	sessions         map[string]*session
	messages         []*Message
	runs             map[string]*run
	idem             map[string]idemRecord
	runCount         int
	stops            int // POST /v1/runs/{id}/stop calls that asked a working run to stop
	jobs             []*Job
	answers          []Answer
}

// Answer is what a profile says to a message that holds certain words, in
// any case, the first match first. After is how long the work takes; 0: the
// server's ReplyAfter.
type Answer struct {
	Has, Say string
	After    time.Duration
}

type session struct {
	ID, Source, Title string
	StartedAt         float64
	LastActive        float64
	Count             int
}

// Message is one transcript row, in Hermes's shape.
type Message struct {
	ID          int64           `json:"id"`
	SessionID   string          `json:"session_id"`
	Role        string          `json:"role"`
	Content     any             `json:"content"`
	ToolCallID  string          `json:"tool_call_id,omitempty"`
	ToolCalls   json.RawMessage `json:"tool_calls,omitempty"`
	ToolName    string          `json:"tool_name,omitempty"`
	Timestamp   float64         `json:"timestamp"`
	Finish      string          `json:"finish_reason,omitempty"`
	DisplayKind string          `json:"display_kind,omitempty"`
}

type run struct {
	id, session, input, status string
	generation                 int64
	created, replyAt           time.Time
	prompt                     *prompt
	outcome                    string // what the agent says at the end
	done                       bool
	failed                     bool
	stopping                   bool // asked to stop: it ends cancelled on the next tick
	cancelled                  bool
	events                     [][]byte // the stream's frames' JSON, by seq
	ended                      bool     // the stream's last event is out
}

type prompt struct {
	kind, id, command, description, question string
	choices                                  []string
	deadline                                 time.Time
}

type idemRecord struct{ fingerprint, runID string }

// NewServer starts an empty server on a loopback port.
func NewServer() *Server {
	s := newServer()
	s.srv.Start()
	return s
}

// NewTLSServer starts an empty server on a loopback port that speaks https
// with cert, for tests of a Hermes on another machine (DECISIONS 109). A test
// names it by the host its certificate is for and dials Addr.
func NewTLSServer(cert tls.Certificate) *Server {
	s := newServer()
	s.srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	s.srv.Config.ErrorLog = log.New(io.Discard, "", 0) // refused handshakes are what some tests want
	s.srv.StartTLS()
	return s
}

func newServer() *Server {
	s := &Server{profiles: map[string]*Profile{}, Clock: time.Now, ReplyAfter: 1500 * time.Millisecond,
		ApprovalTimeout: 300 * time.Second, ClarifyTimeout: 90 * time.Second,
		changed: make(chan struct{}), drop: make(chan struct{})}
	s.srv = httptest.NewUnstartedServer(http.HandlerFunc(s.serve))
	return s
}

// URL is the server's base URL (the default profile, unprefixed).
func (s *Server) URL() string { return s.srv.URL }

// Addr is the server's host and port on loopback.
func (s *Server) Addr() string { return s.srv.Listener.Addr().String() }

// Requests is how many HTTP requests reached the server. A refused TLS
// handshake is not one: nothing was sent.
func (s *Server) Requests() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requests
}

// ProfileURL is a named profile's base URL: /p/<name>.
func (s *Server) ProfileURL(name string) string { return s.srv.URL + "/p/" + name }

// Close stops the server.
func (s *Server) Close() { s.srv.Close() }

// AddProfile adds a profile with its key and the model name /v1/models
// advertises. The profile named "default" is also served without a prefix.
func (s *Server) AddProfile(name, model, key string) *Profile {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := &Profile{name: name, key: key, model: model, sessions: map[string]*session{}, runs: map[string]*run{}, idem: map[string]idemRecord{}}
	s.profiles[name] = p
	return p
}

// SetAnswers says how a profile answers certain messages.
func (s *Server) SetAnswers(profile string, answers ...Answer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.profiles[profile].answers = answers
}

// answer is what the profile has for this message, if anything.
func (p *Profile) answer(input string) (Answer, bool) {
	low := strings.ToLower(input)
	for _, a := range p.answers {
		if strings.Contains(low, strings.ToLower(a.Has)) {
			return a, true
		}
	}
	return Answer{}, false
}

// FailNext makes the next authenticated call fail with this status.
func (s *Server) FailNext(status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failNext = append(s.failNext, status)
}

func (s *Server) now() float64 { return float64(s.Clock().UnixMilli()) / 1000 }

// AddMessage appends one row to a session, creating the session with this
// source when it is new, and returns its id.
func (s *Server) AddMessage(profile, sessionID, source string, m Message) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.profiles[profile].add(sessionID, source, m, s.now())
}

func (p *Profile) add(sessionID, source string, m Message, now float64) int64 {
	se := p.sessions[sessionID]
	if se == nil {
		se = &session{ID: sessionID, Source: source, StartedAt: now}
		p.sessions[sessionID] = se
	}
	p.nextID++
	m.ID, m.SessionID = p.nextID, sessionID
	if m.Timestamp == 0 {
		m.Timestamp = now
	}
	p.messages = append(p.messages, &m)
	se.Count++
	if m.Timestamp > se.LastActive {
		se.LastActive = m.Timestamp
	}
	return m.ID
}

// SetTitle names a session.
func (s *Server) SetTitle(profile, sessionID, title string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if se := s.profiles[profile].sessions[sessionID]; se != nil {
		se.Title = title
	}
}

// Edit replaces a message's content in place, as Hermes does after a turn's
// prologue or a repair.
func (s *Server) Edit(profile string, id int64, content string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range s.profiles[profile].messages {
		if m.ID == id {
			m.Content = content
		}
	}
}

// Runs counts the runs a profile started.
func (s *Server) Runs(profile string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.profiles[profile].runCount
}

// Tick moves every profile's agent along to the server's time, as any call
// does: a test that only listens to a stream uses it.
func (s *Server) Tick() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.profiles {
		s.advance(p)
	}
}

// Streams counts the run streams open now.
func (s *Server) Streams() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.streams
}

// Reconnects counts the streams opened after the first one.
func (s *Server) Reconnects() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.opened == 0 {
		return 0
	}
	return s.opened - 1
}

// LastEventIDs is the Last-Event-ID of every stream request, in order.
func (s *Server) LastEventIDs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.lastEventIDs...)
}

// DropStreams ends every open stream without its closing comment, as a lost
// connection does. A stream opened again resumes from its Last-Event-ID.
func (s *Server) DropStreams() {
	s.mu.Lock()
	defer s.mu.Unlock()
	close(s.drop)
	s.drop = make(chan struct{})
}

// SweepStreams drops every open stream, and every stream asked for later
// answers 404, as after Hermes swept the runs' transports.
func (s *Server) SweepStreams() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.swept = true
	close(s.drop)
	s.drop = make(chan struct{})
}

// ---------- HTTP ----------

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.requests++
	ru := s.handle(w, r)
	hold := s.hold
	answer := r.Method == http.MethodPost && (strings.HasSuffix(r.URL.Path, "/approval") || strings.HasSuffix(r.URL.Path, "/clarify"))
	if hold != nil && answer {
		s.held++
	}
	s.mu.Unlock()
	if hold != nil && answer {
		<-hold // the answer is applied; its reply waits (HoldAnswers)
	}
	if ru != nil {
		s.stream(w, r, ru)
	}
}

// HoldAnswers applies each approval or clarify answer at once, as Hermes
// does, but holds the reply until release is called: a test can read the run
// in between, the way a live event can wake a read before the answer's call
// returns.
func (s *Server) HoldAnswers() (release func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ch := make(chan struct{})
	s.hold = ch
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.hold == ch {
			s.hold = nil
			close(ch)
		}
	}
}

// SetVersion is what GET /health says Hermes' version is from now on.
func (s *Server) SetVersion(v string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.version = v
}

// HeldAnswers is how many answers were applied with their reply held.
func (s *Server) HeldAnswers() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.held
}

// handle answers one call with the lock held. For a run's event stream it
// returns the run, and stream serves it without the lock.
func (s *Server) handle(w http.ResponseWriter, r *http.Request) *run {
	path := r.URL.Path
	name := "default"
	if strings.HasPrefix(path, "/p/") {
		rest := strings.TrimPrefix(path, "/p/")
		name, path, _ = strings.Cut(rest, "/")
		path = "/" + path
	}
	if path == "/health" || path == "/v1/health" {
		v := s.version
		if v == "" {
			v = "mock"
		}
		writeJSON(w, 200, map[string]any{"status": "ok", "platform": "hermes-agent", "version": v})
		return nil
	}
	p := s.profiles[name]
	if p == nil {
		writeJSON(w, 404, map[string]any{"error": "Unknown or unconfigured profile", "code": "profile_unknown"})
		return nil
	}
	if r.Header.Get("Origin") != "" { // Hermes refuses unlisted origins before auth
		w.WriteHeader(403)
		return nil
	}
	if r.Header.Get("Authorization") != "Bearer "+p.key {
		writeJSON(w, 401, map[string]any{"error": map[string]any{"message": "Invalid gateway API key (API_SERVER_KEY)",
			"type": "gateway_auth_error", "code": "gateway_auth_failed"}})
		return nil
	}
	if len(s.failNext) > 0 {
		status := s.failNext[0]
		s.failNext = s.failNext[1:]
		writeErr(w, status, fmt.Sprintf("scripted failure %d", status), "")
		return nil
	}
	s.advance(p)

	switch {
	case r.Method == "GET" && path == "/v1/models":
		writeJSON(w, 200, map[string]any{"object": "list", "data": []any{map[string]any{"id": p.model, "object": "model",
			"created": int64(s.now()), "owned_by": "hermes", "permission": []any{}, "root": p.model, "parent": nil}}})
	case r.Method == "GET" && path == "/v1/capabilities":
		writeJSON(w, 200, map[string]any{"object": "hermes.api_server.capabilities", "platform": "hermes-agent", "model": p.model,
			"auth": map[string]any{"type": "bearer", "required": true},
			"features": map[string]any{"run_submission": true, "run_status": true, "run_approval_response": true,
				"session_resources": true, "run_stop": !s.NoStop,
				"runs_idempotency": map[string]any{"supported": true, "durable": true, "retention_seconds": 86400}}})
	case r.Method == "GET" && path == "/api/sessions":
		s.listSessions(w, r, p)
	case r.Method == "GET" && strings.HasPrefix(path, "/api/sessions/") && strings.HasSuffix(path, "/messages"):
		s.listMessages(w, r, p, strings.TrimSuffix(strings.TrimPrefix(path, "/api/sessions/"), "/messages"))
	case r.Method == "POST" && path == "/v1/runs":
		s.createRun(w, r, p)
	case path == "/api/jobs" || strings.HasPrefix(path, "/api/jobs/"):
		s.jobs(w, r, p, path)
	case strings.HasPrefix(path, "/v1/runs/"):
		id, action, _ := strings.Cut(strings.TrimPrefix(path, "/v1/runs/"), "/")
		ru := p.runs[id]
		if ru == nil {
			writeErr(w, 404, "Run not found: "+id, "run_not_found")
			return nil
		}
		switch {
		case r.Method == "GET" && action == "":
			writeJSON(w, 200, s.runJSON(ru))
		case r.Method == "GET" && action == "events" && s.swept:
			writeErr(w, 404, "Run not found: "+id, "run_not_found")
		case r.Method == "GET" && action == "events":
			return ru
		case r.Method == "POST" && (action == "approval" || action == "clarify"):
			s.respond(w, r, p, ru, action)
		case r.Method == "POST" && action == "stop" && !s.NoStop:
			s.stop(w, p, ru)
		default:
			http.Error(w, "405: Method Not Allowed", http.StatusMethodNotAllowed)
		}
	default:
		http.Error(w, "404: Not Found", http.StatusNotFound)
	}
	return nil
}

// stream serves a run's events as Hermes does: ": open", every event after
// Last-Event-ID as "id: <seq>" and "data: <json>", then new ones as they
// come, and ": stream closed" once the run ended.
func (s *Server) stream(w http.ResponseWriter, r *http.Request, ru *run) {
	last := int64(-1)
	s.mu.Lock()
	s.lastEventIDs = append(s.lastEventIDs, r.Header.Get("Last-Event-ID"))
	if n, err := strconv.ParseInt(strings.TrimSpace(r.Header.Get("Last-Event-ID")), 10, 64); err == nil && n >= -1 {
		last = n
	}
	s.streams++
	s.opened++
	drop := s.drop
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.streams--
		s.mu.Unlock()
	}()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(200)
	flush := func() {
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}
	fmt.Fprint(w, ": open\n\n")
	flush()
	for {
		s.mu.Lock()
		var out [][]byte
		for seq := last + 1; seq < int64(len(ru.events)); seq++ {
			out = append(out, ru.events[seq])
		}
		ended, changed := ru.ended, s.changed
		s.mu.Unlock()
		for _, data := range out {
			last++
			fmt.Fprintf(w, "id: %d\ndata: %s\n\n", last, data)
		}
		if ended {
			fmt.Fprint(w, ": stream closed\n\n")
			flush()
			return
		}
		flush()
		select {
		case <-changed:
		case <-drop:
			return
		case <-r.Context().Done():
			return
		}
	}
}

// emit adds one event to a run's stream, in Hermes's shape: the name in
// "event", the run, the time, the fields, and the seq. Call with s.mu held.
func (s *Server) emit(ru *run, name string, fields map[string]any) {
	if ru.ended {
		return
	}
	ev := map[string]any{"event": name, "run_id": ru.id, "timestamp": s.now(), "seq": len(ru.events)}
	for k, v := range fields {
		ev[k] = v
	}
	b, _ := json.Marshal(ev)
	ru.events = append(ru.events, b)
	switch name {
	case "run.completed", "run.failed", "run.cancelled", "run.interrupted":
		ru.ended = true
	}
	close(s.changed)
	s.changed = make(chan struct{})
}

func (s *Server) listSessions(w http.ResponseWriter, r *http.Request, p *Profile) {
	limit := intParam(r, "limit", 50, 200)
	offset := intParam(r, "offset", 0, 1_000_000)
	all := make([]*session, 0, len(p.sessions))
	for _, se := range p.sessions {
		all = append(all, se)
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].LastActive != all[j].LastActive {
			return all[i].LastActive > all[j].LastActive
		}
		return all[i].ID > all[j].ID
	})
	var page []any
	for i := offset; i < len(all) && i < offset+limit; i++ {
		se := all[i]
		row := map[string]any{"id": se.ID, "source": se.Source, "started_at": se.StartedAt, "message_count": se.Count,
			"last_active": se.LastActive, "pinned": false, "archived": false, "hidden": false}
		if se.Title != "" {
			row["title"] = se.Title
		}
		page = append(page, row)
	}
	if page == nil {
		page = []any{}
	}
	writeJSON(w, 200, map[string]any{"object": "list", "data": page, "limit": limit, "offset": offset, "has_more": len(page) >= limit})
}

// listMessages follows Hermes's paging: no limit is the newest 500 in order;
// a limit without order starts from the oldest; order=latest skips the
// newest offset rows. Rows are always oldest first.
func (s *Server) listMessages(w http.ResponseWriter, r *http.Request, p *Profile, id string) {
	if p.sessions[id] == nil {
		writeErr(w, 404, "Session not found: "+id, "session_not_found")
		return
	}
	var rows []*Message
	for _, m := range p.messages {
		if m.SessionID == id {
			rows = append(rows, m)
		}
	}
	order := r.URL.Query().Get("order")
	_, hasLimit := r.URL.Query()["limit"]
	limit := intParam(r, "limit", 500, 500)
	offset := intParam(r, "offset", 0, 1_000_000)
	latest := order == "latest" || (order == "" && !hasLimit)
	var page []*Message
	if latest {
		end := len(rows) - offset
		start := end - limit
		if start < 0 {
			start = 0
		}
		if end > 0 {
			page = rows[start:end]
		}
	} else {
		for i := offset; i < len(rows) && i < offset+limit; i++ {
			page = append(page, rows[i])
		}
	}
	if page == nil {
		page = []*Message{}
	}
	writeJSON(w, 200, map[string]any{"object": "list", "session_id": id, "data": page,
		"pagination": map[string]any{"limit": limit, "offset": offset, "returned": len(page)}})
}

func (s *Server) createRun(w http.ResponseWriter, r *http.Request, p *Profile) {
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, 400, "Invalid JSON", "")
		return
	}
	input, _ := body["input"].(string)
	if input == "" {
		writeErr(w, 400, "Missing 'input' field", "")
		return
	}
	key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	b, _ := json.Marshal(body)
	sum := sha256.Sum256(b)
	fp := hex.EncodeToString(sum[:])
	if key != "" {
		if rec, ok := p.idem[key]; ok {
			if rec.fingerprint != fp {
				writeErr(w, 409, "Idempotency-Key was already used with a different request payload", "idempotency_key_conflict")
				return
			}
			w.Header().Set("Idempotency-Replayed", "true")
			writeJSON(w, 202, map[string]any{"run_id": rec.runID, "status": s.status(p.runs[rec.runID]), "replayed": true})
			return
		}
	}
	active := 0
	for _, ru := range p.runs {
		if !ru.done {
			active++
		}
	}
	max := s.MaxRuns
	if max == 0 {
		max = 10
	}
	if active >= max {
		w.Header().Set("Retry-After", "1")
		writeErr(w, 429, fmt.Sprintf("Too many concurrent runs (max %d)", max), "rate_limit_exceeded")
		return
	}
	p.runCount++
	id := fmt.Sprintf("run_%032x", p.runCount)
	sid, _ := body["session_id"].(string)
	if sid == "" {
		sid = id
	}
	if se := p.sessions[sid]; se != nil && se.Source != "api_server" {
		writeErr(w, 409, "permission_denied", "permission_denied")
		return
	}
	now := s.Clock()
	p.add(sid, "api_server", Message{Role: "user", Content: input}, s.now())
	ru := &run{id: id, session: sid, input: input, status: "running", generation: int64(p.runCount), created: now, replyAt: now.Add(s.ReplyAfter)}
	if said, ok := p.answer(input); ok && said.After > 0 {
		ru.replyAt = now.Add(said.After)
	}
	p.runs[id] = ru
	if key != "" {
		p.idem[key] = idemRecord{fingerprint: fp, runID: id}
	}
	writeJSON(w, 202, map[string]any{"run_id": id, "status": "started", "replayed": false})
}

func (s *Server) status(ru *run) string {
	switch {
	case ru.cancelled:
		return "cancelled"
	case ru.failed:
		return "failed"
	case ru.done:
		return "completed"
	case ru.prompt != nil && ru.prompt.kind == "approval":
		return "waiting_for_approval"
	}
	return "running"
}

func (s *Server) runJSON(ru *run) map[string]any {
	pending := []any{}
	if ru.prompt != nil {
		pending = append(pending, s.control(ru))
	}
	out := map[string]any{"object": "hermes.run", "run_id": ru.id, "status": s.status(ru), "session_id": ru.session,
		"admission_id": strings.Repeat("a", 32), "execution_generation": ru.generation, "pending_controls": pending,
		"output": "", "usage": map[string]any{"input_tokens": 10, "output_tokens": 20, "total_tokens": 30}}
	if ru.done && !ru.failed {
		out["output"] = ru.outcome
	} else if !ru.done && ru.prompt == nil {
		out["tool"] = "thinking"
	}
	return out
}

// respond answers a pending approval or clarify, with Hermes's exact-body rule.
func (s *Server) respond(w http.ResponseWriter, r *http.Request, p *Profile, ru *run, kind string) {
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, 400, "invalid_params", "invalid_params")
		return
	}
	field := "choice"
	if kind == "clarify" {
		field = "answer"
	}
	if len(body) != 3 || body["request_id"] == nil || body["execution_generation"] == nil || body[field] == nil {
		writeErr(w, 400, "invalid_params", "invalid_params")
		return
	}
	gen, ok := body["execution_generation"].(float64)
	if !ok || int64(gen) != ru.generation || ru.done {
		writeErr(w, 409, "stale_generation", "stale_generation")
		return
	}
	pr := ru.prompt
	if pr == nil || pr.id != body["request_id"] || (kind == "approval") != (pr.kind == "approval") {
		writeErr(w, 409, "approval_not_pending", "approval_not_pending")
		return
	}
	value, _ := body[field].(string)
	if kind == "approval" {
		s.Choices = append(s.Choices, value)
		valid := false
		for _, c := range pr.choices {
			valid = valid || c == value
		}
		if !valid {
			writeErr(w, 400, "invalid_params", "invalid_params")
			return
		}
	}
	s.settle(p, ru, value)
	writeJSON(w, 200, map[string]any{"run_id": ru.id, "status": "resolved", "prompt_id": pr.id})
}

// ---------- the scripted agent ----------

// advance moves every run of a profile along to the server's time.
func (s *Server) advance(p *Profile) {
	s.fireJobs(p)
	now := s.Clock()
	for _, ru := range p.runs {
		if ru.done {
			continue
		}
		if ru.stopping { // Hermes settles a stopped run as cancelled
			if pr := ru.prompt; pr != nil {
				ru.prompt = nil
				s.emit(ru, pr.kind+".settled", map[string]any{"prompt_id": pr.id, "execution_generation": ru.generation})
			}
			ru.done, ru.cancelled = true, true
			s.emit(ru, "run.cancelled", map[string]any{"completed": false, "partial": false, "interrupted": true})
			continue
		}
		if pr := ru.prompt; pr != nil {
			if !now.Before(pr.deadline) {
				s.settle(p, ru, "")
			}
			continue
		}
		if now.Before(ru.replyAt) {
			continue
		}
		low := strings.ToLower(ru.input)
		said, has := p.answer(ru.input)
		switch {
		case strings.Contains(ru.input, suggest.Ask):
			// Suggest tasks (DECISIONS 260): the lines Semper reads.
			s.finish(p, ru, DemoSuggests)
		case ru.outcome == "" && has:
			s.finish(p, ru, said.Say)
		case ru.outcome == "" && (strings.Contains(low, "build") || strings.Contains(low, "clean") || strings.Contains(low, "deploy")):
			calls, _ := json.Marshal([]any{map[string]any{"id": "call_" + ru.id[4:12], "type": "function",
				"function": map[string]any{"name": "terminal", "arguments": `{"command":"rm -rf ./build && npm run build"}`}}})
			p.add(ru.session, "api_server", Message{Role: "assistant", Content: "I will clear ./build first, then rebuild.", ToolCalls: calls, Finish: "tool_calls"}, s.now())
			ru.prompt = &prompt{kind: "approval", id: fmt.Sprintf("%032x", p.nextID), command: "rm -rf ./build && npm run build",
				description: "recursive delete", choices: []string{"once", "deny", "session", "always"}, deadline: now.Add(s.ApprovalTimeout)}
			s.emit(ru, "tool.started", map[string]any{"tool": "terminal", "preview": "rm -rf ./build && npm run build", "tool_call_id": "call_" + ru.id[4:12]})
			s.emit(ru, "approval.request", s.control(ru))
		case ru.outcome == "" && strings.Contains(low, "which"):
			ru.prompt = &prompt{kind: "clarify", id: fmt.Sprintf("%010x", p.nextID), question: "Which environment?",
				choices: []string{"Staging", "Production"}, deadline: now.Add(s.ClarifyTimeout)}
			s.emit(ru, "clarify.request", s.control(ru))
		case strings.Contains(low, "fail"):
			s.fail(p, ru, "The model provider timed out after 3 retries.")
		default:
			s.finish(p, ru, "Done. Mock Hermes read: "+ru.input)
		}
	}
}

// settle ends the run's prompt with an answer, or with "" for a timeout.
func (s *Server) settle(p *Profile, ru *run, value string) {
	pr := ru.prompt
	ru.prompt = nil
	s.emit(ru, pr.kind+".settled", map[string]any{"prompt_id": pr.id, "execution_generation": ru.generation})
	call := "call_" + ru.id[4:12]
	if pr.kind == "approval" {
		switch value {
		case "once", "session", "always":
			res, _ := json.Marshal(map[string]any{"output": "built in 4.2s", "exit_code": 0, "error": nil,
				"approval": "Command required approval (recursive delete) and was approved by the user."})
			p.add(ru.session, "api_server", Message{Role: "tool", ToolCallID: call, ToolName: "terminal", Content: string(res)}, s.now())
			s.finish(p, ru, "Rebuilt. ./build is fresh.")
		case "deny":
			res, _ := json.Marshal(map[string]any{"output": "", "exit_code": -1, "status": "blocked",
				"error":        "BLOCKED: Command denied by user. Do NOT retry this command.",
				"user_summary": "You denied this command — it did not run."})
			p.add(ru.session, "api_server", Message{Role: "tool", ToolCallID: call, ToolName: "terminal", Content: string(res)}, s.now())
			s.finish(p, ru, "I did not run it. Tell me if you want another way.")
		default:
			res, _ := json.Marshal(map[string]any{"output": "", "exit_code": -1, "status": "blocked",
				"error":        "BLOCKED: Command timed out without user response. Silence is not consent.",
				"user_summary": "No answer within 5 minutes — the command did not run."})
			p.add(ru.session, "api_server", Message{Role: "tool", ToolCallID: call, ToolName: "terminal", Content: string(res)}, s.now())
			s.finish(p, ru, "Nobody answered, so I did not run it.")
		}
		return
	}
	status, answer := "answered", value
	if strings.TrimSpace(value) == "" {
		status, answer = "skipped", ""
	}
	res, _ := json.Marshal(map[string]any{"responses": []any{map[string]any{"question": pr.question, "choices_offered": pr.choices,
		"status": status, "user_response": answer}}, "outcome": status})
	p.add(ru.session, "api_server", Message{Role: "tool", ToolCallID: call, ToolName: "clarify", Content: string(res)}, s.now())
	if answer == "" {
		answer = "the default"
	}
	s.finish(p, ru, "Going with "+answer+".")
}

func (s *Server) finish(p *Profile, ru *run, reply string) {
	p.add(ru.session, "api_server", Message{Role: "assistant", Content: reply, Finish: "stop"}, s.now())
	ru.outcome, ru.done = reply, true
	s.emit(ru, "run.completed", map[string]any{"completed": true, "partial": false, "interrupted": false, "output": reply})
}

// fail ends a run as failed: Hermes's failed_turn row in the transcript, and
// the reason only on the stream.
func (s *Server) fail(p *Profile, ru *run, reason string) {
	p.add(ru.session, "api_server", Message{Role: "assistant", DisplayKind: "failed_turn",
		Content: "Your request was not processed. Try again in a moment."}, s.now())
	ru.done, ru.failed = true, true
	s.emit(ru, "run.failed", map[string]any{"completed": false, "partial": false, "interrupted": false, "error": reason})
}

// control is a run's pending prompt as Hermes shows it in pending_controls
// and in its request event.
func (s *Server) control(ru *run) map[string]any {
	pr := ru.prompt
	if pr.kind == "approval" {
		return map[string]any{"kind": "approval", "prompt_id": pr.id, "execution_generation": ru.generation,
			"command": pr.command, "description": pr.description, "choices": pr.choices}
	}
	return map[string]any{"kind": "clarify", "prompt_id": pr.id, "execution_generation": ru.generation,
		"question": pr.question, "choices": pr.choices, "multi_select": false}
}

// ---------- helpers ----------

func intParam(r *http.Request, key string, def, max int) int {
	n, err := strconv.Atoi(r.URL.Query().Get(key))
	if err != nil || n < 0 {
		return def
	}
	if n > max {
		return max
	}
	return n
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// writeErr writes Hermes's OpenAI-style error envelope.
func writeErr(w http.ResponseWriter, status int, msg, code string) {
	var c any
	if code != "" {
		c = code
	}
	if status == 503 || status == 429 {
		w.Header().Set("Retry-After", "1")
	}
	writeJSON(w, status, map[string]any{"error": map[string]any{"message": msg, "type": "invalid_request_error", "param": nil, "code": c}})
}

// stop asks a run to stop, as Hermes does: no body, {"run_id", "status":
// "stopping"} for a run that works, the run's status for one that ended.
// Called with s.mu held.
func (s *Server) stop(w http.ResponseWriter, p *Profile, ru *run) {
	var fail int
	if len(s.failStops) > 0 {
		fail, s.failStops = s.failStops[0], s.failStops[1:]
	}
	switch fail {
	case 0:
	case 404:
		writeErr(w, 404, "Run not found: "+ru.id, "run_not_found")
		return
	case 409:
		writeErr(w, 409, "Run is not active in this gateway process", "run_not_active")
		return
	default:
		writeErr(w, fail, fmt.Sprintf("scripted failure %d", fail), "")
		return
	}
	if ru.done {
		writeJSON(w, 200, map[string]any{"run_id": ru.id, "status": s.status(ru)})
		return
	}
	ru.stopping = true
	p.stops++
	writeJSON(w, 200, map[string]any{"run_id": ru.id, "status": "stopping"})
}

// FailStops makes the next stop calls answer these statuses, in order,
// without stopping anything.
func (s *Server) FailStops(statuses ...int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failStops = append(s.failStops, statuses...)
}

// Stops is how many working runs a profile was asked to stop.
func (s *Server) Stops(profile string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.profiles[profile].stops
}
