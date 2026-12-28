package api

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/askmodel"
	"github.com/dalton-hq/semper/internal/askmodel/askmock"
	"github.com/dalton-hq/semper/internal/codexapp"
	"github.com/dalton-hq/semper/internal/provider/claudeapi"
	"github.com/dalton-hq/semper/internal/secrets"
)

// fakeModels keeps a setup in memory and points Anthropic at the fake API.
type fakeModels struct {
	setup   askmodel.Setup
	key     string
	url     string
	why     string
	setErr  error
	servers []askmodel.LocalServer

	installed []askmodel.Installed
	looked    string // the address Find was asked for
}

func (f *fakeModels) Current() (askmodel.Setup, bool) { return f.setup, f.key != "" }
func (f *fakeModels) Unavailable() string             { return f.why }

func (f *fakeModels) Find(_ context.Context, extra string) ([]askmodel.LocalServer, error) {
	if f.looked = extra; strings.Contains(extra, "10.0.0.2") {
		return nil, errors.New("a model server must be on this computer")
	}
	return f.servers, nil
}

func (f *fakeModels) Installed(context.Context) ([]askmodel.Installed, error) {
	return f.installed, nil
}

func (f *fakeModels) Open(context.Context) (askmodel.Model, error) {
	return askmodel.NewAnthropic(askmodel.AnthropicOptions{Key: f.key, Model: f.setup.Model, BaseURL: f.url,
		Policy: claudeapi.Policy{AllowLoopback: true}, Registry: secrets.NewRegistry()})
}

func (f *fakeModels) Set(_ context.Context, s askmodel.Setup, key string) error {
	if f.setErr != nil {
		return f.setErr
	}
	f.setup = s
	if key != "" {
		f.key = key
	}
	if !s.On() {
		f.key = ""
	}
	return nil
}

func streamAsk(t *testing.T, e *env, text string) ([]*semperv1.AskSemperStreamResponse, *semperv1.ModelAnswer) {
	t.Helper()
	st, err := e.client.AskSemperStream(context.Background(), connect.NewRequest(&semperv1.AskSemperStreamRequest{Text: text, TimeZone: "Asia/Jerusalem"}))
	if err != nil {
		t.Fatal(err)
	}
	var events []*semperv1.AskSemperStreamResponse
	for st.Receive() {
		events = append(events, st.Msg())
	}
	if err := st.Err(); err != nil {
		t.Fatal(err)
	}
	last := events[len(events)-1].GetAnswer()
	if last == nil {
		t.Fatalf("the stream did not end with an answer: %v", events)
	}
	return events, last
}

func TestAskSemperStreamAnswersWithTheModelAndRecordsNothing(t *testing.T) {
	srv := askmock.New() // the brain: it searches, reads a run, answers
	defer srv.Close()
	models := &fakeModels{setup: askmodel.Setup{Where: askmodel.Anthropic, Model: askmodel.ModelSonnet}, key: askmock.Key, url: srv.URL()}
	e := fixtureEnv(t, func(o *ServiceOptions) { o.AskModels = models })
	before := count(t, e, `SELECT COUNT(*) FROM inputs`)
	events, a := streamAsk(t, e, "/ask what about the text chars?")
	if a.Local != nil || a.Fallback != "" || a.Text == "" || a.ToolCalls != 3 || a.Model != askmock.FakeModel ||
		!strings.HasPrefix(a.Byline, "Answered by fake-model from what Semper has read. About ") {
		t.Errorf("answer = %v", a)
	}
	var progress, drafts int
	for _, ev := range events {
		switch {
		case ev.GetProgress() != "":
			progress++
		case ev.GetDraft() != nil:
			drafts++
		}
	}
	if progress != 3 || drafts == 0 {
		t.Errorf("%d progress lines and %d drafts", progress, drafts)
	}
	if len(srv.Requests()) != 3 || !strings.Contains(srv.Requests()[0]["messages"].([]any)[0].(map[string]any)["content"].(string), "Question: what about the text chars?") {
		t.Errorf("the question went as %v", srv.Requests()[0]["messages"])
	}
	if after := count(t, e, `SELECT COUNT(*) FROM inputs`); after != before {
		t.Errorf("inputs went from %d to %d: asking must record nothing", before, after)
	}
	if n := count(t, e, `SELECT COUNT(*) FROM outbox`); n != 0 {
		t.Errorf("outbox rows = %d: asking must send nothing", n)
	}
}

func TestAskSemperStreamFallsBackToRulesAndSaysWhy(t *testing.T) {
	srv := askmock.New()
	srv.Close() // the host is down
	models := &fakeModels{setup: askmodel.Setup{Where: askmodel.Anthropic, Model: askmodel.ModelHaiku}, key: askmock.Key, url: srv.URL()}
	e := fixtureEnv(t, func(o *ServiceOptions) { o.AskModels = models })
	_, a := streamAsk(t, e, "who is stuck?")
	if a.Local == nil || a.Local.Kind != "stuck" || a.Text != "" || a.Fallback != "Semper could not reach api.anthropic.com, so this is Semper's own answer." {
		t.Errorf("answer = %v", a)
	}

	// No model set up: the rules' answer, and no fallback line.
	models.setup = askmodel.Setup{}
	_, a = streamAsk(t, e, "who is stuck?")
	if a.Local == nil || a.Fallback != "" {
		t.Errorf("off = %v", a)
	}
	// No AskModels at all (an older daemon wiring): the same.
	e2 := fixtureEnv(t, nil)
	if _, a = streamAsk(t, e2, "what needs me"); a.Local == nil || a.Local.Kind != "needs_you" {
		t.Errorf("none = %v", a)
	}
}

func TestSetAskModelKeepsTheKeyOutOfEveryAnswer(t *testing.T) {
	const key = "sk-ant-api03-secret-0123456789"
	models := &fakeModels{}
	e := newEnv(t, time.Date(2026, 11, 16, 8, 0, 0, 0, time.UTC), func(o *ServiceOptions) { o.AskModels = models })
	ctx := context.Background()
	get, err := e.client.GetAskModel(ctx, connect.NewRequest(&semperv1.GetAskModelRequest{}))
	if err != nil || get.Msg.Model.Where != "" || !get.Msg.Model.Available || get.Msg.Model.Sends != "Nothing leaves this computer: Semper answers from its own data by rules." {
		t.Fatalf("off = %v, %v", get, err)
	}
	for _, tc := range []struct {
		req  *semperv1.SetAskModelRequest
		code connect.Code
		want string
	}{
		{&semperv1.SetAskModelRequest{Where: "anthropic"}, connect.CodeInvalidArgument, "Paste your Anthropic API key."},
		{&semperv1.SetAskModelRequest{Where: "anthropic", ApiKey: "two words"}, connect.CodeInvalidArgument, "That is not an Anthropic API key."},
		{&semperv1.SetAskModelRequest{Where: "anthropic", Model: "claude-opus-5-5", ApiKey: key}, connect.CodeInvalidArgument, "Pick claude-sonnet-5-5 or claude-haiku-5-5."},
		{&semperv1.SetAskModelRequest{Where: "local", Model: "llama3.1", BaseUrl: "http://10.0.0.2:11434/v1"}, connect.CodeInvalidArgument, "on this computer"},
	} {
		_, err := e.client.SetAskModel(ctx, connect.NewRequest(tc.req))
		if connect.CodeOf(err) != tc.code || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v = %v, want %s %q", tc.req, err, tc.code, tc.want)
		}
	}
	res, err := e.client.SetAskModel(ctx, connect.NewRequest(&semperv1.SetAskModelRequest{Where: "anthropic", ApiKey: " " + key + " "}))
	if err != nil {
		t.Fatal(err)
	}
	m := res.Msg.Model
	if models.key != key || m.Where != "anthropic" || m.Model != askmodel.ModelSonnet || m.ModelName != "Claude Sonnet 5.5" || !m.KeySet ||
		m.Host != "api.anthropic.com" || m.Sends != "Your question and the messages and reports Semper finds for it, sent to api.anthropic.com." {
		t.Errorf("set = %v", m)
	}
	if strings.Contains(res.Msg.String(), key) {
		t.Error("the answer holds the key")
	}
	// Changing the model keeps the key; turning it off forgets it.
	if _, err := e.client.SetAskModel(ctx, connect.NewRequest(&semperv1.SetAskModelRequest{Where: "anthropic", Model: askmodel.ModelHaiku})); err != nil || models.key != key {
		t.Errorf("change = %v, key kept %v", err, models.key == key)
	}
	if _, err := e.client.SetAskModel(ctx, connect.NewRequest(&semperv1.SetAskModelRequest{})); err != nil || models.key != "" || models.setup.On() {
		t.Errorf("off = %v", err)
	}
	// Refusals from the host come back in words.
	models.setErr = &askmodel.Error{Kind: askmodel.FailAuth, Detail: "HTTP 401 " + key}
	_, err = e.client.SetAskModel(ctx, connect.NewRequest(&semperv1.SetAskModelRequest{Where: "anthropic", ApiKey: key}))
	if connect.CodeOf(err) != connect.CodeFailedPrecondition || strings.Contains(err.Error(), key) || !strings.Contains(err.Error(), "Anthropic refused this key.") {
		t.Errorf("refused = %v", err)
	}
	models.setErr = &askmodel.Error{Kind: askmodel.FailDown}
	_, err = e.client.SetAskModel(ctx, connect.NewRequest(&semperv1.SetAskModelRequest{Where: "local", Model: "llama3.1"}))
	if !strings.Contains(err.Error(), "Semper cannot reach a model server at 127.0.0.1:11434/v1. Start Ollama or LM Studio") {
		t.Errorf("local down = %v", err)
	}

	for kind, want := range map[string]string{
		askmodel.FailNoTools:   "Llama3 cannot use tools, and Semper needs that to read and to ask you. Pick another model.",
		askmodel.FailElsewhere: "Llama3 runs on another company's computers, not on this one. Pick a model that runs here.",
	} {
		models.setErr = &askmodel.Error{Kind: kind}
		_, err = e.client.SetAskModel(ctx, connect.NewRequest(&semperv1.SetAskModelRequest{Where: "local", Model: "Llama3"}))
		if connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), want) {
			t.Errorf("%s = %v", kind, err)
		}
	}

	// The demo cannot set one up, and says why.
	models.why = "The demo has no model."
	get, _ = e.client.GetAskModel(ctx, connect.NewRequest(&semperv1.GetAskModelRequest{}))
	if get.Msg.Model.Available || get.Msg.Model.WhyNot != "The demo has no model." {
		t.Errorf("demo = %v", get.Msg.Model)
	}
	if _, err := e.client.SetAskModel(ctx, connect.NewRequest(&semperv1.SetAskModelRequest{Where: "anthropic", ApiKey: key})); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Errorf("demo set = %v", err)
	}
}

func TestFindInstalledAgentsSaysWhatItFound(t *testing.T) {
	models := &fakeModels{installed: []askmodel.Installed{{Where: askmodel.Codex, Name: "Codex", State: codexapp.Ready, Line: "Signed in.",
		Models: []codexapp.Model{{ID: "gpt-x", Name: "GPT X", First: true}}}}}
	e := newEnv(t, time.Date(2026, 12, 28, 8, 0, 0, 0, time.UTC), func(o *ServiceOptions) { o.AskModels = models })
	find := func() *semperv1.FindInstalledAgentsResponse {
		res, err := e.client.FindInstalledAgents(context.Background(), connect.NewRequest(&semperv1.FindInstalledAgentsRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		return res.Msg
	}
	want := &semperv1.FindInstalledAgentsResponse{Agents: []*semperv1.InstalledAgent{{Where: "codex", Name: "Codex", Line: "Signed in.",
		State: semperv1.InstalledAgentState_INSTALLED_AGENT_STATE_READY, Models: []*semperv1.InstalledModel{{Id: "gpt-x", Name: "GPT X", First: true}}}}}
	if got := find(); !proto.Equal(got, want) {
		t.Errorf("found %v", got)
	}
	for _, s := range []codexapp.State{codexapp.Ready, codexapp.Missing, codexapp.SignedOut, codexapp.Old, codexapp.Other, codexapp.Failed} {
		if installedStates[s] == 0 {
			t.Errorf("%s has no state in the API", s)
		}
	}
	models.why = "The demo has no model."
	if got := find(); len(got.Agents) != 0 {
		t.Errorf("where no model can be set up it found %v", got)
	}
}

func TestSetAskModelToCodex(t *testing.T) {
	models := &fakeModels{}
	e := newEnv(t, time.Date(2026, 12, 28, 8, 0, 0, 0, time.UTC), func(o *ServiceOptions) { o.AskModels = models })
	set := func() (*semperv1.AskModel, error) {
		res, err := e.client.SetAskModel(context.Background(), connect.NewRequest(&semperv1.SetAskModelRequest{Where: "codex", Model: "gpt-x", ApiKey: "sk-not-asked-for"}))
		if err != nil {
			return nil, err
		}
		return res.Msg.Model, nil
	}
	m, err := set()
	if err != nil || m.Where != "codex" || m.ModelName != "Codex (gpt-x)" || m.Host != "OpenAI" || m.KeySet || models.key != "" || !strings.Contains(m.Sends, "sent to OpenAI by the Codex on this computer") {
		t.Errorf("set = %v, %v", m, err)
	}
	for kind, want := range map[string]string{
		askmodel.FailSignedOut: "Codex is signed out on this computer. Run codex login in a terminal, then try again.",
		askmodel.FailMissing:   "Semper does not find Codex on this computer. Install it and sign in, then try again.",
		askmodel.FailOld:       "The Codex on this computer is too old for Semper. Run codex update in a terminal, then try again.",
		askmodel.FailModel:     "Codex does not offer gpt-x to your account.",
	} {
		models.setErr = &askmodel.Error{Kind: kind, Detail: "someone@example.com"}
		if _, err := set(); connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "@") {
			t.Errorf("%s = %v", kind, err)
		}
	}
}

func TestFindLocalModelsListsWhatRunsHere(t *testing.T) {
	models := &fakeModels{servers: []askmodel.LocalServer{{Name: "Ollama", BaseURL: "http://127.0.0.1:11434/v1", Models: []askmodel.LocalModel{
		{Name: "qwen3.5:9b", Size: 6594474711, Room: 4096}, {Name: "llama3:latest", NoTools: true}}}}}
	e := newEnv(t, time.Date(2026, 12, 27, 8, 0, 0, 0, time.UTC), func(o *ServiceOptions) { o.AskModels = models })
	find := func(url string) (*semperv1.FindLocalModelsResponse, error) {
		res, err := e.client.FindLocalModels(context.Background(), connect.NewRequest(&semperv1.FindLocalModelsRequest{BaseUrl: url}))
		if err != nil {
			return nil, err
		}
		return res.Msg, nil
	}
	got, err := find("http://127.0.0.1:8080/v1")
	want := &semperv1.FindLocalModelsResponse{Servers: []*semperv1.LocalModelServer{{Name: "Ollama", BaseUrl: "http://127.0.0.1:11434/v1", Models: []*semperv1.LocalModel{
		{Name: "qwen3.5:9b", SizeBytes: 6594474711, RoomTokens: 4096}, {Name: "llama3:latest", NoTools: true}}}}}
	if err != nil || !proto.Equal(got, want) || models.looked != "http://127.0.0.1:8080/v1" {
		t.Errorf("found %v, %v; asked for %q", got, err, models.looked)
	}
	if _, err := find("http://10.0.0.2:11434/v1"); connect.CodeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), "on this computer") {
		t.Errorf("elsewhere = %v", err)
	}
	// Where no model can be set up, nobody is asked.
	models.why, models.looked = "The demo has no model.", ""
	if got, err := find("http://127.0.0.1:8080/v1"); err != nil || len(got.Servers) != 0 || models.looked != "" {
		t.Errorf("demo = %v, %v; asked for %q", got, err, models.looked)
	}
}
