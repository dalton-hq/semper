package codexapp_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/codexapp"
	"github.com/dalton-hq/semper/internal/codexapp/codexmock"
)

func open(t *testing.T, s *codexmock.Server) *codexapp.Client {
	t.Helper()
	c, err := codexapp.Open(t.Context(), s.Launch, "1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

func TestTheGreetingSaysWhoAsks(t *testing.T) {
	s := codexmock.New(codexmock.Options{Account: codexmock.ChatGPT})
	open(t, s).Close()
	seen := s.Seen()
	if len(seen) != 2 || seen[0].Method != "initialize" || seen[1].Method != "initialized" {
		t.Fatalf("the greeting was %+v", seen)
	}
	var p struct {
		Client struct{ Name, Title, Version string } `json:"clientInfo"`
	}
	if err := json.Unmarshal(seen[0].Params, &p); err != nil || p.Client.Name != "semper" || p.Client.Version != "1.2.3" {
		t.Fatalf("it said %s", seen[0].Params)
	}
}

func TestHowCodexIsSignedIn(t *testing.T) {
	for _, tc := range []struct {
		name  string
		o     codexmock.Options
		plan  bool
		state codexapp.State
	}{
		{"with ChatGPT", codexmock.Options{Account: codexmock.ChatGPT}, true, codexapp.Ready},
		{"with a key", codexmock.Options{Account: codexmock.APIKey}, false, codexapp.Ready},
		{"signed out", codexmock.Options{}, false, codexapp.SignedOut},
		{"another company's models", codexmock.Options{Account: codexmock.Bedrock}, false, codexapp.Other},
		{"too old to ask", codexmock.Options{Account: codexmock.ChatGPT, Ancient: true}, false, codexapp.Old},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, err := open(t, codexmock.New(tc.o)).Account(t.Context())
			if got := codexapp.StateOf(err); got != tc.state || a.Plan != tc.plan {
				t.Fatalf("got %s and plan %v (%v)", got, a.Plan, err)
			}
			if b, _ := json.Marshal(a); strings.Contains(string(b)+errText(err), codexmock.Address) {
				t.Fatal("the account's address came along")
			}
		})
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func TestTheModelsItOffers(t *testing.T) {
	list, err := open(t, codexmock.New(codexmock.Options{Account: codexmock.ChatGPT})).Models(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || !list[0].First || !list[0].Sees || list[1].Sees || list[0].Effort != "medium" || list[1].Name != "Stand-in 1 mini" {
		t.Fatalf("got %+v", list)
	}
}

var start = codexapp.Start{Model: "stand-in-1", System: "You are a test.", Developer: "Only these tools.", Dir: "/nowhere",
	Tools: []codexapp.Tool{{Name: "ask_person", Description: "Asks.", Schema: json.RawMessage(`{"type":"object"}`)}}}

func TestAConversationIsIsolated(t *testing.T) {
	s := codexmock.New(codexmock.Options{Account: codexmock.ChatGPT})
	th, err := open(t, s).Begin(t.Context(), start)
	if err != nil || th.ID == "" || th.Model != "stand-in-1" {
		t.Fatalf("got %+v, %v", th, err)
	}
	var p map[string]any
	if err := json.Unmarshal(s.Seen("thread/start")[0].Params, &p); err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]any{"isolatedDynamicTools": true, "ephemeral": true, "sandbox": "read-only", "approvalPolicy": "untrusted",
		"modelProvider": "openai", "cwd": "/nowhere", "baseInstructions": "You are a test.", "developerInstructions": "Only these tools."} {
		if p[k] != want {
			t.Errorf("%s is %v, want %v", k, p[k], want)
		}
	}
	if envs, ok := p["environments"].([]any); !ok || len(envs) != 0 {
		t.Errorf("environments is %v", p["environments"])
	}
	if _, has := p["experimentalRawEvents"]; has {
		t.Error("it asks for events that are for OpenAI's own use")
	}
}

func TestACodexThatDoesNotConfirmGetsNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		o    codexmock.Options
		want codexapp.State
	}{
		"too old":          {codexmock.Options{Account: codexmock.ChatGPT, Old: true}, codexapp.Old},
		"another provider": {codexmock.Options{Account: codexmock.ChatGPT, Provider: "someone"}, codexapp.Other},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := open(t, codexmock.New(tc.o)).Begin(t.Context(), start)
			if err == nil || codexapp.StateOf(err) != tc.want {
				t.Fatalf("got %v", err)
			}
		})
	}
}

func TestATurnWithACall(t *testing.T) {
	s := codexmock.New(codexmock.Options{Account: codexmock.ChatGPT, Brain: func(r codexmock.Request) codexmock.Answer {
		if last := r.Items[len(r.Items)-1]; last.Type == "function_call_output" {
			return codexmock.Answer{Text: "They said " + last.Words(), In: 30, Cached: 20, Out: 3}
		}
		return codexmock.Answer{Calls: []codexmock.Call{{ID: "c1", Tool: "ask_person", Input: map[string]string{"question": "Which?"}}}, In: 10, Out: 2}
	}})
	c := open(t, s)
	th, err := c.Begin(t.Context(), start)
	if err != nil {
		t.Fatal(err)
	}
	turn, err := c.Turn(t.Context(), th.ID, "low", []codexapp.Input{{Type: "text", Text: "Go."}})
	if err != nil {
		t.Fatal(err)
	}
	var said string
	var used codexapp.Usage
	for {
		m, err := c.Receive(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		e := codexapp.Read(m)
		switch e.Kind {
		case codexapp.KindBeyond:
			t.Fatalf("it went for %s", e.Item)
		case codexapp.KindCall:
			if e.Call.Tool != "ask_person" || e.Call.ID != "c1" || string(e.Call.Input) != `{"question":"Which?"}` || e.Turn != turn {
				t.Fatalf("the call was %+v", e)
			}
			if err := c.Return(e.Call, true, []codexapp.Part{{Type: "inputText", Text: "the blue one"}}); err != nil {
				t.Fatal(err)
			}
		case codexapp.KindSaid:
			said = e.Text
		case codexapp.KindUsage:
			used = e.Usage
		case codexapp.KindEnd:
			if e.Status != codexapp.Completed || said != "They said the blue one" {
				t.Fatalf("it ended %s and said %q", e.Status, said)
			}
			if got := used.Tokens(); got.Input != 20 || got.CacheRead != 20 || got.Output != 5 {
				t.Fatalf("it used %+v", got)
			}
			return
		}
	}
}

func TestAnythingOfItsOwnIsBeyond(t *testing.T) {
	for name, tc := range map[string]struct {
		m    codexapp.Message
		want codexapp.Kind
	}{
		"a command":          {codexapp.Message{Method: "item/started", Params: json.RawMessage(`{"item":{"type":"commandExecution"}}`)}, codexapp.KindBeyond},
		"a file change":      {codexapp.Message{Method: "item/completed", Params: json.RawMessage(`{"item":{"type":"fileChange"}}`)}, codexapp.KindBeyond},
		"a tool of an MCP":   {codexapp.Message{Method: "item/started", Params: json.RawMessage(`{"item":{"type":"mcpToolCall"}}`)}, codexapp.KindBeyond},
		"the web":            {codexapp.Message{Method: "item/started", Params: json.RawMessage(`{"item":{"type":"webSearch"}}`)}, codexapp.KindBeyond},
		"something new":      {codexapp.Message{Method: "item/started", Params: json.RawMessage(`{"item":{"type":"teleport"}}`)}, codexapp.KindBeyond},
		"unreadable":         {codexapp.Message{Method: "item/started", Params: json.RawMessage(`[]`)}, codexapp.KindBeyond},
		"an approval":        {codexapp.Message{ID: json.RawMessage(`1`), Method: "item/commandExecution/requestApproval"}, codexapp.KindBeyond},
		"a permission":       {codexapp.Message{ID: json.RawMessage(`1`), Method: "item/permissions/requestApproval"}, codexapp.KindBeyond},
		"an unknown request": {codexapp.Message{ID: json.RawMessage(`1`), Method: "item/new/request"}, codexapp.KindBeyond},
		"a tool elsewhere": {codexapp.Message{ID: json.RawMessage(`1`), Method: "item/tool/call",
			Params: json.RawMessage(`{"callId":"c","tool":"x","namespace":"web"}`)}, codexapp.KindBeyond},
		"thinking":        {codexapp.Message{Method: "item/started", Params: json.RawMessage(`{"item":{"type":"reasoning"}}`)}, codexapp.KindOther},
		"another message": {codexapp.Message{Method: "account/rateLimits/updated", Params: json.RawMessage(`{}`)}, codexapp.KindOther},
	} {
		if got := codexapp.Read(tc.m).Kind; got != tc.want {
			t.Errorf("%s is %v, want %v", name, got, tc.want)
		}
	}
}

func TestWhyATurnFailed(t *testing.T) {
	for info, want := range map[string]codexapp.Why{
		`"usageLimitExceeded"`:                            {Code: "usageLimitExceeded"},
		`{"httpConnectionFailed":{"httpStatusCode":503}}`: {Code: "httpConnectionFailed", Status: 503},
		`{"responseStreamDisconnected":{}}`:               {Code: "responseStreamDisconnected"},
		`null`:                                            {},
	} {
		e := codexapp.Read(codexapp.Message{Method: "turn/completed", Params: json.RawMessage(`{"turn":{"id":"t","status":"failed","error":{"message":"","codexErrorInfo":` + info + `}}}`)})
		if e.Kind != codexapp.KindEnd || e.Why != want {
			t.Errorf("%s reads as %+v", info, e)
		}
	}
}

func TestARefusalNamesNoSecret(t *testing.T) {
	got := codexapp.Scrub("The limit of someone.private@example.com with sk-proj-abcdef0123456789 is reached. Authorization: Bearer abcdef0123456789 " + strings.Repeat("x", 500))
	for _, bad := range []string{"someone", "example.com", "abcdef0123456789"} {
		if strings.Contains(got, bad) {
			t.Errorf("%q is in %q", bad, got)
		}
	}
	if len([]rune(got)) > 210 {
		t.Errorf("it is %d long", len(got))
	}
}

func TestAStuckCodexIsEnded(t *testing.T) {
	s := codexmock.New(codexmock.Options{Account: codexmock.ChatGPT, Brain: func(codexmock.Request) codexmock.Answer {
		return codexmock.Answer{Delay: time.Hour}
	}})
	c := open(t, s)
	th, err := c.Begin(t.Context(), start)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Turn(t.Context(), th.ID, "", []codexapp.Input{{Type: "text", Text: "Go."}}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	for err == nil {
		_, err = c.Receive(ctx)
	}
	if !errors.Is(err, context.DeadlineExceeded) || s.Running() != 1 {
		t.Fatalf("a wait that ended gave %v, with %d running", err, s.Running())
	}
	c.Close()
	if s.Running() != 0 {
		t.Fatal("it still runs")
	}
	if _, err := c.Receive(t.Context()); !errors.Is(err, codexapp.ErrGone) {
		t.Fatalf("after its end: %v", err)
	}
	if err := c.Call(t.Context(), "account/read", nil, nil); !errors.Is(err, codexapp.ErrGone) {
		t.Fatalf("a call after its end: %v", err)
	}
}
