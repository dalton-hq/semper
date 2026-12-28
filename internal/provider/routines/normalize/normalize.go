// Package normalize turns one raw Claude Code routine entry into one fact.
// Pure and versioned like the other normalizers (ARCHITECTURE 5).
//
// Claude Code routines can only be started: Semper cannot list them or read
// what they did (docs/CLAUDE_API.md 6). So the entries are Semper's own record
// of each start, which the routines adapter makes:
//
//   - "prompt": the text Semper started the routine with.
//   - "fired": Claude's answer to the start, untouched under "response",
//     with the session it made and the link to follow it on claude.ai.
//
// Anything else becomes an Unknown fact, never an error.
package normalize

import (
	"encoding/json"
	"net/url"
	"strings"
	"time"

	"github.com/dalton-hq/semper/internal/fact"
)

// Version changes whenever Entry's output changes.
// 2: a prompt carries its send's nonce, taken from its id (DECISIONS 034).
// 3: the session link is named "Claude Code session" (DECISIONS 152).
const Version = 3

// Normalizer is this package as the engine sees it.
var Normalizer = fact.Normalizer{Version: Version, Entry: Entry}

var (
	minTime = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	maxTime = time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)
)

// Entry normalizes one raw entry. seenAt is used when the entry has no time.
func Entry(raw json.RawMessage, seenAt time.Time) fact.Fact {
	f := fact.Fact{Kind: fact.KindUnknown, Role: fact.RoleOther, At: seenAt.UTC(), AtSource: fact.AtSeen}
	var e struct {
		Kind     string          `json:"kind"`
		ID       string          `json:"id"`
		AtMS     int64           `json:"at_ms"`
		Text     json.RawMessage `json:"text"`
		Response struct {
			SessionID  string `json:"claude_code_session_id"`
			SessionURL string `json:"claude_code_session_url"`
		} `json:"response"`
	}
	if json.Unmarshal(raw, &e) != nil {
		var head struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(raw, &head) == nil {
			f.EntryID = head.ID
		}
		return f
	}
	f.EntryID = e.ID
	if at := time.UnixMilli(e.AtMS).UTC(); e.AtMS > 0 && !at.Before(minTime) && at.Before(maxTime) {
		f.At, f.AtSource = at, fact.AtEntry
	}
	switch e.Kind {
	case "prompt":
		var text string
		json.Unmarshal(e.Text, &text)
		f.Kind, f.Role, f.Trigger = fact.UserMessage, fact.RoleUser, fact.TriggerUser
		// The adapter names the entry "<nonce>:prompt": Semper's send.
		if nonce, ok := strings.CutSuffix(e.ID, ":prompt"); ok {
			f.ClientNonce = nonce
		}
		f.Text = fact.Sanitize(text)
		if strings.TrimSpace(f.Text) == "" {
			f.Text = "Started the routine with no text."
		}
	case "fired":
		f.Kind, f.Role = fact.BotMessage, fact.RoleBot
		id := fact.Sanitize(e.Response.SessionID)
		link := sessionLink(e.Response.SessionURL)
		switch {
		case link != "":
			f.Text = "Started a Claude Code session. Semper cannot read its output, so follow it in Claude: [Open in Claude](" + link + ")"
			f.Links = []fact.Link{{URL: link, Title: "Claude Code session"}}
		case id != "":
			f.Text = "Started a Claude Code session (" + id + "). Semper cannot read its output: open it from your routines at claude.ai/code/routines."
		default:
			f.Text = "Started the routine, but Claude did not say which session. Semper cannot read its output: look at claude.ai/code/routines."
		}
	}
	return f
}

// sessionLink is the session's address on claude.ai, or "" when Claude sent
// anything else. Semper links only to https://claude.ai.
func sessionLink(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.Host != "claude.ai" || u.User != nil || !strings.HasPrefix(u.Path, "/code/") {
		return ""
	}
	return u.String()
}
