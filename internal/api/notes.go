package api

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/secrets"
)

// Pinned notes (DECISIONS 110). Pinning and
// removing are command inputs; a note goes above the next message Semper
// sends to each agent in its scope, once each. Nothing here sends anything.

const maxNoteText = 1000

// NoteRecorder records a note command (the writer's RecordNote).
type NoteRecorder interface {
	RecordNote(ctx context.Context, c engine.CommandInput) (engine.NoteRow, error)
}

// NoteRecorderFunc is a NoteRecorder.
type NoteRecorderFunc func(ctx context.Context, c engine.CommandInput) (engine.NoteRow, error)

func (f NoteRecorderFunc) RecordNote(ctx context.Context, c engine.CommandInput) (engine.NoteRow, error) {
	return f(ctx, c)
}

var noteScopes = map[semperv1.NoteScope]string{
	semperv1.NoteScope_NOTE_SCOPE_EVERYONE: engine.NoteEveryone,
	semperv1.NoteScope_NOTE_SCOPE_GROUP:    engine.NoteGroup,
	semperv1.NoteScope_NOTE_SCOPE_AGENTS:   engine.NoteAgents,
}

var noteDeliveryStates = map[string]semperv1.NoteDeliveryState{
	engine.NoteQueued:    semperv1.NoteDeliveryState_NOTE_DELIVERY_STATE_QUEUED,
	engine.NoteDelivered: semperv1.NoteDeliveryState_NOTE_DELIVERY_STATE_DELIVERED,
	engine.NoteRejected:  semperv1.NoteDeliveryState_NOTE_DELIVERY_STATE_REJECTED,
	engine.NoteUnknown:   semperv1.NoteDeliveryState_NOTE_DELIVERY_STATE_UNKNOWN,
}

// approxTokens is a note's size as the composer and the notes list say it:
// about a quarter of its characters.
func approxTokens(text string) int32 {
	return int32((utf8.RuneCountInString(text) + 3) / 4)
}

func toNote(n engine.NoteRow, ds []engine.NoteDeliveryRow) *semperv1.Note {
	out := &semperv1.Note{Id: n.ID, Text: n.Text, GroupId: n.GroupID, BotKeys: n.BotKeys, Until: tsPtr(n.Until), PinnedAt: ts(n.PinnedAt),
		RemovedAt: tsPtr(n.RemovedAt), RemovedWhy: n.RemovedWhy, ApproxTokens: approxTokens(n.Text)}
	for k, v := range noteScopes {
		if v == n.Scope {
			out.Scope = k
		}
	}
	for _, d := range ds {
		out.Deliveries = append(out.Deliveries, &semperv1.NoteDelivery{BotKey: BotKey(d.Provider, d.BotID), How: "message", At: ts(d.At),
			State: noteDeliveryStates[d.State]})
	}
	return out
}

// activeNotes reads the notes still pinned, newest first, with their deliveries.
func activeNotes(ctx context.Context, q engine.Queryer) ([]*semperv1.Note, error) {
	rows, err := engine.ActiveNotes(ctx, q)
	if err != nil {
		return nil, internal("notes", err)
	}
	out := make([]*semperv1.Note, 0, len(rows))
	for _, n := range rows {
		ds, err := engine.NoteDeliveriesOf(ctx, q, n.ID)
		if err != nil {
			return nil, internal("note deliveries", err)
		}
		out = append(out, toNote(n, ds))
	}
	return out, nil
}

// noteEntity is a note after an event, for WatchEvents: the note itself, or
// the note a delivery belongs to, with every delivery it has now.
func (s *Service) noteEntity(ctx context.Context, e engine.Event) *semperv1.Note {
	q := steady{s.opt.Reader}
	id := ""
	if e.Note != nil {
		id = e.Note.ID
	} else if e.NoteDelivery != nil {
		id = e.NoteDelivery.NoteID
	}
	n, ok, err := engine.NoteByID(ctx, q, id)
	if err != nil || !ok {
		if e.Note == nil {
			s.opt.Logger.Warn("note event without its note", "seq", e.Seq, "err", err)
			return nil
		}
		n = *e.Note
	}
	ds, err := engine.NoteDeliveriesOf(ctx, q, id)
	if err != nil {
		s.opt.Logger.Warn("note event without deliveries", "seq", e.Seq, "err", err)
	}
	return toNote(n, ds)
}

func errNoNotes() error {
	return refuse(connect.CodeUnimplemented, "Notes cannot be pinned in this Semper.")
}

// PinNote checks a note and records it as a command. Its id is
// id("note", command id). Nothing is sent: each agent gets the note with
// the next message sent to it from Semper.
func (s *Service) PinNote(ctx context.Context, req *connect.Request[semperv1.PinNoteRequest]) (*connect.Response[semperv1.PinNoteResponse], error) {
	if s.opt.Notes == nil {
		return nil, errNoNotes()
	}
	m := req.Msg
	text := strings.TrimSpace(m.Text)
	switch n := utf8.RuneCountInString(text); {
	case n == 0:
		return nil, refuse(connect.CodeInvalidArgument, "Write the note first.")
	case n > maxNoteText:
		return nil, refuse(connect.CodeInvalidArgument, "A note has at most 1,000 characters.")
	}
	if secrets.LooksLikeCredential(text, secrets.Default) {
		return nil, refuse(connect.CodeInvalidArgument, "This looks like a password or key. Semper does not send those to agents.")
	}
	c := &engine.NoteCommand{Text: text, Scope: noteScopes[m.Scope]}
	q := steady{s.opt.Reader}
	switch m.Scope {
	case semperv1.NoteScope_NOTE_SCOPE_EVERYONE:
	case semperv1.NoteScope_NOTE_SCOPE_GROUP:
		g, ok, err := engine.GroupByID(ctx, q, m.GroupId)
		switch {
		case err != nil:
			return nil, internal("group", err)
		case !ok:
			return nil, refuse(connect.CodeNotFound, "There is no such group.")
		case g.Archived:
			return nil, refuse(connect.CodeFailedPrecondition, g.Name+" is archived. Restore it to pin a note for it.")
		}
		c.GroupID = g.ID
	case semperv1.NoteScope_NOTE_SCOPE_AGENTS:
		keys, err := s.noteAgents(ctx, m.BotKeys)
		if err != nil {
			return nil, err
		}
		c.BotKeys = keys
	default:
		return nil, refuse(connect.CodeInvalidArgument, "Say who the note is for: everyone, a group or agents.")
	}
	if m.Until != nil {
		until := m.Until.AsTime()
		if !until.After(s.opt.Now()) {
			return nil, refuse(connect.CodeInvalidArgument, "An end date must be in the future.")
		}
		c.Until = &until
	}
	cmd, err := newNonce()
	if err != nil {
		return nil, internal("command id", err)
	}
	c.ID = engine.ID("note", cmd)
	n, err := s.opt.Notes.RecordNote(ctx, engine.CommandInput{Kind: engine.CommandNotePin, Note: c})
	if err != nil {
		return nil, noteRefusal(err)
	}
	return connect.NewResponse(&semperv1.PinNoteResponse{Note: toNote(n, nil)}), nil
}

// noteAgents checks 1 to 10 agents Semper knows, each once.
func (s *Service) noteAgents(ctx context.Context, keys []string) ([]string, error) {
	switch {
	case len(keys) == 0:
		return nil, refuse(connect.CodeInvalidArgument, "Pick at least one agent.")
	case len(keys) > engine.MaxBatch:
		return nil, refuse(connect.CodeInvalidArgument, "A note is for at most 10 agents. Pin it for everyone instead.")
	}
	seen := map[string]bool{}
	var out []string
	for _, k := range keys {
		p, id, ok := SplitBotKey(k)
		if !ok {
			return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("agent %q must be provider:id", k))
		}
		if seen[k] {
			continue
		}
		seen[k] = true
		_, known, err := engine.BotByID(ctx, steady{s.opt.Reader}, p, id)
		if err != nil {
			return nil, internal("agent", err)
		}
		if !known {
			return nil, refuse(connect.CodeNotFound, "Semper does not know the agent "+k+".")
		}
		out = append(out, k)
	}
	return out, nil
}

// RemoveNote removes a note: it no longer goes with messages.
func (s *Service) RemoveNote(ctx context.Context, req *connect.Request[semperv1.RemoveNoteRequest]) (*connect.Response[semperv1.RemoveNoteResponse], error) {
	if s.opt.Notes == nil {
		return nil, errNoNotes()
	}
	n, err := s.opt.Notes.RecordNote(ctx, engine.CommandInput{Kind: engine.CommandNoteRemove, Note: &engine.NoteCommand{ID: req.Msg.NoteId}})
	if err != nil {
		return nil, noteRefusal(err)
	}
	ds, err := engine.NoteDeliveriesOf(ctx, steady{s.opt.Reader}, n.ID)
	if err != nil {
		return nil, internal("note deliveries", err)
	}
	return connect.NewResponse(&semperv1.RemoveNoteResponse{Note: toNote(n, ds)}), nil
}

// noteRefusal turns the writer's refusals into one plain sentence.
func noteRefusal(err error) error {
	switch {
	case errors.Is(err, engine.ErrTooManyNotes):
		return refuse(connect.CodeFailedPrecondition, "At most 10 notes can be pinned at once. Remove one first.")
	case errors.Is(err, engine.ErrNotesTooLong):
		return refuse(connect.CodeFailedPrecondition, "Pinned notes hold at most 4,000 characters in all. Shorten this one or remove another.")
	case errors.Is(err, engine.ErrNotFound):
		return refuse(connect.CodeNotFound, "There is no such note.")
	}
	return internal("pin the note", err)
}

// checkSendNotes refuses a send that names a note its text does not carry.
// Whether the agent should get each note now is checked in the writer.
func checkSendNotes(ctx context.Context, q engine.Queryer, ids []string, text string) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	if len(ids) > engine.MaxNotes {
		return nil, refuse(connect.CodeInvalidArgument, "A message carries at most 10 notes.")
	}
	seen := map[string]bool{}
	var out []string
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		n, ok, err := engine.NoteByID(ctx, q, id)
		switch {
		case err != nil:
			return nil, internal("note", err)
		case !ok || !n.Active():
			return nil, refuse(connect.CodeFailedPrecondition, notesChanged)
		case !strings.Contains(text, n.Text):
			return nil, refuse(connect.CodeInvalidArgument, fmt.Sprintf("The note %q is not in the message.", firstWords(n.Text)))
		}
		out = append(out, id)
	}
	return out, nil
}

const notesChanged = "The notes changed since you looked. Look again."

func firstWords(s string) string {
	if utf8.RuneCountInString(s) <= 40 {
		return s
	}
	return strings.TrimSpace(string([]rune(s)[:40])) + "…"
}

// everyone is every agent that is not gone and not a provider group, with
// what a message to it would do now: who "Send to everyone" reaches.
func (s *Service) everyone(ctx context.Context, q engine.Queryer) ([]*semperv1.GroupMember, error) {
	w, err := s.groupWorld(ctx, q)
	if err != nil {
		return nil, err
	}
	bots, err := engine.AllBots(ctx, q)
	if err != nil {
		return nil, internal("agents", err)
	}
	out := []*semperv1.GroupMember{}
	for _, b := range bots {
		if b.Gone || b.IsGroup {
			continue
		}
		out = append(out, s.member(w, BotKey(b.Provider, b.BotID)))
	}
	return out, nil
}
