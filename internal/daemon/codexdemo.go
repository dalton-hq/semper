package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/dalton-hq/semper/internal/api"
	"github.com/dalton-hq/semper/internal/askmodel"
	"github.com/dalton-hq/semper/internal/askmodel/askmock"
	"github.com/dalton-hq/semper/internal/bots"
	"github.com/dalton-hq/semper/internal/codexapp"
	"github.com/dalton-hq/semper/internal/codexapp/codexmock"
)

// CodexDemoNote is what New bot says in this demo.
const CodexDemoNote = "This is the demo: a made-up Codex does the thinking. Nothing is sent to OpenAI."

// CodexDemo is a demo with no model set up, on a computer that has Codex
// (`semper serve --provider mock --codex-fake`): what a person sees from the
// first New bot on. The Codex is a stand-in in this process, and its model
// the demo's made-up one. No real Codex is started.
type CodexDemo struct {
	codex   *codexmock.Server
	missing bool

	mu    sync.Mutex
	setup askmodel.Setup // kept in memory only
}

var (
	_ api.AskModels = (*CodexDemo)(nil)
	_ bots.Models   = (*CodexDemo)(nil)
)

// CodexDemoStates are how the made-up Codex can be found.
var CodexDemoStates = []string{"ready", "signed-out", "missing", "old", "limit"}

// NewCodexDemo makes one whose Codex is found in one of CodexDemoStates.
func NewCodexDemo(state string) *CodexDemo { return newCodexDemo(state, demoThinks) }

func newCodexDemo(state string, thinks time.Duration) *CodexDemo {
	o := codexmock.Options{Account: codexmock.ChatGPT}
	switch state {
	case "signed-out":
		o.Account = codexmock.SignedOut
	case "old":
		o.Ancient = true
	}
	o.Brain = func(req codexmock.Request) codexmock.Answer {
		if state == "limit" {
			return codexmock.Answer{Fail: "usageLimitExceeded", FailSays: "You've hit your usage limit.", Delay: thinks}
		}
		brain := askmock.Brain
		if slices.Contains(req.Tools, "ask_person") {
			brain = demoBrain
		}
		t := brain(asMessages(req))
		a := codexmock.Answer{Text: t.Text, In: int64(t.In), Out: int64(t.Out), Delay: thinks}
		for _, c := range t.Calls {
			a.Calls = append(a.Calls, codexmock.Call{ID: c.ID, Tool: c.Name, Input: json.RawMessage(c.Input)})
		}
		return a
	}
	return &CodexDemo{codex: codexmock.New(o), missing: state == "missing"}
}

// asMessages is a conversation as the demo's made-up models read it.
func asMessages(req codexmock.Request) map[string]any {
	var tools, msgs []any
	for _, name := range req.Tools {
		tools = append(tools, map[string]any{"name": name})
	}
	for i, it := range req.Items {
		role, content := it.Role, any(it.Words())
		switch it.Type {
		case "function_call":
			role, content = "assistant", []any{map[string]any{"type": "tool_use", "id": it.CallID, "name": it.Name}}
		case "function_call_output":
			role, content = "user", []any{map[string]any{"type": "tool_result", "tool_use_id": it.CallID, "content": it.Words()}}
		default:
			if i == len(req.Items)-1 && content == askmodel.CodexGoOn {
				continue // Semper's own words, not the person's
			}
		}
		msgs = append(msgs, map[string]any{"role": role, "content": content})
	}
	return map[string]any{"tools": tools, "messages": msgs}
}

func (d *CodexDemo) model(s askmodel.Setup) askmodel.CodexOptions {
	launch := d.codex.Launch
	if d.missing {
		launch = func() (codexapp.Pipe, error) { return nil, &codexapp.StateError{State: codexapp.Missing} }
	}
	return askmodel.CodexOptions{Launch: launch, Version: "demo", Setup: s}
}

// Setup is where the demo's bots think: nowhere until it is turned on.
func (d *CodexDemo) Setup() askmodel.Setup {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.setup
}

// OpenBot opens the made-up Codex for a bot.
func (d *CodexDemo) OpenBot(context.Context, string) (askmodel.Resumer, error) {
	s := d.Setup()
	if !s.On() {
		return nil, &askmodel.Error{Kind: askmodel.FailNoKey, Detail: "no model is set up"}
	}
	return askmodel.NewCodex(d.model(s)), nil
}

// Unavailable is empty: this demo's model can be turned on.
func (d *CodexDemo) Unavailable() string { return "" }

// Current is the setup, which never has a key.
func (d *CodexDemo) Current() (askmodel.Setup, bool) { return d.Setup(), false }

// Open opens the made-up Codex for Ask Semper.
func (d *CodexDemo) Open(ctx context.Context) (askmodel.Model, error) { return d.OpenBot(ctx, "") }

// Set turns the made-up Codex on, or off.
func (d *CodexDemo) Set(ctx context.Context, s askmodel.Setup, _ string) error {
	s, err := s.Check()
	if err != nil {
		return err
	}
	switch s.Where {
	case askmodel.Off:
	case askmodel.Codex:
		if s, err = askmodel.CheckCodex(ctx, d.model(s)); err != nil {
			return err
		}
	default:
		return errors.New("this demo has a made-up Codex only: in your own Semper, this works too")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.setup = s
	return nil
}

// Find finds no model server: the demo does not look on this computer.
func (d *CodexDemo) Find(context.Context, string) ([]askmodel.LocalServer, error) { return nil, nil }

// Installed is the made-up Codex.
func (d *CodexDemo) Installed(ctx context.Context) ([]askmodel.Installed, error) {
	s := d.Setup()
	c, err := askmodel.FindCodex(ctx, d.model(s), s.On())
	if err != nil {
		return nil, err
	}
	return []askmodel.Installed{c}, nil
}
