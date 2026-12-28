package daemon

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/suggest"
)

func suggestedBy(s *semperv1.GetSnapshotResponse, botKey string, source semperv1.SuggestionSource) []string {
	var out []string
	for _, x := range s.Suggestions {
		if x.BotKey == botKey && x.Source == source && x.State == semperv1.SuggestionState_SUGGESTION_STATE_OPEN {
			out = append(out, x.Title)
		}
	}
	return out
}

// TestTheDemoSuggestsTasks: the mock demo has scout's suggestions, sent
// through semper_suggest, and an agent asked from Semper answers with lines
// Semper reads (DECISIONS 260).
func TestTheDemoSuggestsTasks(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	opt := OfficialDemo(ctx, nil)
	ports := make(chan int, 1)
	inner := opt.Listening
	opt.Listening = func(port int, key string) { ports <- port; _ = inner }
	r := start(t, shortDir(t), func(o *Options) { o.Official = opt })
	port := <-ports
	go runScout(ctx, port, DemoOfficialKey, nil, 20*time.Millisecond)
	client := apiClient(r, signIn(t, r))
	waitFor(t, client, "scout's suggestions and Claude's agents", func(s *semperv1.GetSnapshotResponse) bool {
		return hasBot(s, supportBot) &&
			len(suggestedBy(s, "grokbot-official:scout", semperv1.SuggestionSource_SUGGESTION_SOURCE_TOOL)) == 2
	})

	if _, err := client.SetViewing(ctx, connect.NewRequest(&semperv1.SetViewingRequest{BotKeys: []string{supportBot}})); err != nil {
		t.Fatal(err)
	}
	if _, err := client.SendPrompt(ctx, connect.NewRequest(&semperv1.SendPromptRequest{BotKey: supportBot,
		Text: suggest.Prompt(false), Suggest: true, ClientRequestId: "suggest-1"})); err != nil {
		t.Fatal(err)
	}
	waitFor(t, client, "support's suggestions read from its reply", func(s *semperv1.GetSnapshotResponse) bool {
		return len(suggestedBy(s, supportBot, semperv1.SuggestionSource_SUGGESTION_SOURCE_REPLY)) == 2
	})
}

// askOf is an agent's newest Suggest tasks in the snapshot.
func askOf(s *semperv1.GetSnapshotResponse, botKey string) *semperv1.SuggestAsk {
	for _, a := range s.SuggestAsks {
		if a.BotKey == botKey {
			return a
		}
	}
	return nil
}

// TestSuggestedTasksOnHermesOnTheMock: the Hermes demo has two suggestions
// asked for on Telegram, and Suggest tasks from Semper goes through Semper's
// own conversation and is read from Hermes's reply.
func TestSuggestedTasksOnHermesOnTheMock(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h, hm, err := NewHermesMock(ctx, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(hm.Close)
	hm.ReplyAfter = 200 * time.Millisecond
	r := start(t, shortDir(t), func(o *Options) {
		o.Providers = append(o.Providers, ProviderSpec{Provider: h, CredentialSource: "mock", Address: hm.URL()})
	})
	client := apiClient(r, signIn(t, r))
	const agent = "hermes:hermes-agent"
	waitFor(t, client, "the suggestions asked for on Telegram", func(s *semperv1.GetSnapshotResponse) bool {
		return len(suggestedBy(s, agent, semperv1.SuggestionSource_SUGGESTION_SOURCE_REPLY)) == 2
	})
	if _, err := client.SendPrompt(ctx, connect.NewRequest(&semperv1.SendPromptRequest{BotKey: agent,
		Text: suggest.Prompt(false), Suggest: true, ClientRequestId: "hs1"})); err != nil {
		t.Fatal(err)
	}
	snap := waitFor(t, client, "Hermes's answer read", func(s *semperv1.GetSnapshotResponse) bool {
		a := askOf(s, agent)
		return a != nil && a.State == semperv1.SuggestAskState_SUGGEST_ASK_STATE_READ && a.RunId != "" &&
			len(suggestedBy(s, agent, semperv1.SuggestionSource_SUGGESTION_SOURCE_REPLY)) == 4
	})
	if a := askOf(snap, agent); a.Found != 2 {
		t.Errorf("ask = %v, want 2 found", a)
	}
}
