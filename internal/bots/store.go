package bots

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/dalton-hq/semper/internal/askmodel"
	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/semperbot/normalize"
)

// States of a session.
const (
	idle    = "idle"
	working = "working" // the runner goes on with it, after a restart too
	waiting = "waiting" // a question or an approval waits for the person
)

// session is one conversation with the model.
type session struct {
	ID, BotID, ChatID, Title string
	Job                      bool // a scheduled run: its chat has one session per run
	State                    string
	Setup                    setup
	Calls                    []call // the last turn's, until their results went to the model
	Said                     []word // what the model has not been told yet
	Container                string
	Turns                    int
	MemorySeen               int64 // the version of the bot's note the model was given last (memory.go)
	CreatedAt, UpdatedAt     time.Time
}

// setup is what the model was told when the session began. From then on it
// never changes: Claude ties its thinking to it (DECISIONS 340).
type setup struct {
	Where  string          `json:"where"`
	Model  string          `json:"model"`
	System string          `json:"system"`
	Tools  []askmodel.Tool `json:"tools"`
	Web    bool            `json:"web,omitempty"`
	// Links say which connector's tool each connector tool's name is.
	Links []link `json:"links,omitempty"`
	// takes is which files the model takes now. Not kept: it can change.
	takes provider.AttachLimits
}

// has reports whether the conversation began with a tool.
func (s setup) has(tool string) bool {
	return slices.ContainsFunc(s.Tools, func(t askmodel.Tool) bool { return t.Name == tool })
}

// word is one thing the model has not been told yet.
type word struct {
	Kind string `json:"kind,omitempty"` // empty: the person's own words
	Text string `json:"text"`
	// Files are what the person attached, and For the kind of model they may
	// go to (askmodel.Anthropic, Local or Codex): the one they were sent to.
	Files []fact.Attachment `json:"files,omitempty"`
	For   string            `json:"for,omitempty"`
}

// Semper's own words to the model.
const (
	wordStart = "start" // what a scheduled run begins with
	wordRecap = "recap" // what was said in a chat before
	wordLeft  = "left"  // what a run that ended could not hand over
	// wordAgain sends a model back that stopped with nothing a person can use (again).
	wordAgain = "again"
)

type link struct {
	Name      string `json:"name"` // as the model calls it
	Connector string `json:"connector"`
	Tool      string `json:"tool"`
	Label     string `json:"label"` // as the person reads it
}

// How a call stands.
const (
	callTodo     = "todo"
	callAsking   = "asking"   // its question or approval is open
	callApproved = "approved" // the person said yes: it runs once
	callRunning  = "running"  // it went out, and Semper does not know yet
	callDone     = "done"
)

// call is one tool call of the last turn.
type call struct {
	ID     string          `json:"id"`
	Name   string          `json:"name"`
	Input  json.RawMessage `json:"input"`
	Bad    bool            `json:"bad,omitempty"` // Input was not JSON: kept as a string
	State  string          `json:"state"`
	Entry  string          `json:"entry,omitempty"` // its ask
	Result string          `json:"result,omitempty"`
	Failed bool            `json:"failed,omitempty"`
	// Told: the result says what the person decided. Any other result may
	// hold a tool's words.
	Told bool `json:"told,omitempty"`
	// Asked: on a suggestion or a change of the notes, the question settled
	// just before it.
	Asked *call `json:"asked,omitempty"`
	// Files: what open_file opened, and For the kind of model they may go to.
	Files []fact.Attachment `json:"files,omitempty"`
	For   string            `json:"for,omitempty"`
}

func (c *call) done(result string, failed bool) {
	c.State, c.Result, c.Failed = callDone, result, failed
}

func (s *session) asking() bool {
	for _, c := range s.Calls {
		if c.State == callAsking {
			return true
		}
	}
	return false
}

type store struct {
	w   *sql.DB
	r   queryer
	now func() time.Time
}

// txn is one change to the tables, all of it or none.
type txn struct {
	ctx context.Context
	tx  *sql.Tx
	now time.Time
	n   int // entries written: each gets a time of its own
	// changed are the bots whose entries or state changed.
	changed map[string]bool
}

// change runs fn in one transaction. A context that ended starts none, and
// one that ends later does not cut it off: it is local and takes milliseconds.
func (st *store) change(ctx context.Context, fn func(t *txn) error) (map[string]bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ctx = context.WithoutCancel(ctx)
	tx, err := st.w.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	t := &txn{ctx: ctx, tx: tx, now: st.now().UTC(), changed: map[string]bool{}}
	if err := fn(t); err != nil {
		return nil, err
	}
	return t.changed, tx.Commit()
}

// queryer is a transaction or a pool.
type queryer interface {
	QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row
}

// calm is a read pool whose reads are never interrupted: one cut off half
// way can pin its connection to an old view of the database (api.steady).
type calm struct{ db *sql.DB }

func (c calm) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	return c.db.QueryContext(context.WithoutCancel(ctx), q, args...)
}

func (c calm) QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row {
	return c.db.QueryRowContext(context.WithoutCancel(ctx), q, args...)
}

type scanner interface{ Scan(...any) error }

func rowsOf[T any](ctx context.Context, q queryer, scan func(scanner) (T, error), query string, args ...any) ([]T, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []T
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func msOf(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UnixMilli()
}

func timeOf(n sql.NullInt64) time.Time {
	if !n.Valid {
		return time.Time{}
	}
	return time.UnixMilli(n.Int64).UTC()
}

const botCols = `id, name, job, model, schedule, time_zone, paused, last_due_at, web, sees_bots, connectors, daily_tokens, archived, version, created_at, updated_at`

func scanBot(sc scanner) (Bot, error) {
	var b Bot
	var due, created, updated sql.NullInt64
	var conns string
	err := sc.Scan(&b.ID, &b.Name, &b.Job, &b.Model, &b.Schedule, &b.TimeZone, &b.Paused, &due, &b.Web, &b.SeesBots, &conns, &b.DailyTokens,
		&b.Archived, &b.Version, &created, &updated)
	if err != nil {
		return b, err
	}
	b.LastDueAt, b.CreatedAt, b.UpdatedAt = timeOf(due), timeOf(created), timeOf(updated)
	return b, json.Unmarshal([]byte(conns), &b.Connectors)
}

func botsOf(ctx context.Context, q queryer) ([]Bot, error) {
	return rowsOf(ctx, q, scanBot, `SELECT `+botCols+` FROM semper_bots ORDER BY archived, created_at, id`)
}

// errNoBot is a bot Semper does not have, or that is put away.
const errNoBot = provider.Refused("Semper no longer has this bot.")

func botOf(ctx context.Context, q queryer, id string) (Bot, error) {
	b, err := scanBot(q.QueryRowContext(ctx, `SELECT `+botCols+` FROM semper_bots WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return b, errNoBot
	}
	return b, err
}

func (t *txn) saveBot(b Bot) error {
	if b.Connectors == nil {
		b.Connectors = []string{}
	}
	conns, _ := json.Marshal(b.Connectors)
	t.changed[b.ID] = true
	_, err := t.tx.ExecContext(t.ctx, `INSERT OR REPLACE INTO semper_bots (`+botCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		b.ID, b.Name, b.Job, b.Model, b.Schedule, b.TimeZone, b.Paused, msOf(b.LastDueAt), b.Web, b.SeesBots, string(conns), b.DailyTokens,
		b.Archived, b.Version, msOf(b.CreatedAt), msOf(b.UpdatedAt))
	return err
}

const sessionCols = `id, bot_id, chat_id, title, job, state, setup, calls, said, container, turns, memory_seen, created_at, updated_at`

func scanSession(sc scanner) (session, error) {
	var s session
	var set, calls, said string
	var created, updated sql.NullInt64
	err := sc.Scan(&s.ID, &s.BotID, &s.ChatID, &s.Title, &s.Job, &s.State, &set, &calls, &said, &s.Container, &s.Turns, &s.MemorySeen, &created, &updated)
	if err != nil {
		return s, err
	}
	s.CreatedAt, s.UpdatedAt = timeOf(created), timeOf(updated)
	return s, errors.Join(json.Unmarshal([]byte(set), &s.Setup), json.Unmarshal([]byte(calls), &s.Calls), json.Unmarshal([]byte(said), &s.Said))
}

func sessionOf(ctx context.Context, q queryer, id string) (session, error) {
	return scanSession(q.QueryRowContext(ctx, `SELECT `+sessionCols+` FROM semper_bot_sessions WHERE id = ?`, id))
}

// openSessions are the sessions of a bot, or of every bot, in a state.
func openSessions(ctx context.Context, q queryer, state, botID string) ([]session, error) {
	return rowsOf(ctx, q, scanSession, `SELECT `+sessionCols+` FROM semper_bot_sessions WHERE state = ? AND (? = '' OR bot_id = ?) ORDER BY created_at, id`,
		state, botID, botID)
}

// latest is the session a chat goes on in: its newest.
func latest(ctx context.Context, q queryer, botID, chatID string) (session, bool, error) {
	s, err := scanSession(q.QueryRowContext(ctx, `SELECT `+sessionCols+` FROM semper_bot_sessions WHERE bot_id = ? AND chat_id = ?
		ORDER BY created_at DESC, rowid DESC LIMIT 1`, botID, chatID))
	if errors.Is(err, sql.ErrNoRows) {
		return s, false, nil
	}
	return s, err == nil, err
}

// saveSetup changes what a conversation begins with. Only before it began:
// nothing may be kept of it yet (setup).
func (t *txn) saveSetup(s session) error {
	set, err := json.Marshal(s.Setup)
	if err != nil {
		return err
	}
	_, err = t.tx.ExecContext(t.ctx, `UPDATE semper_bot_sessions SET setup = ? WHERE id = ?`, string(set), s.ID)
	return err
}

func (t *txn) saveSession(s session) error {
	if s.Calls == nil {
		s.Calls = []call{}
	}
	if s.Said == nil {
		s.Said = []word{}
	}
	set, err := json.Marshal(s.Setup)
	if err != nil {
		return err
	}
	calls, err := plain(s.Calls) // an input is shown and sent as it is here
	if err != nil {
		return err
	}
	said, _ := json.Marshal(s.Said)
	t.changed[s.BotID] = true
	_, err = t.tx.ExecContext(t.ctx, `INSERT INTO semper_bot_sessions (`+sessionCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET state = excluded.state, calls = excluded.calls, said = excluded.said, container = excluded.container,
		turns = excluded.turns, memory_seen = excluded.memory_seen, updated_at = excluded.updated_at`,
		s.ID, s.BotID, s.ChatID, s.Title, s.Job, s.State, string(set), string(calls), string(said), s.Container, s.Turns, s.MemorySeen, msOf(s.CreatedAt), t.now.UnixMilli())
	return err
}

// newSession starts a session in a chat. The chat's older conversations are
// never gone on with, so what was kept for the model of the last one goes, its
// setup too; what was said in it stays in the chat. The ones before it were
// emptied when it began.
func (t *txn) newSession(s session) error {
	last, ok, err := latest(t.ctx, t.tx, s.BotID, s.ChatID)
	if err != nil {
		return err
	}
	if ok {
		if _, err := t.tx.ExecContext(t.ctx, `DELETE FROM semper_bot_messages WHERE session_id = ?`, last.ID); err != nil {
			return err
		}
		if _, err := t.tx.ExecContext(t.ctx, `UPDATE semper_bot_sessions SET setup = '{}' WHERE id = ?`, last.ID); err != nil {
			return err
		}
	}
	return t.saveSession(s)
}

func messagesOf(ctx context.Context, q queryer, sessionID string) ([]json.RawMessage, error) {
	return rowsOf(ctx, q, func(sc scanner) (json.RawMessage, error) {
		var body string
		err := sc.Scan(&body)
		return json.RawMessage(body), err
	}, `SELECT body FROM semper_bot_messages WHERE session_id = ? ORDER BY n`, sessionID)
}

// keep adds messages to a session's conversation, from the n-th on.
func (t *txn) keep(sessionID string, n int, msgs []json.RawMessage) error {
	for i, m := range msgs {
		if _, err := t.tx.ExecContext(t.ctx, `INSERT INTO semper_bot_messages (session_id, n, body) VALUES (?, ?, ?)`, sessionID, n+i, string(m)); err != nil {
			return err
		}
	}
	return nil
}

// add writes one new entry of a session and returns its id.
func (t *txn) add(s session, e normalize.Entry) (string, error) {
	var n int
	if err := t.tx.QueryRowContext(t.ctx, `SELECT COUNT(*) FROM semper_bot_entries WHERE bot_id = ? AND entry_id >= ? AND entry_id < ?`,
		s.BotID, s.ID+":", s.ID+";").Scan(&n); err != nil {
		return "", err
	}
	e.ID = fmt.Sprintf("%s:%d", s.ID, n+1)
	e.AtMS = t.now.UnixMilli() + int64(t.n)
	t.n++
	e.Chat = normalize.Chat{ID: s.ChatID, Title: s.Title, Job: s.Job}
	if s.Job {
		e.Routine = s.Title
	}
	return e.ID, t.write(s.BotID, e)
}

// write stores an entry under a new rev: a new one, or a new version of one.
func (t *txn) write(botID string, e normalize.Entry) error {
	body, err := json.Marshal(e)
	if err != nil {
		return err
	}
	if _, err := t.tx.ExecContext(t.ctx, `DELETE FROM semper_bot_entries WHERE bot_id = ? AND entry_id = ?`, botID, e.ID); err != nil {
		return err
	}
	t.changed[botID] = true
	_, err = t.tx.ExecContext(t.ctx, `INSERT INTO semper_bot_entries (bot_id, entry_id, nonce, body) VALUES (?, ?, ?, ?)`, botID, e.ID, e.Nonce, string(body))
	return err
}

func entryOf(ctx context.Context, q queryer, botID, id string) (normalize.Entry, bool, error) {
	var body string
	var e normalize.Entry
	err := q.QueryRowContext(ctx, `SELECT body FROM semper_bot_entries WHERE bot_id = ? AND entry_id = ?`, botID, id).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return e, false, nil
	}
	if err != nil {
		return e, false, err
	}
	return e, true, json.Unmarshal([]byte(body), &e)
}

// closeAsk writes how an ask ended on its entry.
func (t *txn) closeAsk(botID, entryID, state, answer string) error {
	e, ok, err := entryOf(t.ctx, t.tx, botID, entryID)
	if err != nil || !ok || e.Ask == nil {
		return err
	}
	e.Ask.State, e.Ask.Answer = state, answer
	return t.write(botID, e)
}

// hasNonce reports whether a message Semper sent is here already.
func hasNonce(ctx context.Context, q queryer, nonce string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM semper_bot_entries WHERE nonce = ? AND nonce != ''`, nonce).Scan(&n)
	return n > 0, err
}

// words is what was said in a chat, oldest first: the newest messages.
func words(ctx context.Context, q queryer, botID, chatID string, limit int) ([]normalize.Entry, error) {
	list, err := rowsOf(ctx, q, scanEntry, wordsQuery, botID, chatID, limit)
	out := make([]normalize.Entry, len(list))
	for i, e := range list {
		out[len(list)-1-i] = e.Entry
	}
	return out, err
}

// wordsQuery goes by an index of the messages alone (migration 0036), word
// for word, as filesQuery does.
const wordsQuery = `SELECT rev, body FROM semper_bot_entries WHERE bot_id = ? AND json_extract(body, '$.chat.id') = ?
	AND json_extract(body, '$.kind') = 'message' AND COALESCE(json_extract(body, '$.from'), '') != 'schedule' ORDER BY rev DESC LIMIT ?`

// EntryRow is one entry with its rev, which only grows.
type EntryRow struct {
	Rev   int64
	Entry normalize.Entry
	Body  json.RawMessage
}

func scanEntry(sc scanner) (EntryRow, error) {
	var e EntryRow
	var body string
	if err := sc.Scan(&e.Rev, &body); err != nil {
		return e, err
	}
	e.Body = json.RawMessage(body)
	return e, json.Unmarshal(e.Body, &e.Entry)
}

func day(t time.Time) string { return t.Format(time.DateOnly) }

func (t *txn) use(botID, on string, tokens int64) error {
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO semper_bot_days (bot_id, day, tokens) VALUES (?, ?, ?)
		ON CONFLICT (bot_id, day) DO UPDATE SET tokens = tokens + excluded.tokens`, botID, on, tokens)
	return err
}

func usedOn(ctx context.Context, q queryer, botID, on string) (int64, error) {
	var n int64
	err := q.QueryRowContext(ctx, `SELECT COALESCE(SUM(tokens), 0) FROM semper_bot_days WHERE bot_id = ? AND day = ?`, botID, on).Scan(&n)
	return n, err
}
