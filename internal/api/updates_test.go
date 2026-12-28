package api

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider"
)

// updatesEnv is groupEnv (where oldie left Testbot) with the writer keeping
// the seen mark, and Testbot saying its version.
func updatesEnv(t *testing.T) *env {
	t.Helper()
	var e *env
	e = groupEnvWith(t, func(o *ServiceOptions) {
		o.Updates = UpdatesRecorderFunc(func(ctx context.Context, through int64) (engine.UpdatesSeenRow, error) {
			return e.w.RecordUpdatesSeen(ctx, through)
		})
		for i := range o.Providers {
			o.Providers[i].Versioned = o.Providers[i].ID == "testbot"
		}
	}, &e)
	return e
}

func listUpdates(t *testing.T, e *env, req *semperv1.ListUpdatesRequest) *semperv1.ListUpdatesResponse {
	t.Helper()
	res, err := e.client.ListUpdates(context.Background(), connect.NewRequest(req))
	if err != nil {
		t.Fatalf("list updates %v: %v", req, err)
	}
	return res.Msg
}

func updateWords(us []*semperv1.Update) []string {
	out := []string{}
	for _, u := range us {
		out = append(out, u.BotKey+" "+u.Kind.String()+" "+u.From+">"+u.To)
	}
	return out
}

// TestUpdatesAreListedAndSeen: newest first, an agent's or a tool's own, the
// first version left out; the seen mark moves forward only and the snapshot
// counts what is after it; the status carries the tool's version.
func TestUpdatesAreListedAndSeen(t *testing.T) {
	e := updatesEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	raw := json.RawMessage(`{}`)
	if err := e.w.RecordVersion(ctx, "testbot", "1.1.0"); err != nil {
		t.Fatal(err)
	}
	w := watch(t, e, ctx, uint64(e.hub.Head()))
	*e.clock = e.clock.Add(time.Hour)
	if err := e.w.RecordRoster(ctx, "testbot", []provider.Bot{
		{ID: "blog", Name: "writer", Raw: raw}, {ID: "research", Name: "research", Raw: raw}, {ID: "quiet", Name: "quiet", Hidden: true, Raw: raw},
		{ID: "team", Name: "team", IsGroup: true, MemberIDs: []string{"blog", "research"}, Raw: raw}, {ID: "test-only", Name: "test-only", Raw: raw},
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.w.RecordVersion(ctx, "testbot", "1.2.0"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{engine.EvBotChanged, engine.EvUpdateRecorded} {
		m := w.nextEvent(t)
		for m.Type != want {
			m = w.nextEvent(t)
		}
		if want == engine.EvUpdateRecorded && (m.GetUpdate().GetKind() != semperv1.UpdateKind_UPDATE_KIND_RENAMED || m.GetUpdate().GetBotKey() != "testbot:blog" || m.GetUpdate().GetSeen()) {
			t.Errorf("event = %v, want blog's rename, unseen", m)
		}
	}

	all := listUpdates(t, e, &semperv1.ListUpdatesRequest{})
	want := []string{
		" UPDATE_KIND_VERSION 1.1.0>1.2.0",
		"testbot:blog UPDATE_KIND_RENAMED blog>writer",
		"testbot:team UPDATE_KIND_MEMBERS >",
		"testbot:oldie UPDATE_KIND_GONE oldie>",
	}
	if got := updateWords(all.Updates); !reflect.DeepEqual(got, want) {
		t.Fatalf("updates = %v, want %v", got, want)
	}
	if u := all.Updates[2]; !reflect.DeepEqual(u.AddedBotKeys, []string{"testbot:research"}) || len(u.RemovedBotKeys) != 0 {
		t.Errorf("members update = %v", u)
	}
	if u := all.Updates[0]; u.Provider != "testbot" || u.At == nil || u.Seq == 0 || u.Seen {
		t.Errorf("version update = %v", u)
	}
	if got := updateWords(listUpdates(t, e, &semperv1.ListUpdatesRequest{BotKey: "testbot:blog"}).Updates); len(got) != 1 || got[0] != want[1] {
		t.Errorf("blog's updates = %v", got)
	}
	if got := updateWords(listUpdates(t, e, &semperv1.ListUpdatesRequest{Provider: "testbot", ToolsOnly: true}).Updates); len(got) != 1 || got[0] != want[0] {
		t.Errorf("Testbot's own updates = %v", got)
	}
	if got := listUpdates(t, e, &semperv1.ListUpdatesRequest{BeforeSeq: all.Updates[1].Seq}).Updates; len(got) != 1 || got[0].Kind != semperv1.UpdateKind_UPDATE_KIND_GONE {
		t.Errorf("the next page = %v", updateWords(got))
	}
	if _, err := e.client.ListUpdates(ctx, connect.NewRequest(&semperv1.ListUpdatesRequest{BotKey: "blog"})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("a bad agent key: %v", err)
	}

	unseen := func() uint32 {
		t.Helper()
		snap, err := e.client.GetSnapshot(ctx, connect.NewRequest(&semperv1.GetSnapshotRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		return snap.Msg.UnseenUpdates
	}
	if n := unseen(); n != 4 {
		t.Errorf("unseen = %d, want 4", n)
	}
	mark := func(through uint64) uint64 {
		t.Helper()
		res, err := e.client.MarkUpdatesSeen(ctx, connect.NewRequest(&semperv1.MarkUpdatesSeenRequest{ThroughSeq: through}))
		if err != nil {
			t.Fatal(err)
		}
		return res.Msg.SeenThroughSeq
	}
	if got := mark(all.Updates[1].Seq); got != all.Updates[1].Seq || unseen() != 1 {
		t.Errorf("marked through %d: mark %d, unseen %d", all.Updates[1].Seq, got, unseen())
	}
	if got := mark(1); got != all.Updates[1].Seq {
		t.Errorf("a mark going back moved it to %d", got)
	}
	if list := listUpdates(t, e, &semperv1.ListUpdatesRequest{}); list.Updates[0].Seen || !list.Updates[1].Seen || list.SeenThroughSeq != all.Updates[1].Seq {
		t.Errorf("seen flags: %v, mark %d", list.Updates, list.SeenThroughSeq)
	}
	if got := mark(1 << 62); got != all.Updates[0].Seq || unseen() != 0 {
		t.Errorf("a mark past the newest = %d, want %d; unseen %d", got, all.Updates[0].Seq, unseen())
	}

	st, err := e.client.GetProviderStatus(ctx, connect.NewRequest(&semperv1.GetProviderStatusRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range st.Msg.Providers {
		switch p.Provider {
		case "testbot":
			if p.Version != "1.2.0" || p.PreviousVersion != "1.1.0" || p.VersionSince == nil || !p.SaysVersion {
				t.Errorf("grokbot status = %v", p)
			}
		case "hermes":
			if p.Version != "" || p.SaysVersion {
				t.Errorf("hermes status = %v", p)
			}
		}
	}
}

func TestMarkUpdatesSeenNeedsARecorder(t *testing.T) {
	e := newEnv(t, time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC), nil)
	_, err := e.client.MarkUpdatesSeen(context.Background(), connect.NewRequest(&semperv1.MarkUpdatesSeenRequest{ThroughSeq: 3}))
	if connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Errorf("err = %v, want unimplemented", err)
	}
}
