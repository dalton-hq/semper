package engine

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"
)

func saveGroup(id, name string, members ...string) CommandInput {
	return CommandInput{Kind: CommandGroupSave, Group: &GroupCommand{ID: id, Name: name, Members: members}}
}

func (s *sim) group(id string) GroupRow {
	s.t.Helper()
	g, ok := s.m.Group(id)
	if !ok {
		s.t.Fatalf("no group %s", id)
	}
	return g
}

func TestAGroupIsSavedEditedArchivedAndRestoredByCommands(t *testing.T) {
	s := newSim(t)
	c := saveGroup("grp_1", "Launch team", "testbot:blog", "testbot:research")
	c.Group.Note = "You are working on the v2 launch."
	evs := s.feed(Input{At: t0, Kind: InputCommand, Command: &c})
	if len(evs) != 1 || evs[0].Type != EvGroupSaved {
		t.Fatalf("events = %v, want group.saved", types(evs))
	}
	g := s.group("grp_1")
	if g.Name != "Launch team" || len(g.Members) != 2 || g.Members[1] != "testbot:research" || g.Note == "" ||
		!g.CreatedAt.Equal(t0) || !g.UpdatedAt.Equal(t0) || g.Version == "" || g.Archived || g.LastUsedAt != nil {
		t.Errorf("group = %+v", g)
	}

	edit := saveGroup("grp_1", "Launch crew", "testbot:blog")
	s.feed(Input{At: t0.Add(time.Hour), Kind: InputCommand, Command: &edit})
	e := s.group("grp_1")
	if e.Name != "Launch crew" || len(e.Members) != 1 || !e.CreatedAt.Equal(t0) || !e.UpdatedAt.Equal(t0.Add(time.Hour)) || e.Version == g.Version {
		t.Errorf("edited = %+v, want a new name, members and version, the first created_at", e)
	}

	arch := CommandInput{Kind: CommandGroupArchive, Group: &GroupCommand{ID: "grp_1", Archived: true}}
	if evs := s.feed(Input{At: t0.Add(2 * time.Hour), Kind: InputCommand, Command: &arch}); len(evs) != 1 || evs[0].Type != EvGroupArchived {
		t.Fatalf("events = %v, want group.archived", types(evs))
	}
	a := s.group("grp_1")
	if !a.Archived || a.Name != "Launch crew" || a.Version == e.Version {
		t.Errorf("archived = %+v", a)
	}
	restore := CommandInput{Kind: CommandGroupArchive, Group: &GroupCommand{ID: "grp_1", Archived: false}}
	s.feed(Input{At: t0.Add(3 * time.Hour), Kind: InputCommand, Command: &restore})
	if r := s.group("grp_1"); r.Archived || r.Version != e.Version {
		t.Errorf("restored = %+v, want the version it had before archiving", r)
	}

	// An archive of a group that does not exist, or a save without an id, changes nothing.
	for _, c := range []CommandInput{
		{Kind: CommandGroupArchive, Group: &GroupCommand{ID: "grp_none", Archived: true}},
		{Kind: CommandGroupSave, Group: &GroupCommand{Name: "No id"}},
		{Kind: CommandGroupSave},
	} {
		c := c
		if evs := s.feed(Input{At: t0, Kind: InputCommand, Command: &c}); len(evs) != 0 {
			t.Errorf("%+v made %v", c, types(evs))
		}
	}
}

func TestASendToAGroupMarksItUsed(t *testing.T) {
	s := newSim(t)
	c := saveGroup("grp_1", "Launch team", "testbot:b1")
	s.feed(Input{At: t0, Kind: InputCommand, Command: &c})
	before := s.group("grp_1")
	evs := s.send(t0.Add(time.Hour), "n1", func(c *CommandInput) { c.GroupID, c.BatchID = "grp_1", "b-1" })
	g := s.group("grp_1")
	if g.LastUsedAt == nil || !g.LastUsedAt.Equal(t0.Add(time.Hour)) || g.Version != before.Version {
		t.Errorf("group = %+v, want last used at the send, the same version", g)
	}
	if !containsType(evs, EvGroupUsed) {
		t.Errorf("events = %v, want group.used", types(evs))
	}
	// A send naming a group Semper does not have still sends, and touches nothing.
	if evs := s.send(t0.Add(2*time.Hour), "n2", func(c *CommandInput) { c.GroupID = "grp_none" }); containsType(evs, EvGroupUsed) {
		t.Errorf("events = %v", types(evs))
	}
}

func containsType(evs []Event, typ string) bool {
	for _, e := range evs {
		if e.Type == typ {
			return true
		}
	}
	return false
}

func TestTheWriterRefusesStaleEditsAndTakenNames(t *testing.T) {
	w, st, _ := newWriter(t, func() time.Time { return t0 })
	ctx := context.Background()
	g, err := w.RecordGroup(ctx, saveGroup("grp_1", "Launch team", "testbot:blog"), "")
	if err != nil || g.ID != "grp_1" || g.Version == "" {
		t.Fatalf("create = %+v, %v", g, err)
	}

	edit := saveGroup("grp_1", "Launch crew", "testbot:blog")
	if _, err := w.RecordGroup(ctx, edit, "old-version"); !errors.Is(err, ErrStaleGroup) {
		t.Errorf("a stale edit = %v, want ErrStaleGroup", err)
	}
	e, err := w.RecordGroup(ctx, edit, g.Version)
	if err != nil || e.Name != "Launch crew" {
		t.Fatalf("edit = %+v, %v", e, err)
	}

	// Names are unique among groups that are not archived, whatever the case.
	if _, err := w.RecordGroup(ctx, saveGroup("grp_2", "launch CREW", "testbot:x"), ""); !errors.Is(err, ErrGroupNameTaken) {
		t.Errorf("a taken name = %v, want ErrGroupNameTaken", err)
	}
	// Saving a group under its own name is fine.
	if _, err := w.RecordGroup(ctx, saveGroup("grp_1", "Launch crew", "testbot:blog", "testbot:x"), e.Version); err != nil {
		t.Errorf("keeping its own name = %v", err)
	}
	cur, _ := st.Model().Group("grp_1")
	if _, err := w.RecordGroup(ctx, CommandInput{Kind: CommandGroupArchive, Group: &GroupCommand{ID: "grp_1", Archived: true}}, cur.Version); err != nil {
		t.Fatal(err)
	}
	if _, err := w.RecordGroup(ctx, saveGroup("grp_2", "Launch crew", "testbot:x"), ""); err != nil {
		t.Errorf("an archived group's name = %v, want free", err)
	}
	// Restoring a group whose name was taken since is refused too.
	if _, err := w.RecordGroup(ctx, CommandInput{Kind: CommandGroupArchive, Group: &GroupCommand{ID: "grp_1", Archived: false}}, ""); !errors.Is(err, ErrGroupNameTaken) {
		t.Errorf("restore over a taken name = %v, want ErrGroupNameTaken", err)
	}
	for _, c := range []CommandInput{
		saveGroup("", "No id", "testbot:x"),
		{Kind: CommandGroupArchive, Group: &GroupCommand{ID: "grp_none", Archived: true}},
	} {
		if _, err := w.RecordGroup(ctx, c, "v"); !errors.Is(err, ErrNotFound) {
			t.Errorf("%+v = %v, want ErrNotFound", c.Group, err)
		}
	}
	if _, err := w.RecordGroup(ctx, CommandInput{Kind: CommandSend}, ""); err == nil {
		t.Error("a send through RecordGroup was accepted")
	}
}

// TestGroupsOnSQLiteReplayToTheSameRows: groups are inputs, so a replay
// rebuilds them byte for byte, with the same ids.
func TestGroupsOnSQLiteReplayToTheSameRows(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	ctx := context.Background()
	*now = t0
	c := saveGroup("grp_1", "Launch team", "testbot:blog", "hermes:builder")
	c.Group.Note, c.Group.CopiedFrom = "Answer in one paragraph.", "batch:b-1"
	g, err := w.RecordGroup(ctx, c, "")
	if err != nil {
		t.Fatal(err)
	}
	*now = t0.Add(time.Minute)
	if _, err := w.RecordSend(ctx, "testbot", "blog", CommandInput{Kind: CommandSend, Nonce: "n1", Text: "Hi", BatchID: "b-2", GroupID: "grp_1"}); err != nil {
		t.Fatal(err)
	}
	*now = t0.Add(2 * time.Minute)
	if _, err := w.RecordGroup(ctx, CommandInput{Kind: CommandGroupArchive, Group: &GroupCommand{ID: "grp_1", Archived: true}}, g.Version); err != nil {
		t.Fatal(err)
	}

	groups, err := AllGroups(ctx, db.Reader())
	if err != nil || len(groups) != 1 {
		t.Fatalf("groups = %+v, %v", groups, err)
	}
	got := groups[0]
	if got.Name != "Launch team" || len(got.Members) != 2 || got.Members[1] != "hermes:builder" || got.CopiedFrom != "batch:b-1" || !got.Archived ||
		got.LastUsedAt == nil || !got.LastUsedAt.Equal(t0.Add(time.Minute)) {
		t.Errorf("group = %+v", got)
	}
	before := dumpSQL(t, db)
	if err := w.Replay(ctx); err != nil {
		t.Fatal(err)
	}
	if after := dumpSQL(t, db); !bytes.Equal(before, after) {
		t.Error("replay changed the projections")
		diffLines(t, string(before), string(after))
	}
	if !bytes.Contains(before, []byte(`"groups"`)) {
		t.Error("the dump leaves out groups")
	}
}
