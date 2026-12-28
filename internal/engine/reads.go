package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/dalton-hq/semper/internal/poller"
	"github.com/dalton-hq/semper/internal/provider"
)

// Reads the daemon needs on start and while polling. They run on the store's
// read-only pool, never on the writer's connection.

// Cursors returns every saved cursor of a provider by agent id.
func Cursors(ctx context.Context, q Queryer, p provider.ID) (map[string]provider.Cursor, error) {
	rows, err := q.QueryContext(ctx, `SELECT bot_id, last_entry_id, last_seq FROM cursors WHERE provider = ?`, p)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]provider.Cursor{}
	for rows.Next() {
		var botID string
		var last sql.NullString
		var seq sql.NullInt64
		if err := rows.Scan(&botID, &last, &seq); err != nil {
			return nil, err
		}
		c := provider.Cursor{LastEntryID: last.String}
		if seq.Valid {
			v := seq.Int64
			c.LastSeq = &v
		}
		out[botID] = c
	}
	return out, rows.Err()
}

// OpenAskEntryIDs returns the entry ids of an agent's active asks, for the
// poller's EnsureIDs (ARCHITECTURE 9.3).
func OpenAskEntryIDs(ctx context.Context, q Queryer, p provider.ID, botID string) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT approval_entry_id FROM interrupts
		WHERE provider = ? AND bot_id = ? AND kind = 'approval' AND state IN ('open', 'snoozed', 'resolving')
		AND approval_entry_id IS NOT NULL ORDER BY created_at`, p, botID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// HasOpenRun reports whether an agent has a run that is not finished.
func HasOpenRun(ctx context.Context, q Queryer, p provider.ID, botID string) (bool, error) {
	var one int
	err := q.QueryRowContext(ctx, `SELECT 1 FROM runs WHERE provider = ? AND bot_id = ?
		AND state IN ('sending', 'running', 'waiting_human') LIMIT 1`, p, botID).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return err == nil, err
}

// RunningRuns returns every run in the running state, for the timers reactor.
func RunningRuns(ctx context.Context, q Queryer) ([]RunRow, error) {
	return queryAll(ctx, q, `SELECT `+runCols+` FROM runs WHERE state = 'running'`, scanRun)
}

// ActiveInterruptsAll returns every open, snoozed or resolving interrupt.
func ActiveInterruptsAll(ctx context.Context, q Queryer) ([]InterruptRow, error) {
	return queryAll(ctx, q, `SELECT `+intCols+` FROM interrupts WHERE state IN ('open', 'snoozed', 'resolving')
		ORDER BY created_at, id`, scanInterrupt)
}

// PollerSink hands what the poller reads to the writer. The writer's clock is
// the one that counts, so the poller's time is not used.
type PollerSink struct{ W *Writer }

var _ poller.Sink = PollerSink{}

func (s PollerSink) Roster(ctx context.Context, p provider.ID, bots []provider.Bot, _ time.Time) error {
	return s.W.RecordRoster(ctx, p, bots)
}

func (s PollerSink) Page(ctx context.Context, p provider.ID, botID string, page provider.Page, _ time.Time) error {
	return s.W.RecordPage(ctx, p, botID, page)
}

func (s PollerSink) Health(ctx context.Context, p provider.ID, h poller.Health, reason string, _ time.Time) error {
	return s.W.RecordHealth(ctx, p, string(h), reason)
}

func (s PollerSink) Version(ctx context.Context, p provider.ID, version string, _ time.Time) error {
	return s.W.RecordVersion(ctx, p, version)
}

// ---- reads for the API (ARCHITECTURE 12) ----

// ErrNotFound means a read was asked for a row that does not exist.
var ErrNotFound = errors.New("not found")

// AllBots returns every bot.
func AllBots(ctx context.Context, q Queryer) ([]BotRow, error) {
	return queryAll(ctx, q, `SELECT `+botCols+` FROM bots ORDER BY provider, bot_id`, scanBot)
}

// BotByID returns one bot.
func BotByID(ctx context.Context, q Queryer, p provider.ID, botID string) (BotRow, bool, error) {
	b, err := scanBot(q.QueryRowContext(ctx, `SELECT `+botCols+` FROM bots WHERE provider = ? AND bot_id = ?`, p, botID))
	if err == sql.ErrNoRows {
		return BotRow{}, false, nil
	}
	return b, err == nil, err
}

// OpenRuns returns every run that is not finished.
func OpenRuns(ctx context.Context, q Queryer) ([]RunRow, error) {
	return queryAll(ctx, q, `SELECT `+runCols+` FROM runs WHERE state IN ('sending', 'running', 'waiting_human') ORDER BY opened_at DESC`, scanRun)
}

// RecentClosedRuns returns finished runs active after since, newest first.
func RecentClosedRuns(ctx context.Context, q Queryer, since time.Time, limit int) ([]RunRow, error) {
	return queryAll(ctx, q, `SELECT `+runCols+` FROM runs WHERE closed_at IS NOT NULL AND message_count > 0 AND last_activity_at >= ?
		ORDER BY closed_at DESC, id LIMIT ?`, scanRun, ms(since), limit)
}

// LastClosedRuns returns the last closed run of every agent its platform still
// lists, however old, the most recent first.
func LastClosedRuns(ctx context.Context, q Queryer) ([]RunRow, error) {
	return queryAll(ctx, q, `SELECT `+runCols+` FROM runs WHERE id IN (
		SELECT (SELECT r.id FROM runs r WHERE r.provider = b.provider AND r.bot_id = b.bot_id AND r.closed_at IS NOT NULL AND r.message_count > 0
			ORDER BY r.opened_at DESC, r.id DESC LIMIT 1) FROM bots b WHERE b.gone = 0)
		ORDER BY closed_at DESC, id`, scanRun)
}

// RunByID returns one run.
func RunByID(ctx context.Context, q Queryer, id string) (RunRow, bool, error) {
	r, err := scanRun(q.QueryRowContext(ctx, `SELECT `+runCols+` FROM runs WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return RunRow{}, false, nil
	}
	return r, err == nil, err
}

// RunsPage returns a bot's runs, newest first, before a run (empty for the newest).
// next is the id to pass for the following page, empty at the end. chat keeps
// one chat's runs, "" those in no chat; nil keeps every run (DECISIONS 334).
func RunsPage(ctx context.Context, q Queryer, p provider.ID, botID string, chat *string, before string, limit int) (runs []RunRow, next string, err error) {
	query := `SELECT ` + runCols + ` FROM runs WHERE provider = ? AND bot_id = ? AND message_count > 0`
	args := []any{p, botID}
	if chat != nil {
		query += ` AND chat_id = ?`
		args = append(args, *chat)
	}
	if before != "" {
		b, ok, err := RunByID(ctx, q, before)
		if err != nil {
			return nil, "", err
		}
		if !ok {
			return nil, "", fmt.Errorf("run %s: %w", before, ErrNotFound)
		}
		query += ` AND (opened_at < ? OR (opened_at = ? AND id < ?))`
		args = append(args, ms(b.OpenedAt), ms(b.OpenedAt), b.ID)
	}
	query += ` ORDER BY opened_at DESC, id DESC LIMIT ?`
	args = append(args, limit+1)
	runs, err = queryAll(ctx, q, query, scanRun, args...)
	if err != nil {
		return nil, "", err
	}
	if len(runs) > limit {
		runs = runs[:limit]
		next = runs[limit-1].ID
	}
	return runs, next, nil
}

// MessagesForRun returns a run's messages, oldest first.
func MessagesForRun(ctx context.Context, q Queryer, runID string) ([]MessageRow, error) {
	return queryAll(ctx, q, `SELECT `+msgCols+` FROM messages WHERE run_id = ? ORDER BY at, input_seq, entry_id`, scanMessage, runID)
}

const artifactCols = `id, run_id, kind, url, title, context, source, at`

func scanArtifact(sc interface{ Scan(...any) error }) (ArtifactRow, error) {
	var a ArtifactRow
	var at int64
	err := sc.Scan(&a.ID, &a.RunID, &a.Kind, &a.URL, &a.Title, &a.Context, &a.Source, &at)
	a.At = fromMs(at)
	return a, err
}

// artifactSource is the source a row stores: a row from before sources
// were kept came from a message.
func artifactSource(s string) string {
	if s == ArtifactFromReceipt {
		return s
	}
	return ArtifactFromMessage
}

// ArtifactsOfRun returns a run's artifacts, oldest first.
func ArtifactsOfRun(ctx context.Context, q Queryer, runID string) ([]ArtifactRow, error) {
	return queryAll(ctx, q, `SELECT `+artifactCols+` FROM artifacts WHERE run_id = ? ORDER BY at, id`, scanArtifact, runID)
}

// AgentArtifact is an artifact with the agent whose run made or linked it.
type AgentArtifact struct {
	ArtifactRow
	Provider provider.ID
	BotID    string
}

// ArtifactsNewest returns artifacts with their run's agent, newest first, at
// most limit: one agent's when botID is set, else every agent's.
func ArtifactsNewest(ctx context.Context, q Queryer, p provider.ID, botID string, limit int) ([]AgentArtifact, error) {
	cols := `a.id, a.run_id, a.kind, a.url, a.title, a.context, a.source, a.at, r.provider, r.bot_id`
	scan := func(sc interface{ Scan(...any) error }) (AgentArtifact, error) {
		var a AgentArtifact
		var at int64
		err := sc.Scan(&a.ID, &a.RunID, &a.Kind, &a.URL, &a.Title, &a.Context, &a.Source, &at, &a.Provider, &a.BotID)
		a.At = fromMs(at)
		return a, err
	}
	if botID != "" {
		return queryAll(ctx, q, `SELECT `+cols+` FROM artifacts a JOIN runs r ON r.id = a.run_id
			WHERE r.provider = ? AND r.bot_id = ? ORDER BY a.at DESC, a.id LIMIT ?`, scan, p, botID, limit)
	}
	return queryAll(ctx, q, `SELECT `+cols+` FROM artifacts a JOIN runs r ON r.id = a.run_id ORDER BY a.at DESC, a.id LIMIT ?`, scan, limit)
}

// ArtifactsActiveSince returns, by run id, the artifacts of every open run and
// of every run active after since.
func ArtifactsActiveSince(ctx context.Context, q Queryer, since time.Time) (map[string][]ArtifactRow, error) {
	arts, err := queryAll(ctx, q, `SELECT a.id, a.run_id, a.kind, a.url, a.title, a.context, a.source, a.at FROM artifacts a JOIN runs r ON r.id = a.run_id
		WHERE r.closed_at IS NULL OR r.last_activity_at >= ? ORDER BY a.at, a.id`, scanArtifact, ms(since))
	if err != nil {
		return nil, err
	}
	out := map[string][]ArtifactRow{}
	for _, a := range arts {
		out[a.RunID] = append(out[a.RunID], a)
	}
	return out, nil
}

// BotKeyOf is the map key the counting reads use.
func BotKeyOf(p provider.ID, botID string) string { return botKey(p, botID) }

// OpenInterruptCounts counts each bot's open and resolving interrupts (snoozed ones wait).
func OpenInterruptCounts(ctx context.Context, q Queryer) (map[string]int, error) {
	rows, err := q.QueryContext(ctx, `SELECT provider, bot_id, COUNT(*) FROM interrupts
		WHERE state IN ('open', 'resolving') AND bot_id IS NOT NULL GROUP BY provider, bot_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var p, botID string
		var n int
		if err := rows.Scan(&p, &botID, &n); err != nil {
			return nil, err
		}
		out[botKey(provider.ID(p), botID)] = n
	}
	return out, rows.Err()
}

// ReceiptCompliance is each bot's share of runs closed after since that carried
// a valid receipt (proto Bot.receipt_compliance). Bots with no closed run are absent.
func ReceiptCompliance(ctx context.Context, q Queryer, since time.Time) (map[string]float64, error) {
	rows, err := q.QueryContext(ctx, `SELECT provider, bot_id, COUNT(*), SUM(CASE WHEN source = 'receipt' THEN 1 ELSE 0 END)
		FROM runs WHERE closed_at >= ? AND message_count > 0 GROUP BY provider, bot_id`, ms(since))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]float64{}
	for rows.Next() {
		var p, botID string
		var total, withReceipt int
		if err := rows.Scan(&p, &botID, &total, &withReceipt); err != nil {
			return nil, err
		}
		if total > 0 {
			out[botKey(provider.ID(p), botID)] = float64(withReceipt) / float64(total)
		}
	}
	return out, rows.Err()
}

// Providers returns every provider's state.
func Providers(ctx context.Context, q Queryer) ([]ProviderRow, error) {
	return queryAll(ctx, q, `SELECT provider, health, reason, since, last_ok_at FROM provider_state ORDER BY provider`, scanProvider)
}

// EventSeqs returns the first and last event seq (0 and 0 when there are none).
func EventSeqs(ctx context.Context, q Queryer) (first, last int64, err error) {
	err = q.QueryRowContext(ctx, `SELECT COALESCE(MIN(seq), 0), COALESCE(MAX(seq), 0) FROM events`).Scan(&first, &last)
	return first, last, err
}

// InputCount is how many inputs a rebuild goes through.
func InputCount(ctx context.Context, q Queryer) (n int, err error) {
	err = q.QueryRowContext(ctx, `SELECT COUNT(*) FROM inputs`).Scan(&n)
	return n, err
}

// EventsBetween returns committed events with after < seq <= upTo, in order.
func EventsBetween(ctx context.Context, q Queryer, after, upTo int64) ([]Event, error) {
	rows, err := q.QueryContext(ctx, `SELECT seq, payload FROM events WHERE seq > ? AND seq <= ? ORDER BY seq`, after, upTo)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var seq int64
		var payload []byte
		if err := rows.Scan(&seq, &payload); err != nil {
			return nil, err
		}
		var e Event
		if err := json.Unmarshal(payload, &e); err != nil {
			return nil, fmt.Errorf("event %d: %w", seq, err)
		}
		e.Seq = seq
		out = append(out, e)
	}
	return out, rows.Err()
}

// MessageByEntry returns one message.
func MessageByEntry(ctx context.Context, q Queryer, p provider.ID, botID, entryID string) (MessageRow, bool, error) {
	m, err := scanMessage(q.QueryRowContext(ctx, `SELECT `+msgCols+` FROM messages WHERE provider = ? AND bot_id = ? AND entry_id = ?`, p, botID, entryID))
	if err == sql.ErrNoRows {
		return MessageRow{}, false, nil
	}
	return m, err == nil, err
}

// LatestRawHash is the content hash of the newest version Semper has of an entry.
func LatestRawHash(ctx context.Context, q Queryer, p provider.ID, botID, entryID string) (string, error) {
	var h string
	err := q.QueryRowContext(ctx, `SELECT content_hash FROM raw_entries WHERE provider = ? AND bot_id = ? AND entry_id = ?
		ORDER BY input_seq DESC LIMIT 1`, p, botID, entryID).Scan(&h)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return h, err
}

// LatestRaw is the newest version Semper has of an entry, as it came.
func LatestRaw(ctx context.Context, q Queryer, p provider.ID, botID, entryID string) (json.RawMessage, bool, error) {
	var raw []byte
	err := q.QueryRowContext(ctx, `SELECT json FROM raw_entries WHERE provider = ? AND bot_id = ? AND entry_id = ?
		ORDER BY input_seq DESC LIMIT 1`, p, botID, entryID).Scan(&raw)
	if err == sql.ErrNoRows {
		return nil, false, nil
	}
	return raw, err == nil, err
}

// AnswerTo is what the person answered a question with, once the program that
// asked has it: for one that did not hear Semper the first time.
func AnswerTo(ctx context.Context, q Queryer, p provider.ID, botID, askID string) (text string, ok bool, err error) {
	err = q.QueryRowContext(ctx, `SELECT text FROM messages WHERE provider = ? AND bot_id = ? AND reply_to_id = ? AND role = 'user'
		AND handed_at IS NOT NULL ORDER BY at DESC, input_seq DESC LIMIT 1`, p, botID, askID).Scan(&text)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	return text, err == nil, err
}

// LatestAnswer returns the newest answer queued for an interrupt.
func LatestAnswer(ctx context.Context, q Queryer, interruptID string) (OutboxRow, bool, error) {
	r, err := scanOutbox(q.QueryRowContext(ctx, `SELECT `+outboxCols+` FROM outbox WHERE kind = ?
		AND json_extract(CAST(body AS TEXT), '$.interrupt_id') = ? ORDER BY created_at DESC, nonce DESC LIMIT 1`, OutboxAnswer, interruptID))
	if err == sql.ErrNoRows {
		return OutboxRow{}, false, nil
	}
	return r, err == nil, err
}

// InterruptByID returns one interrupt.
func InterruptByID(ctx context.Context, q Queryer, id string) (InterruptRow, bool, error) {
	in, err := scanInterrupt(q.QueryRowContext(ctx, `SELECT `+intCols+` FROM interrupts WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return InterruptRow{}, false, nil
	}
	return in, err == nil, err
}

// ---- duties (ARCHITECTURE 8.4) ----

// AllDuties returns every duty, by id.
func AllDuties(ctx context.Context, q Queryer) ([]DutyRow, error) {
	return queryAll(ctx, q, `SELECT `+dutyCols+` FROM duties ORDER BY id`, scanDuty)
}

// DutyByID returns one duty.
func DutyByID(ctx context.Context, q Queryer, id string) (DutyRow, bool, error) {
	d, err := scanDuty(q.QueryRowContext(ctx, `SELECT `+dutyCols+` FROM duties WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return DutyRow{}, false, nil
	}
	return d, err == nil, err
}

// RecentWindows returns a duty's last decided windows, oldest first.
func RecentWindows(ctx context.Context, q Queryer, dutyID string, limit int) ([]DutyWindowRow, error) {
	out, err := queryAll(ctx, q, `SELECT `+windowCols+` FROM duty_windows WHERE duty_id = ? ORDER BY due_at DESC LIMIT ?`, scanWindow, dutyID, limit)
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, err
}

// LastWindows returns, by duty id, the due time of its newest decided window:
// the timers reactor catches up from there on start.
func LastWindows(ctx context.Context, q Queryer) (map[string]time.Time, error) {
	rows, err := q.QueryContext(ctx, `SELECT duty_id, MAX(due_at) FROM duty_windows GROUP BY duty_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]time.Time{}
	for rows.Next() {
		var id string
		var due int64
		if err := rows.Scan(&id, &due); err != nil {
			return nil, err
		}
		out[id] = fromMs(due)
	}
	return out, rows.Err()
}

// WindowsMissedSince returns the windows missed after since, oldest first:
// each keeps its agent's health at missed for 24 h.
func WindowsMissedSince(ctx context.Context, q Queryer, since time.Time) ([]DutyWindowRow, error) {
	return queryAll(ctx, q, `SELECT `+windowCols+` FROM duty_windows WHERE state = 'missed' AND decided_at > ? ORDER BY decided_at, duty_id`,
		scanWindow, ms(since))
}

// LastAgentEntry is the entry id of a run's last message from the agent: what
// a rating's vote is on (DECISIONS 077). Empty when the agent wrote nothing.
func LastAgentEntry(ctx context.Context, q Queryer, runID string) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, `SELECT entry_id FROM messages WHERE run_id = ? AND role IN ('bot', 'approval') AND entry_id NOT LIKE 'noid:%'
		ORDER BY at DESC, input_seq DESC LIMIT 1`, runID).Scan(&id)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return id, err
}

// OutboxByRequestID returns the outbox row a client request made, if any.
func OutboxByRequestID(ctx context.Context, q Queryer, id string) (OutboxRow, bool, error) {
	r, err := scanOutbox(q.QueryRowContext(ctx, `SELECT `+outboxCols+` FROM outbox WHERE client_request_id = ?`, id))
	if err == sql.ErrNoRows {
		return OutboxRow{}, false, nil
	}
	return r, err == nil, err
}

// HeldMessages lists the messages Semper holds for an agent that reports to
// it, oldest first (DECISIONS 175).
func HeldMessages(ctx context.Context, q Queryer, p provider.ID, botID string) ([]MessageRow, error) {
	return queryAll(ctx, q, `SELECT `+msgCols+` FROM messages WHERE provider = ? AND bot_id = ? AND held = 1 ORDER BY at, entry_id`, scanMessage, p, botID)
}

// BotIDs lists every agent of one provider Semper has a row for, gone ones
// too, by id.
func BotIDs(ctx context.Context, q Queryer, p provider.ID) ([]string, error) {
	return queryAll(ctx, q, `SELECT bot_id FROM bots WHERE provider = ? ORDER BY bot_id`, func(sc interface{ Scan(...any) error }) (string, error) {
		var id string
		return id, sc.Scan(&id)
	}, p)
}
