package claudedesktop

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Claude Code's transcript lines are internal and change between versions
// (Docs: code.claude.com/docs/en/sessions). This reader is tolerant: a line
// it does not know is kept as "other", a line it cannot read is kept without
// its content, and nothing crashes. It copies only what Semper shows: the
// text of messages, the names of tools, and whether a tool failed. Tool
// input, tool output, thinking and Claude Code's request records are never
// copied, because a transcript holds file contents and command output
// (Docs: "Anything that passes through a tool is written to a transcript").

const (
	maxUnknownLine = 16 << 10 // an unknown line bigger than this is kept as its type and size
	maxText        = 64 << 10 // the most text kept from one message
)

// noise are Claude Code's own records: request copies, account and title
// metadata, queue and history bookkeeping. Semper does not keep them.
var noise = map[string]bool{
	"api-request": true, "api-request-blob": true, "api-request-shape": true, "atis-latch": true, "session-owner": true,
	"custom-title": true, "last-prompt": true, "tools-used": true, "queue-operation": true, "attachment": true,
	"summary": true, "file-history-snapshot": true, "progress": true,
}

// line is one transcript line as Semper keeps it.
type line struct {
	ID    string          // "<session>:<uuid>", or "<session>:n<line number>" without a uuid
	Type  string          // the line's type; "unreadable" when it is not JSON
	Seq   int64           // its time in ms, made to grow strictly within the session
	AtMS  int64           // its own time in ms, 0 when it has none
	First bool            // the session's first user message: the task's prompt
	Tool  string          // the tool a failed tool result was for, when known
	JSON  json.RawMessage // what Semper keeps of the line
}

// transcript is one session file as Semper read it.
type transcript struct {
	SessionID  string
	FirstText  string // the first user message's text: what the run was asked
	FirstAt    time.Time
	Entrypoint string
	Lines      []line
}

// readTranscript reads one session file.
func readTranscript(sessionID string, data []byte) transcript {
	tr := transcript{SessionID: sessionID}
	tools := map[string]string{} // tool_use id: tool name
	var last int64
	n := 0
	for len(data) > 0 {
		n++
		raw := data
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			raw, data = data[:i], data[i+1:]
		} else {
			data = nil
		}
		raw = bytes.TrimSpace(raw)
		if len(raw) == 0 {
			continue
		}
		l, ok := tr.read(raw, n, tools)
		if !ok {
			continue
		}
		if l.Seq <= last {
			l.Seq = last + 1
		}
		last = l.Seq
		tr.Lines = append(tr.Lines, l)
	}
	return tr
}

type rawLine struct {
	Type        string          `json:"type"`
	UUID        string          `json:"uuid"`
	SessionID   string          `json:"sessionId"`
	Timestamp   string          `json:"timestamp"`
	IsSidechain bool            `json:"isSidechain"`
	Entrypoint  string          `json:"entrypoint"`
	Message     json.RawMessage `json:"message"`
	Content     json.RawMessage `json:"content"` // system lines
}

type block struct {
	Type      string `json:"type"`
	Text      string `json:"text,omitempty"`
	ID        string `json:"id,omitempty"`
	Name      string `json:"name,omitempty"`
	ToolUseID string `json:"tool_use_id,omitempty"`
	IsError   bool   `json:"is_error,omitempty"`
}

// read turns one raw line into what Semper keeps. It reports false for a
// line Semper leaves out.
func (tr *transcript) read(raw []byte, n int, tools map[string]string) (line, bool) {
	var r rawLine
	if json.Unmarshal(raw, &r) != nil {
		return line{ID: tr.SessionID + ":n" + strconv.Itoa(n), Type: "unreadable", JSON: mustJSON(map[string]any{"type": "unreadable", "bytes": len(raw)})}, true
	}
	if r.SessionID != "" && tr.SessionID == "" {
		tr.SessionID = r.SessionID
	}
	if noise[r.Type] || r.IsSidechain {
		return line{}, false
	}
	id := tr.SessionID + ":n" + strconv.Itoa(n)
	if r.UUID != "" {
		id = tr.SessionID + ":" + r.UUID
	}
	l := line{ID: id, Type: r.Type}
	if t, err := time.Parse(time.RFC3339Nano, r.Timestamp); err == nil {
		l.AtMS = t.UnixMilli()
		l.Seq = l.AtMS
	}
	if tr.Entrypoint == "" {
		tr.Entrypoint = r.Entrypoint
	}
	kept := map[string]any{"type": r.Type, "uuid": r.UUID, "timestamp": r.Timestamp}
	switch r.Type {
	case "user", "assistant":
		var m struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		}
		json.Unmarshal(r.Message, &m)
		var text string
		var blocks []block
		if json.Unmarshal(m.Content, &text) == nil {
			blocks = []block{{Type: "text", Text: text}}
		} else {
			var all []block
			json.Unmarshal(m.Content, &all)
			for _, b := range all {
				switch b.Type {
				case "text":
					blocks = append(blocks, block{Type: "text", Text: cut(b.Text)})
				case "tool_use":
					tools[b.ID] = b.Name
					blocks = append(blocks, block{Type: "tool_use", ID: b.ID, Name: b.Name})
				case "tool_result":
					if b.IsError {
						blocks = append(blocks, block{Type: "tool_result", ToolUseID: b.ToolUseID, IsError: true})
						l.Tool = tools[b.ToolUseID]
					}
				case "thinking", "redacted_thinking":
				default:
					blocks = append(blocks, block{Type: b.Type})
				}
			}
		}
		if len(blocks) == 0 {
			return line{}, false // only thinking, or a tool result that went fine: the tool's note says enough
		}
		kept["message"] = map[string]any{"role": m.Role, "content": blocks}
		if r.Type == "user" && tr.FirstText == "" && blocks[0].Type == "text" {
			tr.FirstText = strings.Join(texts(blocks), "\n")
			if l.AtMS > 0 {
				tr.FirstAt = time.UnixMilli(l.AtMS).UTC()
			}
			l.First = true
		}
	case "system":
		var s string
		if json.Unmarshal(r.Content, &s) == nil {
			kept["content"] = cut(s)
		}
	default:
		if len(raw) > maxUnknownLine {
			l.JSON = mustJSON(map[string]any{"type": r.Type, "uuid": r.UUID, "timestamp": r.Timestamp, "left_out": fmt.Sprintf("%d bytes", len(raw))})
		} else {
			l.JSON = append(json.RawMessage(nil), raw...)
		}
		return l, true
	}
	l.JSON = mustJSON(kept)
	return l, true
}

func texts(blocks []block) []string {
	var out []string
	for _, b := range blocks {
		if b.Type == "text" {
			out = append(out, b.Text)
		}
	}
	return out
}

func cut(s string) string {
	if len(s) <= maxText {
		return s
	}
	n := maxText
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}
