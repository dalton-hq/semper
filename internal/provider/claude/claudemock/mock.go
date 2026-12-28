// Package claudemock is a fake Claude Managed Agents API on loopback, for
// tests and for `semper serve --provider mock`. It speaks the shapes in
// docs/CLAUDE_API.md: agents, environments, sessions with their events,
// tool confirmations, scheduled deployments with their runs, Run now, pause
// and unpause, the cursor paging and Anthropic's error envelope. It never
// contacts anything.
//
// Its agents are scripted: a message that mentions "build", "clean" or
// "deploy" makes the agent call bash under always_ask, so the session waits
// for a tool confirmation; a message that mentions "research" keeps the agent
// working for 10 minutes, so Stop has something to stop; one with Suggest
// tasks' words is answered with two "Suggested:" lines; one that mentions
// "overload", "budget" or "refuse" ends the turn without the work: its
// retries run out, it reaches its budget, or Claude refuses it; any other
// message gets a short reply. Time comes from Clock, so tests decide when things
// happen.
package claudemock

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dalton-hq/semper/internal/suggest"
)

// Key is the demo's API key. It is not a secret.
const Key = "sk-ant-mock-key-not-a-secret-0000"

// Server is the fake API.
type Server struct {
	srv *httptest.Server

	mu          sync.Mutex
	key         string
	agents      []*Agent
	sessions    map[string]*Session
	order       []string // session ids, oldest first
	envs        []string
	deployments []map[string]any
	runs        []map[string]any // deployment runs, oldest first
	broken      map[string]bool  // deployments whose environment is archived
	failNext    []int
	loseNext    bool
	failIntr    []int // scripted answers to the next interrupts
	loseIntr    bool  // the next interrupt lands, then its answer is lost
	nextID      int

	// Clock is the server's time. Default time.Now.
	Clock func() time.Time
	// ReplyAfter is how long an agent takes to answer. Default 1.5 s.
	ReplyAfter time.Duration

	// Workspace is the workspace the key belongs to, sent on every answer
	// that passed authentication in the anthropic-workspace-id header.
	// Default wrkspc_01mockdefault.
	Workspace string

	// What the server received, for tests: every tool confirmation result,
	// every user.message text, the session of every interrupt it took, and
	// how many sessions POST /v1/sessions made.
	Confirmations []string
	Messages      []string
	Interrupts    []string
	Created       int
	// Files is every image and document block the server took, decoded
	// (DECISIONS 135).
	Files []File

	actions  []string // "run depl_...", "pause depl_...", "unpause depl_..."
	runLists []string // the query of every GET /v1/deployment_runs
}

// File is one image or document a user.message carried.
type File struct {
	Type, MediaType, Title string
	Data                   []byte
}

// Agent is one saved agent.
type Agent struct {
	ID, Name, Description, Model string
	Version                      int
	CreatedAt                    time.Time
}

// Session is one session and its events.
type Session struct {
	ID, AgentID, Title, EnvID, DeploymentID string
	Status                                  string // idle | running | rescheduling | terminated
	Metadata                                map[string]string
	CreatedAt, UpdatedAt                    time.Time
	events                                  []map[string]any
	tokens                                  int
	replyAt                                 time.Time
	pending                                 string // the user message the agent has not answered yet
	askID                                   string // the tool_use event waiting for a confirmation
}

// NewServer starts an empty server on a loopback port that takes key.
func NewServer(key string) *Server {
	s := &Server{key: key, sessions: map[string]*Session{}, broken: map[string]bool{}, Clock: time.Now, ReplyAfter: 1500 * time.Millisecond,
		Workspace: "wrkspc_01mockdefault"}
	s.srv = httptest.NewServer(http.HandlerFunc(s.serve))
	return s
}

// URL is the server's base URL.
func (s *Server) URL() string { return s.srv.URL }

// Close stops the server.
func (s *Server) Close() { s.srv.Close() }

// FailNext makes the next authenticated call fail with this status.
func (s *Server) FailNext(status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failNext = append(s.failNext, status)
}

// LoseNextAnswer makes the next authenticated call do its work and then
// answer 500, as when the answer is lost on the way back.
func (s *Server) LoseNextAnswer() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loseNext = true
}

// FailNextInterrupt makes the next call that carries a user.interrupt fail
// with this status, before the interrupt is taken.
func (s *Server) FailNextInterrupt(status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failIntr = append(s.failIntr, status)
}

// LoseNextInterrupt makes the next call that carries a user.interrupt take
// it, then answer 500, as when the answer is lost on the way back.
func (s *Server) LoseNextInterrupt() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loseIntr = true
}

// AddAgent adds an agent.
func (s *Server) AddAgent(id, name, description string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.agents = append(s.agents, &Agent{ID: id, Name: name, Description: description, Model: "claude-opus-5-5", Version: 1, CreatedAt: s.Clock()})
}

// AddEnvironment adds an environment.
func (s *Server) AddEnvironment(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.envs = append(s.envs, id)
}

// AddDeployment adds a scheduled deployment of an agent.
func (s *Server) AddDeployment(id, agentID, name, cron, tz string, paused bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.deployment(id, agentID, name)
	d["schedule"] = map[string]any{"type": "cron", "expression": cron, "timezone": tz, "last_run_at": nil,
		"upcoming_runs_at": []string{s.Clock().Add(time.Hour).UTC().Format(time.RFC3339)}}
	if paused {
		d["status"], d["paused_reason"] = "paused", map[string]any{"type": "manual"}
	}
	s.deployments = append(s.deployments, d)
}

// AddManualDeployment adds a deployment with no schedule: it runs only when
// started.
func (s *Server) AddManualDeployment(id, agentID, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deployments = append(s.deployments, s.deployment(id, agentID, name))
}

func (s *Server) deployment(id, agentID, name string) map[string]any {
	ts := s.Clock().UTC().Format(time.RFC3339)
	return map[string]any{"type": "deployment", "id": id, "name": name, "description": nil,
		"agent": map[string]any{"type": "agent", "id": agentID, "version": 1}, "status": "active", "paused_reason": nil,
		"archived_at": nil, "environment_id": "env_mock", "metadata": map[string]any{}, "schedule": nil,
		"initial_events": []any{map[string]any{"type": "user.message", "content": []any{map[string]any{"type": "text", "text": "Run " + name + "."}}}},
		"created_at":     ts, "updated_at": ts}
}

func (s *Server) findDeployment(id string) map[string]any {
	for _, d := range s.deployments {
		if d["id"] == id {
			return d
		}
	}
	return nil
}

// PauseForError pauses a deployment the way Claude does after a run failed
// with an error that stops it.
func (s *Server) PauseForError(id, errType string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d := s.findDeployment(id); d != nil {
		d["status"], d["paused_reason"] = "paused", map[string]any{"type": "error", "error": map[string]any{"type": errType}}
	}
}

// Archive archives a deployment: it reports active with archived_at set.
func (s *Server) Archive(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d := s.findDeployment(id); d != nil {
		d["archived_at"] = s.Clock().UTC().Format(time.RFC3339)
	}
}

// BreakEnvironment archives a deployment's environment: Run now then records
// a failed run.
func (s *Server) BreakEnvironment(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.broken[id] = true
}

// AddDeploymentRun records a run of a deployment: with its session when it
// started, or with an error when Claude could not start it. It returns the
// run's id.
func (s *Server) AddDeploymentRun(deploymentID, sessionID, trigger string, at time.Time, errType, errMsg string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addRun(deploymentID, sessionID, trigger, at, errType, errMsg)
}

func (s *Server) addRun(deploymentID, sessionID, trigger string, at time.Time, errType, errMsg string) string {
	s.nextID++
	id := fmt.Sprintf("drun_%06d", s.nextID)
	tc := map[string]any{"type": trigger}
	if trigger == "schedule" {
		tc["scheduled_at"] = at.Truncate(time.Minute).UTC().Format(time.RFC3339)
	}
	run := map[string]any{"type": "deployment_run", "id": id, "deployment_id": deploymentID, "trigger_context": tc,
		"session_id": nil, "error": nil, "created_at": at.UTC().Format(time.RFC3339Nano)}
	if d := s.findDeployment(deploymentID); d != nil {
		run["agent"] = d["agent"]
	}
	if sessionID != "" {
		run["session_id"] = sessionID
	} else {
		run["error"] = map[string]any{"type": errType, "message": errMsg}
	}
	s.runs = append(s.runs, run)
	return id
}

// Actions are the deployment writes the server received, in order.
func (s *Server) Actions() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.actions...)
}

// RunListQueries are the queries of every deployment run list, in order.
func (s *Server) RunListQueries() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.runLists...)
}

// AddSession adds a session of an agent and returns it.
func (s *Server) AddSession(id, agentID, title, deploymentID string) *Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addSession(id, agentID, title, "env_mock", deploymentID, nil)
}

func (s *Server) addSession(id, agentID, title, env, deploymentID string, meta map[string]string) *Session {
	now := s.Clock()
	se := &Session{ID: id, AgentID: agentID, Title: title, EnvID: env, DeploymentID: deploymentID, Status: "idle",
		Metadata: meta, CreatedAt: now, UpdatedAt: now}
	s.sessions[id] = se
	s.order = append(s.order, id)
	return se
}

// AddEvent appends an event to a session, giving it an id and a time when it
// has none, and returns its id.
func (s *Server) AddEvent(sessionID string, ev map[string]any) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.add(s.sessions[sessionID], ev)
}

func (s *Server) add(se *Session, ev map[string]any) string {
	s.nextID++
	if ev["id"] == nil {
		ev["id"] = fmt.Sprintf("sevt_%06d", s.nextID)
	}
	if _, ok := ev["processed_at"]; !ok {
		ev["processed_at"] = s.Clock().UTC().Format(time.RFC3339Nano)
	}
	se.events = append(se.events, ev)
	se.UpdatedAt = s.Clock()
	if t, _ := ev["type"].(string); strings.HasPrefix(t, "agent.") {
		se.tokens += 10
	}
	return ev["id"].(string)
}

// Edit replaces an event's text in place. Real events do not change; tests
// use it for the providertest contract.
func (s *Server) Edit(sessionID, eventID, text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ev := range s.sessions[sessionID].events {
		if ev["id"] == eventID {
			ev["content"] = []any{map[string]any{"type": "text", "text": text}}
		}
	}
	s.sessions[sessionID].UpdatedAt = s.Clock()
}

// SetStatus sets a session's status, as when it ends.
func (s *Server) SetStatus(sessionID, status string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	se := s.sessions[sessionID]
	se.Status, se.UpdatedAt = status, s.Clock()
	if status == "terminated" {
		s.add(se, map[string]any{"type": "session.status_terminated"})
	}
}

// Sessions returns the ids of an agent's sessions, oldest first.
func (s *Server) Sessions(agentID string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, id := range s.order {
		if s.sessions[id].AgentID == agentID {
			out = append(out, id)
		}
	}
	return out
}

// ---------- HTTP ----------

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Header.Get("X-Api-Key") != s.key {
		writeErr(w, 401, "authentication_error", "invalid x-api-key") // no workspace: authentication failed
		return
	}
	if s.Workspace != "" {
		w.Header().Set("Anthropic-Workspace-Id", s.Workspace)
	}
	if r.Header.Get("Anthropic-Version") == "" {
		writeErr(w, 400, "invalid_request_error", "anthropic-version: header is required")
		return
	}
	if !strings.Contains(r.Header.Get("Anthropic-Beta"), "managed-agents-2026-04-01") {
		writeErr(w, 404, "not_found_error", "Not Found")
		return
	}
	if len(s.failNext) > 0 {
		status := s.failNext[0]
		s.failNext = s.failNext[1:]
		writeErr(w, status, "api_error", fmt.Sprintf("scripted failure %d", status))
		return
	}
	s.advance()
	if s.loseNext {
		s.loseNext = false
		s.route(httptest.NewRecorder(), r)
		writeErr(w, 500, "api_error", "Internal server error")
		return
	}
	s.route(w, r)
}

func (s *Server) route(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	q := r.URL.Query()
	switch {
	case r.Method == "GET" && path == "/v1/agents":
		var all []any
		for _, a := range s.agents {
			all = append(all, s.agentJSON(a))
		}
		writePage(w, all, q, 20, 100)
	case r.Method == "GET" && path == "/v1/environments":
		var all []any
		for _, id := range s.envs {
			all = append(all, map[string]any{"type": "environment", "id": id, "name": id, "archived_at": nil})
		}
		writePage(w, all, q, 20, 100)
	case r.Method == "GET" && path == "/v1/deployments":
		var all []any
		for _, d := range s.deployments {
			if a := q.Get("agent_id"); a == "" || d["agent"].(map[string]any)["id"] == a {
				all = append(all, d)
			}
		}
		writePage(w, all, q, 20, 100)
	case r.Method == "GET" && path == "/v1/deployment_runs":
		s.listRuns(w, r.URL.RawQuery, q)
	case r.Method == "POST" && strings.HasPrefix(path, "/v1/deployments/"):
		id, verb, _ := strings.Cut(strings.TrimPrefix(path, "/v1/deployments/"), "/")
		s.deploymentAction(w, id, verb)
	case r.Method == "GET" && path == "/v1/sessions":
		s.listSessions(w, q)
	case r.Method == "POST" && path == "/v1/sessions":
		s.createSession(w, r)
	case strings.HasPrefix(path, "/v1/sessions/"):
		id, rest, _ := strings.Cut(strings.TrimPrefix(path, "/v1/sessions/"), "/")
		se := s.sessions[id]
		if se == nil {
			writeErr(w, 404, "not_found_error", "session not found: "+id)
			return
		}
		switch {
		case r.Method == "GET" && rest == "":
			writeJSON(w, 200, s.sessionJSON(se))
		case r.Method == "GET" && rest == "events":
			s.listEvents(w, se, q)
		case r.Method == "POST" && rest == "events":
			s.sendEvents(w, r, se)
		default:
			writeErr(w, 404, "not_found_error", "Not Found")
		}
	default:
		writeErr(w, 404, "not_found_error", "Not Found")
	}
}

// listRuns lists deployment runs, oldest first: the docs do not say the
// order, so Semper must not depend on it.
func (s *Server) listRuns(w http.ResponseWriter, raw string, q map[string][]string) {
	s.runLists = append(s.runLists, raw)
	after := func(k string, strict bool) func(time.Time) bool {
		v := first(q, k)
		if v == "" {
			return func(time.Time) bool { return true }
		}
		t, err := time.Parse(time.RFC3339Nano, v)
		if err != nil {
			return nil
		}
		return func(c time.Time) bool { return c.After(t) || (!strict && c.Equal(t)) }
	}
	gt, gte := after("created_at[gt]", true), after("created_at[gte]", false)
	if gt == nil || gte == nil {
		writeErr(w, 400, "invalid_request_error", "created_at: invalid date-time")
		return
	}
	var all []any
	for _, run := range s.runs {
		at, _ := time.Parse(time.RFC3339Nano, run["created_at"].(string))
		if d := first(q, "deployment_id"); (d == "" || run["deployment_id"] == d) && gt(at) && gte(at) {
			all = append(all, run)
		}
	}
	writePage(w, all, q, 20, 1000)
}

// deploymentAction is Run now, pause or unpause.
func (s *Server) deploymentAction(w http.ResponseWriter, id, verb string) {
	d := s.findDeployment(id)
	if d == nil {
		writeErr(w, 404, "not_found_error", "deployment not found: "+id)
		return
	}
	if d["archived_at"] != nil {
		writeErr(w, 409, "invalid_request_error", "deployment is archived")
		return
	}
	switch verb {
	case "run":
		s.actions = append(s.actions, "run "+id)
		agent := d["agent"].(map[string]any)["id"].(string)
		if s.broken[id] {
			s.writeRun(w, s.addRun(id, "", "manual", s.Clock(), "environment_archived_error", "environment `env_mock` is archived"))
			return
		}
		s.Created++
		s.nextID++
		se := s.addSession(fmt.Sprintf("sesn_%06d", s.nextID), agent, d["name"].(string), "env_mock", id, nil)
		for _, ev := range d["initial_events"].([]any) {
			s.userMessage(se, ev.(map[string]any))
		}
		s.writeRun(w, s.addRun(id, se.ID, "manual", s.Clock(), "", ""))
	case "pause":
		s.actions = append(s.actions, "pause "+id)
		d["status"], d["paused_reason"] = "paused", map[string]any{"type": "manual"}
		writeJSON(w, 200, d)
	case "unpause":
		s.actions = append(s.actions, "unpause "+id)
		d["status"], d["paused_reason"] = "active", nil
		writeJSON(w, 200, d)
	default:
		writeErr(w, 404, "not_found_error", "Not Found")
	}
}

func (s *Server) writeRun(w http.ResponseWriter, id string) {
	for _, run := range s.runs {
		if run["id"] == id {
			writeJSON(w, 200, run)
			return
		}
	}
}

func (s *Server) agentJSON(a *Agent) map[string]any {
	ts := a.CreatedAt.UTC().Format(time.RFC3339)
	var desc any
	if a.Description != "" {
		desc = a.Description
	}
	return map[string]any{"type": "agent", "id": a.ID, "name": a.Name, "description": desc, "version": a.Version,
		"model": map[string]any{"id": a.Model, "speed": "standard"}, "archived_at": nil, "created_at": ts, "updated_at": ts,
		"metadata": map[string]any{}, "tools": []any{}, "skills": []any{}, "mcp_servers": []any{}, "system": nil, "multiagent": nil}
}

func (s *Server) sessionJSON(se *Session) map[string]any {
	meta := map[string]any{}
	for k, v := range se.Metadata {
		meta[k] = v
	}
	var dep any
	if se.DeploymentID != "" {
		dep = se.DeploymentID
	}
	var title any
	if se.Title != "" {
		title = se.Title
	}
	return map[string]any{"type": "session", "id": se.ID, "status": se.Status, "title": title, "environment_id": se.EnvID,
		"agent": map[string]any{"type": "agent", "id": se.AgentID, "version": 1}, "metadata": meta, "deployment_id": dep,
		"archived_at": nil, "created_at": se.CreatedAt.UTC().Format(time.RFC3339Nano), "updated_at": se.UpdatedAt.UTC().Format(time.RFC3339Nano),
		"usage": map[string]any{"input_tokens": se.tokens, "output_tokens": se.tokens / 2}, "stats": map[string]any{"active_seconds": 0}}
}

// listSessions: newest first by created_at unless order=asc, filtered by
// agent and by status (statuses, repeated to match any of them).
func (s *Server) listSessions(w http.ResponseWriter, q map[string][]string) {
	var all []any
	for i := len(s.order) - 1; i >= 0; i-- {
		se := s.sessions[s.order[i]]
		if a := first(q, "agent_id"); a != "" && se.AgentID != a {
			continue
		}
		if st := q["statuses"]; len(st) > 0 && !slices.Contains(st, se.Status) {
			continue
		}
		all = append(all, s.sessionJSON(se))
	}
	if first(q, "order") == "asc" {
		for i, j := 0, len(all)-1; i < j; i, j = i+1, j-1 {
			all[i], all[j] = all[j], all[i]
		}
	}
	writePage(w, all, q, 20, 100)
}

// listEvents: oldest first unless order=desc.
func (s *Server) listEvents(w http.ResponseWriter, se *Session, q map[string][]string) {
	all := make([]any, 0, len(se.events))
	for _, ev := range se.events {
		all = append(all, ev)
	}
	if first(q, "order") == "desc" {
		for i, j := 0, len(all)-1; i < j; i, j = i+1, j-1 {
			all[i], all[j] = all[j], all[i]
		}
	}
	writePage(w, all, q, 100, 1000)
}

func (s *Server) createSession(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Agent         string            `json:"agent"`
		EnvironmentID string            `json:"environment_id"`
		Title         string            `json:"title"`
		Metadata      map[string]string `json:"metadata"`
		InitialEvents []map[string]any  `json:"initial_events"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Agent == "" || body.EnvironmentID == "" {
		writeErr(w, 400, "invalid_request_error", "agent and environment_id are required")
		return
	}
	known := false
	for _, a := range s.agents {
		known = known || a.ID == body.Agent
	}
	if !known {
		writeErr(w, 404, "not_found_error", "agent not found: "+body.Agent)
		return
	}
	for _, ev := range body.InitialEvents {
		if err := checkContent(ev["content"]); err != nil {
			writeErr(w, 400, "invalid_request_error", "initial_events: "+err.Error())
			return
		}
	}
	s.Created++
	s.nextID++
	se := s.addSession(fmt.Sprintf("sesn_%06d", s.nextID), body.Agent, body.Title, body.EnvironmentID, "", body.Metadata)
	for _, ev := range body.InitialEvents {
		s.userMessage(se, ev)
	}
	writeJSON(w, 200, s.sessionJSON(se))
}

func (s *Server) sendEvents(w http.ResponseWriter, r *http.Request, se *Session) {
	var body struct {
		Events []map[string]any `json:"events"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Events) == 0 {
		writeErr(w, 400, "invalid_request_error", "events: at least one event is required")
		return
	}
	if se.Status == "terminated" {
		writeErr(w, 400, "invalid_request_error", "session is terminated")
		return
	}
	if hasInterrupt(body.Events) && len(s.failIntr) > 0 {
		status := s.failIntr[0]
		s.failIntr = s.failIntr[1:]
		writeErr(w, status, "invalid_request_error", fmt.Sprintf("scripted failure %d", status))
		return
	}
	var echo []any
	for _, ev := range body.Events {
		switch ev["type"] {
		case "user.interrupt":
			echo = append(echo, s.interrupt(se, ev))
		case "user.message":
			if se.askID != "" {
				writeErr(w, 400, "invalid_request_error", "the session is waiting for a tool confirmation: only tool confirmations, tool results and interrupts are accepted")
				return
			}
			if err := checkContent(ev["content"]); err != nil {
				writeErr(w, 400, "invalid_request_error", "events.0.content: "+err.Error())
				return
			}
			echo = append(echo, s.userMessage(se, ev))
		case "user.tool_confirmation":
			result, _ := ev["result"].(string)
			s.Confirmations = append(s.Confirmations, result)
			if ev["tool_use_id"] != se.askID || se.askID == "" || (result != "allow" && result != "deny") {
				writeErr(w, 400, "invalid_request_error", "tool_use_id does not match an event waiting for a confirmation")
				return
			}
			out := map[string]any{"type": "user.tool_confirmation", "tool_use_id": se.askID, "result": result}
			if m, ok := ev["deny_message"].(string); ok {
				out["deny_message"] = m
			}
			s.add(se, out)
			echo = append(echo, out)
			s.settle(se, result)
		default:
			writeErr(w, 400, "invalid_request_error", fmt.Sprintf("the mock does not take %v events", ev["type"]))
			return
		}
	}
	if hasInterrupt(body.Events) && s.loseIntr {
		s.loseIntr = false
		writeErr(w, 500, "api_error", "Internal server error")
		return
	}
	writeJSON(w, 200, map[string]any{"data": echo})
}

func hasInterrupt(events []map[string]any) bool {
	for _, ev := range events {
		if ev["type"] == "user.interrupt" {
			return true
		}
	}
	return false
}

// interrupt stops the agent's turn (Docs, session event stream: "Interrupt
// the agent"): the message it was working on gets no answer, and the turn
// ends with session.status_idle and stop_reason end_turn. The answer echoes
// the event as queued, with processed_at null; the mock applies it at once.
// An idle session only records it.
func (s *Server) interrupt(se *Session, ev map[string]any) map[string]any {
	s.Interrupts = append(s.Interrupts, se.ID)
	out := map[string]any{"type": "user.interrupt"}
	if tid, ok := ev["session_thread_id"]; ok {
		out["session_thread_id"] = tid
	}
	id := s.add(se, out)
	if se.Status == "running" || se.Status == "rescheduling" {
		se.pending = ""
		s.finishTurn(se)
	}
	return map[string]any{"type": "user.interrupt", "id": id, "processed_at": nil}
}

func (s *Server) userMessage(se *Session, ev map[string]any) map[string]any {
	out := map[string]any{"type": "user.message", "content": ev["content"]}
	s.add(se, out)
	text := textOf(out["content"])
	n := 0
	for _, b := range blocks(out["content"]) {
		if f, ok := fileOf(b); ok {
			s.Files = append(s.Files, f)
			n++
		}
	}
	if n > 0 {
		text = strings.TrimSpace(fmt.Sprintf("%s (with %d file%s)", text, n, map[bool]string{true: "", false: "s"}[n == 1]))
	}
	s.Messages = append(s.Messages, text)
	after := s.ReplyAfter
	if strings.Contains(strings.ToLower(text), "research") {
		after = 10 * time.Minute // long enough to try Stop
	}
	se.Status, se.pending, se.replyAt = "running", text, s.Clock().Add(after)
	s.add(se, map[string]any{"type": "session.status_running"})
	return out
}

// ---------- the scripted agent ----------

func (s *Server) advance() {
	now := s.Clock()
	for _, id := range s.order {
		se := s.sessions[id]
		if se.pending == "" || se.askID != "" || now.Before(se.replyAt) {
			continue
		}
		said := se.pending
		text := strings.ToLower(said)
		se.pending = ""
		s.add(se, map[string]any{"type": "span.model_request_start"})
		s.add(se, map[string]any{"type": "agent.thinking"})
		if strings.Contains(text, "build") || strings.Contains(text, "clean") || strings.Contains(text, "deploy") {
			s.add(se, map[string]any{"type": "agent.message", "content": []any{map[string]any{"type": "text", "text": "I will clear ./build first, then rebuild."}}})
			se.askID = s.add(se, map[string]any{"type": "agent.tool_use", "name": "bash",
				"input": map[string]any{"command": "rm -rf ./build && npm run build"}, "evaluated_permission": "ask",
				"evaluation": map[string]any{"type": "always_ask"}})
			s.add(se, map[string]any{"type": "span.model_request_end", "model_usage": map[string]any{"input_tokens": 10, "output_tokens": 20}})
			s.add(se, map[string]any{"type": "session.status_idle", "stop_reason": map[string]any{"type": "requires_action", "event_ids": []string{se.askID}}})
			se.Status = "idle"
			continue
		}
		if s.fails(se, text) {
			continue
		}
		reply := "Done. Mock Claude read: " + said
		if strings.Contains(said, suggest.Ask) { // Suggest tasks (DECISIONS 260): the lines Semper reads
			reply = DemoSuggests
		}
		s.add(se, map[string]any{"type": "agent.message", "content": []any{map[string]any{"type": "text", "text": reply}}})
		s.finishTurn(se)
	}
}

// fails ends a turn without the work, in the events Claude's docs describe:
// an error that is tried again and then is not, the idle that says the
// session reached its budget, or the one that says Claude refused.
func (s *Server) fails(se *Session, text string) bool {
	reason, details := "", map[string]any(nil)
	switch {
	case strings.Contains(text, "overload"):
		for _, status := range []string{"retrying", "exhausted"} {
			s.add(se, map[string]any{"type": "session.error", "error": map[string]any{"type": "model_overloaded_error",
				"message": "The model is overloaded.", "retry_status": map[string]any{"type": status}}})
		}
		reason = "retries_exhausted"
	case strings.Contains(text, "budget"):
		reason = "budget_reached"
	case strings.Contains(text, "refuse"):
		reason, details = "refusal", map[string]any{"type": "refusal", "category": "cyber", "explanation": "This request may help someone attack a system."}
	default:
		return false
	}
	s.add(se, map[string]any{"type": "session.status_idle", "stop_reason": map[string]any{"type": reason}, "stop_details": details})
	se.Status = "idle"
	return true
}

func (s *Server) settle(se *Session, result string) {
	use := se.askID
	se.askID = ""
	se.Status = "running"
	if result == "allow" {
		s.add(se, map[string]any{"type": "agent.tool_result", "tool_use_id": use, "content": []any{map[string]any{"type": "text", "text": "built in 4.2s"}}, "is_error": false})
		s.add(se, map[string]any{"type": "agent.message", "content": []any{map[string]any{"type": "text", "text": "Rebuilt. ./build is fresh."}}})
	} else {
		s.add(se, map[string]any{"type": "agent.message", "content": []any{map[string]any{"type": "text", "text": "I did not run it. Tell me if you want another way."}}})
	}
	s.finishTurn(se)
}

func (s *Server) finishTurn(se *Session) {
	s.add(se, map[string]any{"type": "span.model_request_end", "model_usage": map[string]any{"input_tokens": 10, "output_tokens": 20}})
	s.add(se, map[string]any{"type": "session.usage"})
	s.add(se, map[string]any{"type": "session.status_idle", "stop_reason": map[string]any{"type": "end_turn"}})
	se.Status = "idle"
}

// ---------- helpers ----------

// checkContent refuses what Claude's Send Events refuses, as its docs
// describe the blocks: text of at least one character, an image as base64
// PNG, JPEG, GIF or WebP, a document as a base64 PDF or plain text.
func checkContent(v any) error {
	list := blocks(v)
	if len(list) == 0 {
		return fmt.Errorf("content: at least one block is required")
	}
	for i, b := range list {
		switch b["type"] {
		case "text":
			if t, _ := b["text"].(string); t == "" {
				return fmt.Errorf("content.%d.text: must have at least 1 character", i)
			}
		case "image", "document":
			if _, ok := fileOf(b); !ok {
				return fmt.Errorf("content.%d.source: not a source this mock takes", i)
			}
		default:
			return fmt.Errorf("content.%d.type: %v is not a user message block", i, b["type"])
		}
	}
	return nil
}

func blocks(v any) []map[string]any {
	raw, _ := v.([]any)
	out := make([]map[string]any, 0, len(raw))
	for _, b := range raw {
		if m, ok := b.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

// fileOf decodes an image or document block, or says it is not one.
func fileOf(b map[string]any) (File, bool) {
	src, _ := b["source"].(map[string]any)
	typ, _ := b["type"].(string)
	mt, _ := src["media_type"].(string)
	data, _ := src["data"].(string)
	title, _ := b["title"].(string)
	if data == "" {
		return File{}, false
	}
	switch {
	case typ == "image" && src["type"] == "base64" && (mt == "image/png" || mt == "image/jpeg" || mt == "image/gif" || mt == "image/webp"),
		typ == "document" && src["type"] == "base64" && mt == "application/pdf":
		d, err := base64.StdEncoding.DecodeString(data)
		if err != nil {
			return File{}, false
		}
		return File{Type: typ, MediaType: mt, Title: title, Data: d}, true
	case typ == "document" && src["type"] == "text" && mt == "text/plain":
		return File{Type: typ, MediaType: mt, Title: title, Data: []byte(data)}, true
	}
	return File{}, false
}

func textOf(v any) string {
	list, _ := v.([]any)
	var parts []string
	for _, b := range list {
		if m, ok := b.(map[string]any); ok && m["type"] == "text" {
			if t, ok := m["text"].(string); ok {
				parts = append(parts, t)
			}
		}
	}
	return strings.Join(parts, "\n")
}

func first(q map[string][]string, k string) string {
	if v := q[k]; len(v) > 0 {
		return v[0]
	}
	return ""
}

// writePage answers one page of a list with the page/next_page cursor
// scheme: the cursor is opaque to the client ("page_<offset>").
func writePage(w http.ResponseWriter, all []any, q map[string][]string, def, max int) {
	limit, err := strconv.Atoi(first(q, "limit"))
	if err != nil || limit <= 0 {
		limit = def
	}
	if limit > max {
		limit = max
	}
	offset := 0
	if p := first(q, "page"); p != "" {
		n, err := strconv.Atoi(strings.TrimPrefix(p, "page_"))
		if err != nil || !strings.HasPrefix(p, "page_") || n < 0 {
			writeErr(w, 400, "invalid_request_error", "page: invalid cursor")
			return
		}
		offset = n
	}
	end := offset + limit
	if end > len(all) {
		end = len(all)
	}
	page := []any{}
	if offset < len(all) {
		page = all[offset:end]
	}
	var next any
	if end < len(all) {
		next = "page_" + strconv.Itoa(end)
	}
	writeJSON(w, 200, map[string]any{"data": page, "next_page": next})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// writeErr writes Anthropic's error envelope.
func writeErr(w http.ResponseWriter, status int, typ, msg string) {
	if status == 429 {
		w.Header().Set("Retry-After", "1")
	}
	writeJSON(w, status, map[string]any{"type": "error", "error": map[string]any{"type": typ, "message": msg}, "request_id": "req_mock"})
}
