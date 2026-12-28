package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
)

// MetaNormalizeVersion is the meta key for the normalizer version the
// projections were built with (ARCHITECTURE 6.5).
const MetaNormalizeVersion = "normalize_version"

// ErrNotFound means meta has no value for the key.
var ErrNotFound = errors.New("not found in meta")

// Queryer is the part of *sql.DB, *sql.Tx and *sql.Conn that meta access
// needs. Inside a write transaction, pass the *sql.Tx: the writer has one
// connection, and the transaction holds it.
type Queryer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// GetMeta returns the value stored under key, or an error wrapping
// ErrNotFound.
func GetMeta(ctx context.Context, q Queryer, key string) (string, error) {
	var v string
	err := q.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("meta %s: %w", key, ErrNotFound)
	}
	if err != nil {
		return "", fmt.Errorf("read meta %s: %w", key, err)
	}
	return v, nil
}

// SetMeta stores value under key, replacing any old value.
func SetMeta(ctx context.Context, q Queryer, key, value string) error {
	_, err := q.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES (?, ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value`, key, value)
	if err != nil {
		return fmt.Errorf("write meta %s: %w", key, err)
	}
	return nil
}

// NormalizeVersion returns the normalizer version stored in meta. serve must
// refuse to start while it is older than the binary's and offer a replay
// (ARCHITECTURE 6.5). A missing version gives an error wrapping ErrNotFound:
// treat it as older.
func (db *DB) NormalizeVersion(ctx context.Context) (int, error) {
	s, err := GetMeta(ctx, db.reader, MetaNormalizeVersion)
	if err != nil {
		return 0, err
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("meta %s: %q is not a number", MetaNormalizeVersion, s)
	}
	return v, nil
}

// initNormalizeVersion stores v when meta has no normalize version and the
// database has no inputs yet. With inputs, the version they were normalized
// with is unknown, so it stays missing and serve asks for a replay. A version
// that is there is only read: opening the store never waits for another
// process's write to end.
func initNormalizeVersion(ctx context.Context, w *sql.DB, v int) error {
	if _, err := GetMeta(ctx, w, MetaNormalizeVersion); err == nil {
		return nil
	} else if !errors.Is(err, ErrNotFound) {
		return err
	}
	_, err := w.ExecContext(ctx, `INSERT INTO meta (key, value)
		SELECT ?, ? WHERE NOT EXISTS (SELECT 1 FROM inputs)
		ON CONFLICT (key) DO NOTHING`, MetaNormalizeVersion, strconv.Itoa(v))
	if err != nil {
		return fmt.Errorf("store the normalize version: %w", err)
	}
	return nil
}
