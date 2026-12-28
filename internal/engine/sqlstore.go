package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
)

// SQLStore is the Store on SQLite. It takes the store's single-connection
// write pool (store.DB.Writer); the schema is internal/store/migrations.
type SQLStore struct{ db *sql.DB }

// NewSQLStore returns a store over the write pool.
func NewSQLStore(writer *sql.DB) *SQLStore { return &SQLStore{db: writer} }

func (s *SQLStore) Begin(ctx context.Context) (Tx, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	return &sqlTx{ctx: ctx, tx: tx}, nil
}

// Queryer is what reads need: *sql.DB, *sql.Tx or *sql.Conn.
type Queryer interface {
	QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row
}

type sqlTx struct {
	ctx context.Context
	tx  *sql.Tx
	err error
}

func (t *sqlTx) fail(err error) {
	if err != nil && t.err == nil {
		t.err = err
	}
}

func (t *sqlTx) Err() error      { return t.err }
func (t *sqlTx) Commit() error   { return t.tx.Commit() }
func (t *sqlTx) Rollback() error { return t.tx.Rollback() }

// ---- time and null helpers: times are Unix milliseconds (0001_init.sql) ----

func ms(t time.Time) int64 { return t.UnixMilli() }

func fromMs(v int64) time.Time { return time.UnixMilli(v).UTC() }

func msPtr(t *time.Time) sql.NullInt64 {
	if t == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: t.UnixMilli(), Valid: true}
}

func timePtr(v sql.NullInt64) *time.Time {
	if !v.Valid {
		return nil
	}
	t := fromMs(v.Int64)
	return &t
}

func nullStr(s string) sql.NullString { return sql.NullString{String: s, Valid: s != ""} }

func blob(b json.RawMessage) any {
	if len(b) == 0 {
		return nil
	}
	return []byte(b)
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// ---- reads (View) ----

const botCols = `provider, bot_id, name, title, description, avatar_shape, avatar_color, is_group, member_ids, hidden, gone, running, health, last_activity_at, open_run_id, raw, routines`

func scanBot(sc interface{ Scan(...any) error }) (BotRow, error) {
	var b BotRow
	var p, members, routines string
	var isGroup, hidden, gone, running int
	var last sql.NullInt64
	var openRun sql.NullString
	var raw []byte
	err := sc.Scan(&p, &b.BotID, &b.Name, &b.Title, &b.Description, &b.AvatarShape, &b.AvatarColor, &isGroup, &members,
		&hidden, &gone, &running, &b.Health, &last, &openRun, &raw, &routines)
	if err != nil {
		return BotRow{}, err
	}
	b.Provider = provider.ID(p)
	b.IsGroup, b.Hidden, b.Gone, b.Running = isGroup == 1, hidden == 1, gone == 1, running == 1
	if err := json.Unmarshal([]byte(members), &b.MemberIDs); err != nil {
		return BotRow{}, fmt.Errorf("member_ids: %w", err)
	}
	b.LastActivityAt, b.OpenRunID = timePtr(last), openRun.String
	if err := json.Unmarshal([]byte(routines), &b.Routines); err != nil {
		return BotRow{}, fmt.Errorf("routines: %w", err)
	}
	if len(b.Routines) == 0 {
		b.Routines = nil
	}
	if len(raw) > 0 {
		b.Raw = raw
	}
	return b, nil
}

func (t *sqlTx) Bot(p provider.ID, botID string) (BotRow, bool) {
	b, err := scanBot(t.tx.QueryRowContext(t.ctx, `SELECT `+botCols+` FROM bots WHERE provider = ? AND bot_id = ?`, p, botID))
	return b, t.found(err)
}

func (t *sqlTx) Bots(p provider.ID) []BotRow {
	out, err := queryAll(t.ctx, t.tx, `SELECT `+botCols+` FROM bots WHERE provider = ? ORDER BY bot_id`, scanBot, p)
	t.fail(err)
	return out
}

const msgCols = `provider, bot_id, entry_id, run_id, role, text, at, at_source, reply_to_id, approval, input_seq, via, author, author_id, attachments, held, steps, handoffs, hook_id, keep_going, handed_at, asked`

func scanMessage(sc interface{ Scan(...any) error }) (MessageRow, error) {
	var m MessageRow
	var p string
	var runID, reply sql.NullString
	var at int64
	var approval []byte
	var files, steps, handoffs sql.NullString
	var held int
	var hookID sql.NullString
	var handed sql.NullInt64
	if err := sc.Scan(&p, &m.BotID, &m.EntryID, &runID, &m.Role, &m.Text, &at, &m.AtSource, &reply, &approval, &m.InputSeq, &m.Via, &m.Author, &m.AuthorID, &files, &held, &steps, &handoffs, &hookID, &m.KeepGoing, &handed, &m.Asked); err != nil {
		return MessageRow{}, err
	}
	if handed.Valid {
		m.HandedAt = fromMs(handed.Int64)
	}
	if err := jsonCol(steps, &m.Steps); err != nil {
		return MessageRow{}, fmt.Errorf("steps: %w", err)
	}
	m.Held, m.HookID = held == 1, hookID.String
	list, err := attachmentsFrom(files)
	if err != nil {
		return MessageRow{}, err
	}
	m.Attachments = list
	if m.Handoffs, err = handoffsFrom(handoffs); err != nil {
		return MessageRow{}, err
	}
	m.Provider, m.RunID, m.ReplyToID, m.At = provider.ID(p), runID.String, reply.String, fromMs(at)
	if len(approval) > 0 {
		m.Approval = approval
	}
	return m, nil
}

func (t *sqlTx) Message(p provider.ID, botID, entryID string) (MessageRow, bool) {
	m, err := scanMessage(t.tx.QueryRowContext(t.ctx, `SELECT `+msgCols+` FROM messages WHERE provider = ? AND bot_id = ? AND entry_id = ?`, p, botID, entryID))
	return m, t.found(err)
}

const runCols = `id, provider, bot_id, state, source, trigger, partial, summary, duty_id, receipt, receipt_error, opened_at, last_activity_at, closed_at, first_entry_id, last_entry_id, message_count, rating, usage, started_by, hook_id, chat_id`

func scanRun(sc interface{ Scan(...any) error }) (RunRow, error) {
	var r RunRow
	var p string
	var partial int
	var duty, receiptErr, rating, usage, startedBy, hookID sql.NullString
	var receipt []byte
	var opened, last int64
	var closed sql.NullInt64
	if err := sc.Scan(&r.ID, &p, &r.BotID, &r.State, &r.Source, &r.Trigger, &partial, &r.Summary, &duty, &receipt, &receiptErr,
		&opened, &last, &closed, &r.FirstEntryID, &r.LastEntryID, &r.MessageCount, &rating, &usage, &startedBy, &hookID, &r.ChatID); err != nil {
		return RunRow{}, err
	}
	r.HookID = hookID.String
	if err := jsonCol(usage, &r.Usage); err != nil {
		return RunRow{}, fmt.Errorf("usage: %w", err)
	}
	if err := jsonCol(startedBy, &r.StartedBy); err != nil {
		return RunRow{}, fmt.Errorf("started_by: %w", err)
	}
	r.Provider, r.Partial, r.DutyID, r.ReceiptError, r.Rating = provider.ID(p), partial == 1, duty.String, receiptErr.String, rating.String
	r.OpenedAt, r.LastActivityAt, r.ClosedAt = fromMs(opened), fromMs(last), timePtr(closed)
	if len(receipt) > 0 {
		r.Receipt = receipt
	}
	return r, nil
}

func (t *sqlTx) HeldMessages(p provider.ID, botID string) []MessageRow {
	out, err := queryAll(t.ctx, t.tx, `SELECT `+msgCols+` FROM messages WHERE provider = ? AND bot_id = ? AND held = 1 ORDER BY at, entry_id`, scanMessage, p, botID)
	t.fail(err)
	return out
}

func (t *sqlTx) SessionMessage(p provider.ID, botID, session string) (MessageRow, bool) {
	// ':' + 1 is ';': the range holds exactly the ids that start with "<session>:".
	m, err := scanMessage(t.tx.QueryRowContext(t.ctx, `SELECT `+msgCols+` FROM messages
		WHERE provider = ? AND bot_id = ? AND entry_id >= ? AND entry_id < ? AND run_id IS NOT NULL
		ORDER BY at, entry_id LIMIT 1`, p, botID, session+":", session+";"))
	return m, t.found(err)
}

func (t *sqlTx) SessionSaid(p provider.ID, botID, session string) (MessageRow, bool) {
	m, err := scanMessage(t.tx.QueryRowContext(t.ctx, `SELECT `+msgCols+` FROM messages
		WHERE provider = ? AND bot_id = ? AND entry_id >= ? AND entry_id < ? AND run_id IS NOT NULL AND role IN ('user', 'bot', 'approval')
		ORDER BY at DESC, entry_id DESC LIMIT 1`, p, botID, session+":", session+";"))
	return m, t.found(err)
}

func (t *sqlTx) LastRun(p provider.ID, botID, chat string) (RunRow, bool) {
	r, err := scanRun(t.tx.QueryRowContext(t.ctx, `SELECT `+runCols+` FROM runs
		WHERE provider = ? AND bot_id = ? AND chat_id = ? ORDER BY opened_at DESC, id DESC LIMIT 1`, p, botID, chat))
	return r, t.found(err)
}

func (t *sqlTx) Run(id string) (RunRow, bool) {
	r, err := scanRun(t.tx.QueryRowContext(t.ctx, `SELECT `+runCols+` FROM runs WHERE id = ?`, id))
	return r, t.found(err)
}

// jsonText is v as JSON text, for a nullable JSON column. Its types always encode.
func jsonText(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// jsonCol reads a nullable JSON column into v; NULL or empty leaves v as it is.
func jsonCol(col sql.NullString, v any) error {
	if !col.Valid || col.String == "" {
		return nil
	}
	return json.Unmarshal([]byte(col.String), v)
}

const intCols = `id, kind, state, provider, bot_id, run_id, duty_id, title, details, resolvable, created_at, deadline_at, snoozed_until,
	resolved_at, resolution, error, approval_entry_id, approval_request_id, approval_kind, duty_due_at, hook, reminded_at`

func scanInterrupt(sc interface{ Scan(...any) error }) (InterruptRow, error) {
	var in InterruptRow
	var p, botID, runID, dutyID, resolution, errText, entryID, reqID, kind sql.NullString
	var details []byte
	var resolvable int
	var created int64
	var deadline, snoozed, resolved, dueAt, reminded sql.NullInt64
	var hookRef sql.NullString
	if err := sc.Scan(&in.ID, &in.Kind, &in.State, &p, &botID, &runID, &dutyID, &in.Title, &details, &resolvable, &created,
		&deadline, &snoozed, &resolved, &resolution, &errText, &entryID, &reqID, &kind, &dueAt, &hookRef, &reminded); err != nil {
		return InterruptRow{}, err
	}
	if hookRef.Valid && hookRef.String != "" {
		in.Hook = &HookRef{}
		if err := json.Unmarshal([]byte(hookRef.String), in.Hook); err != nil {
			return InterruptRow{}, fmt.Errorf("hook: %w", err)
		}
	}
	in.Provider, in.BotID, in.RunID, in.DutyID = provider.ID(p.String), botID.String, runID.String, dutyID.String
	in.Resolution, in.Error, in.ApprovalEntryID, in.ApprovalRequestID, in.ApprovalKind = resolution.String, errText.String, entryID.String, reqID.String, kind.String
	in.Resolvable, in.CreatedAt = resolvable == 1, fromMs(created)
	in.DeadlineAt, in.SnoozedUntil, in.ResolvedAt, in.DutyDueAt = timePtr(deadline), timePtr(snoozed), timePtr(resolved), timePtr(dueAt)
	in.RemindedAt = timePtr(reminded)
	if err := json.Unmarshal(details, &in.Details); err != nil {
		return InterruptRow{}, fmt.Errorf("details: %w", err)
	}
	return in, nil
}

func (t *sqlTx) Interrupt(id string) (InterruptRow, bool) {
	in, err := scanInterrupt(t.tx.QueryRowContext(t.ctx, `SELECT `+intCols+` FROM interrupts WHERE id = ?`, id))
	return in, t.found(err)
}

func (t *sqlTx) ActiveInterrupts(p provider.ID, botID string) []InterruptRow {
	// A provider's own interrupts have no bot: their bot_id is NULL, which "= ''" never matches.
	out, err := queryAll(t.ctx, t.tx, `SELECT `+intCols+` FROM interrupts
		WHERE provider = ? AND COALESCE(bot_id, '') = ? AND state IN ('open', 'snoozed', 'resolving') ORDER BY id`, scanInterrupt, p, botID)
	t.fail(err)
	return out
}

func (t *sqlTx) Artifact(id string) (ArtifactRow, bool) {
	a, err := scanArtifact(t.tx.QueryRowContext(t.ctx, `SELECT `+artifactCols+` FROM artifacts WHERE id = ?`, id))
	return a, t.found(err)
}

func scanProvider(sc interface{ Scan(...any) error }) (ProviderRow, error) {
	var r ProviderRow
	var p string
	var reason sql.NullString
	var since, lastOK sql.NullInt64
	if err := sc.Scan(&p, &r.Health, &reason, &since, &lastOK); err != nil {
		return ProviderRow{}, err
	}
	r.Provider, r.Reason, r.Since, r.LastOKAt = provider.ID(p), reason.String, timePtr(since), timePtr(lastOK)
	return r, nil
}

func (t *sqlTx) Provider(p provider.ID) (ProviderRow, bool) {
	r, err := scanProvider(t.tx.QueryRowContext(t.ctx, `SELECT provider, health, reason, since, last_ok_at FROM provider_state WHERE provider = ?`, p))
	return r, t.found(err)
}

const dutyCols = `id, provider, bot_id, name, schedule, time_zone, grace_ms, lookback_ms, expect, paused, created_at, updated_at, active_from`

func scanDuty(sc interface{ Scan(...any) error }) (DutyRow, error) {
	var d DutyRow
	var p string
	var grace, lookback, created, updated, active int64
	var paused int
	if err := sc.Scan(&d.ID, &p, &d.BotID, &d.Name, &d.Schedule, &d.TimeZone, &grace, &lookback, &d.Expect, &paused,
		&created, &updated, &active); err != nil {
		return DutyRow{}, err
	}
	d.Provider, d.Paused = provider.ID(p), paused == 1
	d.Grace, d.Lookback = time.Duration(grace)*time.Millisecond, time.Duration(lookback)*time.Millisecond
	d.CreatedAt, d.UpdatedAt, d.ActiveFrom = fromMs(created), fromMs(updated), fromMs(active)
	return d, nil
}

const windowCols = `duty_id, due_at, state, run_id, decided_at`

func scanWindow(sc interface{ Scan(...any) error }) (DutyWindowRow, error) {
	var w DutyWindowRow
	var due int64
	var runID sql.NullString
	var decided sql.NullInt64
	if err := sc.Scan(&w.DutyID, &due, &w.State, &runID, &decided); err != nil {
		return DutyWindowRow{}, err
	}
	w.DueAt, w.RunID, w.DecidedAt = fromMs(due), runID.String, timePtr(decided)
	return w, nil
}

func (t *sqlTx) Duty(id string) (DutyRow, bool) {
	d, err := scanDuty(t.tx.QueryRowContext(t.ctx, `SELECT `+dutyCols+` FROM duties WHERE id = ?`, id))
	return d, t.found(err)
}

func (t *sqlTx) BotDuties(p provider.ID, botID string) []DutyRow {
	out, err := queryAll(t.ctx, t.tx, `SELECT `+dutyCols+` FROM duties WHERE provider = ? AND bot_id = ? ORDER BY id`, scanDuty, p, botID)
	t.fail(err)
	return out
}

func (t *sqlTx) Window(dutyID string, due time.Time) (DutyWindowRow, bool) {
	w, err := scanWindow(t.tx.QueryRowContext(t.ctx, `SELECT `+windowCols+` FROM duty_windows WHERE duty_id = ? AND due_at = ?`, dutyID, ms(due)))
	return w, t.found(err)
}

func (t *sqlTx) WindowsDecidedSince(dutyID string, since time.Time) []DutyWindowRow {
	out, err := queryAll(t.ctx, t.tx, `SELECT `+windowCols+` FROM duty_windows WHERE duty_id = ? AND decided_at > ? ORDER BY due_at`,
		scanWindow, dutyID, ms(since))
	t.fail(err)
	return out
}

// found turns sql.ErrNoRows into false and keeps any other error.
func (t *sqlTx) found(err error) bool {
	if errors.Is(err, sql.ErrNoRows) {
		return false
	}
	t.fail(err)
	return err == nil
}

func queryAll[T any](ctx context.Context, q Queryer, query string, scan func(interface{ Scan(...any) error }) (T, error), args ...any) ([]T, error) {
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

// ---- writes ----

func (t *sqlTx) HasRaw(p provider.ID, botID, entryID, hash string) bool {
	var one int
	err := t.tx.QueryRowContext(t.ctx, `SELECT 1 FROM raw_entries WHERE provider = ? AND bot_id = ? AND entry_id = ? AND content_hash = ?`,
		p, botID, entryID, hash).Scan(&one)
	return t.found(err)
}

func (t *sqlTx) AppendInput(in *Input) error {
	payload, err := json.Marshal(in)
	if err != nil {
		return err
	}
	res, err := t.tx.ExecContext(t.ctx, `INSERT INTO inputs (at, kind, provider, bot_id, payload) VALUES (?, ?, ?, ?, ?)`,
		ms(in.At), in.Kind, nullStr(string(in.Provider)), nullStr(in.BotID), payload)
	if err != nil {
		return err
	}
	if in.Seq, err = res.LastInsertId(); err != nil {
		return err
	}
	if in.Entry != nil {
		_, err = t.tx.ExecContext(t.ctx, `INSERT INTO raw_entries (provider, bot_id, entry_id, content_hash, json, first_seen_at, input_seq)
			VALUES (?, ?, ?, ?, ?, ?, ?)`, in.Provider, in.BotID, in.Entry.EntryID, in.Entry.ContentHash, []byte(in.Entry.JSON), ms(in.At), in.Seq)
	}
	return err
}

func (t *sqlTx) AppendEvent(e *Event) error {
	payload, err := json.Marshal(e)
	if err != nil {
		return err
	}
	var p provider.ID
	var botID, runID, intID, dutyID string
	switch {
	case e.Bot != nil:
		p, botID = e.Bot.Provider, e.Bot.BotID
	case e.Message != nil:
		p, botID, runID = e.Message.Provider, e.Message.BotID, e.Message.RunID
	case e.Run != nil:
		p, botID, runID, dutyID = e.Run.Provider, e.Run.BotID, e.Run.ID, e.Run.DutyID
	case e.Interrupt != nil:
		p, botID, runID, intID, dutyID = e.Interrupt.Provider, e.Interrupt.BotID, e.Interrupt.RunID, e.Interrupt.ID, e.Interrupt.DutyID
	case e.Artifact != nil:
		runID = e.Artifact.RunID
	case e.ProviderState != nil:
		p = e.ProviderState.Provider
	case e.Send != nil:
		p, botID, runID = e.Send.Provider, e.Send.BotID, e.Send.RunID
	case e.Action != nil:
		p, botID, intID = e.Action.Provider, e.Action.BotID, e.Action.InterruptID
	case e.Duty != nil:
		p, botID, dutyID = e.Duty.Provider, e.Duty.BotID, e.Duty.ID
	case e.Window != nil:
		dutyID, runID = e.Window.DutyID, e.Window.RunID
	case e.Update != nil:
		p, botID = e.Update.Provider, e.Update.BotID
	}
	res, err := t.tx.ExecContext(t.ctx, `INSERT INTO events (input_seq, at, type, provider, bot_id, run_id, interrupt_id, duty_id, payload)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, e.InputSeq, ms(e.At), e.Type, nullStr(string(p)), nullStr(botID), nullStr(runID), nullStr(intID), nullStr(dutyID), payload)
	if err != nil {
		return err
	}
	e.Seq, err = res.LastInsertId()
	return err
}

func (t *sqlTx) Apply(e Event) error {
	var err error
	switch {
	case e.Bot != nil:
		b := e.Bot
		members, _ := json.Marshal(nonNil(b.MemberIDs))
		routines := []byte("[]")
		if len(b.Routines) > 0 {
			routines, _ = json.Marshal(b.Routines)
		}
		_, err = t.tx.ExecContext(t.ctx, `INSERT INTO bots (`+botCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (provider, bot_id) DO UPDATE SET name = excluded.name, title = excluded.title, description = excluded.description,
			avatar_shape = excluded.avatar_shape, avatar_color = excluded.avatar_color, is_group = excluded.is_group, member_ids = excluded.member_ids,
			hidden = excluded.hidden, gone = excluded.gone, running = excluded.running, health = excluded.health,
			last_activity_at = excluded.last_activity_at, open_run_id = excluded.open_run_id, raw = excluded.raw, routines = excluded.routines`,
			b.Provider, b.BotID, b.Name, b.Title, b.Description, b.AvatarShape, b.AvatarColor, boolInt(b.IsGroup), string(members),
			boolInt(b.Hidden), boolInt(b.Gone), boolInt(b.Running), b.Health, msPtr(b.LastActivityAt), nullStr(b.OpenRunID), blob(b.Raw), string(routines))
	case e.Message != nil:
		m := e.Message
		var steps any
		if len(m.Steps) > 0 {
			steps = jsonText(m.Steps)
		}
		var handed any
		if !m.HandedAt.IsZero() {
			handed = ms(m.HandedAt)
		}
		_, err = t.tx.ExecContext(t.ctx, `INSERT INTO messages (`+msgCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (provider, bot_id, entry_id) DO UPDATE SET run_id = excluded.run_id, role = excluded.role, text = excluded.text,
			at = excluded.at, at_source = excluded.at_source, reply_to_id = excluded.reply_to_id, approval = excluded.approval, input_seq = excluded.input_seq,
			via = excluded.via, author = excluded.author, author_id = excluded.author_id, attachments = excluded.attachments, held = excluded.held,
			steps = excluded.steps,
			handoffs = excluded.handoffs, hook_id = excluded.hook_id, keep_going = excluded.keep_going, handed_at = excluded.handed_at, asked = excluded.asked`,
			m.Provider, m.BotID, m.EntryID, nullStr(m.RunID), m.Role, m.Text, ms(m.At), m.AtSource, nullStr(m.ReplyToID), blob(m.Approval), m.InputSeq, m.Via,
			m.Author, m.AuthorID, attachmentsJSON(m.Attachments), boolInt(m.Held), steps, handoffsJSON(m.Handoffs), nullStr(m.HookID), m.KeepGoing, handed, m.Asked)
	case e.Run != nil:
		r := e.Run
		var usage, startedBy any
		if r.Usage != nil {
			usage = jsonText(r.Usage)
		}
		if r.StartedBy != nil {
			startedBy = jsonText(r.StartedBy)
		}
		_, err = t.tx.ExecContext(t.ctx, `INSERT INTO runs (`+runCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (id) DO UPDATE SET state = excluded.state, source = excluded.source, trigger = excluded.trigger, partial = excluded.partial,
			summary = excluded.summary, duty_id = excluded.duty_id, receipt = excluded.receipt, receipt_error = excluded.receipt_error,
			opened_at = excluded.opened_at, last_activity_at = excluded.last_activity_at, closed_at = excluded.closed_at,
			first_entry_id = excluded.first_entry_id, last_entry_id = excluded.last_entry_id, message_count = excluded.message_count,
			rating = excluded.rating, usage = excluded.usage, started_by = excluded.started_by, hook_id = excluded.hook_id, chat_id = excluded.chat_id`,
			r.ID, r.Provider, r.BotID, r.State, r.Source, r.Trigger, boolInt(r.Partial), r.Summary, nullStr(r.DutyID), blob(r.Receipt),
			nullStr(r.ReceiptError), ms(r.OpenedAt), ms(r.LastActivityAt), msPtr(r.ClosedAt), r.FirstEntryID, r.LastEntryID, r.MessageCount,
			nullStr(r.Rating), usage, startedBy, nullStr(r.HookID), r.ChatID)
	case e.Interrupt != nil:
		in := e.Interrupt
		details, _ := json.Marshal(nonNilDetails(in.Details))
		var hookRef any
		if in.Hook != nil {
			b, _ := json.Marshal(in.Hook)
			hookRef = string(b)
		}
		_, err = t.tx.ExecContext(t.ctx, `INSERT INTO interrupts (`+intCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (id) DO UPDATE SET kind = excluded.kind, state = excluded.state, provider = excluded.provider, bot_id = excluded.bot_id,
			run_id = excluded.run_id, duty_id = excluded.duty_id, title = excluded.title, details = excluded.details, resolvable = excluded.resolvable,
			created_at = excluded.created_at, deadline_at = excluded.deadline_at, snoozed_until = excluded.snoozed_until,
			resolved_at = excluded.resolved_at, resolution = excluded.resolution, error = excluded.error,
			approval_entry_id = excluded.approval_entry_id, approval_request_id = excluded.approval_request_id,
			approval_kind = excluded.approval_kind, duty_due_at = excluded.duty_due_at, hook = excluded.hook, reminded_at = excluded.reminded_at`,
			in.ID, in.Kind, in.State, nullStr(string(in.Provider)), nullStr(in.BotID), nullStr(in.RunID), nullStr(in.DutyID), in.Title, details,
			boolInt(in.Resolvable), ms(in.CreatedAt), msPtr(in.DeadlineAt), msPtr(in.SnoozedUntil), msPtr(in.ResolvedAt), nullStr(in.Resolution),
			nullStr(in.Error), nullStr(in.ApprovalEntryID), nullStr(in.ApprovalRequestID), nullStr(in.ApprovalKind), msPtr(in.DutyDueAt), hookRef,
			msPtr(in.RemindedAt))
	case e.Artifact != nil:
		a := e.Artifact
		_, err = t.tx.ExecContext(t.ctx, `INSERT INTO artifacts (id, run_id, kind, url, title, context, source, at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (id) DO UPDATE SET run_id = excluded.run_id, kind = excluded.kind, url = excluded.url, title = excluded.title,
			context = excluded.context, source = excluded.source, at = excluded.at`,
			a.ID, a.RunID, a.Kind, a.URL, a.Title, a.Context, artifactSource(a.Source), ms(a.At))
	case e.ProviderState != nil:
		r := e.ProviderState
		_, err = t.tx.ExecContext(t.ctx, `INSERT INTO provider_state (provider, health, reason, since, last_ok_at) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (provider) DO UPDATE SET health = excluded.health, reason = excluded.reason, since = excluded.since, last_ok_at = excluded.last_ok_at`,
			r.Provider, r.Health, nullStr(r.Reason), msPtr(r.Since), msPtr(r.LastOKAt))
	case e.Duty != nil && e.Type == EvDutyRemoved:
		if _, err = t.tx.ExecContext(t.ctx, `DELETE FROM duty_windows WHERE duty_id = ?`, e.Duty.ID); err == nil {
			_, err = t.tx.ExecContext(t.ctx, `DELETE FROM duties WHERE id = ?`, e.Duty.ID)
		}
	case e.Duty != nil:
		d := e.Duty
		_, err = t.tx.ExecContext(t.ctx, `INSERT INTO duties (`+dutyCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (id) DO UPDATE SET provider = excluded.provider, bot_id = excluded.bot_id, name = excluded.name,
			schedule = excluded.schedule, time_zone = excluded.time_zone, grace_ms = excluded.grace_ms, lookback_ms = excluded.lookback_ms,
			expect = excluded.expect, paused = excluded.paused, created_at = excluded.created_at, updated_at = excluded.updated_at,
			active_from = excluded.active_from`,
			d.ID, d.Provider, d.BotID, d.Name, d.Schedule, d.TimeZone, d.Grace.Milliseconds(), d.Lookback.Milliseconds(), d.Expect,
			boolInt(d.Paused), ms(d.CreatedAt), ms(d.UpdatedAt), ms(d.ActiveFrom))
	case e.Window != nil:
		w := e.Window
		_, err = t.tx.ExecContext(t.ctx, `INSERT INTO duty_windows (`+windowCols+`) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (duty_id, due_at) DO UPDATE SET state = excluded.state, run_id = excluded.run_id, decided_at = excluded.decided_at`,
			w.DutyID, ms(w.DueAt), w.State, nullStr(w.RunID), msPtr(w.DecidedAt))
	case e.Send != nil:
		err = t.applySend(e.Send)
	case e.Group != nil:
		err = t.applyGroup(e.Group)
	case e.Note != nil:
		err = t.applyNote(e.Note)
	case e.NoteDelivery != nil:
		err = t.applyDelivery(e.NoteDelivery)
	case e.Favorite != nil:
		err = t.applyFavorite(e.Favorite)
	case e.Update != nil:
		err = t.applyUpdate(e.Update)
	case e.UpdatesSeen != nil:
		err = t.applySeen(e.UpdatesSeen)
	case e.Stop != nil:
		err = t.applyStop(e.Stop)
	case e.Device != nil:
		err = t.applyDevice(e.Device)
	case e.Hook != nil:
		err = t.applyHook(e.Hook)
	case e.HookEvent != nil:
		err = t.applyHookEvent(e.HookEvent)
	case e.Suggestion != nil:
		err = t.applySuggestion(e.Suggestion)
	case e.SuggestAsk != nil:
		err = t.applySuggestAsk(e.SuggestAsk)
	case e.KeepGoing != nil:
		err = t.applyKeepGoing(e.KeepGoing)
	case e.Chat != nil:
		err = t.applyChat(e.Chat)
	}
	return err
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func nonNilDetails(d []Detail) []Detail {
	if d == nil {
		return []Detail{}
	}
	return d
}

func (t *sqlTx) SetCursor(p provider.ID, botID string, c provider.Cursor) error {
	var seq sql.NullInt64
	if c.LastSeq != nil {
		seq = sql.NullInt64{Int64: *c.LastSeq, Valid: true}
	}
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO cursors (provider, bot_id, last_entry_id, last_seq) VALUES (?, ?, ?, ?)
		ON CONFLICT (provider, bot_id) DO UPDATE SET last_entry_id = excluded.last_entry_id, last_seq = excluded.last_seq`,
		p, botID, nullStr(c.LastEntryID), seq)
	return err
}

func (t *sqlTx) ResetDerived() error {
	for _, table := range []string{"events", "bots", "messages", "runs", "interrupts", "duties", "duty_windows", "artifacts", "provider_state", "sends", "agent_groups", "notes", "note_deliveries", "favorites", "updates", "updates_seen", "send_modes", "provider_stops", "provider_consents", "provider_first_uses", "devices", "hooks", "hook_events", "suggestions", "suggest_asks", "keep_going", "chats"} {
		if _, err := t.tx.ExecContext(t.ctx, `DELETE FROM `+table); err != nil {
			return fmt.Errorf("clear %s: %w", table, err)
		}
	}
	return nil
}

func (t *sqlTx) InputsAfter(seq int64, limit int) ([]Input, error) {
	rows, err := t.tx.QueryContext(t.ctx, `SELECT seq, at, kind, provider, bot_id, payload FROM inputs WHERE seq > ? ORDER BY seq LIMIT ?`, seq, limit)
	if err != nil {
		return nil, err
	}
	var out []Input
	for rows.Next() {
		var in Input
		var at int64
		var p, botID sql.NullString
		var payload []byte
		if err := rows.Scan(&in.Seq, &at, &in.Kind, &p, &botID, &payload); err != nil {
			rows.Close()
			return nil, err
		}
		seqNo, kind := in.Seq, in.Kind
		if err := json.Unmarshal(payload, &in); err != nil {
			rows.Close()
			return nil, fmt.Errorf("input %d payload: %w", seqNo, err)
		}
		in.Seq, in.At, in.Kind, in.Provider, in.BotID = seqNo, fromMs(at), kind, provider.ID(p.String), botID.String
		out = append(out, in)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	for i := range out {
		if e := out[i].Entry; e != nil {
			var j []byte
			if err := t.tx.QueryRowContext(t.ctx, `SELECT json FROM raw_entries WHERE provider = ? AND bot_id = ? AND entry_id = ? AND content_hash = ?`,
				out[i].Provider, out[i].BotID, e.EntryID, e.ContentHash).Scan(&j); err != nil {
				return nil, fmt.Errorf("raw entry for input %d: %w", out[i].Seq, err)
			}
			e.JSON = j
		}
	}
	return out, nil
}

// LoadModel reads every projection row, for dumps and tests.
func LoadModel(ctx context.Context, q Queryer) (*Model, error) {
	m := NewModel(nil)
	bots, err := queryAll(ctx, q, `SELECT `+botCols+` FROM bots`, scanBot)
	if err != nil {
		return nil, fmt.Errorf("bots: %w", err)
	}
	for i := range bots {
		m.Apply(Event{Bot: &bots[i]})
	}
	msgs, err := queryAll(ctx, q, `SELECT `+msgCols+` FROM messages`, scanMessage)
	if err != nil {
		return nil, fmt.Errorf("messages: %w", err)
	}
	for i := range msgs {
		m.Apply(Event{Message: &msgs[i]})
	}
	runs, err := queryAll(ctx, q, `SELECT `+runCols+` FROM runs`, scanRun)
	if err != nil {
		return nil, fmt.Errorf("runs: %w", err)
	}
	for i := range runs {
		m.Apply(Event{Run: &runs[i]})
	}
	ints, err := queryAll(ctx, q, `SELECT `+intCols+` FROM interrupts`, scanInterrupt)
	if err != nil {
		return nil, fmt.Errorf("interrupts: %w", err)
	}
	for i := range ints {
		m.Apply(Event{Interrupt: &ints[i]})
	}
	arts, err := queryAll(ctx, q, `SELECT `+artifactCols+` FROM artifacts`, scanArtifact)
	if err != nil {
		return nil, fmt.Errorf("artifacts: %w", err)
	}
	for i := range arts {
		m.Apply(Event{Artifact: &arts[i]})
	}
	provs, err := queryAll(ctx, q, `SELECT provider, health, reason, since, last_ok_at FROM provider_state`, scanProvider)
	if err != nil {
		return nil, fmt.Errorf("provider_state: %w", err)
	}
	for i := range provs {
		m.Apply(Event{ProviderState: &provs[i]})
	}
	duties, err := queryAll(ctx, q, `SELECT `+dutyCols+` FROM duties`, scanDuty)
	if err != nil {
		return nil, fmt.Errorf("duties: %w", err)
	}
	for i := range duties {
		m.Apply(Event{Duty: &duties[i]})
	}
	windows, err := queryAll(ctx, q, `SELECT `+windowCols+` FROM duty_windows`, scanWindow)
	if err != nil {
		return nil, fmt.Errorf("duty_windows: %w", err)
	}
	for i := range windows {
		m.Apply(Event{Window: &windows[i]})
	}
	if err := loadChats(ctx, q, m); err != nil {
		return nil, err
	}
	if err := loadSends(ctx, q, m); err != nil {
		return nil, err
	}
	if err := loadGroups(ctx, q, m); err != nil {
		return nil, err
	}
	if err := loadNotes(ctx, q, m); err != nil {
		return nil, err
	}
	if err := loadFavorites(ctx, q, m); err != nil {
		return nil, err
	}
	if err := loadUpdates(ctx, q, m); err != nil {
		return nil, err
	}
	if err := loadStops(ctx, q, m); err != nil {
		return nil, err
	}
	if err := loadDevices(ctx, q, m); err != nil {
		return nil, err
	}
	if err := loadHooks(ctx, q, m); err != nil {
		return nil, err
	}
	if err := loadKeepGoing(ctx, q, m); err != nil {
		return nil, err
	}
	if err := loadSuggestions(ctx, q, m); err != nil {
		return nil, err
	}
	return m, nil
}
