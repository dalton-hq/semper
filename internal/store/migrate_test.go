package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

// sqlFiles builds a file system with migrations/<name> holding each SQL text.
func sqlFiles(files map[string]string) fstest.MapFS {
	fsys := fstest.MapFS{}
	for name, text := range files {
		fsys["migrations/"+name] = &fstest.MapFile{Data: []byte(text)}
	}
	return fsys
}

// files builds a file system with migrations/<name> for each name.
func files(names ...string) fstest.MapFS {
	m := map[string]string{}
	for _, n := range names {
		m[n] = "SELECT 1;"
	}
	return sqlFiles(m)
}

func versions(ms []migration) []int {
	var vs []int
	for _, m := range ms {
		vs = append(vs, m.version)
	}
	return vs
}

func TestEmbeddedMigrationsStartWithInit(t *testing.T) {
	ms, err := loadMigrations(embedded)
	if err != nil {
		t.Fatalf("loadMigrations: %v", err)
	}
	if len(ms) == 0 || ms[0].version != 1 || ms[0].name != "0001_init.sql" {
		t.Fatalf("first migration = %+v, want version 1 named 0001_init.sql", ms)
	}
	if !strings.Contains(ms[0].sql, "CREATE TABLE meta") {
		t.Errorf("0001_init.sql was not embedded in full")
	}
}

func TestLoadMigrationsSortsByNumber(t *testing.T) {
	ms, err := loadMigrations(files("10_c.sql", "2_b.sql", "0001_a.sql", "README.txt"))
	if err != nil {
		t.Fatalf("loadMigrations: %v", err)
	}
	if got, want := versions(ms), []int{1, 2, 10}; !slices.Equal(got, want) {
		t.Errorf("versions = %v, want %v", got, want)
	}
}

func TestLoadMigrationsRejectsBadNames(t *testing.T) {
	tests := map[string][]string{
		"no number":        {"init.sql"},
		"no name":          {"0001.sql"},
		"zero":             {"0000_zero.sql"},
		"not a number":     {"x001_a.sql"},
		"negative":         {"-1_a.sql"},
		"duplicate number": {"0001_a.sql", "01_b.sql"},
	}
	for name, fnames := range tests {
		t.Run(name, func(t *testing.T) {
			if ms, err := loadMigrations(files(fnames...)); err == nil {
				t.Errorf("loadMigrations(%v) = %+v, want an error", fnames, ms)
			}
		})
	}
}

func openWriterPool(t *testing.T) *sql.DB {
	t.Helper()
	db, err := openPool(context.Background(), testPath(t), false)
	if err != nil {
		t.Fatalf("openPool: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func applied(t *testing.T, db *sql.DB) [][2]int64 {
	t.Helper()
	rows, err := db.Query(`SELECT version, applied_at FROM schema_migrations ORDER BY version`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got [][2]int64
	for rows.Next() {
		var v, at int64
		if err := rows.Scan(&v, &at); err != nil {
			t.Fatal(err)
		}
		got = append(got, [2]int64{v, at})
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return got
}

func TestMigrateAppliesInNumberOrder(t *testing.T) {
	db := openWriterPool(t)
	// Each file needs the table from the one before it.
	ms, err := loadMigrations(sqlFiles(map[string]string{
		"10_c.sql":   `INSERT INTO b (x) VALUES (10);`,
		"2_b.sql":    `CREATE TABLE b (x INTEGER REFERENCES a (x));`,
		"0001_a.sql": `CREATE TABLE a (x INTEGER PRIMARY KEY); INSERT INTO a (x) VALUES (10);`,
	}))
	if err != nil {
		t.Fatal(err)
	}

	if err := migrate(context.Background(), db, ms, clock(5_000)); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	want := [][2]int64{{1, 5_000}, {2, 5_000}, {10, 5_000}}
	if got := applied(t, db); !slices.Equal(got, want) {
		t.Errorf("schema_migrations = %v, want %v", got, want)
	}
}

func TestMigrateRollsBackAFailedFileAndResumes(t *testing.T) {
	db := openWriterPool(t)
	ctx := context.Background()
	good := `CREATE TABLE a (x INTEGER);`
	bad := `CREATE TABLE b (x INTEGER); INSERT INTO nope (x) VALUES (1);`
	fixed := `CREATE TABLE b (x INTEGER);`

	ms, err := loadMigrations(sqlFiles(map[string]string{"0001_a.sql": good, "0002_b.sql": bad}))
	if err != nil {
		t.Fatal(err)
	}
	err = migrate(ctx, db, ms, clock(1_000))
	if err == nil || !strings.Contains(err.Error(), "0002_b.sql") {
		t.Fatalf("migrate error = %v, want one naming 0002_b.sql", err)
	}
	if want := [][2]int64{{1, 1_000}}; !slices.Equal(applied(t, db), want) {
		t.Errorf("after the failure: schema_migrations = %v, want %v", applied(t, db), want)
	}
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name = 'b'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("table b exists: the failed file was not rolled back")
	}

	ms, err = loadMigrations(sqlFiles(map[string]string{"0001_a.sql": good, "0002_b.sql": fixed}))
	if err != nil {
		t.Fatal(err)
	}
	if err := migrate(ctx, db, ms, clock(2_000)); err != nil {
		t.Fatalf("migrate after the fix: %v", err)
	}
	if want := [][2]int64{{1, 1_000}, {2, 2_000}}; !slices.Equal(applied(t, db), want) {
		t.Errorf("after the fix: schema_migrations = %v, want %v", applied(t, db), want)
	}
}

func TestMigrateRefusesUnknownVersions(t *testing.T) {
	tests := []struct {
		name    string
		known   []string // migration file names this binary has
		applied []int    // versions already in schema_migrations
	}{
		{"newer than the latest", []string{"0001_a.sql"}, []int{1, 2}},
		{"binary has none", nil, []int{1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := openWriterPool(t)
			ctx := context.Background()
			if _, err := db.ExecContext(ctx, createSchemaMigrations); err != nil {
				t.Fatal(err)
			}
			for _, v := range tt.applied {
				if _, err := db.ExecContext(ctx, `INSERT INTO schema_migrations VALUES (?, 0)`, v); err != nil {
					t.Fatal(err)
				}
			}
			ms, err := loadMigrations(files(tt.known...))
			if err != nil {
				t.Fatal(err)
			}
			if err := migrate(ctx, db, ms, clock(1)); !errors.Is(err, ErrSchemaTooNew) {
				t.Fatalf("migrate = %v, want ErrSchemaTooNew", err)
			}
		})
	}
}

func TestApplySkipsAMigrationRecordedMeanwhile(t *testing.T) {
	db := openWriterPool(t)
	ctx := context.Background()
	ms, err := loadMigrations(sqlFiles(map[string]string{"0001_a.sql": `CREATE TABLE a (x INTEGER);`}))
	if err != nil {
		t.Fatal(err)
	}
	if err := migrate(ctx, db, ms, clock(1_000)); err != nil {
		t.Fatal(err)
	}

	// A second process that read schema_migrations before the first committed.
	if err := apply(ctx, db, ms[0], clock(2_000)); err != nil {
		t.Fatalf("apply again: %v", err)
	}
	if want := [][2]int64{{1, 1_000}}; !slices.Equal(applied(t, db), want) {
		t.Errorf("schema_migrations = %v, want %v", applied(t, db), want)
	}
}

// 0005 copies the outbox into a table that takes the new `action` kind. A
// send waiting in the outbox when Semper is upgraded must still be there,
// with its result, after the copy.
func TestMigrationFiveKeepsTheOutbox(t *testing.T) {
	ctx := context.Background()
	ms, err := loadMigrations(embedded)
	if err != nil {
		t.Fatal(err)
	}
	var before, all []migration
	for _, m := range ms {
		if m.version < 5 {
			before = append(before, m)
		}
		all = append(all, m)
	}
	db, err := sql.Open("sqlite", "file:"+t.TempDir()+"/m5.db?_pragma=foreign_keys(ON)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := migrate(ctx, db, before, clock(1)); err != nil {
		t.Fatalf("migrate to 4: %v", err)
	}
	for _, stmt := range []string{
		`INSERT INTO inputs (seq, at, kind, payload) VALUES (7, 1, 'command', '{}')`,
		`INSERT INTO outbox (nonce, command_input_seq, client_request_id, provider, bot_id, kind, body, state, attempts, last_error, created_at, updated_at, result)
			VALUES ('n1', 7, 'req-1', 'grokbot', 'b1', 'send', '{"text":"hi"}', 'done', 1, NULL, 2, 3, 'accepted')`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	if err := migrate(ctx, db, all, clock(2)); err != nil {
		t.Fatalf("migrate to 5: %v", err)
	}
	var kind, body, state, result, req string
	var attempts, created, updated int64
	err = db.QueryRowContext(ctx, `SELECT kind, body, state, result, client_request_id, attempts, created_at, updated_at FROM outbox WHERE nonce = 'n1'`).
		Scan(&kind, &body, &state, &result, &req, &attempts, &created, &updated)
	if err != nil {
		t.Fatalf("read the send back: %v", err)
	}
	if kind != "send" || body != `{"text":"hi"}` || state != "done" || result != "accepted" || req != "req-1" || attempts != 1 || created != 2 || updated != 3 {
		t.Errorf("after 0005 the send is %s %s %s %s %s %d %d %d", kind, body, state, result, req, attempts, created, updated)
	}
	var idx int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type = 'index' AND name = 'outbox_pending'`).Scan(&idx); err != nil || idx != 1 {
		t.Errorf("outbox_pending index: %d, %v", idx, err)
	}
}

// The newest migrations, in order: 0005 (verbs: runs.rating and the action
// outbox kind), 0006 (routines: bots.routines), 0007 (sends and saved groups).
// A database on 0004, on 0005 and on 0006 each reaches 0007: the bot and the
// outbox row written before stay, every column and table of all three is
// there, and the outbox still takes each kind (routine actions are verbs of
// `action`, DECISIONS 089) and refuses one it does not know.
func TestTheNewestMigrationsFromFourFiveAndSix(t *testing.T) {
	ctx := context.Background()
	ms, err := loadMigrations(embedded)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, m := range ms[4:7] {
		names = append(names, m.name)
	}
	if want := []string{"0005_verbs.sql", "0006_routines.sql", "0007_sends_and_groups.sql"}; !slices.Equal(names, want) {
		t.Fatalf("migrations 5 to 7 = %v, want %v", names, want)
	}
	upTo7 := ms[:7]
	for _, from := range []int{4, 5, 6} {
		t.Run(fmt.Sprintf("from %d", from), func(t *testing.T) {
			var before []migration
			for _, m := range ms {
				if m.version <= from {
					before = append(before, m)
				}
			}
			db, err := sql.Open("sqlite", "file:"+t.TempDir()+"/m7.db?_pragma=foreign_keys(ON)")
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if err := migrate(ctx, db, before, clock(1)); err != nil {
				t.Fatalf("migrate to %d: %v", from, err)
			}
			for _, stmt := range []string{
				`INSERT INTO inputs (seq, at, kind, payload) VALUES (7, 1, 'command', '{}')`,
				`INSERT INTO bots (provider, bot_id, name) VALUES ('grokbot', 'b1', 'Inbox')`,
				`INSERT INTO outbox (nonce, command_input_seq, client_request_id, provider, bot_id, kind, body, state, attempts, created_at, updated_at)
					VALUES ('n1', 7, 'req-1', 'grokbot', 'b1', 'send', '{"text":"hi"}', 'queued', 0, 2, 3)`,
			} {
				if _, err := db.ExecContext(ctx, stmt); err != nil {
					t.Fatalf("seed: %v", err)
				}
			}
			if err := migrate(ctx, db, upTo7, clock(2)); err != nil {
				t.Fatalf("migrate to 7: %v", err)
			}
			var name, routines, body string
			if err := db.QueryRowContext(ctx, `SELECT name, routines FROM bots WHERE bot_id = 'b1'`).Scan(&name, &routines); err != nil || name != "Inbox" || routines != "[]" {
				t.Errorf("bot: %q %q %v", name, routines, err)
			}
			if err := db.QueryRowContext(ctx, `SELECT body FROM outbox WHERE nonce = 'n1'`).Scan(&body); err != nil || body != `{"text":"hi"}` {
				t.Errorf("send: %q %v", body, err)
			}
			insert := `INSERT INTO outbox (nonce, command_input_seq, provider, bot_id, kind, body, state, created_at, updated_at)
				VALUES (?, 7, 'claude', 'agent_1', ?, '{}', 'queued', 4, 4)`
			for i, kind := range []string{"send", "resolve_approval", "import_skill", "action"} {
				if _, err := db.ExecContext(ctx, insert, fmt.Sprintf("k%d", i), kind); err != nil {
					t.Errorf("outbox kind %s: %v", kind, err)
				}
			}
			if _, err := db.ExecContext(ctx, insert, "k-routine", "routine"); err == nil || !strings.Contains(err.Error(), "CHECK constraint failed") {
				t.Errorf("an unknown kind: %v, want refused", err)
			}
			for _, stmt := range []string{
				`INSERT INTO runs (id, provider, bot_id, state, opened_at, last_activity_at, first_entry_id, last_entry_id, trigger, rating)
					VALUES ('r1', 'grokbot', 'b1', 'running', 1, 1, 'e1', 'e1', 'orus', 'good')`, // rename:keep
				`INSERT INTO sends (nonce, provider, bot_id, state, run_id, batch_id, group_id, text, at)
					VALUES ('n1', 'grokbot', 'b1', 'accepted', 'r1', 'b-1', 'grp_1', 'hi', 2)`,
				`INSERT INTO agent_groups (id, name, members, version, created_at, updated_at) VALUES ('grp_1', 'Morning', '["grokbot:b1"]', 'v1', 1, 1)`,
			} {
				if _, err := db.ExecContext(ctx, stmt); err != nil {
					t.Errorf("after 0007: %v", err)
				}
			}
			if got := applied(t, db); len(got) != 7 || got[6][0] != 7 {
				t.Errorf("schema_migrations = %v, want 1 to 7", got)
			}
		})
	}
}

// TestMessageViaFromSeven: 0008 adds messages.via to a database on 0007. A
// message written before keeps its row with an empty via, and a
// new one keeps where it came from.
func TestMessageViaFromSeven(t *testing.T) {
	ctx := context.Background()
	ms, err := loadMigrations(embedded)
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) < 8 || ms[7].name != "0008_message_via.sql" {
		t.Fatalf("migration 8 = %v, want 0008_message_via.sql", ms[7:])
	}
	db, err := sql.Open("sqlite", "file:"+t.TempDir()+"/m8.db?_pragma=foreign_keys(ON)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := migrate(ctx, db, ms[:7], clock(1)); err != nil {
		t.Fatalf("migrate to 7: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO messages (provider, bot_id, entry_id, role, text, at, at_source, input_seq)
		VALUES ('hermes', 'hermes-agent', 'm1', 'user', 'morning', 1, 'entry', 1)`); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := migrate(ctx, db, ms[:8], clock(2)); err != nil {
		t.Fatalf("migrate to 8: %v", err)
	}
	var via, text string
	if err := db.QueryRowContext(ctx, `SELECT via, text FROM messages WHERE entry_id = 'm1'`).Scan(&via, &text); err != nil || via != "" || text != "morning" {
		t.Errorf("old message: %q %q %v", via, text, err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO messages (provider, bot_id, entry_id, role, text, at, at_source, input_seq, via)
		VALUES ('hermes', 'hermes-agent', 'm2', 'user', 'hi', 2, 'entry', 2, 'telegram')`); err != nil {
		t.Fatalf("after 0008: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT via FROM messages WHERE entry_id = 'm2'`).Scan(&via); err != nil || via != "telegram" {
		t.Errorf("new message via = %q %v", via, err)
	}
	if got := applied(t, db); len(got) != 8 || got[7][0] != 8 {
		t.Errorf("schema_migrations = %v, want 1 to 8", got)
	}
}

// TestMessageAuthorFromTen: 0011 adds who wrote a message in a group chat
// to a database on 0010 (DECISIONS 124). Rows written before keep their
// place with no author.
func TestMessageAuthorFromTen(t *testing.T) {
	ctx := context.Background()
	ms, err := loadMigrations(embedded)
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) < 11 || ms[10].name != "0011_message_author.sql" {
		t.Fatalf("migration 11 = %v, want 0011_message_author.sql", ms[10:])
	}
	db, err := sql.Open("sqlite", "file:"+t.TempDir()+"/m11.db?_pragma=foreign_keys(ON)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := migrate(ctx, db, ms[:10], clock(1)); err != nil {
		t.Fatalf("migrate to 10: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO messages (provider, bot_id, entry_id, role, text, at, at_source, input_seq)
		VALUES ('grokbot', 'team', 't1s1', 'bot', 'hi', 1, 'entry', 1)`); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := migrate(ctx, db, ms[:11], clock(2)); err != nil {
		t.Fatalf("migrate to 11: %v", err)
	}
	var author, authorID string
	if err := db.QueryRowContext(ctx, `SELECT author, author_id FROM messages WHERE entry_id = 't1s1'`).Scan(&author, &authorID); err != nil || author != "" || authorID != "" {
		t.Errorf("old message: %q %q %v", author, authorID, err)
	}
}

// TestNotesFromEight: 0009 adds the pinned notes projections to a database on
// 0008 (DECISIONS 110). Rows written before keep their place, a
// note keeps its scope and end, and a delivery is one row per send.
func TestNotesFromEight(t *testing.T) {
	ctx := context.Background()
	ms, err := loadMigrations(embedded)
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) < 9 || ms[8].name != "0009_notes.sql" {
		t.Fatalf("migration 9 = %v, want 0009_notes.sql", ms[8:])
	}
	db, err := sql.Open("sqlite", "file:"+t.TempDir()+"/m9.db?_pragma=foreign_keys(ON)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := migrate(ctx, db, ms[:8], clock(1)); err != nil {
		t.Fatalf("migrate to 8: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO messages (provider, bot_id, entry_id, role, text, at, at_source, input_seq, via)
		VALUES ('hermes', 'hermes-agent', 'm1', 'user', 'morning', 1, 'entry', 1, 'telegram')`); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := migrate(ctx, db, ms[:9], clock(2)); err != nil {
		t.Fatalf("migrate to 9: %v", err)
	}
	var via string
	if err := db.QueryRowContext(ctx, `SELECT via FROM messages WHERE entry_id = 'm1'`).Scan(&via); err != nil || via != "telegram" {
		t.Errorf("old message via = %q %v", via, err)
	}
	for _, q := range []string{
		`INSERT INTO notes (id, text, scope, group_id, bot_keys, until, pinned_at) VALUES ('note_1', 'Freeze deploys', 'everyone', NULL, '[]', NULL, 1)`,
		`INSERT INTO notes (id, text, scope, group_id, bot_keys, until, pinned_at) VALUES ('note_2', 'For the team', 'group', 'grp_1', '[]', 99, 2)`,
		`INSERT INTO notes (id, text, scope, bot_keys, pinned_at, removed_at, removed_why) VALUES ('note_3', 'Two of them', 'agents', '["grokbot:a","hermes:b"]', 3, 4, 'removed')`,
		`INSERT INTO note_deliveries (note_id, nonce, provider, bot_id, state, at) VALUES ('note_1', 'n1', 'grokbot', 'a', 'queued', 5)`,
		`INSERT INTO note_deliveries (note_id, nonce, provider, bot_id, state, at) VALUES ('note_1', 'n2', 'grokbot', 'a', 'delivered', 6)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	for _, bad := range []string{
		`INSERT INTO notes (id, text, scope, bot_keys, pinned_at) VALUES ('note_9', 'x', 'somebody', '[]', 1)`,
		`INSERT INTO note_deliveries (note_id, nonce, provider, bot_id, state, at) VALUES ('note_1', 'n3', 'grokbot', 'a', 'maybe', 7)`,
		`INSERT INTO note_deliveries (note_id, nonce, provider, bot_id, state, at) VALUES ('note_1', 'n1', 'grokbot', 'a', 'delivered', 8)`,
	} {
		if _, err := db.ExecContext(ctx, bad); err == nil {
			t.Errorf("%s was accepted", bad)
		}
	}
	var n int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM note_deliveries WHERE nonce = 'n2'`).Scan(&n); err != nil || n != 1 {
		t.Errorf("deliveries by nonce = %d %v", n, err)
	}
	if got := applied(t, db); len(got) != 9 || got[8][0] != 9 {
		t.Errorf("schema_migrations = %v, want 1 to 9", got)
	}
}

// TestFavoritesFromNine: 0010 adds the favorites projection to a database on
// 0009 (DECISIONS 114). Notes written before keep their rows; a star is one
// row per agent or group, kept when it is unstarred.
func TestFavoritesFromNine(t *testing.T) {
	ctx := context.Background()
	ms, err := loadMigrations(embedded)
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) < 10 || ms[9].name != "0010_favorites.sql" {
		t.Fatalf("migration 10 = %v, want 0010_favorites.sql", ms[9:])
	}
	db, err := sql.Open("sqlite", "file:"+t.TempDir()+"/m10.db?_pragma=foreign_keys(ON)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := migrate(ctx, db, ms[:9], clock(1)); err != nil {
		t.Fatalf("migrate to 9: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO notes (id, text, scope, bot_keys, pinned_at) VALUES ('note_1', 'Freeze deploys', 'everyone', '[]', 1)`); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := migrate(ctx, db, ms[:10], clock(2)); err != nil {
		t.Fatalf("migrate to 10: %v", err)
	}
	var text string
	if err := db.QueryRowContext(ctx, `SELECT text FROM notes WHERE id = 'note_1'`).Scan(&text); err != nil || text != "Freeze deploys" {
		t.Errorf("old note = %q %v", text, err)
	}
	for _, q := range []string{
		`INSERT INTO favorites (kind, ref, starred, starred_at, starred_seq, updated_at) VALUES ('agent', 'grokbot:blog', 1, 5, 7, 5)`,
		`INSERT INTO favorites (kind, ref, starred, starred_at, starred_seq, updated_at) VALUES ('group', 'grp_1', 0, 3, 4, 6)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	for _, bad := range []string{
		`INSERT INTO favorites (kind, ref, starred, starred_at, starred_seq, updated_at) VALUES ('run', 'run_1', 1, 1, 1, 1)`,
		`INSERT INTO favorites (kind, ref, starred, starred_at, starred_seq, updated_at) VALUES ('agent', 'grokbot:blog', 1, 9, 9, 9)`,
		`INSERT INTO favorites (kind, ref, starred, starred_at, starred_seq, updated_at) VALUES ('agent', 'hermes:builder', 2, 1, 1, 1)`,
	} {
		if _, err := db.ExecContext(ctx, bad); err == nil {
			t.Errorf("%s was accepted", bad)
		}
	}
	if got := applied(t, db); len(got) != 10 || got[9][0] != 10 {
		t.Errorf("schema_migrations = %v, want 1 to 10", got)
	}
}

// TestUpdatesFromFourteen: 0014 adds the updates and the one-row seen mark
// (DECISIONS 149). Found by name, so another migration numbered before it
// does not move the test.
func TestUpdatesFromFourteen(t *testing.T) {
	ctx := context.Background()
	ms, err := loadMigrations(embedded)
	if err != nil {
		t.Fatal(err)
	}
	at := -1
	for i, m := range ms {
		if m.name == "0014_updates.sql" {
			at = i
		}
	}
	if at < 0 {
		t.Fatal("no 0014_updates.sql")
	}
	db, err := sql.Open("sqlite", "file:"+t.TempDir()+"/m14.db?_pragma=foreign_keys(ON)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := migrate(ctx, db, ms[:at], clock(1)); err != nil {
		t.Fatalf("migrate to before 14: %v", err)
	}
	if err := migrate(ctx, db, ms[:at+1], clock(2)); err != nil {
		t.Fatalf("migrate to 14: %v", err)
	}
	for _, q := range []string{
		`INSERT INTO updates (id, provider, kind, to_value, first, at, input_seq) VALUES ('upd_1', 'grokbot', 'version', '1.1.0', 1, 5, 7)`,
		`INSERT INTO updates (id, provider, bot_id, kind, from_value, to_value, added, at, input_seq, ord) VALUES ('upd_2', 'grokbot', 'blog', 'renamed', 'blog', 'writer', NULL, 6, 8, 0)`,
		`INSERT INTO updates_seen (id, through_seq, at) VALUES (1, 8, 9)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	for _, bad := range []string{
		`INSERT INTO updates (id, provider, kind, at, input_seq) VALUES ('upd_1', 'grokbot', 'renamed', 1, 1)`,
		`INSERT INTO updates (id, provider, kind, first, at, input_seq) VALUES ('upd_3', 'grokbot', 'version', 2, 1, 1)`,
		`INSERT INTO updates_seen (id, through_seq, at) VALUES (2, 1, 1)`,
	} {
		if _, err := db.ExecContext(ctx, bad); err == nil {
			t.Errorf("%s was accepted", bad)
		}
	}
	var botID string
	if err := db.QueryRowContext(ctx, `SELECT bot_id FROM updates WHERE id = 'upd_1'`).Scan(&botID); err != nil || botID != "" {
		t.Errorf("a tool's update has bot_id %q %v, want ''", botID, err)
	}
}

// Chats from before 36 keep what the newest conversation of each began with,
// and drop it for the older ones, which never go on.
func TestSemperBotsFromThirtyFive(t *testing.T) {
	ctx := context.Background()
	ms, err := loadMigrations(embedded)
	if err != nil {
		t.Fatal(err)
	}
	db := openWriterPool(t)
	at := slices.IndexFunc(ms, func(m migration) bool { return m.version == 36 })
	if err := migrate(ctx, db, ms[:at], clock(1)); err != nil {
		t.Fatal(err)
	}
	for _, s := range []struct {
		id, chat, state string
		at              int
	}{{"s1", "schedule", "idle", 1}, {"s2", "schedule", "idle", 2}, {"s3", "schedule", "waiting", 3}, {"c1", "chat-1", "idle", 1}, {"d1", "chat-2", "idle", 5}, {"d2", "chat-2", "idle", 5}} {
		if _, err := db.ExecContext(ctx, `INSERT INTO semper_bot_sessions (id, bot_id, chat_id, job, state, setup, created_at, updated_at) VALUES (?, 'b', ?, 1, ?, '{"where":"local"}', ?, 9)`,
			s.id, s.chat, s.state, s.at); err != nil {
			t.Fatal(err)
		}
	}
	if err := migrate(ctx, db, ms, clock(2)); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{"s1": "{}", "s2": "{}", "s3": `{"where":"local"}`, "c1": `{"where":"local"}`, "d1": "{}", "d2": `{"where":"local"}`} {
		var setup string
		var updated, seen int
		if err := db.QueryRowContext(ctx, `SELECT setup, updated_at, memory_seen FROM semper_bot_sessions WHERE id = ?`, id).Scan(&setup, &updated, &seen); err != nil || setup != want || updated != 9 || seen != 0 {
			t.Errorf("%s: setup %s, updated %d, seen %d, %v; want %s", id, setup, updated, seen, err, want)
		}
	}
}
