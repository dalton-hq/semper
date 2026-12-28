package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
)

const favoritesGolden = "../../testdata/golden/engine/favorites.json"

func star(kind, ref string, starred bool) CommandInput {
	return CommandInput{Kind: CommandFavorite, Favorite: &FavoriteCommand{Kind: kind, Ref: ref, Starred: starred}}
}

func (s *sim) favorite(kind, ref string) FavoriteRow {
	s.t.Helper()
	f, ok := s.m.Favorite(kind, ref)
	if !ok {
		s.t.Fatalf("no favorite %s %s", kind, ref)
	}
	return f
}

func favoriteKeys(fs []FavoriteRow) []string {
	out := []string{}
	for _, f := range fs {
		if f.Starred {
			out = append(out, f.Kind+":"+f.Ref)
		}
	}
	return out
}

// TestAFavoriteIsStarredAndUnstarredByCommands: each command changes one row,
// a command that changes nothing makes no event, and a star again goes last.
func TestAFavoriteIsStarredAndUnstarredByCommands(t *testing.T) {
	for _, tt := range []struct {
		name   string
		before []CommandInput
		c      CommandInput
		event  string // "" for none
		want   bool   // starred after
	}{
		{"star an agent", nil, star(FavoriteAgent, "testbot:b1", true), EvFavoriteStarred, true},
		{"star a group", nil, star(FavoriteGroup, "grp_1", true), EvFavoriteStarred, true},
		{"star it again", []CommandInput{star(FavoriteAgent, "testbot:b1", true)}, star(FavoriteAgent, "testbot:b1", true), "", true},
		{"unstar", []CommandInput{star(FavoriteAgent, "testbot:b1", true)}, star(FavoriteAgent, "testbot:b1", false), EvFavoriteUnstarred, false},
		{"unstar it again", []CommandInput{star(FavoriteAgent, "testbot:b1", true), star(FavoriteAgent, "testbot:b1", false)},
			star(FavoriteAgent, "testbot:b1", false), "", false},
		{"unstar what was never starred", nil, star(FavoriteAgent, "testbot:b1", false), "", false},
		{"star after unstar", []CommandInput{star(FavoriteAgent, "testbot:b1", true), star(FavoriteAgent, "testbot:b1", false)},
			star(FavoriteAgent, "testbot:b1", true), EvFavoriteStarred, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newSim(t)
			for i, c := range tt.before {
				s.command(t0.Add(time.Duration(i)*time.Minute), c)
			}
			at := t0.Add(time.Hour)
			evs := s.command(at, tt.c)
			if tt.event == "" {
				if len(evs) != 0 {
					t.Fatalf("events = %v, want none", types(evs))
				}
			} else if len(evs) != 1 || evs[0].Type != tt.event || evs[0].Favorite == nil {
				t.Fatalf("events = %v, want %s with its row", types(evs), tt.event)
			}
			f, ok := s.m.Favorite(tt.c.Favorite.Kind, tt.c.Favorite.Ref)
			if f.Starred != tt.want || (tt.want && !ok) {
				t.Errorf("favorite = %+v (%v), want starred %v", f, ok, tt.want)
			}
			if tt.event == EvFavoriteStarred && (!f.StarredAt.Equal(at) || !f.UpdatedAt.Equal(at)) {
				t.Errorf("starred at %v, updated %v, want %v", f.StarredAt, f.UpdatedAt, at)
			}
		})
	}
}

// TestAFavoriteCommandWithoutATargetChangesNothing: the reducer keeps only
// what names an agent or a group, so a stricter API never drops a star on replay.
func TestAFavoriteCommandWithoutATargetChangesNothing(t *testing.T) {
	s := newSim(t)
	for _, c := range []CommandInput{
		{Kind: CommandFavorite},
		star("", "testbot:b1", true),
		star(FavoriteAgent, "", true),
		star("run", "run_1", true),
	} {
		if evs := s.command(t0, c); len(evs) != 0 {
			t.Errorf("%+v made %v", c.Favorite, types(evs))
		}
	}
	if fs := s.m.Favorites(); len(fs) != 0 {
		t.Errorf("favorites = %+v, want none", fs)
	}
}

// TestFavoritesKeepTheOrderStarred: oldest star first, by the input that
// starred it, so two stars at the same time keep the order they came in.
func TestFavoritesKeepTheOrderStarred(t *testing.T) {
	s := newSim(t)
	s.command(t0, star(FavoriteAgent, "testbot:b2", true))
	s.command(t0, star(FavoriteGroup, "grp_1", true))
	s.command(t0.Add(time.Minute), star(FavoriteAgent, "testbot:b1", true))
	s.command(t0.Add(2*time.Minute), star(FavoriteAgent, "testbot:b2", false))
	s.command(t0.Add(3*time.Minute), star(FavoriteAgent, "testbot:b2", true))
	fs := s.m.Favorites()
	SortFavorites(fs)
	got := favoriteKeys(fs)
	want := []string{"group:grp_1", "agent:testbot:b1", "agent:testbot:b2"}
	if len(got) != len(want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("order = %v, want %v", got, want)
		}
	}
}

// TestAStarOutlivesItsAgentAndGroup: an agent leaving its provider or a group
// archived does not touch the star, so it shows again when they come back.
func TestAStarOutlivesItsAgentAndGroup(t *testing.T) {
	s := newSim(t)
	s.feed(Input{At: t0, Kind: InputRoster, Roster: []provider.Bot{{ID: bot, Name: "blog"}, {ID: "b2", Name: "research"}}})
	s.command(t0, saveGroup("grp_1", "Launch team", "testbot:b2"))
	s.command(t0.Add(time.Minute), star(FavoriteAgent, "testbot:"+bot, true))
	s.command(t0.Add(time.Minute), star(FavoriteGroup, "grp_1", true))

	evs := s.feed(Input{At: t0.Add(time.Hour), Kind: InputRoster, Roster: []provider.Bot{{ID: "b2", Name: "research"}}})
	evs = append(evs, s.command(t0.Add(time.Hour), CommandInput{Kind: CommandGroupArchive, Group: &GroupCommand{ID: "grp_1", Archived: true}})...)
	for _, e := range evs {
		if e.Favorite != nil {
			t.Errorf("%s touched a favorite", e.Type)
		}
	}
	if !s.favorite(FavoriteAgent, "testbot:"+bot).Starred || !s.favorite(FavoriteGroup, "grp_1").Starred {
		t.Error("a star was lost when its agent left or its group was archived")
	}
}

// TestTheWriterChecksFavorites: a star needs an agent Semper knows that is
// still at its provider, or a group that is not archived; an unstar needs
// neither; a command that changes nothing records nothing.
func TestTheWriterChecksFavorites(t *testing.T) {
	w, st, _ := newWriter(t, func() time.Time { return t0 })
	ctx := context.Background()
	if err := w.RecordRoster(ctx, "testbot", []provider.Bot{{ID: "b1", Name: "blog"}, {ID: "b2", Name: "research"}}); err != nil {
		t.Fatal(err)
	}
	if err := w.RecordRoster(ctx, "testbot", []provider.Bot{{ID: "b1", Name: "blog"}}); err != nil { // b2 leaves
		t.Fatal(err)
	}
	for _, c := range []CommandInput{saveGroup("grp_1", "Launch team", "testbot:b1"), saveGroup("grp_old", "Old team", "testbot:b1")} {
		if _, err := w.RecordGroup(ctx, c, ""); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.RecordGroup(ctx, CommandInput{Kind: CommandGroupArchive, Group: &GroupCommand{ID: "grp_old", Archived: true}}, ""); err != nil {
		t.Fatal(err)
	}
	inputs := func() int {
		n := 0
		for _, in := range st.Inputs() {
			if in.Kind == InputCommand && in.Command.Kind == CommandFavorite {
				n++
			}
		}
		return n
	}

	f, err := w.RecordFavorite(ctx, star(FavoriteAgent, "testbot:b1", true))
	if err != nil || !f.Starred || f.Ref != "testbot:b1" || !f.StarredAt.Equal(t0) {
		t.Fatalf("star = %+v, %v", f, err)
	}
	if again, err := w.RecordFavorite(ctx, star(FavoriteAgent, "testbot:b1", true)); err != nil || !again.Starred || again.StarredSeq != f.StarredSeq {
		t.Errorf("star it again = %+v, %v; want the same star", again, err)
	}
	if _, err := w.RecordFavorite(ctx, star(FavoriteGroup, "grp_1", true)); err != nil {
		t.Errorf("star a group = %v", err)
	}
	for _, tt := range []struct {
		name string
		c    CommandInput
		want error
	}{
		{"unknown agent", star(FavoriteAgent, "testbot:nobody", true), ErrNotFound},
		{"not a bot key", star(FavoriteAgent, "blog", true), ErrNotFound},
		{"agent gone", star(FavoriteAgent, "testbot:b2", true), ErrFavoriteUnavailable},
		{"unknown group", star(FavoriteGroup, "grp_none", true), ErrNotFound},
		{"archived group", star(FavoriteGroup, "grp_old", true), ErrFavoriteUnavailable},
		{"no kind", star("", "testbot:b1", true), ErrNotFound},
	} {
		if _, err := w.RecordFavorite(ctx, tt.c); !errors.Is(err, tt.want) {
			t.Errorf("%s = %v, want %v", tt.name, err, tt.want)
		}
	}
	if n := inputs(); n != 2 {
		t.Errorf("favorite inputs = %d, want 2: refusals and repeats record nothing", n)
	}
	// Unstarring needs no agent or group: a gone agent's star can go.
	if f, err := w.RecordFavorite(ctx, star(FavoriteAgent, "testbot:b1", false)); err != nil || f.Starred {
		t.Errorf("unstar = %+v, %v", f, err)
	}
	if f, err := w.RecordFavorite(ctx, star(FavoriteAgent, "testbot:b2", false)); err != nil || f.Starred || f.Ref != "testbot:b2" {
		t.Errorf("unstar what was never starred = %+v, %v; want not starred, nothing recorded", f, err)
	}
	if n := inputs(); n != 3 {
		t.Errorf("favorite inputs = %d, want 3", n)
	}
	if _, err := w.RecordFavorite(ctx, CommandInput{Kind: CommandSend}); err == nil {
		t.Error("a send through RecordFavorite was accepted")
	}
}

// TestFavoritesOnSQLiteReplayToTheSameRows: favorites are rebuilt byte for
// byte from the inputs, in the same order.
func TestFavoritesOnSQLiteReplayToTheSameRows(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	ctx := context.Background()
	*now = t0
	raw := json.RawMessage(`{}`)
	if err := w.RecordRoster(ctx, "testbot", []provider.Bot{{ID: "blog", Name: "blog", Raw: raw}, {ID: "research", Name: "research", Raw: raw}}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.RecordGroup(ctx, saveGroup("grp_1", "Launch team", "testbot:blog"), ""); err != nil {
		t.Fatal(err)
	}
	for i, c := range []CommandInput{
		star(FavoriteAgent, "testbot:research", true),
		star(FavoriteGroup, "grp_1", true),
		star(FavoriteAgent, "testbot:blog", true),
		star(FavoriteAgent, "testbot:research", false),
	} {
		*now = t0.Add(time.Duration(i+1) * time.Minute)
		if _, err := w.RecordFavorite(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	fs, err := StarredFavorites(ctx, db.Reader())
	if err != nil {
		t.Fatal(err)
	}
	if got := favoriteKeys(fs); len(got) != 2 || got[0] != "group:grp_1" || got[1] != "agent:testbot:blog" {
		t.Errorf("starred = %v, want the group then blog", got)
	}
	if f, ok, err := FavoriteOf(ctx, db.Reader(), FavoriteAgent, "testbot:research"); err != nil || !ok || f.Starred {
		t.Errorf("research = %+v, %v, %v; want its row, not starred", f, ok, err)
	}
	before := dumpSQL(t, db)
	if err := w.Replay(ctx); err != nil {
		t.Fatal(err)
	}
	if after := dumpSQL(t, db); !bytes.Equal(before, after) {
		t.Error("replay changed the projections")
		diffLines(t, string(before), string(after))
	}
	if !bytes.Contains(before, []byte(`"favorites"`)) {
		t.Error("the dump leaves out favorites")
	}
}

// TestGoldenFavorites: a scripted morning of stars through the reducer,
// compared with testdata/golden/engine/favorites.json. Run with -update after
// an intended change and read the diff.
func TestGoldenFavorites(t *testing.T) {
	s := newSim(t)
	s.feed(Input{At: t0, Kind: InputRoster, Roster: []provider.Bot{{ID: bot, Name: "blog"}, {ID: "b2", Name: "research"}, {ID: "b3", Name: "social"}}})
	s.command(t0, saveGroup("grp_1", "Launch team", "testbot:b2", "testbot:b3"))
	s.command(t0.Add(time.Minute), star(FavoriteAgent, "testbot:b2", true))
	s.command(t0.Add(2*time.Minute), star(FavoriteGroup, "grp_1", true))
	s.command(t0.Add(3*time.Minute), star(FavoriteAgent, "testbot:"+bot, true))
	// research leaves its provider: its star stays.
	s.feed(Input{At: t0.Add(time.Hour), Kind: InputRoster, Roster: []provider.Bot{{ID: bot, Name: "blog"}, {ID: "b3", Name: "social"}}})
	// blog is unstarred, then starred again: it goes last.
	s.command(t0.Add(2*time.Hour), star(FavoriteAgent, "testbot:"+bot, false))
	s.command(t0.Add(3*time.Hour), star(FavoriteAgent, "testbot:"+bot, true))
	// social is unstarred without ever being starred: nothing changes.
	s.command(t0.Add(4*time.Hour), star(FavoriteAgent, "testbot:b3", false))

	got, err := s.m.Dump()
	if err != nil {
		t.Fatal(err)
	}
	if *update {
		if err := os.MkdirAll(filepath.Dir(favoritesGolden), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(favoritesGolden, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(favoritesGolden)
	if err != nil {
		t.Fatalf("read golden (run with -update to create it): %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("projections differ from %s; run with -update and read the diff", favoritesGolden)
		diffLines(t, string(want), string(got))
	}
}
