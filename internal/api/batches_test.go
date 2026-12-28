package api

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/engine/enginetest"
	"github.com/dalton-hq/semper/internal/provider"
)

// sentEntry is the entry a provider records for a send, with the nonce it carried.
func sentEntry(id string, seq int64, at time.Time, text, nonce string) provider.RawEntry {
	return enginetest.Raw("bot-a", seq, at, map[string]any{"id": id, "role": "user", "text": text, "nonce": nonce})
}

func TestASendInABatchFollowsItsRun(t *testing.T) {
	e, _ := sendEnv(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := watch(t, e, ctx, uint64(e.hub.Head()))

	res, err := e.client.SendPrompt(ctx, connect.NewRequest(&semperv1.SendPromptRequest{BotKey: "testbot:bot-a", Text: "Check in",
		ClientRequestId: "req-1", BatchId: "b-1"}))
	if err != nil {
		t.Fatal(err)
	}
	nonce := res.Msg.Nonce
	if m := w.nextEvent(t); m.Type != engine.EvSendRequested || m.GetSend().GetBatchId() != "b-1" || m.GetSend().GetRunId() != "" {
		t.Fatalf("event = %v, want send.requested in batch b-1 with no run yet", m)
	}

	*e.clock = e.clock.Add(time.Minute)
	record(t, e, sentEntry("t1u", 1, *e.clock, "Check in", nonce))
	runID := engine.ID("run", "testbot", "bot-a", "nonce", nonce)
	var joined *semperv1.SendStatus
	for joined == nil {
		if m := w.nextEvent(t); m.Type == engine.EvSendJoined {
			joined = m.GetSend()
		}
	}
	if joined.RunId != runID || joined.ClientRequestId != "req-1" || joined.BatchId != "b-1" {
		t.Errorf("send.joined = %v, want run %s", joined, runID)
	}

	got, err := e.client.ListBatches(ctx, connect.NewRequest(&semperv1.ListBatchesRequest{BatchId: "b-1"}))
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Msg.Batches) != 1 {
		t.Fatalf("batches = %v", got.Msg.Batches)
	}
	b := got.Msg.Batches[0]
	if b.Id != "b-1" || b.Text != "Check in" || len(b.Sends) != 1 || b.Sends[0].RunId != runID || b.Sends[0].BotKey != "testbot:bot-a" ||
		b.Sends[0].ClientRequestId != "req-1" || b.At == nil {
		t.Errorf("batch = %v", b)
	}
	newest, err := e.client.ListBatches(ctx, connect.NewRequest(&semperv1.ListBatchesRequest{}))
	if err != nil || len(newest.Msg.Batches) != 1 || newest.Msg.Batches[0].Id != "b-1" {
		t.Errorf("newest batches = %v, %v", newest, err)
	}
	if none, err := e.client.ListBatches(ctx, connect.NewRequest(&semperv1.ListBatchesRequest{BatchId: "b-unknown"})); err != nil || len(none.Msg.Batches) != 0 {
		t.Errorf("unknown batch = %v, %v; want none", none, err)
	}
}

func TestABatchReachesAtMostTenAgents(t *testing.T) {
	e, _ := sendEnv(t, nil)
	ctx := context.Background()
	var bots []provider.Bot
	for i := 0; i < 11; i++ {
		id := fmt.Sprintf("a%d", i)
		bots = append(bots, provider.Bot{ID: id, Name: id, Raw: json.RawMessage(`{}`)})
	}
	if err := e.w.RecordRoster(ctx, "testbot", bots); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 11; i++ {
		_, err := e.client.SendPrompt(ctx, connect.NewRequest(&semperv1.SendPromptRequest{BotKey: fmt.Sprintf("testbot:a%d", i), Text: "hi",
			ClientRequestId: fmt.Sprintf("r%d", i), BatchId: "b-1"}))
		switch {
		case i < 10 && err != nil:
			t.Fatalf("send %d: %v", i, err)
		case i == 10 && (connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "Semper sends to at most 10 agents at once.")):
			t.Errorf("an 11th send = %v, want refused in words", err)
		}
	}
	if n := count(t, e, `SELECT COUNT(*) FROM outbox`); n != 10 {
		t.Errorf("outbox rows = %d, want 10", n)
	}
}

func TestBatchRequestsAreChecked(t *testing.T) {
	e, _ := sendEnv(t, nil)
	ctx := context.Background()
	_, err := e.client.SendPrompt(ctx, connect.NewRequest(&semperv1.SendPromptRequest{BotKey: "testbot:bot-a", Text: "hi", BatchId: strings.Repeat("b", 201)}))
	if connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("a long batch id = %v", err)
	}
	for _, limit := range []int32{-1, 101} {
		if _, err := e.client.ListBatches(ctx, connect.NewRequest(&semperv1.ListBatchesRequest{Limit: limit})); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("limit %d = %v", limit, err)
		}
	}
}
