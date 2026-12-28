package normalize

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/fact"
)

var seen = time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC)

func entry(line string, extra map[string]any) json.RawMessage {
	m := map[string]any{"kind": "line", "id": "s1:x", "seq": 1, "task": "daily-review", "session": "s1", "at_ms": int64(1794729600000), "line": json.RawMessage(line)}
	for k, v := range extra {
		m[k] = v
	}
	b, _ := json.Marshal(m)
	return b
}

func TestEntry(t *testing.T) {
	at := time.UnixMilli(1794729600000).UTC()
	for _, tt := range []struct {
		name    string
		raw     json.RawMessage
		kind    fact.Kind
		role    string
		text    string
		trigger fact.Trigger
	}{
		{"the task's prompt", entry(`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"Review the commits."}]}}`, map[string]any{"first": true}),
			fact.UserMessage, fact.RoleUser, "Review the commits.", fact.TriggerSchedule},
		{"a person's reply in Claude Desktop", entry(`{"type":"user","message":{"content":[{"type":"text","text":"Also the tags."}]}}`, nil),
			fact.UserMessage, fact.RoleUser, "Also the tags.", fact.TriggerUser},
		{"Claude's answer", entry(`{"type":"assistant","message":{"content":[{"type":"text","text":"Two need a look."},{"type":"tool_use","name":"Bash"}]}}`, nil),
			fact.BotMessage, fact.RoleBot, "Two need a look.", ""},
		{"a tool call alone", entry(`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash"},{"type":"tool_use","name":"Read"}]}}`, nil),
			fact.SystemNote, fact.RoleSystem, "Used Bash, Read", ""},
		{"a failed tool", entry(`{"type":"user","message":{"content":[{"type":"tool_result","is_error":true}]}}`, map[string]any{"tool": "Bash"}),
			fact.SystemNote, fact.RoleSystem, "Bash failed", ""},
		{"a system line", entry(`{"type":"system","content":"Conversation compacted"}`, nil),
			fact.SystemNote, fact.RoleSystem, "Conversation compacted", ""},
		{"an unknown line", entry(`{"type":"brand-new-kind","value":42}`, nil), fact.KindUnknown, fact.RoleOther, "", ""},
		{"an unreadable line", entry(`{"type":"unreadable","bytes":12}`, nil), fact.KindUnknown, fact.RoleOther, "", ""},
	} {
		f := Entry(tt.raw, seen)
		if f.Kind != tt.kind || f.Role != tt.role || f.Text != tt.text || f.Trigger != tt.trigger || f.EntryID != "s1:x" || !f.At.Equal(at) || f.AtSource != fact.AtEntry {
			t.Errorf("%s: fact = %+v", tt.name, f)
		}
	}
}

func TestEntryNeverFails(t *testing.T) {
	for _, raw := range []string{``, `nope`, `{"id":"s1:x"}`, `{"kind":"line","id":"s1:x","line":"not an object"}`, `{"kind":"line","line":{"type":"user","message":{"content":7}}}`} {
		f := Entry(json.RawMessage(raw), seen)
		if f.Kind != fact.KindUnknown || !f.At.Equal(seen) {
			t.Errorf("%q: fact = %+v", raw, f)
		}
	}
}
