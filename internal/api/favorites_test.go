package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider"
)

// favoriteEnv is groupEnv with the writer as the favorite recorder.
func favoriteEnv(t *testing.T) *env {
	t.Helper()
	var e *env
	e = groupEnvWith(t, func(o *ServiceOptions) {
		o.Favorites = FavoriteRecorderFunc(func(ctx context.Context, c engine.CommandInput) (engine.FavoriteRow, error) {
			return e.w.RecordFavorite(ctx, c)
		})
	}, &e)
	return e
}

func setFavorite(t *testing.T, e *env, req *semperv1.SetFavoriteRequest) *semperv1.Favorite {
	t.Helper()
	res, err := e.client.SetFavorite(context.Background(), connect.NewRequest(req))
	if err != nil {
		t.Fatalf("set favorite %v: %v", req, err)
	}
	return res.Msg.Favorite
}

func favoriteKeys(fs []*semperv1.Favorite) []string {
	out := []string{}
	for _, f := range fs {
		if f.BotKey != "" {
			out = append(out, f.BotKey)
		} else {
			out = append(out, "group:"+f.GroupId)
		}
	}
	return out
}

func TestAFavoriteIsStarredAndUnstarred(t *testing.T) {
	e := favoriteEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := watch(t, e, ctx, uint64(e.hub.Head()))

	f := setFavorite(t, e, &semperv1.SetFavoriteRequest{BotKey: "testbot:research", Starred: true})
	if f.BotKey != "testbot:research" || f.GroupId != "" || !f.Starred || f.StarredAt == nil {
		t.Fatalf("favorite = %v", f)
	}
	if m := w.nextEvent(t); m.Type != engine.EvFavoriteStarred || m.GetFavorite().GetBotKey() != "testbot:research" || !m.GetFavorite().GetStarred() {
		t.Errorf("event = %v, want favorite.starred with the favorite", m)
	}
	// Starring it again keeps its place and records nothing.
	again := setFavorite(t, e, &semperv1.SetFavoriteRequest{BotKey: "testbot:research", Starred: true})
	if !again.Starred || !again.StarredAt.AsTime().Equal(f.StarredAt.AsTime()) {
		t.Errorf("again = %v, want the same star", again)
	}
	g := save(t, e, &semperv1.SaveGroupRequest{Name: "Launch team", MemberBotKeys: []string{"testbot:blog"}})
	w.nextEvent(t) // group.saved
	setFavorite(t, e, &semperv1.SetFavoriteRequest{GroupId: g.Id, Starred: true})
	if m := w.nextEvent(t); m.Type != engine.EvFavoriteStarred || m.GetFavorite().GetGroupId() != g.Id {
		t.Errorf("event = %v, want favorite.starred for the group", m)
	}
	setFavorite(t, e, &semperv1.SetFavoriteRequest{BotKey: "hermes:builder", Starred: true})
	w.nextEvent(t)
	if got := favoriteKeys(snapshot(t, e).Favorites); strings.Join(got, ",") != "testbot:research,group:"+g.Id+",hermes:builder" {
		t.Errorf("snapshot favorites = %v, want the order starred", got)
	}
	if got := count(t, e, `SELECT COUNT(*) FROM outbox`); got != 0 {
		t.Errorf("outbox rows = %d: a star sends nothing", got)
	}
	if got := count(t, e, `SELECT COUNT(*) FROM inputs WHERE kind = 'command' AND json_extract(CAST(payload AS TEXT), '$.command.kind') = 'favorite'`); got != 3 {
		t.Errorf("favorite inputs = %d, want 3: the second star records nothing", got)
	}

	off := setFavorite(t, e, &semperv1.SetFavoriteRequest{BotKey: "testbot:research"})
	if off.Starred || off.BotKey != "testbot:research" {
		t.Fatalf("unstar = %v", off)
	}
	if m := w.nextEvent(t); m.Type != engine.EvFavoriteUnstarred || m.GetFavorite().GetStarred() {
		t.Errorf("event = %v, want favorite.unstarred, not starred", m)
	}
	if got := favoriteKeys(snapshot(t, e).Favorites); strings.Join(got, ",") != "group:"+g.Id+",hermes:builder" {
		t.Errorf("snapshot favorites after unstar = %v", got)
	}
}

func TestSetFavoriteChecksWhatThePersonGave(t *testing.T) {
	e := favoriteEnv(t)
	ctx := context.Background()
	old := save(t, e, &semperv1.SaveGroupRequest{Name: "Old team", MemberBotKeys: []string{"testbot:blog"}})
	if _, err := e.client.ArchiveGroup(ctx, connect.NewRequest(&semperv1.ArchiveGroupRequest{GroupId: old.Id, Archived: true})); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name string
		req  *semperv1.SetFavoriteRequest
		code connect.Code
		want string
	}{
		{"nothing", &semperv1.SetFavoriteRequest{Starred: true}, connect.CodeInvalidArgument, "Say which agent or group to star."},
		{"both", &semperv1.SetFavoriteRequest{BotKey: "testbot:blog", GroupId: old.Id, Starred: true}, connect.CodeInvalidArgument, "Star one agent or one group at a time."},
		{"not a bot key", &semperv1.SetFavoriteRequest{BotKey: "blog", Starred: true}, connect.CodeNotFound, "Semper does not know the agent blog."},
		{"unknown agent", &semperv1.SetFavoriteRequest{BotKey: "testbot:nobody", Starred: true}, connect.CodeNotFound, "Semper does not know the agent testbot:nobody."},
		{"gone agent", &semperv1.SetFavoriteRequest{BotKey: "testbot:oldie", Starred: true}, connect.CodeFailedPrecondition,
			"oldie was removed from testbot, so it cannot be starred."},
		{"unknown group", &semperv1.SetFavoriteRequest{GroupId: "grp_none", Starred: true}, connect.CodeNotFound, "There is no such group."},
		{"archived group", &semperv1.SetFavoriteRequest{GroupId: old.Id, Starred: true}, connect.CodeFailedPrecondition, "Old team is archived. Restore it to star it."},
	} {
		_, err := e.client.SetFavorite(ctx, connect.NewRequest(tt.req))
		if connect.CodeOf(err) != tt.code || err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s = %v, want %v %q", tt.name, err, tt.code, tt.want)
		}
	}
	if got := count(t, e, `SELECT COUNT(*) FROM inputs WHERE kind = 'command' AND json_extract(CAST(payload AS TEXT), '$.command.kind') = 'favorite'`); got != 0 {
		t.Errorf("favorite inputs = %d: a refusal records nothing", got)
	}
	// Unstarring a gone agent needs nothing from it.
	if f := setFavorite(t, e, &semperv1.SetFavoriteRequest{BotKey: "testbot:oldie"}); f.Starred {
		t.Errorf("unstar a gone agent = %v", f)
	}
}

// TestAStarStaysInTheSnapshotWhenItsAgentLeaves: the app leaves it out of
// Favorites and shows it again when the agent comes back (DECISIONS 114).
func TestAStarStaysInTheSnapshotWhenItsAgentLeaves(t *testing.T) {
	e := favoriteEnv(t)
	ctx := context.Background()
	setFavorite(t, e, &semperv1.SetFavoriteRequest{BotKey: "hermes:builder", Starred: true})
	g := save(t, e, &semperv1.SaveGroupRequest{Name: "Launch team", MemberBotKeys: []string{"testbot:blog"}})
	setFavorite(t, e, &semperv1.SetFavoriteRequest{GroupId: g.Id, Starred: true})
	if err := e.w.RecordRoster(ctx, "hermes", []provider.Bot{{ID: "other", Name: "other", Raw: json.RawMessage(`{}`)}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.client.ArchiveGroup(ctx, connect.NewRequest(&semperv1.ArchiveGroupRequest{GroupId: g.Id, Archived: true})); err != nil {
		t.Fatal(err)
	}
	s := snapshot(t, e)
	if got := favoriteKeys(s.Favorites); strings.Join(got, ",") != "hermes:builder,group:"+g.Id {
		t.Errorf("favorites = %v, want both stars kept", got)
	}
	for _, b := range s.Bots {
		if b.BotKey == "hermes:builder" && !b.Gone {
			t.Error("builder should be gone")
		}
	}
}

func TestSetFavoriteWithoutARecorder(t *testing.T) {
	e := groupEnv(t)
	_, err := e.client.SetFavorite(context.Background(), connect.NewRequest(&semperv1.SetFavoriteRequest{BotKey: "testbot:blog", Starred: true}))
	if connect.CodeOf(err) != connect.CodeUnimplemented || !strings.Contains(err.Error(), "Favorites cannot be changed in this Semper.") {
		t.Errorf("err = %v", err)
	}
}
