package askmodel

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider/claudeapi"
	"github.com/dalton-hq/semper/internal/secrets"
	calls "github.com/dalton-hq/semper/internal/usage"
)

// The Messages API as Ask Semper uses it (docs/CLAUDE_API.md, the claude-api
// skill): streamed, adaptive thinking left on (the default on these models),
// medium effort for a few reads and a short answer, tool_choice auto (forced
// tool use is refused on Claude Sonnet 5.5), and the system prompt and tools
// cached.
const (
	messagesPath = "/v1/messages"
	// turnTokens caps one turn's output, thinking included.
	turnTokens = 8000
	effort     = "medium"
	// betaFallback lets a refused turn be served again by the model Anthropic
	// picks for that refusal ("fallbacks": "default", fallsBack).
	betaFallback = "server-side-fallback-2026-07-01"
)

// AnthropicOptions configures the Anthropic model.
type AnthropicOptions struct {
	Key   string
	Model string // ModelSonnet or ModelHaiku
	// BaseURL and Policy point tests and the fake model at loopback. Set them
	// in code only; empty is https://api.anthropic.com.
	BaseURL  string
	Policy   claudeapi.Policy
	Registry *secrets.Registry
	// Timeout bounds one turn; default 60 s.
	Timeout time.Duration
}

type anthropicModel struct {
	model string
	c     *claudeapi.Client
}

// NewAnthropic returns the person's Claude model behind their key. The key is
// registered for redaction at once and goes only to api.anthropic.com, with
// no redirects (claudeapi.Policy).
func NewAnthropic(o AnthropicOptions) (Model, error) {
	if o.Timeout <= 0 {
		o.Timeout = 60 * time.Second
	}
	beta := ""
	if fallsBack(o.Model) {
		beta = betaFallback
	}
	c, err := claudeapi.NewClient(o.Key, claudeapi.Options{BaseURL: o.BaseURL, Policy: o.Policy, Registry: o.Registry, Auth: claudeapi.APIKey,
		Beta: beta, Timeout: o.Timeout, Usage: calls.Counter{Tool: UsageAnthropic, Routes: AnthropicRoutes}})
	if err != nil {
		return nil, err
	}
	return &anthropicModel{model: o.Model, c: c}, nil
}

func (m *anthropicModel) Name() string  { return m.model }
func (m *anthropicModel) Where() string { return Anthropic }

// CheckKey asks Anthropic about the model with the key, which costs no
// tokens: nil when the key works and may use the model.
func CheckKey(ctx context.Context, m Model) error {
	am, ok := m.(*anthropicModel)
	if !ok {
		return nil
	}
	_, err := am.c.Do(ctx, http.MethodGet, "/v1/models/"+am.model, nil, nil, nil)
	if err != nil {
		return apiFail(err)
	}
	return nil
}

func (m *anthropicModel) Start(system string, tools []Tool, question string) Chat {
	q, _ := json.Marshal(question)
	return &anthropicChat{m: m, system: system, tools: toolParams(tools), choice: "auto",
		messages: []message{{Role: "user", Content: q}}}
}

func toolParams(tools []Tool) []map[string]any {
	ts := make([]map[string]any, len(tools))
	for i, t := range tools {
		ts[i] = map[string]any{"name": t.Name, "description": t.Description, "input_schema": t.Schema, "eager_input_streaming": true}
	}
	return ts
}

type message struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type anthropicChat struct {
	m        *anthropicModel
	system   string
	tools    []map[string]any
	choice   string
	messages []message
	// kept: a Semper bot's conversation (Resume), which goes on later. A
	// longer turn, and a turn that did not end well is left out.
	kept      bool
	container container
	read      func(id string) ([]byte, error) // a file's bytes
}

type cache struct {
	Type string `json:"type"`
	TTL  string `json:"ttl,omitempty"`
}

func (c *anthropicChat) request() (map[string]any, error) {
	messages, files, err := c.withFiles()
	if err != nil {
		return nil, err
	}
	keep := cache{Type: "ephemeral"}
	if files {
		// A file is read again with every turn. For an hour that costs a
		// tenth or less, also when the person takes a while to answer.
		keep.TTL = "1h"
	}
	req := map[string]any{
		"model":      c.m.model,
		"max_tokens": turnTokens,
		"stream":     true,
		// One read point on the fixed part (tools and system render first),
		// and the automatic one on the growing tail (the claude-api skill,
		// prompt caching: the robust combination for agent loops).
		"system":        []map[string]any{{"type": "text", "text": c.system, "cache_control": keep}},
		"cache_control": keep,
		"tools":         c.tools,
		"tool_choice":   map[string]string{"type": c.choice},
		"messages":      messages,
		"output_config": map[string]string{"effort": effort},
	}
	if fallsBack(c.m.model) {
		req["fallbacks"] = "default"
	}
	if c.kept {
		req["max_tokens"] = botTurnTokens
	}
	if c.container.ID != "" {
		req["container"] = c.container.ID
	}
	return req, nil
}

func (c *anthropicChat) Next(ctx context.Context, draft func(string)) (Turn, error) {
	req, err := c.request()
	if err != nil {
		return Turn{}, err
	}
	body, err := c.m.c.Stream(ctx, messagesPath, req)
	if err != nil {
		err = apiFail(err)
		var e *Error
		if errors.As(err, &e) && e.Kind == FailRequest {
			e.tool = c.blamed(e)
		}
		return Turn{}, err
	}
	defer body.Close()
	acc := newAccumulator(draft)
	if err := readEvents(body, acc.event); err != nil {
		if ctx.Err() != nil {
			return Turn{}, ctx.Err()
		}
		return Turn{}, err
	}
	turn, content, err := acc.turn()
	if err != nil {
		return Turn{}, err
	}
	if c.kept && (turn.Stop == StopLength || turn.Stop == StopRefusal || turn.Stop == StopOther) {
		return turn, nil
	}
	if acc.container.ID != "" {
		c.container = acc.container
	}
	if string(content) == "[]" {
		return turn, nil // it said nothing: a message without content has no place in the conversation
	}
	c.messages = append(c.messages, message{Role: "assistant", Content: content})
	return turn, nil
}

func (c *anthropicChat) Answer(results []Result, noMoreTools bool) {
	blocks := make([]map[string]any, len(results))
	for i, r := range results {
		b := map[string]any{"type": "tool_result", "tool_use_id": r.CallID, "content": r.Content}
		if len(r.Files) > 0 {
			b["content"] = append([]any{map[string]any{"type": "text", "text": r.Content}}, keptFiles(r.Files)...)
		}
		if r.IsError {
			b["is_error"] = true
		}
		blocks[i] = b
	}
	content, _ := json.Marshal(blocks)
	c.messages = append(c.messages, message{Role: "user", Content: content})
	if noMoreTools {
		c.choice = "none"
	}
}

// toolAt is how Anthropic names the tool it refused a request for: by its
// place in the list ("tools.12.custom.input_schema: ...").
var toolAt = regexp.MustCompile(`^tools\.(\d+)\.`)

func (c *anthropicChat) blamed(e *Error) string {
	var ae *claudeapi.APIError
	if !errors.As(e.Err, &ae) {
		return ""
	}
	at := toolAt.FindStringSubmatch(ae.Message)
	if at == nil {
		return ""
	}
	if i, err := strconv.Atoi(at[1]); err == nil && i < len(c.tools) {
		name, _ := c.tools[i]["name"].(string)
		return name
	}
	return ""
}

// apiFail sorts an error from claudeapi into a kind of failure.
func apiFail(err error) error {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return err
	}
	var ae *claudeapi.APIError
	if errors.As(err, &ae) {
		detail := fmt.Sprintf("HTTP %d %s: %s", ae.Status, ae.Type, ae.Message)
		switch {
		// No type of its own for an account with no credit: Anthropic says it in words.
		case ae.Status == http.StatusPaymentRequired || ae.Code == "enforced_spend_limit_reached" || strings.Contains(ae.Message, "credit balance"):
			return fail(FailCredit, detail, err)
		case ae.Status == http.StatusNotFound || strings.Contains(ae.Message, "data retention"):
			return fail(FailModel, detail, err)
		case ae.Status == http.StatusUnauthorized || ae.Status == http.StatusForbidden:
			return fail(FailAuth, detail, err)
		case ae.Status == http.StatusTooManyRequests:
			return fail(FailRate, detail, err)
		case ae.Status == 529 || ae.Type == "overloaded_error":
			return fail(FailBusy, detail, err)
		case ae.Status >= 500:
			return fail(FailDown, detail, err)
		}
		return fail(FailRequest, detail, err)
	}
	if errors.Is(err, claudeapi.ErrHostNotAllowed) {
		return fail(FailRequest, err.Error(), err)
	}
	return fail(FailDown, err.Error(), err)
}

// maxEvent is the largest server-sent event line Semper reads.
const maxEvent = 4 << 20

// readEvents reads server-sent events and hands each to fn with its name and
// data. It stops at the end of the stream or at fn's first error.
func readEvents(r io.Reader, fn func(name string, data []byte) error) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), maxEvent)
	var name string
	var data bytes.Buffer
	flush := func() error {
		if data.Len() == 0 && name == "" {
			return nil
		}
		err := fn(name, bytes.TrimSuffix(data.Bytes(), []byte("\n")))
		name = ""
		data.Reset()
		return err
	}
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "":
			if err := flush(); err != nil {
				return err
			}
		case strings.HasPrefix(line, ":"):
			// a comment
		case strings.HasPrefix(line, "event:"):
			name = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			data.WriteString(strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
			data.WriteByte('\n')
		}
	}
	if err := sc.Err(); err != nil {
		return fail(FailDown, "reading the stream: "+err.Error(), err)
	}
	return flush()
}

// accumulator rebuilds one streamed message: its content blocks exactly as
// the API sent them, so thinking blocks and any other block go back
// unchanged on the next turn, plus the stop reason and the tokens.
type accumulator struct {
	draft     func(string)
	blocks    []*block
	byIndex   map[int]*block
	model     string
	stop      string
	in        usage
	out       int64
	container container
	done      bool
}

type block struct {
	fields  map[string]any
	kind    string
	partial strings.Builder // a tool_use block's input, as it streams
	bad     bool
}

func newAccumulator(draft func(string)) *accumulator {
	return &accumulator{draft: draft, byIndex: map[int]*block{}}
}

type usage struct {
	InputTokens         int64 `json:"input_tokens"`
	CacheCreationTokens int64 `json:"cache_creation_input_tokens"`
	CacheReadTokens     int64 `json:"cache_read_input_tokens"`
	OutputTokens        int64 `json:"output_tokens"`
}

// most is the larger of each count: a later event repeats the earlier ones.
func (u usage) most(o usage) usage {
	return usage{InputTokens: max(u.InputTokens, o.InputTokens), CacheCreationTokens: max(u.CacheCreationTokens, o.CacheCreationTokens),
		CacheReadTokens: max(u.CacheReadTokens, o.CacheReadTokens), OutputTokens: max(u.OutputTokens, o.OutputTokens)}
}

func decodeMap(raw json.RawMessage) (map[string]any, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var m map[string]any
	if err := d.Decode(&m); err != nil {
		return nil, err
	}
	return m, nil
}

func (a *accumulator) event(name string, data []byte) error {
	var ev struct {
		Type    string          `json:"type"`
		Index   int             `json:"index"`
		Message json.RawMessage `json:"message"`
		Block   json.RawMessage `json:"content_block"`
		Delta   json.RawMessage `json:"delta"`
		Usage   *usage          `json:"usage"`
		Error   *struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, &ev); err != nil {
		return fail(FailAnswer, "an event Semper cannot read", err)
	}
	if ev.Type == "" {
		ev.Type = name
	}
	switch ev.Type {
	case "message_start":
		var m struct {
			Model     string     `json:"model"`
			Usage     usage      `json:"usage"`
			Container *container `json:"container"`
		}
		if err := json.Unmarshal(ev.Message, &m); err != nil {
			return fail(FailAnswer, "message_start", err)
		}
		a.model, a.in, a.out = m.Model, m.Usage, m.Usage.OutputTokens
		if m.Container != nil {
			a.container = *m.Container
		}
	case "content_block_start":
		fields, err := decodeMap(ev.Block)
		if err != nil {
			return fail(FailAnswer, "content_block_start", err)
		}
		kind, _ := fields["type"].(string)
		b := &block{fields: fields, kind: kind}
		a.blocks = append(a.blocks, b)
		a.byIndex[ev.Index] = b
	case "content_block_delta":
		b := a.byIndex[ev.Index]
		if b == nil {
			return fail(FailAnswer, "a delta for a block that did not start", nil)
		}
		return a.delta(b, ev.Delta)
	case "content_block_stop":
		b := a.byIndex[ev.Index]
		if b == nil || (b.kind != "tool_use" && b.kind != "server_tool_use") {
			return nil
		}
		input := strings.TrimSpace(b.partial.String())
		switch {
		case input == "":
			// The whole input came with content_block_start.
		case json.Valid([]byte(input)):
			b.fields["input"] = json.RawMessage(input)
		default:
			b.bad = true
			b.fields["input"] = map[string]any{}
		}
	case "message_delta":
		var d struct {
			StopReason string     `json:"stop_reason"`
			Container  *container `json:"container"`
		}
		_ = json.Unmarshal(ev.Delta, &d)
		if d.StopReason != "" {
			a.stop = d.StopReason
		}
		if d.Container != nil {
			a.container = *d.Container
		}
		if ev.Usage != nil {
			a.out = max(a.out, ev.Usage.OutputTokens)
			a.in = a.in.most(*ev.Usage)
		}
	case "message_stop":
		a.done = true
	case "error":
		if ev.Error == nil {
			return fail(FailDown, "an error event", nil)
		}
		detail := ev.Error.Type + ": " + ev.Error.Message
		if ev.Error.Type == "overloaded_error" {
			return fail(FailBusy, detail, nil)
		}
		return fail(FailDown, detail, nil)
	case "ping":
	}
	return nil
}

func (a *accumulator) delta(b *block, raw json.RawMessage) error {
	var d struct {
		Type        string          `json:"type"`
		Text        string          `json:"text"`
		PartialJSON string          `json:"partial_json"`
		Thinking    string          `json:"thinking"`
		Signature   string          `json:"signature"`
		Citation    json.RawMessage `json:"citation"`
	}
	if err := json.Unmarshal(raw, &d); err != nil {
		return fail(FailAnswer, "a delta Semper cannot read", err)
	}
	switch d.Type {
	case "text_delta":
		s, _ := b.fields["text"].(string)
		b.fields["text"] = s + d.Text
		if a.draft != nil && d.Text != "" {
			a.draft(d.Text)
		}
	case "input_json_delta":
		b.partial.WriteString(d.PartialJSON)
	case "thinking_delta":
		s, _ := b.fields["thinking"].(string)
		b.fields["thinking"] = s + d.Thinking
	case "signature_delta":
		s, _ := b.fields["signature"].(string)
		b.fields["signature"] = s + d.Signature
	case "citations_delta":
		list, _ := b.fields["citations"].([]any)
		b.fields["citations"] = append(list, d.Citation)
	default:
		// A block Semper cannot rebuild would go back changed: stop here
		// rather than send the API a history it did not write.
		return fail(FailAnswer, "a delta of type "+d.Type, nil)
	}
	return nil
}

// turn is the message as a Turn, and its content to send back.
func (a *accumulator) turn() (Turn, json.RawMessage, error) {
	if !a.done {
		return Turn{}, nil, fail(FailAnswer, "the stream ended before the message did", nil)
	}
	t := Turn{Model: a.model, Used: a.used()}
	t.Tokens = t.Used.Total()
	kept := goesBack(a.blocks)
	blocks := make([]map[string]any, 0, len(kept))
	var text strings.Builder
	for _, b := range kept {
		blocks = append(blocks, b.fields)
		switch b.kind {
		case "text":
			s, _ := b.fields["text"].(string)
			text.WriteString(s)
		case "tool_use":
			id, _ := b.fields["id"].(string)
			name, _ := b.fields["name"].(string)
			input, err := json.Marshal(b.fields["input"])
			if err != nil || b.fields["input"] == nil {
				input = []byte("{}")
			}
			t.Calls = append(t.Calls, Call{ID: id, Name: name, Input: input, Bad: b.bad})
		case "server_tool_use":
			if s := fact.StepTarget(rawInput(b.fields["input"])); s != "" {
				t.Searches = append(t.Searches, s)
			}
		}
	}
	t.Text = text.String()
	switch a.stop {
	case "tool_use":
		t.Stop = StopTools
	case "max_tokens", "model_context_window_exceeded":
		t.Stop = StopLength
	case "refusal":
		t.Stop = StopRefusal
	case "pause_turn":
		t.Stop = StopPause
	case "end_turn", "stop_sequence", "":
		t.Stop = StopEnd
		if len(t.Calls) > 0 {
			t.Stop = StopTools
		}
	default:
		t.Stop = StopOther
	}
	content, err := json.Marshal(blocks)
	if err != nil {
		return Turn{}, nil, fail(FailAnswer, "rebuilding the message", err)
	}
	return t, content, nil
}

// goesBack is the blocks that count, and that the API takes back. They are
// all of them, unless the model declined half way and another one went on
// ("fallbacks"): a fallback block marks where. Of what came before the last
// one, the words stay, and Anthropic's own tools with their results. What the
// first model thought, and the calls it asked for, do not.
func goesBack(all []*block) []*block {
	at := -1
	answered := map[string]bool{} // Anthropic's own calls that have a result
	for i, b := range all {
		if b.kind == "fallback" {
			at = i
		}
		if id, _ := b.fields["tool_use_id"].(string); id != "" {
			answered[id] = true
		}
	}
	if at < 0 {
		return all
	}
	var out []*block
	for _, b := range all[:at] {
		id, _ := b.fields["id"].(string)
		if b.kind == "text" || b.kind == "fallback" || strings.HasSuffix(b.kind, "_tool_result") || b.kind == "server_tool_use" && answered[id] {
			out = append(out, b)
		}
	}
	return append(out, all[at:]...)
}

func rawInput(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}
