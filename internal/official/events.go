package official

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/dalton-hq/semper/internal/provider/connector"
)

// Events answers MCP Events' three methods for a platform that wakes its
// agents (OpenAI dots, DECISIONS 201), on the same authenticated path as
// its tools. grant is the OAuth grant the call came with: a subscription
// belongs to it, and revoking the grant ends it.
type Events interface {
	List(ctx context.Context) (any, *RPCError)
	Subscribe(ctx context.Context, grant string, params json.RawMessage) (any, *RPCError)
	Unsubscribe(ctx context.Context, grant string, params json.RawMessage) (any, *RPCError)
}

// RPCError is a JSON-RPC error, as MCP Events' methods answer one.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func (e *RPCError) Error() string { return e.Message }

// JSON-RPC's own error codes.
const (
	CodeInvalidParams  = -32602
	CodeInternal       = -32603
	CodeMethodNotFound = -32601
)

// Methods MCP Events adds.
const (
	MethodEventsList        = "events/list"
	MethodEventsSubscribe   = "events/subscribe"
	MethodEventsUnsubscribe = "events/unsubscribe"
	MethodEventsPoll        = "events/poll"
)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// serveWithEvents answers MCP Events' methods itself and hands every other
// message to the SDK, adding the events capability to what the server says
// it can do. The SDK knows nothing of events: its capabilities have no
// field for them, and it refuses methods it does not know.
func (s *Server) serveWithEvents(w http.ResponseWriter, r *http.Request, p connector.Platform, grant string) int {
	req, status := readCall(w, r)
	if status != 0 {
		return status
	}
	switch req.Method {
	case MethodEventsList, MethodEventsSubscribe, MethodEventsUnsubscribe:
		s.answerEvents(w, r.Context(), req, grant)
		s.opt.Logger.Info("mcp call", "platform", p.ID, "method", req.Method)
	case "initialize", "server/discover":
		s.serveChanged(w, r, p, withEventsCapability)
	default:
		s.handlers[p.ID].ServeHTTP(w, r)
	}
	return 0
}

// readCall reads the JSON-RPC message r carries and puts the body back for
// the SDK. A body that is no message is the SDK's to refuse. status is not 0
// when the body could not be read and w has the answer.
func readCall(w http.ResponseWriter, r *http.Request) (req rpcRequest, status int) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			http.Error(w, "That call is too large for Semper.", http.StatusRequestEntityTooLarge)
			return req, http.StatusRequestEntityTooLarge
		}
		http.Error(w, "Semper could not read the call.", http.StatusBadRequest)
		return req, http.StatusBadRequest
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	if json.Unmarshal(body, &req) != nil {
		req = rpcRequest{}
	}
	return req, 0
}

// serveChanged hands r to the SDK and changes its JSON answer before it goes.
func (s *Server) serveChanged(w http.ResponseWriter, r *http.Request, p connector.Platform, change func([]byte) []byte) {
	buf := &buffered{header: http.Header{}}
	s.handlers[p.ID].ServeHTTP(buf, r)
	out := buf.body.Bytes()
	if strings.HasPrefix(buf.header.Get("Content-Type"), "application/json") {
		out = change(out)
	}
	for k, v := range buf.header {
		w.Header()[k] = v
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(out)))
	w.WriteHeader(buf.statusOr200())
	_, _ = w.Write(out)
}

func (s *Server) answerEvents(w http.ResponseWriter, ctx context.Context, req rpcRequest, grant string) {
	if len(req.ID) == 0 { // a notification: nothing to answer
		w.WriteHeader(http.StatusAccepted)
		return
	}
	var res any
	var rerr *RPCError
	switch req.Method {
	case MethodEventsList:
		res, rerr = s.opt.Events.List(ctx)
	case MethodEventsSubscribe:
		res, rerr = s.opt.Events.Subscribe(ctx, grant, req.Params)
	case MethodEventsUnsubscribe:
		res, rerr = s.opt.Events.Unsubscribe(ctx, grant, req.Params)
	}
	answerRPC(w, req, res, rerr)
}

// answerRPC writes a JSON-RPC answer: res, or rerr when there is one.
func answerRPC(w http.ResponseWriter, req rpcRequest, res any, rerr *RPCError) {
	out := map[string]any{"jsonrpc": "2.0", "id": req.ID}
	if rerr != nil {
		out["error"] = rerr
	} else {
		out["result"] = res
	}
	b, err := json.Marshal(out)
	if err != nil {
		b, _ = json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": RPCError{Code: CodeInternal, Message: "Semper could not write its answer."}})
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(b)
}

// withEventsCapability adds "events": {} to a result's capabilities, as
// MCP Events asks a server to advertise it. Anything it cannot read is
// left as it was.
func withEventsCapability(b []byte) []byte {
	return withCapability(b, func(caps map[string]json.RawMessage) error {
		caps["events"] = json.RawMessage(`{}`)
		return nil
	})
}

// withCapability changes the capabilities a result names.
func withCapability(b []byte, add func(map[string]json.RawMessage) error) []byte {
	var msg map[string]json.RawMessage
	if json.Unmarshal(b, &msg) != nil || msg["result"] == nil {
		return b
	}
	var result map[string]json.RawMessage
	if json.Unmarshal(msg["result"], &result) != nil {
		return b
	}
	caps := map[string]json.RawMessage{}
	if raw, ok := result["capabilities"]; ok && json.Unmarshal(raw, &caps) != nil {
		return b
	}
	if add(caps) != nil {
		return b
	}
	var err error
	if result["capabilities"], err = json.Marshal(caps); err != nil {
		return b
	}
	if msg["result"], err = json.Marshal(result); err != nil {
		return b
	}
	out, err := json.Marshal(msg)
	if err != nil {
		return b
	}
	return out
}

// buffered keeps a response so it can be changed before it is sent.
type buffered struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (b *buffered) Header() http.Header         { return b.header }
func (b *buffered) Write(p []byte) (int, error) { return b.body.Write(p) }
func (b *buffered) WriteHeader(status int)      { b.status = status }
func (b *buffered) statusOr200() int {
	if b.status == 0 {
		return http.StatusOK
	}
	return b.status
}
