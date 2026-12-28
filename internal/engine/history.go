package engine

import (
	"context"
	"database/sql"
	"time"
)

// HistoryStart is when Semper's history starts: the time of its first
// input. False when it has none yet.
func HistoryStart(ctx context.Context, q Queryer) (time.Time, bool, error) {
	var at sql.NullInt64
	if err := q.QueryRowContext(ctx, `SELECT MIN(at) FROM inputs`).Scan(&at); err != nil {
		return time.Time{}, false, err
	}
	if !at.Valid {
		return time.Time{}, false, nil
	}
	return fromMs(at.Int64), true, nil
}

// WindowsDueSince returns every duty window decided with a due time after
// since, by duty id, oldest first.
func WindowsDueSince(ctx context.Context, q Queryer, since time.Time) (map[string][]DutyWindowRow, error) {
	rows, err := queryAll(ctx, q, `SELECT `+windowCols+` FROM duty_windows WHERE due_at >= ? ORDER BY due_at, duty_id`, scanWindow, ms(since))
	if err != nil {
		return nil, err
	}
	out := map[string][]DutyWindowRow{}
	for _, w := range rows {
		out[w.DutyID] = append(out[w.DutyID], w)
	}
	return out, nil
}
