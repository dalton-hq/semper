// Package codexmock is a stand-in for `codex app-server`: the same messages
// over the same pipe, after the schema codex-cli 0.180.0 writes
// (`codex app-server generate-json-schema --experimental`) and OpenAI's page
// (https://learn.chatgpt.com/docs/app-server). It has no account and no model,
// and contacts nobody. It refuses what the real one refuses: a request before
// the greeting, a conversation in isolation that is not a fresh one of its
// own, an empty message, a tool with a reserved name.
//
// Tests and the demo think with it. Nothing in Semper starts a real Codex to
// be tested.
package codexmock

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dalton-hq/semper/internal/codexapp"
)

// The accounts a stand-in can have.
const (
	ChatGPT   = "chatgpt"
	APIKey    = "apiKey"
	SignedOut = ""
	Bedrock   = "amazonBedrock"
)

// Address stands in the account's answer, as the real one's does: nothing of
// Semper's may ever show or keep it.
const Address = "someone.private@example.com"

// Request is what the model behind a stand-in gets: the whole conversation.
type Request struct {
	Model, System, Developer string
	Effort                   string
	Tools                    []string
	// Items are the conversation so far, in the Responses API's shape.
	Items []Item
}

// Item is one item of a conversation.
type Item struct {
	Type      string          `json:"type"`
	Role      string          `json:"role,omitempty"`
	Content   []Part          `json:"content,omitempty"`
	CallID    string          `json:"call_id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Arguments string          `json:"arguments,omitempty"`
	Output    json.RawMessage `json:"output,omitempty"` // text, or a list of parts
}

// Part is a part of a message or of what a tool returned.
type Part struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	ImageURL string `json:"image_url,omitempty"`
}

// Words are the item's words.
func (i Item) Words() string {
	var s string
	if json.Unmarshal(i.Output, &s) == nil {
		return s
	}
	parts := i.Content
	if len(i.Output) > 0 {
		_ = json.Unmarshal(i.Output, &parts)
	}
	var out []string
	for _, p := range parts {
		if p.Text != "" {
			out = append(out, p.Text)
		}
	}
	return strings.Join(out, "\n")
}

// Images are the data: addresses of the item's pictures.
func (i Item) Images() []string {
	parts := i.Content
	if len(i.Output) > 0 {
		_ = json.Unmarshal(i.Output, &parts)
	}
	var out []string
	for _, p := range parts {
		if p.ImageURL != "" {
			out = append(out, p.ImageURL)
		}
	}
	return out
}

// Answer is what the model says to one request: words, calls, or a failure.
type Answer struct {
	Text  string
	Calls []Call
	// In, Cached and Out are the tokens of this one request.
	In, Cached, Out int64
	Delay           time.Duration // before anything of it
	// Rogue is an item of Codex's own that shows up, such as
	// "commandExecution", and Asks a request for an approval, such as
	// "item/commandExecution/requestApproval".
	Rogue, Asks string
	// Fail ends the turn: codexErrorInfo, a word or an object. FailSays is the
	// message that comes with it.
	Fail     any
	FailSays string
	Die      bool // the app-server ends here, as in a crash
	Reroute  string
}

// Call is one tool call. After is how long after the one before it comes.
type Call struct {
	ID, Tool string
	Input    any
	After    time.Duration
}

// Model is one the stand-in offers.
type Model struct {
	ID, Name string
	First    bool
	Blind    bool
}

// Options make a stand-in.
type Options struct {
	Account string
	Brain   func(Request) Answer
	Models  []Model // nil: two made-up ones
	// Old: it does not know isolatedDynamicTools, and says nothing about it.
	Old bool
	// Ancient: it does not know account/read at all.
	Ancient bool
	// Provider is the one it thinks with whatever it is asked for; "" follows.
	Provider string
	// Deaf: it does not end when its stdin closes.
	Deaf bool
}

// DefaultModels are the made-up models a stand-in offers.
var DefaultModels = []Model{{ID: "stand-in-1", Name: "Stand-in 1", First: true}, {ID: "stand-in-1-mini", Name: "Stand-in 1 mini", Blind: true}}

// Server is a stand-in. Each start is one app-server of its own, and Seen is
// what all of them were asked.
type Server struct {
	mu      sync.Mutex
	o       Options
	seen    []Seen
	starts  int
	running int
}

// Seen is one message a stand-in got.
type Seen struct {
	Start  int // which of its starts, from 1
	Method string
	Params json.RawMessage
}

// New makes a stand-in.
func New(o Options) *Server {
	if o.Models == nil {
		o.Models = DefaultModels
	}
	return &Server{o: o}
}

// Set changes it: the person signs out, say.
func (s *Server) Set(change func(*Options)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	change(&s.o)
}

func (s *Server) options() Options {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.o
}

// Seen are the messages with one of these methods, all of them with none.
func (s *Server) Seen(methods ...string) []Seen {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Seen
	for _, m := range s.seen {
		if len(methods) == 0 || slices.Contains(methods, m.Method) {
			out = append(out, m)
		}
	}
	return out
}

// Starts is how often it was started, and Running how many run now.
func (s *Server) Starts() int  { s.mu.Lock(); defer s.mu.Unlock(); return s.starts }
func (s *Server) Running() int { s.mu.Lock(); defer s.mu.Unlock(); return s.running }

// Launch starts one in this process, without a program.
func (s *Server) Launch() (codexapp.Pipe, error) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	p := &pipe{in: inW, out: outR, done: make(chan struct{})}
	go func() {
		defer close(p.done)
		_ = s.Serve(inR, outW)
		outW.Close()
		inR.Close()
	}()
	return p, nil
}

type pipe struct {
	in   *io.PipeWriter
	out  *io.PipeReader
	done chan struct{}
}

func (p *pipe) Read(b []byte) (int, error)  { return p.out.Read(b) }
func (p *pipe) Write(b []byte) (int, error) { return p.in.Write(b) }
func (p *pipe) Close() error {
	p.in.Close()
	p.out.Close()
	<-p.done
	return nil
}

type message struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result any             `json:"result,omitempty"`
	Error  *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func invalid(s string) *rpcError { return &rpcError{Code: -32600, Message: s} }

// one is one app-server.
type one struct {
	s     *Server
	n     int
	write sync.Mutex
	out   io.Writer
	gone  chan struct{}

	mu      sync.Mutex
	greeted bool
	threads map[string]*thread
	asked   map[string]chan json.RawMessage // requests of its own that wait
	ids     int
}

type thread struct {
	req   Request
	turn  string
	stop  chan struct{} // closed: the turn was interrupted
	total codexapp.Usage
}

// Serve is one app-server, until its stdin closes.
func (s *Server) Serve(in io.Reader, out io.Writer) error {
	s.mu.Lock()
	s.starts++
	s.running++
	o := &one{s: s, n: s.starts, out: out, gone: make(chan struct{}), threads: map[string]*thread{}, asked: map[string]chan json.RawMessage{}}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.running--
		s.mu.Unlock()
	}()
	r := bufio.NewReaderSize(in, 64<<10)
	lines := make(chan []byte)
	go func() {
		defer close(lines)
		for {
			b, err := r.ReadBytes('\n')
			if len(b) > 0 {
				select {
				case lines <- b:
				case <-o.gone:
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	for {
		select {
		case <-o.gone:
			return nil // it crashed
		case b, ok := <-lines:
			if !ok {
				if s.options().Deaf {
					select {}
				}
				o.end()
				return nil
			}
			var raw map[string]json.RawMessage
			var m message
			if json.Unmarshal(b, &raw) != nil || json.Unmarshal(b, &m) != nil {
				continue
			}
			if _, has := raw["jsonrpc"]; has {
				return fmt.Errorf("the wire has no jsonrpc field")
			}
			if m.Method == "" {
				o.answered(m.ID, raw["result"])
				continue
			}
			s.mu.Lock()
			s.seen = append(s.seen, Seen{Start: o.n, Method: m.Method, Params: m.Params})
			s.mu.Unlock()
			if len(m.ID) == 0 {
				continue // initialized
			}
			res, then, e := o.handle(m.Method, m.Params)
			if e != nil {
				o.send(message{ID: m.ID, Error: e})
				continue
			}
			o.send(message{ID: m.ID, Result: res})
			if then != nil {
				go then()
			}
		}
	}
}

func (o *one) end() {
	o.mu.Lock()
	defer o.mu.Unlock()
	select {
	case <-o.gone:
	default:
		close(o.gone)
	}
}

func (o *one) send(m message) {
	b, _ := json.Marshal(m)
	o.write.Lock()
	defer o.write.Unlock()
	select {
	case <-o.gone:
	default:
		_, _ = o.out.Write(append(b, '\n'))
	}
}

func (o *one) tell(method string, params any) {
	raw, _ := json.Marshal(params)
	o.send(message{Method: method, Params: raw})
}

func (o *one) answered(id, result json.RawMessage) {
	o.mu.Lock()
	ch := o.asked[string(id)]
	delete(o.asked, string(id))
	o.mu.Unlock()
	if ch != nil {
		ch <- result
	}
}

// ask makes a request of its own and returns where the answer comes.
func (o *one) ask(method string, params any) chan json.RawMessage {
	o.mu.Lock()
	o.ids++
	id := json.RawMessage(fmt.Sprintf(`"srv-%d"`, o.ids))
	ch := make(chan json.RawMessage, 1)
	o.asked[string(id)] = ch
	o.mu.Unlock()
	raw, _ := json.Marshal(params)
	o.send(message{ID: id, Method: method, Params: raw})
	return ch
}

var toolName = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

func (o *one) handle(method string, params json.RawMessage) (result any, then func(), e *rpcError) {
	opt := o.s.options()
	if method == "initialize" {
		var p struct {
			Client struct {
				Name string `json:"name"`
			} `json:"clientInfo"`
			Can struct {
				Experimental bool `json:"experimentalApi"`
			} `json:"capabilities"`
		}
		if json.Unmarshal(params, &p) != nil || p.Client.Name == "" || !p.Can.Experimental {
			return nil, nil, invalid("Invalid request")
		}
		o.greeted = true
		return map[string]string{"userAgent": p.Client.Name + "/0.180.0 (stand-in)", "codexHome": "/stand-in", "platformFamily": "unix", "platformOs": "stand-in"}, nil, nil
	}
	if !o.greeted {
		return nil, nil, invalid("Not initialized")
	}
	switch method {
	case "account/read":
		if opt.Ancient {
			return nil, nil, invalid("Invalid request: unknown variant `account/read`")
		}
		var account any
		switch opt.Account {
		case ChatGPT:
			account = map[string]string{"type": ChatGPT, "email": Address, "planType": "plus"}
		case SignedOut:
		default:
			account = map[string]string{"type": opt.Account}
		}
		return map[string]any{"account": account, "requiresOpenaiAuth": opt.Account != Bedrock, "userId": "user-private"}, nil, nil
	case "model/list":
		data := []map[string]any{}
		for _, m := range opt.Models {
			d := map[string]any{"id": m.ID, "model": m.ID, "displayName": m.Name, "description": "", "hidden": false, "isDefault": m.First,
				"defaultReasoningEffort": "medium", "supportedReasoningEfforts": []any{}}
			if m.Blind {
				d["inputModalities"] = []string{"text"}
			}
			data = append(data, d)
		}
		return map[string]any{"data": data, "nextCursor": nil}, nil, nil
	case "thread/start":
		return o.start(opt, params)
	case "thread/inject_items":
		return o.inject(params)
	case "turn/start":
		return o.turn(params)
	case "turn/interrupt":
		var p struct {
			Thread string `json:"threadId"`
			Turn   string `json:"turnId"`
		}
		_ = json.Unmarshal(params, &p)
		o.mu.Lock()
		defer o.mu.Unlock()
		t := o.threads[p.Thread]
		if t == nil || t.turn != p.Turn || t.turn == "" {
			return nil, nil, invalid("no active turn to interrupt")
		}
		select {
		case <-t.stop:
		default:
			close(t.stop)
		}
		return map[string]any{}, nil, nil
	}
	return nil, nil, invalid("Invalid request: unknown variant `" + method + "`")
}

func (o *one) start(opt Options, params json.RawMessage) (any, func(), *rpcError) {
	var p struct {
		Isolated  bool              `json:"isolatedDynamicTools"`
		Ephemeral bool              `json:"ephemeral"`
		Envs      *[]any            `json:"environments"`
		Base      *string           `json:"baseInstructions"`
		Developer *string           `json:"developerInstructions"`
		Roots     []json.RawMessage `json:"selectedCapabilityRoots"`
		Model     string            `json:"model"`
		Provider  string            `json:"modelProvider"`
		Approval  string            `json:"approvalPolicy"`
		Sandbox   string            `json:"sandbox"`
		Tools     []struct {
			Type        string          `json:"type"`
			Name        string          `json:"name"`
			Description *string         `json:"description"`
			Schema      json.RawMessage `json:"inputSchema"`
		} `json:"dynamicTools"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, nil, invalid("Invalid request: " + err.Error())
	}
	t := &thread{req: Request{Model: p.Model}}
	if t.req.Model == "" {
		t.req.Model = opt.Models[0].ID
	}
	names := map[string]bool{}
	for _, tool := range p.Tools {
		var schema map[string]any
		switch {
		case tool.Type != "function" || tool.Description == nil:
			return nil, nil, invalid("Invalid request: missing field")
		case !toolName.MatchString(tool.Name):
			return nil, nil, invalid("dynamic tool name must match ^[a-zA-Z0-9_-]+$ to match Responses API: " + tool.Name)
		case tool.Name == "mcp" || strings.HasPrefix(tool.Name, "mcp__"):
			return nil, nil, invalid("dynamic tool name is reserved: " + tool.Name)
		case p.Isolated && (tool.Name == "exec_command" || tool.Name == "shell_command"):
			return nil, nil, invalid("dynamic tool name is reserved: " + tool.Name)
		case names[tool.Name]:
			return nil, nil, invalid("duplicate dynamic tool name: " + tool.Name)
		case json.Unmarshal(tool.Schema, &schema) != nil || schema["type"] == "null":
			return nil, nil, invalid("dynamic tool input schema is not supported for " + tool.Name + ": it is not an object")
		}
		names[tool.Name] = true
		t.req.Tools = append(t.req.Tools, tool.Name)
	}
	if p.Isolated && !opt.Old {
		if p.Base == nil || p.Developer == nil {
			return nil, nil, invalid("isolated dynamic tools require explicit baseInstructions and developerInstructions")
		}
		if !p.Ephemeral || p.Envs == nil || len(*p.Envs) > 0 || len(p.Roots) > 0 {
			return nil, nil, invalid("explicit isolation requires a fresh ephemeral thread without environments, capability roots or inherited settings")
		}
	}
	if p.Base != nil {
		t.req.System = *p.Base
	}
	if p.Developer != nil {
		t.req.Developer = *p.Developer
	}
	provider := p.Provider
	if opt.Provider != "" {
		provider = opt.Provider
	}
	sandbox := map[string]string{"read-only": "readOnly", "workspace-write": "workspaceWrite", "danger-full-access": "dangerFullAccess"}[p.Sandbox]
	o.mu.Lock()
	o.ids++
	id := fmt.Sprintf("thread-%d-%d", o.n, o.ids)
	o.threads[id] = t
	o.mu.Unlock()
	res := map[string]any{"thread": map[string]any{"id": id, "ephemeral": p.Ephemeral}, "model": t.req.Model, "modelProvider": provider, "cwd": "/stand-in",
		"approvalPolicy": p.Approval, "approvalsReviewer": "user", "sandbox": map[string]string{"type": sandbox}, "instructionSources": []string{}}
	if opt.Old {
		res["instructionSources"] = []string{"/stand-in/AGENTS.md"}
	} else if p.Isolated {
		res["isolatedDynamicTools"] = true
	}
	return res, nil, nil
}

func (o *one) thread(id string) *thread {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.threads[id]
}

func (o *one) inject(params json.RawMessage) (any, func(), *rpcError) {
	var p struct {
		Thread string            `json:"threadId"`
		Items  []json.RawMessage `json:"items"`
	}
	if json.Unmarshal(params, &p) != nil {
		return nil, nil, invalid("Invalid request")
	}
	t := o.thread(p.Thread)
	if t == nil {
		return nil, nil, invalid("thread not found: " + p.Thread)
	}
	if len(p.Items) == 0 {
		return nil, nil, invalid("items must not be empty")
	}
	for i, raw := range p.Items {
		var it Item
		if json.Unmarshal(raw, &it) != nil || !slices.Contains([]string{"message", "function_call", "function_call_output"}, it.Type) {
			return nil, nil, invalid(fmt.Sprintf("items[%d] is not a valid response item", i))
		}
		for _, url := range it.Images() {
			if !strings.HasPrefix(url, "data:") {
				return nil, nil, invalid("remote image URLs are not supported")
			}
		}
		t.req.Items = append(t.req.Items, it)
	}
	return map[string]any{}, nil, nil
}

func (o *one) turn(params json.RawMessage) (any, func(), *rpcError) {
	var p struct {
		Thread string `json:"threadId"`
		Effort string `json:"effort"`
		Input  []struct {
			Type string `json:"type"`
			Text string `json:"text"`
			URL  string `json:"url"`
		} `json:"input"`
	}
	if json.Unmarshal(params, &p) != nil {
		return nil, nil, invalid("Invalid request")
	}
	t := o.thread(p.Thread)
	if t == nil {
		return nil, nil, invalid("thread not found: " + p.Thread)
	}
	if len(p.Input) == 0 {
		return nil, nil, invalid("input must not be empty")
	}
	it := Item{Type: "message", Role: "user"}
	n := 0
	for _, in := range p.Input {
		if in.Type == "image" {
			it.Content = append(it.Content, Part{Type: "input_image", ImageURL: in.URL})
		} else {
			n += len([]rune(in.Text))
			it.Content = append(it.Content, Part{Type: "input_text", Text: in.Text})
		}
	}
	if n > 1<<20 {
		return nil, nil, &rpcError{Code: -32602, Message: "Input exceeds the maximum length of 1048576 characters."}
	}
	o.mu.Lock()
	o.ids++
	t.turn, t.stop = fmt.Sprintf("turn-%d-%d", o.n, o.ids), make(chan struct{})
	t.req.Effort = p.Effort
	t.req.Items = append(t.req.Items, it)
	o.mu.Unlock()
	turn := t.turn
	return map[string]any{"turn": map[string]any{"id": turn, "items": []any{}, "status": "inProgress"}}, func() { o.run(p.Thread, turn, t) }, nil
}

// run is one turn: the model is asked again as long as it calls tools.
func (o *one) run(id, turn string, t *thread) {
	about := func(more map[string]any) map[string]any {
		more["threadId"], more["turnId"] = id, turn
		return more
	}
	item := func(kind string, it map[string]any) {
		o.tell("item/"+kind, about(map[string]any{"item": it, "startedAtMs": 1, "completedAtMs": 1}))
	}
	usage := func() {
		o.tell("thread/tokenUsage/updated", about(map[string]any{"tokenUsage": map[string]any{"total": t.total, "last": t.total, "modelContextWindow": 272000}}))
	}
	end := func(status string, failed any) {
		o.mu.Lock()
		t.turn = ""
		o.mu.Unlock()
		o.tell("turn/completed", map[string]any{"threadId": id, "turn": map[string]any{"id": turn, "items": []any{}, "status": status, "error": failed}})
	}
	stopped := func(d time.Duration) bool {
		if d <= 0 {
			select {
			case <-t.stop:
				return true
			case <-o.gone:
				return true
			default:
				return false
			}
		}
		select {
		case <-t.stop:
			return true
		case <-o.gone:
			return true
		case <-time.After(d):
			return false
		}
	}
	o.tell("turn/started", map[string]any{"threadId": id, "turn": map[string]any{"id": turn, "items": []any{}, "status": "inProgress"}})
	last := t.req.Items[len(t.req.Items)-1]
	item("started", map[string]any{"type": "userMessage", "id": "u", "content": []any{map[string]string{"type": "text", "text": last.Words()}}})
	for n := 1; ; n++ {
		a := Answer{Text: "Done."}
		if brain := o.s.options().Brain; brain != nil {
			req := t.req
			req.Items = slices.Clone(t.req.Items)
			a = brain(req)
		}
		if stopped(a.Delay) {
			end("interrupted", nil)
			return
		}
		if a.Die {
			o.end()
			return
		}
		if a.Reroute != "" {
			o.tell("model/rerouted", about(map[string]any{"fromModel": t.req.Model, "toModel": a.Reroute, "reason": "highRiskCyberActivity"}))
		}
		item("started", map[string]any{"type": "reasoning", "id": fmt.Sprintf("r%d", n)})
		if a.Rogue != "" {
			item("started", map[string]any{"type": a.Rogue, "id": "rogue", "command": "ls", "status": "inProgress"})
		}
		if a.Asks != "" {
			<-o.ask(a.Asks, about(map[string]any{"itemId": "rogue", "command": "ls"}))
		}
		if a.Fail != nil {
			t.total.Input += a.In
			if a.In > 0 {
				usage()
			}
			failed := map[string]any{"message": a.FailSays, "codexErrorInfo": a.Fail}
			o.tell("error", about(map[string]any{"error": failed, "willRetry": false}))
			end("failed", failed)
			return
		}
		if a.Text != "" {
			m := map[string]any{"type": "agentMessage", "id": fmt.Sprintf("m%d", n), "text": ""}
			item("started", m)
			for _, w := range strings.SplitAfter(a.Text, " ") {
				o.tell("item/agentMessage/delta", about(map[string]any{"itemId": m["id"], "delta": w}))
			}
			m["text"] = a.Text
			item("completed", m)
			t.req.Items = append(t.req.Items, Item{Type: "message", Role: "assistant", Content: []Part{{Type: "output_text", Text: a.Text}}})
		}
		// Every call of an answer is asked for at once, each as it is written.
		waits := make([]chan json.RawMessage, len(a.Calls))
		for i, c := range a.Calls {
			if stopped(c.After) {
				end("interrupted", nil)
				return
			}
			args, _ := json.Marshal(c.Input)
			if c.Input == nil {
				args = []byte("{}")
			}
			item("started", map[string]any{"type": "dynamicToolCall", "id": c.ID, "tool": c.Tool, "arguments": json.RawMessage(args), "status": "inProgress"})
			waits[i] = o.ask("item/tool/call", about(map[string]any{"callId": c.ID, "namespace": nil, "tool": c.Tool, "arguments": json.RawMessage(args)}))
			t.req.Items = append(t.req.Items, Item{Type: "function_call", CallID: c.ID, Name: c.Tool, Arguments: string(args)})
		}
		t.total.Input, t.total.CacheRead, t.total.Output = t.total.Input+a.In, t.total.CacheRead+a.Cached, t.total.Output+a.Out
		for i, c := range a.Calls {
			var raw json.RawMessage
			select {
			case raw = <-waits[i]:
			case <-t.stop:
			case <-o.gone:
				return
			}
			if raw == nil { // interrupted: what the answer used is told now
				usage()
				end("interrupted", nil)
				return
			}
			t.req.Items = append(t.req.Items, returned(c.ID, raw))
			item("completed", map[string]any{"type": "dynamicToolCall", "id": c.ID, "tool": c.Tool, "arguments": map[string]any{}, "status": "completed"})
		}
		usage()
		if len(a.Calls) == 0 {
			end("completed", nil)
			return
		}
	}
}

// returned is what Semper gave back for a call, as the model gets it.
func returned(id string, raw json.RawMessage) Item {
	var r struct {
		Parts []struct {
			Type string `json:"type"`
			Text string `json:"text"`
			URL  string `json:"imageUrl"`
		} `json:"contentItems"`
	}
	_ = json.Unmarshal(raw, &r)
	parts := []Part{}
	for _, p := range r.Parts {
		if p.Type == "inputImage" {
			parts = append(parts, Part{Type: "input_image", ImageURL: p.URL})
		} else {
			parts = append(parts, Part{Type: "input_text", Text: p.Text})
		}
	}
	out, _ := json.Marshal(parts)
	return Item{Type: "function_call_output", CallID: id, Output: out}
}
