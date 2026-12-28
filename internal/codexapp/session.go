package codexapp

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/dalton-hq/semper/internal/fact"
)

// State is whether Semper can think with the Codex on this computer.
type State string

// The states, each with its sentence where a person reads it.
const (
	Ready     State = "ready"
	Missing   State = "missing"   // not installed, or not where Semper looks
	SignedOut State = "signedout" // installed, and signed in to nothing
	Old       State = "old"       // it does not know how to keep its own tools out
	Other     State = "other"     // set up to think with another company's models
	Failed    State = "failed"    // it did not start, or did not answer
)

// StateError says that Codex cannot be used now, and why.
type StateError struct {
	State State
	Err   error
}

func (e *StateError) Error() string {
	if e.Err == nil {
		return "codex: " + string(e.State)
	}
	return "codex: " + string(e.State) + ": " + e.Err.Error()
}

func (e *StateError) Unwrap() error { return e.Err }

// StateOf is what an error says of Codex: Failed when it says nothing more.
func StateOf(err error) State {
	var e *StateError
	switch {
	case err == nil:
		return Ready
	case errors.As(err, &e):
		return e.State
	}
	return Failed
}

// Account is how Codex is signed in. Its answer holds an address and a name
// too: Semper does not read them.
type Account struct {
	Plan bool // with ChatGPT, so it uses that plan's limits; else with an API key, which is billed
}

// Account asks if Codex is signed in, to OpenAI. It costs nothing, and Codex
// answers from its own files.
func (c *Client) Account(ctx context.Context) (Account, error) {
	var out struct {
		Account *struct {
			Type string `json:"type"`
		} `json:"account"`
		Needs bool `json:"requiresOpenaiAuth"`
	}
	if err := c.Call(ctx, "account/read", map[string]bool{"refreshToken": false}, &out); err != nil {
		return Account{}, old(err)
	}
	switch {
	case !out.Needs:
		return Account{}, &StateError{State: Other}
	case out.Account == nil:
		return Account{}, &StateError{State: SignedOut}
	case out.Account.Type == "chatgpt":
		return Account{Plan: true}, nil
	case out.Account.Type == "apiKey":
		return Account{}, nil
	}
	return Account{}, &StateError{State: Other}
}

// old reads a request Codex does not know, or not in this form, as a Codex
// that is too old.
func old(err error) error {
	var e *RPCError
	if errors.As(err, &e) && (e.Code == -32600 || e.Code == -32601 || e.Code == -32602) {
		return &StateError{State: Old, Err: err}
	}
	return err
}

// Model is one Codex offers.
type Model struct {
	ID, Name string
	First    bool   // the one it offers first
	Sees     bool   // it takes images
	Effort   string // how hard it thinks unless told otherwise
}

// Models are the models Codex offers this account. Codex may ask OpenAI for
// the list, so Semper asks only once the person chose Codex.
func (c *Client) Models(ctx context.Context) ([]Model, error) {
	var out struct {
		Data []struct {
			ID     string    `json:"id"`
			Name   string    `json:"displayName"`
			Hidden bool      `json:"hidden"`
			First  bool      `json:"isDefault"`
			Takes  *[]string `json:"inputModalities"`
			Effort string    `json:"defaultReasoningEffort"`
		} `json:"data"`
	}
	if err := c.Call(ctx, "model/list", map[string]any{"limit": 100, "includeHidden": false}, &out); err != nil {
		return nil, old(err)
	}
	var list []Model
	for _, m := range out.Data {
		if m.ID == "" || m.Hidden {
			continue
		}
		if m.Name == "" {
			m.Name = m.ID
		}
		// One that does not say takes images (the schema's default).
		list = append(list, Model{ID: m.ID, Name: m.Name, First: m.First, Sees: m.Takes == nil || slices.Contains(*m.Takes, "image"), Effort: m.Effort})
	}
	return list, nil
}

// Tool is one tool of Semper's, which Codex asks Semper to run.
type Tool struct {
	Name        string
	Description string
	Schema      json.RawMessage
}

// Start is a conversation to begin.
type Start struct {
	Model     string
	System    string // what it is told once: in place of Codex's own instructions
	Developer string // the same from Semper: what it has, and has not
	Tools     []Tool
	Dir       string // where it stands: an empty folder of Semper's own
}

// Thread is a conversation that began.
type Thread struct {
	ID    string
	Model string // the one that answers
}

// provider is Codex's name for OpenAI's own models, with Codex's sign-in.
const provider = "openai"

// Begin starts a conversation with Semper's tools and nothing else: no shell,
// no files, no web, and none of the tools, instructions and skills in the
// person's own Codex settings. Nothing of it is kept in Codex. A Codex that
// does not confirm all of this gets nothing more.
func (c *Client) Begin(ctx context.Context, s Start) (Thread, error) {
	type tool struct {
		Type        string          `json:"type"`
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Schema      json.RawMessage `json:"inputSchema"`
	}
	tools := make([]tool, len(s.Tools))
	for i, t := range s.Tools {
		tools[i] = tool{"function", t.Name, t.Description, t.Schema}
	}
	params := map[string]any{
		"isolatedDynamicTools":  true,
		"ephemeral":             true,
		"environments":          []string{},
		"baseInstructions":      s.System,
		"developerInstructions": s.Developer,
		"dynamicTools":          tools,
		"modelProvider":         provider,
		// If anything of Codex's own were left, it could not write, and would
		// have to ask first. Semper then ends the run (Turn.Next).
		"approvalPolicy": "untrusted",
		"sandbox":        "read-only",
	}
	if s.Dir != "" {
		params["cwd"] = s.Dir
	}
	if s.Model != "" {
		params["model"] = s.Model
	}
	var out struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
		Model    string            `json:"model"`
		Provider string            `json:"modelProvider"`
		Isolated bool              `json:"isolatedDynamicTools"`
		Sources  []json.RawMessage `json:"instructionSources"`
		Sandbox  struct {
			Type string `json:"type"`
		} `json:"sandbox"`
	}
	if err := c.Call(ctx, "thread/start", params, &out); err != nil {
		return Thread{}, err
	}
	switch {
	case !out.Isolated:
		return Thread{}, &StateError{State: Old, Err: errors.New("it does not say that its own tools are out")}
	case len(out.Sources) > 0 || out.Sandbox.Type != "readOnly":
		return Thread{}, &StateError{State: Old, Err: errors.New("it brought instructions or a sandbox of its own")}
	case out.Provider != provider:
		return Thread{}, &StateError{State: Other}
	case out.Thread.ID == "":
		return Thread{}, errors.New("codex started a conversation without a name")
	}
	return Thread{ID: out.Thread.ID, Model: out.Model}, nil
}

// Tell puts what was said before into a conversation, in the shape of OpenAI's
// Responses API. No turn starts.
func (c *Client) Tell(ctx context.Context, thread string, items []json.RawMessage) error {
	if len(items) == 0 {
		return nil
	}
	return c.Call(ctx, "thread/inject_items", map[string]any{"threadId": thread, "items": items}, nil)
}

// Input is a part of what the person says: words, or a picture as a data:
// address.
type Input struct {
	Type string `json:"type"` // "text" or "image"
	Text string `json:"text,omitempty"`
	URL  string `json:"url,omitempty"`
}

// Turn starts a turn, and returns its id.
func (c *Client) Turn(ctx context.Context, thread, effort string, input []Input) (string, error) {
	params := map[string]any{"threadId": thread, "input": input}
	if effort != "" {
		params["effort"] = effort
	}
	var out struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	if err := c.Call(ctx, "turn/start", params, &out); err != nil {
		return "", err
	}
	return out.Turn.ID, nil
}

// Interrupt asks a turn to end now. It says that it did as any turn does.
func (c *Client) Interrupt(ctx context.Context, thread, turn string) error {
	return c.Call(ctx, "turn/interrupt", map[string]string{"threadId": thread, "turnId": turn}, nil)
}

// Usage is what a conversation used so far, as Codex counts it.
type Usage struct {
	Input      int64 `json:"inputTokens"` // what was read from and written to the cache is in it
	CacheRead  int64 `json:"cachedInputTokens"`
	CacheWrite int64 `json:"cacheWriteInputTokens"`
	Output     int64 `json:"outputTokens"`
}

// Tokens is the same with each token counted once.
func (u Usage) Tokens() fact.Tokens {
	return fact.Tokens{Input: max(0, u.Input-u.CacheRead-u.CacheWrite), Output: u.Output, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite}
}
