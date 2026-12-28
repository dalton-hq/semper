// Package normalize turns one raw Claude Desktop local task entry into one
// fact. Pure and versioned like the other normalizers (ARCHITECTURE 5).
//
// The entries are lines of Claude Code session files, as the claudedesktop
// adapter keeps them (docs/CLAUDE_API.md 10.3):
//
//	{"kind":"line","id":"<session>:<uuid>","seq":…,"at_ms":…,"task":"…","session":"…",
//	 "match":"path|command|prompt","first":true,"tool":"Bash","line":{…}}
//
// The session's first message is the task's prompt, a scheduled start; a
// later user message is a person answering in Claude Desktop. Claude's text
// is a bot message, a tool call alone a quiet note. Anything else becomes an
// Unknown fact, never an error: the file format is Claude Code's own and
// changes between releases.
package normalize

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/receipt"
)

// Version changes whenever Entry's output changes. 2: links carry the words
// they were linked with and their line (DECISIONS 152).
const Version = 2

// Normalizer is this package as the engine sees it.
var Normalizer = fact.Normalizer{Version: Version, Entry: Entry}

var (
	minTime = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	maxTime = time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)
)

type block struct {
	Type    string `json:"type"`
	Text    string `json:"text"`
	Name    string `json:"name"`
	IsError bool   `json:"is_error"`
}

// Entry normalizes one raw entry. seenAt is used when the line has no time.
func Entry(raw json.RawMessage, seenAt time.Time) fact.Fact {
	f := fact.Fact{Kind: fact.KindUnknown, Role: fact.RoleOther, At: seenAt.UTC(), AtSource: fact.AtSeen}
	var e struct {
		ID    string          `json:"id"`
		AtMS  int64           `json:"at_ms"`
		First bool            `json:"first"`
		Tool  string          `json:"tool"`
		Line  json.RawMessage `json:"line"`
	}
	if json.Unmarshal(raw, &e) != nil {
		return f
	}
	f.EntryID = e.ID
	if at := time.UnixMilli(e.AtMS).UTC(); e.AtMS > 0 && !at.Before(minTime) && at.Before(maxTime) {
		f.At, f.AtSource = at, fact.AtEntry
	}
	var l struct {
		Type    string          `json:"type"`
		Content json.RawMessage `json:"content"`
		Message struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(e.Line, &l) != nil {
		return f
	}
	var blocks []block
	if json.Unmarshal(l.Message.Content, &blocks) != nil {
		var s string
		if json.Unmarshal(l.Message.Content, &s) == nil {
			blocks = []block{{Type: "text", Text: s}}
		}
	}
	var texts, tools []string
	failed := false
	for _, b := range blocks {
		switch b.Type {
		case "text":
			if t := strings.TrimSpace(b.Text); t != "" {
				texts = append(texts, t)
			}
		case "tool_use":
			if b.Name != "" {
				tools = append(tools, fact.Sanitize(b.Name))
			}
		case "tool_result":
			failed = failed || b.IsError
		}
	}
	text := fact.Sanitize(strings.Join(texts, "\n\n"))
	switch {
	case l.Type == "user" && text != "":
		f.Kind, f.Role, f.Text, f.Trigger = fact.UserMessage, fact.RoleUser, text, fact.TriggerUser
		if e.First {
			f.Trigger = fact.TriggerSchedule
		}
	case l.Type == "user" && failed:
		tool := fact.Sanitize(e.Tool)
		if tool == "" {
			tool = "A tool"
		}
		f.Kind, f.Role, f.Text = fact.SystemNote, fact.RoleSystem, tool+" failed"
	case l.Type == "assistant" && text != "":
		f.Kind, f.Role = fact.BotMessage, fact.RoleBot
		r := receipt.Parse(text)
		f.Text, f.Receipt, f.ReceiptError = r.Text, r.Receipt, r.ParseError
		f.Links = fact.Links(f.Text)
	case l.Type == "assistant" && len(tools) > 0:
		f.Kind, f.Role, f.Text = fact.SystemNote, fact.RoleSystem, "Used "+strings.Join(tools, ", ")
	case l.Type == "system":
		var s string
		if json.Unmarshal(l.Content, &s) == nil && strings.TrimSpace(s) != "" {
			f.Kind, f.Role, f.Text = fact.SystemNote, fact.RoleSystem, fact.Sanitize(strings.TrimSpace(s))
		}
	}
	return f
}
