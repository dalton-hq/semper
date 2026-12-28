package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/suggest"
)

// suggestEnv is groupEnv (Testbot and Hermes) with the writer as
// the suggestion recorder and the connector's agents: planner on Claude
// Duet, dot on OpenAI dots and scout on Grok Bot official.
func suggestEnv(t *testing.T) *env {
	t.Helper()
	var e *env
	e = groupEnvWith(t, func(o *ServiceOptions) {
		o.Suggestions = SuggestionRecorderFunc(func(ctx context.Context, c engine.CommandInput) (engine.SuggestionRow, error) {
			return e.w.RecordSuggestionDismiss(ctx, c)
		})
	}, &e)
	for p, id := range map[provider.ID]string{"claude-duet": "planner", "openai-dots": "dot", "grokbot-official": "scout"} {
		if err := e.w.RecordRoster(context.Background(), p, []provider.Bot{{ID: id, Name: id, Raw: json.RawMessage(`{}`)}}); err != nil {
			t.Fatal(err)
		}
	}
	return e
}

// suggestByTool records planner's semper_suggest call, as the connector does.
func suggestByTool(t *testing.T, e *env, id string, at time.Time, tasks ...map[string]string) {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"kind": "suggest", "id": id, "agent": "planner", "at_ms": at.UnixMilli(), "tasks": tasks})
	*e.clock = at
	if err := e.w.RecordPage(context.Background(), "claude-duet", "planner", provider.Page{Entries: []provider.RawEntry{
		{Provider: "claude-duet", BotID: "planner", EntryID: id, JSON: raw}}}); err != nil {
		t.Fatal(err)
	}
}

func sendSuggest(e *env, req *semperv1.SendPromptRequest) (*semperv1.SendPromptResponse, error) {
	res, err := e.client.SendPrompt(context.Background(), connect.NewRequest(req))
	if err != nil {
		return nil, err
	}
	return res.Msg, nil
}

func TestSuggestTasksIsASendSemperReadsTheAnswerOf(t *testing.T) {
	e := suggestEnv(t)
	for _, tt := range []struct {
		name, bot, text string
		want            connect.Code // 0: sent
	}{
		{"a messaged agent asks for lines", "testbot:blog", suggest.Prompt(false), 0},
		{"a connector agent asks for the tool", "claude-duet:planner", suggest.Prompt(true), 0},
		{"a dot asks for the tool", "openai-dots:dot", suggest.Prompt(true), 0},
		{"Grok Bot official asks for the tool", "grokbot-official:scout", suggest.Prompt(true), 0},
		{"notes may sit above the words", "hermes:builder", "Note: launch is Friday.\n\n" + suggest.Prompt(false), 0},
		{"the tool line to a messaged agent", "testbot:research", suggest.Prompt(true), connect.CodeInvalidArgument},
		{"the tool line to Hermes", "hermes:builder", suggest.Prompt(true), connect.CodeInvalidArgument},
		{"the lines to a connector agent", "claude-duet:planner", suggest.Prompt(false), connect.CodeInvalidArgument},
		{"the lines to Grok Bot official", "grokbot-official:scout", suggest.Prompt(false), connect.CodeInvalidArgument},
		{"some other words", "testbot:research", "Any ideas?", connect.CodeInvalidArgument},
	} {
		t.Run(tt.name, func(t *testing.T) {
			res, err := sendSuggest(e, &semperv1.SendPromptRequest{BotKey: tt.bot, Text: tt.text, Suggest: true, ClientRequestId: tt.name})
			if tt.want != 0 {
				if connect.CodeOf(err) != tt.want {
					t.Fatalf("err = %v, want %v", err, tt.want)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := count(t, e, `SELECT COUNT(*) FROM sends WHERE nonce = ? AND suggest = 1`, res.Nonce); got != 1 {
				t.Errorf("sends marked suggest = %d, want 1", got)
			}
		})
	}
	asks := map[string]*semperv1.SuggestAsk{}
	for _, a := range snapshot(t, e).SuggestAsks {
		asks[a.BotKey] = a
	}
	if len(asks) != 5 || asks["testbot:blog"].GetState() != semperv1.SuggestAskState_SUGGEST_ASK_STATE_ASKED || asks["testbot:blog"].GetAt() == nil {
		t.Errorf("snapshot asks = %v, want one asked for each agent sent to", asks)
	}
}

func TestStartingASuggestionIsASendToItsOwnAgent(t *testing.T) {
	e := suggestEnv(t)
	t0 := time.Date(2026, 11, 13, 8, 30, 0, 0, time.UTC)
	suggestByTool(t, e, "s1", t0, map[string]string{"title": "Write the launch post", "why": "The draft is half done"},
		map[string]string{"title": "Fix the flaky test"})
	snap := snapshot(t, e)
	if len(snap.Suggestions) != 2 {
		t.Fatalf("snapshot suggestions = %v", snap.Suggestions)
	}
	s := snap.Suggestions[0]
	if s.BotKey != "claude-duet:planner" || s.Title != "Write the launch post" || s.Why != "The draft is half done" ||
		s.Source != semperv1.SuggestionSource_SUGGESTION_SOURCE_TOOL || s.State != semperv1.SuggestionState_SUGGESTION_STATE_OPEN ||
		s.At == nil || s.EntryId != "s1" {
		t.Fatalf("suggestion = %v", s)
	}
	start := suggest.StartText(s.Title, s.Why)

	for _, tt := range []struct {
		name string
		req  *semperv1.SendPromptRequest
		want connect.Code
	}{
		{"no such suggestion", &semperv1.SendPromptRequest{BotKey: "claude-duet:planner", Text: start, SuggestionId: "sug_nope"}, connect.CodeNotFound},
		{"another agent's", &semperv1.SendPromptRequest{BotKey: "testbot:blog", Text: start, SuggestionId: s.Id}, connect.CodeInvalidArgument},
		{"both at once", &semperv1.SendPromptRequest{BotKey: "claude-duet:planner", Text: suggest.Prompt(true), Suggest: true, SuggestionId: s.Id}, connect.CodeInvalidArgument},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := sendSuggest(e, tt.req); connect.CodeOf(err) != tt.want {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
		})
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := watch(t, e, ctx, uint64(e.hub.Head()))
	res, err := sendSuggest(e, &semperv1.SendPromptRequest{BotKey: "claude-duet:planner", Text: start, SuggestionId: s.Id, ClientRequestId: "start-1"})
	if err != nil {
		t.Fatal(err)
	}
	var started *semperv1.Suggestion
	for range 4 {
		if m := w.nextEvent(t); m.Type == engine.EvSuggestionStarted {
			started = m.GetSuggestion()
			break
		}
	}
	if started.GetId() != s.Id || started.GetState() != semperv1.SuggestionState_SUGGESTION_STATE_STARTED || started.GetStartedAt() == nil {
		t.Fatalf("started = %v, want suggestion.started with the suggestion", started)
	}
	if got := count(t, e, `SELECT COUNT(*) FROM sends WHERE nonce = ? AND suggestion_id = ?`, res.Nonce, s.Id); got != 1 {
		t.Errorf("start sends = %d, want 1", got)
	}
	// It started: starting it again is refused, and the snapshot still shows it.
	if _, err := sendSuggest(e, &semperv1.SendPromptRequest{BotKey: "claude-duet:planner", Text: start, SuggestionId: s.Id, ClientRequestId: "start-2"}); connect.CodeOf(err) != connect.CodeFailedPrecondition ||
		!strings.Contains(err.Error(), "started") {
		t.Errorf("second start: %v, want failed precondition that says it started", err)
	}
	states := map[string]semperv1.SuggestionState{}
	for _, x := range snapshot(t, e).Suggestions {
		states[x.Title] = x.State
	}
	if states["Write the launch post"] != semperv1.SuggestionState_SUGGESTION_STATE_STARTED ||
		states["Fix the flaky test"] != semperv1.SuggestionState_SUGGESTION_STATE_OPEN {
		t.Errorf("snapshot states = %v", states)
	}
}

// TestHowWordsReachAnAgentIsSaidForEveryPlatform: the app says "Waits in
// Semper until planner checks in" by the route, for each platform whose
// agents report to Semper, not for Grok Bot alone.
func TestHowWordsReachAnAgentIsSaidForEveryPlatform(t *testing.T) {
	e := suggestEnv(t)
	want := map[string]string{"claude-duet:planner": "pickup", "openai-dots:dot": "events", "meta-muse:studio": "pickup", "grokbot-official:scout": "webhook"}
	for key, route := range want {
		p, id, _ := SplitBotKey(key)
		raw, _ := json.Marshal(map[string]string{"key": id, "route": route})
		if err := e.w.RecordRoster(context.Background(), p, []provider.Bot{{ID: id, Name: id, Description: "By " + route, Raw: raw}}); err != nil {
			t.Fatal(err)
		}
	}
	got := map[string]string{}
	for _, b := range snapshot(t, e).Bots {
		got[b.BotKey] = b.Route
	}
	for key, route := range want {
		if got[key] != route {
			t.Errorf("%s's route = %q, want %q", key, got[key], route)
		}
	}
}

// TestATaskForAnotherAgentGoesWhereThePersonSendsIt (DECISIONS 307): planner
// suggests work for dot. The person sends it to dot, and the run shows where
// it came from.
func TestATaskForAnotherAgentGoesWhereThePersonSendsIt(t *testing.T) {
	e := suggestEnv(t)
	suggestByTool(t, e, "s1", time.Date(2026, 11, 13, 8, 30, 0, 0, time.UTC), map[string]string{"title": "Book a room", "for": "dot"})
	s := snapshot(t, e).Suggestions[0]
	if s.ForAgent != "dot" || s.BotKey != "claude-duet:planner" {
		t.Fatalf("suggestion = %v, want planner's, for dot", s)
	}
	if got := count(t, e, `SELECT COUNT(*) FROM sends`); got != 0 {
		t.Fatalf("%d sends before the person did anything", got)
	}
	from := &semperv1.Handoff{BotKey: s.BotKey, RunId: s.RunId, EntryId: s.EntryId, Kind: semperv1.HandoffKind_HANDOFF_KIND_MESSAGE}
	res, err := sendSuggest(e, &semperv1.SendPromptRequest{BotKey: "openai-dots:dot", Text: suggest.StartText(s.Title, s.Why) + "\n\nFrom planner in Claude Duet.",
		SuggestionId: s.Id, ClientRequestId: "hand-1", Handoffs: []*semperv1.Handoff{from}})
	if err != nil {
		t.Fatal(err)
	}
	if got := count(t, e, `SELECT COUNT(*) FROM sends WHERE nonce = ? AND suggestion_id = ? AND provider = 'openai-dots'`, res.Nonce, s.Id); got != 1 {
		t.Errorf("sends to dot = %d, want 1", got)
	}
	if got := snapshot(t, e).Suggestions[0]; got.State != semperv1.SuggestionState_SUGGESTION_STATE_STARTED {
		t.Errorf("after the send = %v, want started", got)
	}
	if _, err := sendSuggest(e, &semperv1.SendPromptRequest{BotKey: "claude-duet:planner", Text: "again", SuggestionId: s.Id, ClientRequestId: "hand-2"}); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Errorf("a second send: %v, want failed precondition", err)
	}
}

func TestDismissingASuggestionSendsNothing(t *testing.T) {
	e := suggestEnv(t)
	t0 := time.Date(2026, 11, 13, 8, 30, 0, 0, time.UTC)
	suggestByTool(t, e, "s1", t0, map[string]string{"title": "Write the launch post"})
	id := snapshot(t, e).Suggestions[0].Id
	before := count(t, e, `SELECT COUNT(*) FROM outbox`)

	res, err := e.client.DismissSuggestion(context.Background(), connect.NewRequest(&semperv1.DismissSuggestionRequest{SuggestionId: id}))
	if err != nil {
		t.Fatal(err)
	}
	if res.Msg.Suggestion.GetState() != semperv1.SuggestionState_SUGGESTION_STATE_DISMISSED {
		t.Errorf("dismissed = %v", res.Msg.Suggestion)
	}
	if got := len(snapshot(t, e).Suggestions); got != 0 {
		t.Errorf("snapshot keeps %d dismissed suggestions, want none", got)
	}
	if got := count(t, e, `SELECT COUNT(*) FROM outbox`); got != before {
		t.Errorf("outbox rows %d, then %d: a dismiss sends nothing", before, got)
	}
	for _, tt := range []struct {
		id   string
		want connect.Code
	}{
		{id, connect.CodeFailedPrecondition},
		{"sug_nope", connect.CodeNotFound},
		{"", connect.CodeInvalidArgument},
	} {
		_, err := e.client.DismissSuggestion(context.Background(), connect.NewRequest(&semperv1.DismissSuggestionRequest{SuggestionId: tt.id}))
		if connect.CodeOf(err) != tt.want {
			t.Errorf("dismiss %q: %v, want %v", tt.id, err, tt.want)
		}
	}
}

func TestDismissIsRefusedWithoutARecorder(t *testing.T) {
	e := groupEnv(t)
	_, err := e.client.DismissSuggestion(context.Background(), connect.NewRequest(&semperv1.DismissSuggestionRequest{SuggestionId: "sug_x"}))
	if connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Errorf("err = %v, want unimplemented", err)
	}
}
