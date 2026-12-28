package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
)

// Store is where the writer keeps inputs, events and projections: SQLite in
// the daemon, MemStore in tests.
type Store interface {
	Begin(ctx context.Context) (Tx, error)
}

// Tx is one write transaction. It is also the View the reducer reads, so a
// reducer sees every change made earlier in the same transaction. A failed
// read is kept and returned by Err; the writer then rolls back.
type Tx interface {
	View
	Err() error
	HasRaw(p provider.ID, botID, entryID, hash string) bool
	// AppendInput stores the input, and the raw entry JSON for a raw input, and sets in.Seq.
	AppendInput(in *Input) error
	// AppendEvent stores the event and sets e.Seq. Seqs keep growing across replays.
	AppendEvent(e *Event) error
	// Apply upserts the row the event carries into the projections.
	Apply(e Event) error
	SetCursor(p provider.ID, botID string, c provider.Cursor) error
	// SetHookCursor and DeleteHookCursors keep where a watched mailbox
	// folder was read up to: operational, like SetCursor (DECISIONS 218).
	SetHookCursor(c HookCursor, at time.Time) error
	DeleteHookCursors(sourceID string) error
	// OutboxByRequest finds the outbox row a client request id made.
	OutboxByRequest(clientRequestID string) (OutboxRow, bool, error)
	InsertOutbox(r OutboxRow) error
	UpdateOutbox(r OutboxRow) error
	// ResetDerived deletes every event and projection row (ARCHITECTURE 6.5).
	ResetDerived() error
	// InputsAfter returns up to limit inputs after seq, in order, with raw JSON loaded.
	InputsAfter(seq int64, limit int) ([]Input, error)
	Commit() error
	Rollback() error
}

// MemStore is an in-memory Store for tests.
type MemStore struct {
	mu         sync.Mutex
	model      *Model
	inputs     []Input
	raws       map[string]json.RawMessage
	events     []Event
	cursors    map[string]provider.Cursor
	outbox     map[string]OutboxRow
	inputSeq   int64
	eventSeq   int64
	failCommit bool
}

// NewMemStore returns an empty store.
func NewMemStore() *MemStore {
	return &MemStore{model: NewModel(nil), raws: map[string]json.RawMessage{}, cursors: map[string]provider.Cursor{}, outbox: map[string]OutboxRow{}}
}

// FailNextCommit makes the next commit fail, to test rollbacks.
func (s *MemStore) FailNextCommit() { s.mu.Lock(); s.failCommit = true; s.mu.Unlock() }

// Model returns the committed projections.
func (s *MemStore) Model() *Model { s.mu.Lock(); defer s.mu.Unlock(); return s.model }

// Inputs returns the committed inputs.
func (s *MemStore) Inputs() []Input {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Input(nil), s.inputs...)
}

// Events returns the committed events.
func (s *MemStore) Events() []Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Event(nil), s.events...)
}

// Cursor returns a bot's committed cursor.
func (s *MemStore) Cursor(p provider.ID, botID string) provider.Cursor {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cursors[botKey(p, botID)]
}

func rawKey(p provider.ID, botID, entryID, hash string) string {
	return msgKey(p, botID, entryID) + "\x00" + hash
}

func (s *MemStore) Begin(context.Context) (Tx, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return &memTx{s: s, Model: NewModel(s.model), raws: map[string]json.RawMessage{}, cursors: map[string]provider.Cursor{},
		outbox: map[string]OutboxRow{}, inputSeq: s.inputSeq, eventSeq: s.eventSeq}, nil
}

type memTx struct {
	*Model
	s        *MemStore
	inputs   []Input
	events   []Event
	raws     map[string]json.RawMessage
	cursors  map[string]provider.Cursor
	outbox   map[string]OutboxRow // rows written in this transaction
	inputSeq int64
	eventSeq int64
	reset    bool
	done     bool
}

func (t *memTx) OutboxByRequest(id string) (OutboxRow, bool, error) {
	for _, m := range []map[string]OutboxRow{t.outbox, t.s.outbox} {
		for _, r := range m {
			if r.ClientRequestID == id {
				return r, true, nil
			}
		}
	}
	return OutboxRow{}, false, nil
}

func (t *memTx) InsertOutbox(r OutboxRow) error {
	if _, ok := t.s.outbox[r.Nonce]; ok {
		return fmt.Errorf("outbox row %s exists", r.Nonce)
	}
	t.outbox[r.Nonce] = r
	return nil
}

func (t *memTx) UpdateOutbox(r OutboxRow) error { t.outbox[r.Nonce] = r; return nil }

func (t *memTx) Err() error { return nil }

func (t *memTx) HasRaw(p provider.ID, botID, entryID, hash string) bool {
	k := rawKey(p, botID, entryID, hash)
	if _, ok := t.raws[k]; ok {
		return true
	}
	t.s.mu.Lock()
	defer t.s.mu.Unlock()
	_, ok := t.s.raws[k]
	return ok
}

func (t *memTx) AppendInput(in *Input) error {
	t.inputSeq++
	in.Seq = t.inputSeq
	if in.Entry != nil {
		t.raws[rawKey(in.Provider, in.BotID, in.Entry.EntryID, in.Entry.ContentHash)] = in.Entry.JSON
	}
	t.inputs = append(t.inputs, *in)
	return nil
}

func (t *memTx) AppendEvent(e *Event) error {
	t.eventSeq++
	e.Seq = t.eventSeq
	t.events = append(t.events, *e)
	return nil
}

func (t *memTx) Apply(e Event) error { t.Model.Apply(e); return nil }

func (t *memTx) SetCursor(p provider.ID, botID string, c provider.Cursor) error {
	t.cursors[botKey(p, botID)] = c
	return nil
}

func (t *memTx) SetHookCursor(c HookCursor, _ time.Time) error {
	t.cursors["hook\x00"+c.SourceID+"\x00"+c.Folder] = provider.Cursor{}
	return nil
}

func (t *memTx) DeleteHookCursors(string) error { return nil }

func (t *memTx) ResetDerived() error {
	t.Model = NewModel(nil)
	t.events = nil
	t.reset = true
	return nil
}

func (t *memTx) InputsAfter(seq int64, limit int) ([]Input, error) {
	t.s.mu.Lock()
	defer t.s.mu.Unlock()
	var out []Input
	for _, in := range append(append([]Input(nil), t.s.inputs...), t.inputs...) {
		if in.Seq <= seq {
			continue
		}
		if in.Entry != nil {
			e := *in.Entry
			k := rawKey(in.Provider, in.BotID, e.EntryID, e.ContentHash)
			if j, ok := t.raws[k]; ok {
				e.JSON = j
			} else {
				e.JSON = t.s.raws[k]
			}
			in.Entry = &e
		}
		out = append(out, in)
		if len(out) == limit {
			break
		}
	}
	return out, nil
}

func (t *memTx) Commit() error {
	if t.done {
		return errors.New("transaction already finished")
	}
	t.done = true
	s := t.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failCommit {
		s.failCommit = false
		return errors.New("commit failed (test)")
	}
	if t.reset {
		s.model, s.events = NewModel(nil), nil
	}
	merge(s.model, t.Model)
	s.inputs = append(s.inputs, t.inputs...)
	s.events = append(s.events, t.events...)
	for k, v := range t.raws {
		s.raws[k] = v
	}
	for k, v := range t.cursors {
		s.cursors[k] = v
	}
	for k, v := range t.outbox {
		s.outbox[k] = v
	}
	s.inputSeq, s.eventSeq = t.inputSeq, t.eventSeq
	return nil
}

func (t *memTx) Rollback() error { t.done = true; return nil }

// merge copies an overlay's rows into dst.
func merge(dst, overlay *Model) {
	for k, v := range overlay.bots {
		dst.bots[k] = v
	}
	for k, v := range overlay.messages {
		dst.messages[k] = v
	}
	for k, v := range overlay.runs {
		dst.runs[k] = v
	}
	for k, v := range overlay.interrupts {
		dst.interrupts[k] = v
	}
	for k, v := range overlay.artifacts {
		dst.artifacts[k] = v
	}
	for k, v := range overlay.providers {
		dst.providers[k] = v
	}
	for id := range overlay.goneDuties {
		dst.removeDuty(id)
	}
	for k, v := range overlay.duties {
		dst.duties[k] = v
	}
	for k, v := range overlay.windows {
		dst.windows[k] = v
	}
	for k, v := range overlay.sends {
		dst.sends[k] = v
	}
	for k, v := range overlay.groups {
		dst.groups[k] = v
	}
	for k, v := range overlay.notes {
		dst.notes[k] = v
	}
	for k, v := range overlay.deliveries {
		dst.deliveries[k] = v
	}
	for k, v := range overlay.favorites {
		dst.favorites[k] = v
	}
	for k, v := range overlay.updates {
		dst.updates[k] = v
	}
	if overlay.seen != nil {
		s := *overlay.seen
		dst.seen = &s
	}
	for k := range overlay.goneStops {
		delete(dst.stops, k)
		if dst.base != nil {
			dst.goneStops[k] = true
		}
	}
	for k, v := range overlay.stops {
		dst.stops[k] = v
		delete(dst.goneStops, k)
	}
	for k, v := range overlay.suggestions {
		dst.suggestions[k] = v
	}
	for k, v := range overlay.suggestAsks {
		dst.suggestAsks[k] = v
	}
	for k, v := range overlay.keepGoing {
		dst.keepGoing[k] = v
	}
	for k, v := range overlay.chats {
		dst.chats[k] = v
	}
	if dst.base == nil {
		dst.goneDuties = map[string]bool{} // a full model has nothing below it to hide
	}
}
