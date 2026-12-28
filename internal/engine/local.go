package engine

import (
	"context"
	"fmt"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
)

// RecordLocal records a command that stays in Semper (Not now, Dismiss) and
// returns the interrupt as it is after the commit. Unlike RecordSend and
// RecordAnswer it queues nothing: no outbox row, nothing for a provider. The
// command is an input, so a replay rebuilds what it did.
func (w *Writer) RecordLocal(ctx context.Context, p provider.ID, botID string, c CommandInput) (InterruptRow, error) {
	if c.Kind != CommandSnooze && c.Kind != CommandDismiss {
		return InterruptRow{}, fmt.Errorf("record local command: %q is not a local command", c.Kind)
	}
	var out InterruptRow
	err := w.submit(ctx, job{fn: func(tx Tx, at time.Time, evs *[]Event) error {
		in := Input{At: at, Kind: InputCommand, Provider: p, BotID: botID, Command: &c}
		if err := record(tx, in, evs); err != nil {
			return fmt.Errorf("record %s: %w", c.Kind, err)
		}
		if row, ok := tx.Interrupt(c.InterruptID); ok {
			out = row
		}
		return tx.Err()
	}})
	return out, err
}
