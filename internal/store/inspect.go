package store

import (
	"context"
	"fmt"
	"strconv"
)

// Report is what Inspect found in a database.
type Report struct {
	Applied          int // migrations recorded in the file
	Known            int // migrations this binary has
	NormalizeVersion int // from meta; 0 when missing
}

// Inspect reads a database's migrations and normalize version without
// changing anything: it opens only the read-only pool (semper doctor).
func Inspect(ctx context.Context, path string) (Report, error) {
	ms, err := loadMigrations(embedded)
	if err != nil {
		return Report{}, err
	}
	db, err := openPool(ctx, path, true)
	if err != nil {
		return Report{}, fmt.Errorf("open %s: %w", path, err)
	}
	defer db.Close()
	r := Report{Known: len(ms)}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations`).Scan(&r.Applied); err != nil {
		return r, fmt.Errorf("read migrations: %w", err)
	}
	v, err := GetMeta(ctx, db, MetaNormalizeVersion)
	if err == nil {
		r.NormalizeVersion, _ = strconv.Atoi(v)
	}
	return r, nil
}
