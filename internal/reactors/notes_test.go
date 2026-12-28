package reactors

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/store"
)

// TestANoteGoesOutOnceThroughTheOutbox: a send that carries a pinned note
// goes through the real outbox; the provider taking it delivers the note,
// so the next send to that agent cannot carry it again, and a refused send
// leaves it waiting for its agent (DECISIONS 110).
func TestANoteGoesOutOnceThroughTheOutbox(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "semper.db"), store.Options{NormalizeVersion: engine.NormalizerVersion})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	w := engine.NewWriter(engine.WriterOptions{Store: engine.NewSQLStore(db.Writer()), Now: func() time.Time { return t0 }})
	done := make(chan struct{})
	go func() { w.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()

	n, err := w.RecordNote(ctx, engine.CommandInput{Kind: engine.CommandNotePin, Note: &engine.NoteCommand{ID: "note_1", Text: "Freeze deploys.", Scope: engine.NoteEveryone}})
	if err != nil {
		t.Fatal(err)
	}
	text := "Note pinned in Semper on 13 Nov: " + n.Text + "\n\nhello"
	send := func(nonce, botID string) error {
		_, err := w.RecordSend(ctx, "hermes", botID, engine.CommandInput{Kind: engine.CommandSend, Nonce: nonce, Text: text, NoteIDs: []string{n.ID}})
		return err
	}
	p := &scriptedProvider{sends: []answer{{provider.DeliveryAccepted, nil}, {provider.DeliveryRejected, errors.New("Hermes refused the prompt: busy")}}}
	o := NewOutbox(OutboxOptions{Provider: p, Name: "Hermes",
		Pending: func(ctx context.Context) ([]engine.OutboxRow, error) { return engine.PendingOutbox(ctx, db.Reader()) },
		Save:    w.UpdateOutbox,
		Sleep:   func(context.Context, time.Duration) error { return nil }})
	// One send at a time, so the provider's answers go in order.
	for _, s := range []struct{ nonce, bot string }{{"n1", "b1"}, {"n2", "b2"}} {
		if err := send(s.nonce, s.bot); err != nil {
			t.Fatal(err)
		}
		if err := o.Pass(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if len(p.sent) != 2 || !strings.HasPrefix(p.sent[0].Text, "Note pinned in Semper on 13 Nov: Freeze deploys.") {
		t.Fatalf("sent = %+v, want both sends with the note above the message", p.sent)
	}
	ds, err := engine.NoteDeliveriesOf(ctx, db.Reader(), n.ID)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, d := range ds {
		got[d.BotID] = d.State
	}
	if got["b1"] != engine.NoteDelivered || got["b2"] != engine.NoteRejected {
		t.Errorf("deliveries = %v, want b1 delivered and b2 rejected", got)
	}
	if err := send("n3", "b1"); !errors.Is(err, engine.ErrNoteNotDue) {
		t.Errorf("the note to b1 again = %v, want ErrNoteNotDue", err)
	}
	if err := send("n4", "b2"); err != nil {
		t.Errorf("the note to b2 after a refusal = %v, want it to go again", err)
	}
}
