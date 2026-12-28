package api

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"

	"github.com/dalton-hq/semper/internal/engine"
)

// readTx runs fn inside one read transaction on its own connection, so every
// read in fn sees the same moment of the database.
//
// The transaction always ends, even when ctx was cancelled partway (a page
// reload, a closed window): the rollback does not use ctx. A connection whose
// transaction cannot be ended is thrown away instead of going back to the
// pool, where it would stay pinned to an old view and hide every later write,
// new sign-ins included.
func readTx(ctx context.Context, db *sql.DB, fn func(q engine.Queryer) error) (err error) {
	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("read connection: %w", err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "BEGIN"); err != nil {
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		return fmt.Errorf("begin read: %w", err)
	}
	defer func() {
		_, rerr := conn.ExecContext(context.Background(), "ROLLBACK")
		// A read interrupted by a cancelled ctx can leave its statement holding
		// the old view even after ROLLBACK, so such a connection is discarded too.
		if rerr != nil || ctx.Err() != nil {
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
	}()
	return fn(conn)
}

// ReadTx is readTx for the daemon's other readers.
func ReadTx(ctx context.Context, db *sql.DB, fn func(q engine.Queryer) error) error {
	return readTx(ctx, db, fn)
}

// steady runs reads on the pool without the caller's cancellation. A read
// interrupted partway can leave its connection pinned to an old view of the
// database (see readTx); these reads are local and take milliseconds, so
// letting them finish is the safe choice.
type steady struct{ db *sql.DB }

func (s steady) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	return s.db.QueryContext(context.WithoutCancel(ctx), q, args...)
}

func (s steady) QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row {
	return s.db.QueryRowContext(context.WithoutCancel(ctx), q, args...)
}

// Steady wraps a read pool so its reads are never interrupted (for the daemon's
// other readers, such as the event backlog).
func Steady(db *sql.DB) engine.Queryer { return steady{db} }
