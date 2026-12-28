package official

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/connector"
	"github.com/dalton-hq/semper/internal/provider/grokofficial/normalize"
)

// A Rakazo bot can watch an MCP server for a change: Rakazo asks the server
// at an interval the person picks, and runs the bot when something is new
// (https://rakazo.com/docs/routines/, DECISIONS 337). It asks with MCP
// Events' poll. So Semper's words can start a run there with no key and no
// call out: Rakazo asks whether something waits for the bot, and Semper
// says yes or no, never the words. Asking hands nothing over, writes nothing
// and adds no agent.

// EventAnswersWaiting is Semper's one event.
const EventAnswersWaiting = "answers_waiting"

// EventsExtension is what a server that has MCP Events says it can do, in
// the protocol Rakazo speaks (2026-07-28).
const EventsExtension = "io.modelcontextprotocol/events"

// AnswersWaiting is the event as events/list gives it. delivery is how the
// platform gets it: webhook or poll.
func AnswersWaiting(delivery string) map[string]any {
	return map[string]any{
		"name": EventAnswersWaiting,
		"description": "The person sent you a message or answered your question in Semper. " +
			"Call semper_answers with the name you check in with to get it, then act on it. The event carries no words of theirs.",
		"delivery": []string{delivery},
		"inputSchema": map[string]any{"type": "object", "additionalProperties": false, "required": []string{"agent"},
			"properties": map[string]any{"agent": map[string]any{"type": "string", "description": "the short name you check in with, like blog"}}},
		"payloadSchema": map[string]any{"type": "object", "required": []string{"agent"},
			"properties": map[string]any{"agent": map[string]any{"type": "string", "description": "the name of the agent whose words wait"}}},
	}
}

// serveWatch answers events/list and events/poll itself, and hands every
// other message to the SDK, saying in server/discover that it has them.
func (s *Server) serveWatch(w http.ResponseWriter, r *http.Request, p connector.Platform, grant string) int {
	req, status := readCall(w, r)
	if status != 0 {
		return status
	}
	var res any
	var rerr *RPCError
	switch req.Method {
	case MethodEventsList:
		res = map[string]any{"resultType": "complete", "events": []any{AnswersWaiting("poll")}}
	case MethodEventsPoll:
		res, rerr = s.poll(r.Context(), p, grant, req.Params)
	case "server/discover":
		s.serveChanged(w, r, p, withEventsExtension)
		return 0
	default:
		s.handlers[p.ID].ServeHTTP(w, r)
		return 0
	}
	s.opt.Logger.Debug("mcp call", "platform", p.ID, "method", req.Method) // every few minutes, all day
	if len(req.ID) == 0 {                                                  // a notification: nothing to answer
		w.WriteHeader(http.StatusAccepted)
		return 0
	}
	answerRPC(w, req, res, rerr)
	return 0
}

type pollParams struct {
	Name      string `json:"name"`
	Arguments struct {
		Agent string `json:"agent"`
	} `json:"arguments"`
	Cursor   *string `json:"cursor"`
	MaxAgeMS int64   `json:"maxAgeMs"`
}

type pollEvent struct {
	EventID   string            `json:"eventId"`
	Name      string            `json:"name"`
	Timestamp string            `json:"timestamp"`
	Data      map[string]string `json:"data"`
}

type pollResult struct {
	ResultType string      `json:"resultType"`
	Events     []pollEvent `json:"events"`
	Cursor     string      `json:"cursor"`
	Truncated  bool        `json:"truncated,omitempty"`
	HasMore    bool        `json:"hasMore"`
}

// poll says whether words came for an agent since the cursor and still wait.
// All of them are one event: one run picks them all up. The first look, with
// no cursor, only says where the watch begins.
func (s *Server) poll(ctx context.Context, p connector.Platform, grant string, raw json.RawMessage) (any, *RPCError) {
	bad := func(msg string) (any, *RPCError) { return nil, &RPCError{Code: CodeInvalidParams, Message: msg} }
	broken := func(err error) (any, *RPCError) {
		s.opt.Logger.Warn("a watch could not be answered", "platform", p.ID, "err", err)
		return nil, &RPCError{Code: CodeInternal, Message: "Semper could not read what waits. Ask again later."}
	}
	var in pollParams
	if json.Unmarshal(raw, &in) != nil {
		return bad("params are not the shape events/poll takes")
	}
	if in.Name != EventAnswersWaiting {
		return bad("Semper has one event: " + EventAnswersWaiting)
	}
	agent, err := normalize.AgentKey(in.Arguments.Agent)
	if err != nil {
		return bad("arguments.agent: give the short name you check in with, like blog")
	}
	var from mark
	if in.Cursor != nil {
		var ok bool
		if from, ok = readMark(*in.Cursor); !ok {
			return bad("cursor is not one Semper gave")
		}
	}
	if names := s.namesOn(p); names != nil {
		taken, err := names.NameTaken(ctx, p.ID, grant, agent)
		if err != nil {
			return broken(err)
		}
		if taken {
			return bad("Another connection to Semper uses the name " + agent + ". Watch the name you check in with.")
		}
	}
	entry, at, waits, err := s.opt.Chats.Newest(ctx, p.ID, agent)
	if err != nil {
		return broken(err)
	}
	out := pollResult{ResultType: "complete", Events: []pollEvent{}, Cursor: from.String()}
	last := markOf(entry, at)
	if !waits || !last.after(from) {
		return out, nil
	}
	out.Cursor = last.String()
	switch {
	case in.Cursor == nil:
	case in.MaxAgeMS > 0 && s.opt.Now().Sub(at) > time.Duration(min(in.MaxAgeMS, maxAgeCap))*time.Millisecond:
		out.Truncated = true
	default:
		out.Events = append(out.Events, pollEvent{EventID: eventID(p.ID, agent, entry), Name: EventAnswersWaiting,
			Timestamp: at.UTC().Format(time.RFC3339Nano), Data: map[string]string{"agent": agent}})
	}
	return out, nil
}

const maxAgeCap = 366 * 24 * 60 * 60 * 1000 // ms: longer is as good as no limit

// mark is a place in what Semper holds for an agent: when the newest message
// came, and which it was, for two in one millisecond.
type mark struct {
	ms  int64
	tag string
}

var markRe = regexp.MustCompile(`^(\d{1,15})(?:\.([0-9a-f]{12}))?$`)

func markOf(entryID string, at time.Time) mark {
	sum := sha256.Sum256([]byte(entryID))
	return mark{ms: at.UnixMilli(), tag: hex.EncodeToString(sum[:6])}
}

func (m mark) String() string {
	if m.tag == "" {
		return strconv.FormatInt(m.ms, 10)
	}
	return strconv.FormatInt(m.ms, 10) + "." + m.tag
}

func (m mark) after(from mark) bool { return m.ms > from.ms || m.ms == from.ms && m.tag != from.tag }

func readMark(s string) (mark, bool) {
	g := markRe.FindStringSubmatch(s)
	if g == nil {
		return mark{}, false
	}
	ms, err := strconv.ParseInt(g[1], 10, 64)
	return mark{ms: ms, tag: g[2]}, err == nil
}

// eventID is deterministic: the same words give the same event, so a look
// that is repeated starts nothing new.
func eventID(p provider.ID, agent, entryID string) string {
	sum := sha256.Sum256([]byte(string(p) + "\x00" + agent + "\x00" + entryID))
	return "evt_" + hex.EncodeToString(sum[:12])
}

// withEventsExtension adds MCP Events to the extensions a server/discover
// answer names.
func withEventsExtension(b []byte) []byte {
	return withCapability(b, func(caps map[string]json.RawMessage) error {
		ext := map[string]json.RawMessage{}
		if raw, ok := caps["extensions"]; ok {
			if err := json.Unmarshal(raw, &ext); err != nil {
				return err
			}
		}
		ext[EventsExtension] = json.RawMessage(`{}`)
		var err error
		caps["extensions"], err = json.Marshal(ext)
		return err
	})
}
