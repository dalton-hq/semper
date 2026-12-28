package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
)

// The approval history (DECISIONS 207) is read from the input log, never
// kept apart: every command the person gave is an input already, with its
// time, its agent, where it came from and what was shown, and every
// delivery's end is an outbox input with the same nonce. Nothing here writes.

// HistoryKinds are the commands the history lists: answers, dismissals and
// Not now, stops, sends and routine actions.
var HistoryKinds = []string{CommandAnswer, CommandDismiss, CommandSnooze, CommandStop, CommandSend, CommandRoutine}

// CommandFilter narrows Commands. Kinds is required: no kind, no command.
type CommandFilter struct {
	Kinds     []string
	Provider  provider.ID // with BotID: one agent
	BotID     string
	BeforeSeq int64 // only inputs before this one; 0 for the newest
	Limit     int   // 0 means 50; at most 500
}

// CommandRow is one command input and how its delivery ended.
type CommandRow struct {
	Seq      int64
	At       time.Time
	Provider provider.ID
	BotID    string
	Command  CommandInput
	// Outcome is the outbox input that ended its delivery; nil while it is
	// on its way, and for a command that stays in Semper.
	Outcome *OutboxInput
}

// Commands returns command inputs of the given kinds, newest first.
func Commands(ctx context.Context, q Queryer, f CommandFilter) ([]CommandRow, error) {
	if len(f.Kinds) == 0 {
		return nil, nil
	}
	limit := f.Limit
	switch {
	case limit <= 0:
		limit = 50
	case limit > 500:
		limit = 500
	}
	where := []string{`kind = 'command'`, `json_extract(CAST(payload AS TEXT), '$.command.kind') IN (` + marks(len(f.Kinds)) + `)`}
	var args []any
	for _, k := range f.Kinds {
		args = append(args, k)
	}
	if f.BeforeSeq > 0 {
		where = append(where, `seq < ?`)
		args = append(args, f.BeforeSeq)
	}
	if f.BotID != "" {
		where = append(where, `provider = ? AND bot_id = ?`)
		args = append(args, f.Provider, f.BotID)
	}
	args = append(args, limit)
	rows, err := q.QueryContext(ctx, `SELECT seq, at, provider, bot_id, payload FROM inputs WHERE `+strings.Join(where, " AND ")+
		` ORDER BY seq DESC LIMIT ?`, args...)
	if err != nil {
		return nil, fmt.Errorf("read commands: %w", err)
	}
	defer rows.Close()
	var out []CommandRow
	for rows.Next() {
		c, err := scanCommand(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read commands: %w", err)
	}
	if err := outcomes(ctx, q, out); err != nil {
		return nil, err
	}
	return out, nil
}

// AnswerOf returns the latest answer Semper recorded for an interrupt, with
// how it went.
func AnswerOf(ctx context.Context, q Queryer, interruptID string) (CommandRow, bool, error) {
	row := q.QueryRowContext(ctx, `SELECT seq, at, provider, bot_id, payload FROM inputs WHERE kind = 'command'
		AND seq IN (SELECT command_input_seq FROM outbox WHERE kind = ? AND json_extract(CAST(body AS TEXT), '$.interrupt_id') = ?)
		ORDER BY seq DESC LIMIT 1`, OutboxAnswer, interruptID)
	c, err := scanCommand(row)
	if err == sql.ErrNoRows {
		return CommandRow{}, false, nil
	}
	if err != nil {
		return CommandRow{}, false, err
	}
	out := []CommandRow{c}
	if err := outcomes(ctx, q, out); err != nil {
		return CommandRow{}, false, err
	}
	return out[0], true, nil
}

func scanCommand(sc interface{ Scan(...any) error }) (CommandRow, error) {
	var c CommandRow
	var at int64
	var p, bot sql.NullString
	var payload []byte
	if err := sc.Scan(&c.Seq, &at, &p, &bot, &payload); err != nil {
		return CommandRow{}, err
	}
	var in Input
	if err := json.Unmarshal(payload, &in); err != nil || in.Command == nil {
		return CommandRow{}, fmt.Errorf("command input %d: %v", c.Seq, err)
	}
	c.At, c.Provider, c.BotID, c.Command = fromMs(at), provider.ID(p.String), bot.String, *in.Command
	return c, nil
}

// outcomes fills in how each command's delivery ended, from the outbox
// inputs that carry its nonce.
func outcomes(ctx context.Context, q Queryer, cs []CommandRow) error {
	byNonce := map[string]int{}
	var args []any
	from := int64(0)
	for i, c := range cs {
		if c.Command.Nonce == "" {
			continue
		}
		byNonce[c.Command.Nonce] = i
		args = append(args, c.Command.Nonce)
		if from == 0 || c.Seq < from {
			from = c.Seq
		}
	}
	if len(args) == 0 {
		return nil
	}
	rows, err := q.QueryContext(ctx, `SELECT payload FROM inputs WHERE kind = 'outbox' AND seq > ?
		AND json_extract(CAST(payload AS TEXT), '$.outbox.nonce') IN (`+marks(len(args))+`) ORDER BY seq`, append([]any{from}, args...)...)
	if err != nil {
		return fmt.Errorf("read outcomes: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var payload []byte
		if err := rows.Scan(&payload); err != nil {
			return err
		}
		var in Input
		if json.Unmarshal(payload, &in) != nil || in.Outbox == nil {
			continue
		}
		if i, ok := byNonce[in.Outbox.Nonce]; ok {
			o := *in.Outbox
			cs[i].Outcome = &o // the last one wins: a check after an unclear answer
		}
	}
	return rows.Err()
}

// marks is n question marks for an IN list.
func marks(n int) string {
	return strings.TrimSuffix(strings.Repeat("?, ", n), ", ")
}
