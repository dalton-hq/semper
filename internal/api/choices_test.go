package api

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
)

// Choices with several picks and choices in steps (DECISIONS 097). Every
// test here records inputs locally. Nothing reaches a provider.

// manyEnv has one agent with a multi-select choice that takes a typed answer
// (m1), a choice in three steps (s1), and a choice without options (n1).
func manyEnv(t *testing.T, chooseMany bool) (*env, map[string]string) {
	t.Helper()
	var e *env
	e = newEnv(t, time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC), func(o *ServiceOptions) {
		o.Answer = SenderFunc(func(ctx context.Context, p provider.ID, botID string, c engine.CommandInput) (engine.OutboxRow, error) {
			return e.w.RecordAnswer(ctx, p, botID, c)
		})
		o.Capabilities = func(provider.ID) provider.Capabilities {
			return provider.Capabilities{DeepLinks: true, AskReplies: true, ChooseMany: chooseMany,
				Asks: map[string][]string{"choice": {provider.AnswerChoose, provider.AnswerSkip}}}
		}
	})
	*e.clock = time.Date(2026, 11, 15, 8, 0, 0, 0, time.UTC)
	ctx := context.Background()
	if err := e.w.RecordRoster(ctx, "testbot", []provider.Bot{{ID: "bot-a", Name: "Helper", Raw: json.RawMessage(`{"id":"bot-a"}`)}}); err != nil {
		t.Fatal(err)
	}
	if err := e.w.RecordPage(ctx, "testbot", "bot-a", provider.Page{Entries: []provider.RawEntry{
		askEntry("m1", 1, fact.Ask{Kind: fact.AskChoice, Open: true, Title: "Which repos?", MultiSelect: true, AllowCustom: true,
			Options: options("Site", "site", "API", "api", "Docs", "docs")}),
		askEntry("s1", 2, fact.Ask{Kind: fact.AskChoice, Open: true, Title: "Weekend menu picks", Steps: []fact.Step{
			{Prompt: "Mains for\nthe week?", Key: "Mains for\nthe week?", MultiSelect: true, Options: options("Chicken", "chicken", "Tofu", "tofu")},
			{Prompt: "Sides", Key: "Sides", MultiSelect: true, AllowCustom: true, Options: options("Rice", "rice", "Greens", "greens")},
			{Prompt: "Breakfast", Key: "Breakfast", Options: options("Oats", "oats", "Eggs", "eggs")}}}),
		askEntry("n1", 3, fact.Ask{Kind: fact.AskChoice, Open: true, Title: "Anything else?"}),
	}}); err != nil {
		t.Fatal(err)
	}
	snap, err := e.client.GetSnapshot(ctx, connect.NewRequest(&semperv1.GetSnapshotRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	for _, in := range snap.Msg.Interrupts {
		ids[in.GetAsk().GetEntryId()] = in.Id
	}
	return e, ids
}

func TestChoicesWithSeveralPicksOfferChoose(t *testing.T) {
	e, _ := manyEnv(t, true)
	asks := askByEntry(t, e)
	for entry, want := range map[string]string{
		"m1": "[ASK_ACTION_CHOOSE ASK_ACTION_SKIP ASK_ACTION_REPLY ASK_ACTION_HAND_OFF]",
		"s1": "[ASK_ACTION_CHOOSE ASK_ACTION_SKIP ASK_ACTION_REPLY ASK_ACTION_HAND_OFF]",
		"n1": "[ASK_ACTION_REPLY ASK_ACTION_HAND_OFF]",
	} {
		if a := asks[entry]; fmt.Sprint(a.GetActions()) != want {
			t.Errorf("%s: actions %v, want %s (why not %q)", entry, a.GetActions(), want, a.GetWhyNot())
		}
	}
	if !strings.Contains(asks["n1"].WhyNot, "no options to pick") {
		t.Errorf("no options: why not %q", asks["n1"].WhyNot)
	}
	s := asks["s1"]
	if len(s.Options) != 0 || len(s.Steps) != 3 {
		t.Fatalf("steps ask = %v", s)
	}
	first, sides := s.Steps[0], s.Steps[1]
	if first.Prompt != "Mains for\nthe week?" || !first.MultiSelect || first.AllowCustom || len(first.Options) != 2 || first.Options[1].Value != "tofu" ||
		!sides.AllowCustom || s.Steps[2].MultiSelect {
		t.Errorf("steps = %v", s.Steps)
	}
}

func TestWithoutChooseManyTheyAreAnsweredInWords(t *testing.T) {
	e, _ := manyEnv(t, false)
	asks := askByEntry(t, e)
	for entry, why := range map[string]string{"m1": "cannot pick several options yet", "s1": "cannot answer a choice in steps yet"} {
		a := asks[entry]
		if fmt.Sprint(a.GetActions()) != "[ASK_ACTION_REPLY ASK_ACTION_HAND_OFF]" || !strings.Contains(a.GetWhyNot(), why) {
			t.Errorf("%s: actions %v why %q, want reply and %q", entry, a.GetActions(), a.GetWhyNot(), why)
		}
	}
}

func choose(id string, values []string, text string, steps ...*semperv1.AskStepAnswer) *semperv1.AnswerAskRequest {
	return &semperv1.AnswerAskRequest{InterruptId: id, Action: semperv1.AskAction_ASK_ACTION_CHOOSE, Values: values, Text: text, Steps: steps}
}

func step(text string, values ...string) *semperv1.AskStepAnswer {
	return &semperv1.AskStepAnswer{Values: values, Text: text}
}

func TestChooseManyRefusesWhatTheChoiceDoesNotTake(t *testing.T) {
	e, ids := manyEnv(t, true)
	ctx := context.Background()
	m, s := ids["m1"], ids["s1"]
	long := strings.Repeat("x", maxCustomAnswer+1)
	tests := []struct {
		name string
		req  *semperv1.AnswerAskRequest
	}{
		{"multi: not an option", choose(m, []string{"site", "wiki"}, "")},
		{"multi: nothing picked", choose(m, nil, "  ")},
		{"multi: steps on a choice without", choose(m, nil, "", step("", "site"))},
		{"multi: typed answer too long", choose(m, []string{"site"}, long)},
		{"steps: values outside the steps", choose(s, []string{"tofu"}, "", step(""), step(""), step(""))},
		{"steps: text outside the steps", choose(s, nil, "tofu", step(""), step(""), step(""))},
		{"steps: too few", choose(s, nil, "", step("", "tofu"), step(""))},
		{"steps: too many", choose(s, nil, "", step("", "tofu"), step(""), step(""), step(""))},
		{"steps: not that step's option", choose(s, nil, "", step("", "rice"), step(""), step(""))},
		{"steps: two in a step of one", choose(s, nil, "", step(""), step(""), step("", "oats", "eggs"))},
		{"steps: typed where the step takes none", choose(s, nil, "", step("lamb"), step(""), step(""))},
		{"steps: a pick and typed in a step of one", choose(s, nil, "", step(""), step(""), step("toast", "oats"))},
		{"steps: nothing picked", choose(s, nil, "", step(""), step(" "), step(""))},
		{"steps: typed answer too long", choose(s, nil, "", step(""), step(long), step(""))},
		{"skip with steps", &semperv1.AnswerAskRequest{InterruptId: s, Action: semperv1.AskAction_ASK_ACTION_SKIP, Steps: []*semperv1.AskStepAnswer{step("", "tofu")}}},
	}
	for _, tt := range tests {
		if _, err := e.client.AnswerAsk(ctx, connect.NewRequest(tt.req)); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("%s: %v, want invalid argument", tt.name, err)
		}
	}
	if n := count(t, e, `SELECT COUNT(*) FROM outbox`); n != 0 {
		t.Errorf("outbox rows after refusals = %d, want 0", n)
	}
}

// answerBody is the one answer queued in the outbox.
func answerBody(t *testing.T, e *env) engine.AnswerBody {
	t.Helper()
	var raw string
	if err := e.db.Reader().QueryRow(`SELECT body FROM outbox WHERE kind = 'resolve_approval'`).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var b engine.AnswerBody
	if err := json.Unmarshal([]byte(raw), &b); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestChooseManyQueuesEveryStepAsSeen(t *testing.T) {
	e, ids := manyEnv(t, true)
	ctx := context.Background()
	if _, err := e.client.AnswerAsk(ctx, connect.NewRequest(choose(ids["s1"], nil, "", step("", "tofu", "chicken"), step(" roast potatoes ", "rice"), step("")))); err != nil {
		t.Fatal(err)
	}
	b := answerBody(t, e)
	want := []fact.StepAnswer{
		{Key: "Mains for\nthe week?", Options: []string{"chicken", "tofu"}, MultiSelect: true, Values: []string{"tofu", "chicken"}},
		{Key: "Sides", Options: []string{"rice", "greens"}, MultiSelect: true, AllowCustom: true, Values: []string{"rice"}, Text: "roast potatoes"},
		{Key: "Breakfast", Options: []string{"oats", "eggs"}},
	}
	if b.Action != provider.AnswerChoose || len(b.Values) != 0 || !reflect.DeepEqual(b.Steps, want) {
		t.Errorf("queued = %+v\nwant steps %+v", b, want)
	}
}

func TestChooseManyQueuesAMultiSelectAnswer(t *testing.T) {
	e, ids := manyEnv(t, true)
	if _, err := e.client.AnswerAsk(context.Background(), connect.NewRequest(choose(ids["m1"], []string{"docs", "site", "docs"}, " and the wiki "))); err != nil {
		t.Fatal(err)
	}
	b := answerBody(t, e)
	want := []fact.StepAnswer{{Options: []string{"site", "api", "docs"}, MultiSelect: true, AllowCustom: true, Values: []string{"docs", "site"}, Text: "and the wiki"}}
	if !reflect.DeepEqual(b.Steps, want) || !reflect.DeepEqual(b.Values, []string{"docs", "site"}) || b.Text != "and the wiki" {
		t.Errorf("queued = %+v", b)
	}
}

// An answered choice in steps shows each step's picks as labels.
func TestAnsweredStepsShowTheirPicks(t *testing.T) {
	e, _ := manyEnv(t, true)
	ctx := context.Background()
	if err := e.w.RecordPage(ctx, "testbot", "bot-a", provider.Page{Entries: []provider.RawEntry{
		askEntry("s1", 2, fact.Ask{Kind: fact.AskChoice, Title: "Weekend menu picks", Answer: "Chicken, Tofu", Steps: []fact.Step{
			{Prompt: "Mains", MultiSelect: true, Options: options("Chicken", "chicken", "Tofu", "tofu"), Answer: []string{"Chicken", "Tofu"}},
			{Prompt: "Sides", Options: options("Rice", "rice")}}}),
	}}); err != nil {
		t.Fatal(err)
	}
	snap, err := e.client.GetSnapshot(ctx, connect.NewRequest(&semperv1.GetSnapshotRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range snap.Msg.Interrupts {
		if in.GetAsk().GetEntryId() == "s1" {
			t.Errorf("an answered choice is still open: %v", in)
		}
	}
	run, err := e.client.ListRuns(ctx, connect.NewRequest(&semperv1.ListRunsRequest{BotKey: "testbot:bot-a"}))
	if err != nil || len(run.Msg.Runs) == 0 {
		t.Fatalf("runs = %v, %v", run, err)
	}
	got, err := e.client.GetRun(ctx, connect.NewRequest(&semperv1.GetRunRequest{RunId: run.Msg.Runs[0].Id}))
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range got.Msg.Messages {
		if a := m.GetAsk(); a.GetEntryId() == "s1" {
			if a.AnsweredValue != "Chicken, Tofu" || fmt.Sprint(a.Steps[0].Answered) != "[Chicken Tofu]" || len(a.Steps[1].Answered) != 0 {
				t.Errorf("answered steps = %q, %v", a.AnsweredValue, a.Steps)
			}
			return
		}
	}
	t.Error("no message for s1")
}
