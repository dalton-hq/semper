// Package routinesmock is a fake Claude Code routine fire endpoint on
// loopback, for tests and `semper serve --provider mock`. It speaks the shapes
// in docs/CLAUDE_API.md 6: POST /v1/claude_code/routines/{id}/fire with the
// routine's own bearer token, an optional "text", and a routine_fire answer
// with the new session's id and URL. It never contacts anything.
package routinesmock

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"unicode/utf8"
)

// Fire is one start the server took.
type Fire struct {
	Routine, Text string
}

// Server is the fake endpoint.
type Server struct {
	srv *httptest.Server

	mu       sync.Mutex
	tokens   map[string]string // routine id: its token
	paused   map[string]bool
	limit    map[string]int // fires left before 429; absent means no limit
	failNext []int
	loseNext bool
	n        int

	// Fires is every start the server took, for tests that check Semper never
	// starts a routine twice for one message.
	Fires []Fire
}

// NewServer starts an empty server on a loopback port.
func NewServer() *Server {
	s := &Server{tokens: map[string]string{}, paused: map[string]bool{}, limit: map[string]int{}}
	s.srv = httptest.NewServer(http.HandlerFunc(s.serve))
	return s
}

// URL is the server's base URL.
func (s *Server) URL() string { return s.srv.URL }

// Close stops the server.
func (s *Server) Close() { s.srv.Close() }

// AddRoutine adds a routine with its token.
func (s *Server) AddRoutine(id, token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tokens[id] = token
}

// Pause pauses a routine: a fire is refused with 400.
func (s *Server) Pause(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.paused[id] = true
}

// Limit lets a routine take n more fires, then answers 429.
func (s *Server) Limit(id string, n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.limit[id] = n
}

// FailNext makes the next call fail with this status before it does anything.
func (s *Server) FailNext(status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failNext = append(s.failNext, status)
}

// LoseNextAnswer makes the next fire start the routine and then answer 500,
// as when the answer is lost on the way back.
func (s *Server) LoseNextAnswer() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loseNext = true
}

// Count is how many fires the server took.
func (s *Server) Count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.Fires)
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rest, ok := strings.CutPrefix(r.URL.Path, "/v1/claude_code/routines/")
	id, tail, _ := strings.Cut(rest, "/")
	if !ok || tail != "fire" || r.Method != http.MethodPost {
		writeErr(w, 404, "not_found_error", "Not Found")
		return
	}
	if r.Header.Get("Anthropic-Version") == "" {
		writeErr(w, 400, "invalid_request_error", "anthropic-version: header is required")
		return
	}
	if len(s.failNext) > 0 {
		status := s.failNext[0]
		s.failNext = s.failNext[1:]
		writeErr(w, status, "api_error", fmt.Sprintf("scripted failure %d", status))
		return
	}
	token, known := s.tokens[id]
	if !known {
		writeErr(w, 404, "not_found_error", "routine not found")
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+token {
		writeErr(w, 401, "authentication_error", "the token does not match this routine")
		return
	}
	var body struct {
		Text string `json:"text"`
	}
	if r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, 400, "invalid_request_error", "the body is not JSON")
			return
		}
	}
	switch {
	case utf8.RuneCountInString(body.Text) > 65536:
		writeErr(w, 400, "invalid_request_error", "text: at most 65,536 characters")
		return
	case s.paused[id]:
		writeErr(w, 400, "invalid_request_error", "this routine is paused")
		return
	}
	if left, ok := s.limit[id]; ok {
		if left <= 0 {
			w.Header().Set("Retry-After", "1800")
			writeErr(w, 429, "rate_limit_error", "hourly fire limit reached for this routine")
			return
		}
		s.limit[id] = left - 1
	}
	s.Fires = append(s.Fires, Fire{Routine: id, Text: body.Text})
	s.n++
	session := fmt.Sprintf("session_mock%04d", s.n)
	if s.loseNext {
		s.loseNext = false
		writeErr(w, 500, "api_error", "Internal server error")
		return
	}
	writeJSON(w, 200, map[string]any{"type": "routine_fire", "claude_code_session_id": session,
		"claude_code_session_url": "https://claude.ai/code/" + session})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, typ, msg string) {
	writeJSON(w, status, map[string]any{"type": "error", "error": map[string]any{"type": typ, "message": msg}})
}
