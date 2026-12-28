package daemon

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
)

// TestAMessageToHermesAndClaudeFindsBothRuns: a message to several agents on
// official APIs lands, and the page for it learns each run it landed in, so
// it stops saying "Sent. Waiting for its answer." (DECISIONS 184).
func TestAMessageToHermesAndClaudeFindsBothRuns(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h, hm, err := NewHermesMock(ctx, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(hm.Close)
	c, cm, err := NewClaudeMock(ctx, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cm.Close)
	hm.ReplyAfter, cm.ReplyAfter = 100*time.Millisecond, 100*time.Millisecond
	r := start(t, shortDir(t), func(o *Options) {
		o.Providers = []ProviderSpec{{Provider: h, CredentialSource: "mock", Address: hm.URL()}, {Provider: c, CredentialSource: "mock"}}
	})
	client := apiClient(r, signIn(t, r))
	const hermesBot, claudeBot = "hermes:hermes-agent", "claude:agent_01demosupport"
	waitFor(t, client, "both agents", func(s *semperv1.GetSnapshotResponse) bool {
		return hasBot(s, hermesBot) && hasBot(s, claudeBot) && providerOK(s, "hermes") && providerOK(s, "claude")
	})

	for i, key := range []string{hermesBot, claudeBot} {
		if _, err := client.SendPrompt(ctx, connect.NewRequest(&semperv1.SendPromptRequest{BotKey: key, Text: "How is the release going?",
			ClientRequestId: "req-" + string(rune('a'+i)), BatchId: "b-1"})); err != nil {
			t.Fatal(err)
		}
	}
	deadline := time.Now().Add(15 * time.Second)
	for {
		res, err := client.ListBatches(ctx, connect.NewRequest(&semperv1.ListBatchesRequest{BatchId: "b-1"}))
		if err != nil {
			t.Fatal(err)
		}
		joined := 0
		var sends []*semperv1.SendStatus
		if len(res.Msg.Batches) == 1 {
			sends = res.Msg.Batches[0].Sends
			for _, s := range sends {
				if s.RunId != "" {
					joined++
				}
			}
		}
		if len(sends) == 2 && joined == 2 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("sends = %v, want both in a run", sends)
		}
		time.Sleep(100 * time.Millisecond)
	}
}
