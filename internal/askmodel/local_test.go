package askmodel

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeOpenAI is a model server on loopback that speaks the OpenAI chat API,
// as Ollama and LM Studio do, with its answers recorded.
type fakeOpenAI struct {
	mu       sync.Mutex
	answers  []string
	requests []map[string]any
	srv      *httptest.Server
}

func newFakeOpenAI(t *testing.T, answers ...string) *fakeOpenAI {
	f := &fakeOpenAI{answers: answers}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/models", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"object":"list","data":[{"id":"llama3.1"},{"id":"qwen2.5"}]}`)
	})
	mux.HandleFunc("POST /v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		if r.Header.Get("Authorization") != "" || r.Header.Get("X-Api-Key") != "" {
			t.Error("a key went to the local server")
		}
		f.mu.Lock()
		f.requests = append(f.requests, req)
		a := f.answers[0]
		f.answers = f.answers[1:]
		f.mu.Unlock()
		fmt.Fprint(w, a)
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func TestALocalModelAnswersThroughTheSameTools(t *testing.T) {
	f := newFakeOpenAI(t,
		`{"model":"llama3.1","choices":[{"message":{"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"list_runs","arguments":"{\"agent\":\"blog\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":900,"completion_tokens":20}}`,
		// Some servers send the arguments as an object, and no id.
		`{"model":"llama3.1","choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"type":"function","function":{"name":"list_open_asks","arguments":{}}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":1200,"completion_tokens":20}}`,
		`{"model":"llama3.1","choices":[{"message":{"role":"assistant","content":"blog finished the launch post this morning.\nSources: run1"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1500,"completion_tokens":30}}`,
	)
	s, err := Setup{Where: Local, Model: "llama3.1", BaseURL: f.srv.URL + "/v1"}.Check()
	if err != nil {
		t.Fatal(err)
	}
	m, err := NewLocal(s, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckLocal(context.Background(), m); err != nil {
		t.Errorf("check: %v", err)
	}
	rec := &recorder{}
	a, err := Ask(context.Background(), rec.opts(m, fixtureDB(t)), "what did blog do?")
	if err != nil {
		t.Fatal(err)
	}
	if a.Text != "blog finished the launch post this morning." || len(a.Sources) != 1 || a.Sources[0].RunID != "r-launch" || a.Tokens != 3670 ||
		a.Calls != 2 || rec.draft.String() != "blog finished the launch post this morning.\n" {
		t.Errorf("answer = %+v, draft %q", a, rec.draft.String())
	}
	last, _ := json.Marshal(f.requests[2]["messages"])
	if !strings.Contains(string(last), `"tool_call_id":"call_2"`) || !strings.Contains(string(last), `"role":"tool"`) {
		t.Errorf("third request = %s", last)
	}
	if f.requests[0]["tools"] == nil || f.requests[0]["stream"] != false {
		t.Errorf("first request = %v", f.requests[0])
	}

	if err := CheckLocal(context.Background(), mustLocal(t, Setup{Where: Local, Model: "mistral", BaseURL: f.srv.URL + "/v1"})); KindOf(err) != FailRequest {
		t.Errorf("a model the server does not list: %v", err)
	}
	f.srv.Close()
	if err := CheckLocal(context.Background(), m); KindOf(err) != FailDown {
		t.Errorf("a server that stopped: %v", err)
	}
	if s := Fallback(fail(FailDown, "", nil), s, "90 s"); !strings.Contains(s, "Start Ollama or LM Studio") {
		t.Errorf("fallback = %q", s)
	}
}

func mustLocal(t *testing.T, s Setup) Model {
	t.Helper()
	m, err := NewLocal(s, 0)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestSetupCheck(t *testing.T) {
	for _, tc := range []struct {
		in   Setup
		want Setup
		err  string
	}{
		{Setup{Where: Anthropic}, Setup{Where: Anthropic, Model: ModelSonnet}, ""},
		{Setup{Where: Anthropic, Model: ModelHaiku, BaseURL: "http://x"}, Setup{Where: Anthropic, Model: ModelHaiku}, ""},
		{Setup{Where: Anthropic, Model: "claude-opus-5-5"}, Setup{}, "pick claude-sonnet-5-5 or claude-haiku-5-5"},
		{Setup{Where: Local, Model: "llama3.1"}, Setup{Where: Local, Model: "llama3.1", BaseURL: "http://127.0.0.1:11434/v1"}, ""},
		{Setup{Where: Local, Model: " qwen ", BaseURL: "http://localhost:1234/v1/"}, Setup{Where: Local, Model: "qwen", BaseURL: "http://localhost:1234/v1"}, ""},
		{Setup{Where: Local, Model: "llama3.1", BaseURL: "http://192.168.1.5:11434/v1"}, Setup{}, "on this computer"},
		{Setup{Where: Local, Model: "llama3.1", BaseURL: "https://api.openai.com/v1"}, Setup{}, "on this computer"},
		{Setup{Where: Local}, Setup{}, "name the model"},
		{Setup{Where: "openai"}, Setup{}, "pick where"},
		{Setup{Where: Off, Model: "x"}, Setup{}, ""},
	} {
		got, err := tc.in.Check()
		switch {
		case tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)):
			t.Errorf("%+v: err = %v, want %q", tc.in, err, tc.err)
		case tc.err == "" && (err != nil || got != tc.want):
			t.Errorf("%+v = %+v, %v; want %+v", tc.in, got, err, tc.want)
		}
	}
	local := Setup{Where: Local, Model: "llama3.1", BaseURL: "http://127.0.0.1:11434/v1"}
	for _, tc := range []struct{ got, want string }{
		{Setup{Where: Anthropic, Model: ModelSonnet}.Sends(), "Your question and the messages and reports Semper finds for it, sent to api.anthropic.com."},
		{local.Sends(), "Nothing leaves this computer: your question and what Semper finds for it go to the model server at 127.0.0.1:11434/v1."},
		{Name(ModelHaiku, Anthropic), "Claude Haiku 5.5"},
		{Name("llama3.1", Local), "llama3.1 on this computer"},
		{local.Host(), "127.0.0.1:11434/v1"},
	} {
		if tc.got != tc.want {
			t.Errorf("got %q, want %q", tc.got, tc.want)
		}
	}
}
