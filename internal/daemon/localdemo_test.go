package daemon

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
)

// The demo has a script of the person's own among its bots, with its nights
// behind it, and a real Semper starts with none.
func TestTheDemoHasAScriptOfYourOwn(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	opt := BotsDemo(ctx, nil)
	opt.Listening = nil
	r := start(t, shortDir(t), func(o *Options) { o.Demo, o.Official = true, opt })
	client := apiClient(r, signIn(t, r))
	snap := waitFor(t, client, "the backup", func(s *semperv1.GetSnapshotResponse) bool { return hasBot(s, "local:backup") })
	for _, in := range snap.Interrupts {
		if in.BotKey == "local:backup" {
			t.Errorf("a backup that worked needs nobody: %v", in.Title)
		}
	}
	runs, err := client.ListRuns(ctx, connect.NewRequest(&semperv1.ListRunsRequest{BotKey: "local:backup"}))
	if err != nil || len(runs.Msg.Runs) != 6 {
		t.Fatalf("its nights = %v, %v", runs, err)
	}
	for i, run := range runs.Msg.Runs {
		if run.State != semperv1.RunState_RUN_STATE_SUCCEEDED || run.OpenedAt.AsTime().After(time.Now().Add(-50*time.Minute)) {
			t.Errorf("night %d = %v at %v", i, run.State, run.OpenedAt.AsTime())
		}
	}
	real, err := newMine(t).client.GetSnapshot(ctx, connect.NewRequest(&semperv1.GetSnapshotRequest{}))
	if err != nil || hasBot(real.Msg, "local:backup") {
		t.Errorf("a real Semper has the demo's backup, %v", err)
	}
}
