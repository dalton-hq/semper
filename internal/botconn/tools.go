package botconn

import (
	"bytes"
	"context"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/secrets"
)

// What Semper takes from a server. A connector is somebody else's: its words
// go to a model and to a person, so each has a size.
const (
	MaxTools       = 100   // tools per connector
	MaxAnswer      = 60000 // characters of one answer
	maxDescription = 2000  // characters of a tool's description
	maxTitle       = 100
	maxSchema      = 20 << 10 // bytes of a tool's input schema
	maxPages       = 100      // pages of tools, in case a server never ends its list
)

var toolName = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)

// listTools reads every page of a server's tools. left is how many it had
// that Semper does not take.
func listTools(ctx context.Context, s *mcp.ClientSession, reg *secrets.Registry) (tools []Tool, left int, err error) {
	tools = []Tool{}
	names := map[string]bool{}
	cursor := ""
	for range maxPages {
		res, err := s.ListTools(ctx, &mcp.ListToolsParams{Cursor: cursor})
		if err != nil {
			return nil, 0, err
		}
		for _, t := range res.Tools {
			tool, ok := takeTool(t, reg)
			if !ok || names[tool.Name] || len(tools) == MaxTools {
				left++
				continue
			}
			names[tool.Name] = true
			tools = append(tools, tool)
		}
		if res.NextCursor == "" || res.NextCursor == cursor {
			break
		}
		cursor = res.NextCursor
	}
	return tools, left, nil
}

// takeTool is one listed tool as Semper keeps it, or false when a model
// could not use it: a name no model takes, or a schema that is too large, no
// object, or nothing a model could fill in (fitSchema). One with a registered secret in its name or its schema is left
// out too: scrubbed, it would no longer be the server's tool.
func takeTool(t *mcp.Tool, reg *secrets.Registry) (Tool, bool) {
	if t == nil || !toolName.MatchString(t.Name) {
		return Tool{}, false
	}
	fields, ok := t.InputSchema.(map[string]any)
	if !ok || fields["type"] != "object" {
		return Tool{}, false
	}
	fields, note, ok := fitSchema(fields)
	if !ok {
		return Tool{}, false
	}
	schema, err := marshal(fields)
	if err != nil || len(schema) > maxSchema || reg.Scrub(t.Name) != t.Name || reg.Scrub(string(schema)) != string(schema) {
		return Tool{}, false
	}
	about := strings.TrimSpace(shorten(t.Description, maxDescription) + "\n\n" + note)
	out := Tool{Name: t.Name, Title: t.Title, Description: reg.Scrub(about), Schema: schema}
	if a := t.Annotations; a != nil {
		out.Reads = a.ReadOnlyHint
		if out.Title == "" {
			out.Title = a.Title
		}
	}
	out.Title = strings.Join(strings.Fields(reg.Scrub(shorten(out.Title, maxTitle))), " ")
	return out, true
}

// marshal is json.Marshal without HTML escapes, which only make a schema or
// an answer longer.
func marshal(v any) (json.RawMessage, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSpace(b.Bytes()), nil
}

// toolInput is the input of a call: a JSON object, sent as it is.
func toolInput(raw json.RawMessage) (json.RawMessage, bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return json.RawMessage("{}"), true
	}
	return raw, raw[0] == '{' && json.Valid(raw)
}

// answerOf is what a tool answered, as text. A server can send back what it
// was sent, so a registered secret is taken out of it.
func answerOf(res *mcp.CallToolResult, reg *secrets.Registry) Result {
	var parts []string
	var words bool
	left := func(what, uri string) {
		if uri != "" {
			what += ": " + shorten(uri, 300)
		}
		parts = append(parts, "["+what+"]")
	}
	for _, c := range res.Content {
		switch c := c.(type) {
		case *mcp.TextContent:
			parts, words = append(parts, c.Text), true
		case *mcp.ImageContent:
			left("An image was left out", "")
		case *mcp.AudioContent:
			left("A recording was left out", "")
		case *mcp.ResourceLink:
			left("A link to "+shorten(c.Name, 100), c.URI)
		case *mcp.EmbeddedResource:
			switch {
			case c.Resource != nil && c.Resource.Text != "":
				parts, words = append(parts, c.Resource.Text), true
			case c.Resource != nil:
				left("A file was left out", c.Resource.URI)
			default:
				left("A file was left out", "")
			}
		default:
			left("A part Semper does not know was left out", "")
		}
	}
	if !words && res.StructuredContent != nil {
		if b, err := marshal(res.StructuredContent); err == nil {
			parts = append([]string{string(b)}, parts...)
		}
	}
	return Result{Text: capAnswer(reg.Scrub(fact.Sanitize(strings.Join(parts, "\n")))), IsError: res.IsError}
}

// capAnswer cuts an answer to MaxAnswer characters, and says so in it.
func capAnswer(s string) string {
	n := utf8.RuneCountInString(s)
	if n <= MaxAnswer {
		return s
	}
	note := "\n[Semper cut this answer here. It had " + strconv.Itoa(n) + " characters, and the most is " + strconv.Itoa(MaxAnswer) + ". Ask for less at a time.]"
	return string([]rune(s)[:MaxAnswer-utf8.RuneCountInString(note)]) + note
}
