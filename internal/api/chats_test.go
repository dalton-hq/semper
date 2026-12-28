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
	"github.com/dalton-hq/semper/internal/provider/connector"
)

var chatsT0 = time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)

// chatsEnv is an agent on Claude Duet with calls recorded a minute apart.
func chatsEnv(t *testing.T, calls ...map[string]any) (*env, *engine.CommandInput) {
	t.Helper()
	sent := &engine.CommandInput{}
	var e *env
	e = newEnv(t, chatsT0.Add(time.Hour), func(o *ServiceOptions) {
		o.Providers = append(o.Providers, ProviderInfo{ID: connector.DuetID, CredentialSource: "keychain"})
		o.Sender = SenderFunc(func(ctx context.Context, p provider.ID, botID string, c engine.CommandInput) (engine.OutboxRow, error) {
			*sent = c
			return e.w.RecordSend(ctx, p, botID, c)
		})
	})
	for i, c := range calls {
		*e.clock = chatsT0.Add(time.Duration(i) * time.Minute)
		c["v"], c["agent"], c["at_ms"] = 1, "blog", e.clock.UnixMilli()
		raw, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		page := provider.Page{Entries: []provider.RawEntry{{Provider: connector.DuetID, BotID: "blog", EntryID: c["id"].(string), JSON: raw}}}
		if err := e.w.RecordPage(context.Background(), connector.DuetID, "blog", page); err != nil {
			t.Fatal(err)
		}
	}
	return e, sent
}

func twoChats(t *testing.T) (*env, *engine.CommandInput) {
	return chatsEnv(t,
		map[string]any{"kind": "checkin", "id": "c1", "chat": "aaaa", "chat_title": "Launch plan", "run_title": "Launch plan", "asked": "Write the plan."},
		map[string]any{"kind": "checkin", "id": "c2", "chat": "bbbb", "chat_title": "Daily post", "job": true, "run_title": "Monday"},
		map[string]any{"kind": "report", "id": "r1", "chat": "aaaa", "status": "done", "summary": "Plan written.", "details": "Three parts."},
		map[string]any{"kind": "report", "id": "r2", "status": "done", "summary": "From nowhere."},
	)
}

func TestTheSnapshotHasEachAgentsChats(t *testing.T) {
	e, _ := twoChats(t)
	res, err := e.client.GetSnapshot(context.Background(), connect.NewRequest(&semperv1.GetSnapshotRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	got := res.Msg.Chats
	if len(got) != 2 || got[0].Id != "aaaa" || got[1].Id != "bbbb" {
		t.Fatalf("chats = %v, want the plan first: it was heard from last", got)
	}
	a, b := got[0], got[1]
	if a.BotKey != "claude-duet:blog" || a.Title != "Launch plan" || a.Kind != semperv1.ChatKind_CHAT_KIND_CHAT || !a.Writable || a.RunCount != 1 {
		t.Errorf("the plan = %v", a)
	}
	if a.LastRun.GetState() != semperv1.RunState_RUN_STATE_SUCCEEDED || a.LastRun.GetSummary() != "Plan written." || a.LastRun.GetChatId() != "aaaa" {
		t.Errorf("its last run = %v", a.LastRun)
	}
	if b.Kind != semperv1.ChatKind_CHAT_KIND_JOB || b.LastRun.GetState() != semperv1.RunState_RUN_STATE_RUNNING {
		t.Errorf("the job = %v", b)
	}
}

func TestListRunsOfOneChat(t *testing.T) {
	e, _ := twoChats(t)
	ctx := context.Background()
	list := func(chat *string) (ids []string) {
		res, err := e.client.ListRuns(ctx, connect.NewRequest(&semperv1.ListRunsRequest{BotKey: "claude-duet:blog", ChatId: chat}))
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range res.Msg.Runs {
			ids = append(ids, r.ChatId+"/"+r.Summary)
		}
		return ids
	}
	plan, none := "aaaa", ""
	if got := strings.Join(list(&plan), ","); got != "aaaa/Plan written." {
		t.Errorf("the plan's runs = %s", got)
	}
	if got := strings.Join(list(&none), ","); got != "/From nowhere." {
		t.Errorf("runs in no chat = %s", got)
	}
	if got := list(nil); len(got) != 3 {
		t.Errorf("every run = %v", got)
	}
}

func TestTheCheckInSaysWhatWasAsked(t *testing.T) {
	e, _ := twoChats(t)
	ctx, plan := context.Background(), "aaaa"
	runs, err := e.client.ListRuns(ctx, connect.NewRequest(&semperv1.ListRunsRequest{BotKey: "claude-duet:blog", ChatId: &plan}))
	if err != nil {
		t.Fatal(err)
	}
	run, err := e.client.GetRun(ctx, connect.NewRequest(&semperv1.GetRunRequest{RunId: runs.Msg.Runs[0].Id}))
	if err != nil {
		t.Fatal(err)
	}
	msgs := run.Msg.Messages
	if len(msgs) != 2 || msgs[0].Asked != "Write the plan." || msgs[1].Text != "Plan written.\n\nThree parts." || msgs[1].Asked != "" {
		t.Errorf("messages = %v", msgs)
	}
}

func TestListChatsPages(t *testing.T) {
	e, _ := twoChats(t)
	ctx := context.Background()
	first, err := e.client.ListChats(ctx, connect.NewRequest(&semperv1.ListChatsRequest{BotKey: "claude-duet:blog", Limit: 1}))
	if err != nil {
		t.Fatal(err)
	}
	if m := first.Msg; len(m.Chats) != 1 || m.Chats[0].Id != "aaaa" || m.NextBeforeChatId != "aaaa" || !m.Other {
		t.Fatalf("first page = %v", m)
	}
	rest, err := e.client.ListChats(ctx, connect.NewRequest(&semperv1.ListChatsRequest{BotKey: "claude-duet:blog", Limit: 1, BeforeChatId: "aaaa"}))
	if err != nil {
		t.Fatal(err)
	}
	if m := rest.Msg; len(m.Chats) != 1 || m.Chats[0].Id != "bbbb" || m.NextBeforeChatId != "" {
		t.Errorf("last page = %v", m)
	}
	for want, r := range map[connect.Code]*semperv1.ListChatsRequest{
		connect.CodeInvalidArgument: {BotKey: "claude-duet:blog", Limit: 201},
		connect.CodeNotFound:        {BotKey: "claude-duet:blog", BeforeChatId: "zzzz"},
	} {
		if _, err := e.client.ListChats(ctx, connect.NewRequest(r)); connect.CodeOf(err) != want {
			t.Errorf("%v = %v, want %v", r, err, want)
		}
	}
}

func TestSendToAChat(t *testing.T) {
	e, sent := twoChats(t)
	ctx := context.Background()
	send := func(id, chat string) error {
		_, err := e.client.SendPrompt(ctx, connect.NewRequest(&semperv1.SendPromptRequest{BotKey: "claude-duet:blog", Text: "Shorter.", ClientRequestId: id, ChatId: chat}))
		return err
	}
	if err := send("r1", "aaaa"); err != nil || sent.ChatID != "aaaa" {
		t.Errorf("send to a chat = %v, %+v", err, sent)
	}
	if err := send("r2", ""); err != nil || sent.ChatID != "" {
		t.Errorf("send to the agent = %v, %+v", err, sent)
	}
	if err := send("r3", "zzzz"); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("send to a chat that is not there = %v", err)
	}
	if _, err := e.db.Writer().Exec(`UPDATE chats SET writable = 0 WHERE chat_id = 'bbbb'`); err != nil {
		t.Fatal(err)
	}
	if err := send("r4", "bbbb"); connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "cannot write in this chat") {
		t.Errorf("send to a chat Semper cannot write in = %v", err)
	}
}

// The app hears of a chat as it changes, its newest run with it.
func TestAChatEventCarriesItsRun(t *testing.T) {
	e, _ := twoChats(t)
	row, _, err := engine.ChatByID(context.Background(), e.db.Reader(), connector.DuetID, "blog", "aaaa")
	if err != nil {
		t.Fatal(err)
	}
	got := e.svc.toEvent(context.Background(), engine.Event{Seq: 9, Type: engine.EvChatUpdated, Chat: &row}).GetChat()
	if got.GetTitle() != "Launch plan" || got.GetLastRun().GetSummary() != "Plan written." || got.GetRunCount() != 1 {
		t.Errorf("chat event = %v", got)
	}
}

// What needs you and what a search finds say which chat they are in, so the
// app opens that one.
func TestItemsAndHitsNameTheirChat(t *testing.T) {
	e, _ := chatsEnv(t,
		map[string]any{"kind": "checkin", "id": "c1", "chat": "aaaa", "chat_title": "Launch plan"},
		map[string]any{"kind": "ask", "id": "q1", "chat": "aaaa", "question": "Publish the walrus post?"},
		map[string]any{"kind": "ask", "id": "q2", "question": "Another walrus?"},
	)
	ctx := context.Background()
	snap, err := e.client.GetSnapshot(ctx, connect.NewRequest(&semperv1.GetSnapshotRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, in := range snap.Msg.Interrupts {
		got[in.Ask.GetEntryId()] = in.ChatId
	}
	if len(got) != 2 || got["q1"] != "aaaa" || got["q2"] != "" {
		t.Errorf("items' chats = %v", got)
	}
	hits, err := e.client.SearchThread(ctx, connect.NewRequest(&semperv1.SearchThreadRequest{BotKey: "claude-duet:blog", Query: "walrus"}))
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]string{}
	for _, h := range hits.Msg.Hits {
		if h.EntryId != "" {
			found[h.EntryId] = h.ChatId
		}
	}
	if found["q1"] != "aaaa" || found["q2"] != "" || len(found) != 2 {
		t.Errorf("hits' chats = %v", found)
	}
}
