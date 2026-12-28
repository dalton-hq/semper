package codexapp

import (
	"encoding/json"
	"slices"
	"strconv"
)

// Event is what Codex said by itself, as far as Semper goes by it.
type Event struct {
	Kind   Kind
	Turn   string // the turn it is about, when it says so
	Text   string // KindWrites, KindSaid
	Model  string // KindModel
	Item   string // KindSaid: the message's id. KindBeyond: what it tried
	Call   Call   // KindCall
	Usage  Usage  // KindUsage
	Status string // KindEnd: Completed, Interrupted or a failure
	Why    Why    // KindEnd, when it failed
}

// Kind is the kind of an Event.
type Kind int

// The kinds.
const (
	KindOther  Kind = iota // nothing Semper goes by
	KindWrites             // a piece of a message, as it is written
	KindSaid               // a message, whole
	KindCall               // it calls one of Semper's tools, and waits
	KindUsage              // what the conversation used so far
	KindModel              // another model answers from here on
	KindEnd                // the turn ended
	KindBeyond             // it went for something that is not Semper's: this must end
)

// How a turn ends.
const (
	Completed   = "completed"
	Interrupted = "interrupted"
)

// Call is one call of a tool of Semper's.
type Call struct {
	ID    string
	Tool  string
	Input json.RawMessage
	reply json.RawMessage // the request that waits
}

// Why is why a turn failed: Codex's own word for it, and the HTTP status when
// it has one.
type Why struct {
	Code   string
	Status int
	Said   string // for the log, scrubbed
}

// harmless are the items of a turn that act on nothing. Any other, known or
// not, is something of Codex's own, which a conversation of Semper's has not.
var harmless = []string{"userMessage", "agentMessage", "reasoning", "plan", "dynamicToolCall", "functionCallOutput", "hookPrompt", "contextCompaction"}

// Read reads one message. Everything that would act without Semper is
// KindBeyond: an approval Codex asks for, a tool of its own, a new one Semper
// does not know.
func Read(m Message) Event {
	if len(m.ID) > 0 {
		if m.Method != "item/tool/call" {
			return Event{Kind: KindBeyond, Item: m.Method}
		}
		var p struct {
			Turn      string          `json:"turnId"`
			ID        string          `json:"callId"`
			Tool      string          `json:"tool"`
			Namespace *string         `json:"namespace"`
			Input     json.RawMessage `json:"arguments"`
		}
		if json.Unmarshal(m.Params, &p) != nil || p.ID == "" || p.Tool == "" || p.Namespace != nil && *p.Namespace != "" {
			return Event{Kind: KindBeyond, Item: m.Method}
		}
		return Event{Kind: KindCall, Turn: p.Turn, Call: Call{ID: p.ID, Tool: p.Tool, Input: p.Input, reply: m.ID}}
	}
	var p struct {
		Turn  json.RawMessage `json:"turn"`
		ID    string          `json:"turnId"`
		Delta string          `json:"delta"`
		Item  struct {
			ID   string `json:"id"`
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"item"`
		Usage struct {
			Total Usage `json:"total"`
		} `json:"tokenUsage"`
		To string `json:"toModel"`
	}
	switch m.Method {
	case "item/started", "item/completed", "item/agentMessage/delta", "thread/tokenUsage/updated", "turn/completed", "model/rerouted":
		if json.Unmarshal(m.Params, &p) != nil {
			return Event{Kind: KindBeyond, Item: m.Method} // what it did cannot be told
		}
	default:
		return Event{}
	}
	switch m.Method {
	case "item/agentMessage/delta":
		return Event{Kind: KindWrites, Turn: p.ID, Text: p.Delta}
	case "thread/tokenUsage/updated":
		return Event{Kind: KindUsage, Turn: p.ID, Usage: p.Usage.Total}
	case "model/rerouted":
		return Event{Kind: KindModel, Turn: p.ID, Model: p.To}
	case "turn/completed":
		return ended(p.Turn)
	}
	switch {
	case !slices.Contains(harmless, p.Item.Type):
		return Event{Kind: KindBeyond, Turn: p.ID, Item: p.Item.Type}
	case p.Item.Type == "agentMessage" && m.Method == "item/completed":
		return Event{Kind: KindSaid, Turn: p.ID, Item: p.Item.ID, Text: p.Item.Text}
	}
	return Event{Turn: p.ID}
}

func ended(raw json.RawMessage) Event {
	var t struct {
		ID     string `json:"id"`
		Status string `json:"status"`
		Error  *struct {
			Message string          `json:"message"`
			Info    json.RawMessage `json:"codexErrorInfo"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &t) != nil {
		return Event{Kind: KindEnd, Status: "unreadable"}
	}
	e := Event{Kind: KindEnd, Turn: t.ID, Status: t.Status}
	if t.Error != nil {
		e.Why = why(t.Error.Info)
		e.Why.Said = Scrub(t.Error.Message)
	}
	return e
}

// why reads codexErrorInfo: a word, or an object with one that holds the
// status the host answered with.
func why(info json.RawMessage) Why {
	var word string
	if json.Unmarshal(info, &word) == nil {
		return Why{Code: word}
	}
	var one map[string]json.RawMessage
	if json.Unmarshal(info, &one) != nil {
		return Why{}
	}
	for code, raw := range one {
		var in struct {
			Status int `json:"httpStatusCode"`
		}
		_ = json.Unmarshal(raw, &in)
		return Why{Code: code, Status: in.Status}
	}
	return Why{}
}

func (w Why) String() string {
	s := w.Code
	if w.Status != 0 {
		s += " HTTP " + strconv.Itoa(w.Status)
	}
	if w.Said != "" {
		s += ": " + w.Said
	}
	return s
}

// Part is a part of what a tool returned: words, or a picture as a data:
// address.
type Part struct {
	Type string `json:"type"` // "inputText" or "inputImage"
	Text string `json:"text,omitempty"`
	URL  string `json:"imageUrl,omitempty"`
}

// Return gives Codex what a call returned.
func (c *Client) Return(call Call, ok bool, parts []Part) error {
	return c.Reply(call.reply, map[string]any{"success": ok, "contentItems": parts})
}
