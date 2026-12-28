package enginetest

import (
	"encoding/json"
	"time"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/receipt"
)

// Provider is a made-up provider for tests of what every provider shares. Its
// entries say what they mean in the engine's own words, so a test can write
// any message or ask without a real provider's shape:
//
//	{"id":"e1","seq":1,"at_ms":1794560400000,"role":"bot","text":"Done."}
//
// A test registers it with engine.SetNormalizer(Provider, Normalizer).
const Provider provider.ID = "testbot"

// Normalizer reads its entries.
var Normalizer = fact.Normalizer{Entry: entry}

// entryShape is one entry. role is "user", "bot" or "note"; anything else is
// kept as other.
type entryShape struct {
	ID        string       `json:"id"`
	Seq       *int64       `json:"seq"`
	AtMs      int64        `json:"at_ms"`
	Role      string       `json:"role"`
	Text      string       `json:"text"`
	ReplyTo   string       `json:"reply_to"`
	Request   string       `json:"request"`
	Nonce     string       `json:"nonce"`   // user: the nonce of Semper's send
	Trigger   fact.Trigger `json:"trigger"` // user: who wrote it; "user" when empty
	FromAgent string       `json:"from_agent"`
	ToAgent   string       `json:"to_agent"`
	Author    string       `json:"author"`
	AuthorID  string       `json:"author_id"`
	Ask       *fact.Ask    `json:"ask"`
}

func entry(raw json.RawMessage, seenAt time.Time) fact.Fact {
	f := fact.Fact{Kind: fact.KindUnknown, Role: fact.RoleOther, At: seenAt.UTC(), AtSource: fact.AtSeen}
	var e entryShape
	if json.Unmarshal(raw, &e) != nil {
		return f
	}
	f.EntryID, f.Seq, f.RequestID, f.ReplyToID = e.ID, e.Seq, e.Request, e.ReplyTo
	f.Author, f.AuthorID = fact.Sanitize(e.Author), e.AuthorID
	if e.AtMs > 0 {
		f.At, f.AtSource = time.UnixMilli(e.AtMs).UTC(), fact.AtEntry
	}
	switch e.Role {
	case "user":
		f.Kind, f.Role, f.Text = fact.UserMessage, fact.RoleUser, fact.Sanitize(e.Text)
		f.ClientNonce, f.FromAgentID, f.Trigger = e.Nonce, e.FromAgent, e.Trigger
		if f.Trigger == "" {
			f.Trigger = fact.TriggerUser
		}
	case "note":
		f.Kind, f.Role, f.Text = fact.SystemNote, fact.RoleSystem, fact.Sanitize(e.Text)
	case "bot":
		f.Kind, f.Role, f.ToAgentID = fact.BotMessage, fact.RoleBot, e.ToAgent
		if e.Ask != nil {
			f.Role, f.Ask = fact.RoleApproval, e.Ask
			f.Text = e.Ask.Title
			return f
		}
		res := receipt.Parse(fact.Sanitize(e.Text))
		f.Text, f.Receipt, f.ReceiptError = res.Text, res.Receipt, res.ParseError
		f.Links = fact.Links(f.Text)
	}
	return f
}

// Prompt is the person's message.
func Prompt(id, text string) map[string]any {
	return map[string]any{"id": id, "role": "user", "text": text, "nonce": "n-" + id}
}

// Say is the agent's message.
func Say(id, text string) map[string]any {
	return map[string]any{"id": id, "role": "bot", "text": text}
}

// Note is a line the provider wrote.
func Note(id, text string) map[string]any {
	return map[string]any{"id": id, "role": "note", "text": text}
}

// Ask is something the agent waits on a person for.
func Ask(id string, a fact.Ask) map[string]any {
	return map[string]any{"id": id, "role": "bot", "ask": a}
}

// Choice is an open question with options; each is its own value.
func Choice(id, question string, options ...string) map[string]any {
	a := fact.Ask{Kind: fact.AskChoice, Open: true, Title: question}
	for _, o := range options {
		a.Options = append(a.Options, fact.Option{Label: o, Value: o})
	}
	return Ask(id, a)
}

// Permission is a tool call that waits for the person, or how it ended:
// "pending", "approved", "denied".
func Permission(id, request, command, status string) map[string]any {
	return Ask(id, fact.Ask{Kind: fact.AskPermission, Open: status == "pending", Resolvable: true, Status: status, RequestID: request,
		Title: "Run: " + command, Details: []fact.Detail{{Key: "command", Value: command}}})
}

// Email is an email draft that waits ("" or "sending"), or how it ended
// ("sent").
func Email(id, to, subject, body, status string) map[string]any {
	raw, _ := json.Marshal(map[string]any{"to": []string{to}, "subject": subject, "body": body})
	return Ask(id, fact.Ask{Kind: fact.AskEmailDraft, Open: status == "" || status == "sending", Resolvable: true, Status: status, Title: subject,
		Draft: &fact.Draft{Platform: "email", To: []string{to}, Subject: subject, Body: body, Whole: true, Raw: raw}})
}

// Raw is an entry as the poller hands it over, written at at.
func Raw(botID string, seq int64, at time.Time, e map[string]any) provider.RawEntry {
	e["seq"], e["at_ms"] = seq, at.UnixMilli()
	b, _ := json.Marshal(e)
	id, _ := e["id"].(string)
	return provider.RawEntry{Provider: Provider, BotID: botID, EntryID: id, Seq: &seq, JSON: b}
}
