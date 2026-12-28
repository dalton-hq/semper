package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// clock returns a fixed time, in unix ms, for applied_at.
func clock(ms int64) func() time.Time {
	return func() time.Time { return time.UnixMilli(ms) }
}

func testPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "semper.db")
}

func openTest(t *testing.T, path string, o Options) *DB {
	t.Helper()
	if o.NormalizeVersion == 0 {
		o.NormalizeVersion = 1
	}
	db, err := Open(context.Background(), path, o)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestOpenCreatesEveryTableOnAnEmptyDB(t *testing.T) {
	db := openTest(t, testPath(t), Options{})

	rows, err := db.Reader().QueryContext(context.Background(),
		`SELECT name FROM sqlite_master WHERE type = 'table'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	have := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		have[name] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}

	want := []string{
		"schema_migrations", "meta",
		"inputs", "raw_entries",
		"cursors", "outbox", "sessions",
		"events", "bots", "messages", "runs", "artifacts",
		"interrupts", "duties", "duty_windows", "provider_state",
	}
	for _, name := range want {
		if !have[name] {
			t.Errorf("table %s is missing", name)
		}
	}
}

// TestEveryIndexSurvivesTableRebuilds: a migration that copies a table to
// change a CHECK drops the old table's indexes with it. Each index the
// migrations made must still be there at the end: the outbox's, which 0026
// rebuilds after 0024 added one for the history (DECISIONS 207), and the
// interrupts', which 0027 rebuilds for hooks (DECISIONS 218).
func TestEveryIndexSurvivesTableRebuilds(t *testing.T) {
	db := openTest(t, testPath(t), Options{})
	for table, want := range map[string][]string{
		"outbox":     {"outbox_pending", "outbox_by_input"},
		"interrupts": {"interrupts_active", "interrupts_by_bot"},
	} {
		rows, err := db.Reader().QueryContext(context.Background(),
			`SELECT name FROM sqlite_master WHERE type = 'index' AND tbl_name = ? AND sql IS NOT NULL`, table)
		if err != nil {
			t.Fatal(err)
		}
		var have []string
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				t.Fatal(err)
			}
			have = append(have, name)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		rows.Close()
		for _, name := range want {
			if !slices.Contains(have, name) {
				t.Errorf("index %s is missing on %s; have %v", name, table, have)
			}
		}
	}
}

func TestSchemaConstraintsAreEnforced(t *testing.T) {
	db := openTest(t, testPath(t), Options{})
	ctx := context.Background()

	tests := []struct {
		name    string
		stmt    string
		wantErr string // "" means the statement must succeed
	}{
		{"valid cursor", `INSERT INTO cursors (provider, bot_id, tier) VALUES ('grokbot', 'b1', 'hot')`, ""},
		{"bad cursor tier", `INSERT INTO cursors (provider, bot_id, tier) VALUES ('grokbot', 'b2', 'lukewarm')`, "CHECK constraint failed"},
		{"bad input kind", `INSERT INTO inputs (at, kind, payload) VALUES (1, 'guess', '{}')`, "CHECK constraint failed"},
		{"bad bot health", `INSERT INTO bots (provider, bot_id, health) VALUES ('grokbot', 'b1', 'fine')`, "CHECK constraint failed"},
		{"raw entry without its input", `INSERT INTO raw_entries (provider, bot_id, entry_id, content_hash, json, first_seen_at, input_seq)
			VALUES ('grokbot', 'b1', 'e1', 'h1', '{}', 1, 999)`, "FOREIGN KEY constraint failed"},
		{"a command input", `INSERT INTO inputs (seq, at, kind, payload) VALUES (1, 1, 'command', '{}')`, ""},
		{"an action in the outbox", `INSERT INTO outbox (nonce, command_input_seq, provider, bot_id, kind, body, state, created_at, updated_at)
			VALUES ('n1', 1, 'grokbot', 'b1', 'action', '{}', 'queued', 1, 1)`, ""},
		{"an unknown outbox kind", `INSERT INTO outbox (nonce, command_input_seq, provider, bot_id, kind, body, state, created_at, updated_at)
			VALUES ('n2', 1, 'grokbot', 'b1', 'guess', '{}', 'queued', 1, 1)`, "CHECK constraint failed"},
		{"a rated run", `INSERT INTO runs (id, provider, bot_id, state, opened_at, last_activity_at, first_entry_id, last_entry_id, rating)
			VALUES ('r1', 'grokbot', 'b1', 'running', 1, 1, 'e1', 'e1', 'good')`, ""},
		{"an unknown rating", `INSERT INTO runs (id, provider, bot_id, state, opened_at, last_activity_at, first_entry_id, last_entry_id, rating)
			VALUES ('r2', 'grokbot', 'b1', 'running', 1, 1, 'e1', 'e1', 'meh')`, "CHECK constraint failed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := db.Writer().ExecContext(ctx, tt.stmt)
			switch {
			case tt.wantErr == "" && err != nil:
				t.Fatalf("Exec: %v", err)
			case tt.wantErr != "" && err == nil:
				t.Fatalf("Exec succeeded, want an error with %q", tt.wantErr)
			case tt.wantErr != "" && !strings.Contains(err.Error(), tt.wantErr):
				t.Fatalf("Exec error = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

func TestReopenAppliesNoMigration(t *testing.T) {
	path := testPath(t)

	first := openTest(t, path, Options{Now: clock(1_000)})
	if err := first.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	db := openTest(t, path, Options{Now: clock(2_000)})

	ms, err := loadMigrations(embedded)
	if err != nil {
		t.Fatal(err)
	}
	var want [][2]int64 // every migration once, applied at the first open
	for _, m := range ms {
		want = append(want, [2]int64{int64(m.version), 1_000})
	}
	if got := applied(t, db.Reader()); !slices.Equal(got, want) {
		t.Errorf("schema_migrations = %v, want %v", got, want)
	}
}

func TestPragmasOnEveryConnection(t *testing.T) {
	db := openTest(t, testPath(t), Options{})
	ctx := context.Background()

	pools := []struct {
		name  string
		pool  *sql.DB
		conns int
	}{
		{"writer", db.Writer(), 1},
		{"reader", db.Reader(), maxReaders},
	}
	want := []struct{ pragma, value string }{
		{"journal_mode", "wal"},
		{"synchronous", "1"}, // NORMAL
		{"foreign_keys", "1"},
		{"busy_timeout", "5000"},
		{"journal_size_limit", "67108864"},
	}
	for _, p := range pools {
		t.Run(p.name, func(t *testing.T) {
			// Hold the connections at once so each one is a distinct connection.
			for i := 0; i < p.conns; i++ {
				conn, err := p.pool.Conn(ctx)
				if err != nil {
					t.Fatalf("conn %d: %v", i, err)
				}
				defer conn.Close()
				for _, w := range want {
					var got string
					if err := conn.QueryRowContext(ctx, "PRAGMA "+w.pragma).Scan(&got); err != nil {
						t.Fatalf("conn %d: PRAGMA %s: %v", i, w.pragma, err)
					}
					if got != w.value {
						t.Errorf("conn %d: PRAGMA %s = %q, want %q", i, w.pragma, got, w.value)
					}
				}
			}
		})
	}
}

func TestReaderRefusesWrites(t *testing.T) {
	db := openTest(t, testPath(t), Options{})
	ctx := context.Background()
	if err := SetMeta(ctx, db.Writer(), "probe", "before"); err != nil {
		t.Fatal(err)
	}

	stmts := map[string]string{
		"insert":       `INSERT INTO meta (key, value) VALUES ('reader', 'wrote')`,
		"update":       `UPDATE meta SET value = 'after' WHERE key = 'probe'`,
		"delete":       `DELETE FROM meta WHERE key = 'probe'`,
		"create table": `CREATE TABLE reader_table (x INTEGER)`,
		"query_only off then insert": `PRAGMA query_only = 0;
			INSERT INTO meta (key, value) VALUES ('reader', 'wrote')`,
	}
	for name, stmt := range stmts {
		t.Run(name, func(t *testing.T) {
			if _, err := db.Reader().ExecContext(ctx, stmt); err == nil {
				t.Fatalf("reader ran %q without an error", stmt)
			}
		})
	}

	if got, err := GetMeta(ctx, db.Writer(), "probe"); err != nil || got != "before" {
		t.Errorf("probe = %q, %v; want %q", got, err, "before")
	}
	if _, err := GetMeta(ctx, db.Writer(), "reader"); !errors.Is(err, ErrNotFound) {
		t.Errorf("reader key: err = %v, want ErrNotFound", err)
	}
	var tables int
	if err := db.Writer().QueryRowContext(ctx,
		`SELECT count(*) FROM sqlite_master WHERE name = 'reader_table'`).Scan(&tables); err != nil {
		t.Fatal(err)
	}
	if tables != 0 {
		t.Errorf("reader created a table")
	}
}

func TestWriterHasOneConnection(t *testing.T) {
	db := openTest(t, testPath(t), Options{})
	ctx := context.Background()

	if got := db.Writer().Stats().MaxOpenConnections; got != 1 {
		t.Fatalf("writer MaxOpenConnections = %d, want 1", got)
	}

	held, err := db.Writer().Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()

	short, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	second, err := db.Writer().Conn(short)
	if err == nil {
		second.Close()
		t.Fatal("got a second writer connection while the first is held")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("second writer connection: err = %v, want context.DeadlineExceeded", err)
	}
}

func TestReadersDoNotWaitForAnOpenWrite(t *testing.T) {
	db := openTest(t, testPath(t), Options{})
	ctx := context.Background()

	tx, err := db.Writer().BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := SetMeta(ctx, tx, "pending", "yes"); err != nil {
		t.Fatal(err)
	}

	short, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if _, err := GetMeta(short, db.Reader(), "pending"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("reader during the write: err = %v, want ErrNotFound", err)
	}

	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if got, err := GetMeta(ctx, db.Reader(), "pending"); err != nil || got != "yes" {
		t.Fatalf("reader after commit = %q, %v; want %q", got, err, "yes")
	}
}

// TestOpeningAgainDoesNotWaitForAnOpenWrite: a second process (semper replay, a
// test) opens the file while the daemon is in the middle of a long write.
func TestOpeningAgainDoesNotWaitForAnOpenWrite(t *testing.T) {
	path := testPath(t)
	db := openTest(t, path, Options{})
	ctx := context.Background()
	tx, err := db.Writer().BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := SetMeta(ctx, tx, "pending", "yes"); err != nil {
		t.Fatal(err)
	}
	again, err := Open(ctx, path, Options{NormalizeVersion: 1})
	if err != nil {
		t.Fatalf("open during a write: %v", err)
	}
	again.Close()
}

func TestOpenRefusesADatabaseFromTheFuture(t *testing.T) {
	path := testPath(t)
	ctx := context.Background()

	db := openTest(t, path, Options{})
	if _, err := db.Writer().ExecContext(ctx,
		`INSERT INTO schema_migrations (version, applied_at) VALUES (9999, 0)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	again, err := Open(ctx, path, Options{NormalizeVersion: 1})
	if err == nil {
		again.Close()
		t.Fatal("Open accepted a database with an unknown newer migration")
	}
	if !errors.Is(err, ErrSchemaTooNew) {
		t.Fatalf("Open error = %v, want ErrSchemaTooNew", err)
	}
	if !strings.Contains(err.Error(), "9999") {
		t.Errorf("Open error %q does not name the migration", err)
	}
}

func TestOpenRefusesBadOptions(t *testing.T) {
	for _, v := range []int{0, -1} {
		db, err := Open(context.Background(), testPath(t), Options{NormalizeVersion: v})
		if err == nil {
			db.Close()
			t.Errorf("Open with NormalizeVersion %d succeeded, want an error", v)
		}
	}
}

func TestOpenFailsForAMissingDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "no-such-dir", "semper.db")
	db, err := Open(context.Background(), path, Options{NormalizeVersion: 1})
	if err == nil {
		db.Close()
		t.Fatal("Open succeeded in a missing directory")
	}
	if !strings.Contains(err.Error(), path) {
		t.Errorf("Open error %q does not name the path", err)
	}
}

func TestOpenHandlesPathsThatNeedEscaping(t *testing.T) {
	path := filepath.Join(t.TempDir(), "my dir?#%", "semper.db")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	db := openTest(t, path, Options{})
	if err := SetMeta(context.Background(), db.Writer(), "k", "v"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("database file is not at the given path: %v", err)
	}
}
