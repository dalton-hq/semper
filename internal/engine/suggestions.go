package engine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/suggest"
)

// Suggested tasks (DECISIONS 260 to 265): what an
// agent suggests it could take on next. An agent that calls Semper suggests
// through semper_suggest, a raw entry like every call; an agent Semper
// messages answers a Suggest tasks send in lines the reducer reads from its
// reply. Start is a send that names the suggestion, Dismiss a local command.
// Every row comes from inputs, so a replay rebuilds them. Nothing is ever
// started on its own.

// CommandSuggestionDismiss dismisses one suggestion in Semper.
const CommandSuggestionDismiss = "suggestion_dismiss"

// Suggestion states.
const (
	SuggestionOpen      = "open"
	SuggestionStarted   = "started"
	SuggestionDismissed = "dismissed"
)

// Where a suggestion came from.
const (
	SuggestFromTool  = "tool"  // the agent called semper_suggest
	SuggestFromReply = "reply" // read from its reply to a Suggest tasks send
)

// Suggest ask states: how a Suggest tasks send was answered.
const (
	AskAsked    = "asked"     // sent; no answer read yet
	AskRead     = "read"      // it brought suggestions
	AskOwnWords = "own_words" // the agent answered, with no line Semper reads
	AskNotSent  = "not_sent"  // the send was refused
)

// Event types.
const (
	EvSuggestionRecorded  = "suggestion.recorded"  // new, or the same title again
	EvSuggestionStarted   = "suggestion.started"   // a send started it
	EvSuggestionUpdated   = "suggestion.updated"   // its start's run, or its start refused
	EvSuggestionDismissed = "suggestion.dismissed" // by the person, in Semper
	EvSuggestAskUpdated   = "suggest_ask.updated"
)

// ErrSuggestionClosed refuses a Start or a Dismiss of a suggestion that is no
// longer open.
var ErrSuggestionClosed = errors.New("the suggestion is not open")

// SuggestionRow is one row of suggestions.
type SuggestionRow struct {
	ID       string      `json:"id"`
	Provider provider.ID `json:"provider"`
	BotID    string      `json:"bot_id"`
	Title    string      `json:"title"`
	Why      string      `json:"why,omitempty"`
	// For is the other agent the task is for, by the name the agent gave
	// (DECISIONS 307): untrusted words. Empty when the task is its own.
	For    string `json:"for,omitempty"`
	Source string `json:"source"`
	// EntryID and RunID are the call or the reply it came from, the newest
	// when the same title came again.
	EntryID string `json:"entry_id"`
	RunID   string `json:"run_id,omitempty"`
	// Author is the group chat member who wrote it; empty elsewhere.
	Author   string    `json:"author,omitempty"`
	State    string    `json:"state"`
	At       time.Time `json:"at"`
	InputSeq int64     `json:"input_seq"`
	// Place is its place among the tasks of the entry that first suggested it.
	Place int `json:"place"`
	// A started one: when, the send that started it, and the run it landed in.
	StartedAt  *time.Time `json:"started_at,omitempty"`
	StartNonce string     `json:"start_nonce,omitempty"`
	StartRunID string     `json:"start_run_id,omitempty"`
	// StartError is why the last Start was refused: it is open again.
	StartError  string     `json:"start_error,omitempty"`
	DismissedAt *time.Time `json:"dismissed_at,omitempty"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

// SuggestAskRow is one Suggest tasks the person sent, and how it was answered.
type SuggestAskRow struct {
	Nonce    string      `json:"nonce"`
	Provider provider.ID `json:"provider"`
	BotID    string      `json:"bot_id"`
	RunID    string      `json:"run_id,omitempty"`
	State    string      `json:"state"`
	Found    int         `json:"found"`
	// Reading: its run has had nothing newer from the person, so the agent's
	// messages there are its reply.
	Reading   bool      `json:"reading"`
	AskedAt   time.Time `json:"asked_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// suggestSent records what a send does for suggestions: a Suggest tasks send
// opens an ask; a Start starts its suggestion. The API checked both first.
func (r *reducer) suggestSent(c *CommandInput) {
	if c.Suggest {
		a := SuggestAskRow{Nonce: c.Nonce, Provider: r.in.Provider, BotID: r.in.BotID, State: AskAsked, Reading: true,
			AskedAt: r.in.At, UpdatedAt: r.in.At}
		r.emit(Event{Type: EvSuggestAskUpdated, SuggestAsk: &a, Reason: "asked"})
	}
	if c.SuggestionID == "" {
		return
	}
	s, ok := r.m.Suggestion(c.SuggestionID)
	// A task for another agent starts with whichever agent the person sends it to.
	own := s.Provider == r.in.Provider && s.BotID == r.in.BotID
	if !ok || s.State != SuggestionOpen || (!own && s.For == "") {
		return
	}
	at := r.in.At
	s.State, s.StartedAt, s.StartNonce, s.StartRunID, s.StartError, s.UpdatedAt = SuggestionStarted, &at, c.Nonce, "", "", at
	r.emit(Event{Type: EvSuggestionStarted, Suggestion: &s})
}

// suggestJoined notes the run a send landed in, for its ask or its
// suggestion, and ends the reply of any other ask in that run: the person
// spoke again. sent is nil for a message typed elsewhere: one with the words
// for lines, in an agent Semper reads replies of, is an ask of its own
// (DECISIONS 261).
func (r *reducer) suggestJoined(f fact.Fact, entryID string, sent *SendRow, runID string) {
	for _, a := range r.m.SuggestAsksOf(r.in.Provider, r.in.BotID) {
		if a.RunID == runID && a.Reading && (sent == nil || a.Nonce != sent.Nonce) {
			a.Reading, a.UpdatedAt = false, r.in.At
			r.emit(Event{Type: EvSuggestAskUpdated, SuggestAsk: &a, Reason: "replied"})
		}
	}
	if sent == nil {
		if Echoes(r.in.Provider) {
			return
		}
		if strings.Contains(f.Text, suggest.Prompt(false)) {
			a := SuggestAskRow{Nonce: TypedAsk(entryID), Provider: r.in.Provider, BotID: r.in.BotID, RunID: runID, State: AskAsked,
				Reading: true, AskedAt: f.At, UpdatedAt: r.in.At}
			if old, ok := r.m.SuggestAsk(a.Nonce); !ok || old.RunID != runID {
				r.emit(Event{Type: EvSuggestAskUpdated, SuggestAsk: &a, Reason: "typed"})
			}
		}
		if s, ok := r.typedStart(f.Text); ok {
			at := f.At
			s.State, s.StartedAt, s.StartRunID, s.StartError, s.UpdatedAt = SuggestionStarted, &at, runID, "", r.in.At
			r.emit(Event{Type: EvSuggestionStarted, Suggestion: &s, Reason: "typed"})
		}
		return
	}
	if a, ok := r.m.SuggestAsk(sent.Nonce); ok && sent.Suggest && a.RunID == "" {
		a.RunID, a.UpdatedAt = runID, r.in.At
		r.emit(Event{Type: EvSuggestAskUpdated, SuggestAsk: &a, Reason: "joined"})
	}
	if s, ok := r.m.Suggestion(sent.SuggestionID); ok && sent.SuggestionID != "" && s.StartNonce == sent.Nonce && s.StartRunID == "" {
		s.StartRunID, s.UpdatedAt = runID, r.in.At
		r.emit(Event{Type: EvSuggestionUpdated, Suggestion: &s, Reason: "joined"})
	}
}

// suggestMoved follows a send to the run where the agent picked it up
// (DECISIONS 306): a Suggest tasks ask, and the task a Start sent.
func (r *reducer) suggestMoved(nonce, runID string) {
	if a, ok := r.m.SuggestAsk(nonce); ok && a.RunID != runID {
		a.RunID, a.UpdatedAt = runID, r.in.At
		r.emit(Event{Type: EvSuggestAskUpdated, SuggestAsk: &a, Reason: "picked up"})
	}
	s, _ := r.m.Send(nonce)
	if g, ok := r.m.Suggestion(s.SuggestionID); ok && s.SuggestionID != "" && g.StartNonce == nonce && g.StartRunID != runID {
		g.StartRunID, g.UpdatedAt = runID, r.in.At
		r.emit(Event{Type: EvSuggestionUpdated, Suggestion: &g, Reason: "picked up"})
	}
}

// replySuggestions reads the tasks in an agent's reply to a Suggest tasks
// send: a bot message in the run the send landed in, before the person spoke
// again there. An agent that calls Semper answers through the tool instead,
// so its messages are never read.
func (r *reducer) replySuggestions(f fact.Fact, entryID, runID string) {
	if f.Kind != fact.BotMessage || runID == "" || Echoes(r.in.Provider) {
		return
	}
	a, ok := r.readingAsk(runID)
	if !ok {
		return
	}
	tasks := suggest.Read(f.Text)
	found := 0
	for i, t := range tasks {
		if r.suggestion(entryID, i, fact.Suggestion{Title: t.Title, Why: t.Why}, SuggestFromReply, f.Author, runID, f.At) {
			found++
		}
	}
	switch {
	case found > 0:
		a.State, a.Found = AskRead, a.Found+found
	case len(tasks) == 0 && a.State == AskAsked && f.Ask == nil && strings.TrimSpace(f.Text) != "":
		a.State = AskOwnWords
	default:
		return
	}
	a.UpdatedAt = r.in.At
	r.emit(Event{Type: EvSuggestAskUpdated, SuggestAsk: &a, Reason: "reply"})
}

// typedStart is the open suggestion a message typed elsewhere starts: its
// words are Start's for that title. The longest title wins.
func (r *reducer) typedStart(text string) (SuggestionRow, bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(text), suggest.StartPrefix)
	if !ok {
		return SuggestionRow{}, false
	}
	var best SuggestionRow
	found := false
	for _, s := range r.m.SuggestionsOf(r.in.Provider, r.in.BotID) {
		after, ok := strings.CutPrefix(rest, s.Title)
		if s.State != SuggestionOpen || s.For != "" || !ok || (after != "" && after[0] != '.' && after[0] != ' ') {
			continue
		}
		if !found || len(s.Title) > len(best.Title) {
			best, found = s, true
		}
	}
	return best, found
}

// TypedAsk is the key of an ask typed outside Semper: its message's entry.
func TypedAsk(entryID string) string { return "entry:" + entryID }

// readingAsk is the newest ask whose reply is read in this run.
func (r *reducer) readingAsk(runID string) (SuggestAskRow, bool) {
	var best SuggestAskRow
	found := false
	for _, a := range r.m.SuggestAsksOf(r.in.Provider, r.in.BotID) {
		if a.RunID != runID || !a.Reading || a.State == AskNotSent {
			continue
		}
		if !found || a.AskedAt.After(best.AskedAt) || (a.AskedAt.Equal(best.AskedAt) && a.Nonce > best.Nonce) {
			best, found = a, true
		}
	}
	return best, found
}

// toolSuggestions records the tasks an agent sent through semper_suggest,
// and answers its newest Suggest tasks that waits for one.
func (r *reducer) toolSuggestions(f fact.Fact, entryID, runID string) {
	if len(f.Suggestions) == 0 {
		return
	}
	found := 0
	for i, t := range f.Suggestions {
		if r.suggestion(entryID, i, t, SuggestFromTool, f.Author, runID, f.At) {
			found++
		}
	}
	if found == 0 {
		return
	}
	var best SuggestAskRow
	ok := false
	for _, a := range r.m.SuggestAsksOf(r.in.Provider, r.in.BotID) {
		if a.State != AskAsked && a.State != AskOwnWords {
			continue
		}
		if !ok || a.AskedAt.After(best.AskedAt) || (a.AskedAt.Equal(best.AskedAt) && a.Nonce > best.Nonce) {
			best, ok = a, true
		}
	}
	if !ok {
		return
	}
	best.State, best.Found, best.UpdatedAt = AskRead, best.Found+found, r.in.At
	r.emit(Event{Type: EvSuggestAskUpdated, SuggestAsk: &best, Reason: "tool"})
}

// suggestion records the n-th task of an entry and reports whether it is new
// to the agent's open suggestions. The same entry seen again updates its row;
// an open suggestion with the same title, for the same agent, takes the newer
// words in place.
func (r *reducer) suggestion(entryID string, n int, t fact.Suggestion, source, author, runID string, at time.Time) bool {
	title, why, other := suggest.Text(t.Title, suggest.MaxTitle), suggest.Text(t.Why, suggest.MaxWhy), suggest.Text(t.For, suggest.MaxFor)
	if title == "" {
		return false
	}
	p, bot := r.in.Provider, r.in.BotID
	id := ID("sug", string(p), bot, entryID, strconv.Itoa(n))
	if cur, ok := r.m.Suggestion(id); ok {
		if cur.State == SuggestionOpen && (cur.Title != title || cur.Why != why || cur.For != other) {
			cur.Title, cur.Why, cur.For, cur.UpdatedAt = title, why, other, r.in.At
			r.emit(Event{Type: EvSuggestionRecorded, Suggestion: &cur, Reason: "changed"})
		}
		return false
	}
	key := suggest.Key(title)
	for _, cur := range r.m.SuggestionsOf(p, bot) {
		if cur.State != SuggestionOpen || suggest.Key(cur.Title) != key || suggest.Key(cur.For) != suggest.Key(other) {
			continue
		}
		next := cur
		next.Title, next.Why, next.For, next.Source, next.EntryID, next.RunID, next.Author = title, why, other, source, entryID, runID, author
		next.At = later(cur.At, at)
		if next.Title == cur.Title && next.Why == cur.Why && next.For == cur.For && next.Source == cur.Source && next.EntryID == cur.EntryID &&
			next.RunID == cur.RunID && next.Author == cur.Author && next.At.Equal(cur.At) {
			return false
		}
		next.UpdatedAt = r.in.At
		r.emit(Event{Type: EvSuggestionRecorded, Suggestion: &next, Reason: "again"})
		return true
	}
	s := SuggestionRow{ID: id, Provider: p, BotID: bot, Title: title, Why: why, For: other, Source: source, EntryID: entryID, RunID: runID,
		Author: author, State: SuggestionOpen, At: at, InputSeq: r.in.Seq, Place: n, UpdatedAt: r.in.At}
	r.emit(Event{Type: EvSuggestionRecorded, Suggestion: &s})
	return true
}

// suggestSendResult puts a refused Start back, with why, and marks a refused
// Suggest tasks as not sent.
func (r *reducer) suggestSendResult(s SendRow, o *OutboxInput) {
	if o.Result != SendRejected {
		return
	}
	if a, ok := r.m.SuggestAsk(s.Nonce); ok && s.Suggest && a.State != AskNotSent {
		a.State, a.Reading, a.UpdatedAt = AskNotSent, false, r.in.At
		r.emit(Event{Type: EvSuggestAskUpdated, SuggestAsk: &a, Reason: "refused"})
	}
	if sug, ok := r.m.Suggestion(s.SuggestionID); ok && s.SuggestionID != "" && sug.State == SuggestionStarted && sug.StartNonce == s.Nonce {
		why := strings.TrimSpace(o.Error)
		if why == "" {
			why = "The message was not sent."
		}
		sug.State, sug.StartedAt, sug.StartNonce, sug.StartRunID, sug.StartError, sug.UpdatedAt = SuggestionOpen, nil, "", "", why, r.in.At
		r.emit(Event{Type: EvSuggestionUpdated, Suggestion: &sug, Reason: "start refused"})
	}
}

// dismissSuggestion dismisses an open suggestion. Anything else changes nothing.
func (r *reducer) dismissSuggestion(c *CommandInput) {
	s, ok := r.m.Suggestion(c.SuggestionID)
	if !ok || s.State != SuggestionOpen {
		return
	}
	at := r.in.At
	s.State, s.DismissedAt, s.UpdatedAt = SuggestionDismissed, &at, at
	r.emit(Event{Type: EvSuggestionDismissed, Suggestion: &s})
}

// RecordSuggestionDismiss records a Dismiss and returns the suggestion as it
// is after the commit: ErrNotFound for none, ErrSuggestionClosed for one that
// is started or dismissed already.
func (w *Writer) RecordSuggestionDismiss(ctx context.Context, c CommandInput) (SuggestionRow, error) {
	if c.Kind != CommandSuggestionDismiss || c.SuggestionID == "" {
		return SuggestionRow{}, fmt.Errorf("record dismiss: %q is not a suggestion dismiss", c.Kind)
	}
	var out SuggestionRow
	err := w.submit(ctx, job{fn: func(tx Tx, at time.Time, evs *[]Event) error {
		s, ok := tx.Suggestion(c.SuggestionID)
		switch {
		case !ok:
			if err := tx.Err(); err != nil {
				return err
			}
			return fmt.Errorf("suggestion %s: %w", c.SuggestionID, ErrNotFound)
		case s.State != SuggestionOpen:
			out = s
			return fmt.Errorf("suggestion %s is %s: %w", c.SuggestionID, s.State, ErrSuggestionClosed)
		}
		in := Input{At: at, Kind: InputCommand, Provider: s.Provider, BotID: s.BotID, Command: &c}
		if err := record(tx, in, evs); err != nil {
			return fmt.Errorf("record %s: %w", c.Kind, err)
		}
		out, _ = tx.Suggestion(c.SuggestionID)
		return tx.Err()
	}})
	return out, err
}

// ---- the model ----

func (m *Model) Suggestion(id string) (SuggestionRow, bool) {
	if s, ok := m.suggestions[id]; ok {
		return s, true
	}
	if m.base != nil {
		return m.base.Suggestion(id)
	}
	return SuggestionRow{}, false
}

// SuggestionsOf lists an agent's suggestions, every state, by time then id.
func (m *Model) SuggestionsOf(p provider.ID, botID string) []SuggestionRow {
	byID := map[string]SuggestionRow{}
	if m.base != nil {
		for _, s := range m.base.SuggestionsOf(p, botID) {
			byID[s.ID] = s
		}
	}
	for id, s := range m.suggestions {
		if s.Provider == p && s.BotID == botID {
			byID[id] = s
		}
	}
	out := make([]SuggestionRow, 0, len(byID))
	for _, s := range byID {
		out = append(out, s)
	}
	SortSuggestions(out)
	return out
}

// SortSuggestions orders suggestions oldest first, by when they were first
// suggested (the input), then in the agent's own order, then by id.
func SortSuggestions(list []SuggestionRow) {
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].InputSeq != list[j].InputSeq {
			return list[i].InputSeq < list[j].InputSeq
		}
		if list[i].Place != list[j].Place {
			return list[i].Place < list[j].Place
		}
		return list[i].ID < list[j].ID
	})
}

func (m *Model) SuggestAsk(nonce string) (SuggestAskRow, bool) {
	if a, ok := m.suggestAsks[nonce]; ok {
		return a, true
	}
	if m.base != nil {
		return m.base.SuggestAsk(nonce)
	}
	return SuggestAskRow{}, false
}

// SuggestAsksOf lists an agent's Suggest tasks sends, oldest first.
func (m *Model) SuggestAsksOf(p provider.ID, botID string) []SuggestAskRow {
	byNonce := map[string]SuggestAskRow{}
	if m.base != nil {
		for _, a := range m.base.SuggestAsksOf(p, botID) {
			byNonce[a.Nonce] = a
		}
	}
	for n, a := range m.suggestAsks {
		if a.Provider == p && a.BotID == botID {
			byNonce[n] = a
		}
	}
	out := make([]SuggestAskRow, 0, len(byNonce))
	for _, a := range byNonce {
		out = append(out, a)
	}
	sortAsks(out)
	return out
}

func sortAsks(list []SuggestAskRow) {
	sort.SliceStable(list, func(i, j int) bool {
		if !list[i].AskedAt.Equal(list[j].AskedAt) {
			return list[i].AskedAt.Before(list[j].AskedAt)
		}
		return list[i].Nonce < list[j].Nonce
	})
}

// ---- SQLite (migrations 0028 and 0032) ----

const suggestionCols = `id, provider, bot_id, title, why, source, entry_id, run_id, author, state, at, input_seq, place,
	started_at, start_nonce, start_run_id, start_error, dismissed_at, updated_at, for_agent`

func scanSuggestion(sc interface{ Scan(...any) error }) (SuggestionRow, error) {
	var s SuggestionRow
	var p string
	var runID, nonce, startRun, startErr sql.NullString
	var started, dismissed sql.NullInt64
	var at, updated int64
	if err := sc.Scan(&s.ID, &p, &s.BotID, &s.Title, &s.Why, &s.Source, &s.EntryID, &runID, &s.Author, &s.State, &at, &s.InputSeq, &s.Place,
		&started, &nonce, &startRun, &startErr, &dismissed, &updated, &s.For); err != nil {
		return SuggestionRow{}, err
	}
	s.Provider, s.RunID, s.StartNonce, s.StartRunID, s.StartError = provider.ID(p), runID.String, nonce.String, startRun.String, startErr.String
	s.At, s.UpdatedAt = fromMs(at), fromMs(updated)
	if started.Valid {
		t := fromMs(started.Int64)
		s.StartedAt = &t
	}
	if dismissed.Valid {
		t := fromMs(dismissed.Int64)
		s.DismissedAt = &t
	}
	return s, nil
}

func (t *sqlTx) Suggestion(id string) (SuggestionRow, bool) {
	s, err := scanSuggestion(t.tx.QueryRowContext(t.ctx, `SELECT `+suggestionCols+` FROM suggestions WHERE id = ?`, id))
	return s, t.found(err)
}

func (t *sqlTx) SuggestionsOf(p provider.ID, botID string) []SuggestionRow {
	out, err := queryAll(t.ctx, t.tx, `SELECT `+suggestionCols+` FROM suggestions WHERE provider = ? AND bot_id = ?`, scanSuggestion, p, botID)
	t.fail(err)
	SortSuggestions(out)
	return out
}

func (t *sqlTx) applySuggestion(s *SuggestionRow) error {
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO suggestions (`+suggestionCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET title = excluded.title, why = excluded.why, source = excluded.source, entry_id = excluded.entry_id,
		run_id = excluded.run_id, author = excluded.author, state = excluded.state, at = excluded.at, started_at = excluded.started_at,
		start_nonce = excluded.start_nonce, start_run_id = excluded.start_run_id, start_error = excluded.start_error,
		dismissed_at = excluded.dismissed_at, updated_at = excluded.updated_at, for_agent = excluded.for_agent`,
		s.ID, s.Provider, s.BotID, s.Title, s.Why, s.Source, s.EntryID, nullStr(s.RunID), s.Author, s.State, ms(s.At), s.InputSeq, s.Place,
		msPtr(s.StartedAt), nullStr(s.StartNonce), nullStr(s.StartRunID), nullStr(s.StartError), msPtr(s.DismissedAt), ms(s.UpdatedAt), s.For)
	return err
}

const suggestAskCols = `nonce, provider, bot_id, run_id, state, found, reading, asked_at, updated_at`

func scanSuggestAsk(sc interface{ Scan(...any) error }) (SuggestAskRow, error) {
	var a SuggestAskRow
	var p string
	var runID sql.NullString
	var reading int
	var asked, updated int64
	if err := sc.Scan(&a.Nonce, &p, &a.BotID, &runID, &a.State, &a.Found, &reading, &asked, &updated); err != nil {
		return SuggestAskRow{}, err
	}
	a.Provider, a.RunID, a.Reading, a.AskedAt, a.UpdatedAt = provider.ID(p), runID.String, reading == 1, fromMs(asked), fromMs(updated)
	return a, nil
}

func (t *sqlTx) SuggestAsk(nonce string) (SuggestAskRow, bool) {
	a, err := scanSuggestAsk(t.tx.QueryRowContext(t.ctx, `SELECT `+suggestAskCols+` FROM suggest_asks WHERE nonce = ?`, nonce))
	return a, t.found(err)
}

func (t *sqlTx) SuggestAsksOf(p provider.ID, botID string) []SuggestAskRow {
	out, err := queryAll(t.ctx, t.tx, `SELECT `+suggestAskCols+` FROM suggest_asks WHERE provider = ? AND bot_id = ?`, scanSuggestAsk, p, botID)
	t.fail(err)
	sortAsks(out)
	return out
}

func (t *sqlTx) applySuggestAsk(a *SuggestAskRow) error {
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO suggest_asks (`+suggestAskCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (nonce) DO UPDATE SET run_id = excluded.run_id, state = excluded.state, found = excluded.found,
		reading = excluded.reading, updated_at = excluded.updated_at`,
		a.Nonce, a.Provider, a.BotID, nullStr(a.RunID), a.State, a.Found, boolInt(a.Reading), ms(a.AskedAt), ms(a.UpdatedAt))
	return err
}

func loadSuggestions(ctx context.Context, q Queryer, m *Model) error {
	ss, err := queryAll(ctx, q, `SELECT `+suggestionCols+` FROM suggestions`, scanSuggestion)
	if err != nil {
		return fmt.Errorf("suggestions: %w", err)
	}
	for i := range ss {
		m.Apply(Event{Suggestion: &ss[i]})
	}
	as, err := queryAll(ctx, q, `SELECT `+suggestAskCols+` FROM suggest_asks`, scanSuggestAsk)
	if err != nil {
		return fmt.Errorf("suggest_asks: %w", err)
	}
	for i := range as {
		m.Apply(Event{SuggestAsk: &as[i]})
	}
	return nil
}

// ListSuggestions returns what the apps show: every open suggestion, and
// those started since since, oldest first.
func ListSuggestions(ctx context.Context, q Queryer, since time.Time) ([]SuggestionRow, error) {
	out, err := queryAll(ctx, q, `SELECT `+suggestionCols+` FROM suggestions
		WHERE state = 'open' OR (state = 'started' AND started_at >= ?)`, scanSuggestion, ms(since))
	if err != nil {
		return nil, fmt.Errorf("suggestions: %w", err)
	}
	SortSuggestions(out)
	return out, nil
}

// SuggestionByID returns one suggestion, any state.
func SuggestionByID(ctx context.Context, q Queryer, id string) (SuggestionRow, bool, error) {
	s, err := scanSuggestion(q.QueryRowContext(ctx, `SELECT `+suggestionCols+` FROM suggestions WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return SuggestionRow{}, false, nil
	}
	return s, err == nil, err
}

// LatestSuggestAsks returns each agent's newest Suggest tasks.
func LatestSuggestAsks(ctx context.Context, q Queryer) ([]SuggestAskRow, error) {
	all, err := queryAll(ctx, q, `SELECT `+suggestAskCols+` FROM suggest_asks a
		WHERE asked_at = (SELECT MAX(asked_at) FROM suggest_asks b WHERE b.provider = a.provider AND b.bot_id = a.bot_id)`, scanSuggestAsk)
	if err != nil {
		return nil, fmt.Errorf("suggest_asks: %w", err)
	}
	sortAsks(all)
	newest := map[string]int{}
	var out []SuggestAskRow
	for _, a := range all {
		k := botKey(a.Provider, a.BotID)
		if i, ok := newest[k]; ok {
			out[i] = a // the larger nonce of two asked in the same millisecond
			continue
		}
		newest[k] = len(out)
		out = append(out, a)
	}
	return out, nil
}
