package daemon

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/suggest"
)

// --scenario bots, the README's demo (DECISIONS 405): you answer a Grok Bot
// agent, it goes on with the work and suggests a task for Hermes, you send
// that with one click, and Hermes does it.
func TestTheBotsDemoHandsWorkFromGrokBotToHermes(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h, hm, err := NewHermesBotsMock(ctx, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	defer hm.Close()
	opt := BotsDemo(ctx, nil)
	ports := make(chan int, 1)
	opt.Listening = func(port int, _ string) { ports <- port }
	r := start(t, shortDir(t), func(o *Options) {
		o.Demo, o.Official = true, opt
		o.Providers = append(o.Providers, ProviderSpec{Provider: h, CredentialSource: "mock", Address: hm.URL()})
	})
	client := apiClient(r, signIn(t, r))

	asks := map[string]*semperv1.Interrupt{}
	snap := waitFor(t, client, "planner's and travel's questions, and both Hermes agents", func(s *semperv1.GetSnapshotResponse) bool {
		have := map[string]bool{}
		for _, b := range s.Bots {
			have[b.BotKey] = true
		}
		for _, in := range s.Interrupts {
			if in.Ask != nil {
				asks[in.BotKey] = in
			}
		}
		return have["hermes:hermes-agent"] && have["hermes:mailroom"] && asks["grokbot-official:planner"] != nil && asks["grokbot-official:travel"] != nil
	})
	// Hermes's history is read after its agents are, so it can come a moment later.
	for _, b := range snap.Bots {
		waitFor(t, client, "a night behind "+b.BotKey, func(*semperv1.GetSnapshotResponse) bool {
			runs, err := client.ListRuns(ctx, connect.NewRequest(&semperv1.ListRunsRequest{BotKey: b.BotKey}))
			if err != nil {
				t.Fatal(err)
			}
			return len(runs.Msg.Runs) > 0
		})
	}

	if asks["grokbot-official:studio"] != nil {
		t.Error("studio asks after a while, not at the start")
	}

	port := <-ports
	for _, a := range opt.demoAgents {
		go a.play(ctx, port, slog.Default(), time.Second)
	}
	ask := asks["grokbot-official:travel"]
	if _, err := client.AnswerAsk(ctx, connect.NewRequest(&semperv1.AnswerAskRequest{InterruptId: ask.Id, EntryHash: ask.Ask.EntryHash,
		Action: semperv1.AskAction_ASK_ACTION_CHOOSE, Values: []string{"08:10, direct"}, ClientRequestId: "answer"})); err != nil {
		t.Fatal(err)
	}
	var task *semperv1.Suggestion
	waitFor(t, client, "travel's task for Hermes", func(s *semperv1.GetSnapshotResponse) bool {
		for _, x := range s.Suggestions {
			if x.ForAgent == "Hermes" {
				task = x
			}
		}
		return task != nil
	})
	if task.BotKey != "grokbot-official:travel" || task.State != semperv1.SuggestionState_SUGGESTION_STATE_OPEN {
		t.Fatalf("the task = %v, want travel's, open: nothing reaches Hermes before you send it", task)
	}
	text := suggest.StartText(task.Title, task.Why) + "\n\nFrom travel in Grok Bot."
	if _, err := client.SendPrompt(ctx, connect.NewRequest(&semperv1.SendPromptRequest{BotKey: "hermes:hermes-agent", Text: text, SuggestionId: task.Id, ClientRequestId: "hand",
		Handoffs: []*semperv1.Handoff{{BotKey: task.BotKey, RunId: task.RunId, EntryId: task.EntryId, Kind: semperv1.HandoffKind_HANDOFF_KIND_MESSAGE}}})); err != nil {
		t.Fatal(err)
	}
	waitFor(t, client, "Hermes's report on it, and travel's on your answer", func(s *semperv1.GetSnapshotResponse) bool {
		said := func(key, words string) bool {
			runs, err := client.ListRuns(ctx, connect.NewRequest(&semperv1.ListRunsRequest{BotKey: key}))
			if err != nil {
				t.Fatal(err)
			}
			for _, run := range runs.Msg.Runs {
				if strings.Contains(run.Summary, words) {
					return true
				}
			}
			return false
		}
		return said("hermes:hermes-agent", "Blocked Monday from 06:30 to 13:00") && said("grokbot-official:travel", "Holding the 08:10, direct until 18:00 today.")
	})
}
