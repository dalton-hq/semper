package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"time"

	_ "modernc.org/sqlite" // the "sqlite" driver, pure Go
)

// maxReaders caps the read-only pool. A local daemon has few API readers.
const maxReaders = 4

// pragmas run on every new connection, in this order. busy_timeout is first
// so the others wait for a lock instead of failing.
var pragmas = []string{
	"busy_timeout(5000)",
	"journal_mode(WAL)",
	"synchronous(NORMAL)",
	"foreign_keys(ON)",
	// A big write, such as a rebuild of the history, leaves a log file of its
	// size behind. SQLite cuts it back to this once it is written over.
	"journal_size_limit(67108864)",
}

// Options configures Open.
type Options struct {
	// NormalizeVersion is this binary's normalizer version, 1 or more. Open
	// stores it in meta while the database has no inputs and no stored
	// version. It never overwrites a stored version.
	NormalizeVersion int
	// Now gives applied_at for new migrations. Default time.Now.
	Now func() time.Time
}

// DB is an open Semper database.
type DB struct {
	writer *sql.DB
	reader *sql.DB
}

// Open opens or creates the database file at path, applies any pending
// migrations and stores the normalize version on a fresh database. The
// directory must exist. It refuses a database with a migration this binary
// does not know (ErrSchemaTooNew).
func Open(ctx context.Context, path string, o Options) (*DB, error) {
	db, err := open(ctx, path, o)
	if err != nil {
		return nil, fmt.Errorf("open store %s: %w", path, err)
	}
	return db, nil
}

func open(ctx context.Context, path string, o Options) (*DB, error) {
	if o.NormalizeVersion < 1 {
		return nil, fmt.Errorf("normalize version is %d, want 1 or more", o.NormalizeVersion)
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	ms, err := loadMigrations(embedded)
	if err != nil {
		return nil, err
	}

	w, err := openPool(ctx, path, false)
	if err != nil {
		return nil, err
	}
	if err := migrate(ctx, w, ms, o.Now); err != nil {
		w.Close()
		return nil, err
	}
	if err := initNormalizeVersion(ctx, w, o.NormalizeVersion); err != nil {
		w.Close()
		return nil, err
	}
	// The reader opens last: mode=ro cannot create the file.
	r, err := openPool(ctx, path, true)
	if err != nil {
		w.Close()
		return nil, err
	}
	return &DB{writer: w, reader: r}, nil
}

// Writer returns the pool with the one write connection. Only the engine's
// writer goroutine uses it (ARCHITECTURE 6.2). A transaction holds the
// connection, so pass the *sql.Tx down instead of calling Writer again.
func (db *DB) Writer() *sql.DB { return db.writer }

// Reader returns the read-only pool for API handlers. It cannot write.
func (db *DB) Reader() *sql.DB { return db.reader }

// Close closes both pools, the writer last, and waits for any connection
// database/sql is still opening (steady.go). A connection in use closes when
// it is let go. Closing twice is safe.
func (db *DB) Close() error {
	if err := errors.Join(db.reader.Close(), db.writer.Close()); err != nil {
		return fmt.Errorf("close store: %w", err)
	}
	return nil
}

// openPool opens a pool on path with the pragmas set on every connection. The
// write pool has exactly one connection and starts transactions with BEGIN
// IMMEDIATE. The read pool opens the file read-only (mode=ro) and also sets
// query_only. Neither pool hands the driver a context that can be cancelled
// (steady.go).
func openPool(ctx context.Context, path string, readOnly bool) (*sql.DB, error) {
	q := url.Values{}
	for _, p := range pragmas {
		q.Add("_pragma", p)
	}
	conns := 1
	if readOnly {
		q.Set("mode", "ro")
		q.Add("_pragma", "query_only(1)")
		conns = maxReaders
	} else {
		q.Set("_txlock", "immediate")
	}
	// A file: URI, so the path is escaped and mode=ro reaches SQLite.
	dsn := "file:" + (&url.URL{Path: path}).EscapedPath() + "?" + q.Encode()

	connector, err := newSteadyConnector(dsn)
	if err != nil {
		return nil, err
	}
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(conns)
	db.SetMaxIdleConns(conns)
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, err
	}
	// WAL can fail quietly, e.g. on a network file system. Readers need it to
	// run beside the writer.
	var mode string
	if err := db.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil {
		db.Close()
		return nil, fmt.Errorf("read journal mode: %w", err)
	}
	if mode != "wal" {
		db.Close()
		return nil, fmt.Errorf("journal mode is %q, want wal", mode)
	}
	return db, nil
}
