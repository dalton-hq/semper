package daemon

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/askmodel"
)

// From a fresh start to a running bot (DECISIONS 395): Semper finds the Codex
// here by itself, one call turns it on, and a bot thinks with it. No Codex is
// left when the bot waits, and Codex itself is in no list.
func TestAFirstBotOnTheCodexThatIsHere(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	demo := newCodexDemo("ready", 0)
	own, done, err := semperBotsDemo(time.UTC, false, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(done)
	own.Models, own.Note = demo, CodexDemoNote
	r := start(t, shortDir(t), func(o *Options) { o.Providers, o.SemperBots, o.AskModels = nil, own, demo })
	client := apiClient(r, signIn(t, r))

	if got := ownBots(t, client); got.Model.Where != "" || got.Model.Available {
		t.Fatalf("before: %+v", got.Model)
	}
	found, err := client.FindInstalledAgents(ctx, connect.NewRequest(&semperv1.FindInstalledAgentsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if a := found.Msg.Agents; len(a) != 1 || a[0].Where != "codex" || a[0].State != semperv1.InstalledAgentState_INSTALLED_AGENT_STATE_READY || len(a[0].Models) != 0 {
		t.Fatalf("found %+v", a)
	}
	set, err := client.SetAskModel(ctx, connect.NewRequest(&semperv1.SetAskModelRequest{Where: "codex"}))
	if err != nil || set.Msg.Model.Model != "stand-in-1" || set.Msg.Model.Host != "OpenAI" {
		t.Fatalf("turned on: %+v, %v", set, err)
	}
	got := ownBots(t, client)
	if got.Model.Where != "codex" || got.Model.ModelName != "Codex (stand-in-1)" || len(got.Models) != 0 || got.DefaultModel != "" || got.WebAvailable {
		t.Errorf("what a new bot can be = %+v", got)
	}
	made, err := client.SaveSemperBot(ctx, connect.NewRequest(&semperv1.SaveSemperBotRequest{Bot: &semperv1.SemperBot{Name: "digest", Job: "Tell me what matters."}}))
	if err != nil {
		t.Fatal(err)
	}
	key := made.Msg.Bot.BotKey
	if _, err := client.SendPrompt(ctx, connect.NewRequest(&semperv1.SendPromptRequest{BotKey: key, Text: "What did I miss?", ClientRequestId: "r1"})); err != nil {
		t.Fatal(err)
	}
	ask := waitingAsk(t, client, key)
	waitStatus(t, "Codex to end while the bot waits", func() bool { return demo.codex.Running() == 0 })
	if _, err := client.AnswerAsk(ctx, connect.NewRequest(&semperv1.AnswerAskRequest{InterruptId: ask.Id, EntryHash: ask.Ask.EntryHash, Action: semperv1.AskAction_ASK_ACTION_CHOOSE,
		Values: []string{ask.Ask.Options[0].Value}, ClientRequestId: "a1"})); err != nil {
		t.Fatal(err)
	}
	lastWords(t, client, key, "Noted. I am a made-up model")
	waitStatus(t, "Codex to end with the run", func() bool { return demo.codex.Running() == 0 })
	mem, err := client.GetSemperBotMemory(ctx, connect.NewRequest(&semperv1.GetSemperBotMemoryRequest{BotId: made.Msg.Bot.Id}))
	if err != nil || !strings.HasPrefix(mem.Msg.Memory.Text, "They want my reports like this:") {
		t.Errorf("it remembers %+v, %v", mem, err)
	}
	if s := waitFor(t, client, "a snapshot", func(*semperv1.GetSnapshotResponse) bool { return true }); len(s.Bots) != 1 || len(s.Providers) != 1 || s.Bots[0].BotKey != key {
		t.Errorf("Semper lists %v on %v, want the bot alone", s.Bots, s.Providers)
	}
}

// The other ways the demo can find Codex say why, and what to do, and a
// question to Ask Semper goes to the one that is on.
func TestTheDemosCodexInItsStates(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for state, want := range map[string]string{"signed-out": "Run codex login", "missing": "does not find Codex", "old": "too old", "limit": "limits of your ChatGPT plan"} {
		d := newCodexDemo(state, 0)
		if got, err := d.Installed(ctx); err != nil || len(got) != 1 || !strings.Contains(got[0].Line, want) {
			t.Errorf("%s: %+v, %v", state, got, err)
		}
		if err := d.Set(ctx, askmodel.Setup{Where: askmodel.Codex}, ""); (err == nil) != (state == "limit") || d.Setup().On() != (err == nil) {
			t.Errorf("%s: turned on: %v", state, err)
		}
	}
	d := newCodexDemo("ready", 0)
	if err := d.Set(ctx, askmodel.Setup{Where: askmodel.Codex}, ""); err != nil {
		t.Fatal(err)
	}
	m, err := d.Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	chat := m.Start("Answer.", []askmodel.Tool{{Name: "search", Description: "Search.", Schema: json.RawMessage(`{"type":"object"}`)},
		{Name: "list_agents", Description: "Agents.", Schema: json.RawMessage(`{"type":"object"}`)}}, "Question: what about the launch?")
	defer askmodel.Close(ctx, chat)
	if turn, err := chat.Next(ctx, nil); err != nil || len(turn.Calls) != 2 || turn.Calls[1].Name != "search" {
		t.Errorf("Ask Semper's turn = %+v, %v", turn, err)
	}
	if got, err := d.Installed(ctx); err != nil || len(got[0].Models) != 2 {
		t.Errorf("once it is on it lists %+v, %v", got, err)
	}
	if err := d.Set(ctx, askmodel.Setup{}, ""); err != nil || d.Setup().On() {
		t.Errorf("turned off: %v, %+v", err, d.Setup())
	}
}
