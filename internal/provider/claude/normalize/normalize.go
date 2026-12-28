// Package normalize turns one raw Claude Managed Agents entry into one fact.
// It is pure and versioned, like the other normalizers: the reducer runs it
// during replay, with no network and no clock (ARCHITECTURE 5).
//
// An entry is what the Claude adapter records (docs/CLAUDE_API.md 2): one
// session event, untouched under "event", with its session's id, title and
// deployment, the tool name a result or a confirmation refers to, and, for a
// tool call that waits for a person, what became of it ("ask").
//
// Anything else becomes an Unknown fact, never an error.
package normalize

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/receipt"
)

// Version changes whenever Entry's output changes. A newer version needs a
// replay (ARCHITECTURE 6.5). 2: a user.interrupt ends the turn (DECISIONS 102).
// 3: a user message's images and documents are its attachments, not words
// in its text (DECISIONS 135). 4: links carry the words they were linked
// with and their line (DECISIONS 152). 5: a user message in Semper's
// conversation says Semper sent it, so its send finds its run (DECISIONS 184).
// 6: tool calls and results carry their steps, and span.model_request_end
// reports what a model request used (DECISIONS 215, 217); a call Claude
// allowed itself says who approved it: its auto mode or the agent's rule
// (DECISIONS 205). 7: a turn that ended without doing the work failed, with
// Claude's reason, and a deployment's session names its routine (DECISIONS 378).
const Version = 7

// Normalizer is this package as the engine sees it.
var Normalizer = fact.Normalizer{Version: Version, Entry: Entry}

// Entry times outside 2000 to 2100 are not trusted.
var (
	minTime = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	maxTime = time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)
)

const (
	maxDetail = 2048 // longest detail value kept
	maxNote   = 280  // longest system note
)

// Ask states the adapter records on a tool call that waits for a person.
const (
	AskPending = "pending" // waiting for allow or deny
	AskAllowed = "allowed" // someone allowed it, once
	AskDenied  = "denied"
	AskEnded   = "ended" // the session ended before anyone answered
)

// Entry normalizes one raw entry. seenAt is when Semper first saw it, used when
// the entry has no time of its own.
func Entry(raw json.RawMessage, seenAt time.Time) fact.Fact {
	f := fact.Fact{Kind: fact.KindUnknown, Role: fact.RoleOther, At: seenAt.UTC(), AtSource: fact.AtSeen}
	m := obj(raw)
	if m == nil {
		return f
	}
	f.EntryID = str(m["id"])
	if str(m["kind"]) != "event" {
		return f
	}
	if n, ok := integer(m["seq"]); ok {
		f.Seq = &n
	}
	ev := obj(m["event"])
	if ev == nil {
		return f
	}
	if at, err := time.Parse(time.RFC3339Nano, str(ev["processed_at"])); err == nil {
		if at = at.UTC(); !at.Before(minTime) && at.Before(maxTime) {
			f.At, f.AtSource = at, fact.AtEntry
		}
	}
	session := obj(m["session"])
	f.RoutineID = str(session["deployment_id"])
	tool := fact.Sanitize(str(m["tool"]))
	if tool == "" {
		tool = "A tool"
	}

	switch typ := str(ev["type"]); typ {
	case "user.message":
		text, files := userContent(ev["content"])
		user(&f, session, text)
		f.Attachments = files
		// Only Semper writes in its conversation (docs/CLAUDE_API.md 1.3).
		f.FromSemper = str(session["via"]) == "semper"
	case "user.define_outcome":
		user(&f, session, "Outcome: "+fact.Sanitize(str(ev["description"])))
	case "agent.message":
		text := content(ev["content"])
		if strings.TrimSpace(text) == "" {
			note(&f, "Claude wrote an empty reply.")
			break
		}
		f.Kind, f.Role = fact.BotMessage, fact.RoleBot
		r := receipt.Parse(text)
		f.Text, f.Receipt, f.ReceiptError = r.Text, r.Receipt, r.ParseError
		f.Links = fact.Links(f.Text)
	case "agent.tool_use", "agent.mcp_tool_use":
		toolUse(&f, m, ev, session)
	case "agent.tool_result", "agent.mcp_tool_result":
		failed := boolean(ev["is_error"])
		if failed {
			note(&f, tool+" failed")
		} else {
			note(&f, tool+" finished")
		}
		f.ToolSteps = []fact.ToolStep{{Tool: tool, CallID: callID(ev), Result: true, Failed: failed}}
	case "agent.custom_tool_use":
		name := fact.Sanitize(str(ev["name"]))
		note(&f, "Waits for the app that runs the custom tool "+name+".")
		f.ToolSteps = []fact.ToolStep{{Tool: name, Target: fact.StepTarget(ev["input"]), CallID: str(ev["id"])}}
	case "user.custom_tool_result":
		note(&f, "The app answered "+tool+".")
		f.ToolSteps = []fact.ToolStep{{Tool: tool, CallID: callID(ev), Result: true, Failed: boolean(ev["is_error"])}}
	case "span.model_request_end":
		// What one model request used (Docs: model_usage), for its run's
		// count. No words: it is no message (DECISIONS 217).
		f.Kind, f.Role = fact.UsageReport, fact.RoleSystem
		f.Tokens = modelUsage(obj(ev["model_usage"]))
	case "user.tool_confirmation":
		if str(ev["result"]) == "allow" {
			note(&f, "Allowed "+tool+" once")
		} else if why := firstLine(fact.Sanitize(str(ev["deny_message"]))); why != "" {
			note(&f, "Denied "+tool+": "+why)
		} else {
			note(&f, "Denied "+tool)
		}
	case "user.interrupt":
		// Claude ends the interrupted turn once it applied the interrupt (Docs,
		// session event stream); a queued one has no time and is not read yet.
		note(&f, "Stopped.")
		f.TurnEnded = true
	case "system.message":
		note(&f, "System message: "+firstLine(content(ev["content"])))
	case "session.status_idle":
		switch reason := str(obj(ev["stop_reason"])["type"]); reason {
		case "end_turn":
			note(&f, "Finished its turn.")
		case "requires_action":
			note(&f, "Waits for you.")
		case "retries_exhausted":
			// Its session.error came just before and says why; this fails the
			// run of a session whose error Semper did not read.
			note(&f, "Stopped after its retries ran out.")
			fail(&f, f.Text)
		case "budget_reached":
			note(&f, "Stopped: this session reached its budget. Raise it in Claude to go on.")
			fail(&f, "This session reached its budget. Raise it in Claude to go on")
		case "refusal":
			// Docs: stop_details.explanation, null when there is none.
			why := firstLine(fact.Sanitize(str(obj(ev["stop_details"])["explanation"])))
			if why != "" {
				note(&f, "Claude refused this: "+why)
			} else {
				note(&f, "Claude refused this and did not say why.")
			}
			fail(&f, f.Text)
		case "":
			note(&f, "Stopped.")
		default: // a reason Semper does not know: its words, and no guess
			note(&f, "Stopped: "+strings.ReplaceAll(reason, "_", " ")+".")
		}
	case "session.status_terminated":
		// Archived, or after a terminal error, which said so itself: this
		// alone does not say the work failed.
		note(&f, "The session ended.")
	case "session.error":
		e := obj(ev["error"])
		msg := firstLine(fact.Sanitize(str(e["message"])))
		why := msg
		if msg == "" {
			msg, why = "something went wrong in the session.", "Something went wrong in the session"
		}
		note(&f, "Error: "+msg)
		// Docs: "exhausted" means the turn is dead, "terminal" that the
		// session ends. Any other error Claude tries again by itself.
		switch str(obj(e["retry_status"])["type"]) {
		case "exhausted", "terminal":
			fail(&f, why)
		}
	}
	return f
}

// fail ends the turn as one that did not do its work, and says why.
func fail(f *fact.Fact, why string) {
	f.TurnEnded, f.TurnFailed = true, true
	f.FailedWhy = cut(strings.TrimSuffix(why, "."), maxNote)
}

// user is a message that starts or steers work. A session a scheduled
// deployment started is a scheduled run.
func user(f *fact.Fact, session map[string]json.RawMessage, text string) {
	f.Kind, f.Role, f.Text = fact.UserMessage, fact.RoleUser, text
	f.Trigger = fact.TriggerUser
	if str(session["deployment_id"]) != "" {
		f.Trigger = fact.TriggerSchedule
	}
}

// toolUse is a built-in or MCP tool call. One that waits for a person is a
// permission ask; one the server denied or allowed on its own is a note that
// says so, never as if a person decided (PROVIDERS 5.4).
func toolUse(f *fact.Fact, m, ev, session map[string]json.RawMessage) {
	name := fact.Sanitize(str(ev["name"]))
	if server := fact.Sanitize(str(ev["mcp_server_name"])); server != "" {
		name = server + ": " + name
	}
	if name == "" {
		name = "a tool"
	}
	evaluation := obj(ev["evaluation"])
	auto := str(evaluation["type"]) == "auto"
	state := str(m["ask"])
	switch {
	case str(ev["evaluated_permission"]) == "ask" || state != "":
		ask(f, ev, session, name, state, auto)
	case str(ev["evaluated_permission"]) == "deny" && auto:
		note(f, "Claude's auto mode blocked "+name+" as high risk. It did not run.")
	case str(ev["evaluated_permission"]) == "deny":
		note(f, "Claude did not run "+name+": the tool is not turned on for this agent.")
	case auto:
		// The platform approved it itself: never "by you" (DECISIONS 205).
		note(f, "Used "+name+". Approved by Claude's auto mode.")
		f.ToolSteps = []fact.ToolStep{{Tool: name, Target: fact.StepTarget(ev["input"]), CallID: str(ev["id"])}}
	case str(ev["evaluated_permission"]) == "allow" && str(evaluation["type"]) == "always_allow":
		note(f, "Used "+name+". Allowed by this agent's rule in Claude.")
		f.ToolSteps = []fact.ToolStep{{Tool: name, Target: fact.StepTarget(ev["input"]), CallID: str(ev["id"])}}
	default:
		note(f, "Used "+name)
		f.ToolSteps = []fact.ToolStep{{Tool: name, Target: fact.StepTarget(ev["input"]), CallID: str(ev["id"])}}
	}
}

// callID is the tool call a result answers: tool_use_id for a built-in tool,
// mcp_tool_use_id for an MCP tool, custom_tool_use_id for a custom tool
// (Docs: each is the call's event id).
func callID(ev map[string]json.RawMessage) string {
	for _, key := range []string{"tool_use_id", "mcp_tool_use_id", "custom_tool_use_id"} {
		if id := str(ev[key]); id != "" {
			return id
		}
	}
	return ""
}

// modelUsage reads a span's model_usage. Nil when it counts nothing.
func modelUsage(u map[string]json.RawMessage) *fact.Tokens {
	count := func(key string) int64 {
		n, ok := integer(u[key])
		if !ok || n < 0 {
			return 0
		}
		return n
	}
	t := fact.Tokens{Input: count("input_tokens"), Output: count("output_tokens"),
		CacheRead: count("cache_read_input_tokens"), CacheWrite: count("cache_creation_input_tokens")}
	if t.Zero() {
		return nil
	}
	return &t
}

func ask(f *fact.Fact, ev, session map[string]json.RawMessage, name, state string, auto bool) {
	f.Kind, f.Role = fact.BotMessage, fact.RoleApproval
	a := &fact.Ask{Kind: fact.AskPermission, Open: state == AskPending, RunID: str(session["id"]), RequestID: str(ev["id"])}
	a.Resolvable = a.Open && validID(a.RunID) && validID(a.RequestID)
	input := obj(ev["input"])
	command := fact.Sanitize(str(input["command"]))
	a.Title = "Use " + name
	if command != "" {
		a.Title = "Run: " + command
	}
	add(a, "tool", name)
	if command != "" {
		add(a, "command", command)
	} else if len(ev["input"]) > 0 && string(ev["input"]) != "null" {
		add(a, "input", compact(ev["input"]))
	}
	if auto {
		add(a, "why", "Claude's auto mode could not decide, so it asks you.")
	}
	switch state {
	case AskAllowed:
		a.Status, a.Answer = "approved", "Allowed once"
	case AskDenied:
		a.Status, a.Answer = "denied", "Denied"
	case AskEnded:
		a.Status = "ended"
	}
	f.Ask = a
	f.Text = a.Title
}

func note(f *fact.Fact, text string) {
	f.Kind, f.Role = fact.SystemNote, fact.RoleSystem
	f.Text = cut(fact.Sanitize(text), maxNote)
}

// content reads a content array: text blocks as they are, and a word in
// brackets for images, documents and redacted blocks.
// userContent is a user message's text blocks, and its image and document
// blocks as attachments: by the SHA-256 the adapter kept in place of their
// bytes (or of the bytes, in an entry that still has them), their type, size
// and a document's title. A file sent by URL or by file id has no id here.
func userContent(v json.RawMessage) (string, []fact.Attachment) {
	var parts []string
	var files []fact.Attachment
	for _, b := range list(v) {
		bm := obj(b)
		switch typ := str(bm["type"]); typ {
		case "text":
			if t := str(bm["text"]); t != "" {
				parts = append(parts, t)
			}
		case "image", "document":
			src := obj(bm["source"])
			a := fact.Attachment{Name: fact.Sanitize(str(bm["title"])), MIME: str(src["media_type"])}
			if a.MIME == "" {
				a.MIME = map[string]string{"image": "image", "document": "document"}[typ]
			}
			if a.ID = str(src["semper_sha256"]); a.ID != "" {
				a.Size, _ = integer(src["semper_bytes"])
			} else if data := str(src["data"]); data != "" {
				raw := []byte(data)
				if str(src["type"]) == "base64" {
					raw, _ = base64.StdEncoding.DecodeString(data)
				}
				sum := sha256.Sum256(raw)
				a.ID, a.Size = hex.EncodeToString(sum[:]), int64(len(raw))
			}
			if len(a.ID) != 64 {
				a.ID = ""
			}
			files = append(files, a)
		case "redacted":
			parts = append(parts, "[redacted]")
		}
	}
	return fact.Sanitize(strings.Join(parts, "\n")), files
}

func content(v json.RawMessage) string {
	var parts []string
	for _, b := range list(v) {
		bm := obj(b)
		switch str(bm["type"]) {
		case "text":
			if t := str(bm["text"]); t != "" {
				parts = append(parts, t)
			}
		case "image":
			parts = append(parts, "[image]")
		case "document":
			if title := str(bm["title"]); title != "" {
				parts = append(parts, "[document: "+title+"]")
			} else {
				parts = append(parts, "[document]")
			}
		case "redacted":
			parts = append(parts, "[redacted]")
		}
	}
	return fact.Sanitize(strings.Join(parts, "\n"))
}

func compact(v json.RawMessage) string {
	var out strings.Builder
	var x any
	if json.Unmarshal(v, &x) != nil {
		return ""
	}
	b, _ := json.Marshal(x)
	out.Write(b)
	return out.String()
}

func validID(s string) bool { return s != "" && len(s) <= 256 }

// add appends a sanitized detail, cut at maxDetail. Empty values are skipped.
func add(a *fact.Ask, key, value string) {
	value = fact.Sanitize(value)
	if value == "" {
		return
	}
	if utf8.RuneCountInString(value) > maxDetail {
		value = string([]rune(value)[:maxDetail])
		a.Truncated = true
	}
	a.Details = append(a.Details, fact.Detail{Key: key, Value: value})
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return line
}

func cut(s string, n int) string {
	if utf8.RuneCountInString(s) > n {
		return string([]rune(s)[:n])
	}
	return s
}

// JSON helpers: each returns the zero value for a missing or wrong-typed field.

func obj(v json.RawMessage) map[string]json.RawMessage {
	var m map[string]json.RawMessage
	if json.Unmarshal(v, &m) != nil {
		return nil
	}
	return m
}

func list(v json.RawMessage) []json.RawMessage {
	var l []json.RawMessage
	if json.Unmarshal(v, &l) != nil {
		return nil
	}
	return l
}

func str(v json.RawMessage) string {
	var s string
	if json.Unmarshal(v, &s) != nil {
		return ""
	}
	return s
}

func boolean(v json.RawMessage) bool {
	var b bool
	return json.Unmarshal(v, &b) == nil && b
}

func integer(v json.RawMessage) (int64, bool) {
	var n json.Number
	if json.Unmarshal(v, &n) != nil {
		return 0, false
	}
	if i, err := n.Int64(); err == nil {
		return i, true
	}
	return 0, false
}
