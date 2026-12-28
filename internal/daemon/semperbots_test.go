package daemon

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/gen/semper/v1/semperv1connect"
)

// startWithBots is a daemon whose only agents are the bots Semper runs
// itself, with the made-up model and tracker.
func startWithBots(t *testing.T, withBot bool) semperv1connect.SemperServiceClient {
	t.Helper()
	own, done, err := semperBotsDemo(time.UTC, withBot, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(done)
	r := start(t, shortDir(t), func(o *Options) { o.Providers, o.SemperBots = nil, own })
	return apiClient(r, signIn(t, r))
}

// TestTheDemosOwnBotHasOneLook: an agent's mark comes from its key, so a new
// id each start would now and then give the demo's bot another agent's mark.
func TestTheDemosOwnBotHasOneLook(t *testing.T) {
	t.Parallel()
	for range 2 {
		if got := ownBots(t, startWithBots(t, true)); len(got.Bots) != 1 || got.Bots[0].Id != demoOwnBotID {
			t.Fatalf("the demo's bots = %v, want one with the id %s", got.Bots, demoOwnBotID)
		}
	}
}

// TestTheLabsOwnBotGetsTheNextStartsTracker: a lab keeps its home, and its
// made-up tracker has a new address each time.
func TestTheLabsOwnBotGetsTheNextStartsTracker(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := shortDir(t)
	first, done, err := semperBotsDemo(time.UTC, true, 0)
	if err != nil {
		t.Fatal(err)
	}
	r := start(t, dir, func(o *Options) { o.Providers, o.SemperBots = nil, first })
	before := ownBots(t, apiClient(r, signIn(t, r)))
	r.cancel()
	ended := <-r.errc
	r.errc <- ended // start's own cleanup waits for it too
	if ended != nil {
		t.Fatal(ended)
	}
	done()

	second, done, err := semperBotsDemo(time.UTC, true, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(done)
	r = start(t, dir, func(o *Options) { o.Providers, o.SemperBots = nil, second })
	client := apiClient(r, signIn(t, r))
	got := ownBots(t, client)
	if len(got.Bots) != 1 || len(got.Connectors) != 1 || got.Connectors[0].Id == before.Connectors[0].Id || !slices.Equal(got.Bots[0].ConnectorIds, []string{got.Connectors[0].Id}) {
		t.Fatalf("after a second start: bots %v, connectors %v", got.Bots, got.Connectors)
	}
	if _, err := client.SetBotConnector(ctx, connect.NewRequest(&semperv1.SetBotConnectorRequest{ConnectorId: got.Connectors[0].Id, Check: true})); err != nil {
		t.Errorf("the new tracker does not answer: %v", err)
	}
}

func ownBots(t *testing.T, client semperv1connect.SemperServiceClient) *semperv1.ListSemperBotsResponse {
	t.Helper()
	res, err := client.ListSemperBots(context.Background(), connect.NewRequest(&semperv1.ListSemperBotsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	return res.Msg
}

// waitingAsk is the open ask of a bot, once there is one.
func waitingAsk(t *testing.T, client semperv1connect.SemperServiceClient, key string) *semperv1.Interrupt {
	t.Helper()
	var ask *semperv1.Interrupt
	waitFor(t, client, "the bot to ask", func(s *semperv1.GetSnapshotResponse) bool {
		for _, in := range s.Interrupts {
			if in.BotKey == key && in.State == semperv1.InterruptState_INTERRUPT_STATE_OPEN {
				ask = in
			}
		}
		return ask != nil
	})
	return ask
}

// lastWords are what a bot said last in its chats, once want is in it.
func lastWords(t *testing.T, client semperv1connect.SemperServiceClient, key, want string) []*semperv1.Message {
	t.Helper()
	var out []*semperv1.Message
	waitStatus(t, "the bot to say "+want, func() bool {
		runs, err := client.ListRuns(context.Background(), connect.NewRequest(&semperv1.ListRunsRequest{BotKey: key}))
		if err != nil {
			t.Fatal(err)
		}
		out = nil
		for _, run := range slices.Backward(runs.Msg.Runs) {
			res, err := client.GetRun(context.Background(), connect.NewRequest(&semperv1.GetRunRequest{RunId: run.Id}))
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, res.Msg.Messages...)
		}
		return slices.ContainsFunc(out, func(m *semperv1.Message) bool {
			return m.Role == semperv1.MessageRole_MESSAGE_ROLE_BOT && strings.Contains(m.Text, want)
		})
	})
	return out
}

// A bot the person makes in Semper, with no other platform (DECISIONS 339):
// nothing of Semper's own is listed before it, then it is an agent like any
// other, that hears a message, asks in the Inbox and goes on with the answer.
func TestAPersonMakesABotAndTalksToIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	client := startWithBots(t, false)
	if s := waitFor(t, client, "a snapshot", func(*semperv1.GetSnapshotResponse) bool { return true }); len(s.Providers) != 0 || len(s.Bots) != 0 {
		t.Fatalf("before the first bot: %v, %v", s.Providers, s.Bots)
	}
	got := ownBots(t, client)
	if len(got.Bots) != 0 || len(got.Connectors) != 1 || got.Connectors[0].Name != DemoTracker || got.Connectors[0].State != semperv1.BotConnectorState_BOT_CONNECTOR_STATE_READY ||
		len(got.Models) != 3 || got.DefaultModel != got.Models[0].Id || !got.WebAvailable || !got.Model.Available || got.Model.WhyNot != demoBotsNote {
		t.Fatalf("what a new bot can be = %+v", got)
	}
	made, err := client.SaveSemperBot(ctx, connect.NewRequest(&semperv1.SaveSemperBotRequest{Bot: &semperv1.SemperBot{Name: "digest", Job: "Tell me what matters."}}))
	if err != nil {
		t.Fatal(err)
	}
	b := made.Msg.Bot
	if b.BotKey != "semper:"+b.Id || b.Model != got.DefaultModel || b.DailyTokens != got.DefaultDailyTokens || b.Version != "1" {
		t.Errorf("made = %+v", b)
	}
	// It takes a message at once: nothing to wait for.
	if _, err := client.SendPrompt(ctx, connect.NewRequest(&semperv1.SendPromptRequest{BotKey: b.BotKey, Text: "What did I miss?", ClientRequestId: "r1"})); err != nil {
		t.Fatal(err)
	}
	ask := waitingAsk(t, client, b.BotKey)
	if ask.Title != "How long should my reports be?" || ask.Ask == nil || len(ask.Ask.Options) != 3 || ask.ChatId == "" {
		t.Fatalf("the question = %+v", ask)
	}
	if _, err := client.AnswerAsk(ctx, connect.NewRequest(&semperv1.AnswerAskRequest{InterruptId: ask.Id, EntryHash: ask.Ask.EntryHash, Action: semperv1.AskAction_ASK_ACTION_CHOOSE,
		Values: []string{ask.Ask.Options[0].Value}, ClientRequestId: "a1"})); err != nil {
		t.Fatal(err)
	}
	thread := lastWords(t, client, b.BotKey, "made-up model")
	if m := thread[0]; m.Role != semperv1.MessageRole_MESSAGE_ROLE_USER || m.Text != "What did I miss?" {
		t.Errorf("the chat starts with %+v", m)
	}
	waitFor(t, client, "the question to close", func(s *semperv1.GetSnapshotResponse) bool {
		return !slices.ContainsFunc(s.Interrupts, func(in *semperv1.Interrupt) bool {
			return in.Id == ask.Id && in.State == semperv1.InterruptState_INTERRUPT_STATE_OPEN
		})
	})
	chats, err := client.ListChats(ctx, connect.NewRequest(&semperv1.ListChatsRequest{BotKey: b.BotKey}))
	if err != nil || len(chats.Msg.Chats) != 1 || chats.Msg.Chats[0].Id != ask.ChatId || chats.Msg.Chats[0].Title != "What did I miss?" {
		t.Errorf("its chats = %+v, %v", chats, err)
	}

	// A file goes with a message as it does for any agent, and stays in the chat.
	up, err := client.UploadAttachment(ctx, connect.NewRequest(&semperv1.UploadAttachmentRequest{Name: "plan.md", Data: []byte("# Plan")}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.SendPrompt(ctx, connect.NewRequest(&semperv1.SendPromptRequest{BotKey: b.BotKey, ChatId: ask.ChatId, ClientRequestId: "r2", Attachments: []*semperv1.Attachment{up.Msg.Attachment}})); err != nil {
		t.Fatal(err)
	}
	thread = lastWords(t, client, b.BotKey, "I got plan.md.")
	if !slices.ContainsFunc(thread, func(m *semperv1.Message) bool {
		return m.Role == semperv1.MessageRole_MESSAGE_ROLE_USER && len(m.Attachments) == 1 && m.Attachments[0].Name == "plan.md" && m.Attachments[0].Kept
	}) {
		t.Errorf("the chat does not show the file: %+v", thread)
	}

	// What it wrote down is there for the person, who can change it and clear it.
	mem, err := client.GetSemperBotMemory(ctx, connect.NewRequest(&semperv1.GetSemperBotMemoryRequest{BotId: b.Id}))
	if err != nil {
		t.Fatal(err)
	}
	m := mem.Msg.Memory
	if !strings.HasPrefix(m.Text, "They want my reports like this:") || m.Version != "1" || m.MaxChars != 2000 || len(m.Changes) != 1 || m.Changes[0].ByPerson || len(m.Changes[0].Added) != 1 || m.Changes[0].At == nil {
		t.Errorf("it remembers %+v", m)
	}
	set := func(text, base string, clear bool) (*semperv1.SemperBotMemory, error) {
		res, err := client.SetSemperBotMemory(ctx, connect.NewRequest(&semperv1.SetSemperBotMemoryRequest{BotId: b.Id, Text: text, BaseVersion: base, Clear: clear}))
		if err != nil {
			return nil, err
		}
		return res.Msg.Memory, nil
	}
	if m, err := set("Short reports.\nMara owns exports.", "1", false); err != nil || m.Text != "Short reports.\nMara owns exports." || !m.Changes[0].ByPerson || !strings.HasPrefix(m.Changes[0].Before, "They want") {
		t.Errorf("after an edit: %+v, %v", m, err)
	}
	if _, err := set("Mine.", "1", false); connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "changed while you were writing") {
		t.Errorf("an edit from an old version = %v", err)
	}
	if m, err := set("", "", true); err != nil || m.Text != "" || len(m.Changes) != 1 || m.Changes[0].Before != "" {
		t.Errorf("after clearing: %+v, %v", m, err)
	}

	// A change from an older version is refused, and an archived bot leaves the list.
	b.Name = "daily digest"
	if _, err := client.SaveSemperBot(ctx, connect.NewRequest(&semperv1.SaveSemperBotRequest{Bot: b, BaseVersion: "1"})); err != nil {
		t.Fatal(err)
	}
	if _, err := client.SaveSemperBot(ctx, connect.NewRequest(&semperv1.SaveSemperBotRequest{Bot: b, BaseVersion: "1"})); connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "changed since") {
		t.Errorf("an old version = %v", err)
	}
	waitFor(t, client, "the new name", func(s *semperv1.GetSnapshotResponse) bool {
		return slices.ContainsFunc(s.Bots, func(x *semperv1.Bot) bool { return x.BotKey == b.BotKey && x.Name == "daily digest" })
	})
	waitFor(t, client, "the provider", func(s *semperv1.GetSnapshotResponse) bool { return hasBot(s, b.BotKey) && providerOK(s, "semper") })
	if _, err := client.ArchiveSemperBot(ctx, connect.NewRequest(&semperv1.ArchiveSemperBotRequest{BotId: b.Id, Archived: true})); err != nil {
		t.Fatal(err)
	}
	if got := ownBots(t, client); len(got.Bots) != 1 || !got.Bots[0].Archived {
		t.Errorf("after archiving = %+v", got.Bots)
	}
}

// The demo's own bot reads the tracker by itself and waits before it closes
// an issue: approved, that exact call runs, once.
func TestTheDemosOwnBotWaitsForAYes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	client := startWithBots(t, true)
	b := ownBots(t, client).Bots[0]
	if b.Name != DemoOwnBot || b.NextRunAt == nil {
		t.Fatalf("the demo's bot = %+v", b)
	}
	ask := waitingAsk(t, client, b.BotKey)
	if !strings.Contains(ask.Title, DemoTracker) || ask.Ask == nil || !slices.Contains(ask.Ask.Actions, semperv1.AskAction_ASK_ACTION_APPROVE) {
		t.Fatalf("the approval = %+v", ask)
	}
	shown := ""
	for _, d := range ask.Details {
		shown += d.String()
	}
	if !strings.Contains(shown, demoIssue) {
		t.Errorf("the approval does not show the input: %s", shown)
	}
	if _, err := client.AnswerAsk(ctx, connect.NewRequest(&semperv1.AnswerAskRequest{InterruptId: ask.Id, EntryHash: ask.Ask.EntryHash, Action: semperv1.AskAction_ASK_ACTION_APPROVE, ClientRequestId: "a1"})); err != nil {
		t.Fatal(err)
	}
	lastWords(t, client, b.BotKey, "I closed "+demoIssue)
	waitStatus(t, "its run to end", func() bool {
		res, err := client.ListRuns(ctx, connect.NewRequest(&semperv1.ListRunsRequest{BotKey: b.BotKey}))
		if err != nil {
			t.Fatal(err)
		}
		return slices.ContainsFunc(res.Msg.Runs, func(r *semperv1.Run) bool {
			return r.ClosedAt != nil && r.Usage != nil && r.StartedBy.GetKind() == "routine" && r.Summary == "I closed "+demoIssue+"." &&
				r.State == semperv1.RunState_RUN_STATE_SUCCEEDED && r.Source == semperv1.RunSource_RUN_SOURCE_RECEIPT && r.StartedBy.Name == "Regular work"
		})
	})
	// Run now again: the issue is closed, so there is nothing to ask.
	if _, err := client.ActOnRoutine(ctx, connect.NewRequest(&semperv1.ActOnRoutineRequest{BotKey: b.BotKey, RoutineId: "schedule", Action: semperv1.RoutineAction_ROUTINE_ACTION_RUN_NOW, ClientRequestId: "n1"})); err != nil {
		t.Fatal(err)
	}
	lastWords(t, client, b.BotKey, "Nothing new since my last report")
}

func TestConnectorsAreAddedChangedAndRemoved(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	client := startWithBots(t, false)
	c := ownBots(t, client).Connectors[0]
	reads := map[string]bool{}
	for _, tool := range c.Tools {
		reads[tool.Name] = tool.Reads
	}
	if len(reads) != 4 || !reads["list_issues"] || reads["close_issue"] {
		t.Fatalf("tools = %+v", c.Tools)
	}
	all, name := true, "Issues"
	set, err := client.SetBotConnector(ctx, connect.NewRequest(&semperv1.SetBotConnectorRequest{ConnectorId: c.Id, Name: &name, AskAll: &all, Check: true}))
	if err != nil || set.Msg.Connector.Name != "Issues" || !set.Msg.Connector.AskAll || set.Msg.Connector.State != semperv1.BotConnectorState_BOT_CONNECTOR_STATE_READY {
		t.Fatalf("changed = %+v, %v", set, err)
	}
	if _, err := client.AddBotConnector(ctx, connect.NewRequest(&semperv1.AddBotConnectorRequest{Name: "Bad", Url: "http://example.com/mcp"})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("an open address elsewhere = %v", err)
	}
	if _, err := client.RemoveBotConnector(ctx, connect.NewRequest(&semperv1.RemoveBotConnectorRequest{ConnectorId: c.Id})); err != nil {
		t.Fatal(err)
	}
	if _, err := client.RemoveBotConnector(ctx, connect.NewRequest(&semperv1.RemoveBotConnectorRequest{ConnectorId: c.Id})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("removed twice = %v", err)
	}
	if got := ownBots(t, client); len(got.Connectors) != 0 {
		t.Errorf("left = %+v", got.Connectors)
	}
}

func TestASemperWithNoneOfItsOwnBotsSaysSo(t *testing.T) {
	t.Parallel()
	r := start(t, shortDir(t), nil)
	if _, err := apiClient(r, signIn(t, r)).ListSemperBots(context.Background(), connect.NewRequest(&semperv1.ListSemperBotsRequest{})); connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Errorf("list = %v", err)
	}
}
