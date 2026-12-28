package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
)

// The sends projection (migration 0007): every send Semper recorded, with
// how its delivery ended and the run it landed in (DECISIONS 034). Sends
// made together share a batch id, and a send to a saved group carries the
// group's id, so the multi-agent page and a group's history come from here.

const sendCols = `nonce, client_request_id, provider, bot_id, state, error, run_id, batch_id, group_id, text, at, attachments, handoffs, hook_id, hook_event_id, suggest, suggestion_id, keep_going, chat_id`

func scanSend(sc interface{ Scan(...any) error }) (SendRow, error) {
	var r SendRow
	var p string
	var req, errText, runID, batch, group, files, handoffs, hookID, hookEvent, suggestion sql.NullString
	var at int64
	var suggestAsk int
	if err := sc.Scan(&r.Nonce, &req, &p, &r.BotID, &r.State, &errText, &runID, &batch, &group, &r.Text, &at, &files, &handoffs, &hookID, &hookEvent,
		&suggestAsk, &suggestion, &r.KeepGoing, &r.ChatID); err != nil {
		return SendRow{}, err
	}
	r.HookID, r.HookEventID = hookID.String, hookEvent.String
	r.Suggest, r.SuggestionID = suggestAsk == 1, suggestion.String
	var err error
	if r.Attachments, err = attachmentsFrom(files); err != nil {
		return SendRow{}, err
	}
	if r.Handoffs, err = handoffsFrom(handoffs); err != nil {
		return SendRow{}, err
	}
	r.Provider, r.ClientRequestID, r.Error = provider.ID(p), req.String, errText.String
	r.RunID, r.BatchID, r.GroupID, r.At = runID.String, batch.String, group.String, fromMs(at)
	return r, nil
}

func (t *sqlTx) Send(nonce string) (SendRow, bool) {
	r, err := scanSend(t.tx.QueryRowContext(t.ctx, `SELECT `+sendCols+` FROM sends WHERE nonce = ?`, nonce))
	return r, t.found(err)
}

// SendByNonce reads one send.
func SendByNonce(ctx context.Context, q Queryer, nonce string) (SendRow, bool, error) {
	r, err := scanSend(q.QueryRowContext(ctx, `SELECT `+sendCols+` FROM sends WHERE nonce = ?`, nonce))
	if errors.Is(err, sql.ErrNoRows) {
		return SendRow{}, false, nil
	}
	return r, err == nil, err
}

func (t *sqlTx) SendsInBatch(batchID string) []SendRow {
	out, err := queryAll(t.ctx, t.tx, `SELECT `+sendCols+` FROM sends WHERE batch_id = ? ORDER BY nonce`, scanSend, batchID)
	t.fail(err)
	if out == nil {
		out = []SendRow{}
	}
	return out
}

func (t *sqlTx) UnjoinedSends(p provider.ID, botID string) []SendRow {
	out, err := queryAll(t.ctx, t.tx, `SELECT `+sendCols+` FROM sends WHERE provider = ? AND bot_id = ? AND run_id IS NULL ORDER BY at, nonce`,
		scanSend, p, botID)
	t.fail(err)
	if out == nil {
		out = []SendRow{}
	}
	return out
}

func (t *sqlTx) applySend(r *SendRow) error {
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO sends (`+sendCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (nonce) DO UPDATE SET client_request_id = excluded.client_request_id, provider = excluded.provider,
		bot_id = excluded.bot_id, state = excluded.state, error = excluded.error, run_id = excluded.run_id,
		batch_id = excluded.batch_id, group_id = excluded.group_id, text = excluded.text, at = excluded.at,
		attachments = excluded.attachments, handoffs = excluded.handoffs, hook_id = excluded.hook_id, hook_event_id = excluded.hook_event_id,
		suggest = excluded.suggest, suggestion_id = excluded.suggestion_id, keep_going = excluded.keep_going, chat_id = excluded.chat_id`,
		r.Nonce, nullStr(r.ClientRequestID), r.Provider, r.BotID, r.State, nullStr(r.Error), nullStr(r.RunID),
		nullStr(r.BatchID), nullStr(r.GroupID), r.Text, ms(r.At), attachmentsJSON(r.Attachments), handoffsJSON(r.Handoffs), nullStr(r.HookID), nullStr(r.HookEventID),
		boolInt(r.Suggest), nullStr(r.SuggestionID), r.KeepGoing, r.ChatID)
	return err
}

// handoffsJSON is the column value for where a send's quotes came from: NULL for none.
func handoffsJSON(list []Handoff) any {
	if len(list) == 0 {
		return nil
	}
	b, err := json.Marshal(list)
	if err != nil {
		return nil
	}
	return string(b)
}

func handoffsFrom(col sql.NullString) ([]Handoff, error) {
	if !col.Valid || col.String == "" {
		return nil, nil
	}
	var list []Handoff
	if err := json.Unmarshal([]byte(col.String), &list); err != nil {
		return nil, fmt.Errorf("handoffs: %w", err)
	}
	return list, nil
}

// HandoffsFrom returns the sends that handed words of a run to another
// agent (DECISIONS 210), oldest first: what the run shows as "Sent to
// triage". Only sends with a hand-off are read (migration 0023's index).
func HandoffsFrom(ctx context.Context, q Queryer, runID string) ([]SendRow, error) {
	out, err := queryAll(ctx, q, `SELECT `+sendCols+` FROM sends WHERE handoffs IS NOT NULL
		AND EXISTS (SELECT 1 FROM json_each(sends.handoffs) WHERE json_extract(json_each.value, '$.run_id') = ?)
		ORDER BY at, nonce`, scanSend, runID)
	if err != nil {
		return nil, fmt.Errorf("handoffs from %s: %w", runID, err)
	}
	return out, nil
}

// attachmentsJSON is the column value for a list of files: NULL for none.
func attachmentsJSON(list []fact.Attachment) any {
	if len(list) == 0 {
		return nil
	}
	b, err := json.Marshal(list)
	if err != nil {
		return nil
	}
	return string(b)
}

func attachmentsFrom(col sql.NullString) ([]fact.Attachment, error) {
	if !col.Valid || col.String == "" {
		return nil, nil
	}
	var list []fact.Attachment
	if err := json.Unmarshal([]byte(col.String), &list); err != nil {
		return nil, fmt.Errorf("attachments: %w", err)
	}
	return list, nil
}

func loadSends(ctx context.Context, q Queryer, m *Model) error {
	sends, err := queryAll(ctx, q, `SELECT `+sendCols+` FROM sends`, scanSend)
	if err != nil {
		return fmt.Errorf("sends: %w", err)
	}
	for i := range sends {
		m.Apply(Event{Send: &sends[i]})
	}
	return nil
}

// Batch is one message sent to several agents at once: its sends, in the
// order they were recorded.
type Batch struct {
	ID      string
	GroupID string
	Text    string
	At      time.Time // the first send's time
	Sends   []SendRow
}

// BatchByID returns one batch, or false when no send carries its id.
func BatchByID(ctx context.Context, q Queryer, batchID string) (Batch, bool, error) {
	rows, err := queryAll(ctx, q, `SELECT `+sendCols+` FROM sends WHERE batch_id = ? ORDER BY at, nonce`, scanSend, batchID)
	if err != nil {
		return Batch{}, false, err
	}
	if len(rows) == 0 {
		return Batch{}, false, nil
	}
	return batchOf(rows), true, nil
}

// RecentBatches returns the newest batches, newest first: a group's when
// groupID is set, else every batch.
func RecentBatches(ctx context.Context, q Queryer, groupID string, limit int) ([]Batch, error) {
	where, args := `batch_id IS NOT NULL`, []any{}
	if groupID != "" {
		where, args = `batch_id IS NOT NULL AND group_id = ?`, append(args, groupID)
	}
	ids, err := queryAll(ctx, q, `SELECT batch_id FROM sends WHERE `+where+` GROUP BY batch_id ORDER BY MIN(at) DESC, batch_id LIMIT ?`,
		func(sc interface{ Scan(...any) error }) (string, error) {
			var id string
			return id, sc.Scan(&id)
		}, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	out := make([]Batch, 0, len(ids))
	for _, id := range ids {
		b, ok, err := BatchByID(ctx, q, id)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, b)
		}
	}
	return out, nil
}

func batchOf(rows []SendRow) Batch {
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].At.Before(rows[j].At) })
	first := rows[0]
	return Batch{ID: first.BatchID, GroupID: first.GroupID, Text: first.Text, At: first.At, Sends: rows}
}
