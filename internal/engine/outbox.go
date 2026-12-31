package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
)

// Outbox states (ARCHITECTURE 10). The outbox is operational state: replay
// never touches it and never delivers anything.
const (
	OutboxQueued     = "queued"
	OutboxDelivering = "delivering"
	OutboxChecking   = "checking"
	OutboxDone       = "done"
	OutboxFailed     = "failed"
)

// OutboxAnswer is an answer's outbox kind. The schema names it after the
// first answers Semper planned (approvals); it holds every answer.
const OutboxAnswer = "resolve_approval"

// OutboxAction holds the verbs that act on an agent: Stop, and Run now, Pause
// and Resume on a routine, each with an ActionBody (migration 0005). Routine
// actions, which had their own kind on the Claude routines branch, are verbs
// here (DECISIONS 089).
const OutboxAction = "action"

// ActionBody is a verb's outbox body.
type ActionBody struct {
	Verb      string `json:"verb"`
	RunID     string `json:"run_id,omitempty"` // stop: Semper's run
	RoutineID string `json:"routine_id,omitempty"`
	Action    string `json:"action,omitempty"` // routine: run_now, pause or resume
}

// AnswerBody is an answer's outbox body.
type AnswerBody struct {
	InterruptID string            `json:"interrupt_id"`
	EntryID     string            `json:"entry_id"`
	AskKind     string            `json:"ask_kind"`
	Action      string            `json:"action"`
	Values      []string          `json:"values,omitempty"`
	Steps       []fact.StepAnswer `json:"steps,omitempty"`
	Text        string            `json:"text,omitempty"`
	RunID       string            `json:"run_id,omitempty"`
	RequestID   string            `json:"request_id,omitempty"`
	Generation  *int64            `json:"generation,omitempty"`
	Draft       json.RawMessage   `json:"draft,omitempty"`
	Platform    string            `json:"platform,omitempty"`
	// Where the answer came from, when not this computer's own door:
	// ClientPhone and the paired device (DECISIONS 223).
	Client   string `json:"client,omitempty"`
	DeviceID string `json:"device_id,omitempty"`
	// An email draft's signature as shown.
	ShownSignature *string `json:"shown_signature_html,omitempty"`
	// A sign-in or a secret: which fields, and whether to save them in the
	// provider. The values are never here.
	Fields         []string `json:"fields,omitempty"`
	SaveInProvider bool     `json:"save_in_provider,omitempty"`
}

// OutboxRow is one command waiting for, or done with, delivery.
type OutboxRow struct {
	Nonce           string
	CommandInputSeq int64
	ClientRequestID string
	Provider        provider.ID
	BotID           string
	Kind            string // send
	Body            json.RawMessage
	State           string
	Attempts        int
	LastError       string
	Result          string // accepted | rejected | unknown, once finished
	CreatedAt       time.Time
	UpdatedAt       time.Time

	// Set by the outbox reactor for the delivery input only; not stored on
	// the row. Note is what the provider said; Settles closes an ask whose
	// answer no read shows (DECISIONS 081); Gone closes an ask the provider
	// no longer has, never as answered (DECISIONS 286).
	Note    string
	Settles bool
	Gone    bool
}

// SendBody is a send's outbox body.
type SendBody struct {
	Text      string `json:"text"`
	ReplyToID string `json:"reply_to_id,omitempty"`
	ChatID    string `json:"chat_id,omitempty"` // the agent's chat it is for (DECISIONS 334)
	// The files to send, by id; the outbox reads their bytes from the
	// attachments folder at delivery (DECISIONS 133).
	Attachments []fact.Attachment `json:"attachments,omitempty"`
}

// MaxBatch is how many agents one message reaches at most (DECISIONS 050).
const MaxBatch = 10

// ErrBatchFull refuses a send that would take a batch past MaxBatch.
var ErrBatchFull = errors.New("a batch reaches at most 10 agents")

// RecordSend records a send command and queues it in one transaction
// (ARCHITECTURE 10). A client request id seen before returns the first send
// and records nothing. A send in a batch that already has MaxBatch sends is
// refused, and so is one carrying a pinned note its agent should not get
// now (ErrNoteNotDue), checked in the writer so sends that race cannot pass.
func (w *Writer) RecordSend(ctx context.Context, p provider.ID, botID string, c CommandInput) (OutboxRow, error) {
	body, err := json.Marshal(SendBody{Text: c.Text, ReplyToID: c.ReplyToID, ChatID: c.ChatID, Attachments: c.Attachments})
	if err != nil {
		return OutboxRow{}, err
	}
	var check func(Tx, time.Time) error
	if c.BatchID != "" || len(c.NoteIDs) > 0 || c.KeepGoingStep != "" {
		check = func(tx Tx, _ time.Time) error {
			if c.KeepGoingStep != "" {
				// Keep going's step, still ready when it is queued (DECISIONS 288).
				if err := checkKeepGoingSend(tx, p, botID, c); err != nil {
					return err
				}
			}
			if c.BatchID != "" && len(tx.SendsInBatch(c.BatchID)) >= MaxBatch {
				return ErrBatchFull
			}
			return checkNotes(tx, p, botID, c.NoteIDs)
		}
	}
	return w.recordCommand(ctx, p, botID, c, CommandSend, body, check)
}

// ErrAnswering refuses a second answer while the first is on its way, and
// ErrAskOver one to an ask that ended.
var (
	ErrAnswering = errors.New("an answer to this ask is already on its way")
	ErrAskOver   = errors.New("this ask is no longer open")
)

// RecordAnswer records an answer to an ask and queues it, like RecordSend.
func (w *Writer) RecordAnswer(ctx context.Context, p provider.ID, botID string, c CommandInput) (OutboxRow, error) {
	// What a person types into a sign-in or a secret never enters an input
	// or the outbox: only which fields.
	if provider.Typed(c.Action) && (len(c.Values) > 0 || c.Text != "" || len(c.Steps) > 0 || len(c.Draft) > 0) {
		return OutboxRow{}, fmt.Errorf("record answer: a %s carries only field ids, never a value", c.Action)
	}
	body, err := json.Marshal(AnswerBody{InterruptID: c.InterruptID, EntryID: c.EntryID, AskKind: c.AskKind, Action: c.Action,
		Values: c.Values, Steps: c.Steps, Text: c.Text, RunID: c.RunID, RequestID: c.RequestID, Generation: c.Generation, Draft: c.Draft, Platform: c.Platform,
		ShownSignature: c.ShownSignature, Fields: c.Fields, SaveInProvider: c.SaveInProvider, Client: c.Client, DeviceID: c.DeviceID})
	if err != nil {
		return OutboxRow{}, err
	}
	return w.recordCommand(ctx, p, botID, c, OutboxAnswer, body, func(tx Tx, at time.Time) error { return checkAnswer(tx, p, c.InterruptID, at) })
}

// checkAnswer refuses an answer to an ask that takes none now. It runs in the
// writer, so of two answers in the same moment, one from a phone, only the
// first counts. An agent that reports to Semper says how long it waits: a yes
// after that reaches nobody, also while the timer that ends the ask is late.
func checkAnswer(tx Tx, p provider.ID, interruptID string, at time.Time) error {
	in, ok := tx.Interrupt(interruptID)
	if err := tx.Err(); err != nil || !ok {
		return err
	}
	switch {
	case in.State == IntResolving:
		return ErrAnswering
	case !in.Active(), Echoes(p) && DeadlineHard(in) && !at.Before(*in.DeadlineAt):
		return ErrAskOver
	}
	return nil
}

// RecordAction records a verb and queues it, like RecordSend: Stop, or Run
// now, Pause or Resume on a routine. A rating stays in Semper: it records the
// input and queues nothing, and the row returned is empty.
func (w *Writer) RecordAction(ctx context.Context, p provider.ID, botID string, c CommandInput) (OutboxRow, error) {
	if !verbs[c.Kind] {
		return OutboxRow{}, fmt.Errorf("record action: %q is not a verb", c.Kind)
	}
	if c.Kind == CommandRate {
		err := w.submit(ctx, job{fn: func(tx Tx, at time.Time, evs *[]Event) error {
			return record(tx, Input{At: at, Kind: InputCommand, Provider: p, BotID: botID, Command: &c}, evs)
		}})
		return OutboxRow{}, err
	}
	b := ActionBody{Verb: c.Kind, RunID: c.OnRun, RoutineID: c.RoutineID}
	if c.Kind == CommandRoutine {
		b.Action = c.Action
	}
	body, err := json.Marshal(b)
	if err != nil {
		return OutboxRow{}, err
	}
	return w.recordCommand(ctx, p, botID, c, OutboxAction, body, nil)
}

// recordCommand records a command and its outbox row. check, when set, runs
// after the client request id lookup and can refuse the command.
func (w *Writer) recordCommand(ctx context.Context, p provider.ID, botID string, c CommandInput, kind string, body json.RawMessage, check func(Tx, time.Time) error) (OutboxRow, error) {
	var row OutboxRow
	err := w.submit(ctx, job{fn: func(tx Tx, at time.Time, out *[]Event) error {
		if c.ClientRequestID != "" {
			r, ok, err := tx.OutboxByRequest(c.ClientRequestID)
			if err != nil {
				return fmt.Errorf("find request %s: %w", c.ClientRequestID, err)
			}
			if ok {
				row = r
				return nil
			}
		}
		if check != nil {
			if err := check(tx, at); err != nil {
				return err
			}
		}
		in := Input{At: at, Kind: InputCommand, Provider: p, BotID: botID, Command: &c}
		if err := tx.AppendInput(&in); err != nil {
			return fmt.Errorf("append command: %w", err)
		}
		row = OutboxRow{Nonce: c.Nonce, CommandInputSeq: in.Seq, ClientRequestID: c.ClientRequestID, Provider: p, BotID: botID,
			Kind: kind, Body: body, State: OutboxQueued, CreatedAt: at, UpdatedAt: at}
		if err := tx.InsertOutbox(row); err != nil {
			return fmt.Errorf("queue %s: %w", kind, err)
		}
		return reduceInto(tx, in, out)
	}})
	return row, err
}

// UpdateOutbox saves a delivery step. A result (accepted, rejected or
// unknown) ends the delivery and is also recorded as an input, so the
// history shows it.
func (w *Writer) UpdateOutbox(ctx context.Context, r OutboxRow, result string) error {
	return w.submit(ctx, job{fn: func(tx Tx, at time.Time, out *[]Event) error {
		r.UpdatedAt = at
		if result != "" {
			r.Result = result
		}
		if err := tx.UpdateOutbox(r); err != nil {
			return fmt.Errorf("update outbox %s: %w", r.Nonce, err)
		}
		if result == "" {
			return nil
		}
		o := &OutboxInput{Nonce: r.Nonce, ClientRequestID: r.ClientRequestID, Result: result, Error: r.LastError, Note: r.Note}
		switch r.Kind {
		case OutboxAnswer:
			var b AnswerBody
			_ = json.Unmarshal(r.Body, &b)
			o.Kind, o.InterruptID, o.Action, o.Settles = CommandAnswer, b.InterruptID, b.Action, r.Settles && result == SendAccepted
			o.Gone = r.Gone && result == SendRejected
			o.Client, o.DeviceID = b.Client, b.DeviceID
			if Echoes(r.Provider) {
				o.Text = AnswerWords(b)
			}
		case OutboxAction:
			var b ActionBody
			_ = json.Unmarshal(r.Body, &b)
			o.Kind, o.RunID, o.RoutineID, o.Action = b.Verb, b.RunID, b.RoutineID, b.Action
		}
		return record(tx, Input{At: at, Kind: InputOutbox, Provider: r.Provider, BotID: r.BotID, Outbox: o}, out)
	}})
}

const outboxCols = `nonce, command_input_seq, client_request_id, provider, bot_id, kind, body, state, attempts, last_error, result, created_at, updated_at`

func scanOutbox(sc interface{ Scan(...any) error }) (OutboxRow, error) {
	var r OutboxRow
	var req, lastErr, result sql.NullString
	var created, updated int64
	var body []byte
	err := sc.Scan(&r.Nonce, &r.CommandInputSeq, &req, &r.Provider, &r.BotID, &r.Kind, &body, &r.State, &r.Attempts, &lastErr, &result, &created, &updated)
	r.ClientRequestID, r.LastError, r.Result = req.String, lastErr.String, result.String
	r.Body, r.CreatedAt, r.UpdatedAt = body, fromMs(created), fromMs(updated)
	return r, err
}

func (t *sqlTx) OutboxByRequest(id string) (OutboxRow, bool, error) {
	r, err := scanOutbox(t.tx.QueryRowContext(t.ctx, `SELECT `+outboxCols+` FROM outbox WHERE client_request_id = ?`, id))
	if err == sql.ErrNoRows {
		return OutboxRow{}, false, nil
	}
	return r, err == nil, err
}

func (t *sqlTx) InsertOutbox(r OutboxRow) error {
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO outbox (`+outboxCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.Nonce, r.CommandInputSeq, nullStr(r.ClientRequestID), r.Provider, r.BotID, r.Kind, []byte(r.Body), r.State, r.Attempts,
		nullStr(r.LastError), nullStr(r.Result), ms(r.CreatedAt), ms(r.UpdatedAt))
	return err
}

func (t *sqlTx) UpdateOutbox(r OutboxRow) error {
	res, err := t.tx.ExecContext(t.ctx, `UPDATE outbox SET state = ?, attempts = ?, last_error = ?, result = ?, updated_at = ? WHERE nonce = ?`,
		r.State, r.Attempts, nullStr(r.LastError), nullStr(r.Result), ms(r.UpdatedAt), r.Nonce)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return fmt.Errorf("no outbox row %s: %w", r.Nonce, ErrNotFound)
	}
	return nil
}

// PendingOutbox returns every row not finished yet, oldest first.
func PendingOutbox(ctx context.Context, q Queryer) ([]OutboxRow, error) {
	return queryAll(ctx, q, `SELECT `+outboxCols+` FROM outbox WHERE state IN ('queued', 'delivering', 'checking') ORDER BY created_at, nonce`, scanOutbox)
}

// OutboxByNonce returns one row.
func OutboxByNonce(ctx context.Context, q Queryer, nonce string) (OutboxRow, bool, error) {
	r, err := scanOutbox(q.QueryRowContext(ctx, `SELECT `+outboxCols+` FROM outbox WHERE nonce = ?`, nonce))
	if err == sql.ErrNoRows {
		return OutboxRow{}, false, nil
	}
	return r, err == nil, err
}

// What the person's answer to an approval reads as, when they typed nothing
// with it (DECISIONS 408).
const (
	WordsApproved = "Approved."
	WordsDenied   = "Denied."
)

// AnswerWords is an answer as the person gave it: what they typed, else the
// options they picked, by value (an agent that reports to Semper offers its
// options by their words, DECISIONS 175). A yes or a no to an approval is
// said as one, and words typed with a no stand for it.
func AnswerWords(b AnswerBody) string {
	switch b.Action {
	case provider.AnswerApprove:
		return WordsApproved
	case provider.AnswerDeny, provider.AnswerChange:
		if strings.TrimSpace(b.Text) != "" {
			return b.Text
		}
		return WordsDenied
	}
	if b.Action == "custom" || len(b.Values) == 0 {
		return b.Text
	}
	words := strings.Join(b.Values, ", ")
	if b.Text != "" {
		words += ". " + b.Text
	}
	return words
}
