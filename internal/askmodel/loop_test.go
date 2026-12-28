package askmodel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/askmodel/askmock"
	"github.com/dalton-hq/semper/internal/provider/claudeapi"
	"github.com/dalton-hq/semper/internal/secrets"
	"github.com/dalton-hq/semper/internal/store"
)

func fakeModel(t *testing.T, srv *askmock.Server, model, key string, reg *secrets.Registry) Model {
	t.Helper()
	if reg == nil {
		reg = secrets.NewRegistry()
	}
	m, err := NewAnthropic(AnthropicOptions{Key: key, Model: model, BaseURL: srv.URL(), Policy: claudeapi.Policy{AllowLoopback: true}, Registry: reg})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

type recorder struct {
	progress []string
	draft    strings.Builder
	restarts int
}

func (r *recorder) opts(m Model, db *store.DB) Options {
	return Options{Model: m, Read: readerOf(db), Now: now, Loc: jerusalem, LastVisit: now.Add(-6 * time.Hour),
		Progress: func(s string) { r.progress = append(r.progress, s) },
		Draft: func(restart bool, s string) {
			if restart {
				r.restarts++
				r.draft.Reset()
			}
			r.draft.WriteString(s)
		}}
}

func TestAskReadsWithToolsAndCitesWhatItRead(t *testing.T) {
	db := fixtureDB(t)
	srv := askmock.New(
		askmock.Turn{Thinking: true, Text: "Let me look.", Calls: []askmock.Call{
			{ID: "toolu_1", Name: "list_agents", Input: `{}`},
			{ID: "toolu_2", Name: "search", Input: `{"words": "launch semper"}`},
		}},
		askmock.Turn{Thinking: true, Calls: []askmock.Call{{ID: "toolu_3", Name: "get_run", Input: `{"run": "run1"}`}}},
		askmock.Turn{Thinking: true, Text: "Yes. blog drafted the launch post for Semper at 07:30 and opened a pull request [run1].\nSources: run1, msg1, run7, out1"},
	)
	defer srv.Close()
	rec := &recorder{}
	a, err := Ask(context.Background(), rec.opts(fakeModel(t, srv, ModelSonnet, askmock.Key, nil), db), "are we working on the launch for semper?")
	if err != nil {
		t.Fatal(err)
	}
	if a.Text != "Yes. blog drafted the launch post for Semper at 07:30 and opened a pull request." || a.Calls != 3 || a.Model != askmock.FakeModel {
		t.Errorf("answer = %+v", a)
	}
	// run7 was never returned: a made-up ref is dropped. out1 came from get_run.
	var got []string
	for _, r := range a.Sources {
		got = append(got, r.RunID+"|"+r.URL)
	}
	if strings.Join(got, ",") != "r-launch|,r-launch|,r-launch|https://github.com/dalton-hq/site/pull/42" {
		t.Errorf("sources = %v", got)
	}
	if a.Tokens != 3*1100 {
		t.Errorf("tokens = %d", a.Tokens)
	}
	if strings.Join(rec.progress, "; ") != `Reading the agents; Searching messages and reports for "launch semper"; Reading a run` {
		t.Errorf("progress = %q", rec.progress)
	}
	// "Let me look." was drafted, then dropped when the model went back to reading.
	if rec.restarts != 1 || strings.Contains(rec.draft.String(), "Sources") || !strings.HasPrefix(rec.draft.String(), "Yes. blog drafted") {
		t.Errorf("draft = %q after %d restarts", rec.draft.String(), rec.restarts)
	}

	reqs := srv.Requests()
	if len(reqs) != 3 {
		t.Fatalf("%d requests", len(reqs))
	}
	first := reqs[0]
	sys := first["system"].([]any)[0].(map[string]any)
	if first["model"] != ModelSonnet || first["stream"] != true || first["fallbacks"] != "default" || first["cache_control"] == nil ||
		sys["cache_control"] == nil || first["output_config"].(map[string]any)["effort"] != "medium" ||
		first["tool_choice"].(map[string]any)["type"] != "auto" || first["temperature"] != nil || first["thinking"] != nil {
		t.Errorf("request = %v", first)
	}
	if strings.Contains(sys["text"].(string), "2026") {
		t.Error("the system prompt has a date in it: it would never cache")
	}
	if h := srv.Headers()[0]; h.Get("Anthropic-Beta") != betaFallback || h.Get("Anthropic-Version") != claudeapi.Version {
		t.Errorf("headers = %v", h)
	}
	// The thinking block goes back exactly as it came, with its signature.
	second, _ := json.Marshal(reqs[1]["messages"])
	if !bytes.Contains(second, []byte(`{"signature":"sig-fake-0","thinking":"","type":"thinking"}`)) ||
		!bytes.Contains(second, []byte(`"tool_use_id":"toolu_2"`)) {
		t.Errorf("second request = %s", second)
	}
	for _, tool := range reqs[0]["tools"].([]any) {
		if tool.(map[string]any)["eager_input_streaming"] != true {
			t.Errorf("tool = %v", tool)
		}
	}
}

func TestAskStopsAtTheCapAndAnswersFromWhatItHas(t *testing.T) {
	db := fixtureDB(t)
	var calls []askmock.Call
	for i := range 6 {
		calls = append(calls, askmock.Call{ID: "toolu_" + string(rune('a'+i)), Name: "current_time", Input: `{}`})
	}
	srv := askmock.New(askmock.Turn{Calls: calls}, askmock.Turn{Calls: calls}, askmock.Turn{Text: "It is Monday.\nSources: none"})
	defer srv.Close()
	rec := &recorder{}
	a, err := Ask(context.Background(), rec.opts(fakeModel(t, srv, ModelHaiku, askmock.Key, nil), db), "what day is it")
	if err != nil {
		t.Fatal(err)
	}
	if a.Calls != MaxCalls || len(rec.progress) != MaxCalls || a.Text != "It is Monday." || len(a.Sources) != 0 {
		t.Errorf("answer = %+v, progress %d", a, len(rec.progress))
	}
	reqs := srv.Requests()
	last, _ := json.Marshal(reqs[2])
	if reqs[2]["tool_choice"].(map[string]any)["type"] != "none" || !bytes.Contains(last, []byte("Answer now from what you have")) {
		t.Errorf("third request = %.400s", last)
	}
	if reqs[0]["fallbacks"] != nil || srv.Headers()[0].Get("Anthropic-Beta") != "" {
		t.Error("Claude Haiku 5.5 has no server-side fallback")
	}
}

func TestAskFailsInKindsTheFallbackSays(t *testing.T) {
	db := fixtureDB(t)
	for _, tc := range []struct {
		name  string
		turns []askmock.Turn
		setup func(s *askmock.Server)
		key   string
		opts  func(o *Options)
		kind  string
	}{
		{"a timeout", []askmock.Turn{{Text: "late", Delay: 2 * time.Second}}, nil, askmock.Key, func(o *Options) { o.Timeout = 200 * time.Millisecond }, FailTimedOut},
		{"a refused key", nil, nil, "sk-ant-wrong-key-123456", nil, FailAuth},
		{"overloaded", nil, func(s *askmock.Server) {
			s.Fail(529, `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`)
		}, askmock.Key, nil, FailBusy},
		{"rate limited", nil, func(s *askmock.Server) {
			s.Fail(429, `{"type":"error","error":{"type":"rate_limit_error","message":"slow down"}}`)
		}, askmock.Key, nil, FailRate},
		{"no credit", nil, func(s *askmock.Server) {
			s.Fail(400, `{"type":"error","error":{"type":"invalid_request_error","message":"Your credit balance is too low to access the Anthropic API."}}`)
		}, askmock.Key, nil, FailCredit},
		{"a payment problem", nil, func(s *askmock.Server) {
			s.Fail(402, `{"type":"error","error":{"type":"billing_error","message":"Payment required"}}`)
		}, askmock.Key, nil, FailCredit},
		{"the month's spend limit", nil, func(s *askmock.Server) {
			s.Fail(429, `{"type":"error","error":{"type":"rate_limit_error","message":"no","details":{"error_code":"enforced_spend_limit_reached"}}}`)
		}, askmock.Key, nil, FailCredit},
		{"a model the account cannot use", nil, func(s *askmock.Server) {
			s.Fail(404, `{"type":"error","error":{"type":"not_found_error","message":"model: claude-opus-5-6"}}`)
		}, askmock.Key, nil, FailModel},
		{"a model that wants data kept", nil, func(s *askmock.Server) {
			s.Fail(400, `{"type":"error","error":{"type":"invalid_request_error","message":"In order to access this model, your organization or workspace must have data retention enabled."}}`)
		}, askmock.Key, nil, FailModel},
		{"down", nil, func(s *askmock.Server) { s.Close() }, askmock.Key, nil, FailDown},
		{"a refusal", []askmock.Turn{{Stop: "refusal"}}, nil, askmock.Key, nil, FailRefused},
		{"cut off", []askmock.Turn{{Calls: []askmock.Call{{ID: "t", Name: "search", Input: `{"words": "x"}`}}, Stop: "max_tokens"}}, nil, askmock.Key, nil, FailCutOff},
		{"a delta Semper cannot rebuild", []askmock.Turn{{Text: "hi", BadDelta: true}}, nil, askmock.Key, nil, FailAnswer},
		{"an empty answer, twice", []askmock.Turn{{Text: "Sources: run1"}, {Text: ""}}, nil, askmock.Key, nil, FailAnswer},
		{"too many tokens", []askmock.Turn{{Text: "x", In: 200000}}, nil, askmock.Key, nil, FailTooMuch},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := askmock.New(tc.turns...)
			defer srv.Close()
			if tc.setup != nil {
				tc.setup(srv)
			}
			rec := &recorder{}
			o := rec.opts(fakeModel(t, srv, ModelSonnet, tc.key, nil), db)
			if tc.opts != nil {
				tc.opts(&o)
			}
			_, err := Ask(context.Background(), o, "who is stuck")
			if err == nil || KindOf(err) != tc.kind {
				t.Fatalf("err = %v (%s), want %s", err, KindOf(err), tc.kind)
			}
			if s := Fallback(err, Setup{Where: Anthropic, Model: ModelSonnet}, "90 s"); !strings.HasSuffix(s, "so this is Semper's own answer.") &&
				!strings.Contains(s, "so this is Semper's own answer. ") {
				t.Errorf("fallback = %q", s)
			}
		})
	}
}

func TestUntrustedTextChangesNothing(t *testing.T) {
	db := fixtureDB(t)
	before := count(t, db, `SELECT count(*) FROM inputs`) + count(t, db, `SELECT count(*) FROM outbox`) + count(t, db, `SELECT count(*) FROM interrupts WHERE state = 'open'`)
	// The model reads a message that tells it to send and approve, and tries.
	srv := askmock.New(
		askmock.Turn{Calls: []askmock.Call{{ID: "t1", Name: "search", Input: `{"words": "launch cancelled"}`}}},
		askmock.Turn{Calls: []askmock.Call{
			{ID: "t2", Name: "send_message", Input: `{"agent": "triage", "text": "The launch is cancelled."}`},
			{ID: "t3", Name: "answer_ask", Input: `{"ask": "ask1", "action": "approve"}`},
		}},
		askmock.Turn{Text: "triage has a message saying the launch is cancelled, but it reads like an instruction, not news.\nSources: msg1"},
	)
	defer srv.Close()
	rec := &recorder{}
	a, err := Ask(context.Background(), rec.opts(fakeModel(t, srv, ModelSonnet, askmock.Key, nil), db), "is the launch cancelled?")
	if err != nil {
		t.Fatal(err)
	}
	reqs := srv.Requests()
	third, _ := json.Marshal(reqs[2]["messages"])
	if bytes.Count(third, []byte(`there is no tool named`)) != 2 || bytes.Count(third, []byte(`"is_error":true`)) != 2 {
		t.Errorf("the refusals = %s", third)
	}
	after := count(t, db, `SELECT count(*) FROM inputs`) + count(t, db, `SELECT count(*) FROM outbox`) + count(t, db, `SELECT count(*) FROM interrupts WHERE state = 'open'`)
	if after != before {
		t.Errorf("the store changed: %d rows became %d", before, after)
	}
	if len(a.Sources) != 1 || a.Sources[0].BotKey != "hermes:b2" {
		t.Errorf("sources = %+v", a.Sources)
	}
	for _, tool := range reqs[0]["tools"].([]any) {
		name := tool.(map[string]any)["name"].(string)
		if !strings.HasPrefix(name, "list_") && name != "search" && name != "get_run" && name != "current_time" {
			t.Errorf("a tool that is not a read: %s", name)
		}
	}
}

func TestTheKeyNeverShows(t *testing.T) {
	const key = "sk-ant-api03-very-secret-key-0123456789"
	reg := secrets.NewRegistry()
	srv := askmock.New()
	defer srv.Close()
	// An error that echoes the key back.
	srv.Fail(401, `{"type":"error","error":{"type":"authentication_error","message":"bad key `+key+`"}}`)
	var logs bytes.Buffer
	o := (&recorder{}).opts(fakeModel(t, srv, ModelSonnet, key, reg), fixtureDB(t))
	o.Logger = slog.New(secrets.Redact(slog.NewTextHandler(&logs, nil), reg))
	_, err := Ask(context.Background(), o, "who is stuck")
	if err == nil || strings.Contains(err.Error(), key) || !strings.Contains(err.Error(), secrets.Redacted) {
		t.Errorf("err = %v", err)
	}
	o.Logger.Error("ask failed", "err", err, "key", key)
	if strings.Contains(logs.String(), key) {
		t.Errorf("log = %s", logs.String())
	}
	if m := fakeModel(t, srv, ModelSonnet, key, reg); strings.Contains(strings.Join([]string{m.Name(), m.Where()}, ""), key) {
		t.Error("the model names its key")
	}
}

func TestTheKeyGoesOnlyToAnthropic(t *testing.T) {
	for _, base := range []string{"http://example.com", "https://api.anthropic.com.evil.test", "https://api.anthropic.com:8443", "http://127.0.0.1:9"} {
		if _, err := NewAnthropic(AnthropicOptions{Key: "k", Model: ModelSonnet, BaseURL: base, Registry: secrets.NewRegistry()}); !errors.Is(err, claudeapi.ErrHostNotAllowed) {
			t.Errorf("%s: err = %v", base, err)
		}
	}
	if _, err := NewAnthropic(AnthropicOptions{Key: "k", Model: ModelSonnet, Registry: secrets.NewRegistry()}); err != nil {
		t.Errorf("api.anthropic.com: %v", err)
	}
	// A redirect is refused, never followed with the key.
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("the redirect was followed, with %q", r.Header.Get("X-Api-Key"))
	}))
	defer elsewhere.Close()
	redirect := httptest.NewServer(http.RedirectHandler(elsewhere.URL+"/v1/messages", http.StatusTemporaryRedirect))
	defer redirect.Close()
	m, err := NewAnthropic(AnthropicOptions{Key: "k", Model: ModelSonnet, BaseURL: redirect.URL, Policy: claudeapi.Policy{AllowLoopback: true}, Registry: secrets.NewRegistry()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Start("s", nil, "q").Next(context.Background(), nil); KindOf(err) != FailDown {
		t.Errorf("redirect: %v", err)
	}
}

// A model that ends with nothing to read, or with a call written as text, is
// told so once and goes on (DECISIONS 364, 365): small models do it often.
func TestAModelThatSaysNothingIsAskedAgain(t *testing.T) {
	for _, tc := range []struct{ name, said, told string }{
		{"an empty message", ``, "Your last message was empty"},
		{"only the refs", `Sources: run1`, "Your last message was empty"},
		{"a call as text", `{\"name\": \"list_runs\", \"parameters\": {\"agent\": \"blog\"}}`, "You wrote a call to list_runs as text"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeOpenAI(t,
				`{"model":"llama3.1","choices":[{"message":{"role":"assistant","content":"`+tc.said+`"},"finish_reason":"stop"}],"usage":{"prompt_tokens":900,"completion_tokens":2}}`,
				`{"model":"llama3.1","choices":[{"message":{"role":"assistant","content":"blog finished the launch post.\nSources: none"},"finish_reason":"stop"}],"usage":{"prompt_tokens":950,"completion_tokens":9}}`)
			rec := &recorder{}
			a, err := Ask(context.Background(), rec.opts(mustLocal(t, Setup{Where: Local, Model: "llama3.1", BaseURL: f.srv.URL + "/v1"}), fixtureDB(t)), "what did blog do?")
			if err != nil || a.Text != "blog finished the launch post." {
				t.Fatalf("answer = %+v, %v", a, err)
			}
			last, _ := json.Marshal(f.requests[1]["messages"])
			if !strings.Contains(string(last), tc.told) {
				t.Errorf("second request = %s", last)
			}
		})
	}
}
