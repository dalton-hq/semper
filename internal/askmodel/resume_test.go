package askmodel

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/dalton-hq/semper/internal/askmodel/askmock"
	"github.com/dalton-hq/semper/internal/provider/claudeapi"
)

func botModel(t *testing.T, model string, turns ...askmock.Turn) (Resumer, *askmock.Server) {
	t.Helper()
	srv := askmock.New(turns...)
	t.Cleanup(srv.Close)
	m, err := NewAnthropic(AnthropicOptions{Key: askmock.Key, Model: model, BaseURL: srv.URL(), Policy: claudeapi.Policy{AllowLoopback: true}})
	if err != nil {
		t.Fatal(err)
	}
	return m.(Resumer), srv
}

var botTools = []Tool{{Name: "tracker__list", Description: "Lists issues.", Schema: json.RawMessage(`{"type":"object"}`)}}

func resumed(t *testing.T, m Resumer, r Resume) Keeper {
	t.Helper()
	k, err := m.Resume(r)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func nextTurn(t *testing.T, k Keeper) Turn {
	t.Helper()
	turn, err := k.Next(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return turn
}

// A conversation picked up from what was kept sends exactly what was sent
// before it, and only adds to it: Claude ties its thinking to the
// instructions, the tools and every message before it (DECISIONS 340).
func TestAKeptConversationIsOnlyAddedTo(t *testing.T) {
	m, srv := botModel(t, ModelOpus,
		askmock.Turn{Thinking: true, Calls: []askmock.Call{{ID: "toolu_1", Name: "tracker__list", Input: `{"state":"open"}`}}, In: 1200, Out: 80},
		askmock.Turn{Text: "Three issues are open."},
		askmock.Turn{Text: "The oldest is from Monday."})
	k := resumed(t, m, Resume{System: "You are triage.", Tools: botTools})
	k.Say("What is open?")
	turn := nextTurn(t, k)
	if turn.Stop != StopTools || len(turn.Calls) != 1 || turn.Used.Total() != 1280 || turn.Used.CacheRead != 600 {
		t.Fatalf("first turn = %+v", turn)
	}

	// Semper stops here, and starts again from what it kept.
	k = resumed(t, m, Resume{System: "You are triage.", Tools: botTools, Messages: k.Messages()})
	k.Answer([]Result{{CallID: "toolu_1", Content: "3 open"}}, false)
	nextTurn(t, k)
	k = resumed(t, m, Resume{System: "You are triage.", Tools: botTools, Messages: k.Messages()})
	k.Say("Which is the oldest?")
	if got := nextTurn(t, k).Text; got != "The oldest is from Monday." {
		t.Fatalf("answer = %q", got)
	}

	reqs := srv.Requests()
	if len(reqs) != 3 {
		t.Fatalf("%d requests", len(reqs))
	}
	before := []any{}
	for i, r := range reqs {
		msgs := r["messages"].([]any)
		if len(msgs) <= len(before) || !reflect.DeepEqual(msgs[:len(before)], before) {
			t.Errorf("request %d changed what came before it", i)
		}
		if !reflect.DeepEqual(r["system"], reqs[0]["system"]) || !reflect.DeepEqual(r["tools"], reqs[0]["tools"]) {
			t.Errorf("request %d changed the instructions or the tools", i)
		}
		before = msgs
	}
	if n := len(k.Messages()); n != 6 {
		t.Errorf("kept %d messages, want 6", n)
	}
}

func TestABotsRequest(t *testing.T) {
	for _, c := range []struct {
		model    string
		fallback bool
	}{{ModelOpus, true}, {ModelSonnetNow, true}, {ModelHaiku, false}} {
		m, srv := botModel(t, c.model, askmock.Turn{Text: "Hi."})
		k := resumed(t, m, Resume{System: "You are triage.", Web: true})
		k.Say("Hello")
		nextTurn(t, k)
		req := srv.Requests()[0]
		if req["model"] != c.model || req["max_tokens"].(float64) != botTurnTokens {
			t.Errorf("%s: model %v, max_tokens %v", c.model, req["model"], req["max_tokens"])
		}
		if _, ok := req["fallbacks"]; ok != c.fallback {
			t.Errorf("%s: fallbacks sent = %v", c.model, ok)
		}
		if got := srv.Headers()[0].Get("Anthropic-Beta"); (got != "") != c.fallback {
			t.Errorf("%s: beta header %q", c.model, got)
		}
		var names []any
		for _, tool := range req["tools"].([]any) {
			names = append(names, tool.(map[string]any)["name"])
		}
		if !reflect.DeepEqual(names, []any{"web_search", "web_fetch"}) {
			t.Errorf("%s: tools %v", c.model, names)
		}
	}
}

// Anthropic runs its web tools itself: their blocks are kept as they came,
// a paused turn goes on where it stopped, and the container goes back.
func TestTheWebToolsBlocksAndContainerGoBack(t *testing.T) {
	m, srv := botModel(t, ModelOpus,
		askmock.Turn{Stop: "pause_turn", Searches: []string{"semper bots"}, Container: "cont_1"},
		askmock.Turn{Text: "Found two pages."})
	k := resumed(t, m, Resume{Web: true})
	k.Say("Look it up")
	turn := nextTurn(t, k)
	if turn.Stop != StopPause || len(turn.Calls) != 0 || !reflect.DeepEqual(turn.Searches, []string{"semper bots"}) {
		t.Fatalf("turn = %+v", turn)
	}
	k = resumed(t, m, Resume{Web: true, Messages: k.Messages(), Container: k.Container()})
	nextTurn(t, k)
	req := srv.Requests()[1]
	if req["container"] != "cont_1" {
		t.Errorf("container = %v", req["container"])
	}
	msgs := req["messages"].([]any)
	if len(msgs) != 2 {
		t.Fatalf("%d messages", len(msgs))
	}
	blocks := msgs[1].(map[string]any)["content"].([]any)
	use, res := blocks[0].(map[string]any), blocks[1].(map[string]any)
	if use["type"] != "server_tool_use" || use["input"].(map[string]any)["query"] != "semper bots" || res["type"] != "web_search_tool_result" {
		t.Errorf("blocks = %v", blocks)
	}
}

// A container that has run out is left behind instead of failing every turn.
func TestAnOldContainerIsNotSent(t *testing.T) {
	m, srv := botModel(t, ModelOpus, askmock.Turn{Text: "Hi."})
	k := resumed(t, m, Resume{Web: true, Container: `{"id":"cont_old","expires_at":"2020-01-01T00:00:00Z"}`})
	k.Say("Hello")
	nextTurn(t, k)
	if c, ok := srv.Requests()[0]["container"]; ok {
		t.Errorf("sent container %v", c)
	}
}

// A turn that was cut off or refused is not kept: it may hold a call with no
// answer, which the API would refuse for ever after.
func TestACutOffOrRefusedTurnIsNotKept(t *testing.T) {
	for _, stop := range []string{"max_tokens", "refusal", "schema_enforcement_failed"} {
		m, _ := botModel(t, ModelOpus, askmock.Turn{Text: "I wi", Stop: stop, Calls: []askmock.Call{{ID: "toolu_1", Name: "tracker__list", Input: `{}`}}})
		k := resumed(t, m, Resume{Tools: botTools})
		k.Say("Go")
		turn := nextTurn(t, k)
		if turn.Stop == StopTools || turn.Stop == StopEnd {
			t.Errorf("%s: stop = %q", stop, turn.Stop)
		}
		if n := len(k.Messages()); n != 1 {
			t.Errorf("%s: kept %d messages, want the person's alone", stop, n)
		}
	}
}

func TestALocalModelsConversationIsKeptToo(t *testing.T) {
	answers := []string{
		`{"model":"llama","choices":[{"message":{"content":null,"tool_calls":[{"function":{"name":"tracker__list","arguments":"{}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":50,"completion_tokens":5}}`,
		`{"model":"llama","choices":[{"message":{"content":"Three."},"finish_reason":"stop"}]}`,
	}
	var reqs []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		reqs = append(reqs, req)
		w.Write([]byte(answers[len(reqs)-1]))
	}))
	defer srv.Close()
	m, err := NewLocal(Setup{Where: Local, Model: "llama", BaseURL: srv.URL + "/v1"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	k := resumed(t, m.(Resumer), Resume{System: "You are triage.", Tools: botTools})
	k.Say("What is open?")
	turn := nextTurn(t, k)
	if turn.Stop != StopTools || turn.Used.Input != 50 || turn.Used.Output != 5 {
		t.Fatalf("turn = %+v", turn)
	}
	k = resumed(t, m.(Resumer), Resume{System: "You are triage.", Tools: botTools, Messages: k.Messages()})
	k.Answer([]Result{{CallID: turn.Calls[0].ID, Content: "3 open"}}, false)
	if got := nextTurn(t, k).Text; got != "Three." {
		t.Errorf("answer = %q", got)
	}
	var roles []any
	for _, msg := range reqs[1]["messages"].([]any) {
		roles = append(roles, msg.(map[string]any)["role"])
	}
	if !reflect.DeepEqual(roles, []any{"system", "user", "assistant", "tool"}) {
		t.Errorf("roles = %v", roles)
	}
	if _, err := m.(Resumer).Resume(Resume{Web: true}); err == nil {
		t.Error("a model on this computer took the web tools, which run at Anthropic")
	}
}

// Some servers name every call the same. Each gets its own name, so an
// answer always belongs to one call.
func TestALocalModelsCallsHaveNamesOfTheirOwn(t *testing.T) {
	call := `{"id":"call_1","function":{"name":"tracker__list","arguments":"{}"}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"model":"llama","choices":[{"message":{"content":null,"tool_calls":[%s,%s,{"function":{"name":"tracker__list","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`, call, call)
	}))
	defer srv.Close()
	m, err := NewLocal(Setup{Where: Local, Model: "llama", BaseURL: srv.URL + "/v1"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	k := resumed(t, m.(Resumer), Resume{System: "You are triage.", Tools: botTools})
	k.Say("What is open?")
	seen := map[string]bool{}
	for range 2 { // the second time after a restart
		turn := nextTurn(t, k)
		var results []Result
		for _, c := range turn.Calls {
			if seen[c.ID] || c.ID == "" {
				t.Errorf("%q names two calls", c.ID)
			}
			seen[c.ID] = true
			results = append(results, Result{CallID: c.ID, Content: "ok"})
		}
		k.Answer(results, false)
		k = resumed(t, m.(Resumer), Resume{System: "You are triage.", Tools: botTools, Messages: k.Messages()})
	}
	kept, _ := json.Marshal(k.Messages())
	for id := range seen {
		if strings.Count(string(kept), `"`+id+`"`) != 2 { // the call and its answer
			t.Errorf("%s is kept %d times in %s", id, strings.Count(string(kept), `"`+id+`"`), kept)
		}
	}
	if len(seen) != 6 {
		t.Errorf("%d calls", len(seen))
	}
}

// A refused request that names a tool says which one, so a bot can go on
// without it (DECISIONS 350).
func TestARefusedToolIsNamed(t *testing.T) {
	for _, c := range []struct {
		schema, message string
		want            string
	}{
		{`{"type":"object","anyOf":[]}`, "", "tracker__bad"},
		{`{"type":"object","properties":{"$.xgafv":{}}}`, "", "tracker__bad"},
		{`{"type":"object"}`, "tools.1.custom.input_schema: JSON schema is invalid", "tracker__bad"},
		{`{"type":"object"}`, "tools.7.custom.input_schema: there is no tool 7", ""},
		{`{"type":"object"}`, "messages.1: something about tools.1.custom", ""},
	} {
		m, srv := botModel(t, ModelOpus)
		if c.message != "" {
			srv.Fail(400, `{"type":"error","error":{"type":"invalid_request_error","message":"`+c.message+`"}}`)
		}
		k := resumed(t, m, Resume{System: "You are triage.", Tools: append(botTools[:1:1], Tool{Name: "tracker__bad", Schema: json.RawMessage(c.schema)})})
		k.Say("Hi")
		_, err := k.Next(context.Background(), nil)
		if KindOf(err) != FailRequest || RefusedTool(err) != c.want {
			t.Errorf("%s %s: %v names %q, want %q", c.schema, c.message, err, RefusedTool(err), c.want)
		}
	}
	if RefusedTool(context.Canceled) != "" || RefusedTool(nil) != "" {
		t.Error("another error named a tool")
	}
}

// When the model declines half way, another one goes on with the turn. What
// the first one thought and asked for is not run and not sent back: the API
// refuses a conversation that has it. Its words, and the mark where the other
// model took over, stay (DECISIONS 350).
func TestATurnAnotherModelFinished(t *testing.T) {
	m, srv := botModel(t, ModelOpus,
		askmock.Turn{Declined: "Three issues ", Thinking: true, Text: "are open.", Model: "claude-opus-5",
			Calls: []askmock.Call{{ID: "toolu_1", Name: "tracker__list", Input: `{}`}}},
		askmock.Turn{Text: "Done."})
	k := resumed(t, m, Resume{System: "You are triage.", Tools: botTools})
	k.Say("What is open?")
	turn := nextTurn(t, k)
	if turn.Text != "Three issues are open." || len(turn.Calls) != 1 || turn.Calls[0].ID != "toolu_1" || len(turn.Searches) != 0 || turn.Model != "claude-opus-5" {
		t.Errorf("turn = %+v", turn)
	}
	k.Answer([]Result{{CallID: "toolu_1", Content: "3 open"}}, false)
	nextTurn(t, k)
	var kinds []string
	for _, b := range srv.Requests()[1]["messages"].([]any)[1].(map[string]any)["content"].([]any) {
		kinds = append(kinds, b.(map[string]any)["type"].(string))
	}
	if got := strings.Join(kinds, " "); got != "text fallback thinking text tool_use" {
		t.Errorf("sent back: %s", got)
	}
}
