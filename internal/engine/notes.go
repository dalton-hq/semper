package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"
	"unicode/utf8"

	"github.com/dalton-hq/semper/internal/provider"
)

// Pinned notes (DECISIONS 110): something every
// agent, a group or a few agents should know, without waking anyone now. A
// note goes above the next message Semper sends to each agent in its scope,
// once per agent. Pinning and removing are command inputs, and a delivery
// comes from the send that carried the note and how its delivery ended, so
// a replay rebuilds every note and who has had it.

// Note commands.
const (
	CommandNotePin    = "note_pin"
	CommandNoteRemove = "note_remove"
)

// Note scopes.
const (
	NoteEveryone = "everyone"
	NoteGroup    = "group"  // a saved group's members, as the group is when a send is made
	NoteAgents   = "agents" // agents picked one by one
)

// Why a note is no longer active.
const (
	NoteRemovedByPerson = "removed"
	NoteRemovedByUntil  = "until"
)

// Delivery states. An agent has had a note when one of its deliveries is
// queued (on its way with a send) or delivered (the provider took the send).
const (
	NoteQueued    = "queued"
	NoteDelivered = "delivered"
	NoteRejected  = "rejected"
	NoteUnknown   = "unknown"
)

// The caps keep the context notes add small.
const (
	MaxNotes     = 10   // active notes at once
	MaxNoteChars = 4000 // characters of every active note together
)

var (
	// ErrTooManyNotes refuses a pin past MaxNotes active notes.
	ErrTooManyNotes = errors.New("at most 10 notes can be pinned at once")
	// ErrNotesTooLong refuses a pin that takes the active notes past MaxNoteChars.
	ErrNotesTooLong = errors.New("pinned notes hold at most 4000 characters in all")
	// ErrNoteExists refuses a pin with an id a note already has.
	ErrNoteExists = errors.New("a note with this id exists")
	// ErrNoteNotDue refuses a send that carries a note the agent should not
	// get now: removed, unknown, not in its scope, or already had.
	ErrNoteNotDue = errors.New("a note in this send is not due for this agent")
)

// NoteCommand is a note as the person pinned it, or the id of one to remove.
// Bot keys are "provider:id".
type NoteCommand struct {
	ID      string     `json:"id"`
	Text    string     `json:"text,omitempty"`
	Scope   string     `json:"scope,omitempty"`
	GroupID string     `json:"group_id,omitempty"`
	BotKeys []string   `json:"bot_keys,omitempty"`
	Until   *time.Time `json:"until,omitempty"`
}

// NoteRow is one row of notes.
type NoteRow struct {
	ID         string     `json:"id"`
	Text       string     `json:"text"`
	Scope      string     `json:"scope"`
	GroupID    string     `json:"group_id,omitempty"`
	BotKeys    []string   `json:"bot_keys"`
	Until      *time.Time `json:"until,omitempty"`
	PinnedAt   time.Time  `json:"pinned_at"`
	RemovedAt  *time.Time `json:"removed_at,omitempty"`
	RemovedWhy string     `json:"removed_why,omitempty"`
}

// Active reports whether the note still goes with messages.
func (n NoteRow) Active() bool { return n.RemovedAt == nil }

// NoteDeliveryRow is one send that carried a note.
type NoteDeliveryRow struct {
	NoteID   string      `json:"note_id"`
	Nonce    string      `json:"nonce"`
	Provider provider.ID `json:"provider"`
	BotID    string      `json:"bot_id"`
	State    string      `json:"state"`
	At       time.Time   `json:"at"`
}

// NoteReaches reports whether an agent ("provider:id") is in a note's scope.
// A group note reaches the group's members as they are now.
func NoteReaches(n NoteRow, key string, group func(id string) (GroupRow, bool)) bool {
	switch n.Scope {
	case NoteEveryone:
		return true
	case NoteGroup:
		g, ok := group(n.GroupID)
		return ok && contains(g.Members, key)
	case NoteAgents:
		return contains(n.BotKeys, key)
	}
	return false
}

// NoteHad reports whether an agent has had a note: a delivery on its way or delivered.
func NoteHad(deliveries []NoteDeliveryRow, p provider.ID, botID string) bool {
	for _, d := range deliveries {
		if d.Provider == p && d.BotID == botID && (d.State == NoteQueued || d.State == NoteDelivered) {
			return true
		}
	}
	return false
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// noteCommand handles a pin or a removal. The reducer checks only what it
// needs (an id, a note to remove), so stricter checks in the API later never
// drop a note on replay.
func (r *reducer) noteCommand(c *CommandInput) {
	nc := c.Note
	if nc == nil || nc.ID == "" {
		return
	}
	n, exists := r.m.Note(nc.ID)
	switch c.Kind {
	case CommandNotePin:
		if exists {
			return
		}
		n = NoteRow{ID: nc.ID, Text: nc.Text, Scope: nc.Scope, GroupID: nc.GroupID, BotKeys: append([]string{}, nc.BotKeys...), Until: nc.Until, PinnedAt: r.in.At}
		r.emit(Event{Type: EvNotePinned, Note: &n})
	case CommandNoteRemove:
		if exists && n.Active() {
			r.removeNote(n, r.in.At, NoteRemovedByPerson)
		}
	}
}

func (r *reducer) removeNote(n NoteRow, at time.Time, why string) {
	n.RemovedAt, n.RemovedWhy = &at, why
	r.emit(Event{Type: EvNoteRemoved, At: at, Note: &n})
}

// noteUntil removes a note at its end date (the note_until timer).
func (r *reducer) noteUntil(c *ClockInput) {
	n, ok := r.m.Note(c.NoteID)
	if !ok || !n.Active() || n.Until == nil || !n.Until.Equal(c.Due) {
		return
	}
	r.removeNote(n, c.Due, NoteRemovedByUntil)
}

// notesQueued records the notes a send carries as on their way to its agent.
func (r *reducer) notesQueued(c *CommandInput) {
	seen := map[string]bool{}
	for _, id := range c.NoteIDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		if _, ok := r.m.Note(id); !ok {
			continue
		}
		d := NoteDeliveryRow{NoteID: id, Nonce: c.Nonce, Provider: r.in.Provider, BotID: r.in.BotID, State: NoteQueued, At: r.in.At}
		r.emit(Event{Type: EvNoteQueued, NoteDelivery: &d})
	}
}

// A held send carries its notes into Semper's mailbox: they go with it (DECISIONS 175).
var noteResult = map[string]string{SendAccepted: NoteDelivered, SendHeld: NoteDelivered, SendRejected: NoteRejected, SendUnknown: NoteUnknown}

// notesDelivered follows a send's outcome into the notes it carried: only an
// accepted send delivers them.
func (r *reducer) notesDelivered(o *OutboxInput) {
	state := noteResult[o.Result]
	if state == "" {
		return
	}
	for _, d := range r.m.NoteDeliveriesBySend(o.Nonce) {
		if d.State != NoteQueued {
			continue
		}
		d.State, d.At = state, r.in.At
		typ := EvNoteNotDelivered
		if state == NoteDelivered {
			typ = EvNoteDelivered
		}
		r.emit(Event{Type: typ, NoteDelivery: &d})
	}
}

// checkNotes refuses a send whose notes are not due for its agent. It runs in
// the writer, so two sends that race cannot both carry a note.
func checkNotes(tx Tx, p provider.ID, botID string, ids []string) error {
	key := string(p) + ":" + botID
	for _, id := range ids {
		n, ok := tx.Note(id)
		if !ok || !n.Active() || !NoteReaches(n, key, tx.Group) || NoteHad(tx.NoteDeliveries(id), p, botID) {
			return fmt.Errorf("note %s: %w", id, ErrNoteNotDue)
		}
	}
	return nil
}

// RecordNote records a pin or a removal and returns the note as it is after
// the commit. A pin needs a new id and must fit the caps, checked here so two
// devices pinning at once cannot both pass them. Removing a note that is
// already removed records nothing and returns it.
func (w *Writer) RecordNote(ctx context.Context, c CommandInput) (NoteRow, error) {
	if (c.Kind != CommandNotePin && c.Kind != CommandNoteRemove) || c.Note == nil {
		return NoteRow{}, fmt.Errorf("record note: %q is not a note command", c.Kind)
	}
	nc := c.Note
	var out NoteRow
	err := w.submit(ctx, job{fn: func(tx Tx, at time.Time, evs *[]Event) error {
		if nc.ID == "" {
			return fmt.Errorf("a note needs an id: %w", ErrNotFound)
		}
		cur, exists := tx.Note(nc.ID)
		switch {
		case c.Kind == CommandNoteRemove && !exists:
			return fmt.Errorf("note %s: %w", nc.ID, ErrNotFound)
		case c.Kind == CommandNoteRemove && !cur.Active():
			out = cur
			return nil
		case c.Kind == CommandNotePin && exists:
			return ErrNoteExists
		case c.Kind == CommandNotePin:
			count, chars := 0, utf8.RuneCountInString(nc.Text)
			for _, n := range tx.Notes() {
				if n.Active() {
					count++
					chars += utf8.RuneCountInString(n.Text)
				}
			}
			if count >= MaxNotes {
				return ErrTooManyNotes
			}
			if chars > MaxNoteChars {
				return ErrNotesTooLong
			}
		}
		in := Input{At: at, Kind: InputCommand, Command: &c}
		if err := record(tx, in, evs); err != nil {
			return fmt.Errorf("record %s: %w", c.Kind, err)
		}
		out, _ = tx.Note(nc.ID)
		return tx.Err()
	}})
	return out, err
}

// ---- Model ----

func noteDeliveryKey(noteID, nonce string) string { return noteID + "\x00" + nonce }

func (m *Model) Note(id string) (NoteRow, bool) {
	if n, ok := m.notes[id]; ok {
		return n, true
	}
	if m.base != nil {
		return m.base.Note(id)
	}
	return NoteRow{}, false
}

func (m *Model) Notes() []NoteRow {
	byID := map[string]NoteRow{}
	if m.base != nil {
		for _, n := range m.base.Notes() {
			byID[n.ID] = n
		}
	}
	for id, n := range m.notes {
		byID[id] = n
	}
	out := make([]NoteRow, 0, len(byID))
	for _, k := range sortedKeys(byID) {
		out = append(out, byID[k])
	}
	return out
}

func (m *Model) deliveriesWhere(base func(View) []NoteDeliveryRow, keep func(NoteDeliveryRow) bool) []NoteDeliveryRow {
	byKey := map[string]NoteDeliveryRow{}
	if m.base != nil {
		for _, d := range base(m.base) {
			byKey[noteDeliveryKey(d.NoteID, d.Nonce)] = d
		}
	}
	for k, d := range m.deliveries {
		if keep(d) {
			byKey[k] = d
		}
	}
	out := make([]NoteDeliveryRow, 0, len(byKey))
	for _, k := range sortedKeys(byKey) {
		out = append(out, byKey[k])
	}
	return out
}

func (m *Model) NoteDeliveries(noteID string) []NoteDeliveryRow {
	return m.deliveriesWhere(func(v View) []NoteDeliveryRow { return v.NoteDeliveries(noteID) },
		func(d NoteDeliveryRow) bool { return d.NoteID == noteID })
}

func (m *Model) NoteDeliveriesBySend(nonce string) []NoteDeliveryRow {
	return m.deliveriesWhere(func(v View) []NoteDeliveryRow { return v.NoteDeliveriesBySend(nonce) },
		func(d NoteDeliveryRow) bool { return d.Nonce == nonce })
}

// ---- SQLite (migration 0009) ----

const noteCols = `id, text, scope, group_id, bot_keys, until, pinned_at, removed_at, removed_why`

func scanNote(sc interface{ Scan(...any) error }) (NoteRow, error) {
	var n NoteRow
	var group, why sql.NullString
	var keys string
	var until, removed sql.NullInt64
	var pinned int64
	if err := sc.Scan(&n.ID, &n.Text, &n.Scope, &group, &keys, &until, &pinned, &removed, &why); err != nil {
		return NoteRow{}, err
	}
	if err := json.Unmarshal([]byte(keys), &n.BotKeys); err != nil {
		return NoteRow{}, fmt.Errorf("bot_keys: %w", err)
	}
	n.GroupID, n.Until, n.PinnedAt, n.RemovedAt, n.RemovedWhy = group.String, timePtr(until), fromMs(pinned), timePtr(removed), why.String
	return n, nil
}

const deliveryCols = `note_id, nonce, provider, bot_id, state, at`

func scanDelivery(sc interface{ Scan(...any) error }) (NoteDeliveryRow, error) {
	var d NoteDeliveryRow
	var p string
	var at int64
	if err := sc.Scan(&d.NoteID, &d.Nonce, &p, &d.BotID, &d.State, &at); err != nil {
		return NoteDeliveryRow{}, err
	}
	d.Provider, d.At = provider.ID(p), fromMs(at)
	return d, nil
}

func (t *sqlTx) Note(id string) (NoteRow, bool) {
	n, err := scanNote(t.tx.QueryRowContext(t.ctx, `SELECT `+noteCols+` FROM notes WHERE id = ?`, id))
	return n, t.found(err)
}

func (t *sqlTx) Notes() []NoteRow {
	out, err := queryAll(t.ctx, t.tx, `SELECT `+noteCols+` FROM notes ORDER BY id`, scanNote)
	t.fail(err)
	return out
}

func (t *sqlTx) NoteDeliveries(noteID string) []NoteDeliveryRow {
	out, err := queryAll(t.ctx, t.tx, `SELECT `+deliveryCols+` FROM note_deliveries WHERE note_id = ? ORDER BY nonce`, scanDelivery, noteID)
	t.fail(err)
	return out
}

func (t *sqlTx) NoteDeliveriesBySend(nonce string) []NoteDeliveryRow {
	out, err := queryAll(t.ctx, t.tx, `SELECT `+deliveryCols+` FROM note_deliveries WHERE nonce = ? ORDER BY note_id`, scanDelivery, nonce)
	t.fail(err)
	return out
}

func (t *sqlTx) applyNote(n *NoteRow) error {
	keys, _ := json.Marshal(nonNil(n.BotKeys))
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO notes (`+noteCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET text = excluded.text, scope = excluded.scope, group_id = excluded.group_id,
		bot_keys = excluded.bot_keys, until = excluded.until, pinned_at = excluded.pinned_at,
		removed_at = excluded.removed_at, removed_why = excluded.removed_why`,
		n.ID, n.Text, n.Scope, nullStr(n.GroupID), string(keys), msPtr(n.Until), ms(n.PinnedAt), msPtr(n.RemovedAt), nullStr(n.RemovedWhy))
	return err
}

func (t *sqlTx) applyDelivery(d *NoteDeliveryRow) error {
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO note_deliveries (`+deliveryCols+`) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (note_id, nonce) DO UPDATE SET provider = excluded.provider, bot_id = excluded.bot_id,
		state = excluded.state, at = excluded.at`,
		d.NoteID, d.Nonce, d.Provider, d.BotID, d.State, ms(d.At))
	return err
}

func loadNotes(ctx context.Context, q Queryer, m *Model) error {
	notes, err := AllNotes(ctx, q)
	if err != nil {
		return err
	}
	for i := range notes {
		m.Apply(Event{Note: &notes[i]})
	}
	ds, err := queryAll(ctx, q, `SELECT `+deliveryCols+` FROM note_deliveries`, scanDelivery)
	if err != nil {
		return fmt.Errorf("note deliveries: %w", err)
	}
	for i := range ds {
		m.Apply(Event{NoteDelivery: &ds[i]})
	}
	return nil
}

// AllNotes returns every note, removed ones too, newest first.
func AllNotes(ctx context.Context, q Queryer) ([]NoteRow, error) {
	out, err := queryAll(ctx, q, `SELECT `+noteCols+` FROM notes`, scanNote)
	if err != nil {
		return nil, fmt.Errorf("notes: %w", err)
	}
	SortNotes(out)
	return out, nil
}

// ActiveNotes returns the notes that still go with messages, newest first.
func ActiveNotes(ctx context.Context, q Queryer) ([]NoteRow, error) {
	out, err := queryAll(ctx, q, `SELECT `+noteCols+` FROM notes WHERE removed_at IS NULL`, scanNote)
	if err != nil {
		return nil, fmt.Errorf("notes: %w", err)
	}
	SortNotes(out)
	return out, nil
}

// NoteByID returns one note.
func NoteByID(ctx context.Context, q Queryer, id string) (NoteRow, bool, error) {
	n, err := scanNote(q.QueryRowContext(ctx, `SELECT `+noteCols+` FROM notes WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return NoteRow{}, false, nil
	}
	return n, err == nil, err
}

// NoteDeliveriesOf returns a note's deliveries, oldest first.
func NoteDeliveriesOf(ctx context.Context, q Queryer, noteID string) ([]NoteDeliveryRow, error) {
	out, err := queryAll(ctx, q, `SELECT `+deliveryCols+` FROM note_deliveries WHERE note_id = ? ORDER BY at, nonce`, scanDelivery, noteID)
	if err != nil {
		return nil, fmt.Errorf("note deliveries: %w", err)
	}
	return out, nil
}

// SortNotes orders notes newest first: two that disagree show the newer on top.
func SortNotes(ns []NoteRow) {
	sort.SliceStable(ns, func(i, j int) bool {
		if !ns[i].PinnedAt.Equal(ns[j].PinnedAt) {
			return ns[i].PinnedAt.After(ns[j].PinnedAt)
		}
		return ns[i].ID > ns[j].ID
	})
}
