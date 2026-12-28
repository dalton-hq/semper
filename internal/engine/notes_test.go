package engine

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
)

const notesGolden = "../../testdata/golden/engine/notes.json"

func pinNote(id, text, scope string, opts ...func(*NoteCommand)) CommandInput {
	n := &NoteCommand{ID: id, Text: text, Scope: scope}
	for _, o := range opts {
		o(n)
	}
	return CommandInput{Kind: CommandNotePin, Note: n}
}

func removeNote(id string) CommandInput {
	return CommandInput{Kind: CommandNoteRemove, Note: &NoteCommand{ID: id}}
}

func (s *sim) note(id string) NoteRow {
	s.t.Helper()
	n, ok := s.m.Note(id)
	if !ok {
		s.t.Fatalf("no note %s", id)
	}
	return n
}

func (s *sim) command(at time.Time, c CommandInput) []Event {
	s.t.Helper()
	return s.feed(Input{At: at, Kind: InputCommand, Command: &c})
}

func (s *sim) outbox(at time.Time, nonce, result string) []Event {
	s.t.Helper()
	return s.feed(Input{At: at, Kind: InputOutbox, BotID: bot, Outbox: &OutboxInput{Nonce: nonce, Result: result}})
}

func deliveryStates(rows []NoteDeliveryRow) []string {
	out := []string{}
	for _, r := range rows {
		out = append(out, r.Nonce+":"+r.State)
	}
	return out
}

func TestANoteIsPinnedAndRemovedByCommands(t *testing.T) {
	s := newSim(t)
	until := t0.Add(48 * time.Hour)
	evs := s.command(t0, pinNote("note_1", "Freeze deploys until Monday.", NoteEveryone, func(n *NoteCommand) { n.Until = &until }))
	if len(evs) != 1 || evs[0].Type != EvNotePinned {
		t.Fatalf("events = %v, want note.pinned", types(evs))
	}
	n := s.note("note_1")
	if n.Text != "Freeze deploys until Monday." || n.Scope != NoteEveryone || !n.PinnedAt.Equal(t0) || n.Until == nil || !n.Until.Equal(until) || !n.Active() {
		t.Errorf("note = %+v", n)
	}
	// Pinning the same id again changes nothing: a pin only makes a note.
	if evs := s.command(t0.Add(time.Minute), pinNote("note_1", "Other words", NoteEveryone)); len(evs) != 0 {
		t.Errorf("a second pin made %v", types(evs))
	}
	evs = s.command(t0.Add(time.Hour), removeNote("note_1"))
	if len(evs) != 1 || evs[0].Type != EvNoteRemoved {
		t.Fatalf("events = %v, want note.removed", types(evs))
	}
	r := s.note("note_1")
	if r.Active() || r.RemovedAt == nil || !r.RemovedAt.Equal(t0.Add(time.Hour)) || r.RemovedWhy != NoteRemovedByPerson || r.Text != n.Text {
		t.Errorf("removed = %+v", r)
	}
	for _, c := range []CommandInput{
		removeNote("note_1"),    // already removed
		removeNote("note_none"), // never pinned
		pinNote("", "No id", NoteEveryone),
		{Kind: CommandNotePin},
		{Kind: CommandNoteRemove},
	} {
		if evs := s.command(t0.Add(2*time.Hour), c); len(evs) != 0 {
			t.Errorf("%+v made %v", c.Note, types(evs))
		}
	}
}

func TestANoteEndsOnItsTimer(t *testing.T) {
	until := t0.Add(24 * time.Hour)
	for _, tt := range []struct {
		name    string
		due     time.Time
		removed bool
		before  func(s *sim)
	}{
		{"its end", until, true, nil},
		{"another time", until.Add(time.Hour), false, nil},
		{"removed before", until, false, func(s *sim) { s.command(t0.Add(time.Hour), removeNote("note_1")) }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newSim(t)
			s.command(t0, pinNote("note_1", "Launch moved to 21 Nov.", NoteEveryone, func(n *NoteCommand) { n.Until = &until }))
			if tt.before != nil {
				tt.before(s)
			}
			was := s.note("note_1")
			evs := s.feed(Input{At: tt.due.Add(time.Second), Kind: InputClock, Clock: &ClockInput{Reason: ClockNoteUntil, NoteID: "note_1", Due: tt.due}})
			n := s.note("note_1")
			switch {
			case tt.removed && (len(evs) != 1 || evs[0].Type != EvNoteRemoved || n.RemovedAt == nil || !n.RemovedAt.Equal(until) || n.RemovedWhy != NoteRemovedByUntil):
				t.Errorf("events %v, note %+v: want removed at its end", types(evs), n)
			case !tt.removed && (len(evs) != 0 || (n.RemovedAt == nil) != (was.RemovedAt == nil)):
				t.Errorf("events %v, note %+v: want nothing changed", types(evs), n)
			}
		})
	}
}

// TestANoteIsDeliveredOnlyByAnAcceptedSend: the send that carries a note
// queues its delivery; the provider taking it delivers it; a refusal or an
// unclear outcome puts it back as waiting for that agent.
func TestANoteIsDeliveredOnlyByAnAcceptedSend(t *testing.T) {
	for _, tt := range []struct {
		result string
		event  string
		state  string
		had    bool
	}{
		{SendAccepted, EvNoteDelivered, NoteDelivered, true},
		{SendRejected, EvNoteNotDelivered, NoteRejected, false},
		{SendUnknown, EvNoteNotDelivered, NoteUnknown, false},
	} {
		t.Run(tt.result, func(t *testing.T) {
			s := newSim(t)
			s.command(t0, pinNote("note_1", "Freeze deploys.", NoteEveryone))
			s.command(t0, pinNote("note_2", "Launch moved.", NoteEveryone))
			evs := s.send(t0.Add(time.Minute), "n1", func(c *CommandInput) { c.NoteIDs = []string{"note_1", "note_2", "note_1", "note_none"} })
			queued := 0
			for _, e := range evs {
				if e.Type == EvNoteQueued {
					queued++
					if e.NoteDelivery.State != NoteQueued || e.NoteDelivery.Provider != "testbot" || e.NoteDelivery.BotID != bot || e.NoteDelivery.Nonce != "n1" {
						t.Errorf("queued = %+v", e.NoteDelivery)
					}
				}
			}
			if queued != 2 {
				t.Fatalf("events = %v, want note.queued once for each known note", types(evs))
			}
			if !NoteHad(s.m.NoteDeliveries("note_1"), "testbot", bot) {
				t.Error("a queued note does not count as on its way")
			}
			evs = s.outbox(t0.Add(2*time.Minute), "n1", tt.result)
			got := 0
			for _, e := range evs {
				if e.Type == tt.event && e.NoteDelivery.State == tt.state {
					got++
				}
			}
			if got != 2 {
				t.Errorf("events = %v, want %s with %s for both notes", types(evs), tt.event, tt.state)
			}
			if had := NoteHad(s.m.NoteDeliveries("note_1"), "testbot", bot); had != tt.had {
				t.Errorf("had = %v, want %v", had, tt.had)
			}
			if got := deliveryStates(s.m.NoteDeliveriesBySend("n1")); len(got) != 2 {
				t.Errorf("deliveries by send = %v", got)
			}
		})
	}
}

func TestNoteReach(t *testing.T) {
	groups := map[string]GroupRow{"grp_1": {ID: "grp_1", Members: []string{"testbot:blog", "hermes:builder"}}}
	group := func(id string) (GroupRow, bool) { g, ok := groups[id]; return g, ok }
	for _, tt := range []struct {
		name string
		note NoteRow
		key  string
		want bool
	}{
		{"everyone", NoteRow{Scope: NoteEveryone}, "claude:x", true},
		{"a member", NoteRow{Scope: NoteGroup, GroupID: "grp_1"}, "hermes:builder", true},
		{"not a member", NoteRow{Scope: NoteGroup, GroupID: "grp_1"}, "testbot:research", false},
		{"no such group", NoteRow{Scope: NoteGroup, GroupID: "grp_none"}, "testbot:blog", false},
		{"picked", NoteRow{Scope: NoteAgents, BotKeys: []string{"testbot:blog"}}, "testbot:blog", true},
		{"not picked", NoteRow{Scope: NoteAgents, BotKeys: []string{"testbot:blog"}}, "testbot:social", false},
		{"unknown scope", NoteRow{Scope: "somebody"}, "testbot:blog", false},
	} {
		if got := NoteReaches(tt.note, tt.key, group); got != tt.want {
			t.Errorf("%s: %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestTheWriterCapsNotes(t *testing.T) {
	w, _, _ := newWriter(t, func() time.Time { return t0 })
	ctx := context.Background()
	for i := 0; i < MaxNotes; i++ {
		if _, err := w.RecordNote(ctx, pinNote(ID("note", string(rune('a'+i))), "Note", NoteEveryone)); err != nil {
			t.Fatalf("note %d: %v", i, err)
		}
	}
	if _, err := w.RecordNote(ctx, pinNote("note_eleven", "One more", NoteEveryone)); !errors.Is(err, ErrTooManyNotes) {
		t.Errorf("an eleventh note = %v, want ErrTooManyNotes", err)
	}
	// A removed note frees its place.
	first := ID("note", "a")
	if n, err := w.RecordNote(ctx, removeNote(first)); err != nil || n.Active() {
		t.Fatalf("remove = %+v, %v", n, err)
	}
	if n, err := w.RecordNote(ctx, removeNote(first)); err != nil || n.Active() {
		t.Errorf("removing it again = %+v, %v; want the removed note, nothing recorded", n, err)
	}
	long := strings.Repeat("x", MaxNoteChars-9*len("Note")+1)
	if _, err := w.RecordNote(ctx, pinNote("note_long", long, NoteEveryone)); !errors.Is(err, ErrNotesTooLong) {
		t.Errorf("past %d characters in all = %v, want ErrNotesTooLong", MaxNoteChars, err)
	}
	if _, err := w.RecordNote(ctx, pinNote("note_fits", long[1:], NoteEveryone)); err != nil {
		t.Errorf("exactly %d characters in all = %v", MaxNoteChars, err)
	}
	for _, tt := range []struct {
		c    CommandInput
		want error
	}{
		{pinNote("note_fits", "Again", NoteEveryone), ErrNoteExists},
		{pinNote("", "No id", NoteEveryone), ErrNotFound},
		{removeNote("note_none"), ErrNotFound},
	} {
		if _, err := w.RecordNote(ctx, tt.c); !errors.Is(err, tt.want) {
			t.Errorf("%+v = %v, want %v", tt.c.Note, err, tt.want)
		}
	}
	if _, err := w.RecordNote(ctx, CommandInput{Kind: CommandSend}); err == nil {
		t.Error("a send through RecordNote was accepted")
	}
}

// TestASendCarriesANoteOnceForEachAgent: checked in the writer, so two sends
// that race cannot both carry it, and a note out of scope, removed or
// unknown is refused with nothing recorded.
func TestASendCarriesANoteOnceForEachAgent(t *testing.T) {
	w, st, _ := newWriter(t, func() time.Time { return t0 })
	ctx := context.Background()
	if _, err := w.RecordGroup(ctx, saveGroup("grp_1", "Launch team", "testbot:b1"), ""); err != nil {
		t.Fatal(err)
	}
	for _, c := range []CommandInput{
		pinNote("note_all", "Freeze deploys.", NoteEveryone),
		pinNote("note_team", "For the team.", NoteGroup, func(n *NoteCommand) { n.GroupID = "grp_1" }),
		pinNote("note_other", "For b2.", NoteAgents, func(n *NoteCommand) { n.BotKeys = []string{"testbot:b2"} }),
		pinNote("note_gone", "Old news.", NoteEveryone),
	} {
		if _, err := w.RecordNote(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.RecordNote(ctx, removeNote("note_gone")); err != nil {
		t.Fatal(err)
	}
	send := func(nonce, botID string, ids ...string) error {
		_, err := w.RecordSend(ctx, "testbot", botID, CommandInput{Kind: CommandSend, Nonce: nonce, Text: "Hi", NoteIDs: ids})
		return err
	}
	if err := send("n1", "b1", "note_all", "note_team"); err != nil {
		t.Fatalf("a send with its notes = %v", err)
	}
	for _, tt := range []struct {
		name  string
		bot   string
		notes []string
	}{
		{"on its way", "b1", []string{"note_all"}},
		{"not its scope", "b1", []string{"note_other"}},
		{"removed", "b1", []string{"note_gone"}},
		{"unknown", "b1", []string{"note_none"}},
	} {
		if err := send("n-"+tt.name, tt.bot, tt.notes...); !errors.Is(err, ErrNoteNotDue) {
			t.Errorf("%s = %v, want ErrNoteNotDue", tt.name, err)
		}
	}
	if err := send("n2", "b2", "note_all", "note_other"); err != nil {
		t.Errorf("another agent's first note = %v", err)
	}
	// Refused by the provider: the note waits for b1 again.
	if err := w.UpdateOutbox(ctx, OutboxRow{Nonce: "n1", Provider: "testbot", BotID: "b1", Kind: CommandSend, State: OutboxFailed, LastError: "no"}, SendRejected); err != nil {
		t.Fatal(err)
	}
	if err := send("n3", "b1", "note_all"); err != nil {
		t.Errorf("after a refusal = %v, want the note to go again", err)
	}
	inputs := 0
	for _, in := range st.Inputs() {
		if in.Kind == InputCommand && in.Command.Kind == CommandSend {
			inputs++
		}
	}
	if inputs != 3 {
		t.Errorf("send inputs = %d, want 3: the refused sends record nothing", inputs)
	}
}

// TestNotesOnSQLiteReplayToTheSameRows: notes and their deliveries are
// rebuilt byte for byte from the inputs.
func TestNotesOnSQLiteReplayToTheSameRows(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	ctx := context.Background()
	*now = t0
	until := t0.Add(72 * time.Hour)
	for _, c := range []CommandInput{
		pinNote("note_1", "Freeze deploys until Monday.", NoteEveryone, func(n *NoteCommand) { n.Until = &until }),
		pinNote("note_2", "Two agents.", NoteAgents, func(n *NoteCommand) { n.BotKeys = []string{"testbot:blog", "hermes:builder"} }),
	} {
		if _, err := w.RecordNote(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	*now = t0.Add(time.Minute)
	row, err := w.RecordSend(ctx, "testbot", "blog", CommandInput{Kind: CommandSend, Nonce: "n1", Text: "Hi", NoteIDs: []string{"note_1", "note_2"}})
	if err != nil {
		t.Fatal(err)
	}
	*now = t0.Add(2 * time.Minute)
	row.State = OutboxDone
	if err := w.UpdateOutbox(ctx, row, SendAccepted); err != nil {
		t.Fatal(err)
	}
	*now = t0.Add(3 * time.Minute)
	if _, err := w.RecordNote(ctx, removeNote("note_2")); err != nil {
		t.Fatal(err)
	}
	notes, err := AllNotes(ctx, db.Reader())
	if err != nil || len(notes) != 2 {
		t.Fatalf("notes = %+v, %v", notes, err)
	}
	ds, err := NoteDeliveriesOf(ctx, db.Reader(), "note_1")
	if err != nil || len(ds) != 1 || ds[0].State != NoteDelivered || ds[0].BotID != "blog" {
		t.Fatalf("deliveries = %+v, %v", ds, err)
	}
	if active, err := ActiveNotes(ctx, db.Reader()); err != nil || len(active) != 1 || active[0].ID != "note_1" {
		t.Errorf("active = %+v, %v", active, err)
	}
	before := dumpSQL(t, db)
	if err := w.Replay(ctx); err != nil {
		t.Fatal(err)
	}
	if after := dumpSQL(t, db); !bytes.Equal(before, after) {
		t.Error("replay changed the projections")
		diffLines(t, string(before), string(after))
	}
	if !bytes.Contains(before, []byte(`"notes"`)) || !bytes.Contains(before, []byte(`"note_deliveries"`)) {
		t.Error("the dump leaves out notes")
	}
}

// TestGoldenNotes: a scripted morning of notes through the reducer, compared
// with testdata/golden/engine/notes.json. Run with -update after an intended
// change and read the diff.
func TestGoldenNotes(t *testing.T) {
	s := newSim(t)
	until := t0.Add(6 * time.Hour)
	s.feed(Input{At: t0, Kind: InputRoster, Roster: []provider.Bot{{ID: bot, Name: "blog"}, {ID: "b2", Name: "research"}}})
	s.command(t0, saveGroup("grp_1", "Launch team", "testbot:b2"))
	s.command(t0.Add(time.Minute), pinNote("note_freeze", "Freeze deploys until Monday.", NoteEveryone))
	s.command(t0.Add(2*time.Minute), pinNote("note_launch", "The launch moved to 21 Nov.", NoteGroup, func(n *NoteCommand) { n.GroupID = "grp_1"; n.Until = &until }))
	s.command(t0.Add(3*time.Minute), pinNote("note_blog", "Answer in one paragraph.", NoteAgents, func(n *NoteCommand) { n.BotKeys = []string{"testbot:" + bot} }))
	// blog gets the two notes for it; the provider takes the send.
	s.send(t0.Add(10*time.Minute), "n1", func(c *CommandInput) { c.NoteIDs = []string{"note_freeze", "note_blog"} })
	s.outbox(t0.Add(10*time.Minute+time.Second), "n1", SendAccepted)
	// research's send is refused: its notes wait again; the next one carries them.
	s.feed(Input{At: t0.Add(20 * time.Minute), Kind: InputCommand, BotID: "b2", Command: &CommandInput{Kind: CommandSend, Nonce: "n2", Text: "Hi", NoteIDs: []string{"note_freeze", "note_launch"}}})
	s.feed(Input{At: t0.Add(20*time.Minute + time.Second), Kind: InputOutbox, BotID: "b2", Outbox: &OutboxInput{Nonce: "n2", Result: SendRejected, Error: "busy"}})
	s.feed(Input{At: t0.Add(30 * time.Minute), Kind: InputCommand, BotID: "b2", Command: &CommandInput{Kind: CommandSend, Nonce: "n3", Text: "Hi again", NoteIDs: []string{"note_freeze", "note_launch"}}})
	s.feed(Input{At: t0.Add(30*time.Minute + time.Second), Kind: InputOutbox, BotID: "b2", Outbox: &OutboxInput{Nonce: "n3", Result: SendUnknown}})
	// The person removes one note; the other ends on its timer.
	s.command(t0.Add(time.Hour), removeNote("note_blog"))
	s.feed(Input{At: until.Add(time.Second), Kind: InputClock, Clock: &ClockInput{Reason: ClockNoteUntil, NoteID: "note_launch", Due: until}})

	got, err := s.m.Dump()
	if err != nil {
		t.Fatal(err)
	}
	if *update {
		if err := os.MkdirAll(filepath.Dir(notesGolden), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(notesGolden, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(notesGolden)
	if err != nil {
		t.Fatalf("read golden (run with -update to create it): %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("projections differ from %s; run with -update and read the diff", notesGolden)
		diffLines(t, string(want), string(got))
	}
}
