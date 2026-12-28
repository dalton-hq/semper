package cli

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/store"
)

// seedDatabase creates a Semper database with a roster and one entry.
func seedDatabase(t *testing.T, home string) {
	t.Helper()
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(home, "semper.db"), store.Options{NormalizeVersion: engine.NormalizerVersion})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	w := engine.NewWriter(engine.WriterOptions{Store: engine.NewSQLStore(db.Writer()), Now: func() time.Time { return time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC) }})
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { w.Run(runCtx); close(done) }()
	defer func() { cancel(); <-done }()
	if err := w.RecordRoster(ctx, "hermes", []provider.Bot{{ID: "b1", Name: "standup"}}); err != nil {
		t.Fatal(err)
	}
	entry := provider.RawEntry{Provider: "hermes", BotID: "b1", EntryID: "t1s1", JSON: []byte(`{"id":"t1s1"}`)}
	if err := w.RecordPage(ctx, "hermes", "b1", provider.Page{Entries: []provider.RawEntry{entry}, Next: provider.Cursor{LastEntryID: "t1s1"}}); err != nil {
		t.Fatal(err)
	}
}
