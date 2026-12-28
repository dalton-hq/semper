package askmodel

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dalton-hq/semper/internal/attach"
	"github.com/dalton-hq/semper/internal/codexapp"
	"github.com/dalton-hq/semper/internal/fact"
)

// The Codex on this computer (DECISIONS 395 to 397). Semper starts it for a
// question, or for a stretch of a bot's work, and gives it Semper's tools.
// Codex asks its model as often as the work takes; each time it calls a tool,
// Next returns, Semper runs the tool, and Codex waits for the answer in the
// same turn. That way OpenAI reads the conversation from its cache.
//
// The conversation is Semper's: it is kept here, as items of OpenAI's
// Responses API. When a bot waits for the person, or Semper stops, Codex ends
// (Close). A new one is told what was said and done so far, and goes on.

const (
	// codexQuiet is how long Semper listens for one more call of the same
	// answer before it runs the ones it has. A later one comes with the next turn.
	codexQuiet = 250 * time.Millisecond
	// codexSettle is how long a turn that is given up may take to say what it
	// used, and codexStill how long it is silent before Semper gives it up.
	codexSettle = 3 * time.Second
	codexStill  = 500 * time.Millisecond
)

// codexOnly is what Codex is told besides the bot's own instructions.
const codexOnly = "You run inside Semper, not in the Codex app. The functions you are given are all you have: no shell, no files, no web and no other tools of your own. " +
	"Semper runs each function, and some wait until the person approves them. When you are done, your last message is what the person reads."

// CodexGoOn starts a turn that has nothing new from the person: a conversation
// goes on after what its tools returned. It is Semper's own, and not kept.
const CodexGoOn = "Go on from what your functions returned."

// CodexOptions are how to reach the Codex on this computer.
type CodexOptions struct {
	Launch  codexapp.Launch
	Dir     string // the empty folder it stands in
	Version string // Semper's, which Codex is told
	Setup   Setup
}

type codexModel struct{ o CodexOptions }

// NewCodex is the model Codex thinks with. Nothing starts until it is asked.
func NewCodex(o CodexOptions) Resumer { return &codexModel{o: o} }

func (m *codexModel) Name() string  { return m.o.Setup.Model }
func (m *codexModel) Where() string { return Codex }

// Sight is what Codex said of the model when it was picked: asking again
// would start it each time a composer opens.
func (m *codexModel) Sight(context.Context) Sight {
	if m.o.Setup.Blind {
		return Blind
	}
	return Sees
}

func (m *codexModel) Start(system string, tools []Tool, question string) Chat {
	c := &codexChat{m: m, system: system, tools: tools}
	c.Say(question)
	return c
}

func (m *codexModel) Resume(r Resume) (Keeper, error) {
	if r.Web {
		return nil, errors.New("a chat with Codex cannot search the web from here: that runs at Anthropic")
	}
	c := &codexChat{m: m, system: r.System, tools: r.Tools, read: r.Read}
	for i, raw := range r.Messages {
		var it codexItem
		if err := json.Unmarshal(raw, &it); err != nil {
			return nil, fmt.Errorf("message %d of the kept conversation is not readable: %w", i, err)
		}
		c.items = append(c.items, it)
	}
	return c, nil
}

// codexItem is one item of a conversation, as Semper keeps it: a message, a
// call, or what a call returned.
type codexItem struct {
	Type      string  `json:"type"`
	Role      string  `json:"role,omitempty"`
	Text      string  `json:"text,omitempty"` // a message's words
	CallID    string  `json:"call_id,omitempty"`
	Name      string  `json:"name,omitempty"`
	Arguments string  `json:"arguments,omitempty"`
	Output    *string `json:"output,omitempty"`
	// Files is only in what is kept: what goes out has the bytes.
	Files []File `json:"semper_file,omitempty"`

	failed bool // the call came to nothing: only the run that waits is told
}

const (
	itemMessage = "message"
	itemCall    = "function_call"
	itemOutput  = "function_call_output"
)

type codexChat struct {
	m      *codexModel
	system string
	tools  []Tool
	read   func(id string) ([]byte, error)
	items  []codexItem
	run    *codexRun // the Codex that has the first sent items; nil when none runs
}

// codexRun is a Codex that runs, with the conversation so far.
type codexRun struct {
	client  *codexapp.Client
	thread  codexapp.Thread
	turn    string // the turn that waits for what its calls return, or ""
	pending map[string]codexapp.Call
	sent    int         // how many of the chat's items it has
	total   fact.Tokens // what it used
	told    fact.Tokens // how much of that a turn of Semper's told of
}

func (c *codexChat) Say(text string, files ...File) {
	c.items = append(c.items, codexItem{Type: itemMessage, Role: "user", Text: text, Files: files})
}

// Answer adds what the calls returned. The model may still call a tool after
// noMoreTools: the answer to that is a refusal, and each question has its cap.
func (c *codexChat) Answer(results []Result, _ bool) {
	for _, r := range results {
		c.items = append(c.items, codexItem{Type: itemOutput, CallID: r.CallID, Output: str(r.Content), Files: r.Files, failed: r.IsError})
	}
}

func (c *codexChat) Messages() []json.RawMessage { return rawMessages(c.items) }

func (c *codexChat) Container() string { return "" }

// goesOn reports whether the Codex that runs can take what is new: what all
// the calls it waits for returned, or one message after its turn ended.
func (c *codexChat) goesOn() bool {
	fresh := c.items[c.run.sent:]
	if c.run.turn == "" {
		return len(fresh) == 1 && fresh[0].Type == itemMessage && fresh[0].Role == "user"
	}
	left := len(c.run.pending)
	for _, it := range fresh {
		if _, waits := c.run.pending[it.CallID]; it.Type != itemOutput || !waits {
			return false
		}
		left--
	}
	return left == 0
}

func (c *codexChat) Next(ctx context.Context, draft func(string)) (Turn, error) {
	var t Turn
	if c.run != nil && !c.goesOn() {
		t.Used = c.Close(ctx)
	}
	had := len(c.items)
	err := c.goOn(ctx)
	if err == nil {
		err = c.listen(ctx, draft, &t)
	}
	if c.run != nil {
		t.Used = t.Used.Add(c.run.untold())
	}
	t.Tokens = t.Used.Total()
	if err != nil || t.Stop == StopRefusal {
		c.drop()
		c.items = c.items[:had] // half an answer is no part of the conversation
	}
	if ctx.Err() != nil {
		return t, ctx.Err()
	}
	return t, codexFail(err, c.tools)
}

// untold is what was used and not told of yet.
func (r *codexRun) untold() fact.Tokens {
	n := fact.Tokens{Input: r.total.Input - r.told.Input, Output: r.total.Output - r.told.Output,
		CacheRead: r.total.CacheRead - r.told.CacheRead, CacheWrite: r.total.CacheWrite - r.told.CacheWrite}
	r.told = r.total
	return n
}

func (c *codexChat) drop() {
	if c.run != nil {
		c.run.client.Close()
		c.run = nil
	}
}

// goOn gives Codex what is new, and starts one first when none runs.
func (c *codexChat) goOn(ctx context.Context) error {
	if c.run == nil {
		return c.begin(ctx)
	}
	r := c.run
	fresh := c.items[r.sent:]
	if r.turn == "" {
		input, err := c.input(fresh[0])
		if err != nil {
			return err
		}
		r.turn, err = r.client.Turn(ctx, r.thread.ID, c.m.o.Setup.Effort, input)
		r.sent = len(c.items)
		return err
	}
	for _, it := range fresh {
		words, pictures, err := c.filled(it)
		if err != nil {
			return err
		}
		parts := []codexapp.Part{{Type: "inputText", Text: words}}
		for _, p := range pictures {
			parts = append(parts, codexapp.Part{Type: "inputImage", URL: p})
		}
		if err := r.client.Return(r.pending[it.CallID], !it.failed, parts); err != nil {
			return err
		}
		delete(r.pending, it.CallID)
	}
	r.sent = len(c.items)
	return nil
}

// begin starts a Codex and tells it the conversation so far.
func (c *codexChat) begin(ctx context.Context) error {
	before, last := c.items, codexItem{Type: itemMessage, Role: "user", Text: CodexGoOn}
	if n := len(before); n > 0 && before[n-1].Type == itemMessage && before[n-1].Role == "user" {
		before, last = before[:n-1], before[n-1]
	}
	// The files first: when one is gone nothing starts.
	input, err := c.input(last)
	if err != nil {
		return err
	}
	told := make([]json.RawMessage, len(before))
	for i, it := range before {
		if told[i], err = c.out(it); err != nil {
			return err
		}
	}
	start := codexapp.Start{Model: c.m.o.Setup.Model, System: c.system, Developer: codexOnly, Dir: c.m.o.Dir}
	for _, t := range c.tools {
		start.Tools = append(start.Tools, codexapp.Tool{Name: codexTool(t.Name), Description: t.Description, Schema: t.Schema})
	}
	client, err := codexapp.Open(ctx, c.m.o.Launch, c.m.o.Version)
	if err != nil {
		return started(err)
	}
	r := &codexRun{client: client, pending: map[string]codexapp.Call{}, sent: len(c.items)}
	c.run = r
	if _, err := client.Account(ctx); err != nil {
		return started(err)
	}
	if r.thread, err = client.Begin(ctx, start); err != nil {
		return err
	}
	if err := client.Tell(ctx, r.thread.ID, told); err != nil {
		return err
	}
	r.turn, err = client.Turn(ctx, r.thread.ID, c.m.o.Setup.Effort, input)
	return err
}

// started is an error of Codex's first moments: when it is gone by then it did
// not start.
func started(err error) error {
	if errors.Is(err, codexapp.ErrGone) {
		return &codexapp.StateError{State: codexapp.Failed, Err: err}
	}
	return err
}

// listen goes along with a turn until Codex calls tools or is done.
func (c *codexChat) listen(ctx context.Context, draft func(string), t *Turn) error {
	r := c.run
	stop := context.AfterFunc(ctx, r.client.Close) // stopped: it ends now
	defer stop()
	t.Model = r.thread.Model
	var said []string
	var until time.Time // when to stop listening for one more call
	apart := false      // the draft has a gap before the next message
	for {
		wait, cancel := ctx, context.CancelFunc(func() {})
		if !until.IsZero() {
			wait, cancel = context.WithDeadline(ctx, until)
		}
		m, err := r.client.Receive(wait)
		cancel()
		t.Text = strings.Join(said, "\n\n")
		if err != nil {
			if ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
				t.Stop = StopTools
				return nil
			}
			return err
		}
		e := codexapp.Read(m)
		if e.Kind == codexapp.KindBeyond {
			return fail(FailBeyond, e.Item, nil)
		}
		if e.Turn != "" && e.Turn != r.turn {
			continue
		}
		switch e.Kind {
		case codexapp.KindWrites:
			if draft != nil && e.Text != "" {
				if len(said) > 0 && !apart {
					draft("\n\n")
					apart = true
				}
				draft(e.Text)
			}
		case codexapp.KindSaid:
			if e.Text != "" {
				said, apart = append(said, e.Text), false
				c.items = append(c.items, codexItem{Type: itemMessage, Role: "assistant", Text: e.Text})
			}
		case codexapp.KindCall:
			call, ok := c.call(e.Call)
			if !ok {
				return fail(FailBeyond, "a tool it was not given: "+codexapp.Scrub(e.Call.Tool), nil)
			}
			t.Calls = append(t.Calls, call)
			r.pending[call.ID] = e.Call
			c.items = append(c.items, codexItem{Type: itemCall, CallID: call.ID, Name: call.Name, Arguments: string(call.Input)})
			until = time.Now().Add(codexQuiet)
		case codexapp.KindUsage:
			r.total = e.Usage.Tokens()
		case codexapp.KindModel:
			if e.Model != "" {
				r.thread.Model, t.Model = e.Model, e.Model
			}
		case codexapp.KindEnd:
			r.turn, r.sent = "", len(c.items)
			switch {
			case e.Status == codexapp.Completed && len(t.Calls) == 0:
				t.Stop = StopEnd
				return nil
			case declined(e.Why):
				t.Stop = StopRefusal
				return nil
			}
			return codexWhy(e)
		}
		r.sent = len(c.items)
	}
}

// call is a call as Semper takes it. ok is false for a tool Codex was not
// given, and for a call with a name another one had.
func (c *codexChat) call(e codexapp.Call) (Call, bool) {
	i := slices.IndexFunc(c.tools, func(t Tool) bool { return codexTool(t.Name) == e.Tool })
	if i < 0 || slices.ContainsFunc(c.items, func(it codexItem) bool { return it.Type == itemCall && it.CallID == e.ID }) {
		return Call{}, false
	}
	in := bytes.TrimSpace(e.Input)
	if len(in) == 0 || bytes.Equal(in, []byte("null")) {
		in = []byte("{}")
	}
	return Call{ID: e.ID, Name: c.tools[i].Name, Input: in, Bad: in[0] != '{'}, true
}

// Close ends the Codex that runs. A turn that waits for a call is ended
// first, since only then does Codex say what it used.
func (c *codexChat) Close(ctx context.Context) fact.Tokens {
	r := c.run
	if r == nil {
		return fact.Tokens{}
	}
	if r.turn != "" && ctx.Err() == nil {
		r.settle(ctx)
	}
	c.drop()
	return r.untold()
}

func (r *codexRun) settle(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, codexSettle)
	defer cancel()
	// hear is false once the turn ended, or nothing more is to come.
	hear := func(ctx context.Context) bool {
		m, err := r.client.Receive(ctx)
		if err != nil {
			return false
		}
		e := codexapp.Read(m)
		if e.Kind == codexapp.KindUsage {
			r.total = e.Usage.Tokens()
		}
		return e.Kind != codexapp.KindEnd && e.Kind != codexapp.KindBeyond
	}
	// The answer with the call may still be coming in.
	for {
		still, cancel := context.WithTimeout(ctx, codexStill)
		more := hear(still)
		quiet := still.Err() != nil
		cancel()
		if quiet {
			break
		} else if !more {
			return
		}
	}
	if r.client.Interrupt(ctx, r.thread.ID, r.turn) != nil {
		return
	}
	for hear(ctx) {
	}
}

// ---------- what goes out ----------

// codexTool is a tool's name as Codex takes it: some names are its own.
func codexTool(name string) string {
	if name == "mcp" || strings.HasPrefix(name, "mcp__") || name == "exec_command" || name == "shell_command" {
		return "semper_" + name
	}
	return name
}

// filled is an item's words, with its text files in front of them, and its
// pictures as data: addresses. Every file goes through bytesOf.
func (c *codexChat) filled(it codexItem) (words string, pictures []string, err error) {
	words = it.Text
	if it.Output != nil {
		words = *it.Output
	}
	var before []string
	for _, f := range it.Files {
		data, may, err := bytesOf(c.read, f, Codex)
		switch {
		case err != nil:
			return "", nil, err
		case !may:
			before = append(before, notHere(f))
		case attach.IsImage(f.MIME):
			pictures = append(pictures, "data:"+f.MIME+";base64,"+base64.StdEncoding.EncodeToString(data))
		case f.MIME == attach.PDF:
			before = append(before, "["+title(f.Name)+" is a PDF, which you cannot read here.]")
		default:
			before = append(before, FileText(f.Name, string(data)))
		}
	}
	if len(before) > 0 && it.Output != nil {
		return strings.Join(append([]string{words}, before...), "\n\n"), pictures, nil
	}
	return strings.Join(append(before, words), "\n\n"), pictures, nil
}

// input is a message of the person's as a turn takes it.
func (c *codexChat) input(it codexItem) ([]codexapp.Input, error) {
	words, pictures, err := c.filled(it)
	if err != nil {
		return nil, err
	}
	var out []codexapp.Input
	for _, p := range pictures {
		out = append(out, codexapp.Input{Type: "image", URL: p})
	}
	return append(out, codexapp.Input{Type: "text", Text: words}), nil
}

// out is an item of what was said before, as the Responses API takes it. No
// item has an id: OpenAI keeps none of this, so there is nothing to refer to.
func (c *codexChat) out(it codexItem) (json.RawMessage, error) {
	type part struct {
		Type string `json:"type"`
		Text string `json:"text,omitempty"`
		URL  string `json:"image_url,omitempty"`
	}
	if it.Type == itemCall {
		return json.Marshal(map[string]string{"type": itemCall, "call_id": it.CallID, "name": codexTool(it.Name), "arguments": it.Arguments})
	}
	words, pictures, err := c.filled(it)
	if err != nil {
		return nil, err
	}
	if it.Role == "assistant" {
		return json.Marshal(map[string]any{"type": itemMessage, "role": it.Role, "content": []part{{Type: "output_text", Text: words}}})
	}
	var parts []part
	for _, p := range pictures {
		parts = append(parts, part{Type: "input_image", URL: p})
	}
	if it.Type != itemOutput {
		return json.Marshal(map[string]any{"type": itemMessage, "role": it.Role, "content": append(parts, part{Type: "input_text", Text: words})})
	}
	if len(parts) == 0 {
		return json.Marshal(map[string]string{"type": itemOutput, "call_id": it.CallID, "output": words})
	}
	return json.Marshal(map[string]any{"type": itemOutput, "call_id": it.CallID, "output": append([]part{{Type: "input_text", Text: words}}, parts...)})
}

// ---------- why it did not answer ----------

// declined reports a turn OpenAI, or the person's company, did not allow.
func declined(w codexapp.Why) bool {
	return slices.Contains([]string{"cyberPolicy", "bioPolicy", "misalignmentPolicyViolation", "inferenceHookDenied"}, w.Code)
}

// codexWhy is why a turn ended without an answer.
func codexWhy(e codexapp.Event) error {
	said := e.Why.String()
	if e.Status == codexapp.Interrupted {
		return fail(FailDown, "the turn was interrupted", nil)
	}
	switch e.Why.Status {
	case 401:
		return fail(FailSignedOut, said, nil)
	case 429:
		return fail(FailRate, said, nil)
	}
	switch e.Why.Code {
	case "unauthorized":
		return fail(FailSignedOut, said, nil)
	case "usageLimitExceeded", "apiKeySpendLimitExceeded", "projectSpendLimitExceeded", "organizationSpendLimitExceeded", "gatewaySpendLimitExceeded", "sessionBudgetExceeded":
		return fail(FailCredit, said, nil)
	case "rateLimitExceeded":
		return fail(FailRate, said, nil)
	case "serverOverloaded", "flexUnavailable", "policyCapacityUnavailable":
		return fail(FailBusy, said, nil)
	case "modelNotFound":
		return fail(FailModel, said, nil)
	case "contextWindowExceeded":
		return fail(FailRequest, tooLong+said, nil)
	case "badRequest":
		return fail(FailRequest, said, nil)
	}
	return fail(FailDown, said, nil)
}

// tooLong is what TooLong looks for.
const tooLong = "prompt is too long: "

// codexFail is an error of Codex's as the rest of Semper reads it.
func codexFail(err error, tools []Tool) error {
	var state *codexapp.StateError
	var refusal *codexapp.RPCError
	var ours *Error
	switch {
	case err == nil:
		return nil
	case errors.As(err, &ours):
		return err
	case errors.As(err, &state):
		kind, ok := map[codexapp.State]string{codexapp.Missing: FailMissing, codexapp.SignedOut: FailSignedOut, codexapp.Old: FailOld, codexapp.Other: FailOther}[state.State]
		if !ok {
			kind = FailStart
		}
		return fail(kind, err.Error(), err)
	case errors.As(err, &refusal):
		e := fail(FailRequest, refusal.Error(), err)
		if strings.Contains(refusal.Message, "exceeds the maximum length") {
			e.Detail = tooLong + e.Detail
		}
		if strings.HasPrefix(refusal.Message, "dynamic tool") {
			for _, t := range tools {
				if slices.Contains(strings.FieldsFunc(refusal.Message, func(r rune) bool { return r == ' ' || r == ':' }), codexTool(t.Name)) {
					e.tool = t.Name
				}
			}
		}
		return e
	}
	return fail(FailDown, err.Error(), err)
}
