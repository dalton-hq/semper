package engine

import (
	"context"
	"testing"
	"time"
)

func sendCmd(nonce, req string) CommandInput {
	return CommandInput{Kind: CommandSend, Nonce: nonce, ClientRequestID: req, Text: "hello"}
}

func TestASendIsOneInputOneOutboxRowAndOneEvent(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	*now = time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC)
	ctx := context.Background()
	var published []Event
	w.opt.Publish = func(es []Event) { published = append(published, es...) }

	row, err := w.RecordSend(ctx, "testbot", "b1", sendCmd("nonce-1", "req-1"))
	if err != nil {
		t.Fatal(err)
	}
	if row.Nonce != "nonce-1" || row.State != OutboxQueued || row.Kind != "send" || row.CommandInputSeq == 0 {
		t.Errorf("row = %+v", row)
	}
	if len(published) != 1 || published[0].Type != EvSendRequested || published[0].Send.State != SendQueued || published[0].Send.ClientRequestID != "req-1" {
		t.Fatalf("events = %+v, want one send.requested", published)
	}

	// The same client request id is the same send.
	again, err := w.RecordSend(ctx, "testbot", "b1", sendCmd("nonce-2", "req-1"))
	if err != nil {
		t.Fatal(err)
	}
	if again.Nonce != "nonce-1" || len(published) != 1 {
		t.Errorf("retry made nonce %s and %d events, want the first send and no new event", again.Nonce, len(published))
	}
	var inputs int
	db.Reader().QueryRow(`SELECT COUNT(*) FROM inputs WHERE kind = 'command'`).Scan(&inputs)
	if inputs != 1 {
		t.Errorf("command inputs = %d, want 1", inputs)
	}
}

func TestOutboxStepsAreOperationalAndResultsAreInputs(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	*now = time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC)
	ctx := context.Background()
	var published []Event
	w.opt.Publish = func(es []Event) { published = append(published, es...) }

	row, err := w.RecordSend(ctx, "testbot", "b1", sendCmd("nonce-1", ""))
	if err != nil {
		t.Fatal(err)
	}
	row.State, row.Attempts = OutboxDelivering, 1
	if err := w.UpdateOutbox(ctx, row, ""); err != nil {
		t.Fatal(err)
	}
	if len(published) != 1 {
		t.Errorf("a delivery step published %d events, want none", len(published)-1)
	}
	pending, err := PendingOutbox(ctx, db.Reader())
	if err != nil || len(pending) != 1 || pending[0].State != OutboxDelivering || pending[0].Attempts != 1 {
		t.Fatalf("pending = %+v, %v", pending, err)
	}

	row.State, row.LastError = OutboxFailed, "testbot refused the prompt: too long"
	if err := w.UpdateOutbox(ctx, row, SendRejected); err != nil {
		t.Fatal(err)
	}
	last := published[len(published)-1]
	if last.Type != EvSendRejected || last.Send.State != SendRejected || last.Send.Error != row.LastError {
		t.Errorf("last event = %+v, want send.rejected with the reason", last)
	}
	if pending, _ := PendingOutbox(ctx, db.Reader()); len(pending) != 0 {
		t.Errorf("pending after failure = %d, want 0", len(pending))
	}
	got, ok, err := OutboxByNonce(ctx, db.Reader(), "nonce-1")
	if err != nil || !ok || got.Result != SendRejected {
		t.Errorf("row = %+v, %v, %v; want result rejected", got, ok, err)
	}

	// Replay rebuilds the send events and never touches the outbox.
	if err := w.Replay(ctx); err != nil {
		t.Fatal(err)
	}
	var sendEvents int
	db.Reader().QueryRow(`SELECT COUNT(*) FROM events WHERE type LIKE 'send.%'`).Scan(&sendEvents)
	if sendEvents != 2 {
		t.Errorf("send events after replay = %d, want 2", sendEvents)
	}
	if got, _, _ := OutboxByNonce(ctx, db.Reader(), "nonce-1"); got.State != OutboxFailed || got.Attempts != 1 {
		t.Errorf("outbox after replay = %+v, want it untouched", got)
	}
}
