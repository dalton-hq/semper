package store

import (
	"context"
	"errors"
	"testing"
)

func TestMetaGetAndSet(t *testing.T) {
	db := openTest(t, testPath(t), Options{})
	ctx := context.Background()

	if _, err := GetMeta(ctx, db.Reader(), "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetMeta missing: err = %v, want ErrNotFound", err)
	}

	steps := []struct{ key, value string }{
		{"receipt_skill_sha256", "abc"},
		{"receipt_skill_sha256", "def"}, // overwrite
		{"events_epoch_start_seq", "42"},
	}
	for _, s := range steps {
		if err := SetMeta(ctx, db.Writer(), s.key, s.value); err != nil {
			t.Fatalf("SetMeta(%s, %s): %v", s.key, s.value, err)
		}
		got, err := GetMeta(ctx, db.Reader(), s.key)
		if err != nil {
			t.Fatalf("GetMeta(%s): %v", s.key, err)
		}
		if got != s.value {
			t.Errorf("GetMeta(%s) = %q, want %q", s.key, got, s.value)
		}
	}
}

func TestMetaInsideTheWriterTransaction(t *testing.T) {
	db := openTest(t, testPath(t), Options{})
	ctx := context.Background()

	tx, err := db.Writer().BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := SetMeta(ctx, tx, "k", "in-tx"); err != nil {
		t.Fatalf("SetMeta in tx: %v", err)
	}
	if got, err := GetMeta(ctx, tx, "k"); err != nil || got != "in-tx" {
		t.Fatalf("GetMeta in tx = %q, %v; want %q", got, err, "in-tx")
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if _, err := GetMeta(ctx, db.Writer(), "k"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetMeta after rollback: err = %v, want ErrNotFound", err)
	}
}

func TestNormalizeVersionIsSetOnAFreshDBAndKept(t *testing.T) {
	path := testPath(t)
	ctx := context.Background()

	opens := []struct {
		pass int // NormalizeVersion passed to Open
		want int // stored value after Open
	}{
		{3, 3}, // fresh DB: stored
		{4, 3}, // reopen with a newer normalizer: kept, serve must refuse
		{2, 3}, // reopen with an older one: kept
	}
	for i, o := range opens {
		db, err := Open(ctx, path, Options{NormalizeVersion: o.pass})
		if err != nil {
			t.Fatalf("open %d: %v", i, err)
		}
		got, err := db.NormalizeVersion(ctx)
		db.Close()
		if err != nil {
			t.Fatalf("open %d: NormalizeVersion: %v", i, err)
		}
		if got != o.want {
			t.Errorf("open %d with %d: NormalizeVersion = %d, want %d", i, o.pass, got, o.want)
		}
	}
}

func TestNormalizeVersionIsNotGuessedWhenInputsExist(t *testing.T) {
	path := testPath(t)
	ctx := context.Background()

	db := openTest(t, path, Options{NormalizeVersion: 1})
	if _, err := db.Writer().ExecContext(ctx,
		`DELETE FROM meta WHERE key = 'normalize_version';
		 INSERT INTO inputs (at, kind, payload) VALUES (1, 'roster', '{}')`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db = openTest(t, path, Options{NormalizeVersion: 5})
	if v, err := db.NormalizeVersion(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("NormalizeVersion = %d, %v; want ErrNotFound", v, err)
	}
}

func TestNormalizeVersionRejectsAStoredNonNumber(t *testing.T) {
	db := openTest(t, testPath(t), Options{})
	ctx := context.Background()
	if err := SetMeta(ctx, db.Writer(), MetaNormalizeVersion, "seven"); err != nil {
		t.Fatal(err)
	}
	if v, err := db.NormalizeVersion(ctx); err == nil {
		t.Fatalf("NormalizeVersion = %d, want an error", v)
	}
}
