package daemon

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
)

// TestDemoSeedMakesTheSemperSide: the demo's seed makes a deadline, a saved
// group with one agent on each of three platforms, and a star, through the
// API, once the agents are read. It sends no message.
func TestDemoSeedMakesTheSemperSide(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	opt := makersDemo(ctx, nil)
	opt.Listening = nil
	r, mock := startOn(t, shortDir(t), func(o *Options) {
		o.Demo, o.Official, o.Seed = true, opt, DemoSeed(time.Now, time.UTC)
	})
	client := apiClient(r, signIn(t, r))
	var snap *semperv1.GetSnapshotResponse
	eventually(t, "the seed's star", func() bool {
		res, err := client.GetSnapshot(ctx, connect.NewRequest(&semperv1.GetSnapshotRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		snap = res.Msg
		return len(snap.Favorites) == 1
	})
	if key := snap.Favorites[0].BotKey; key != "meta-muse:studio" {
		t.Errorf("starred %s, want studio", key)
	}

	duties, err := client.ListDuties(ctx, connect.NewRequest(&semperv1.ListDutiesRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if len(duties.Msg.Duties) != 1 || duties.Msg.Duties[0].Id != DemoDutyID || duties.Msg.Duties[0].BotKey != supportBot || len(duties.Msg.Duties[0].NextDue) == 0 {
		t.Fatalf("duties = %v, want support's deadline", duties.Msg.Duties)
	}
	if next := duties.Msg.Duties[0].NextDue[0].AsTime(); next.Before(time.Now()) || next.After(time.Now().Add(3*time.Minute)) {
		t.Errorf("first due %v, want within 3 minutes, so the demo misses it while you watch", next)
	}

	groups, err := client.ListGroups(ctx, connect.NewRequest(&semperv1.ListGroupsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if len(groups.Msg.Groups) != 1 || groups.Msg.Groups[0].Name != DemoGroupName || len(groups.Msg.Groups[0].Members) != 3 {
		t.Errorf("groups = %v, want Launch team of 3", groups.Msg.Groups)
	}
	bs, err := client.ListBatches(ctx, connect.NewRequest(&semperv1.ListBatchesRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if len(bs.Msg.Batches) != 0 || len(mock.Messages) != 0 {
		t.Errorf("batches %v, messages %v; want nothing sent", bs.Msg.Batches, mock.Messages)
	}
}
