// Package askmock is a fake Anthropic Messages API on loopback, for Ask
// Semper's tests and `semper serve --provider mock --ask-model-fake`. It
// speaks the streamed Messages API as docs/CLAUDE_API.md describes it
// (server-sent events, tool_use and thinking blocks) and answers either
// recorded turns, in order, or a small scripted brain that reads Semper's
// tool results and writes an answer from them. It never calls a real model.
package askmock

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Key is the fake's API key. It is not a secret.
const Key = "sk-ant-fake-ask-semper-key"

// FakeModel is the model the brain says answered.
const FakeModel = "fake-model"

// Turn is one recorded answer.
type Turn struct {
	Text     string
	Calls    []Call
	Stop     string // "end_turn" (default), "tool_use", "max_tokens", "refusal"
	Thinking bool   // start with a thinking block, as adaptive thinking does
	Model    string // default FakeModel
	// Tokens are the turn's input and output; defaults 1000 and 100.
	In, Out int
	// Delay holds the answer back, to test a timeout.
	Delay time.Duration
	// BadDelta sends a delta of a type Semper does not know.
	BadDelta bool
	// Searches are web searches Claude made itself, each with its result.
	Searches []string
	// Container is the id of the container those ran in.
	Container string
	// Declined is what the model asked for wrote before it declined, when
	// another model then went on with the turn (the fallbacks parameter).
	Declined string
}

// Call is one tool_use block.
type Call struct {
	ID    string
	Name  string
	Input string // JSON, sent in two input_json_delta pieces
}

// Server is the fake API.
type Server struct {
	srv *httptest.Server

	mu       sync.Mutex
	turns    []Turn
	brain    func(req map[string]any) Turn
	requests []map[string]any
	headers  []http.Header
	status   int
	errBody  string
	once     bool // the failure is for one call
}

// New starts the fake with recorded turns. With none, the brain answers.
func New(turns ...Turn) *Server { return start(&Server{turns: turns, brain: Brain}) }

// NewThinking starts the fake with a brain of the caller's own.
func NewThinking(brain func(req map[string]any) Turn) *Server { return start(&Server{brain: brain}) }

func start(s *Server) *Server {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/messages", s.messages)
	mux.HandleFunc("GET /v1/models/{id}", s.model)
	s.srv = httptest.NewServer(mux)
	return s
}

// URL is the fake's base URL.
func (s *Server) URL() string { return s.srv.URL }

// Close stops the fake.
func (s *Server) Close() { s.srv.Close() }

// Fail makes every later call answer with status and the error body.
func (s *Server) Fail(status int, body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status, s.errBody, s.once = status, body, false
}

// FailOnce makes the next call answer with status and the error body.
func (s *Server) FailOnce(status int, body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status, s.errBody, s.once = status, body, true
}

// Requests are the bodies of every Messages call so far, decoded.
func (s *Server) Requests() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]map[string]any(nil), s.requests...)
}

// Headers are the headers of every Messages call so far.
func (s *Server) Headers() []http.Header {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]http.Header(nil), s.headers...)
}

func (s *Server) authorized(w http.ResponseWriter, r *http.Request) bool {
	s.mu.Lock()
	status, body := s.status, s.errBody
	if s.once {
		s.status, s.once = 0, false
	}
	s.mu.Unlock()
	if status != 0 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		fmt.Fprint(w, body)
		return false
	}
	if r.Header.Get("X-Api-Key") != Key {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`)
		return false
	}
	return true
}

func (s *Server) model(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(w, r) {
		return
	}
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprintf(w, `{"type":"model","id":%q,"display_name":"Fake"}`, r.PathValue("id"))
}

func (s *Server) messages(w http.ResponseWriter, r *http.Request) {
	var req map[string]any
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	s.requests = append(s.requests, req)
	s.headers = append(s.headers, r.Header.Clone())
	s.mu.Unlock()
	if !s.authorized(w, r) {
		return // a refused call uses up no turn
	}
	why := badTool(req)
	if why == "" {
		why = badBlock(req)
	}
	if why != "" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"type": "error", "error": map[string]string{"type": "invalid_request_error", "message": why}})
		return
	}
	var t Turn
	s.mu.Lock()
	scripted := len(s.turns) > 0
	if scripted {
		t, s.turns = s.turns[0], s.turns[1:]
	}
	s.mu.Unlock()
	if !scripted {
		t = s.brain(req)
	}
	if t.Delay > 0 {
		select {
		case <-time.After(t.Delay):
		case <-r.Context().Done():
			return
		}
	}
	write(w, req, t)
}

var (
	toolName  = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)
	inputName = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,64}$`)
)

// badTool is what the Messages API says of the first tool it refuses, or "".
// One such tool refuses the whole request.
func badTool(req map[string]any) string {
	tools, _ := req["tools"].([]any)
	names := map[string]bool{}
	for i, t := range tools {
		tool, _ := t.(map[string]any)
		name, _ := tool["name"].(string)
		if names[name] {
			return "tools: Tool names must be unique."
		}
		names[name] = true
		if kind, _ := tool["type"].(string); kind != "" && kind != "custom" {
			continue // one of Anthropic's own
		}
		at := fmt.Sprintf("tools.%d.custom.", i)
		if !toolName.MatchString(name) {
			return at + "name: String should match pattern '" + toolName.String() + "'"
		}
		schema, _ := tool["input_schema"].(map[string]any)
		if schema["type"] != "object" {
			return at + "input_schema.type: Field required"
		}
		for _, word := range []string{"oneOf", "allOf", "anyOf"} {
			if _, has := schema[word]; has {
				return at + "input_schema: input_schema does not support oneOf, allOf, or anyOf at the top level"
			}
		}
		props, _ := schema["properties"].(map[string]any)
		for k := range props {
			if !inputName.MatchString(k) {
				return at + "input_schema.properties: Property keys should match pattern '" + inputName.String() + "'"
			}
		}
	}
	return ""
}

// badBlock is what the Messages API says of the first block a person's
// message holds that it does not take, or "".
func badBlock(req map[string]any) string {
	msgs, _ := req["messages"].([]any)
	var look func(at string, content any) string
	look = func(at string, content any) string {
		list, _ := content.([]any)
		for i, b := range list {
			block, _ := b.(map[string]any)
			at := fmt.Sprintf("%s.content.%d", at, i)
			source, _ := block["source"].(map[string]any)
			data, _ := source["data"].(string)
			how, _ := source["type"].(string)
			media, _ := source["media_type"].(string)
			switch block["type"] {
			case "image", "document":
				kinds := map[string]string{"image/png": "\x89PNG", "image/jpeg": "\xff\xd8", "image/gif": "GIF8", "image/webp": "RIFF"}
				if block["type"] == "document" {
					kinds = map[string]string{"application/pdf": "%PDF-"}
				}
				if block["type"] == "document" && how == "text" {
					if media != "text/plain" || data == "" {
						return at + ".document.source.text: Input should be text/plain"
					}
					continue
				}
				start, known := kinds[media]
				if !known || how != "base64" {
					return at + ".source.base64.media_type: Input should be another type"
				}
				raw, err := base64.StdEncoding.DecodeString(data)
				if err != nil || !strings.HasPrefix(string(raw), start) {
					return at + ".source.base64: The " + fmt.Sprint(block["type"]) + " specified was not valid."
				}
			case "tool_result":
				if why := look(at+".tool_result", block["content"]); why != "" {
					return why
				}
			case "text":
			default:
				return fmt.Sprintf("%s: Input tag '%v' found using 'type' does not match any of the expected tags", at, block["type"])
			}
		}
		return ""
	}
	for i, m := range msgs {
		if m, _ := m.(map[string]any); m["role"] == "user" {
			if why := look(fmt.Sprintf("messages.%d", i), m["content"]); why != "" {
				return why
			}
		}
	}
	return ""
}

// write sends one turn as the streamed Messages API sends a message.
func write(w http.ResponseWriter, req map[string]any, t Turn) {
	w.Header().Set("Content-Type", "text/event-stream")
	fl, _ := w.(http.Flusher)
	send := func(name string, v any) {
		b, _ := json.Marshal(v)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, b)
		if fl != nil {
			fl.Flush()
		}
	}
	model := t.Model
	if model == "" {
		model = FakeModel
	}
	in, out := t.In, t.Out
	if in == 0 {
		in = 1000
	}
	if out == 0 {
		out = 100
	}
	stop := t.Stop
	if stop == "" {
		stop = "end_turn"
		if len(t.Calls) > 0 {
			stop = "tool_use"
		}
	}
	var container any
	if t.Container != "" {
		container = map[string]any{"id": t.Container, "expires_at": time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339)}
	}
	send("message_start", map[string]any{"type": "message_start", "message": map[string]any{
		"id": "msg_fake", "type": "message", "role": "assistant", "model": model, "content": []any{}, "container": container,
		"usage": map[string]any{"input_tokens": in / 2, "cache_read_input_tokens": in - in/2, "cache_creation_input_tokens": 0, "output_tokens": 1},
	}})
	fmt.Fprint(w, "event: ping\ndata: {\"type\": \"ping\"}\n\n")
	i := 0
	if t.Declined != "" {
		for _, b := range []map[string]any{
			{"type": "thinking", "thinking": "", "signature": "sig-declined"},
			{"type": "text", "text": t.Declined},
			{"type": "server_tool_use", "id": "srvtoolu_declined", "name": "web_search", "input": map[string]any{"query": "never searched"}},
			{"type": "tool_use", "id": "toolu_declined", "name": "tracker__create_issue", "input": map[string]any{}},
			{"type": "fallback", "from": map[string]any{"model": req["model"]}, "to": map[string]any{"model": model}},
		} {
			send("content_block_start", map[string]any{"type": "content_block_start", "index": i, "content_block": b})
			send("content_block_stop", map[string]any{"type": "content_block_stop", "index": i})
			i++
		}
	}
	if t.Thinking {
		send("content_block_start", map[string]any{"type": "content_block_start", "index": i, "content_block": map[string]any{"type": "thinking", "thinking": "", "signature": ""}})
		send("content_block_delta", map[string]any{"type": "content_block_delta", "index": i, "delta": map[string]any{"type": "signature_delta", "signature": "sig-fake-" + fmt.Sprint(i)}})
		send("content_block_stop", map[string]any{"type": "content_block_stop", "index": i})
		i++
	}
	for n, q := range t.Searches {
		id := fmt.Sprintf("srvtoolu_fake_%d", n+1)
		in, _ := json.Marshal(map[string]string{"query": q})
		send("content_block_start", map[string]any{"type": "content_block_start", "index": i, "content_block": map[string]any{"type": "server_tool_use", "id": id, "name": "web_search", "input": map[string]any{}}})
		send("content_block_delta", map[string]any{"type": "content_block_delta", "index": i, "delta": map[string]any{"type": "input_json_delta", "partial_json": string(in)}})
		send("content_block_stop", map[string]any{"type": "content_block_stop", "index": i})
		send("content_block_start", map[string]any{"type": "content_block_start", "index": i + 1, "content_block": map[string]any{"type": "web_search_tool_result", "tool_use_id": id,
			"content": []any{map[string]any{"type": "web_search_result", "url": "https://example.com/" + strings.ReplaceAll(q, " ", "-"), "title": q, "encrypted_content": "ZmFrZQ=="}}}})
		send("content_block_stop", map[string]any{"type": "content_block_stop", "index": i + 1})
		i += 2
	}
	if t.Text != "" {
		send("content_block_start", map[string]any{"type": "content_block_start", "index": i, "content_block": map[string]any{"type": "text", "text": ""}})
		for _, piece := range pieces(t.Text, 14) {
			send("content_block_delta", map[string]any{"type": "content_block_delta", "index": i, "delta": map[string]any{"type": "text_delta", "text": piece}})
		}
		if t.BadDelta {
			send("content_block_delta", map[string]any{"type": "content_block_delta", "index": i, "delta": map[string]any{"type": "brand_new_delta"}})
		}
		send("content_block_stop", map[string]any{"type": "content_block_stop", "index": i})
		i++
	}
	for _, c := range t.Calls {
		send("content_block_start", map[string]any{"type": "content_block_start", "index": i, "content_block": map[string]any{"type": "tool_use", "id": c.ID, "name": c.Name, "input": map[string]any{}}})
		half := len(c.Input) / 2
		for _, piece := range []string{c.Input[:half], c.Input[half:]} {
			send("content_block_delta", map[string]any{"type": "content_block_delta", "index": i, "delta": map[string]any{"type": "input_json_delta", "partial_json": piece}})
		}
		send("content_block_stop", map[string]any{"type": "content_block_stop", "index": i})
		i++
	}
	send("message_delta", map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": stop}, "usage": map[string]any{"output_tokens": out}})
	send("message_stop", map[string]any{"type": "message_stop"})
}

func pieces(s string, n int) []string {
	var out []string
	r := []rune(s)
	for len(r) > n {
		out = append(out, string(r[:n]))
		r = r[n:]
	}
	return append(out, string(r))
}

// The brain: a fake model that reads what Semper's tools returned and
// answers from it, so the demo shows the whole path. Turn 1 reads the agents
// and searches the question's words; turn 2 reads the best run found; turn 3
// answers in two sentences and cites what it read.

var stop = map[string]bool{"a": true, "an": true, "the": true, "are": true, "is": true, "was": true, "were": true, "we": true, "i": true,
	"you": true, "on": true, "for": true, "of": true, "to": true, "in": true, "and": true, "or": true, "what": true, "who": true,
	"did": true, "do": true, "does": true, "about": true, "any": true, "anything": true, "working": true, "it": true, "this": true,
	"that": true, "with": true, "has": true, "have": true, "my": true, "our": true, "agents": true, "agent": true, "how": true, "ask": true}

var word = regexp.MustCompile(`[\p{L}\p{N}]+`)

// Brain answers one request.
func Brain(req map[string]any) Turn {
	msgs, _ := req["messages"].([]any)
	question := ""
	var results []map[string]any
	for _, m := range msgs {
		mm, _ := m.(map[string]any)
		switch c := mm["content"].(type) {
		case string:
			if i := strings.Index(c, "Question: "); i >= 0 {
				question = c[i+len("Question: "):]
			}
		case []any:
			for _, b := range c {
				bb, _ := b.(map[string]any)
				if bb["type"] != "tool_result" {
					continue
				}
				var res map[string]any
				if s, ok := bb["content"].(string); ok && json.Unmarshal([]byte(s), &res) == nil {
					results = append(results, res)
				}
			}
		}
	}
	var words []string
	for _, w := range word.FindAllString(strings.ToLower(question), -1) {
		if !stop[w] && len(w) > 1 {
			words = append(words, w)
		}
	}
	if len(words) == 0 {
		words = []string{"semper"}
	}
	switch len(results) {
	case 0:
		in, _ := json.Marshal(map[string]string{"words": strings.Join(words, " "), "since": "14d"})
		return Turn{Thinking: true, Calls: []Call{{ID: "toolu_fake_1", Name: "list_agents", Input: "{}"}, {ID: "toolu_fake_2", Name: "search", Input: string(in)}}}
	case 2:
		hits, _ := results[1]["results"].([]any)
		for _, h := range hits {
			hh, _ := h.(map[string]any)
			ref, _ := hh["ref"].(string)
			if run, ok := hh["run"].(string); ok {
				ref = run
			}
			if strings.HasPrefix(ref, "run") {
				return Turn{Thinking: true, Calls: []Call{{ID: "toolu_fake_3", Name: "get_run", Input: fmt.Sprintf(`{"run": %q}`, ref)}}}
			}
		}
		return Turn{Thinking: true, Text: "Semper has not seen anything about that in the last two weeks: no message or report mentions it.\nSources: none"}
	}
	return answer(results)
}

func answer(results []map[string]any) Turn {
	run := results[len(results)-1]
	var hits []any
	if len(results) > 1 {
		hits, _ = results[1]["results"].([]any)
	}
	agent, _ := run["agent"].(string)
	ref, _ := run["ref"].(string)
	summary, _ := run["summary"].(string)
	state, _ := run["state"].(string)
	when, _ := run["ended"].(string)
	if when == "" {
		when, _ = run["last_active"].(string)
	}
	at := ""
	if t, err := time.Parse(time.RFC3339, when); err == nil {
		at = " at " + t.Format("15:04")
	}
	cites := []string{ref}
	var msgRef string
	for _, h := range hits {
		hh, _ := h.(map[string]any)
		if r, _ := hh["ref"].(string); strings.HasPrefix(r, "msg") && msgRef == "" {
			msgRef = r
			cites = append(cites, r)
		}
	}
	var b strings.Builder
	if summary != "" {
		fmt.Fprintf(&b, "Yes. %s worked on it%s: %s", agent, at, strings.TrimSuffix(summary, "."))
		b.WriteString(".")
	} else {
		fmt.Fprintf(&b, "%s has a run about it%s, but it ended without a report.", agent, at)
	}
	if state == "working now" {
		b.WriteString(" That run is still open.")
	} else if n := len(hits); n > 1 {
		fmt.Fprintf(&b, " %d more messages and reports mention it.", n-1)
	}
	b.WriteString("\nSources: " + strings.Join(cites, ", "))
	return Turn{Thinking: true, Text: b.String(), In: 2400, Out: 180}
}
